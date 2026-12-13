package mcp

import (
	"encoding/json"
	"strings"
	"testing"
)

func envCfg(servers map[string]Server) *Config {
	for k, s := range servers {
		s.Name = k
		servers[k] = s
	}
	return &Config{Servers: servers}
}

func TestConnectorsGroupsParentAndEnvironments(t *testing.T) {
	c := envCfg(map[string]Server{
		"iaparc":     {Type: "http", URL: "https://a"},
		"iaparc-lab": {Type: "http", URL: "https://b", Environment: &Environment{Of: "iaparc", Label: "lab"}},
		"other":      {Type: "http", URL: "https://c"},
	})
	cons := Connectors(c)
	if len(cons) != 1 {
		t.Fatalf("connectors = %d, want 1", len(cons))
	}
	con := cons["iaparc"]
	if con.Name != "iaparc" || len(con.Envs) != 2 || con.Envs[0].Name != "iaparc" || con.Envs[1].Name != "iaparc-lab" {
		t.Fatalf("bad connector %+v", con)
	}
	if !con.Has("iaparc-lab") || con.Has("other") {
		t.Fatal("Has wrong")
	}
	if ConnectorOf(c, "iaparc-lab") != "iaparc" || ConnectorOf(c, "iaparc") != "iaparc" || ConnectorOf(c, "other") != "" {
		t.Fatal("ConnectorOf wrong")
	}
}

func TestSingleEnvironmentIsNotAConnector(t *testing.T) {
	c := envCfg(map[string]Server{"iaparc": {Type: "http", URL: "https://a"}})
	if len(Connectors(c)) != 0 || ConnectorOf(c, "iaparc") != "" {
		t.Fatal("single server must not be a connector")
	}
}

func TestConnectorDefault(t *testing.T) {
	c := envCfg(map[string]Server{
		"iaparc":     {Type: "http", URL: "https://a"},
		"iaparc-lab": {Type: "http", URL: "https://b", Environment: &Environment{Of: "iaparc", Default: true}},
	})
	d, ok := Connectors(c)["iaparc"].Default()
	if !ok || d.Name != "iaparc-lab" {
		t.Fatalf("default = %v %v", d.Name, ok)
	}
}

func TestNormalizeAppliesParentReadOnly(t *testing.T) {
	c := envCfg(map[string]Server{
		"p":   {Type: "http", URL: "https://a", ReadOnly: true},
		"p-x": {Type: "http", URL: "https://b", Environment: &Environment{Of: "p"}},
	})
	if w := NormalizeEnvironments(c); len(w) != 0 {
		t.Fatalf("warnings %v", w)
	}
	if !c.Servers["p-x"].ReadOnly {
		t.Fatal("read_only not applied")
	}
	c.Servers["p"] = Server{Name: "p", Type: "http", URL: "https://a"}
	s := c.Servers["p-x"]
	s.ReadOnly = true
	c.Servers["p-x"] = s
	NormalizeEnvironments(c)
	if c.Servers["p-x"].ReadOnly {
		t.Fatal("parent false must clear child")
	}
}

func TestNormalizeDropsBadEnvironments(t *testing.T) {
	c := envCfg(map[string]Server{
		"p":      {Type: "http", URL: "https://a"},
		"stdio":  {Command: "x", Environment: &Environment{Of: "p"}},
		"orphan": {Type: "http", URL: "https://b", Environment: &Environment{Of: "nope"}},
		"p-a":    {Type: "http", URL: "https://c", Environment: &Environment{Of: "p", Default: true}},
		"p-b":    {Type: "http", URL: "https://d", Environment: &Environment{Of: "p", Default: true}},
		"nested": {Type: "http", URL: "https://e", Environment: &Environment{Of: "p-a"}},
	})
	w := NormalizeEnvironments(c)
	if len(w) != 4 {
		t.Fatalf("warnings = %d: %v", len(w), w)
	}
	for _, n := range []string{"stdio", "orphan", "nested"} {
		if c.Servers[n].Environment != nil {
			t.Fatalf("%s kept environment", n)
		}
	}
	if !c.Servers["p-a"].Environment.Default || c.Servers["p-b"].Environment.Default {
		t.Fatal("first default by name must win")
	}
}

func TestEnvironmentNameSlugAndCollision(t *testing.T) {
	c := envCfg(map[string]Server{"iaparc": {Type: "http", URL: "https://a"}})
	if got := EnvironmentName(c, "iaparc", "Pré Prod"); got != "iaparc-pr-prod" {
		t.Fatalf("got %q", got)
	}
	c.Servers["iaparc-pr-prod"] = Server{}
	if got := EnvironmentName(c, "iaparc", "Pré Prod"); got != "iaparc-pr-prod-2" {
		t.Fatalf("got %q", got)
	}
}

