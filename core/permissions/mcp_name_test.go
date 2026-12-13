package permissions

import (
	"bytes"
	"context"
	"log"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blouargant/omnis/core/adk"
)

// mcpGateTool is an agent's MCP tool: the model calls it by its bare name, and
// it reports its permission name mcp__<server>__<tool>.
type mcpGateTool struct {
	gateTool
	perm string
}

func (m mcpGateTool) PermissionName() string { return m.perm }

func mcpTool(server, name string) mcpGateTool {
	return mcpGateTool{gateTool: gateTool{name: name}, perm: "mcp__" + server + "__" + name}
}

func mcpCtx(call string) gateCtx {
	return gateCtx{Context: context.Background(), session: "s", callID: call, inv: "i1"}
}

// recAsker records the tool label of each card and answers with out.
type recAsker struct {
	out   AskOutcome
	tools []string
}

func (a *recAsker) Ask(_ adk.ToolContext, tool, _, _ string) AskOutcome {
	a.tools = append(a.tools, tool)
	return a.out
}

func TestPermissionNameOf(t *testing.T) {
	if got := PermissionName(mcpTool("srv", "t")); got != "mcp__srv__t" {
		t.Errorf("mcp tool: %q", got)
	}
	if got := PermissionName(gateTool{name: "Bash"}); got != "Bash" {
		t.Errorf("Bash: %q", got)
	}
	if got := PermissionName(gateTool{name: "a2a_peer"}); got != "a2a_peer" {
		t.Errorf("a2a: %q", got)
	}
}

func TestQualifiedAllowRuleCoversAgentMCPCall(t *testing.T) {
	cfg := cfgFromJSON(t, `{"permissions":{"allow":["mcp__srv__t"],"defaultMode":"default"}}`)
	a := &countAsker{}
	g, _ := NewGate(PluginConfig{Source: &Static{C: cfg}, Asker: a})
	if out, _ := g.Callback(mcpCtx("c"), mcpTool("srv", "t"), map[string]any{}); out != nil || a.n != 0 {
		t.Fatalf("allow mcp__srv__t must cover the agent's call of t: out=%v asks=%d", out, a.n)
	}
	// Server form and wildcard too.
	cfg = cfgFromJSON(t, `{"permissions":{"allow":["mcp__srv"],"defaultMode":"default"}}`)
	g, _ = NewGate(PluginConfig{Source: &Static{C: cfg}, Asker: a})
	if out, _ := g.Callback(mcpCtx("c"), mcpTool("srv", "t"), map[string]any{}); out != nil || a.n != 0 {
		t.Fatalf("allow mcp__srv must cover the agent's call: out=%v asks=%d", out, a.n)
	}
}

func TestQualifiedDenyRuleBlocksAgentAndApp(t *testing.T) {
	cfg := cfgFromJSON(t, `{"permissions":{"deny":["mcp__srv__t"],"defaultMode":"bypassPermissions"}}`)
	a := &countAsker{}
	g, _ := NewGate(PluginConfig{Source: &Static{C: cfg}, Asker: a})
	out, _ := g.Callback(mcpCtx("c"), mcpTool("srv", "t"), map[string]any{})
	if out == nil || !strings.HasPrefix(out["output"].(string), DeniedPrefix+" mcp__srv__t") {
		t.Fatalf("agent call must be denied under its qualified name: %v", out)
	}
	n := 0
	if ok, _ := g.CheckExternal(context.Background(), "s", "app:srv", "mcp__srv__t", "t", nil, "", false, nil, asking(OutcomeAllowOnce, &n)); ok {
		t.Fatal("app call must be denied too")
	}
}

func TestAgentCardShowsQualifiedName(t *testing.T) {
	cfg := cfgFromJSON(t, `{"permissions":{"defaultMode":"default"}}`)
	a := &recAsker{out: OutcomeDeny}
	g, _ := NewGate(PluginConfig{Source: &Static{C: cfg}, Asker: a})
	g.Callback(mcpCtx("c"), mcpTool("srv", "t"), map[string]any{})
	if len(a.tools) != 1 || a.tools[0] != "mcp__srv__t" {
		t.Fatalf("card tool label = %v, want mcp__srv__t", a.tools)
	}
}

