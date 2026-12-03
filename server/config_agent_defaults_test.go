package main

import (
	"net/http"
	"testing"
)

func agentInView(t *testing.T, data any, name string) map[string]any {
	t.Helper()
	for _, raw := range data.(map[string]any)["agents"].([]any) {
		am := raw.(map[string]any)
		if am["name"] == name {
			return am
		}
	}
	t.Fatalf("agent %s not in view", name)
	return nil
}

func putAgentView(t *testing.T, r http.Handler, data any, etag string) {
	t.Helper()
	w := doIfMatch(t, r, http.MethodPut, "/api/config/parsed/agent", map[string]any{"data": data}, etag)
	if w.Code != http.StatusOK {
		t.Fatalf("put: %d %s", w.Code, w.Body.String())
	}
}

// Setting a shipped non-default value back to its default must persist, and
// survive a later unrelated save (the GET must hand the override back).
func TestShippedAgentBackToDefaultPersists(t *testing.T) {
	_, _ = shippedSystemLayer(t)
	r := newTestEngine(t, editorFiles())

	v, etag := getParsed(t, r, "agent")
	if agentInView(t, v.Data, "k8s_validator")["shipped"] != true {
		t.Errorf("k8s_validator not marked shipped")
	}
	agentInView(t, v.Data, "web_agent")["max_instances"] = float64(1)
	rc := agentInView(t, v.Data, "research_critic")
	rc["max_tool_calls"] = float64(0)
	rc["max_tool_calls_per_call"] = float64(0)
	agentInView(t, v.Data, "reviewer")["read_only"] = false
	agentInView(t, v.Data, "k8s_editor")["subagents"] = []any{}
	agentInView(t, v.Data, "k8s_cleaner")["subagents"] = []any{}
	putAgentView(t, r, v.Data, etag)

	check := func(stage string) {
		v, _ := getParsed(t, r, "agent")
		if got := agentInView(t, v.Data, "web_agent")["max_instances"]; got != float64(1) {
			t.Errorf("%s: web_agent max_instances = %v, want 1", stage, got)
		}
		rc := agentInView(t, v.Data, "research_critic")
		if rc["max_tool_calls"] != float64(0) || rc["max_tool_calls_per_call"] != float64(0) {
			t.Errorf("%s: research_critic caps = %v / %v, want 0 / 0", stage, rc["max_tool_calls"], rc["max_tool_calls_per_call"])
		}
		if got := agentInView(t, v.Data, "reviewer")["read_only"]; got != false {
			t.Errorf("%s: reviewer read_only = %v, want false", stage, got)
		}
		if got, _ := agentInView(t, v.Data, "k8s_editor")["subagents"].([]any); got == nil || len(got) != 0 {
			t.Errorf("%s: k8s_editor subagents = %v, want []", stage, agentInView(t, v.Data, "k8s_editor")["subagents"])
		}
	}
	check("after edit")

	// An unrelated save sends back what the GET returned: the overrides stay.
	v2, etag2 := getParsed(t, r, "agent")
	agentInView(t, v2.Data, "coder")["description"] = "Edited coder"
	putAgentView(t, r, v2.Data, etag2)
	check("after an unrelated save")
}