func TestEnvironmentRoundTripsJSON(t *testing.T) {
	in := `{"servers":{"a":{"type":"http","url":"u"},"a-b":{"type":"http","url":"v","environment":{"of":"a","label":"B","default":true}}}}`
	c, err := parseConfig([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	e := c.Servers["a-b"].Environment
	if e == nil || e.Of != "a" || e.Label != "B" || !e.Default {
		t.Fatalf("env %+v", e)
	}
	out, _ := json.Marshal(c.Servers["a-b"])
	var back Server
	if err := json.Unmarshal(out, &back); err != nil || back.Environment == nil || back.Environment.Label != "B" {
		t.Fatalf("roundtrip %s %v", out, err)
	}
}

func TestConnectorDefaultAbsentMeansNone(t *testing.T) {
	c := envCfg(map[string]Server{
		"p":   {Type: "http", URL: "https://a"},
		"p-x": {Type: "http", URL: "https://b", Environment: &Environment{Of: "p"}},
	})
	if _, ok := Connectors(c)["p"].Default(); ok {
		t.Fatal("no flagged default must mean none")
	}
}

func TestNormalizeDropsEnvironmentOfStdioParent(t *testing.T) {
	c := envCfg(map[string]Server{
		"p":   {Command: "x"},
		"p-x": {Type: "http", URL: "https://b", Environment: &Environment{Of: "p"}},
	})
	if w := NormalizeEnvironments(c); len(w) != 1 {
		t.Fatalf("warnings %v", w)
	}
	if c.Servers["p-x"].Environment != nil || len(Connectors(c)) != 0 {
		t.Fatal("stdio parent must not group")
	}
}

func TestNormalizeNestingIsOrderIndependent(t *testing.T) {
	for _, names := range [][2]string{{"a", "b"}, {"b", "a"}} {
		c := envCfg(map[string]Server{
			"root":   {Type: "http", URL: "u"},
			names[0]: {Type: "http", URL: "u", Environment: &Environment{Of: "missing"}},
			names[1]: {Type: "http", URL: "u", Environment: &Environment{Of: names[0]}},
		})
		w := NormalizeEnvironments(c)
		if len(w) != 2 || c.Servers["a"].Environment != nil || c.Servers["b"].Environment != nil {
			t.Fatalf("order %v: warnings %v", names, w)
		}
	}
}

func TestNormalizeSelfParentWarning(t *testing.T) {
	c := envCfg(map[string]Server{"a": {Type: "http", URL: "u", Environment: &Environment{Of: "a"}}})
	w := NormalizeEnvironments(c)
	if len(w) != 1 || !strings.Contains(w[0], "itself") || strings.Contains(w[0], "does not exist") {
		t.Fatalf("warnings %v", w)
	}
}

func TestConnectorsOfHandlesMatchesConnectors(t *testing.T) {
	c := &Config{Servers: map[string]Server{
		"iaparc":     {Name: "iaparc", Type: "http", URL: "https://a", Environment: &Environment{Label: "prod", Default: true}},
		"iaparc-lab": {Name: "iaparc-lab", Type: "http", URL: "https://b", Environment: &Environment{Of: "iaparc", Label: "lab"}},
		"github":     {Name: "github", Type: "http", URL: "https://g"},
	}}
	p := NewPool(nil)
	_, hs, err := p.AcquireAll(c)
	if err != nil {
		t.Fatal(err)
	}
	got := ConnectorsOf(hs)
	con, ok := got["iaparc"]
	if len(got) != 1 || !ok || len(con.Envs) != 2 || con.Envs[1].Name != "iaparc-lab" || con.Envs[1].Environment.Label != "lab" {
		t.Fatalf("ConnectorsOf = %+v", got)
	}
	if d, ok := con.Default(); !ok || d.Name != "iaparc" {
		t.Fatalf("default = %+v %v", d, ok)
	}
}

func TestEnvironmentInPoolKey(t *testing.T) {
	a := Server{Name: "a", Type: "http", URL: "https://same"}
	b := Server{Name: "b", Type: "http", URL: "https://same", Environment: &Environment{Of: "a", Label: "lab"}}
	if configKey(a) == configKey(b) {
		t.Fatal("an environment must not share a plain server's handle")
	}
}
