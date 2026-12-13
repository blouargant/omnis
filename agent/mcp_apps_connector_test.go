package agent

import (
	"context"
	"testing"

	"github.com/blouargant/omnis/core/permissions"
)

func setAppConnector(t *testing.T, destructive bool, perm string, ann *permissions.ToolAnnotations) {
	t.Helper()
	setNotDestructive(t, destructive)
	old := appToolConnector
	appToolConnector = func(*Manager, string, string) *permissions.ExternalConnector {
		return &permissions.ExternalConnector{Permissions: perm, Annotations: ann}
	}
	t.Cleanup(func() { appToolConnector = old })
}

// An app's call of a tool its connector allows runs with no card.
func TestAppCallConnectorDefaultAllows(t *testing.T) {
	setAppConnector(t, false, "", nil)
	f := newAppFixture(t, `{"permissions":{}}`)
	if ok, why := f.m.CheckAppToolCall(context.Background(), "s1", "srv", "t", nil); !ok || len(f.questions()) != 0 {
		t.Fatalf("connector default: ok=%v why=%q cards=%d", ok, why, len(f.questions()))
	}
}

// "Always ask" keeps today's card; a destructive tool asks even under "allow".
func TestAppCallConnectorAskAndDestructive(t *testing.T) {
	setAppConnector(t, false, "ask", nil)
	f := newAppFixture(t, `{"permissions":{}}`)
	if ok, _ := f.m.CheckAppToolCall(context.Background(), "s1", "srv", "t", nil); ok || len(f.questions()) != 1 {
		t.Fatalf("ask: ok=%v cards=%d", ok, len(f.questions()))
	}
	d := true
	setAppConnector(t, true, "allow", &permissions.ToolAnnotations{DestructiveHint: &d})
	f2 := newAppFixture(t, `{"permissions":{}}`)
	if ok, _ := f2.m.CheckAppToolCall(context.Background(), "s1", "srv", "t", nil); ok || len(f2.questions()) != 1 {
		t.Fatalf("destructive under allow: ok=%v cards=%d", ok, len(f2.questions()))
	}
}

// No pool ⇒ no connector default.
func TestAppToolConnectorWithoutPoolIsNil(t *testing.T) {
	if c := appToolConnector(&Manager{infra: &Infrastructure{}}, "srv", "t"); c != nil {
		t.Fatalf("got %+v", c)
	}
}
