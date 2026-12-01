package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"

	"github.com/blouargant/omnis/internal/askuser"
	mcpcfg "github.com/blouargant/omnis/internal/mcp"
)

func TestSignInDisabledFor(t *testing.T) {
	for kind, want := range map[string]bool{
		"mailbox": true, "background": true, "spawn_result": true, "schedule": true, "loop": true, "a2a": true,
		"interactive": false, "spawn_task": false, "resume": false,
	} {
		if got := signInDisabledFor(kind); got != want {
			t.Errorf("%s: got %v want %v", kind, got, want)
		}
	}
}

// signInOutcome runs an OAuth fetcher inside a tool call under ctx and returns
// its error (a question-mode card waits, so the run is bounded).
func signInOutcome(ctx context.Context) error {
	s := mcpcfg.NewSignIns(askuser.NewRegistry())
	ctx, cancel := context.WithTimeout(mcpcfg.ToolCallContextForTest(ctx), 100*time.Millisecond)
	defer cancel()
	_, err := s.Fetcher("alice", "gh", "s1", "")(ctx, &auth.AuthorizationArgs{URL: "https://idp.example/authorize?state=st"})
	return err
}

// An unattended injected turn refuses a sign-in at once; an attended one asks
// (and here times out waiting on the card).
func TestInjectedTurnContextRefusesSignIn(t *testing.T) {
	ctx := injectedTurnContext(context.Background(), injectOpts{NoSignIn: true}, false)
	if err := signInOutcome(ctx); !errors.Is(err, mcpcfg.ErrNonInteractive) {
		t.Fatalf("unattended turn: err = %v, want ErrNonInteractive", err)
	}
	ctx = injectedTurnContext(context.Background(), injectOpts{}, false)
	if err := signInOutcome(ctx); errors.Is(err, mcpcfg.ErrNonInteractive) {
		t.Fatalf("attended turn refused: %v", err)
	}
}

// The inbound A2A turn is unattended too.
func TestA2ATurnContextRefusesSignIn(t *testing.T) {
	if err := signInOutcome(a2aTurnContext(context.Background(), "s1", "hi")); !errors.Is(err, mcpcfg.ErrNonInteractive) {
		t.Fatalf("a2a turn: err = %v, want ErrNonInteractive", err)
	}
}
