package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/blouargant/omnis/agent"
	"github.com/blouargant/omnis/internal/identity"
	"github.com/blouargant/omnis/internal/paths"
	"github.com/blouargant/omnis/internal/sessions"
)

// envTestConfig is a connector iaparc with two environments (test, the
// default, and lab) plus an unrelated stdio server.
const envTestConfig = `{"servers":{
 "iaparc":{"type":"http","url":"https://t.example/mcp","environment":{"label":"test","default":true}},
 "iaparc-lab":{"type":"http","url":"https://l.example/mcp","environment":{"of":"iaparc","label":"lab"}},
 "fs":{"command":"true"}}}`

func envServe(t *testing.T, h http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var r *http.Request
	if body != nil {
		b, _ := json.Marshal(body)
		r = httptest.NewRequest(method, path, bytes.NewReader(b))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestMCPEnvironmentsRoute(t *testing.T) {
	seedConfigFile(t, "mcp_config.json", envTestConfig)
	engine := newEngine(serverDeps{Registry: sessions.NewEmptyRegistry(), rootCtx: context.Background()})
	w := envServe(t, engine, http.MethodGet, "/api/mcp/environments", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		Connectors []struct {
			Name         string `json:"name"`
			Environments []struct {
				Server  string `json:"server"`
				Label   string `json:"label"`
				URL     string `json:"url"`
				Default bool   `json:"default"`
			} `json:"environments"`
		} `json:"connectors"`
		DefaultLocked *bool `json:"default_locked"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Connectors) != 1 || body.Connectors[0].Name != "iaparc" {
		t.Fatalf("connectors = %+v", body.Connectors)
	}
	envs := body.Connectors[0].Environments
	if len(envs) != 2 || envs[0].Server != "iaparc" || envs[0].Label != "test" || !envs[0].Default ||
		envs[0].URL != "https://t.example/mcp" || envs[1].Server != "iaparc-lab" || envs[1].Label != "lab" || envs[1].Default {
		t.Fatalf("environments = %+v", envs)
	}
	if body.DefaultLocked == nil || *body.DefaultLocked {
		t.Fatalf("default_locked = %v, want false outside cookie mode", body.DefaultLocked)
	}

	// No connector ⇒ an empty list, never null.
	seedConfigFile(t, "mcp_config.json", `{"servers":{"fs":{"command":"true"}}}`)
	w = envServe(t, engine, http.MethodGet, "/api/mcp/environments", nil)
	if !strings.Contains(w.Body.String(), `"connectors":[]`) {
		t.Fatalf("want an empty list, got %s", w.Body.String())
	}
}

func TestPatchCollectionBindsEnvironment(t *testing.T) {
	seedConfigFile(t, "mcp_config.json", envTestConfig)
	if _, _, err := sessions.AddCollection("Lab"); err != nil {
		t.Fatal(err)
	}
	engine := newEngine(serverDeps{Registry: sessions.NewEmptyRegistry(), rootCtx: context.Background()})
	cols := sessions.CollectionsIn(paths.ConfigWriteDir())

	w := envServe(t, engine, http.MethodPatch, "/api/collections/Lab", map[string]any{"mcp_environments": map[string]string{"IAPARC": "iaparc-lab"}})
	if w.Code != http.StatusOK {
		t.Fatalf("bind: %d %s", w.Code, w.Body.String())
	}
	if got := cols.MCPEnvironments("Lab"); got["iaparc"] != "iaparc-lab" {
		t.Fatalf("bindings = %v", got)
	}

	// GET /api/collections rows carry the bindings.
	w = envServe(t, engine, http.MethodGet, "/api/collections", nil)
	var list struct {
		Collections []struct {
			Name            string            `json:"name"`
			MCPEnvironments map[string]string `json:"mcp_environments"`
		} `json:"collections"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	found := false
	for _, c := range list.Collections {
		if c.Name == "Lab" {
			found = c.MCPEnvironments["iaparc"] == "iaparc-lab"
		}
	}
	if !found {
		t.Fatalf("row of Lab lacks its binding: %s", w.Body.String())
	}

	// A server that is not an environment of that connector, or an unknown
	// connector: 400, nothing written.
	for _, bad := range []map[string]string{{"iaparc": "fs"}, {"iaparc": "iaparc-gone"}, {"nope": "iaparc"}} {
		w = envServe(t, engine, http.MethodPatch, "/api/collections/Lab", map[string]any{"mcp_environments": bad, "name": "Renamed"})
		if w.Code != http.StatusBadRequest {
			t.Fatalf("%v: want 400, got %d %s", bad, w.Code, w.Body.String())
		}
	}
	if got := cols.MCPEnvironments("Lab"); got["iaparc"] != "iaparc-lab" {
		t.Fatalf("a refused PATCH changed the bindings: %v", got)
	}
	if known, _ := cols.ListCollections(); len(known) != 1 || known[0] != "Lab" {
		t.Fatalf("a refused PATCH renamed the collection: %v", known)
	}

	// "" removes the binding.
	w = envServe(t, engine, http.MethodPatch, "/api/collections/Lab", map[string]any{"mcp_environments": map[string]string{"iaparc": ""}})
	if w.Code != http.StatusOK {
		t.Fatalf("remove: %d %s", w.Code, w.Body.String())
	}
	if got := cols.MCPEnvironments("Lab"); len(got) != 0 {
		t.Fatalf("bindings after removal = %v", got)
	}

	// General accepts bindings ("none" included) but nothing else.
	w = envServe(t, engine, http.MethodPatch, "/api/collections/General", map[string]any{"mcp_environments": map[string]string{"iaparc": "none"}})
	if w.Code != http.StatusOK {
		t.Fatalf("General: %d %s", w.Code, w.Body.String())
	}
	if got := cols.MCPEnvironments(""); got["iaparc"] != "none" {
		t.Fatalf("General bindings = %v", got)
	}
	w = envServe(t, engine, http.MethodPatch, "/api/collections/General", map[string]any{"name": "X"})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("General rename: want 400, got %d", w.Code)
	}
}

func TestSessionMCPReportsEnvironment(t *testing.T) {
	seedConfigFile(t, "mcp_config.json", envTestConfig)
	for _, n := range []string{"Lab", "Stale"} {
		if _, _, err := sessions.AddCollection(n); err != nil {
			t.Fatal(err)
		}
	}
	cols := sessions.CollectionsIn(paths.ConfigWriteDir())
	if err := cols.SetMCPEnvironment("Lab", "iaparc", "iaparc-lab"); err != nil {
		t.Fatal(err)
	}
	// A binding to an environment deleted by hand: none, never the default.
	if err := cols.SetMCPEnvironment("Stale", "iaparc", "iaparc-old"); err != nil {
		t.Fatal(err)
	}
	reg := sessions.NewEmptyRegistry()
	lab := reg.New("")
	lab.Collection = "Lab"
	general := reg.New("")
	stale := reg.New("")
	stale.Collection = "Stale"
	agent.SetMCPBindingResolver(mcpBindingResolver(reg, func(string) string { return userRoot("") }))
	defer agent.SetMCPBindingResolver(nil)

	engine := newEngine(serverDeps{Registry: reg, rootCtx: context.Background()})
	get := func(id string) map[string]any {
		t.Helper()
		w := envServe(t, engine, http.MethodGet, "/api/sessions/"+id+"/mcp", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
		var body struct {
			Environments map[string]any `json:"environments"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.Environments
	}
	envOf := func(m map[string]any) (string, string) {
		e, _ := m["iaparc"].(map[string]any)
		s, _ := e["server"].(string)
		l, _ := e["label"].(string)
		return s, l
	}
	if s, l := envOf(get(lab.ID)); s != "iaparc-lab" || l != "lab" {
		t.Fatalf("Lab session: %q %q", s, l)
	}
	if s, l := envOf(get(general.ID)); s != "iaparc" || l != "test" {
		t.Fatalf("General session: %q %q (want the default)", s, l)
	}
	envs := get(stale.ID)
	if v, ok := envs["iaparc"]; !ok || v != nil {
		t.Fatalf("stale binding: want iaparc: null, got %v", envs)
	}
}

func TestMCPSaveKeepsEnvironmentKey(t *testing.T) {
	p := seedConfigFile(t, "mcp_config.json", envTestConfig)
	r := newTestEngine(t, editorFiles())
	w := do(t, r, http.MethodGet, "/api/config/parsed/mcp", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("get: %d %s", w.Code, w.Body.String())
	}
	var got struct {
		Data any `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	// Edit an unrelated server so the save really writes the file.
	got.Data.(map[string]any)["servers"].(map[string]any)["fs"].(map[string]any)["command"] = "false"
	w = do(t, r, http.MethodPut, "/api/config/parsed/mcp", map[string]any{"data": got.Data})
	if w.Code != http.StatusOK {
		t.Fatalf("put: %d %s", w.Code, w.Body.String())
	}
	raw, _ := os.ReadFile(p)
	if !strings.Contains(string(raw), `"false"`) {
		t.Fatalf("the save did not write:\n%s", raw)
	}
	var onDisk struct {
		Servers map[string]struct {
			Environment *struct {
				Of      string `json:"of"`
				Label   string `json:"label"`
				Default bool   `json:"default"`
			} `json:"environment"`
		} `json:"servers"`
	}
	if err := json.Unmarshal(raw, &onDisk); err != nil {
		t.Fatal(err)
	}
	par, lab := onDisk.Servers["iaparc"].Environment, onDisk.Servers["iaparc-lab"].Environment
	if par == nil || !par.Default || par.Label != "test" || lab == nil || lab.Of != "iaparc" || lab.Label != "lab" {
		t.Fatalf("environment key lost on an unchanged save:\n%s", raw)
	}
}

// putMCP PUTs servers (the whole servers map) through r.
func putMCP(t *testing.T, r http.Handler, servers map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	return do(t, r, http.MethodPut, "/api/config/parsed/mcp", map[string]any{"data": map[string]any{"servers": servers}})
}

func envServers(t *testing.T) map[string]any {
	t.Helper()
	var doc struct {
		Servers map[string]any `json:"servers"`
	}
	if err := json.Unmarshal([]byte(envTestConfig), &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Servers
}

func TestMCPSaveRefusesDeletingBoundEnvironment(t *testing.T) {
	p := seedConfigFile(t, "mcp_config.json", envTestConfig)
	if _, _, err := sessions.AddCollection("Lab"); err != nil {
		t.Fatal(err)
	}
	if err := sessions.CollectionsIn(paths.ConfigWriteDir()).SetMCPEnvironment("Lab", "iaparc", "iaparc-lab"); err != nil {
		t.Fatal(err)
	}
	r := newTestEngine(t, editorFiles())
	servers := envServers(t)
	delete(servers, "iaparc-lab")
	w := putMCP(t, r, servers)
	if w.Code != http.StatusConflict {
		t.Fatalf("want 409, got %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"blockers"`) || !strings.Contains(w.Body.String(), "Lab") {
		t.Fatalf("409 must name the binding collection: %s", w.Body.String())
	}
	if raw, _ := os.ReadFile(p); !strings.Contains(string(raw), "iaparc-lab") {
		t.Fatalf("a refused save wrote the file:\n%s", raw)
	}

	// Unbound ⇒ the delete goes through.
	if err := sessions.CollectionsIn(paths.ConfigWriteDir()).SetMCPEnvironment("Lab", "iaparc", ""); err != nil {
		t.Fatal(err)
	}
	if w := putMCP(t, r, servers); w.Code != http.StatusOK {
		t.Fatalf("unbound delete: %d %s", w.Code, w.Body.String())
	}
}

func TestMCPSaveRefusesDeletingParentWithEnvironments(t *testing.T) {
	seedConfigFile(t, "mcp_config.json", envTestConfig)
	r := newTestEngine(t, editorFiles())
	servers := envServers(t)
	delete(servers, "iaparc")
	w := putMCP(t, r, servers)
	if w.Code != http.StatusConflict {
		t.Fatalf("want 409, got %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "iaparc-lab") {
		t.Fatalf("409 must name the remaining environment: %s", w.Body.String())
	}
	// Parent and its environments removed together is fine.
	delete(servers, "iaparc-lab")
	if w := putMCP(t, r, servers); w.Code != http.StatusOK {
		t.Fatalf("connector removed whole: %d %s", w.Code, w.Body.String())
	}
}

func TestCookieModeRefusesDefaultChange(t *testing.T) {
	seedConfigFile(t, "mcp_config.json", envTestConfig)
	// A binding in another user's root blocks a delete too (every root is scanned).
	bob := userRoot("bob")
	if err := os.MkdirAll(bob, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := sessions.CollectionsIn(bob).AddCollection("Lab"); err != nil {
		t.Fatal(err)
	}
	if err := sessions.CollectionsIn(bob).SetMCPEnvironment("Lab", "iaparc", "iaparc-lab"); err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(identity.WithIdentity(c.Request.Context(), identity.Identity{Login: "alice"}))
	})
	registerConfigRoutes(r.Group("/api"), editorFiles(), newRestartCoordinator(), nil, agent.Options{})

	servers := envServers(t)
	lab := servers["iaparc-lab"].(map[string]any)
	lab["environment"] = map[string]any{"of": "iaparc", "label": "lab", "default": true}
	servers["iaparc"].(map[string]any)["environment"] = map[string]any{"label": "test"}
	w := putMCP(t, r, servers)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "default") {
		t.Fatalf("default change in cookie mode: want 409, got %d %s", w.Code, w.Body.String())
	}

	// Adding an environment stays allowed.
	servers = envServers(t)
	servers["iaparc-pre"] = map[string]any{"type": "http", "url": "https://p.example/mcp", "environment": map[string]any{"of": "iaparc", "label": "pre"}}
	if w := putMCP(t, r, servers); w.Code != http.StatusOK {
		t.Fatalf("add environment: %d %s", w.Code, w.Body.String())
	}

	// bob's binding blocks deleting iaparc-lab even for alice, counted but
	// not named (another user's collection names stay private).
	delete(servers, "iaparc-lab")
	if w := putMCP(t, r, servers); w.Code != http.StatusConflict || strings.Contains(w.Body.String(), "Lab") || !strings.Contains(w.Body.String(), "other users") {
		t.Fatalf("delete bound in another root: want 409, got %d %s", w.Code, w.Body.String())
	}
}

// cookieConfigEngine is the config routes as user alice in cookie mode.
func cookieConfigEngine() *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(identity.WithIdentity(c.Request.Context(), identity.Identity{Login: "alice"}))
	})
	registerConfigRoutes(r.Group("/api"), editorFiles(), newRestartCoordinator(), nil, agent.Options{})
	return r
}

// The "Add environment" flow on a plain server flags the parent default in
// the same save: in cookie mode that creates a connector, it changes no
// shared default.
func TestCookieModeAllowsCreatingConnector(t *testing.T) {
	seedConfigFile(t, "mcp_config.json", `{"servers":{"iaparc":{"type":"http","url":"https://t.example/mcp"}}}`)
	r := cookieConfigEngine()
	w := putMCP(t, r, map[string]any{
		"iaparc":     map[string]any{"type": "http", "url": "https://t.example/mcp", "environment": map[string]any{"label": "test", "default": true}},
		"iaparc-lab": map[string]any{"type": "http", "url": "https://l.example/mcp", "environment": map[string]any{"of": "iaparc", "label": "lab"}},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("create connector in cookie mode: want 200, got %d %s", w.Code, w.Body.String())
	}
}

func TestCookieModeAllowsRemovingWholeConnector(t *testing.T) {
	seedConfigFile(t, "mcp_config.json", envTestConfig)
	r := cookieConfigEngine()
	servers := envServers(t)
	delete(servers, "iaparc")
	delete(servers, "iaparc-lab")
	if w := putMCP(t, r, servers); w.Code != http.StatusOK {
		t.Fatalf("remove whole connector in cookie mode: want 200, got %d %s", w.Code, w.Body.String())
	}
}

func TestCookieModeRefusesDroppingDefault(t *testing.T) {
	seedConfigFile(t, "mcp_config.json", envTestConfig)
	r := cookieConfigEngine()
	servers := envServers(t)
	servers["iaparc"].(map[string]any)["environment"] = map[string]any{"label": "test"}
	if w := putMCP(t, r, servers); w.Code != http.StatusConflict {
		t.Fatalf("default → none in cookie mode: want 409, got %d %s", w.Code, w.Body.String())
	}
}

func TestMCPEnvironmentsDefaultLockedInCookieMode(t *testing.T) {
	seedConfigFile(t, "mcp_config.json", envTestConfig)
	h := handleMCPEnvironments(serverDeps{Cookie: &cookieAuth{}})
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/api/mcp/environments", h)
	w := envServe(t, r, http.MethodGet, "/api/mcp/environments", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"default_locked":true`) {
		t.Fatalf("want default_locked true, got %d %s", w.Code, w.Body.String())
	}
}

func TestPatchCollectionBindsAndRenames(t *testing.T) {
	seedConfigFile(t, "mcp_config.json", envTestConfig)
	if _, _, err := sessions.AddCollection("Lab"); err != nil {
		t.Fatal(err)
	}
	engine := newEngine(serverDeps{Registry: sessions.NewEmptyRegistry(), rootCtx: context.Background()})
	w := envServe(t, engine, http.MethodPatch, "/api/collections/Lab", map[string]any{"name": "Lab2", "mcp_environments": map[string]string{"iaparc": "iaparc-lab"}})
	if w.Code != http.StatusOK {
		t.Fatalf("bind+rename: %d %s", w.Code, w.Body.String())
	}
	cols := sessions.CollectionsIn(paths.ConfigWriteDir())
	if got := cols.MCPEnvironments("Lab2"); got["iaparc"] != "iaparc-lab" {
		t.Fatalf("binding not on the new name: %v", got)
	}

	// Bindings for an unknown collection: 404, like the rest of the handler.
	w = envServe(t, engine, http.MethodPatch, "/api/collections/Nope", map[string]any{"mcp_environments": map[string]string{"iaparc": "iaparc-lab"}})
	if w.Code != http.StatusNotFound {
		t.Fatalf("unknown collection: want 404, got %d %s", w.Code, w.Body.String())
	}
}

// Deleting the last other environment collapses the connector to its parent,
// which then mounts plainly for every collection.
func TestMCPSaveRefusesCollapseWhenChildWasDefault(t *testing.T) {
	seedConfigFile(t, "mcp_config.json", `{"servers":{
 "iaparc":{"type":"http","url":"https://t.example/mcp","environment":{"label":"test"}},
 "iaparc-lab":{"type":"http","url":"https://l.example/mcp","environment":{"of":"iaparc","label":"lab","default":true}}}}`)
	r := newTestEngine(t, editorFiles())
	w := putMCP(t, r, map[string]any{
		"iaparc": map[string]any{"type": "http", "url": "https://t.example/mcp", "environment": map[string]any{"label": "test"}},
	})
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "default") {
		t.Fatalf("collapse with child default: want 409, got %d %s", w.Code, w.Body.String())
	}
}

func TestMCPSaveRefusesCollapseWhenCollectionChoseNone(t *testing.T) {
	seedConfigFile(t, "mcp_config.json", envTestConfig)
	if _, _, err := sessions.AddCollection("Quiet"); err != nil {
		t.Fatal(err)
	}
	if err := sessions.CollectionsIn(paths.ConfigWriteDir()).SetMCPEnvironment("Quiet", "iaparc", "none"); err != nil {
		t.Fatal(err)
	}
	r := newTestEngine(t, editorFiles())
	servers := envServers(t)
	delete(servers, "iaparc-lab")
	w := putMCP(t, r, servers)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Quiet") {
		t.Fatalf("collapse with a none binding: want 409 naming Quiet, got %d %s", w.Code, w.Body.String())
	}
	// Without the none binding the collapse is allowed (parent was default).
	if err := sessions.CollectionsIn(paths.ConfigWriteDir()).SetMCPEnvironment("Quiet", "iaparc", ""); err != nil {
		t.Fatal(err)
	}
	if w := putMCP(t, r, servers); w.Code != http.StatusOK {
		t.Fatalf("collapse to the default parent: want 200, got %d %s", w.Code, w.Body.String())
	}
}

func TestCookieModeRefusesCreatingConnectorWithChildDefault(t *testing.T) {
	plain := `{"servers":{"iaparc":{"type":"http","url":"https://t.example/mcp"}}}`
	cases := map[string]map[string]any{
		"child default": {
			"iaparc":     map[string]any{"type": "http", "url": "https://t.example/mcp", "environment": map[string]any{"label": "test"}},
			"iaparc-lab": map[string]any{"type": "http", "url": "https://l.example/mcp", "environment": map[string]any{"of": "iaparc", "label": "lab", "default": true}},
		},
		"no default": {
			"iaparc":     map[string]any{"type": "http", "url": "https://t.example/mcp", "environment": map[string]any{"label": "test"}},
			"iaparc-lab": map[string]any{"type": "http", "url": "https://l.example/mcp", "environment": map[string]any{"of": "iaparc", "label": "lab"}},
		},
		"new parent": {
			"iaparc":    map[string]any{"type": "http", "url": "https://t.example/mcp"},
			"other":     map[string]any{"type": "http", "url": "https://o.example/mcp", "environment": map[string]any{"label": "a", "default": true}},
			"other-lab": map[string]any{"type": "http", "url": "https://ol.example/mcp", "environment": map[string]any{"of": "other", "label": "lab"}},
		},
	}
	for name, servers := range cases {
		t.Run(name, func(t *testing.T) {
			seedConfigFile(t, "mcp_config.json", plain)
			r := cookieConfigEngine()
			if w := putMCP(t, r, servers); w.Code != http.StatusConflict {
				t.Fatalf("want 409, got %d %s", w.Code, w.Body.String())
			}
		})
	}
	// Outside cookie mode the same save goes through.
	seedConfigFile(t, "mcp_config.json", plain)
	if w := putMCP(t, newTestEngine(t, editorFiles()), cases["child default"]); w.Code != http.StatusOK {
		t.Fatalf("token mode: want 200, got %d %s", w.Code, w.Body.String())
	}
}

// A session filed under an archived collection keeps that collection's
// bindings, never General's; unreadable ⇒ none.
func TestBindingResolverArchivedCollection(t *testing.T) {
	seedConfigFile(t, "mcp_config.json", envTestConfig)
	cols := sessions.CollectionsIn(paths.ConfigWriteDir())
	if _, _, err := sessions.AddCollection("Lab"); err != nil {
		t.Fatal(err)
	}
	if err := cols.SetMCPEnvironment("Lab", "iaparc", "iaparc-lab"); err != nil {
		t.Fatal(err)
	}
	if err := cols.SetMCPEnvironment("", "iaparc", "none"); err != nil {
		t.Fatal(err)
	}
	if _, err := cols.ArchiveCollection("Lab"); err != nil {
		t.Fatal(err)
	}
	reg := sessions.NewEmptyRegistry()
	s := reg.New("")
	s.Collection = "Lab"
	res := mcpBindingResolver(reg, func(string) string { return userRoot("") })
	if got := res(s.ID)["iaparc"]; got != "iaparc-lab" {
		t.Fatalf("archived collection: want iaparc-lab, got %q", got)
	}
	if err := os.WriteFile(cols.ArchivePath(), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := res(s.ID)["iaparc"]; got != "none" {
		t.Fatalf("unreadable archive: want none, got %q", got)
	}
}
