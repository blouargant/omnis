package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/blouargant/omnis/agent"
	mcpcfg "github.com/blouargant/omnis/internal/mcp"
	"github.com/blouargant/omnis/internal/paths"
	"github.com/blouargant/omnis/internal/sessions"
)

const srvTestConfig = `{"servers":{
 "alpha":{"type":"http","url":"https://A.example/mcp/"},
 "beta":{"type":"http","url":"https://a.example/mcp"},
 "gamma":{"command":"true"}}}`

func TestPatchCollectionMCPServers(t *testing.T) {
	seedConfigFile(t, "mcp_config.json", srvTestConfig)
	if _, _, err := sessions.AddCollection("Lab"); err != nil {
		t.Fatal(err)
	}
	engine := newEngine(serverDeps{Registry: sessions.NewEmptyRegistry(), rootCtx: context.Background()})
	cols := sessions.CollectionsIn(paths.ConfigWriteDir())

	w := envServe(t, engine, http.MethodPatch, "/api/collections/Lab", map[string]any{"mcp_servers": []string{"Alpha", "gamma", "alpha"}})
	if w.Code != http.StatusOK {
		t.Fatalf("patch: %d %s", w.Code, w.Body.String())
	}
	if got := cols.MCPServers("Lab"); !reflect.DeepEqual(got, []string{"alpha", "gamma"}) {
		t.Fatalf("list = %v", got)
	}
	// Unknown server ⇒ 400, nothing changed.
	w = envServe(t, engine, http.MethodPatch, "/api/collections/Lab", map[string]any{"mcp_servers": []string{"nope"}})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("unknown: %d %s", w.Code, w.Body.String())
	}
	if got := cols.MCPServers("Lab"); len(got) != 2 {
		t.Fatalf("a refused PATCH changed the list: %v", got)
	}
	// General takes a list.
	w = envServe(t, engine, http.MethodPatch, "/api/collections/General", map[string]any{"mcp_servers": []string{"beta"}})
	if w.Code != http.StatusOK || !reflect.DeepEqual(cols.MCPServers(""), []string{"beta"}) {
		t.Fatalf("general: %d %s %v", w.Code, w.Body.String(), cols.MCPServers(""))
	}
	// Unknown collection ⇒ 404.
	w = envServe(t, engine, http.MethodPatch, "/api/collections/Ghost", map[string]any{"mcp_servers": []string{"beta"}})
	if w.Code != http.StatusNotFound {
		t.Fatalf("ghost: %d", w.Code)
	}
	// GET rows carry the lists.
	w = envServe(t, engine, http.MethodGet, "/api/collections", nil)
	var list struct {
		Collections []struct {
			Name       string   `json:"name"`
			MCPServers []string `json:"mcp_servers"`
		} `json:"collections"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	got := map[string][]string{}
	for _, c := range list.Collections {
		got[c.Name] = c.MCPServers
	}
	if !reflect.DeepEqual(got["Lab"], []string{"alpha", "gamma"}) || !reflect.DeepEqual(got["General"], []string{"beta"}) {
		t.Fatalf("rows = %v", got)
	}
	// [] clears.
	envServe(t, engine, http.MethodPatch, "/api/collections/Lab", map[string]any{"mcp_servers": []string{}})
	if got := cols.MCPServers("Lab"); len(got) != 0 {
		t.Fatalf("cleared list = %v", got)
	}
}

func TestMCPSaveRefusesDeletingListedServer(t *testing.T) {
	seedConfigFile(t, "mcp_config.json", srvTestConfig)
	if _, _, err := sessions.AddCollection("Lab"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := sessions.AddCollection("Old"); err != nil {
		t.Fatal(err)
	}
	cols := sessions.CollectionsIn(paths.ConfigWriteDir())
	if err := cols.SetMCPServers("Lab", []string{"alpha"}); err != nil {
		t.Fatal(err)
	}
	if err := cols.SetMCPServers("Old", []string{"gamma"}); err != nil {
		t.Fatal(err)
	}
	if _, err := cols.ArchiveCollection("Old"); err != nil {
		t.Fatal(err)
	}
	r := newTestEngine(t, editorFiles())
	var doc struct {
		Servers map[string]any `json:"servers"`
	}
	_ = json.Unmarshal([]byte(srvTestConfig), &doc)
	servers := doc.Servers
	delete(servers, "alpha")
	w := putMCP(t, r, servers)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Lab") || strings.Contains(w.Body.String(), "connector environments") {
		t.Fatalf("want 409 naming Lab, got %d %s", w.Code, w.Body.String())
	}
	// Only an archived collection lists gamma ⇒ allowed.
	servers = doc.Servers
	_ = json.Unmarshal([]byte(srvTestConfig), &doc)
	servers = doc.Servers
	delete(servers, "gamma")
	if w := putMCP(t, r, servers); w.Code != http.StatusOK {
		t.Fatalf("archived list must not block: %d %s", w.Code, w.Body.String())
	}
}

func TestCollectionMCPCheck(t *testing.T) {
	seedConfigFile(t, "mcp_config.json", srvTestConfig)
	if _, _, err := sessions.AddCollection("Lab"); err != nil {
		t.Fatal(err)
	}
	engine := newEngine(serverDeps{Registry: sessions.NewEmptyRegistry(), rootCtx: context.Background()})
	w := envServe(t, engine, http.MethodPost, "/api/collections/Lab/mcp-check", map[string]any{"servers": []string{"alpha", "beta", "gamma"}})
	if w.Code != http.StatusOK {
		t.Fatalf("check: %d %s", w.Code, w.Body.String())
	}
	var out struct {
		Conflicts []mcpConflict `json:"conflicts"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if len(out.Conflicts) != 1 || out.Conflicts[0].Kind != "url" || !out.Conflicts[0].Unchecked ||
		out.Conflicts[0].Server != "alpha" || out.Conflicts[0].With != "beta" {
		t.Fatalf("conflicts = %+v", out.Conflicts)
	}
	if w := envServe(t, engine, http.MethodPost, "/api/collections/Ghost/mcp-check", map[string]any{"servers": []string{"alpha"}}); w.Code != http.StatusNotFound {
		t.Fatalf("ghost: %d", w.Code)
	}
	if w := envServe(t, engine, http.MethodPost, "/api/collections/Lab/mcp-check", map[string]any{"servers": []string{"nope"}}); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown: %d", w.Code)
	}
}

