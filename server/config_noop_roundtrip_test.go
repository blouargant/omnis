package main

import (
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/blouargant/omnis/internal/registries"
)

// snapshotTree returns every regular file under root as relative path -> bytes.
func snapshotTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		b, rerr := os.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		rel, _ := filepath.Rel(root, p)
		out[rel] = string(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func assertTreeUnchanged(t *testing.T, label string, before, after map[string]string) {
	t.Helper()
	for p, b := range after {
		old, ok := before[p]
		if !ok {
			t.Errorf("%s: new file %s: %s", label, p, b)
		} else if old != b {
			t.Errorf("%s: %s changed", label, p)
		}
	}
	for p := range before {
		if _, ok := after[p]; !ok {
			t.Errorf("%s: file %s removed", label, p)
		}
	}
}

// A GET followed by a PUT of the same data must write nothing, for every
// section the Settings dialog edits (user home and system layer untouched,
// the settings history journal included).
func TestEverySectionNoOpRoundTripWritesNothing(t *testing.T) {
	sys, home := shippedSystemLayer(t)
	r := newTestEngine(t, editorFiles())

	roundTrip := func(label string) {
		t.Helper()
		for _, name := range []string{"agent", "models", "mcp", "a2a", "permissions", "hooks"} {
			sysBefore, homeBefore := snapshotTree(t, sys), snapshotTree(t, home)
			p, etag := getParsed(t, r, name)
			w := doIfMatch(t, r, http.MethodPut, "/api/config/parsed/"+name, map[string]any{"data": p.Data}, etag)
			if w.Code != http.StatusOK {
				t.Fatalf("%s/%s put: %d %s", label, name, w.Code, w.Body.String())
			}
			assertTreeUnchanged(t, label+"/"+name+" home", homeBefore, snapshotTree(t, home))
			assertTreeUnchanged(t, label+"/"+name+" system", sysBefore, snapshotTree(t, sys))
		}
	}
	roundTrip("shipped")

	// A user layer holding one agent overlay: still no write. The overlay is
	// seeded in the writer's canonical form (indented, trailing newline): an
	// existing overlay is deliberately rewritten in that form on save.
	overlay := filepath.Join(home, "registry/agents/coder")
	if err := os.MkdirAll(overlay, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(overlay, "agent.json"), []byte("{\n  \"description\": \"Custom coder\"\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	roundTrip("overlay")
}

func TestRegistriesNoOpPutWritesNothing(t *testing.T) {
	_, home := shippedSystemLayer(t)
	file := filepath.Join(home, "remote_registries.json")
	if err := registries.SaveRegistries(file, []registries.Registry{
		{ID: "a", Name: "A", URL: "https://github.com/x/a", Kinds: []string{"skills", "agents"}, Token: "ta"},
		{ID: "b", Name: "B", URL: "https://gitlab.com/x/b", Provider: "gitlab", Kinds: []string{"mcp"}},
	}); err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	registerRemoteRegistryCRUD(r.Group("/api/registries"), func() string { return file }, file, "")

	before := snapshotTree(t, home)
	w := do(t, r, http.MethodGet, "/api/registries", nil)
	if w.Code != 200 {
		t.Fatalf("list: %d", w.Code)
	}
	for _, e := range remotesOf(t, w.Body.Bytes()) {
		body := map[string]any{"name": e["name"], "url": e["url"], "kinds": e["kinds"]}
		if p, ok := e["provider"]; ok {
			body["provider"] = p
		}
		if w := do(t, r, http.MethodPut, "/api/registries/"+e["id"].(string), body); w.Code != http.StatusNoContent {
			t.Fatalf("put %v: %d %s", e["id"], w.Code, w.Body.String())
		}
	}
	assertTreeUnchanged(t, "registries", before, snapshotTree(t, home))
}
