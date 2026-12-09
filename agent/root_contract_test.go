package agent

import (
	"strings"
	"testing"

	"github.com/blouargant/omnis/core/agentkit"
)

func TestRootContractUnattendedStops(t *testing.T) {
	var rt RuntimeSettings
	if got := rootContractFor(rt, "leader", false, false); got != agentkit.SystemPrompt {
		t.Fatalf("interactive contract changed")
	}
	got := rootContractFor(rt, "leader", false, true)
	if !strings.HasSuffix(got, agentkit.UnattendedStopsRule) || !strings.HasPrefix(got, agentkit.SystemPrompt) {
		t.Fatalf("unattended contract lacks the stops rule")
	}
	if rootContractFor(rt, "omnis", true, true) != "" {
		t.Fatalf("router must get no contract")
	}
}
