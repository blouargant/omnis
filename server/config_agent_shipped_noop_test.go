package main

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// shippedSystemLayer copies the repo's config/ and registry/ into a temp
// system layer (the shape /etc/omnis has once packaged) and isolates the chain.
func shippedSystemLayer(t *testing.T) (sys, home string) {
	t.Helper()
	repo, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	sys, home = agentLayersSetup(t)
	for _, src := range []string{"config", "registry"} {
		dst := sys
		if src == "registry" {
			dst = filepath.Join(sys, "registry")
		}
		if err := os.MkdirAll(dst, 0o755); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("cp", "-a", filepath.Join(repo, src)+"/.", dst).CombinedOutput(); err != nil {
			t.Fatalf("cp %s: %v %s", src, err, out)
		}
	}
	return sys, home
}

func userAgentFiles(t *testing.T, home string) []string {
	t.Helper()
	var out []string
	_ = filepath.Walk(filepath.Join(home, "registry"), func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			out = append(out, p)
		}
		return nil
	})
	return out
}

func TestShippedAgentSectionNoOpWritesNothing(t *testing.T) {
	_, home := shippedSystemLayer(t)
	r := newTestEngine(t, editorFiles())
	first, etag := getParsed(t, r, "agent")
	agents, _ := first.Data.(map[string]any)["agents"].([]any)
	if len(agents) < 10 {
		t.Fatalf("expected the shipped fleet, got %d agents", len(agents))
	}
	w := doIfMatch(t, r, http.MethodPut, "/api/config/parsed/agent", map[string]any{"data": first.Data}, etag)
	if w.Code != http.StatusOK {
		t.Fatalf("put: %d %s", w.Code, w.Body.String())
	}
	for _, f := range userAgentFiles(t, home) {
		b, _ := os.ReadFile(f)
		t.Errorf("no-op save wrote %s: %s", f, b)
	}
	if b, err := os.ReadFile(filepath.Join(home, "agents.json")); err == nil {
		t.Errorf("no-op save wrote agents.json: %s", b)
	}

	// Second case: change one field of one agent.
	second, etag2 := getParsed(t, r, "agent")
	for _, raw := range second.Data.(map[string]any)["agents"].([]any) {
		am := raw.(map[string]any)
		if am["name"] == "coder" {
			am["description"] = "Edited coder"
		}
	}
	w = doIfMatch(t, r, http.MethodPut, "/api/config/parsed/agent", map[string]any{"data": second.Data}, etag2)
	if w.Code != http.StatusOK {
		t.Fatalf("put 2: %d %s", w.Code, w.Body.String())
	}
	files := userAgentFiles(t, home)
	want := filepath.Join(home, "registry/agents/coder/agent.json")
	if len(files) != 1 || files[0] != want {
		t.Fatalf("want only %s, got %v", want, files)
	}
	b, _ := os.ReadFile(want)
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if len(m) != 1 || m["description"] != "Edited coder" {
		t.Fatalf("overlay should hold only description: %s", b)
	}
}
