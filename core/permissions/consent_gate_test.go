package permissions

import (
	"context"
	"strings"
	"testing"

	"github.com/blouargant/omnis/core/adk"
	"google.golang.org/adk/v2/tool"
)

type consentFixture struct {
	g     *Gate
	c     *Consents
	asker *scriptAsker
	modes *ModeStore
	call  int
}

func newConsentFixture(t *testing.T, cfgJSON string, judge AutoJudge) *consentFixture {
	t.Helper()
	src := &Static{C: cfgFromJSON(t, cfgJSON)}
	f := &consentFixture{c: NewConsents(), asker: &scriptAsker{outcome: OutcomeDeny}, modes: NewModeStore()}
	f.modes.SetConfigSource(src)
	g, err := NewGate(PluginConfig{Source: src, Asker: f.asker, Consents: f.c, Modes: f.modes, AutoJudge: judge})
	if err != nil {
		t.Fatal(err)
	}
	f.g = g
	return f
}

func (f *consentFixture) run(t tool.Tool, args map[string]any) map[string]any {
	f.call++
	ctx := gateCtx{Context: context.Background(), session: "s", callID: string(rune('a' + f.call)), inv: "i"}
	out, _ := f.g.Callback(ctx, t, args)
	return out
}

var wsArgs = map[string]any{"name": "ws-min-cpu"}

func TestGateConsentSkipsDefaultAsk(t *testing.T) {
	f := newConsentFixture(t, `{"permissions":{"defaultMode":"default"}}`, nil)
	f.c.Grant("s", "Write", wsArgs)
	if out := f.run(gateTool{name: "Write"}, wsArgs); out != nil || f.asker.n != 0 {
		t.Fatalf("consented call must run without a card: out=%v asks=%d", out, f.asker.n)
	}
	f.run(gateTool{name: "Write"}, wsArgs)
	if f.asker.n != 1 {
		t.Fatalf("consent is one-shot: the second call must ask, asks=%d", f.asker.n)
	}
}

func TestGateConsentSkipsDestructiveMCP(t *testing.T) {
	f := newConsentFixture(t, `{"permissions":{"defaultMode":"default"}}`, nil)
	f.c.Grant("s", "destructive", wsArgs)
	if out := f.run(connGateTool{name: "destructive", ann: annDes}, wsArgs); out != nil || f.asker.n != 0 {
		t.Fatalf("destructive MCP call consented by bare name must run: out=%v asks=%d", out, f.asker.n)
	}
	f.c.Grant("s", "mcp__srv__destructive", wsArgs)
	if out := f.run(connGateTool{name: "destructive", ann: annDes}, wsArgs); out != nil || f.asker.n != 0 {
		t.Fatalf("consent under the permission name must match too: out=%v asks=%d", out, f.asker.n)
	}
}

// An operator's explicit ask rule is there to show the exact call; the user
// never sees it in the agent's question, so a consent must not skip it.
func TestGateConsentKeepsExplicitAskRule(t *testing.T) {
	f := newConsentFixture(t, `{"permissions":{"ask":["Write"],"defaultMode":"default"}}`, nil)
	f.c.Grant("s", "Write", wsArgs)
	f.run(gateTool{name: "Write"}, wsArgs)
	if f.asker.n != 1 {
		t.Fatalf("an explicit ask rule must still show its card, asks=%d", f.asker.n)
	}
}

// I1: a Deny on the card for that tool cancels the earlier yes.
func TestGateCardDenyDropsConsent(t *testing.T) {
	f := newConsentFixture(t, `{"permissions":{"defaultMode":"default"}}`, nil)
	f.c.Grant("s", "destructive", wsArgs)
	f.run(connGateTool{name: "destructive", ann: annDes}, map[string]any{"name": "ws-min-cpu", "force": false})
	if f.asker.n != 1 {
		t.Fatalf("different args must ask, asks=%d", f.asker.n)
	}
	f.run(connGateTool{name: "destructive", ann: annDes}, wsArgs)
	if f.asker.n != 2 {
		t.Fatalf("after a Deny on the card the earlier yes must not authorize the call, asks=%d", f.asker.n)
	}
}

func TestGateConsentNeverBeatsDeny(t *testing.T) {
	f := newConsentFixture(t, `{"permissions":{"deny":["Write"],"defaultMode":"default"}}`, nil)
	f.c.Grant("s", "Write", wsArgs)
	out := f.run(gateTool{name: "Write"}, wsArgs)
	if out == nil || !strings.HasPrefix(out["output"].(string), DeniedPrefix) {
		t.Fatalf("deny must win over consent: %v", out)
	}
	if !f.c.Take("s", []string{"Write"}, wsArgs) {
		t.Fatal("a denied call must not consume the consent")
	}
}

func TestGateConsentIgnoredInPlanMode(t *testing.T) {
	f := newConsentFixture(t, `{"permissions":{"defaultMode":"plan"}}`, nil)
	f.c.Grant("s", "mcp_x", wsArgs)
	f.run(gateTool{name: "mcp_x"}, wsArgs)
	if f.asker.n != 1 {
		t.Fatalf("plan mode must not use consents, asks=%d", f.asker.n)
	}
}

func TestGateConsentBeforeAutoJudge(t *testing.T) {
	judge := func(adk.ToolContext, string, map[string]any, string, string, *ToolAnnotations) (AutoVerdict, error) {
		t.Fatal("the judge must not run for a consented call")
		return AutoVerdict{}, nil
	}
	f := newConsentFixture(t, `{"permissions":{"defaultMode":"auto"}}`, judge)
	f.c.Grant("s", "mcp_x", wsArgs)
	if out := f.run(gateTool{name: "mcp_x"}, wsArgs); out != nil || f.asker.n != 0 {
		t.Fatalf("consented call in auto mode: out=%v asks=%d", out, f.asker.n)
	}
}

func TestGateForgetDropsConsents(t *testing.T) {
	f := newConsentFixture(t, `{"permissions":{"defaultMode":"default"}}`, nil)
	f.c.Grant("s", "Write", wsArgs)
	f.g.Cleaner.Forget("s")
	if f.c.Take("s", []string{"Write"}, wsArgs) {
		t.Fatal("session end must drop consents")
	}
}