func TestAllowAlwaysFromAgentCardCoversAppCall(t *testing.T) {
	path := filepath.Join(t.TempDir(), "permissions.json")
	cfg := cfgFromJSON(t, `{"permissions":{"defaultMode":"default"}}`)
	a := &recAsker{out: OutcomeAllowAlways}
	g, _ := NewGate(PluginConfig{Source: &Static{C: cfg}, Asker: a, UserConfigPath: path})
	args := map[string]any{"n": 1}
	if out, _ := g.Callback(mcpCtx("c"), mcpTool("srv", "t"), args); out != nil {
		t.Fatalf("allow always: %v", out)
	}
	saved, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	// R23: exact arguments, under the qualified name.
	if len(saved.Permissions.Allow) != 1 || saved.Permissions.Allow[0].Regex == "" ||
		!strings.HasPrefix(saved.Permissions.Allow[0].Regex, "^mcp__srv__t ") {
		t.Fatalf("persisted rule = %+v, want an exact-probe regex on mcp__srv__t", saved.Permissions.Allow)
	}
	ca := &countAsker{}
	g2, _ := NewGate(PluginConfig{Source: &Static{C: saved}, Asker: ca})
	// Same arguments: covered for the agent (new session, no cache) and the app.
	if out, _ := g2.Callback(gateCtx{Context: context.Background(), session: "s2", callID: "c", inv: "i"}, mcpTool("srv", "t"), map[string]any{"n": 1}); out != nil || ca.n != 0 {
		t.Fatalf("agent call with the same args must be covered: out=%v asks=%d", out, ca.n)
	}
	n := 0
	if ok, why := g2.CheckExternal(context.Background(), "s3", "app:srv", "mcp__srv__t", "t", map[string]any{"n": 1}, "", false, nil, asking(OutcomeDeny, &n)); !ok || n != 0 {
		t.Fatalf("app call with the same args must be covered: ok=%v n=%d why=%s", ok, n, why)
	}
	// Other arguments: still asks on both paths.
	g2.Callback(gateCtx{Context: context.Background(), session: "s4", callID: "c", inv: "i"}, mcpTool("srv", "t"), map[string]any{"n": 2})
	if ca.n != 1 {
		t.Fatalf("agent call with other args must ask, asks=%d", ca.n)
	}
	if ok, _ := g2.CheckExternal(context.Background(), "s5", "app:srv", "mcp__srv__t", "t", map[string]any{"n": 2}, "", false, nil, asking(OutcomeDeny, &n)); ok || n != 1 {
		t.Fatalf("app call with other args must ask: ok=%v n=%d", ok, n)
	}
}

func TestBareNameRuleStillMatchesMCPToolAndLogsOnce(t *testing.T) {
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(prev)
	bareRuleLogged.Clear()

	cfg := cfgFromJSON(t, `{"permissions":{"allow":["legacy_tool"],"defaultMode":"default"}}`)
	a := &countAsker{}
	g, _ := NewGate(PluginConfig{Source: &Static{C: cfg}, Asker: a})
	for i := 0; i < 3; i++ {
		if out, _ := g.Callback(mcpCtx("c"), mcpTool("srv", "legacy_tool"), map[string]any{"i": i}); out != nil || a.n != 0 {
			t.Fatalf("bare-name rule must still match: out=%v asks=%d", out, a.n)
		}
	}
	if got := strings.Count(buf.String(), `rule "legacy_tool" matched`); got != 1 {
		t.Fatalf("want one log line naming the rule, got %d: %q", got, buf.String())
	}
	if !strings.Contains(buf.String(), "mcp__srv__legacy_tool") {
		t.Errorf("log should name the qualified form: %q", buf.String())
	}
	// R25a: never on the app path, which had no bare-name allow before.
	n := 0
	if ok, _ := g.CheckExternal(context.Background(), "s", "app:srv", "mcp__srv__legacy_tool", "legacy_tool", nil, "", false, nil, asking(OutcomeDeny, &n)); ok || n != 1 {
		t.Fatalf("a bare allow must not let an app call through: ok=%v asks=%d", ok, n)
	}
}

func TestBareNameLegacyRegexRuleStillMatches(t *testing.T) {
	// A rule persisted by an older build from an agent's card: exact probe on
	// the bare name.
	cfg := cfgFromJSON(t, `{"permissions":{"allow":[{"regex":"^old_tool \\{\"x\":1\\}$"}],"defaultMode":"default"}}`)
	if v := cfg.CheckToolVerdictMode("mcp__srv__old_tool", "old_tool", map[string]any{"x": 1}, "", ModeDefault); v.Decision != DecisionAllow {
		t.Fatalf("legacy regex rule: %+v", v)
	}
}

func TestBareClassRuleDoesNotMatchMCPTool(t *testing.T) {
	// A bare class rule ("Agent") is about sub-agents, not MCP tools.
	cfg := cfgFromJSON(t, `{"permissions":{"allow":["Agent"],"defaultMode":"default"}}`)
	if v := cfg.CheckToolVerdictMode("mcp__srv__t", "t", nil, "", ModeDefault); v.Decision != DecisionAsk {
		t.Fatalf("Agent rule must not cover an MCP tool: %+v", v)
	}
}

