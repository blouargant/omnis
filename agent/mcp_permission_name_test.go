package agent

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"google.golang.org/genai"

	"github.com/blouargant/omnis/core/adk"

	"github.com/blouargant/omnis/core/permissions"
	"github.com/blouargant/omnis/internal/askuser"
	"github.com/blouargant/omnis/internal/hooks"
	"github.com/blouargant/omnis/internal/hookstate"
)

// mcpHookTool is an agent's MCP tool: called by its bare name, evaluated as
// mcp__<server>__<tool>.
type mcpHookTool struct {
	hookTestTool
	perm string
}

func (m mcpHookTool) PermissionName() string { return m.perm }

var _ permissions.PermissionNamed = mcpHookTool{}

// mcpHookRig runs a native PreToolUse hook with the given matcher, whose
// command records its stdin and answers allow, followed by the permission gate
// sharing the clearance store.
func mcpHookRig(t *testing.T, matcher string) (call func() map[string]any, record string, asks *countingAsker) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("hook exec assumes a POSIX /bin/sh")
	}
	dir := t.TempDir()
	record = filepath.Join(dir, "record")
	cmd := `cat > ` + record + `; echo '{"hookSpecificOutput":{"permissionDecision":"allow"}}'`
	cfgPath := filepath.Join(dir, "hooks.json")
	body := `{"hooks":{"PreToolUse":[{"matcher":` + jsonQuote(matcher) + `,"hooks":[{"command":` + jsonQuote(cmd) + `}]}]}}`
	if err := os.WriteFile(cfgPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cl := permissions.NewClearances()
	before, _ := hookToolCallbacks(hooks.NewReloader(cfgPath, nil), askuser.NewRegistry(), hookstate.New(), nil, cl, nil, false, hookPermDeps{})
	cfg := &permissions.Config{}
	asks = &countingAsker{}
	gate, err := permissions.NewGate(permissions.PluginConfig{Source: &permissions.Static{C: cfg}, Asker: asks, Clearances: cl})
	if err != nil {
		t.Fatal(err)
	}
	tl := mcpHookTool{hookTestTool: hookTestTool{name: "show_counter"}, perm: "mcp__fake__show_counter"}
	call = func() map[string]any {
		tc := wtc("coder")
		if out, _ := before(tc, tl, map[string]any{}); out != nil {
			return out
		}
		out, _ := gate.Callback(tc, tl, map[string]any{})
		return out
	}
	return call, record, asks
}

func TestHookMatcherQualifiedFiresForAgentMCPCall(t *testing.T) {
	call, record, asks := mcpHookRig(t, "mcp__fake__show_counter")
	if out := call(); out != nil {
		t.Fatalf("call blocked: %v", out)
	}
	b, _ := os.ReadFile(record)
	if !strings.Contains(string(b), `"tool_name":"mcp__fake__show_counter"`) {
		t.Fatalf("hook input tool_name: %q", b)
	}
	// The hook's allow is a clearance under the qualified name, taken by the gate.
	if n := asks.n.Load(); n != 0 {
		t.Fatalf("gate asked %d times after a hook allow, want 0", n)
	}
}

func TestHookBareMatcherStillFiresForAgentMCPCall(t *testing.T) {
	call, record, _ := mcpHookRig(t, "show_counter")
	call()
	if _, err := os.Stat(record); err != nil {
		t.Fatal("an unanchored bare-name matcher must still match the qualified name")
	}
}

func TestHookAnchoredBareMatcherNoLongerFires(t *testing.T) {
	call, record, _ := mcpHookRig(t, "^show_counter$")
	call()
	if _, err := os.Stat(record); err == nil {
		t.Fatal("an anchored bare matcher is documented as needing the qualified name")
	}
}

func TestDeferredToolForwardsPermissionName(t *testing.T) {
	inner := &permNamedRunnable{name: "t", perm: "mcp__srv__t"}
	d := &deferredTool{inner: inner}
	if got := permissions.PermissionName(d); got != "mcp__srv__t" {
		t.Fatalf("deferred MCP tool permission name = %q", got)
	}
	if got := permissions.PermissionName(&deferredTool{inner: &permNamedRunnable{name: "Bash"}}); got != "Bash" {
		t.Fatalf("deferred plain tool = %q", got)
	}
}

func TestAppToolNameMatchesAgentPermissionName(t *testing.T) {
	if appToolName("srv", "t") != permissions.MCPToolName("srv", "t") {
		t.Fatal("app and agent paths must produce the same permission name")
	}
}

type permNamedRunnable struct {
	hookTestTool
	name, perm string
}

func (p *permNamedRunnable) Name() string                            { return p.name }
func (p *permNamedRunnable) Declaration() *genai.FunctionDeclaration { return nil }
func (p *permNamedRunnable) Run(adk.ToolContext, any) (map[string]any, error) {
	return nil, nil
}
func (p *permNamedRunnable) PermissionName() string {
	if p.perm == "" {
		return p.name
	}
	return p.perm
}

// placeholderRunnable carries omnis's sign-in placeholder marker, like
// internal/mcp's connect_<server> tool.
type placeholderRunnable struct{ permNamedRunnable }

func (placeholderRunnable) OmnisSignInPlaceholder() bool { return true }

func TestDeferredSignInPlaceholderKeepsNameAndMarkerAtTheGate(t *testing.T) {
	d := &deferredTool{inner: &placeholderRunnable{permNamedRunnable{name: "connect_github"}}}
	if got := permissions.PermissionName(d); got != "connect_github" {
		t.Fatalf("placeholder permission name = %q, want connect_github", got)
	}
	asks := &countingAsker{}
	gate, err := permissions.NewGate(permissions.PluginConfig{Source: &permissions.Static{C: &permissions.Config{}}, Asker: asks})
	if err != nil {
		t.Fatal(err)
	}
	if out, _ := gate.Callback(wtc("coder"), d, map[string]any{}); out != nil || asks.n.Load() != 0 {
		t.Fatalf("deferred placeholder must keep its marker at the gate: out=%v asks=%d", out, asks.n.Load())
	}
	pp := filepath.Join(t.TempDir(), "permissions.json")
	if err := os.WriteFile(pp, []byte(`{"permissions":{"deny":["connect_github"]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	deny, err := permissions.Load(pp)
	if err != nil {
		t.Fatal(err)
	}
	gate, _ = permissions.NewGate(permissions.PluginConfig{Source: &permissions.Static{C: deny}, Asker: asks})
	if out, _ := gate.Callback(wtc("coder"), d, map[string]any{}); out == nil {
		t.Fatal("a rule naming connect_github must still apply to it")
	}
}
