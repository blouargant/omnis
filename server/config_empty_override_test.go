package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

)

func userAgentJSON(t *testing.T, home, name string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(home, "registry/agents", name, "agent.json"))
	if err != nil {
		t.Fatalf("no user overlay for %s: %v", name, err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestShippedAgentTurnReminderCanBeCleared(t *testing.T) {
	_, home := shippedSystemLayer(t)
	r := newTestEngine(t, editorFiles())
	first, etag := getParsed(t, r, "agent")
	l := shippedAgentByName(t, first.Data, "leader")
	if s, _ := l["turn_reminder"].(string); s == "" {
		t.Fatalf("leader should ship a turn_reminder")
	}
	l["turn_reminder"] = ""
	if w := doIfMatch(t, r, http.MethodPut, "/api/config/parsed/agent", map[string]any{"data": first.Data}, etag); w.Code != http.StatusOK {
		t.Fatalf("put: %d %s", w.Code, w.Body.String())
	}
	second, _ := getParsed(t, r, "agent")
	if s, _ := shippedAgentByName(t, second.Data, "leader")["turn_reminder"].(string); s != "" {
		t.Errorf("reminder still %q", s)
	}
	if v, ok := userAgentJSON(t, home, "leader")["turn_reminder"]; !ok || v != "" {
		t.Errorf("overlay should hold turn_reminder \"\": %v", v)
	}
	// An unrelated save must not lose the clear.
	third, etag3 := getParsed(t, r, "agent")
	if w := doIfMatch(t, r, http.MethodPut, "/api/config/parsed/agent", map[string]any{"data": third.Data}, etag3); w.Code != http.StatusOK {
		t.Fatalf("put 2: %d %s", w.Code, w.Body.String())
	}
	if v, ok := userAgentJSON(t, home, "leader")["turn_reminder"]; !ok || v != "" {
		t.Errorf("clear lost after a no-op save: %v", v)
	}
}

func TestShippedAgentDescriptionCanBeCleared(t *testing.T) {
	_, home := shippedSystemLayer(t)
	r := newTestEngine(t, editorFiles())
	first, etag := getParsed(t, r, "agent")
	l := shippedAgentByName(t, first.Data, "leader")
	if l["description"] != "Generic coordinator agent." {
		t.Fatalf("unexpected description %v", l["description"])
	}
	l["description"] = ""
	if w := doIfMatch(t, r, http.MethodPut, "/api/config/parsed/agent", map[string]any{"data": first.Data}, etag); w.Code != http.StatusOK {
		t.Fatalf("put: %d %s", w.Code, w.Body.String())
	}
	second, _ := getParsed(t, r, "agent")
	if s, _ := shippedAgentByName(t, second.Data, "leader")["description"].(string); s != "" {
		t.Errorf("description still %q", s)
	}
	if v, ok := userAgentJSON(t, home, "leader")["description"]; !ok || v != "" {
		t.Errorf("overlay should hold description \"\": %v", v)
	}
}

func TestModelsFieldCanBeClearedOverSystem(t *testing.T) {
	sys, _ := agentLayersSetup(t)
	seed := `{"providers":{"p":{"kind":"openai_compat","base_url":"https://x","api_key":"k"}},
"models":{"m":{"provider_ref":"p","model":"M","max_output_tokens":4096,"vision":true}}}`
	if err := os.WriteFile(filepath.Join(sys, "models.json"), []byte(seed), 0o644); err != nil {
		t.Fatal(err)
	}
	r := newTestEngine(t, editorFiles())
	first, etag := getParsed(t, r, "models")
	d := first.Data.(map[string]any)
	m := d["models"].(map[string]any)["m"].(map[string]any)
	m["max_output_tokens"] = 0
	m["vision"] = false
	d["providers"].(map[string]any)["p"].(map[string]any)["base_url"] = ""
	if w := doIfMatch(t, r, http.MethodPut, "/api/config/parsed/models", map[string]any{"data": d}, etag); w.Code != http.StatusOK {
		t.Fatalf("put: %d %s", w.Code, w.Body.String())
	}
	second, _ := getParsed(t, r, "models")
	d2 := second.Data.(map[string]any)
	m2 := d2["models"].(map[string]any)["m"].(map[string]any)
	if v, _ := m2["max_output_tokens"].(float64); v != 0 {
		t.Errorf("max_output_tokens = %v", m2["max_output_tokens"])
	}
	if m2["vision"] != false {
		t.Errorf("vision = %v", m2["vision"])
	}
	if p := d2["providers"].(map[string]any)["p"].(map[string]any); p["base_url"] != "" {
		t.Errorf("base_url = %v", p["base_url"])
	}
}

func TestFleetKeyCanBeCleared(t *testing.T) {
	sys, _ := shippedSystemLayer(t)
	b, _ := os.ReadFile(filepath.Join(sys, "agents.json"))
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	m["serper_key"] = "SERPER_KEY"
	b, _ = json.Marshal(m)
	if err := os.WriteFile(filepath.Join(sys, "agents.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	r := newTestEngine(t, editorFiles())
	first, etag := getParsed(t, r, "agent")
	d := first.Data.(map[string]any)
	if d["serper_key"] != "SERPER_KEY" {
		t.Fatalf("serper_key = %v", d["serper_key"])
	}
	d["serper_key"] = ""
	if w := doIfMatch(t, r, http.MethodPut, "/api/config/parsed/agent", map[string]any{"data": d}, etag); w.Code != http.StatusOK {
		t.Fatalf("put: %d %s", w.Code, w.Body.String())
	}
	second, _ := getParsed(t, r, "agent")
	if v := second.Data.(map[string]any)["serper_key"]; v != "" {
		t.Errorf("serper_key = %v", v)
	}
}

func TestModelsPutRefusesDanglingModelRef(t *testing.T) {
	_, home := shippedSystemLayer(t)
	r := newTestEngine(t, editorFiles())
	first, etag := getParsed(t, r, "models")
	d := first.Data.(map[string]any)
	models := d["models"].(map[string]any)
	if _, ok := models["premium"]; !ok {
		t.Fatalf("shipped models lack premium")
	}
	delete(models, "premium")
	w := doIfMatch(t, r, http.MethodPut, "/api/config/parsed/models", map[string]any{"data": d}, etag)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("want 422, got %d %s", w.Code, w.Body.String())
	}
	if b, err := os.ReadFile(filepath.Join(home, "models.json")); err == nil {
		t.Errorf("refused put left models.json: %s", b)
	}
	// A valid put (change a field) is accepted.
	second, etag2 := getParsed(t, r, "models")
	d2 := second.Data.(map[string]any)
	d2["models"].(map[string]any)["premium"].(map[string]any)["context_length"] = 123456
	if w := doIfMatch(t, r, http.MethodPut, "/api/config/parsed/models", map[string]any{"data": d2}, etag2); w.Code != http.StatusOK {
		t.Fatalf("valid put: %d %s", w.Code, w.Body.String())
	}
}