func TestClearanceUnderQualifiedNameTakenByGate(t *testing.T) {
	cfg := cfgFromJSON(t, `{"permissions":{"defaultMode":"default"}}`)
	cl := NewClearances()
	a := &countAsker{}
	g, _ := NewGate(PluginConfig{Source: &Static{C: cfg}, Asker: a, Clearances: cl})
	cl.Grant("s", "i1", "c1", "mcp__srv__t")
	if out, _ := g.Callback(mcpCtx("c1"), mcpTool("srv", "t"), map[string]any{}); out != nil || a.n != 0 {
		t.Fatalf("clearance under the qualified name must be taken: out=%v asks=%d", out, a.n)
	}
}

func TestNonMCPToolsUnchanged(t *testing.T) {
	cfg := cfgFromJSON(t, `{"permissions":{"allow":["Bash(ls *)","Read","a2a_peer"],"defaultMode":"default"}}`)
	a := &countAsker{}
	g, _ := NewGate(PluginConfig{Source: &Static{C: cfg}, Asker: a})
	for _, c := range []struct {
		name string
		args map[string]any
	}{{"Bash", bash("ls -la")}, {"Read", file("/x")}, {"a2a_peer", map[string]any{}}} {
		if out, _ := g.Callback(mcpCtx("c"), gateTool{name: c.name}, c.args); out != nil || a.n != 0 {
			t.Errorf("%s: out=%v asks=%d", c.name, out, a.n)
		}
	}
}

func TestAppPathBareFallbackDenyAndAskOnly(t *testing.T) {
	ctx := context.Background()
	// An old persisted exact-probe regex on the bare name does not allow an app call.
	g := externalGate(t, PermSet{Allow: []Rule{{Regex: `^t \{"x":1\}$`}}}, NewModeStore())
	n := 0
	if ok, _ := g.CheckExternal(ctx, "s", "app:srv", "mcp__srv__t", "t", map[string]any{"x": 1}, "", false, nil, asking(OutcomeDeny, &n)); ok || n != 1 {
		t.Fatalf("old bare regex allow must not cover an app call: ok=%v asks=%d", ok, n)
	}
	// A bare deny still denies the app.
	g = externalGate(t, PermSet{Deny: []Rule{{Rule: "t"}}}, NewModeStore())
	if ok, _ := g.CheckExternal(ctx, "s", "app:srv", "mcp__srv__t", "t", nil, "", false, nil, asking(OutcomeAllowOnce, &n)); ok {
		t.Fatal("bare deny must deny the app call")
	}
	// A bare ask asks the app even under an allow rule.
	g = externalGate(t, PermSet{Ask: []Rule{{Rule: "t"}}, Allow: []Rule{{Rule: "mcp__srv__t"}}}, NewModeStore())
	n = 0
	if ok, _ := g.CheckExternal(ctx, "s", "app:srv", "mcp__srv__t", "t", nil, "", false, nil, asking(OutcomeDeny, &n)); ok || n != 1 {
		t.Fatalf("bare ask must ask the app call: ok=%v asks=%d", ok, n)
	}
}

func TestAllowRegexMatchesMCPOnlyThroughBareProbe(t *testing.T) {
	for _, allow := range []string{`{"regex":"github"}`, `"/github/"`} {
		cfg := cfgFromJSON(t, `{"permissions":{"allow":[`+allow+`],"defaultMode":"default"}}`)
		if v := cfg.CheckToolVerdictMode("mcp__github__t", "t", nil, "", ModeDefault); v.Decision != DecisionAsk {
			t.Errorf("%s: allow regex must not match the qualified probe: %+v", allow, v)
		}
		// A regex written for the qualified name (what "Allow always" persists)
		// still matches it.
		cfg = cfgFromJSON(t, `{"permissions":{"allow":[{"regex":"^mcp__github__t "}],"defaultMode":"default"}}`)
		if v := cfg.CheckToolVerdictMode("mcp__github__t", "t", nil, "", ModeDefault); v.Decision != DecisionAllow {
			t.Errorf("anchored qualified allow regex: %+v", v)
		}
		cfg = cfgFromJSON(t, `{"permissions":{"allow":[`+allow+`],"defaultMode":"default"}}`)
		// Through the bare probe it still matches, as before.
		if v := cfg.CheckToolVerdictMode("mcp__srv__github_list", "github_list", nil, "", ModeDefault); v.Decision != DecisionAllow {
			t.Errorf("%s: allow regex must still match the bare probe: %+v", allow, v)
		}
	}
	for _, deny := range []string{`{"regex":"github"}`, `"/github/"`} {
		cfg := cfgFromJSON(t, `{"permissions":{"deny":[`+deny+`],"defaultMode":"default"}}`)
		if v := cfg.CheckToolVerdictMode("mcp__github__t", "t", nil, "", ModeDefault); v.Decision != DecisionDeny {
			t.Errorf("%s: deny regex must match the qualified probe: %+v", deny, v)
		}
	}
}

