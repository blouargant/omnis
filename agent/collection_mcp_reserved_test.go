package agent

import (
	"context"
	"reflect"
	"testing"

	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/tool"

	"github.com/blouargant/omnis/core/events"

	mcpcfg "github.com/blouargant/omnis/internal/mcp"
)

// A collection server exposing a name the agent already holds as a static
// tool (Read here) must not be declared: ADK would reject the request with
// "duplicate tool" on every model call. The agent's own tool wins.
func TestCollectionToolDroppedWhenNameIsReservedByStaticTool(t *testing.T) {
	hs := []*mcpcfg.Handle{collHandle(t, "a", false, nil, "Read", "a1")}
	withCollectionServers(t, map[string][]string{"s1": {"a"}})
	cfg := RuntimeAgentConfig{Name: "sub", Tools: []string{"fs"}, CollectionConnectors: true}
	tools, sets, _, _ := toolsForAgentConfig(context.Background(), cfg, RuntimeSettings{}, nil, hs, nil, nil, nil, nil, nil, nil)
	reserveCollectionNames(tools, sets)

	ctx := collCtx{fakeToolCtx: fakeToolCtx{sid: "s1"}, inv: "i1"}
	seen := map[string]int{}
	for _, tl := range tools {
		seen[tl.Name()]++
	}
	for _, ts := range sets {
		list, err := ts.Tools(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, tl := range list {
			seen[tl.Name()]++
		}
	}
	if seen["Read"] != 1 {
		t.Fatalf("Read declared %d times", seen["Read"])
	}
	if seen["a1"] != 1 {
		t.Fatalf("a1 declared %d times", seen["a1"])
	}
	coll := collectionOf(sets)
	if _, ok := coll.ToolNames(ctx)["Read"]; ok {
		t.Fatal("reserved name stored in the collection names")
	}
}

func TestReservedNamesExcludedFromDeferredCollectionTools(t *testing.T) {
	hs := []*mcpcfg.Handle{collHandle(t, "a", false, nil, "Read", "a1")}
	withCollectionServers(t, map[string][]string{"s1": {"a"}})
	coll := newCollectionToolset("lead", hs, false)
	set := &deferredSet{}
	coll.attachDeferral(set, 1, nil)
	coll.reserve([]string{"Read"})
	ctx := collCtx{fakeToolCtx: fakeToolCtx{sid: "s1"}, inv: "i1"}
	for _, d := range coll.deferredTools(ctx) {
		if d.Name() == "Read" {
			t.Fatal("reserved name offered as a deferred collection tool")
		}
	}
}

var _ tool.Toolset = (*collectionToolset)(nil)

// Build round trip: a sub-agent built by buildSubAgentsFromConfigs reserves
// its static tools on its collection toolset, so a collection server
// exposing "Read" is not declared next to the agent's own Read.
func TestSubAgentBuildReservesStaticToolNames(t *testing.T) {
	hs := []*mcpcfg.Handle{collHandle(t, "a", false, nil, "Read", "a1")}
	withCollectionServers(t, map[string][]string{"s1": {"a"}})
	cfg := RuntimeAgentConfig{Name: "sub", Enabled: true, Tools: []string{"fs"}, CollectionConnectors: true}
	runtime := RuntimeSettings{Agents: []RuntimeAgentConfig{cfg}}
	modelFor := func(c RuntimeAgentConfig) (model.LLM, error) { return fakeLLM{name: c.Name}, nil }
	m, _, _, _, err := buildSubAgentsFromConfigs(
		context.Background(), []RuntimeAgentConfig{cfg}, runtime,
		nil, hs, nil,
		modelFor, events.AgentCallbacks{},
		nil, nil, nil, nil, nil, nil,
		nil, nil, nil, nil, nil, nil, nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	v := reflect.ValueOf(m["sub"])
	for v.Kind() == reflect.Ptr {
		v = v.Elem()
	}
	sets, _ := v.FieldByName("State").FieldByName("Toolsets").Interface().([]tool.Toolset)
	coll := collectionOf(sets)
	if coll == nil {
		t.Fatal("no collection toolset on the sub-agent")
	}
	ctx := collCtx{fakeToolCtx: fakeToolCtx{sid: "s1"}, inv: "i1"}
	list, err := coll.Tools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range list {
		if tl.Name() == "Read" {
			t.Fatal("collection Read declared next to the agent's own Read")
		}
	}
}
