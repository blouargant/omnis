package agent

import (
	"context"
	"reflect"
	"sync/atomic"
	"testing"

	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"

	"github.com/blouargant/omnis/core/adk"
	mcpcfg "github.com/blouargant/omnis/internal/mcp"
)

// hitTool is a tool named name that counts its calls in hits.
func hitTool(t *testing.T, name, desc string, hits *atomic.Int32) tool.Tool {
	t.Helper()
	ft, err := functiontool.New(functiontool.Config{Name: name, Description: desc},
		func(_ adk.ToolContext, in echoIn) (map[string]any, error) {
			hits.Add(1)
			return map[string]any{"name": name}, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	return ft
}

// toolsOf lists every tool of toolsets in session sid.
func toolsOf(t *testing.T, toolsets []tool.Toolset, sid string) []tool.Tool {
	t.Helper()
	var out []tool.Tool
	for _, ts := range toolsets {
		list, err := ts.Tools(collCtx{fakeToolCtx: fakeToolCtx{sid: sid}, inv: "i1"})
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, list...)
	}
	return out
}

func countNamed(tools []tool.Tool, name string) (n int, found tool.Tool) {
	for _, tl := range tools {
		if tl.Name() == name {
			n++
			found = tl
		}
	}
	return n, found
}

// labTestHandles: the agent's own server lab and the collection's server
// test, both offering a tool named run.
func labTestHandles(t *testing.T) (lab, test *atomic.Int32, labL, testL *fakeListing, hs []*mcpcfg.Handle) {
	t.Helper()
	lab, test = &atomic.Int32{}, &atomic.Int32{}
	labL = &fakeListing{name: "lab", tokens: 5000, tools: []tool.Tool{hitTool(t, "run", "run on lab", lab), echoTool(t, "lab_only", "lab")}}
	testL = &fakeListing{name: "test", tokens: 10, tools: []tool.Tool{hitTool(t, "run", "run on test", test)}}
	hs = []*mcpcfg.Handle{{Name: "lab", Toolset: labL}, {Name: "test", Toolset: testL}}
	return
}

func TestCollectionToolReplacesOwnToolOfSameName(t *testing.T) {
	labHits, testHits, _, _, hs := labTestHandles(t)
	withCollectionServers(t, map[string][]string{"s1": {"test"}})
	cfg := RuntimeAgentConfig{Name: "lead", Tools: []string{"mcp"}, MCPServers: []string{"lab"}, CollectionConnectors: true}
	_, ts, _, _ := toolsForAgentConfig(context.Background(), cfg, RuntimeSettings{}, nil, hs, nil, nil, nil, nil, nil, nil)

	tools := toolsOf(t, ts, "s1")
	n, run := countNamed(tools, "run")
	if n != 1 {
		t.Fatalf("run declared %d times", n)
	}
	if k, _ := countNamed(tools, "lab_only"); k != 1 {
		t.Fatal("the agent's other own tool was hidden")
	}
	if _, err := run.(runnableTool).Run(fakeToolCtx{sid: "s1"}, map[string]any{"x": "1"}); err != nil {
		t.Fatal(err)
	}
	if testHits.Load() != 1 || labHits.Load() != 0 {
		t.Fatalf("run hit lab=%d test=%d, want test", labHits.Load(), testHits.Load())
	}

	// Another session with no collection servers keeps the agent's own run.
	tools = toolsOf(t, ts, "s2")
	if n, run := countNamed(tools, "run"); n != 1 || run.Description() != "run on lab" {
		t.Fatalf("s2: run x%d", n)
	}
}

func TestCollectionFilterHidesDeferredOwnToolFromToolSearch(t *testing.T) {
	_, _, labL, testL, _ := labTestHandles(t)
	withCollectionServers(t, map[string][]string{"s1": {"test"}})
	coll := newCollectionToolset("lead", []*mcpcfg.Handle{{Name: "lab", Toolset: labL}, {Name: "test", Toolset: testL}}, false)
	mounts := filterMountsForCollection([]mcpMount{{Name: "lab", Listing: labL, Toolset: labL}}, coll)
	toolsets := mcpMountToolsets(mounts, 1) // tiny budget: lab is deferred
	if mcpDeferralOf(toolsets) == nil {
		t.Fatal("lab not deferred")
	}
	tools := applyDeferredTools(nil, nil, toolsets)
	toolsets = append(toolsets, coll)
	// First request decides the deferral.
	_ = toolsOf(t, toolsets, "s1")
	names, _ := searchRun(t, tools, fakeToolCtx{sid: "s1"}, "run")
	if len(names) != 0 {
		t.Fatalf("tool_search loaded %v; the collection already declares run", names)
	}
	all := toolsOf(t, toolsets, "s1")
	if n, run := countNamed(all, "run"); n != 1 || run.Description() != "run on test" {
		t.Fatalf("run x%d", n)
	}
	// Without the collection, tool_search still finds lab's run.
	if got, _ := searchRun(t, tools, fakeToolCtx{sid: "s2"}, "run"); !reflect.DeepEqual(got, []string{"run"}) {
		t.Fatalf("s2 loaded %v", got)
	}
}

func TestCollectionFilterNoCollectionIsIdentity(t *testing.T) {
	_, _, labL, _, _ := labTestHandles(t)
	mounts := []mcpMount{{Name: "lab", Listing: labL, Toolset: labL}}
	got := filterMountsForCollection(mounts, nil)
	if !reflect.DeepEqual(got, mounts) || got[0].Toolset != tool.Toolset(labL) {
		t.Fatalf("nil collection changed the mounts: %#v", got)
	}

	hs := []*mcpcfg.Handle{{Name: "lab", Toolset: labL}}
	cfg := RuntimeAgentConfig{Name: "lead", Tools: []string{"mcp"}, MCPServers: []string{"lab"}}
	_, ts, _, _ := toolsForAgentConfig(context.Background(), cfg, RuntimeSettings{}, nil, hs, nil, nil, nil, nil, nil, nil)
	if len(ts) != 1 || ts[0] != tool.Toolset(labL) {
		t.Fatalf("agent without collection connectors: toolsets %#v", ts)
	}

	// A filtered toolset in a session with no collection servers returns the
	// inner list as is.
	SetCollectionServersResolver(nil)
	coll := newCollectionToolset("lead", hs, false)
	f := filterMountsForCollection(mounts, coll)
	list, _ := f[0].Toolset.Tools(collCtx{fakeToolCtx: fakeToolCtx{sid: "s1"}, inv: "i1"})
	if len(list) != len(labL.tools) || &list[0] != &labL.tools[0] {
		t.Fatal("no collection servers: list not passed through")
	}
}

func TestCollectionFilterKeepsEnvironmentToolsetVisible(t *testing.T) {
	ets := &environmentToolset{connector: "iaparc"}
	coll := newCollectionToolset("lead", nil, false)
	plain := filterMountsForCollection([]mcpMount{{Name: "iaparc", Listing: ets, Toolset: ets}}, coll)
	if got := envToolsetsOf(mcpMountToolsets(plain, 0)); len(got) != 1 || got[0] != ets {
		t.Fatalf("plain: env toolsets %v", got)
	}
	if got := envToolsetsOf(mcpMountToolsets(plain, 1)); len(got) != 1 || got[0] != ets {
		t.Fatalf("deferred: env toolsets %v", got)
	}
}

func TestCollectionFilterFreshNamesWhenListingRecoversMidInvocation(t *testing.T) {
	_, _, _, testL, hs := labTestHandles(t)
	testL.set(func(f *fakeListing) { f.fail = true })
	withCollectionServers(t, map[string][]string{"s1": {"test"}})
	cfg := RuntimeAgentConfig{Name: "lead", Tools: []string{"mcp"}, MCPServers: []string{"lab"}, CollectionConnectors: true}
	_, ts, _, _ := toolsForAgentConfig(context.Background(), cfg, RuntimeSettings{}, nil, hs, nil, nil, nil, nil, nil, nil)
	// First model call of invocation i1: test fails to list, lab's run shown.
	if n, run := countNamed(toolsOf(t, ts, "s1"), "run"); n != 1 || run.Description() != "run on lab" {
		t.Fatalf("call 1: run x%d", n)
	}
	// Second model call, same invocation: test lists again.
	testL.set(func(f *fakeListing) { f.fail = false })
	if n, run := countNamed(toolsOf(t, ts, "s1"), "run"); n != 1 || run.Description() != "run on test" {
		t.Fatalf("call 2: run x%d", n)
	}
}
