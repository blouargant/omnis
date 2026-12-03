package main

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/blouargant/omnis/internal/configedit"
)

// dropAgent removes name from a GET payload's agents list. With keepEdges the
// referrers' "subagents" keys are deleted (what a client ignoring C1 sent:
// the shipped edge to name comes back from the system layer); otherwise they
// get an explicit [] that overrides the shipped list.
func dropAgent(data any, name string, keepEdges bool) {
	m := data.(map[string]any)
	var kept []any
	for _, raw := range m["agents"].([]any) {
		am := raw.(map[string]any)
		if am["name"] == name {
			continue
		}
		if subs, ok := am["subagents"].([]any); ok {
			for _, s := range subs {
				if s == name {
					if keepEdges {
						delete(am, "subagents")
					} else {
						am["subagents"] = []any{}
					}
					break
				}
			}
		}
		kept = append(kept, am)
	}
	m["agents"] = kept
}

func TestAgentPutRefusesAWriteThatBreaksResolution(t *testing.T) {
	_, home := shippedSystemLayer(t)
	r := newTestEngine(t, editorFiles())

	first, etag := getParsed(t, r, "agent")
	dropAgent(first.Data, "k8s_validator", true)
	w := doIfMatch(t, r, http.MethodPut, "/api/config/parsed/agent", map[string]any{"data": first.Data}, etag)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("want 422, got %d %s", w.Code, w.Body.String())
	}
	for _, f := range userAgentFiles(t, home) {
		b, _ := os.ReadFile(f)
		t.Errorf("refused save left %s: %s", f, b)
	}
	if b, err := os.ReadFile(filepath.Join(home, "agents.json")); err == nil {
		t.Errorf("refused save left agents.json: %s", b)
	}
	// The configuration still resolves (the GET answers 200).
	second, etag2 := getParsed(t, r, "agent")

	dropAgent(second.Data, "k8s_validator", false)
	w = doIfMatch(t, r, http.MethodPut, "/api/config/parsed/agent", map[string]any{"data": second.Data}, etag2)
	if w.Code != http.StatusOK {
		t.Fatalf("valid put: want 200, got %d %s", w.Code, w.Body.String())
	}
	if _, err := os.ReadFile(filepath.Join(home, "agents.json")); err != nil {
		t.Errorf("valid save wrote no agents.json: %v", err)
	}
}

func TestRefusedAgentPutLeavesNoUndoEntry(t *testing.T) {
	_, _ = shippedSystemLayer(t)
	configedit.EnableHistory(filepath.Join(t.TempDir(), "history.json"), 100)
	t.Cleanup(func() { configedit.EnableHistory("", 0) })
	r := newTestEngine(t, editorFiles())

	first, etag := getParsed(t, r, "agent")
	dropAgent(first.Data, "k8s_validator", true)
	if w := doIfMatch(t, r, http.MethodPut, "/api/config/parsed/agent", map[string]any{"data": first.Data}, etag); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("want 422, got %d", w.Code)
	}
	if h := configedit.History(); len(h) != 0 {
		t.Fatalf("refused save journaled %d change(s): %+v", len(h), h)
	}

	second, etag2 := getParsed(t, r, "agent")
	dropAgent(second.Data, "k8s_validator", false)
	if w := doIfMatch(t, r, http.MethodPut, "/api/config/parsed/agent", map[string]any{"data": second.Data}, etag2); w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d %s", w.Code, w.Body.String())
	}
	if h := configedit.History(); len(h) != 1 {
		t.Fatalf("kept save: want one undoable change, got %d: %+v", len(h), h)
	}
}
