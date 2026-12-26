package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"

	"github.com/blouargant/omnis/core/adk"
	"github.com/blouargant/omnis/core/permissions"
	fstools "github.com/blouargant/omnis/core/tools"
	"github.com/blouargant/omnis/internal/askuser"
	mcpcfg "github.com/blouargant/omnis/internal/mcp"
	"github.com/blouargant/omnis/internal/paths"
	"github.com/blouargant/omnis/internal/secrets"
)

// secretDeps is what run_with_secret needs from the infrastructure. Process-wide
// like the settings confirmer: the vaults and the ask-user registry are, and
// both survive hot-reload.
type secretDeps struct {
	store *secrets.Store
	reg   *askuser.Registry
}

var secretToolDeps atomic.Pointer[secretDeps]

// vaultUnlockWait is how long a scheduled run waits for the user to unlock the
// vault before it reports that it could not run.
const vaultUnlockWait = time.Hour

var vaultLockedHook atomic.Pointer[func(sessionID string)]

// SetVaultLockedHook installs the server's notifier, called when an unattended
// run in a session needs the locked vault. Nil: such a run fails at once.
func SetVaultLockedHook(f func(sessionID string)) {
	if f == nil {
		vaultLockedHook.Store(nil)
		return
	}
	vaultLockedHook.Store(&f)
}

type scheduledJobKey struct{}

// WithScheduledJob marks ctx as a run of a scheduled job, so the passwords it
// asks for are reported to the hook of SetScheduledSecretHook.
func WithScheduledJob(ctx context.Context, jobID string) context.Context {
	return context.WithValue(ctx, scheduledJobKey{}, jobID)
}

var scheduledSecretHook atomic.Pointer[func(jobID, secret string)]

// SetScheduledSecretHook installs what records which passwords a job uses.
func SetScheduledSecretHook(f func(jobID, secret string)) {
	if f == nil {
		scheduledSecretHook.Store(nil)
		return
	}
	scheduledSecretHook.Store(&f)
}

func noteScheduledSecret(ctx context.Context, secret string) {
	id, _ := ctx.Value(scheduledJobKey{}).(string)
	if f := scheduledSecretHook.Load(); f != nil && id != "" && secrets.ValidName(secret) {
		(*f)(id, secret)
	}
}

type runWithSecretIn struct {
	Command        string `json:"command"`
	Secret         string `json:"secret"`
	Via            string `json:"via,omitempty"`
	Stdin          string `json:"stdin,omitempty"`
	Cwd            string `json:"cwd,omitempty"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty"`
	Replace        bool   `json:"replace,omitempty"`
}

type runWithSecretOut struct {
	Output   string `json:"output,omitempty"`
	ExitCode int    `json:"exit_code"`
	Note     string `json:"note,omitempty"`
	Error    string `json:"error,omitempty"`
}

const runWithSecretDescription = "Run a command that needs a password you never see: omnis asks the user for it (masked) or takes it from their encrypted vault, " +
	"gives it to the command and hides it from the output. Never ask for a password with AskUserQuestion or in the chat, and never put one in a command.\n" +
	"`secret` is a short name for the password (e.g. \"nas-backup\"); reuse the same name for the same password. " +
	"`command` runs without a shell: no pipes, redirections or variables, unless you run sh -c '…'. " +
	"`via`: \"prompt\" (default) answers the program's own password prompt (sudo, ssh, scp, psql…); \"stdin\" writes the password to standard input, " +
	"alone or inside `stdin` at " + secrets.Placeholder + " (e.g. curl -K - with stdin 'user = \"bob:" + secrets.Placeholder + "\"').\n" +
	"The user may save the password for this exact command and `cwd`, which a scheduled task can then repeat without them: keep both identical from one run to the next. " +
	"`replace` asks for a new password when the saved one was refused."

func newRunWithSecretTool(d *secretDeps) tool.Tool {
	t, err := functiontool.New(functiontool.Config{
		Name:        permissions.SecretCommandTool,
		Description: runWithSecretDescription,
	}, func(tc adk.ToolContext, in runWithSecretIn) (runWithSecretOut, error) {
		res, err := runWithSecret(tc, d, in)
		if err != nil {
			return runWithSecretOut{Output: res.Output, ExitCode: -1, Error: err.Error()}, nil
		}
		return runWithSecretOut{Output: res.Output, ExitCode: res.ExitCode, Note: secretNote(res)}, nil
	})
	if err != nil {
		panic(fmt.Errorf("build %s tool: %w", permissions.SecretCommandTool, err))
	}
	return t
}

func runWithSecret(tc adk.ToolContext, d *secretDeps, in runWithSecretIn) (secrets.Result, error) {
	if b, blocked := fstools.SafetyFloorBlock(in.Command); blocked {
		return secrets.Result{}, fmt.Errorf(fstools.SafetyFloorBlockedPrefix+" (%q)", b)
	}
	sid := realSessionID(tc)
	root, err := secretsRoot(sid)
	if err != nil {
		return secrets.Result{}, err
	}
	dir := in.Cwd
	if dir == "" {
		dir = fstools.CwdForContext(tc)
	}
	spec, err := secrets.NewSpec(in.Command, dir, in.Via, in.Stdin)
	if err != nil {
		return secrets.Result{}, err
	}
	name := strings.TrimSpace(in.Secret)
	noteScheduledSecret(tc, name)
	unattended := mcpcfg.Unattended(tc)
	wait := vaultUnlockWait
	if askuser.NonInteractive() || vaultLockedHook.Load() == nil {
		wait = 0 // no surface to ask on
	}
	return secrets.Execute(tc, d.store.In(root), secrets.Request{
		Name:       name,
		Spec:       spec,
		Timeout:    time.Duration(in.TimeoutSeconds) * time.Second,
		Replace:    in.Replace,
		Env:        fstools.ShellEnvFrom(tc),
		Unattended: d.reg == nil || askuser.NonInteractive() || unattended,
		UnlockWait: wait,
		OnLocked: func() {
			if f := vaultLockedHook.Load(); f != nil {
				(*f)(sid)
			}
		},
		Ask: func(q askuser.Question) (askuser.Answer, error) {
			q.Agent = tc.AgentName()
			return d.reg.Ask(tc, sid, q)
		},
	})
}

// secretsRoot is the state root holding the vault of the session's owner.
func secretsRoot(sessionID string) (string, error) {
	root, perUser := collectionRootResolved(sessionID)
	switch {
	case root != "":
		return root, nil
	case perUser:
		return "", errors.New("cannot tell which user this session belongs to")
	}
	return paths.ConfigWriteDir(), nil
}

func secretNote(r secrets.Result) string {
	switch {
	case r.Refused:
		return "The command asked for the password again: it was refused. If it was a saved one, call again with replace=true; do not retry otherwise, the account could be locked."
	case r.Echoing:
		return "The command shows what is typed at its prompt, so the password was not sent. Use via \"stdin\" if the program can read it there."
	case r.TimedOut:
		return "The command was stopped at its time limit."
	case !r.Sent:
		return "The command never asked for a password, so none was sent."
	}
	return ""
}
