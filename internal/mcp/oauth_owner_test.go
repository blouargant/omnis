package mcp

import (
	"context"
	"strings"
	"testing"
	"time"
)

// With an owner resolver installed, a session it cannot map is refused: its
// calls must never fall back to the shared root's token.
func TestUnknownOwnerRefused(t *testing.T) {
	fx := newOAuthFixture(t, "")
	fx.signIn(t, "alice")
	SetOwnerResolver(func(sid string) string {
		if sid == "sess-alice" {
			return "alice"
		}
		return ""
	})
	list := fx.tools(t, "alice")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	ghost := ctxOnly{ctx: ctx, sid: "sess-ghost", callID: "call-ghost"}

	ghostList, err := fx.h.Toolset.Tools(ghost)
	if err != nil || len(ghostList) != 1 || ghostList[0].Name() != "connect_srv" {
		t.Fatalf("ghost listing = %v, %v; want the placeholder", toolNames(ghostList), err)
	}
	if _, err := runnable(t, list, "whoami").Run(ghost, map[string]any{}); err == nil || !strings.Contains(err.Error(), "cannot identify the user") {
		t.Fatalf("ghost call err = %v", err)
	}
	if _, err := runnable(t, ghostList, "connect_srv").Run(ghost, map[string]any{}); err == nil || !strings.Contains(err.Error(), "cannot identify the user") {
		t.Fatalf("ghost connect err = %v", err)
	}
	if n := len(fx.reg.Pending("sess-ghost")); n != 0 {
		t.Fatalf("%d cards raised for an unknown owner", n)
	}
}
