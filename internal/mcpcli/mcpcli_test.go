package mcpcli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setup(t *testing.T) (sys, home, cwd string) {
	t.Helper()
	sys, home, cwd = t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("OMNIS_CONFIG_DIRS", "")
	t.Setenv("OMNIS_CONFIG_PATH", "")
	t.Setenv("OMNIS_SYSTEM_CONFIG_DIR", sys)
	t.Setenv("OMNIS_HOME", home)
	t.Chdir(cwd)
	return
}

func servers(t *testing.T, p string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	s, _ := m["servers"].(map[string]any)
	return s
}

func listNames(t *testing.T) map[string]Entry {
	t.Helper()
	es, err := List()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]Entry{}
	for _, e := range es {
		out[e.Name] = e
	}
	return out
}

func TestAddHTTPOAuth(t *testing.T) {
	_, home, _ := setup(t)
	res, err := Add(AddOptions{Name: "aiforge-test-oauth", Transport: "http",
		URL: "https://test.iaparc.atoutlinux.net/mcp", Auth: "oauth"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Layer != "user" || res.Path != filepath.Join(home, "mcp_config.json") {
		t.Fatalf("result = %+v", res)
	}
	s := servers(t, res.Path)["aiforge-test-oauth"].(map[string]any)
	if s["type"] != "http" || s["url"] != "https://test.iaparc.atoutlinux.net/mcp" || s["auth"] != "oauth" {
		t.Fatalf("server = %v", s)
	}
}

func TestAddStdioEnv(t *testing.T) {
	setup(t)
	res, err := Add(AddOptions{Name: "fs", Command: "npx", Args: []string{"-y", "pkg"}, Env: map[string]string{"K": "v"}})
	if err != nil {
		t.Fatal(err)
	}
	s := servers(t, res.Path)["fs"].(map[string]any)
	if s["type"] != "stdio" || s["command"] != "npx" || s["env"].(map[string]any)["K"] != "v" {
		t.Fatalf("server = %v", s)
	}
}

func TestAddSSEStoredAsHTTP(t *testing.T) {
	setup(t)
	res, err := Add(AddOptions{Name: "s", Transport: "sse", URL: "https://x/sse"})
	if err != nil {
		t.Fatal(err)
	}
	if servers(t, res.Path)["s"].(map[string]any)["type"] != "http" {
		t.Fatal("sse should be stored as http")
	}
}

func TestAddRejects(t *testing.T) {
	setup(t)
	cases := map[string]AddOptions{
		"bad name":          {Name: "bad name", URL: "https://x"},
		"no target":         {Name: "a"},
		"url scheme":        {Name: "a", URL: "ftp://x"},
		"http without url":  {Name: "a", Transport: "http"},
		"stdio without cmd": {Name: "a", Transport: "stdio"},
		"url and command":   {Name: "a", URL: "https://x", Command: "npx"},
		"bad auth":          {Name: "a", URL: "https://x", Auth: "basic"},
		"oauth flag alone":  {Name: "a", URL: "https://x", ClientID: "c"},
		"bad scope":         {Name: "a", URL: "https://x", Scope: "system"},
		"bad transport":     {Name: "a", URL: "https://x", Transport: "ws"},
	}
	for name, o := range cases {
		if _, err := Add(o); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestAddExistingNeedsForce(t *testing.T) {
	setup(t)
	if _, err := Add(AddOptions{Name: "a", URL: "https://x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := Add(AddOptions{Name: "a", URL: "https://y"}); err == nil {
		t.Fatal("expected an error without Force")
	}
	if _, err := Add(AddOptions{Name: "a", URL: "https://y", Force: true}); err != nil {
		t.Fatal(err)
	}
	if listNames(t)["a"].Target != "https://y" {
		t.Fatal("Force did not replace the server")
	}
}

func TestAddProjectScopeCreatesAgentsDir(t *testing.T) {
	_, home, cwd := setup(t)
	res, err := Add(AddOptions{Name: "p", URL: "https://x", Scope: "project"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Layer != "local" {
		t.Fatalf("layer = %s", res.Layer)
	}
	if _, err := os.Stat(filepath.Join(cwd, ".agents", "mcp_config.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, "mcp_config.json")); err == nil {
		t.Fatal("user layer must not be written")
	}
}

func writeSystem(t *testing.T, sys string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(sys, "mcp_config.json"),
		[]byte(`{"servers":{"a":{"type":"http","url":"https://a"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRemoveSystemOnlyWritesTombstone(t *testing.T) {
	sys, _, _ := setup(t)
	writeSystem(t, sys)
	if _, ok := listNames(t)["a"]; !ok {
		t.Fatal("precondition: a listed")
	}
	res, err := Remove("a", "")
	if err != nil {
		t.Fatal(err)
	}
	if res.Layer != "user" {
		t.Fatalf("layer = %s", res.Layer)
	}
	if _, ok := listNames(t)["a"]; ok {
		t.Fatal("a still listed after remove")
	}
}

func TestReAddClearsTombstone(t *testing.T) {
	sys, _, _ := setup(t)
	writeSystem(t, sys)
	if _, err := Remove("a", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := Add(AddOptions{Name: "a", URL: "https://a"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := listNames(t)["a"]; !ok {
		t.Fatal("a not listed after re-add")
	}
}

func TestRemoveFromProjectByDefault(t *testing.T) {
	setup(t)
	if _, err := Add(AddOptions{Name: "p", URL: "https://x", Scope: "project"}); err != nil {
		t.Fatal(err)
	}
	res, err := Remove("p", "")
	if err != nil {
		t.Fatal(err)
	}
	if res.Layer != "local" {
		t.Fatalf("layer = %s", res.Layer)
	}
	if _, ok := listNames(t)["p"]; ok {
		t.Fatal("p still listed")
	}
}

func TestRemoveUnknown(t *testing.T) {
	setup(t)
	if _, err := Remove("nope", ""); err == nil {
		t.Fatal("expected an error")
	}
}

func TestGetRedacts(t *testing.T) {
	setup(t)
	if _, err := Add(AddOptions{Name: "g", URL: "https://x", Auth: "oauth", ClientID: "c",
		ClientSecret: "s3cret", Headers: map[string]string{"Authorization": "Bearer x"}}); err != nil {
		t.Fatal(err)
	}
	s, layer, err := Get("g")
	if err != nil {
		t.Fatal(err)
	}
	if layer != "user" {
		t.Fatalf("layer = %s", layer)
	}
	if s["headers"].(map[string]any)["Authorization"] != "***" {
		t.Fatalf("header not redacted: %v", s["headers"])
	}
	o := s["oauth"].(map[string]any)
	if o["client_secret"] != "***" || o["client_id"] != "c" {
		t.Fatalf("oauth = %v", o)
	}
}

// C1: a user-scope write must not copy project-layer content into $OMNIS_HOME.
func TestUserWriteDoesNotLeakProjectLayer(t *testing.T) {
	_, home, _ := setup(t)
	if _, err := Add(AddOptions{Name: "p1", URL: "https://p", Scope: "project"}); err != nil {
		t.Fatal(err)
	}
	if _, err := Add(AddOptions{Name: "u1", URL: "https://u"}); err != nil {
		t.Fatal(err)
	}
	us := servers(t, filepath.Join(home, "mcp_config.json"))
	if _, ok := us["p1"]; ok {
		t.Fatalf("project server leaked into the user layer: %v", us)
	}
	if _, err := Remove("u1", ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := servers(t, filepath.Join(home, "mcp_config.json"))["p1"]; ok {
		t.Fatal("project server leaked into the user layer on remove")
	}
	if _, ok := listNames(t)["p1"]; !ok {
		t.Fatal("project server should still be listed")
	}
}

// I1: removing from a scope that does not define the server is refused.
func TestRemoveFromScopeThatDoesNotDefineIt(t *testing.T) {
	setup(t)
	if _, err := Add(AddOptions{Name: "p1", URL: "https://p", Scope: "project"}); err != nil {
		t.Fatal(err)
	}
	if _, err := Remove("p1", "user"); err == nil {
		t.Fatal("expected an error: p1 is defined in the project scope")
	}
}

// I2: adding to the user scope a name the project layer removes is refused.
func TestAddHiddenByProjectTombstone(t *testing.T) {
	sys, _, _ := setup(t)
	writeSystem(t, sys)
	if _, err := Remove("a", "project"); err != nil {
		t.Fatal(err)
	}
	if _, err := Add(AddOptions{Name: "a", URL: "https://other"}); err == nil {
		t.Fatal("expected an error: a project servers_removed entry hides it")
	}
	if _, err := Add(AddOptions{Name: "a", URL: "https://other", Scope: "project"}); err != nil {
		t.Fatal(err)
	}
	if listNames(t)["a"].Target != "https://other" {
		t.Fatal("project re-add should be visible")
	}
}

// A user-scope add of a name the project defines is shadowed: say so.
func TestAddShadowedByProjectWarns(t *testing.T) {
	setup(t)
	if _, err := Add(AddOptions{Name: "p1", URL: "https://p", Scope: "project"}); err != nil {
		t.Fatal(err)
	}
	res, err := Add(AddOptions{Name: "p1", URL: "https://u"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Warning == "" {
		t.Fatal("expected a warning: the project scope overrides the user one")
	}
}

// M2: list and get never print a token carried by the URL or an argument.
func TestListAndGetRedactURLAndArgs(t *testing.T) {
	setup(t)
	if _, err := Add(AddOptions{Name: "h", URL: "https://user:pw@x.example/mcp?api_key=SECRET1&v=2"}); err != nil {
		t.Fatal(err)
	}
	if _, err := Add(AddOptions{Name: "s", Command: "srv", Args: []string{"--api-key", "SECRET2", "--token=SECRET3", "--port", "8080", "/data"}}); err != nil {
		t.Fatal(err)
	}
	for _, e := range listNamesSlice(t) {
		for _, secret := range []string{"SECRET1", "SECRET2", "SECRET3", "pw@"} {
			if strings.Contains(e.Target, secret) {
				t.Fatalf("list leaks %q: %s", secret, e.Target)
			}
		}
	}
	if !strings.Contains(listNames(t)["s"].Target, "--port 8080 /data") {
		t.Fatalf("non-secret args hidden: %s", listNames(t)["s"].Target)
	}
	h, _, err := Get("h")
	if err != nil {
		t.Fatal(err)
	}
	s, _, err := Get("s")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal([]any{h, s})
	for _, secret := range []string{"SECRET1", "SECRET2", "SECRET3", ":pw@"} {
		if strings.Contains(string(b), secret) {
			t.Fatalf("get leaks %q: %s", secret, b)
		}
	}
}

func listNamesSlice(t *testing.T) []Entry {
	t.Helper()
	es, err := List()
	if err != nil {
		t.Fatal(err)
	}
	return es
}

// M3: concurrent adds must all land (each one is a read-modify-write).
func TestConcurrentAddsAllLand(t *testing.T) {
	setup(t)
	const n = 12
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		go func(i int) {
			_, err := Add(AddOptions{Name: fmt.Sprintf("c%d", i), URL: "https://x"})
			errs <- err
		}(i)
	}
	for i := 0; i < n; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	got := listNames(t)
	for i := 0; i < n; i++ {
		if _, ok := got[fmt.Sprintf("c%d", i)]; !ok {
			t.Fatalf("c%d lost; listed %d servers", i, len(got))
		}
	}
}
