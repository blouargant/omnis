package sessions

import (
	"reflect"
	"sort"
	"testing"
)

func newEnvColl(t *testing.T) *Collections {
	t.Helper()
	return CollectionsIn(t.TempDir())
}

func TestSetAndReadMCPEnvironment(t *testing.T) {
	c := newEnvColl(t)
	if _, _, err := c.AddCollection("Work"); err != nil {
		t.Fatal(err)
	}
	if err := c.SetMCPEnvironment("Work", "GitHub", "gh-prod"); err != nil {
		t.Fatal(err)
	}
	if got := c.MCPEnvironments("work"); !reflect.DeepEqual(got, map[string]string{"github": "gh-prod"}) {
		t.Fatalf("collection bindings = %v", got)
	}
	if err := c.SetMCPEnvironment("General", "github", "gh-dev"); err != nil {
		t.Fatal(err)
	}
	if got := c.MCPEnvironments(""); !reflect.DeepEqual(got, map[string]string{"github": "gh-dev"}) {
		t.Fatalf("general bindings = %v", got)
	}
	if got := c.MCPEnvironments("general"); got["github"] != "gh-dev" {
		t.Fatalf("General alias = %v", got)
	}
	// returned map is a copy
	m := c.MCPEnvironments("Work")
	m["github"] = "mutated"
	if c.MCPEnvironments("Work")["github"] != "gh-prod" {
		t.Fatal("stored map aliased")
	}
	if err := c.SetMCPEnvironment("Nope", "x", "y"); err == nil {
		t.Fatal("unknown collection should error")
	}
}

func TestEmptyServerDeletesBinding(t *testing.T) {
	c := newEnvColl(t)
	c.AddCollection("Work")
	c.SetMCPEnvironment("Work", "gh", "a")
	c.SetMCPEnvironment("General", "gh", "b")
	if err := c.SetMCPEnvironment("Work", "gh", ""); err != nil {
		t.Fatal(err)
	}
	if err := c.SetMCPEnvironment("General", "gh", ""); err != nil {
		t.Fatal(err)
	}
	if len(c.MCPEnvironments("Work")) != 0 || len(c.MCPEnvironments("")) != 0 {
		t.Fatal("bindings not deleted")
	}
	if p := c.CollectionProfileFull("Work"); p.MCPEnvironments != nil && len(p.MCPEnvironments) != 0 {
		t.Fatalf("profile = %+v", p)
	}
}

func TestProfileWithOnlyBindingsIsKept(t *testing.T) {
	c := newEnvColl(t)
	c.AddCollection("Work")
	if err := c.SetMCPEnvironment("Work", "gh", "a"); err != nil {
		t.Fatal(err)
	}
	// An unrelated save prunes profiles; the binding-only entry must survive.
	if err := c.SetCollectionColor("Work", "blue"); err != nil {
		t.Fatal(err)
	}
	p := c.CollectionProfileFull("Work")
	if p.Squad != "" || p.Cwd != "" || p.MCPEnvironments["gh"] != "a" {
		t.Fatalf("profile = %+v", p)
	}
	// Clearing squad/cwd through the profile API keeps bindings.
	if err := c.SetCollectionProfile("Work", "", ""); err != nil {
		t.Fatal(err)
	}
	if c.MCPEnvironments("Work")["gh"] != "a" {
		t.Fatal("SetCollectionProfile dropped bindings")
	}
}

func TestRenameKeepsBindings(t *testing.T) {
	c := newEnvColl(t)
	c.AddCollection("Work")
	c.SetMCPEnvironment("Work", "gh", "a")
	if _, _, err := c.RenameCollection("Work", "Job"); err != nil {
		t.Fatal(err)
	}
	if c.MCPEnvironments("Job")["gh"] != "a" {
		t.Fatal("binding lost on rename")
	}
}

func TestNoneBindingIsStored(t *testing.T) {
	c := newEnvColl(t)
	c.AddCollection("Work")
	if err := c.SetMCPEnvironment("Work", "gh", "none"); err != nil {
		t.Fatal(err)
	}
	m := c.MCPEnvironments("Work")
	v, ok := m["gh"]
	if !ok || v != "none" {
		t.Fatalf("none not stored: %v", m)
	}
	if _, ok := m["other"]; ok {
		t.Fatal("absent key present")
	}
}

func TestArchiveRestoreKeepsBindings(t *testing.T) {
	c := newEnvColl(t)
	seedCollection(t, c, "Work")
	c.SetMCPEnvironment("Work", "GH", "a")
	c.SetMCPEnvironment("Work", "db", "none")
	e, err := c.ArchiveCollection("Work")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(e.MCPEnvironments, map[string]string{"gh": "a", "db": "none"}) {
		t.Fatalf("archived = %v", e.MCPEnvironments)
	}
	if err := c.RestoreCollection("Work"); err != nil {
		t.Fatal(err)
	}
	if got := c.MCPEnvironments("Work"); !reflect.DeepEqual(got, map[string]string{"gh": "a", "db": "none"}) {
		t.Fatalf("restored = %v", got)
	}
}

func TestBindingsTo(t *testing.T) {
	c := newEnvColl(t)
	c.AddCollection("Work")
	c.AddCollection("Home")
	c.SetMCPEnvironment("Work", "gh", "a")
	c.SetMCPEnvironment("Home", "gh", "b")
	c.SetMCPEnvironment("General", "db", "a")
	got := c.BindingsTo("a")
	sort.Strings(got)
	if !reflect.DeepEqual(got, []string{"General", "Work"}) {
		t.Fatalf("BindingsTo = %v", got)
	}
	if len(c.BindingsTo("zzz")) != 0 {
		t.Fatal("unexpected")
	}
}
