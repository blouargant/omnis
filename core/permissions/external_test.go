package permissions

import (
	"context"
	"testing"

	"github.com/blouargant/omnis/core/adk"
)

func externalGate(t *testing.T, ps PermSet, modes *ModeStore) *Gate {
	t.Helper()
	cfg := &Config{Permissions: ps}
	cfg.compile()
	g, err := NewGate(PluginConfig{Source: &Static{C: cfg}, Asker: extDenyAsker{}, Modes: modes})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

type extDenyAsker struct{}

func (extDenyAsker) Ask(_ adk.ToolContext, _, _, _ string) AskOutcome { return OutcomeDeny }

func asking(out AskOutcome, n *int) func(string, string) AskOutcome {
	return func(string, string) AskOutcome { *n++; return out }
}

func TestCheckExternalRulesAndKeys(t *testing.T) {
	ps := PermSet{
		Deny:  []Rule{{Rule: "mcp__srv__bad"}},
		Allow: []Rule{{Rule: "mcp__srv__ok"}},
	}
	g := externalGate(t, ps, NewModeStore())
	ctx := context.Background()
	n := 0

	if ok, _ := g.CheckExternal(ctx, "s1", "app:srv", "mcp__srv__bad", "", nil, "", false, nil, asking(OutcomeAllowOnce, &n)); ok || n != 0 {
		t.Fatalf("deny rule: ok=%v asks=%d", ok, n)
	}
	if ok, _ := g.CheckExternal(ctx, "s1", "app:srv", "mcp__srv__ok", "", nil, "", false, nil, asking(OutcomeDeny, &n)); !ok || n != 0 {
		t.Fatalf("allow rule: ok=%v asks=%d", ok, n)
	}
	// Destructive asks even over an allow rule.
	if ok, _ := g.CheckExternal(ctx, "s1", "app:srv", "mcp__srv__ok", "", nil, "", true, nil, asking(OutcomeDeny, &n)); ok || n != 1 {
		t.Fatalf("forceAsk: ok=%v asks=%d", ok, n)
	}
	// Default ask, granted for the session under the app key.
	n = 0
	if ok, _ := g.CheckExternal(ctx, "s1", "app:srv", "mcp__srv__t", "", nil, "", false, nil, asking(OutcomeAllowToolSession, &n)); !ok || n != 1 {
		t.Fatalf("first ask: ok=%v asks=%d", ok, n)
	}
	if ok, _ := g.CheckExternal(ctx, "s1", "app:srv", "mcp__srv__t", "", map[string]any{"x": 1}, "", false, nil, asking(OutcomeDeny, &n)); !ok || n != 1 {
		t.Fatalf("session grant not reused: ok=%v asks=%d", ok, n)
	}
	// Another key does not see it, nor does the agent-side cache.
	if ok, _ := g.CheckExternal(ctx, "s1", "app:other", "mcp__srv__t", "", nil, "", false, nil, asking(OutcomeDeny, &n)); ok || n != 2 {
		t.Fatalf("other key: ok=%v asks=%d", ok, n)
	}
	if g.cache.hasTool("s1", "mcp__srv__t") {
		t.Fatal("app grant leaked into the agent's tool grants")
	}
	// A hook allow clears the default ask only.
	cleared := WithDefaultAskCleared(ctx)
	if ok, _ := g.CheckExternal(cleared, "s2", "app:srv", "mcp__srv__u", "", nil, "", false, nil, asking(OutcomeDeny, &n)); !ok || n != 2 {
		t.Fatalf("cleared default ask: ok=%v asks=%d", ok, n)
	}
	if ok, _ := g.CheckExternal(cleared, "s2", "app:srv", "mcp__srv__u", "", nil, "", true, nil, asking(OutcomeDeny, &n)); ok || n != 3 {
		t.Fatalf("cleared but destructive: ok=%v asks=%d", ok, n)
	}
}

func TestCheckExternalModes(t *testing.T) {
	modes := NewModeStore()
	g := externalGate(t, PermSet{Deny: []Rule{{Rule: "mcp__srv__bad"}}}, modes)
	ctx := context.Background()
	n := 0

	modes.Set("s", ModeBypass)
	if ok, _ := g.CheckExternal(ctx, "s", "app:srv", "mcp__srv__t", "", nil, "", true, nil, asking(OutcomeDeny, &n)); !ok || n != 0 {
		t.Fatalf("bypass: ok=%v asks=%d", ok, n)
	}
	if ok, _ := g.CheckExternal(ctx, "s", "app:srv", "mcp__srv__bad", "", nil, "", false, nil, asking(OutcomeAllowOnce, &n)); ok {
		t.Fatal("bypass must not beat a deny rule")
	}
	modes.Set("s", ModeDontAsk)
	if ok, _ := g.CheckExternal(ctx, "s", "app:srv", "mcp__srv__t", "", nil, "", false, nil, asking(OutcomeAllowOnce, &n)); ok || n != 0 {
		t.Fatalf("dontAsk: ok=%v asks=%d", ok, n)
	}
	modes.Set("s", ModeAuto)
	if ok, _ := g.CheckExternal(ctx, "s", "app:srv", "mcp__srv__t", "", nil, "", false, nil, asking(OutcomeDeny, &n)); ok || n != 1 {
		t.Fatalf("auto asks: ok=%v asks=%d", ok, n)
	}
}

func TestCheckExternalNonInteractiveRefuses(t *testing.T) {
	cfg := &Config{}
	cfg.compile()
	g, err := NewGate(PluginConfig{Source: &Static{C: cfg}, Asker: extDenyAsker{}, NonInteractive: func() bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	if ok, _ := g.CheckExternal(context.Background(), "s", "app:srv", "mcp__srv__t", "", nil, "", false, nil, asking(OutcomeAllowOnce, &n)); ok || n != 0 {
		t.Fatalf("non-interactive: ok=%v asks=%d", ok, n)
	}
}

// dontAsk never shows a card: a destructive tool, even with an allow rule,
// is denied instead of asked.
func TestCheckExternalDontAskDeniesDestructive(t *testing.T) {
	modes := NewModeStore()
	g := externalGate(t, PermSet{Allow: []Rule{{Rule: "mcp__srv__ok"}}}, modes)
	modes.Set("s", ModeDontAsk)
	n := 0
	ok, reason := g.CheckExternal(context.Background(), "s", "app:srv", "mcp__srv__ok", "", nil, "", true, nil, asking(OutcomeAllowOnce, &n))
	if ok || n != 0 {
		t.Fatalf("dontAsk + destructive: ok=%v asks=%d reason=%q", ok, n, reason)
	}
	// the allow rule still allows the non-destructive call
	if ok, _ := g.CheckExternal(context.Background(), "s", "app:srv", "mcp__srv__ok", "", nil, "", false, nil, asking(OutcomeDeny, &n)); !ok || n != 0 {
		t.Fatalf("dontAsk + allow rule: ok=%v asks=%d", ok, n)
	}
}
