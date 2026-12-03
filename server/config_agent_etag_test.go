package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func seedAgentFleetForETag(t *testing.T, models string) (sys, home string) {
	t.Helper()
	sys, home = agentLayersSetup(t)
	seedSysAgentEntry(t, sys, "leader", `{"name":"leader","description":"Leader","enabled":true,"leader":true,"builtin":true,"allow_file_attachments":false,"model_ref":"x","tools":["Read"]}`)
	if err := os.WriteFile(filepath.Join(sys, "agents.json"), []byte(`{"agents":["leader"],"squads":[{"name":"System","leader":"leader","members":[]}]}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sys, "models.json"), []byte(models), 0o644); err != nil {
		t.Fatal(err)
	}
	return sys, home
}

const etagModels = `{"models":{"x":{"provider":"openai","model":"mx","input_token_price_per_million":1}}}`

func TestAgentETagIgnoresModelsChange(t *testing.T) {
	sys, _ := seedAgentFleetForETag(t, etagModels)
	r := newTestEngine(t, editorFiles())
	p, etag := getParsed(t, r, "agent")
	changed := `{"models":{"x":{"provider":"openai","model":"mx2","input_token_price_per_million":2}}}`
	if err := os.WriteFile(filepath.Join(sys, "models.json"), []byte(changed), 0o644); err != nil {
		t.Fatal(err)
	}
	_, etag2 := getParsed(t, r, "agent")
	if etag != etag2 {
		t.Fatalf("etag changed with models.json: %s -> %s", etag, etag2)
	}
	if w := doIfMatch(t, r, http.MethodPut, "/api/config/parsed/agent", map[string]any{"data": p.Data}, etag); w.Code != http.StatusOK {
		t.Fatalf("put: %d %s", w.Code, w.Body.String())
	}
}

func TestAgentETagSeesAgentFileChange(t *testing.T) {
	sys, _ := seedAgentFleetForETag(t, etagModels)
	r := newTestEngine(t, editorFiles())
	p, etag := getParsed(t, r, "agent")
	if err := os.WriteFile(filepath.Join(sys, "registry/agents/leader/instruction.md"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if w := doIfMatch(t, r, http.MethodPut, "/api/config/parsed/agent", map[string]any{"data": p.Data}, etag); w.Code != http.StatusConflict {
		t.Fatalf("want 409, got %d %s", w.Code, w.Body.String())
	}
}

func TestAgentGetReturnsOwnModelRefUnderOverride(t *testing.T) {
	sys, home := seedAgentFleetForETag(t, `{"override_model_enabled":true,"override_model_ref":"y","models":{"x":{"provider":"openai","model":"mx"},"y":{"provider":"openai","model":"my"}}}`)
	seedSysAgentEntry(t, sys, "b", `{"name":"b","description":"B","enabled":true,"leader":false,"builtin":true,"allow_file_attachments":false,"tools":["Read"]}`)
	if err := os.WriteFile(filepath.Join(sys, "agents.json"), []byte(`{"agents":["leader","b"],"squads":[{"name":"System","leader":"leader","members":["b"]}]}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := newTestEngine(t, editorFiles())
	p, _ := getParsed(t, r, "agent")
	refs := map[string]any{}
	for _, a := range p.Data.(map[string]any)["agents"].([]any) {
		am := a.(map[string]any)
		refs[am["name"].(string)] = am["model_ref"]
	}
	if refs["leader"] != "x" {
		t.Fatalf("leader model_ref = %v, want x", refs["leader"])
	}
	if v, _ := refs["b"].(string); v != "" {
		t.Fatalf("b model_ref = %v, want empty", refs["b"])
	}
	if w := do(t, r, http.MethodPut, "/api/config/parsed/agent", map[string]any{"data": p.Data}); w.Code != http.StatusOK {
		t.Fatalf("put: %d %s", w.Code, w.Body.String())
	}
	for _, n := range []string{"leader", "b"} {
		if b, err := os.ReadFile(filepath.Join(home, "registry/agents", n, "agent.json")); err == nil {
			var m map[string]any
			_ = json.Unmarshal(b, &m)
			if _, ok := m["model_ref"]; ok {
				t.Fatalf("%s overlay gained model_ref: %s", n, b)
			}
		}
	}
}
