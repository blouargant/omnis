package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/blouargant/omnis/agent"
	"github.com/blouargant/omnis/internal/configedit"
)

func pluginsEngine(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	rg := r.Group("/api")
	registerConfigRoutes(rg, editorFiles(), newRestartCoordinator(), nil, agent.Options{})
	registerPluginRoutes(rg, nil, agent.Options{})
	return r
}

func listPlugins(t *testing.T, r http.Handler) []map[string]any {
	t.Helper()
	w := do(t, r, http.MethodGet, "/api/plugins", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list: %d %s", w.Code, w.Body.String())
	}
	var resp struct {
		Plugins []map[string]any `json:"plugins"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	return resp.Plugins
}

func TestPluginsRouteListsAndToggles(t *testing.T) {
	_, home := pluginServerEnv(t, "", "")
	r := pluginsEngine(t)
	// The catalogue is published by a resolve; the GET route must not depend on
	// the editor having been opened first.
	ps := listPlugins(t, r)
	if len(ps) != 1 || ps[0]["name"] != "demo" || ps[0]["enabled"] != true {
		t.Fatalf("want demo enabled, got %v", ps)
	}

	w := do(t, r, http.MethodPut, "/api/plugins/demo", map[string]any{"enabled": false})
	if w.Code != http.StatusOK {
		t.Fatalf("disable: %d %s", w.Code, w.Body.String())
	}
	user := readJSONFile(t, filepath.Join(home, "agents.json"))
	dp, _ := user["disabled_plugins"].([]any)
	if len(dp) != 1 || dp[0] != "demo" {
		t.Fatalf("disabled_plugins = %v", user["disabled_plugins"])
	}
	if ps = listPlugins(t, r); ps[0]["enabled"] != false {
		t.Fatalf("want demo disabled, got %v", ps)
	}

	w = do(t, r, http.MethodPut, "/api/plugins/demo", map[string]any{"enabled": true})
	if w.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", w.Code, w.Body.String())
	}
	if u := readJSONFile(t, filepath.Join(home, "agents.json")); u["disabled_plugins"] != nil {
		t.Fatalf("user layer keeps residue after disable-then-enable: %v", u)
	}
	merged, _, err := configedit.LoadMergedSection("agents.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := merged["disabled_plugins"]; ok {
		t.Fatalf("disabled_plugins must be removed when empty: %v", merged["disabled_plugins"])
	}
	if ps = listPlugins(t, r); ps[0]["enabled"] != true {
		t.Fatalf("want demo enabled again, got %v", ps)
	}

	if w = do(t, r, http.MethodPut, "/api/plugins/nope", map[string]any{"enabled": false}); w.Code != http.StatusNotFound {
		t.Fatalf("unknown plugin: want 404, got %d", w.Code)
	}
}

func TestEnableOverridesALowerLayerDisable(t *testing.T) {
	pluginServerEnv(t, `{"agents":["leader"],"router_squad":"none","disabled_plugins":["demo"]}`, "")
	r := pluginsEngine(t)
	if ps := listPlugins(t, r); len(ps) != 1 || ps[0]["enabled"] != false {
		t.Fatalf("setup: want demo disabled, got %v", ps)
	}
	w := do(t, r, http.MethodPut, "/api/plugins/demo", map[string]any{"enabled": true})
	if w.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", w.Code, w.Body.String())
	}
	var resp struct {
		Plugins []map[string]any `json:"plugins"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Plugins) != 1 || resp.Plugins[0]["enabled"] != true {
		t.Fatalf("response must report demo enabled, got %v", resp.Plugins)
	}
	if ps := listPlugins(t, r); ps[0]["enabled"] != true {
		t.Fatalf("fresh GET must report demo enabled, got %v", ps)
	}
}

// pluginMCPEnv is pluginServerEnv with plugin_mcp_servers mapping the demo
// plugin onto a declared `aiforge` server.
func pluginMCPEnv(t *testing.T) (sys, home string) {
	t.Helper()
	sys, home = pluginServerEnv(t, `{"agents":["leader"],"router_squad":"none","plugin_mcp_servers":{"demo":["aiforge"]}}`, "")
	if err := os.WriteFile(filepath.Join(sys, "mcp_config.json"),
		[]byte(`{"servers":{"aiforge":{"type":"http","url":"http://127.0.0.1:1/mcp"}}}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return sys, home
}

func TestPluginsRouteReportsMCPServers(t *testing.T) {
	pluginMCPEnv(t)
	ps := listPlugins(t, pluginsEngine(t))
	if len(ps) != 1 {
		t.Fatalf("want one plugin, got %v", ps)
	}
	got, _ := ps[0]["mcp_servers"].([]any)
	if len(got) != 1 || got[0] != "aiforge" {
		t.Fatalf("demo must report mcp_servers [aiforge], got %v", ps[0]["mcp_servers"])
	}
}

func TestAgentsConfigRoundTripKeepsPluginMCPServers(t *testing.T) {
	_, home := pluginMCPEnv(t)
	r := newTestEngine(t, editorFiles())
	w := do(t, r, http.MethodGet, "/api/config/parsed/agent", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("get: %d %s", w.Code, w.Body.String())
	}
	data := parsedAgentData(t, w.Body.String())
	if w = do(t, r, http.MethodPut, "/api/config/parsed/agent", map[string]any{"data": data}); w.Code != http.StatusOK {
		t.Fatalf("put: %d %s", w.Code, w.Body.String())
	}
	merged, _, err := configedit.LoadMergedSection("agents.json")
	if err != nil {
		t.Fatal(err)
	}
	m, _ := merged["plugin_mcp_servers"].(map[string]any)
	if l, _ := m["demo"].([]any); len(l) != 1 || l[0] != "aiforge" {
		t.Fatalf("plugin_mcp_servers lost on save: %v", merged["plugin_mcp_servers"])
	}
	// The mapped servers and the mcp group are part of the plugin agents' base,
	// so a no-op save forks no overlay for them.
	entries, _ := os.ReadDir(filepath.Join(home, "registry", "agents"))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "demo_") {
			t.Fatalf("unchanged plugin agent forked an overlay: %s", e.Name())
		}
	}
	if ps := listPlugins(t, pluginsEngine(t)); len(ps) != 1 || ps[0]["mcp_servers"] == nil {
		t.Fatalf("demo must still report its servers after a save: %v", ps)
	}
}
