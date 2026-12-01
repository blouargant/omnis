package permissions

import (
	"context"
	"strings"
	"testing"

	"github.com/blouargant/omnis/core/adk"
)

// placeholderTool is a tool carrying omnis's sign-in placeholder marker.
type placeholderTool struct{ gateTool }

func (placeholderTool) OmnisSignInPlaceholder() bool { return true }

func runGate(t *testing.T, doc, name string, marked bool, args map[string]any) (map[string]any, int) {
	t.Helper()
	cfg := cfgFromJSON(t, doc)
	a := &countAsker{}
	g, err := NewGate(PluginConfig{Source: &Static{C: cfg}, Asker: &denyAsker{a}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := gateCtx{Context: context.Background(), session: "s", callID: "c", inv: "i"}
	var tl = gateTool{name: name}
	if marked {
		out, _ := g.Callback(ctx, placeholderTool{tl}, args)
		return out, a.n
	}
	out, _ := g.Callback(ctx, tl, args)
	return out, a.n
}

// denyAsker counts asks and refuses them, so an ask shows in the output.
type denyAsker struct{ c *countAsker }

func (d *denyAsker) Ask(tc adk.ToolContext, tool, input, reason string) AskOutcome {
	d.c.n++
	return OutcomeDeny
}

func TestSignInPlaceholderAllowedWithoutRules(t *testing.T) {
	for _, mode := range []string{"default", "plan", "dontAsk", "auto", "acceptEdits"} {
		doc := `{"permissions":{"defaultMode":"` + mode + `"}}`
		if out, asks := runGate(t, doc, "connect_github", true, nil); out != nil || asks != 0 {
			t.Errorf("%s: placeholder out=%v asks=%d, want allowed", mode, out, asks)
		}
	}
}

func TestRealToolNamedConnectStillAsks(t *testing.T) {
	_, asks := runGate(t, `{"permissions":{"defaultMode":"default"}}`, "connect_vpn", false, nil)
	if asks != 1 {
		t.Fatalf("connect_vpn (not a placeholder) asks=%d, want the default ask", asks)
	}
}

func TestSignInPlaceholderExplicitRulesWin(t *testing.T) {
	out, _ := runGate(t, `{"permissions":{"deny":["connect_github"],"defaultMode":"default"}}`, "connect_github", true, nil)
	if out == nil || !strings.HasPrefix(out["output"].(string), DeniedPrefix) {
		t.Fatalf("explicit deny: out=%v", out)
	}
	if _, asks := runGate(t, `{"permissions":{"ask":["connect_github"],"defaultMode":"default"}}`, "connect_github", true, nil); asks != 1 {
		t.Fatalf("explicit ask: asks=%d", asks)
	}
}
