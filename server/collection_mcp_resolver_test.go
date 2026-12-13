package main

import (
	"reflect"
	"testing"

	"github.com/blouargant/omnis/internal/paths"
	"github.com/blouargant/omnis/internal/sessions"
)

// A hidden utility session (Settings assistant, drafting assistants, session
// search) never receives collection servers, not even General's.
func TestCollectionServersHiddenSessionGetsNone(t *testing.T) {
	seedConfigFile(t, "mcp_config.json", srvTestConfig)
	cols := sessions.CollectionsIn(paths.ConfigWriteDir())
	if err := cols.SetMCPServers("", []string{"gamma"}); err != nil {
		t.Fatal(err)
	}
	reg := sessions.NewEmptyRegistry()
	h := reg.New("")
	h.Hidden = true
	if got := collectionServerList(reg, func(string) string { return userRoot("") }, h.ID); len(got) != 0 {
		t.Fatalf("hidden session got %v", got)
	}
}

// The resolver is memoised (several reads per model call per agent), but a
// change to collections.json is seen at once, and so is a session move.
func TestCollectionServersResolverMemoSeesChanges(t *testing.T) {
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
	loads := 0
	res := newCollectionServersMemo(reg, func(string) string { return userRoot("") }, func(r *sessions.Registry, rootFor func(string) string, sid string) []string {
		loads++
		return collectionServerList(r, rootFor, sid)
	})
	for i := 0; i < 5; i++ {
		if got := res(s.ID); !reflect.DeepEqual(got, []string{"alpha"}) {
			t.Fatalf("got %v", got)
		}
	}
	if loads != 1 {
		t.Fatalf("collections read %d times for 5 calls", loads)
	}
	if err := cols.SetMCPServers("Lab", []string{"alpha", "beta"}); err != nil {
		t.Fatal(err)
	}
	if got := res(s.ID); !reflect.DeepEqual(got, []string{"alpha", "beta"}) {
		t.Fatalf("change not seen: %v", got)
	}
	s.Collection = ""
	if got := res(s.ID); !reflect.DeepEqual(got, []string{"gamma"}) {
		t.Fatalf("move not seen: %v", got)
	}
}