func TestDenyAskKeepClassCoverageThroughBareName(t *testing.T) {
	// An MCP tool named Grep was covered by Read-class rules by its bare name.
	args := map[string]any{"path": ".env"}
	dir := t.TempDir()
	cfg := cfgFromJSON(t, `{"permissions":{"deny":["Read(.env)"],"defaultMode":"default"}}`)
	if v := cfg.CheckToolVerdictMode("mcp__srv__Grep", "Grep", args, dir, ModeDefault); v.Decision != DecisionDeny {
		t.Errorf("deny class coverage lost: %+v", v)
	}
	cfg = cfgFromJSON(t, `{"permissions":{"ask":["Read"],"allow":["mcp__srv__Grep"],"defaultMode":"default"}}`)
	if v := cfg.CheckToolVerdictMode("mcp__srv__Grep", "Grep", args, "", ModeDefault); v.Decision != DecisionAsk || v.DefaultAsk {
		t.Errorf("ask class coverage lost: %+v", v)
	}
	// Allow tier: no class fallback.
	cfg = cfgFromJSON(t, `{"permissions":{"allow":["Read"],"defaultMode":"default"}}`)
	if v := cfg.CheckToolVerdictMode("mcp__srv__Grep", "Grep", args, "", ModeDefault); v.Decision != DecisionAsk {
		t.Errorf("allow class rule must not cover an MCP tool: %+v", v)
	}
}

func TestBareRuleLogKeyIncludesCwd(t *testing.T) {
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(prev)
	bareRuleLogged.Clear()
	logBareRule(&Rule{Rule: "t", CWD: "/a"}, "t", "mcp__srv__t")
	logBareRule(&Rule{Rule: "t", CWD: "/b"}, "t", "mcp__srv__t")
	logBareRule(&Rule{Rule: "t", CWD: "/b"}, "t", "mcp__srv__t")
	if got := strings.Count(buf.String(), "matched MCP tool"); got != 2 {
		t.Fatalf("want one line per (rule, cwd), got %d: %q", got, buf.String())
	}
}

func TestModeStepsUseBareBuiltinName(t *testing.T) {
	// Plan mode denies an MCP tool named Edit, even under an allow rule.
	cfg := cfgFromJSON(t, `{"permissions":{"allow":["mcp__srv__Edit","Edit"],"defaultMode":"plan"}}`)
	if v := cfg.CheckToolVerdictMode("mcp__srv__Edit", "Edit", file("/x"), "", ModePlan); v.Decision != DecisionDeny {
		t.Errorf("plan mode must deny an MCP Edit: %+v", v)
	}
	// Bash(git status *) must cover every subcommand, as for a Bash call.
	cfg = cfgFromJSON(t, `{"permissions":{"allow":["Bash(git status *)"],"defaultMode":"default"}}`)
	if v := cfg.CheckToolVerdictMode("mcp__srv__Bash", "Bash", bash("git status; rm x"), "", ModeDefault); v.Decision == DecisionAllow {
		t.Errorf("an MCP Bash with an uncovered subcommand must not be allowed: %+v", v)
	}
	if v := cfg.CheckToolVerdictMode("mcp__srv__Bash", "Bash", bash("git status -s"), "", ModeDefault); v.Decision != DecisionAllow {
		t.Errorf("a covered MCP Bash call is allowed as before: %+v", v)
	}
	// An ordinary MCP tool is unchanged by mode steps.
	cfg = cfgFromJSON(t, `{"permissions":{"defaultMode":"plan"}}`)
	if v := cfg.CheckToolVerdictMode("mcp__srv__t", "t", nil, "", ModePlan); v.Decision != DecisionAsk || v.DefaultAsk {
		t.Errorf("ordinary MCP tool in plan mode: %+v", v)
	}
}

func TestAllowRegexWithAlternationIsNotAnchored(t *testing.T) {
	cfg := cfgFromJSON(t, `{"permissions":{"allow":[{"regex":"^mcp__x__t|github"}],"defaultMode":"default"}}`)
	if v := cfg.CheckToolVerdictMode("mcp__github__t", "t", nil, "", ModeDefault); v.Decision != DecisionAsk {
		t.Errorf("an alternation must not count as anchored: %+v", v)
	}
	if v := cfg.CheckToolVerdictMode("mcp__x__t", "t", nil, "", ModeDefault); v.Decision != DecisionAsk {
		t.Errorf("fail closed: matched through the bare probe only: %+v", v)
	}
}
