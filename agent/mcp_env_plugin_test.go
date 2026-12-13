package agent

import (
	"strings"
	"testing"
)

func TestEnvLineNamesResolvedEnvironment(t *testing.T) {
	ets, _ := envFixture(t, true)
	withBindings(t, map[string]map[string]string{"s1": {"iaparc": "iaparc-lab"}})
	got := mcpEnvText("s1", []*environmentToolset{ets}, newMCPEnvNotes())
	if want := `MCP connector "iaparc": environment "iaparc-lab".`; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestEnvLineNoneTellsAgent(t *testing.T) {
	ets, _ := envFixture(t, false)
	withBindings(t, nil)
	got := mcpEnvText("s1", []*environmentToolset{ets}, newMCPEnvNotes())
	want := `MCP connector "iaparc" has no environment selected in this collection; its tools are unavailable. Ask the user to choose one in the collection settings.`
	if got != want {
		t.Fatalf("got %q", got)
	}
}

func TestEnvChangeNoteOnceAfterSwitch(t *testing.T) {
	ets, _ := envFixture(t, true)
	b := map[string]map[string]string{"s1": {"iaparc": "iaparc-preprod"}}
	withBindings(t, b)
	notes := newMCPEnvNotes()
	sets := []*environmentToolset{ets}
	if got := mcpEnvText("s1", sets, notes); strings.Contains(got, "changed") {
		t.Fatalf("first call noted a change: %q", got)
	}
	b["s1"]["iaparc"] = "iaparc-lab"
	got := mcpEnvText("s1", sets, notes)
	if !strings.Contains(got, `The environment of MCP connector "iaparc" changed from "iaparc-preprod" to "iaparc-lab": results obtained before this point came from "iaparc-preprod".`) {
		t.Fatalf("missing note: %q", got)
	}
	if got := mcpEnvText("s1", sets, notes); strings.Contains(got, "changed") {
		t.Fatalf("note repeated: %q", got)
	}
}
