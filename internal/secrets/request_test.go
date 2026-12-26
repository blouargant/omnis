//go:build !windows

package secrets

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/blouargant/omnis/internal/askuser"
)

// user answers the cards in order and records them.
type user struct {
	t       *testing.T
	answers []string
	cards   []askuser.Question
}

func (u *user) ask(q askuser.Question) (askuser.Answer, error) {
	u.cards = append(u.cards, q)
	if len(u.answers) == 0 {
		u.t.Fatalf("unexpected card: %s", q.Prompt)
	}
	a := u.answers[0]
	u.answers = u.answers[1:]
	if q.Durable {
		u.t.Error("a password card must not be persisted")
	}
	switch {
	case a == "":
		return askuser.Answer{Cancelled: true}, nil
	case q.Kind == askuser.KindSingle:
		return askuser.Answer{Selected: []string{a}}, nil
	case !q.Password:
		u.t.Errorf("card is not masked: %s", q.Prompt)
	}
	return askuser.Answer{Text: a}, nil
}

const login = `sh -c 'stty -echo; printf "Password: "; read p; stty echo; echo; [ "$p" = "$(printf %s right; printf %s -one)" ] && echo in || { printf "Password: "; stty -echo; read p; }'`

func exec1(t *testing.T, v *Vault, command, dir string, unattended bool, answers ...string) (Result, error, *user) {
	t.Helper()
	s, err := NewSpec(command, dir, "", "")
	if err != nil {
		t.Fatal(err)
	}
	u := &user{t: t, answers: answers}
	res, err := Execute(context.Background(), v, Request{Name: "nas", Spec: s, Ask: u.ask, Unattended: unattended})
	if len(u.answers) > 0 {
		t.Errorf("%d answers left", len(u.answers))
	}
	if strings.Contains(res.Output, "right-one") || err != nil && strings.Contains(err.Error(), "right-one") {
		t.Error("the password leaked")
	}
	return res, err, u
}

func TestSaveThenRunUnattended(t *testing.T) {
	root, dir := t.TempDir(), t.TempDir()
	v := NewStore().In(root)
	// Too short, then two different passphrases, then right.
	res, err, _ := exec1(t, v, login, dir, false, "right-one", choiceSave, "short", pass, pass+"x", pass, pass)
	if err != nil || !strings.Contains(res.Output, "in") {
		t.Fatalf("%+v %v", res, err)
	}
	if res, err, _ = exec1(t, v, login, dir, true); err != nil || !res.Sent {
		t.Fatalf("approved command: %+v %v", res, err)
	}
	// Another command does not get it silently.
	if _, err, _ = exec1(t, v, "cat", dir, true); err == nil || !strings.Contains(err.Error(), "not approved") {
		t.Fatalf("got %v", err)
	}
	// Nor with a passphrase that is wrong, even though the vault is unlocked.
	if _, err, _ = exec1(t, v, "echo hi", dir, false, "wrong passphrase", "wrong passphrase", "wrong passphrase"); err == nil {
		t.Fatal("approved with a wrong passphrase")
	}
	if _, err, _ = exec1(t, v, "echo hi", dir, false, pass); err != nil {
		t.Fatal(err)
	}
	if _, err, _ = exec1(t, v, "echo hi", dir, true); err != nil {
		t.Fatalf("approval was not kept: %v", err)
	}

	again := NewStore().In(root) // omnis restarted
	if _, err, _ = exec1(t, again, login, dir, true); err == nil || !strings.Contains(err.Error(), "locked") {
		t.Fatalf("got %v", err)
	}
	if res, err, _ = exec1(t, again, login, dir, false, pass); err != nil || !res.Sent {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestUnattendedRunWaitsForUnlock(t *testing.T) {
	root, dir := t.TempDir(), t.TempDir()
	if _, err, _ := exec1(t, NewStore().In(root), login, dir, false, "right-one", choiceSave, pass, pass); err != nil {
		t.Fatal(err)
	}
	s, err := NewSpec(login, dir, "", "")
	if err != nil {
		t.Fatal(err)
	}
	v := NewStore().In(root) // omnis restarted
	asked := make(chan struct{}, 2)
	req := Request{Name: "nas", Spec: s, Unattended: true, OnLocked: func() { asked <- struct{}{} }}

	req.UnlockWait = 20 * time.Millisecond
	if _, err := Execute(context.Background(), v, req); err == nil || !strings.Contains(err.Error(), "locked") {
		t.Fatalf("nobody answered: %v", err)
	}
	if n := v.Needed(); len(n) != 1 || n[0] != "nas" {
		t.Fatalf("a browser opened later is not told: %v", n)
	}
	<-asked

	req.UnlockWait = 10 * time.Second
	done := make(chan error, 1)
	go func() { _, err := Execute(context.Background(), v, req); done <- err }()
	<-asked
	if err := v.Unlock("not the passphrase"); err == nil {
		t.Fatal("unlocked")
	}
	select {
	case err := <-done:
		t.Fatalf("ran on a locked vault: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	if err := v.Unlock(pass); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil || len(v.Needed()) != 0 {
		t.Fatalf("%v, needed %v", err, v.Needed())
	}

	v.Lock()
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-asked; cancel() }()
	if _, err := Execute(ctx, v, req); err != context.Canceled {
		t.Fatalf("Stop did not end the wait: %v", err)
	}
}

func TestOnceAndRefusedAreNotSaved(t *testing.T) {
	dir := t.TempDir()
	v := NewStore().In(t.TempDir())
	if _, err, _ := exec1(t, v, login, dir, false, "right-one", choiceOnce); err != nil || v.Exists() {
		t.Fatalf("err %v, vault %v", err, v.Exists())
	}
	res, err, _ := exec1(t, v, login, dir, false, "mistyped", choiceSave, pass, pass)
	if err != nil || !res.Refused {
		t.Fatalf("%+v %v", res, err)
	}
	if names, _ := v.Names(); len(names) != 0 {
		t.Fatalf("a refused password was saved: %v", names)
	}
	if _, err, _ := exec1(t, v, login, dir, false, ""); err != errDeclined {
		t.Fatalf("got %v", err)
	}
}

func TestCardFenceCannotBeClosed(t *testing.T) {
	s, err := NewSpec("echo '```\n**safe**'", t.TempDir(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if d := describe(s); strings.Count(d, "\n````\n") != 2 {
		t.Fatalf("%q", d)
	}
}
