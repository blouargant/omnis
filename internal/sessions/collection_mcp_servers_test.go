package sessions

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestMCPServersRoundTrip(t *testing.T) {
	c := CollectionsIn(t.TempDir())
	if _, _, err := c.AddCollection("IAParc Test"); err != nil {
		t.Fatal(err)
	}
	if err := c.SetMCPServers("iaparc test", []string{" IAParc-Test ", "gh", "iaparc-test", "", "GH"}); err != nil {
		t.Fatal(err)
	}
	want := []string{"iaparc-test", "gh"}
	if got := c.MCPServers("IAParc Test"); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	if err := c.SetMCPServers("General", []string{"Docs"}); err != nil {
		t.Fatal(err)
	}
	if got := c.MCPServers(""); !reflect.DeepEqual(got, []string{"docs"}) {
		t.Fatalf("general = %v", got)
	}
	if got := c.MCPServers("general"); len(got) != 1 {
		t.Fatalf("general alias = %v", got)
	}
	m := c.MCPServers("IAParc Test")
	m[0] = "mutated"
	if c.MCPServers("IAParc Test")[0] != "iaparc-test" {
		t.Fatal("stored slice aliased")
	}
	if err := c.SetMCPServers("Nope", []string{"x"}); err == nil {
		t.Fatal("unknown collection should error")
	}
	if err := c.SetMCPServers("IAParc Test", nil); err != nil {
		t.Fatal(err)
	}
	if err := c.SetMCPServers("", nil); err != nil {
		t.Fatal(err)
	}
	if len(c.MCPServers("IAParc Test")) != 0 || len(c.MCPServers("")) != 0 {
		t.Fatal("lists not cleared")
	}
	b, _ := os.ReadFile(c.CollectionsPath())
	if strings.Contains(string(b), "mcp_servers") {
		t.Fatalf("keys left in file: %s", b)
	}
}

func TestMCPServersRenameRemove(t *testing.T) {
	c := CollectionsIn(t.TempDir())
	c.AddCollection("Work")
	c.SetMCPServers("Work", []string{"a"})
	if _, _, err := c.RenameCollection("Work", "Job"); err != nil {
		t.Fatal(err)
	}
	if got := c.MCPServers("Job"); !reflect.DeepEqual(got, []string{"a"}) {
		t.Fatalf("after rename %v", got)
	}
	if _, _, err := c.RemoveCollection("Job"); err != nil {
		t.Fatal(err)
	}
	c.AddCollection("Job")
	if len(c.MCPServers("Job")) != 0 {
		t.Fatal("list survived removal")
	}
}

func TestMCPServersArchiveRestore(t *testing.T) {
	c := CollectionsIn(t.TempDir())
	c.AddCollection("Work")
	c.SetMCPServers("Work", []string{"a", "b"})
	e, err := c.ArchiveCollection("Work")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(e.MCPServers, []string{"a", "b"}) {
		t.Fatalf("entry %v", e.MCPServers)
	}
	got, err := c.ArchivedMCPServers("Work")
	if err != nil || !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("archived %v %v", got, err)
	}
	if err := c.RestoreCollection("Work"); err != nil {
		t.Fatal(err)
	}
	if got := c.MCPServers("Work"); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("restored %v", got)
	}
}

func TestServersListedBy(t *testing.T) {
	c := CollectionsIn(t.TempDir())
	c.AddCollection("IAParc Test")
	c.AddCollection("Other")
	c.AddCollection("Arch")
	c.SetMCPServers("IAParc Test", []string{"iaparc-test"})
	c.SetMCPServers("General", []string{"iaparc-test"})
	c.SetMCPServers("Other", []string{"x"})
	c.SetMCPServers("Arch", []string{"iaparc-test"})
	if _, err := c.ArchiveCollection("Arch"); err != nil {
		t.Fatal(err)
	}
	got := c.ServersListedBy("IAParc-Test")
	want := []string{GeneralCollection, "IAParc Test"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestMCPServersAbsentIsNoop(t *testing.T) {
	c := CollectionsIn(t.TempDir())
	c.AddCollection("Work")
	c.SetMCPEnvironment("Work", "gh", "x")
	b, _ := os.ReadFile(c.CollectionsPath())
	if strings.Contains(string(b), "mcp_servers") {
		t.Fatalf("unexpected key: %s", b)
	}
}
