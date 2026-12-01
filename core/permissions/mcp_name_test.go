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
	if ok, _ := g.CheckExternal(context.Background(), "s", "app:srv", "mcp__srv__t", "t", nil, "", false, asking(OutcomeAllowOnce, &n)); ok {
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
	if len(saved.Permissions.Allow) != 1 || saved.Permissions.Allow[0].Rule != "mcp__srv__t" {
		t.Fatalf("persisted rule = %+v, want mcp__srv__t", saved.Permissions.Allow)
	}
	g2, _ := NewGate(PluginConfig{Source: &Static{C: saved}, Asker: extDenyAsker{}})
	n := 0
	if ok, why := g2.CheckExternal(context.Background(), "s2", "app:srv", "mcp__srv__t", "t", map[string]any{"n": 2}, "", false, asking(OutcomeDeny, &n)); !ok || n != 0 {
		t.Fatalf("app call must be covered by the persisted rule: ok=%v n=%d why=%s", ok, n, why)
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
	// The app path honours it too.
	n := 0
	if ok, _ := g.CheckExternal(context.Background(), "s", "app:srv", "mcp__srv__legacy_tool", "legacy_tool", nil, "", false, asking(OutcomeDeny, &n)); !ok || n != 0 {
		t.Fatal("bare-name rule must cover the app call too")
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
