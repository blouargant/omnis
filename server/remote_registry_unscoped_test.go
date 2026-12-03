package main

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/blouargant/omnis/internal/registries"
)

func unscopedFixture(t *testing.T) (*gin.Engine, string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "remote_registries.json")
	err := registries.SaveRegistries(file, []registries.Registry{
		{ID: "a", Name: "A", URL: "https://github.com/x/a", Kinds: []string{"skills"}, Token: "ta"},
		{ID: "b", Name: "B", URL: "https://github.com/x/b", Kinds: []string{"agents"}},
		{ID: "c", Name: "C", URL: "https://github.com/x/c", Kinds: []string{"skills", "mcp", "agents"}, Token: "tc"},
	})
	if err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	read := func() string { return file }
	// A static sibling must keep working next to /:id.
	r.GET("/api/registries/reindex", func(c *gin.Context) { c.JSON(200, gin.H{"available": true}) })
	r.POST("/api/registries/reindex", func(c *gin.Context) { c.JSON(200, gin.H{"ok": true}) })
	registerRemoteRegistryCRUD(r.Group("/api/registries"), read, file, "")
	registerRemoteRegistryCRUD(r.Group("/api/mcp"), read, file, registries.KindMCP)
	registerRemoteRegistryCRUD(r.Group("/api/skills"), read, file, registries.KindSkills)
	return r, file
}

func remotesOf(t *testing.T, body []byte) []map[string]any {
	t.Helper()
	var out struct {
		Remotes []map[string]any `json:"remotes"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	return out.Remotes
}

func TestRegistriesUnscopedListsAll(t *testing.T) {
	r, _ := unscopedFixture(t)
	w := do(t, r, http.MethodGet, "/api/registries", nil)
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	list := remotesOf(t, w.Body.Bytes())
	if len(list) != 3 {
		t.Fatalf("want 3, got %d", len(list))
	}
	for _, e := range list {
		if _, ok := e["token"]; ok {
			t.Fatal("token leaked")
		}
		if _, ok := e["kinds"]; !ok {
			t.Fatal("kinds missing")
		}
	}
	if list[2]["has_token"] != true || list[1]["has_token"] == true {
		t.Fatalf("has_token wrong: %v", list)
	}
	if w := do(t, r, http.MethodGet, "/api/registries/reindex", nil); w.Code != 200 {
		t.Fatalf("reindex GET shadowed: %d", w.Code)
	}
	if w := do(t, r, http.MethodPost, "/api/registries/reindex", nil); w.Code != 200 {
		t.Fatalf("reindex POST shadowed: %d", w.Code)
	}
}

func TestRegistriesUnscopedDeleteRemovesWholeEntry(t *testing.T) {
	r, _ := unscopedFixture(t)
	if w := do(t, r, http.MethodDelete, "/api/registries/c", nil); w.Code != 204 {
		t.Fatalf("%d", w.Code)
	}
	if n := len(remotesOf(t, do(t, r, http.MethodGet, "/api/registries", nil).Body.Bytes())); n != 2 {
		t.Fatalf("want 2, got %d", n)
	}
	if n := len(remotesOf(t, do(t, r, http.MethodGet, "/api/mcp/remotes", nil).Body.Bytes())); n != 0 {
		t.Fatalf("mcp still lists %d", n)
	}
	if w := do(t, r, http.MethodDelete, "/api/registries/nope", nil); w.Code != 404 {
		t.Fatalf("%d", w.Code)
	}
}

func TestRegistriesUnscopedPutKeepsTokenWhenEmpty(t *testing.T) {
	r, file := unscopedFixture(t)
	if w := do(t, r, http.MethodPut, "/api/registries/c", map[string]any{"name": "C2", "token": ""}); w.Code != 204 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	list, _ := registries.LoadRegistries(file)
	if list[2].Token != "tc" || list[2].Name != "C2" || len(list[2].EffectiveKinds()) != 3 {
		t.Fatalf("%+v", list[2])
	}
	if w := do(t, r, http.MethodPut, "/api/registries/c", map[string]any{"kinds": []string{"skills"}}); w.Code != 204 {
		t.Fatalf("%d", w.Code)
	}
	list, _ = registries.LoadRegistries(file)
	if k := list[2].EffectiveKinds(); len(k) != 1 || k[0] != "skills" {
		t.Fatalf("%v", k)
	}
	if w := do(t, r, http.MethodPut, "/api/registries/nope", map[string]any{"name": "x"}); w.Code != 404 {
		t.Fatalf("%d", w.Code)
	}
}

func TestRegistriesUnscopedPostNeedsKinds(t *testing.T) {
	r, _ := unscopedFixture(t)
	w := do(t, r, http.MethodPost, "/api/registries", map[string]any{"url": "https://github.com/x/new"})
	if w.Code != 400 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	w = do(t, r, http.MethodPost, "/api/registries", map[string]any{"url": "https://github.com/x/new", "kinds": []string{"bogus"}})
	if w.Code != 400 {
		t.Fatalf("bogus kinds: %d", w.Code)
	}
	w = do(t, r, http.MethodPost, "/api/registries", map[string]any{"url": "https://github.com/x/new", "kinds": []string{"mcp"}})
	if w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}

func TestRegistriesPostMergeAppliesTokenAndName(t *testing.T) {
	r, file := unscopedFixture(t)
	w := do(t, r, http.MethodPost, "/api/registries", map[string]any{
		"url": "https://github.com/x/b", "kinds": []string{"skills"}, "name": " Renamed ", "token": " newtok ",
	})
	if w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	list, _ := registries.LoadRegistries(file)
	if list[1].Name != "Renamed" || list[1].Token != "newtok" || len(list[1].EffectiveKinds()) != 2 {
		t.Fatalf("%+v", list[1])
	}
	// An empty name and token clear nothing.
	w = do(t, r, http.MethodPost, "/api/registries", map[string]any{"url": "https://github.com/x/b", "kinds": []string{"mcp"}})
	if w.Code != 201 {
		t.Fatalf("%d", w.Code)
	}
	list, _ = registries.LoadRegistries(file)
	if list[1].Name != "Renamed" || list[1].Token != "newtok" {
		t.Fatalf("%+v", list[1])
	}
}

func TestScopedDeleteStillDemotes(t *testing.T) {
	r, file := unscopedFixture(t)
	if w := do(t, r, http.MethodDelete, "/api/skills/remotes/c", nil); w.Code != 204 {
		t.Fatalf("%d", w.Code)
	}
	list, _ := registries.LoadRegistries(file)
	if len(list) != 3 || len(list[2].EffectiveKinds()) != 2 || list[2].Serves("skills") {
		t.Fatalf("%+v", list)
	}
}
