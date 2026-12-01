package mcp

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A sign-in started ahead of time from the UI and then abandoned (its link
// never opened) must not hold the owner's agent calls: a tool call raises its
// own card at once and the UI sign-in ends as superseded.
func TestToolCallSupersedesAbandonedStartAhead(t *testing.T) {
	fx := newOAuthFixture(t, "")
	links := make(chan string, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ctx = WithSignInNotify(ctx, func(p string) { links <- p })
	ahead := make(chan error, 1)
	go func() { ahead <- fx.pool.Connect(ctx, "srv", "alice") }()
	select {
	case <-links: // the user got a link and never opened it
	case <-time.After(10 * time.Second):
		t.Fatal("no sign-in link")
	}

	call := fx.goRun(t, "alice", "connect_srv")
	// The agent's call shows its own card promptly…
	waitQuestions(t, fx.reg, "sess-alice", 1)
	// …and the abandoned UI sign-in ends.
	select {
	case err := <-ahead:
		if !errors.Is(err, ErrSignInSuperseded) {
			t.Fatalf("start-ahead Connect: %v, want ErrSignInSuperseded", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("start-ahead Connect still running")
	}
	fx.completeSignIn(t, "alice")
	if r := waitResult(t, call, 10*time.Second); r.err != nil || r.out["output"] != connectedText {
		t.Fatalf("connect_srv = %v, %v", r.out, r.err)
	}
	if got := toolNames(fx.tools(t, "alice")); !isRealList(got) {
		t.Fatalf("tools = %v", got)
	}
}

// A sign-in started ahead of time and completed leaves a token that the
// owner's next call uses: the UI connection is separate from the owner's.
func TestStartAheadTokenServesLaterCalls(t *testing.T) {
	fx := newOAuthFixture(t, "")
	links := make(chan string, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ctx = WithSignInNotify(ctx, func(p string) { links <- p })
	done := make(chan error, 1)
	go func() { done <- fx.pool.Connect(ctx, "srv", "alice") }()
	link := <-links
	authURL, err := fx.signIns.Start(idFromLink(t, link), "alice")
	if err != nil {
		t.Fatal(err)
	}
	code, state := fx.f.authorizeAs(t, authURL, "alice")
	if _, err := fx.signIns.Complete(state, code, "", "alice"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("Connect: %v", err)
	}
	r := waitResult(t, fx.goRun(t, "alice", "whoami"), 10*time.Second)
	if r.err != nil {
		t.Fatalf("whoami: %v", r.err)
	}
	if n := len(fx.reg.Pending("sess-alice")); n != 0 {
		t.Fatalf("%d questions raised after a completed UI sign-in", n)
	}
}

// Clicking Connect again after abandoning the first link replaces the first
// UI sign-in instead of waiting for it to expire.
func TestNewStartAheadSupersedesUnopenedOne(t *testing.T) {
	fx := newOAuthFixture(t, "")
	start := func() (chan string, chan error) {
		links := make(chan string, 1)
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		t.Cleanup(cancel)
		ctx = WithSignInNotify(ctx, func(p string) { links <- p })
		done := make(chan error, 1)
		go func() { done <- fx.pool.Connect(ctx, "srv", "alice") }()
		return links, done
	}
	links1, done1 := start()
	<-links1
	if fx.signIns.Pending("alice", "srv") {
		t.Fatal("an unopened UI sign-in counts as pending")
	}
	links2, done2 := start()
	var link2 string
	select {
	case link2 = <-links2:
	case <-time.After(10 * time.Second):
		t.Fatal("second click got no link")
	}
	if err := <-done1; !errors.Is(err, ErrSignInSuperseded) {
		t.Fatalf("first Connect: %v", err)
	}
	authURL, err := fx.signIns.Start(idFromLink(t, link2), "alice")
	if err != nil {
		t.Fatal(err)
	}
	code, state := fx.f.authorizeAs(t, authURL, "alice")
	if _, err := fx.signIns.Complete(state, code, "", "alice"); err != nil {
		t.Fatal(err)
	}
	if err := <-done2; err != nil {
		t.Fatalf("second Connect: %v", err)
	}
}
