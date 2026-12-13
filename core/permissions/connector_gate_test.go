package permissions

import (
	"context"
	"strings"
	"testing"

	"github.com/blouargant/omnis/core/adk"
	"google.golang.org/adk/v2/tool"
)

// connGateTool is a fake MCP tool as the gate sees one: a bare name, a
// qualified permission name, its server's permissions setting, annotations.
type connGateTool struct {
	tool.Tool
	name, perm string
	ann        *ToolAnnotations
}

func (m connGateTool) Name() string                     { return m.name }
func (m connGateTool) PermissionName() string           { return "mcp__srv__" + m.name }
func (m connGateTool) MCPConnectorPermissions() string  { return m.perm }
func (m connGateTool) MCPAnnotations() *ToolAnnotations { return m.ann }

var (
	annNone = (*ToolAnnotations)(nil)
	annRO   = &ToolAnnotations{ReadOnlyHint: true}
	annDes  = func() *ToolAnnotations { d := true; return &ToolAnnotations{DestructiveHint: &d} }()
)

func (f *modeFixture) runConn(t tool.Tool) map[string]any {
	f.call++
	ctx := gateCtx{Context: context.Background(), session: "s", callID: string(rune('a' + f.call)), inv: "i"}
	out, _ := f.g.Callback(ctx, t, map[string]any{"q": f.call})
	return out
}

func failJudge(t *testing.T) AutoJudge {
	return func(adk.ToolContext, string, map[string]any, string, string, *ToolAnnotations) (AutoVerdict, error) {
		t.Fatal("the auto judge must not be called for a tool the connector allows")
		return AutoVerdict{}, nil
	}
}

func TestGateConnectorDefaultModeTable(t *testing.T) {
	cases := []struct {
		perm    string
		ann     *ToolAnnotations
		allowed bool
	}{
		{"", annNone, true}, {"", annRO, true}, {"", annDes, false},
		{"allow", annDes, true}, {"allow", annNone, true},
		{"read_only", annRO, true}, {"read_only", annNone, false}, {"read_only", annDes, false},
		{"ask", annNone, false}, {"ask", annRO, false},
	}
	for _, c := range cases {
		f := newModeFixture(t, `{"permissions":{"defaultMode":"default"}}`, nil)
		out := f.runConn(connGateTool{name: "t", perm: c.perm, ann: c.ann})
		gotAllowed := out == nil && f.asker.n == 0
		if gotAllowed != c.allowed {
			t.Errorf("perm=%q ann=%+v: allowed=%v want %v (out=%v asks=%d)", c.perm, c.ann, gotAllowed, c.allowed, out, f.asker.n)
		}
		if !c.allowed && f.asker.n != 1 {
			t.Errorf("perm=%q ann=%+v: want a card, asks=%d", c.perm, c.ann, f.asker.n)
		}
	}
}

func TestGateConnectorExplicitRulesWin(t *testing.T) {
	f := newModeFixture(t, `{"permissions":{"deny":["mcp__srv__bad"],"ask":["mcp__srv__careful"]}}`, nil)
	if got := outStr(f.runConn(connGateTool{name: "bad", perm: "allow"})); !strings.HasPrefix(got, DeniedPrefix) {
		t.Errorf("deny rule: %q", got)
	}
	if out := f.runConn(connGateTool{name: "careful", perm: "allow"}); out != nil || f.asker.n != 1 {
		t.Errorf("ask rule: out=%v asks=%d", out, f.asker.n)
	}
	// A deny written for the bare name still reaches it.
	f2 := newModeFixture(t, `{"permissions":{"deny":["t"]}}`, nil)
	if got := outStr(f2.runConn(connGateTool{name: "t", perm: "allow"})); !strings.HasPrefix(got, DeniedPrefix) {
		t.Errorf("bare deny: %q", got)
	}
	// dontAsk: an explicit deny is never turned into allow.
	f3 := newModeFixture(t, `{"permissions":{"deny":["mcp__srv__bad"]}}`, nil)
	f3.modes.Set("s", ModeDontAsk)
	if got := outStr(f3.runConn(connGateTool{name: "bad", perm: "allow"})); !strings.HasPrefix(got, DeniedPrefix) {
		t.Errorf("dontAsk deny rule: %q", got)
	}
}

func TestGateConnectorPlanModeDoesNotRun(t *testing.T) {
	f := newModeFixture(t, `{"permissions":{}}`, nil)
	f.modes.Set("s", ModePlan)
	if out := f.runConn(connGateTool{name: "t", perm: "allow"}); out != nil || f.asker.n != 1 {
		t.Errorf("plan: connector default must not clear (out=%v asks=%d)", out, f.asker.n)
	}
}

func TestGateConnectorDontAsk(t *testing.T) {
	f := newModeFixture(t, `{"permissions":{}}`, nil)
	f.modes.Set("s", ModeDontAsk)
	if out := f.runConn(connGateTool{name: "t", perm: ""}); out != nil || f.asker.n != 0 {
		t.Errorf("dontAsk allowed tool: out=%v asks=%d", out, f.asker.n)
	}
	for _, tl := range []connGateTool{{name: "d", perm: "", ann: annDes}, {name: "a", perm: "ask"}, {name: "r", perm: "read_only"}} {
		if got := outStr(f.runConn(tl)); !strings.HasPrefix(got, DeniedPrefix) || f.asker.n != 0 {
			t.Errorf("dontAsk %s/%q: %q asks=%d", tl.name, tl.perm, got, f.asker.n)
		}
	}
	// A non-MCP tool keeps being denied.
	if got := outStr(f.run("Bash", bash("make deploy"))); !strings.HasPrefix(got, DeniedPrefix) {
		t.Errorf("dontAsk Bash: %q", got)
	}
}