func TestCheckMCPConflictsTools(t *testing.T) {
	urls := map[string]string{"a": "https://x/a", "b": "https://x/b", "c": "https://x/c"}
	tools := map[string][]string{"a": {"search", "get"}, "b": {"get", "put"}}
	got, unchecked := checkMCPConflicts([]string{"a", "c"}, []string{"b", "A"},
		func(n string) string { return urls[n] },
		func(n string) ([]string, bool) { t, ok := tools[n]; return t, ok })
	want := []mcpConflict{{Server: "a", With: "b", Kind: "tools", Tools: []string{"get"}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v want %+v", got, want)
	}
	// c was never listed: its tools could not be checked.
	if !reflect.DeepEqual(unchecked, []string{"c"}) {
		t.Fatalf("unchecked = %v", unchecked)
	}
}

func TestMCPCheckReportsUncheckedServers(t *testing.T) {
	seedConfigFile(t, "mcp_config.json", `{"servers":{"one":{"type":"http","url":"https://1.example/mcp"},"two":{"type":"http","url":"https://2.example/mcp"}}}`)
	if _, _, err := sessions.AddCollection("Lab"); err != nil {
		t.Fatal(err)
	}
	engine := newEngine(serverDeps{Registry: sessions.NewEmptyRegistry(), rootCtx: context.Background()})
	w := envServe(t, engine, http.MethodPost, "/api/collections/Lab/mcp-check", map[string]any{"servers": []string{"one", "two"}})
	var out struct {
		Conflicts []mcpConflict `json:"conflicts"`
		Unchecked []string      `json:"unchecked"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if len(out.Conflicts) != 0 || !reflect.DeepEqual(out.Unchecked, []string{"one", "two"}) {
		t.Fatalf("got %s", w.Body.String())
	}
}

func TestMountedForCheckExpandsConnectors(t *testing.T) {
	cfg := &mcpcfg.Config{Servers: map[string]mcpcfg.Server{
		"iaparc":     {Name: "iaparc", URL: "https://t/mcp", Environment: &mcpcfg.Environment{Label: "test", Default: true}},
		"iaparc-lab": {Name: "iaparc-lab", URL: "https://l/mcp", Environment: &mcpcfg.Environment{Of: "iaparc", Label: "lab"}},
	}}
	agents := []agent.RuntimeAgentConfig{
		{Name: "a", CollectionConnectors: true, MCPServers: []string{"iaparc"}},
		{Name: "b", CollectionConnectors: false, MCPServers: []string{"hidden"}},
	}
	// Requesting an environment member that the agent only reaches through the
	// connector is a duplicate; requesting the exact parent it names is its own copy.
	if got := mountedForCheck(agents, cfg, []string{"iaparc-lab"}); !reflect.DeepEqual(got, []string{"iaparc", "iaparc-lab"}) {
		t.Fatalf("member requested: %v", got)
	}
	if got := mountedForCheck(agents, cfg, []string{"iaparc"}); len(got) != 0 {
		t.Fatalf("parent requested: %v", got)
	}
}

func TestSessionMCPListsCollectionServers(t *testing.T) {
	seedConfigFile(t, "mcp_config.json", srvTestConfig)
	if _, _, err := sessions.AddCollection("Lab"); err != nil {
		t.Fatal(err)
	}
	if err := sessions.CollectionsIn(paths.ConfigWriteDir()).SetMCPServers("Lab", []string{"gamma"}); err != nil {
		t.Fatal(err)
	}
	reg := sessions.NewEmptyRegistry()
	s := reg.New("")
	s.Collection = "Lab"
	engine := newEngine(serverDeps{Registry: reg, rootCtx: context.Background()})
	w := envServe(t, engine, http.MethodGet, "/api/sessions/"+s.ID+"/mcp", nil)
	var out struct {
		Servers []mcpServerView `json:"servers"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if len(out.Servers) != 1 || out.Servers[0].Name != "gamma" || out.Servers[0].From != "collection" {
		t.Fatalf("got %s", w.Body.String())
	}
}

func TestMCPCheckOwnerScoped(t *testing.T) {
	r, _, _, _ := newCookieTestEngine(t)
	seedConfigFile(t, "mcp_config.json", srvTestConfig)
	if w := doWithBody(r, "ta", "POST", "/api/collections", `{"name":"Infra"}`); w.Code/100 != 2 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	if w := doWithBody(r, "tb", "POST", "/api/collections/Infra/mcp-check", `{"servers":["alpha"]}`); w.Code != http.StatusNotFound {
		t.Fatalf("bob on alice's collection: %d %s", w.Code, w.Body)
	}
	if w := doWithBody(r, "ta", "POST", "/api/collections/Infra/mcp-check", `{"servers":["alpha"]}`); w.Code != http.StatusOK {
		t.Fatalf("alice: %d %s", w.Code, w.Body)
	}
	if w := doWithBody(r, "tb", "PATCH", "/api/collections/Infra", `{"mcp_servers":["alpha"]}`); w.Code != http.StatusNotFound {
		t.Fatalf("bob patch: %d %s", w.Code, w.Body)
	}
}

func TestCollectionServersResolverArchived(t *testing.T) {
	seedConfigFile(t, "mcp_config.json", srvTestConfig)
	if _, _, err := sessions.AddCollection("Lab"); err != nil {
		t.Fatal(err)
	}
	cols := sessions.CollectionsIn(paths.ConfigWriteDir())
	_ = cols.SetMCPServers("Lab", []string{"alpha"})
	_ = cols.SetMCPServers("", []string{"gamma"})
	reg := sessions.NewEmptyRegistry()
	s := reg.New("")
	s.Collection = "Lab"
	g := reg.New("")
	res := collectionServersResolver(reg, func(string) string { return userRoot("") })
	if got := res(s.ID); !reflect.DeepEqual(got, []string{"alpha"}) {
		t.Fatalf("active: %v", got)
	}
	if got := res(g.ID); !reflect.DeepEqual(got, []string{"gamma"}) {
		t.Fatalf("general: %v", got)
	}
	if _, err := cols.ArchiveCollection("Lab"); err != nil {
		t.Fatal(err)
	}
	if got := res(s.ID); !reflect.DeepEqual(got, []string{"alpha"}) {
		t.Fatalf("archived: %v", got)
	}
	if err := writeFileForTest(cols.ArchivePath(), "{not json"); err != nil {
		t.Fatal(err)
	}
	if got := res(s.ID); len(got) != 0 {
		t.Fatalf("unreadable archive: %v", got)
	}
}

func writeFileForTest(p, s string) error { return os.WriteFile(p, []byte(s), 0o644) }

// A server nothing is compared with is not "unchecked": with no other server
// mounted or requested, there is no overlap to check, so the editor must not
// warn (an OAuth server is never listed before its first use).
func TestCheckMCPConflictsAloneIsNotUnchecked(t *testing.T) {
	got, unchecked := checkMCPConflicts([]string{"iaparc-test"}, nil,
		func(string) string { return "https://x/mcp" },
		func(string) ([]string, bool) { return nil, false })
	if len(got) != 0 || len(unchecked) != 0 {
		t.Fatalf("conflicts %+v unchecked %v, want none", got, unchecked)
	}
}
