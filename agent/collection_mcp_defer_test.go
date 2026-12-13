package agent

import (
	"reflect"
	"strings"
	"sync"
	"testing"

	"google.golang.org/adk/v2/tool"

	mcpcfg "github.com/blouargant/omnis/internal/mcp"
)

// sizedCollHandle is a pooled handle whose listing is estimated at tokens once
// listed.
func sizedCollHandle(t *testing.T, name string, tokens int, deferred *bool, tools ...string) (*mcpcfg.Handle, *fakeListing) {
	t.Helper()
	h := collHandle(t, name, false, nil, tools...)
	l := h.Toolset.(*fakeListing)
	l.tokens = tokens
	h.Deferred = deferred
	return h, l
}

// collDeferAgent builds an agent holding the collection toolset over handles
// (budget as mcp_deferred_budget) and one static tool deferred by pattern, so
// it carries tool_search when withSearch is true.
func collDeferAgent(t *testing.T, budget int, withSearch bool, handles ...*mcpcfg.Handle) ([]tool.Tool, []tool.Toolset) {
	t.Helper()
	coll := newCollectionToolset("lead", handles, false)
	coll.deferBudget = budget
	toolsets := []tool.Toolset{coll}
	var patterns []string
	if withSearch {
		patterns = []string{"rare"}
	}
	static := []tool.Tool{echoTool(t, "Read", "r"), echoTool(t, "rare", "rarely used")}
	return applyDeferredTools(patterns, static, toolsets), toolsets
}

func TestCollectionServerDeferredWhenAgentHasToolSearch(t *testing.T) {
	big, _ := sizedCollHandle(t, "big", 500, nil, "big_1", "big_2")
	withCollectionServers(t, map[string][]string{"s1": {"big"}})
	tools, toolsets := collDeferAgent(t, 100, true, big)

	d := declared(mcpReq(t, tools, toolsets, "s1"))
	if d["big_1"] || d["big_2"] || !d[toolSearchName] {
		t.Fatalf("first request: %v", d)
	}
	if got := searchLoaded(t, tools, "s1", "big_1"); !reflect.DeepEqual(got, []string{"big_1"}) {
		t.Fatalf("loaded = %v", got)
	}
	d = declared(mcpReq(t, tools, toolsets, "s1"))
	if !d["big_1"] || d["big_2"] {
		t.Fatalf("after search: %v", d)
	}
	// The collection toolset still reports both names (own duplicates hidden).
	coll := collectionToolsetOf(toolsets)
	names := coll.ToolNames(fakeToolCtx{sid: "s1"})
	if names["big_1"] != "big" || names["big_2"] != "big" {
		t.Fatalf("names = %v", names)
	}
}

func TestCollectionServerNameQueryListsDeferredTools(t *testing.T) {
	big, _ := sizedCollHandle(t, "big", 500, nil, "big_1", "big_2")
	withCollectionServers(t, map[string][]string{"s1": {"big"}})
	tools, toolsets := collDeferAgent(t, 100, true, big)
	mcpReq(t, tools, toolsets, "s1")
	names, note := searchRun(t, tools, fakeToolCtx{sid: "s1"}, "big")
	if len(names) != 0 {
		t.Fatalf("loaded = %v", names)
	}
	if note == "" || !strings.Contains(note, "big_1") || !strings.Contains(note, "big_2") {
		t.Fatalf("note = %q", note)
	}
	// Keyword search loads them.
	if got := searchLoaded(t, tools, "s1", "big_2"); !reflect.DeepEqual(got, []string{"big_2"}) {
		t.Fatalf("loaded = %v", got)
	}
}

func TestCollectionServerDeclaredWithoutToolSearch(t *testing.T) {
	big, _ := sizedCollHandle(t, "big", 500, nil, "big_1")
	withCollectionServers(t, map[string][]string{"s1": {"big"}})
	tools, toolsets := collDeferAgent(t, 100, false, big)
	if findTool(tools, toolSearchName) != nil {
		t.Fatal("tool_search mounted")
	}
	d := declared(mcpReq(t, tools, toolsets, "s1"))
	if !d["big_1"] {
		t.Fatalf("declared = %v", d)
	}
}

func TestCollectionServerDeferredFalseDeclared(t *testing.T) {
	big, _ := sizedCollHandle(t, "big", 500, bp(false), "big_1")
	withCollectionServers(t, map[string][]string{"s1": {"big"}})
	tools, toolsets := collDeferAgent(t, 100, true, big)
	d := declared(mcpReq(t, tools, toolsets, "s1"))
	if !d["big_1"] {
		t.Fatalf("declared = %v", d)
	}
}

func TestCollectionServerDecisionKeptUntilListChanges(t *testing.T) {
	big, bl := sizedCollHandle(t, "big", 50, nil, "big_1")
	other, _ := sizedCollHandle(t, "other", 10, nil, "other_1")
	var mu sync.Mutex
	lists := map[string][]string{"s1": {"big"}}
	SetCollectionServersResolver(func(sid string) []string {
		mu.Lock()
		defer mu.Unlock()
		return lists[sid]
	})
	t.Cleanup(func() { SetCollectionServersResolver(nil) })
	tools, toolsets := collDeferAgent(t, 100, true, big, other)

	if d := declared(mcpReq(t, tools, toolsets, "s1")); !d["big_1"] {
		t.Fatalf("under budget: %v", d)
	}
	bl.set(func(f *fakeListing) { f.tokens = 500 })
	if d := declared(mcpReq(t, tools, toolsets, "s1")); !d["big_1"] {
		t.Fatalf("decision not kept: %v", d)
	}
	mu.Lock()
	lists["s1"] = []string{"big", "other"}
	mu.Unlock()
	d := declared(mcpReq(t, tools, toolsets, "s1"))
	if d["big_1"] || !d["other_1"] {
		t.Fatalf("after list change: %v", d)
	}
	// Another session decides on its own.
	mu.Lock()
	lists["s2"] = []string{"big"}
	mu.Unlock()
	if d := declared(mcpReq(t, tools, toolsets, "s2")); d["big_1"] {
		t.Fatalf("s2: %v", d)
	}
}

func TestCollectionServerCountsAgainstOwnDeclared(t *testing.T) {
	coll, _ := sizedCollHandle(t, "coll", 50, nil, "coll_1")
	withCollectionServers(t, map[string][]string{"s1": {"coll"}})
	ct := newCollectionToolset("lead", []*mcpcfg.Handle{coll}, false)
	ct.deferBudget = 100
	own := server(t, "own", 90, nil, "own_1")
	g := newMCPDeferral(100)
	toolsets := []tool.Toolset{ct, g.add("own", nil, own.listing)}
	tools := applyDeferredTools(nil, []tool.Tool{echoTool(t, "Read", "r")}, toolsets)
	d := declared(mcpReq(t, tools, toolsets, "s1"))
	if !d["own_1"] || d["coll_1"] || !d[toolSearchName] {
		t.Fatalf("declared = %v", d)
	}
}
