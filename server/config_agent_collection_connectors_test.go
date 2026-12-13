package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func ccFixture(t *testing.T) (home string, data map[string]any, r http.Handler) {
	t.Helper()
	sys, home := agentLayersSetup(t)
	seedSysAgentEntry(t, sys, "leader", `{"name":"leader","description":"Leader","enabled":true,"leader":true,"builtin":true,"allow_file_attachments":false,"tools":["Read"]}`)
	seedSysAgentEntry(t, sys, "quiet", `{"name":"quiet","description":"Quiet","enabled":true,"leader":false,"builtin":true,"allow_file_attachments":false,"tools":["Read"],"collection_connectors":false}`)
	if err := os.WriteFile(filepath.Join(sys, "agents.json"),
		[]byte(`{"agents":["leader","quiet"],"squads":[{"name":"System","leader":"leader","members":["quiet"]}]}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	eng := newTestEngine(t, editorFiles())
	w := do(t, eng, http.MethodGet, "/api/config/parsed/agent", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("get parsed: %d %s", w.Code, w.Body.String())
	}
	return home, parsedAgentData(t, w.Body.String()), eng
}

// An agent with collection_connectors switched off keeps `collection_connectors: false` through a save of
// an unrelated field; the default (on) is never surfaced.
func TestParsedAgentRoundTripKeepsCollectionConnectorsFalse(t *testing.T) {
	home, data, r := ccFixture(t)
	quiet, leader := agentByName(t, data, "quiet"), agentByName(t, data, "leader")
	if quiet["collection_connectors"] != false {
		t.Fatalf("GET did not surface collection_connectors:false: %v", quiet["collection_connectors"])
	}
	if _, present := leader["collection_connectors"]; present {
		t.Fatalf("GET surfaced the default: %v", leader["collection_connectors"])
	}
	quiet["description"] = "Quiet (edited)"
	w := do(t, r, http.MethodPut, "/api/config/parsed/agent", map[string]any{"data": data})
	if w.Code != http.StatusOK {
		t.Fatalf("put parsed: %d %s", w.Code, w.Body.String())
	}
	if b, err := os.ReadFile(filepath.Join(home, "registry/agents/quiet/agent.json")); err == nil {
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		if _, present := m["collection_connectors"]; present {
			t.Fatalf("unchanged collection_connectors forked into the user overlay: %s", b)
		}
	}
	w = do(t, r, http.MethodGet, "/api/config/parsed/agent", nil)
	if got := agentByName(t, parsedAgentData(t, w.Body.String()), "quiet")["collection_connectors"]; got != false {
		t.Fatalf("collection_connectors:false lost after save: %v", got)
	}

	// Turning it off from the editor persists it.
	data = parsedAgentData(t, w.Body.String())
	agentByName(t, data, "leader")["collection_connectors"] = false
	w = do(t, r, http.MethodPut, "/api/config/parsed/agent", map[string]any{"data": data})
	if w.Code != http.StatusOK {
		t.Fatalf("put parsed: %d %s", w.Code, w.Body.String())
	}
	b, err := os.ReadFile(filepath.Join(home, "registry/agents/leader/agent.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if m["collection_connectors"] != false {
		t.Fatalf("collection_connectors:false not persisted: %s", b)
	}
}

// An untouched GET→PUT writes no `collection_connectors` key anywhere.
func TestParsedAgentRoundTripDoesNotForkCollectionConnectors(t *testing.T) {
	home, data, r := ccFixture(t)
	w := do(t, r, http.MethodPut, "/api/config/parsed/agent", map[string]any{"data": data})
	if w.Code != http.StatusOK {
		t.Fatalf("put parsed: %d %s", w.Code, w.Body.String())
	}
	for _, name := range []string{"leader", "quiet"} {
		b, err := os.ReadFile(filepath.Join(home, "registry/agents", name, "agent.json"))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		t.Fatalf("no-op save created a user overlay for %s: %s", name, b)
	}
}
