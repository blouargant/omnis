package secrets

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/blouargant/omnis/internal/askuser"
)

// Card choices.
const (
	choiceOnce = "Use once"
	choiceSave = "Save for this command"
)

// maxTries is how many times a card asks for the passphrase.
const maxTries = 3

// Request is one call of the tool.
type Request struct {
	Name    string
	Spec    Spec
	Timeout time.Duration
	// Replace asks the user for the password again even when one is saved.
	Replace bool
	Env     []string
	// Ask puts a question to the user.
	Ask func(askuser.Question) (askuser.Answer, error)
	// Unattended: nobody can answer, so only an approved command may run.
	Unattended bool
	// UnlockWait is how long an unattended run waits for the user to unlock the
	// vault; OnLocked tells the surface to ask them. Zero: fail at once.
	UnlockWait time.Duration
	OnLocked   func()
}

// errDeclined is what the model reads when the user closes a card.
var errDeclined = errors.New("the user declined; do not ask again unless they tell you to")

// Execute gets the password for r — saved and approved for this exact command,
// or typed by the user — and runs the command with it. No error or result ever
// holds the password.
func Execute(ctx context.Context, v *Vault, r Request) (Result, error) {
	if !ValidName(r.Name) {
		return Result{}, errors.New("secret must be a short lower-case name such as nas-backup")
	}
	use, err := r.Spec.Use()
	if err != nil {
		return Result{}, err
	}
	value, save, err := obtain(ctx, v, r, use)
	if err != nil {
		return Result{}, err
	}
	// The user may have taken a while to answer: run only what they approved.
	if now, err := r.Spec.UseID(); err != nil || now != use.ID {
		return Result{}, errors.New("a file the command runs changed after the user approved it; call again")
	}
	res, err := Run(ctx, r.Spec, value, r.Timeout, r.Env)
	if err != nil {
		return Result{}, err
	}
	// A password that was refused, or never asked for, is not worth keeping.
	if save && res.Sent && !res.Refused {
		if err := v.Put(r.Name, value, use); err != nil {
			return res, fmt.Errorf("the command ran, but its password could not be saved: %w", err)
		}
	}
	return res, nil
}

// obtain returns the password and whether to save it after a successful run.
func obtain(ctx context.Context, v *Vault, r Request, use Use) (value string, save bool, err error) {
	names, err := v.Names()
	if err != nil {
		return "", false, err
	}
	saved := false
	for _, n := range names {
		saved = saved || n == r.Name
	}
	if saved && !r.Replace {
		e, err := v.Get(r.Name)
		if errors.Is(err, ErrLocked) && r.Unattended && r.UnlockWait > 0 {
			if err := waitUnlocked(ctx, v, r); err != nil {
				return "", false, err
			}
			e, err = v.Get(r.Name)
		}
		if err == nil && e.allows(use.ID) {
			return e.Value, false, nil
		}
		if err != nil && !errors.Is(err, ErrLocked) {
			return "", false, err
		}
		if r.Unattended {
			return "", false, unattendedError(r.Name, names, e, err)
		}
		e, err = approve(v, r, use, err != nil)
		return e.Value, false, err
	}
	if r.Unattended {
		return "", false, unattendedError(r.Name, names, Entry{}, ErrNotFound)
	}

	ans, err := r.Ask(askuser.Question{
		Kind: askuser.KindText, Password: true,
		Prompt: fmt.Sprintf("**Password needed: %s**\n\nomnis sends it to this command only. The model never sees it.\n\n%s",
			r.Name, describe(r.Spec)),
	})
	if err != nil {
		return "", false, err
	}
	if ans.Cancelled || ans.Text == "" {
		return "", false, errDeclined
	}
	value = ans.Text
	ans, err = r.Ask(askuser.Question{
		Kind: askuser.KindSingle, Choices: []string{choiceOnce, choiceSave}, Default: choiceOnce,
		Prompt: fmt.Sprintf("**Save the password %s?**\n\nSaved, it is encrypted under your vault passphrase and this exact command "+
			"can use it again without asking, scheduled tasks included.\n\n%s", r.Name, describe(r.Spec)),
	})
	if err != nil {
		return "", false, err
	}
	if ans.Cancelled || len(ans.Selected) == 0 {
		return "", false, errDeclined
	}
	if ans.Selected[0] != choiceSave {
		return value, false, nil
	}
	return value, true, openForSaving(v, r)
}

// waitUnlocked asks for the vault to be unlocked and waits for it. Running late
// is better than not running, so the wait is long; only a cancelled run is an
// error, the caller reports a vault still locked.
func waitUnlocked(ctx context.Context, v *Vault, r Request) error {
	opened := v.Need(r.Name)
	if opened == nil {
		return nil
	}
	if r.OnLocked != nil {
		r.OnLocked()
	}
	t := time.NewTimer(r.UnlockWait)
	defer t.Stop()
	select {
	case <-opened:
	case <-t.C:
	case <-ctx.Done():
		return ctx.Err()
	}
	return nil
}