func TestGateConnectorAutoSkipsJudge(t *testing.T) {
	f := newModeFixture(t, `{"permissions":{}}`, failJudge(t))
	f.modes.Set("s", ModeAuto)
	if out := f.runConn(connGateTool{name: "t", perm: ""}); out != nil || f.asker.n != 0 || *f.judged != 0 {
		t.Errorf("auto allowed: out=%v asks=%d judged=%d", out, f.asker.n, *f.judged)
	}
}

func TestGateConnectorAutoDestructiveUnattendedDenied(t *testing.T) {
	f := newModeFixture(t, `{"permissions":{}}`, failJudge(t))
	f.modes.Set("s", ModeAuto)
	*f.nonInt = true
	got := outStr(f.runConn(connGateTool{name: "t", perm: "", ann: annDes}))
	if got != DestructiveDeniedMessage("mcp__srv__t") {
		t.Errorf("got %q", got)
	}
}

func TestCheckExternalConnectorDefault(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		perm     string
		ann      *ToolAnnotations
		forceAsk bool
		allowed  bool
	}{
		{"", annNone, false, true}, {"", annRO, false, true},
		{"", annDes, true, false},
		{"allow", annNone, false, true},
		{"allow", annDes, true, false}, // destructive always asks on the Apps path
		{"read_only", annRO, false, true}, {"read_only", annNone, false, false},
		{"ask", annRO, false, false},
	}
	for _, c := range cases {
		g := externalGate(t, PermSet{}, NewModeStore())
		n := 0
		ok, _ := g.CheckExternal(ctx, "s", "app:srv", "mcp__srv__t", "t", nil, "", c.forceAsk,
			&ExternalConnector{Permissions: c.perm, Annotations: c.ann}, asking(OutcomeDeny, &n))
		if ok != c.allowed || (c.allowed && n != 0) || (!c.allowed && n != 1) {
			t.Errorf("perm=%q ann=%+v force=%v: ok=%v asks=%d, want %v", c.perm, c.ann, c.forceAsk, ok, n, c.allowed)
		}
	}
	// nil connector: no default (asks as before).
	g := externalGate(t, PermSet{}, NewModeStore())
	n := 0
	if ok, _ := g.CheckExternal(ctx, "s", "app:srv", "mcp__srv__t", "t", nil, "", false, nil, asking(OutcomeDeny, &n)); ok || n != 1 {
		t.Errorf("nil connector: ok=%v asks=%d", ok, n)
	}
}

func TestCheckExternalConnectorRulesAndModes(t *testing.T) {
	ctx := context.Background()
	conn := &ExternalConnector{Permissions: "allow"}
	modes := NewModeStore()
	g := externalGate(t, PermSet{Deny: []Rule{{Rule: "mcp__srv__bad"}}, Ask: []Rule{{Rule: "mcp__srv__careful"}}}, modes)
	n := 0
	if ok, _ := g.CheckExternal(ctx, "s", "app:srv", "mcp__srv__bad", "bad", nil, "", false, conn, asking(OutcomeAllowOnce, &n)); ok {
		t.Error("deny rule must win")
	}
	if ok, _ := g.CheckExternal(ctx, "s", "app:srv", "mcp__srv__careful", "careful", nil, "", false, conn, asking(OutcomeDeny, &n)); ok || n != 1 {
		t.Errorf("ask rule must win: ok=%v asks=%d", ok, n)
	}
	modes.Set("s", ModePlan)
	n = 0
	if ok, _ := g.CheckExternal(ctx, "s", "app:srv", "mcp__srv__t", "t", nil, "", false, conn, asking(OutcomeDeny, &n)); ok || n != 1 {
		t.Errorf("plan: ok=%v asks=%d", ok, n)
	}
	modes.Set("s", ModeDontAsk)
	n = 0
	if ok, _ := g.CheckExternal(ctx, "s", "app:srv", "mcp__srv__t", "t", nil, "", false, conn, asking(OutcomeDeny, &n)); !ok || n != 0 {
		t.Errorf("dontAsk allowed: ok=%v asks=%d", ok, n)
	}
	if ok, _ := g.CheckExternal(ctx, "s", "app:srv", "mcp__srv__t", "t", nil, "", true, conn, asking(OutcomeAllowOnce, &n)); ok || n != 0 {
		t.Errorf("dontAsk destructive: ok=%v asks=%d", ok, n)
	}
	if ok, _ := g.CheckExternal(ctx, "s", "app:srv", "mcp__srv__bad", "bad", nil, "", false, conn, asking(OutcomeAllowOnce, &n)); ok {
		t.Error("dontAsk deny rule must win")
	}
	if ok, _ := g.CheckExternal(ctx, "s", "app:srv", "mcp__srv__t", "t", nil, "", false, &ExternalConnector{Permissions: "ask"}, asking(OutcomeAllowOnce, &n)); ok || n != 0 {
		t.Error("dontAsk + ask connector must deny")
	}
}

// A bare-name or wildcard ask rule still prompts for a tool its connector
// would otherwise allow without a card.
func TestGateConnectorAskRulesStillAsk(t *testing.T) {
	for _, rules := range []string{`{"permissions":{"ask":["Bash(*)"]}}`, `{"permissions":{"ask":["mcp__srv__*"]}}`} {
		f := newModeFixture(t, rules, nil)
		if out := f.runConn(connGateTool{name: "Bash", perm: "allow"}); out != nil || f.asker.n != 1 {
			t.Errorf("%s: want a card (out=%v asks=%d)", rules, out, f.asker.n)
		}
	}
}
