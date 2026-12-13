package agent

import (
	"strings"
	"testing"

	mcpcfg "github.com/blouargant/omnis/internal/mcp"
)

func TestEnvLineNamesResolvedEnvironment(t *testing.T) {
	ets, _ := envFixture(t, true)
	withBindings(t, map[string]map[string]string{"s1": {"iaparc": "iaparc-lab"}})
	got := mcpEnvText("s1", []*environmentToolset{ets}, newMCPEnvNotes())
	if want := `MCP connector "iaparc": environment "iaparc-lab".`; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestEnvLineNoneTellsAgent(t *testing.T) {
	ets, _ := envFixture(t, false)
	withBindings(t, nil)
	got := mcpEnvText("s1", []*environmentToolset{ets}, newMCPEnvNotes())
	want := `MCP connector "iaparc" has no environment selected in this collection; its tools are unavailable. Ask the user to choose one in the collection settings.`
	if got != want {
		t.Fatalf("got %q", got)
	}
}

func TestEnvChangeNoteOnceAfterSwitch(t *testing.T) {
	ets, _ := envFixture(t, true)
	b := map[string]map[string]string{"s1": {"iaparc": "iaparc-preprod"}}
	withBindings(t, b)
	notes := newMCPEnvNotes()
	sets := []*environmentToolset{ets}
	if got := mcpEnvText("s1", sets, notes); strings.Contains(got, "changed") {
		t.Fatalf("first call noted a change: %q", got)
	}
	b["s1"]["iaparc"] = "iaparc-lab"
	got := mcpEnvText("s1", sets, notes)
	if !strings.Contains(got, `The environment of MCP connector "iaparc" changed from "iaparc-preprod" to "iaparc-lab": results obtained before this point came from "iaparc-preprod".`) {
		t.Fatalf("missing note: %q", got)
	}
	if got := mcpEnvText("s1", sets, notes); strings.Contains(got, "changed") {
		t.Fatalf("note repeated: %q", got)
	}
}

func TestCollectionLineAbsentWithoutServers(t *testing.T) {
	coll := newCollectionToolset("lead", []*mcpcfg.Handle{collHandle(t, "a", false, nil, "a1")}, false)
	withCollectionServers(t, map[string][]string{"s2": {"a"}})
	if got := collectionConnectorsText("s1", coll, newMCPEnvNotes()); got != "" {
		t.Fatalf("got %q", got)
	}
	if got := collectionConnectorsText("s1", nil, newMCPEnvNotes()); got != "" {
		t.Fatalf("nil coll: %q", got)
	}
}

func TestCollectionLineListsServersStably(t *testing.T) {
	hs := []*mcpcfg.Handle{collHandle(t, "a", false, nil, "a1"), collHandle(t, "b", false, nil, "b1")}
	withCollectionServers(t, map[string][]string{"s1": {"b", "a"}})
	coll := newCollectionToolset("lead", hs, false)
	notes := newMCPEnvNotes()
	want := "Collection connectors: b, a."
	for i := 0; i < 2; i++ {
		if got := collectionConnectorsText("s1", coll, notes); got != want {
			t.Fatalf("call %d: got %q want %q", i, got, want)
		}
	}
}

func TestCollectionLineChangeNoteOnce(t *testing.T) {
	hs := []*mcpcfg.Handle{collHandle(t, "a", false, nil, "a1"), collHandle(t, "b", false, nil, "b1")}
	m := map[string][]string{"s1": {"a"}}
	withCollectionServers(t, m)
	coll := newCollectionToolset("lead", hs, false)
	notes := newMCPEnvNotes()
	if got := collectionConnectorsText("s1", coll, notes); strings.Contains(got, "changed") {
		t.Fatalf("first call noted a change: %q", got)
	}
	m["s1"] = []string{"b"}
	got := collectionConnectorsText("s1", coll, notes)
	if want := "Collection connectors: b.\nCollection connectors changed: added b, removed a."; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if got := collectionConnectorsText("s1", coll, notes); got != "Collection connectors: b." {
		t.Fatalf("note repeated: %q", got)
	}
	m["s1"] = nil
	if got := collectionConnectorsText("s1", coll, notes); got != "Collection connectors changed: removed b." {
		t.Fatalf("removal: %q", got)
	}
	if got := collectionConnectorsText("s1", coll, notes); got != "" {
		t.Fatalf("after removal: %q", got)
	}
}

func TestCollectionLineNamesReplacedOwnServer(t *testing.T) {
	coll := newCollectionToolset("lead", []*mcpcfg.Handle{collHandle(t, "iaparc-test", false, nil, "x", "y")}, false)
	withCollectionServers(t, map[string][]string{"s1": {"iaparc-test"}})
	own := &collectionFilteredToolset{inner: collHandle(t, "iaparc", false, nil, "x", "z").Toolset, coll: coll}
	ctx := collCtx{fakeToolCtx: fakeToolCtx{sid: "s1"}, inv: "i1"}
	if _, err := coll.Tools(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := own.Tools(ctx); err != nil {
		t.Fatal(err)
	}
	want := "Collection connectors: iaparc-test (iaparc-test replaces your iaparc tools)."
	if got := collectionConnectorsText("s1", coll, newMCPEnvNotes()); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestCollectionLineMarksDeferredServers(t *testing.T) {
	big, _ := sizedCollHandle(t, "big", 500, nil, "big_1")
	small, _ := sizedCollHandle(t, "small", 1, nil, "small_1")
	withCollectionServers(t, map[string][]string{"s1": {"small", "big"}})
	tools, toolsets := collDeferAgent(t, 100, true, small, big)
	coll := collectionToolsetOf(toolsets)
	// Before the decision exists nothing is marked.
	if got := collectionConnectorsText("s1", coll, newMCPEnvNotes()); got != "Collection connectors: small, big." {
		t.Fatalf("before decision: %q", got)
	}
	mcpReq(t, tools, toolsets, "s1")
	want := `Collection connectors: small, big (tools loaded on demand: call tool_search with "big").`
	if got := collectionConnectorsText("s1", coll, newMCPEnvNotes()); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

// The agent's own copy of the same server (it also names it in mcp_servers)
// is not "replaced by itself": no mention.
func TestCollectionLineSkipsSelfReplacement(t *testing.T) {
	h := collHandle(t, "iaparc", false, nil, "x", "y")
	coll := newCollectionToolset("lead", []*mcpcfg.Handle{h}, false)
	withCollectionServers(t, map[string][]string{"s1": {"iaparc"}})
	own := &collectionFilteredToolset{inner: collHandle(t, "IAParc", false, nil, "x").Toolset, coll: coll}
	ctx := collCtx{fakeToolCtx: fakeToolCtx{sid: "s1"}, inv: "i1"}
	if _, err := coll.Tools(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := own.Tools(ctx); err != nil {
		t.Fatal(err)
	}
	if got := collectionConnectorsText("s1", coll, newMCPEnvNotes()); got != "Collection connectors: iaparc." {
		t.Fatalf("got %q", got)
	}
}