// approve has the user allow a saved password for one more command, or open a
// locked vault. The passphrase is asked every time, even on an unlocked vault:
// a click could be forged by a program using omnis's local API, the passphrase
// could not.
func approve(v *Vault, r Request, use Use, locked bool) (Entry, error) {
	why := "This command has not used it before. Enter your vault passphrase to allow it, now and later."
	if locked {
		why = "The vault is locked. Enter your vault passphrase to unlock it and allow this command, now and later."
	}
	if err := askPassphrase(r, fmt.Sprintf("**Use the saved password %s?**\n\n%s\n\n%s", r.Name, why, describe(r.Spec)), v.Unlock); err != nil {
		return Entry{}, err
	}
	if err := v.Approve(r.Name, use); err != nil {
		return Entry{}, err
	}
	return v.Get(r.Name)
}

func openForSaving(v *Vault, r Request) error {
	if !v.Exists() {
		return askPassphrase(r, fmt.Sprintf("**Create your password vault**\n\nChoose a passphrase of at least %d characters. "+
			"It encrypts your saved passwords and is stored nowhere: if you forget it, they are lost. "+
			"omnis asks for it after each restart.", MinPassphrase), func(pass string) error {
			if err := CheckPassphrase(pass); err != nil {
				return err
			}
			ans, err := r.Ask(askuser.Question{Kind: askuser.KindText, Password: true, Prompt: "**Type the passphrase again**"})
			if err != nil {
				return err
			}
			if ans.Cancelled {
				return errDeclined
			}
			if ans.Text != pass {
				return errMismatch
			}
			return v.Create(pass)
		})
	}
	// Always asked: replacing a password keeps the commands approved for it.
	return askPassphrase(r, "**Vault passphrase**\n\nEnter it to save this password.", v.Unlock)
}

var errMismatch = errors.New("the two passphrases differ")

// askPassphrase asks until accept takes the answer. Only errors a new answer
// can fix are asked again.
func askPassphrase(r Request, prompt string, accept func(string) error) error {
	var last error
	for i := 0; i < maxTries; i++ {
		p := prompt
		if last != nil {
			p = "⚠ " + strings.ToUpper(last.Error()[:1]) + last.Error()[1:] + ".\n\n" + prompt
		}
		ans, err := r.Ask(askuser.Question{Kind: askuser.KindText, Password: true, Prompt: p})
		if err != nil {
			return err
		}
		if ans.Cancelled || ans.Text == "" {
			return errDeclined
		}
		last = accept(ans.Text)
		if last == nil || !(errors.Is(last, ErrBadPassphrase) || errors.Is(last, errMismatch) || CheckPassphrase(ans.Text) != nil) {
			return last
		}
	}
	return last
}

// describe shows the folder, the exact command and the standard input, each in
// a fence its own text cannot close.
func describe(s Spec) string {
	how := "It answers the command's password prompt."
	parts := []string{"Folder:", fenced(s.Dir), "Command:", fenced(s.Command)}
	if s.Via == ViaStdin {
		how = "It is written to the command's standard input."
		if s.Stdin != "" {
			parts = append(parts, "Standard input:", fenced(s.Stdin))
		}
	}
	return strings.Join(append(parts, how), "\n\n")
}

func fenced(text string) string {
	fence := "```"
	for strings.Contains(text, fence) {
		fence += "`"
	}
	return fence + "\n" + text + "\n" + fence
}

// unattendedError tells the model what a scheduled run could have used, so it
// can call again with the approved command or report what is missing.
func unattendedError(name string, names []string, e Entry, err error) error {
	switch {
	case errors.Is(err, ErrLocked):
		return errors.New("nobody can answer in this run and the password vault is locked: omnis asks the user to unlock it when they open the web UI (needed after each restart); tell them the task did not run")
	case errors.Is(err, ErrNotFound):
		return fmt.Errorf("nobody can answer in this run and no password is saved as %q (saved: %s): the user must run this once in a chat and save it", name, listOr(names, "none"))
	}
	var uses []string
	for _, u := range e.Uses {
		uses = append(uses, fmt.Sprintf("`%s` in %s", u.Command, u.Dir))
	}
	return fmt.Errorf("nobody can answer in this run and %q is not approved for this command. Approved: %s. "+
		"Use one of those exactly; if it is the same command, a script it runs changed since and the user must approve it again in a chat", name, listOr(uses, "none"))
}

func listOr(items []string, none string) string {
	if len(items) == 0 {
		return none
	}
	return strings.Join(items, ", ")
}
