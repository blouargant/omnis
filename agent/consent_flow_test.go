package agent

import (
	"testing"

	"github.com/blouargant/omnis/core/events"
	"github.com/blouargant/omnis/core/permissions"
)

// The squad gate must consume the consents AskUserQuestion grants: one yes,
// no card. Keyed on the same resolver (realSessionID) on both sides.
func TestBuildPermissionGateConsumesConsents(t *testing.T) {
	rt, err := ResolveRuntimeSettings(Options{})
	if err != nil {
		t.Fatal(err)
	}
	asker := &countingAsker{}
	consents := permissions.NewConsents()
	gate, closeGate, err := buildPermissionGate(rt, asker, events.NewBus(), nil, consents, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer closeGate()
	args := map[string]any{"command": "make deploy"}
	consents.Grant("s1", "Bash", args)
	if out, _ := gate.Callback(wtc("leader"), hookTestTool{name: "Bash"}, args); out != nil || asker.n.Load() != 0 {
		t.Fatalf("consented call must run without a card: out=%v asks=%d", out, asker.n.Load())
	}
	gate.Callback(wtc("leader"), hookTestTool{name: "Bash"}, args)
	if asker.n.Load() != 1 {
		t.Fatalf("without a consent the same call must ask, asks=%d", asker.n.Load())
	}
}
