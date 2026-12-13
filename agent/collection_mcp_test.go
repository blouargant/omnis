package agent

import (
	"context"
	"fmt"
	"reflect"
	"sync"
	"testing"

	"google.golang.org/adk/v2/tool"

	mcpcfg "github.com/blouargant/omnis/internal/mcp"
)

// collCtx is a toolset-listing context with an invocation id.
type collCtx struct {
	fakeToolCtx
	inv string
}

func (c collCtx) InvocationID() string { return c.inv }

// collHandle is a pooled handle whose toolset lists the named tools.
func collHandle(t *testing.T, name string, readOnly bool, env *mcpcfg.Environment, tools ...string) *mcpcfg.Handle {
	t.Helper()
	l := &fakeListing{name: name, tokens: 10}
	for _, n := range tools {
		l.tools = append(l.tools, echoTool(t, n, name))
	}
	return &mcpcfg.Handle{Name: name, Toolset: l, ReadOnly: readOnly, Environment: env}
}

func withCollectionServers(t *testing.T, m map[string][]string) {
	t.Helper()
	SetCollectionServersResolver(func(sid string) []string { return m[sid] })
	t.Cleanup(func() { SetCollectionServersResolver(nil) })
}

func collToolNames(t *testing.T, ts tool.Toolset, ctx collCtx) []string {
	t.Helper()
	list, err := ts.Tools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, tl := range list {
		out = append(out, tl.Name())
	}
	return out
}

func TestCollectionToolsetNoResolverDeclaresNothing(t *testing.T) {
	SetCollectionServersResolver(nil)
	ts := newCollectionToolset("lead", []*mcpcfg.Handle{collHandle(t, "a", false, nil, "a1")}, false)
	if ts.Name() != "collection" {
		t.Fatalf("name = %q", ts.Name())
	}
	if got := collToolNames(t, ts, collCtx{fakeToolCtx: fakeToolCtx{sid: "s1"}, inv: "i1"}); got != nil {
		t.Fatalf("got %v", got)
	}
	if got := ts.Servers("s1"); got != nil {
		t.Fatalf("servers %v", got)
	}
}

func TestCollectionToolsetListsCollectionServers(t *testing.T) {
	hs := []*mcpcfg.Handle{collHandle(t, "a", false, nil, "a1", "a2"), collHandle(t, "b", false, nil, "b1")}
	withCollectionServers(t, map[string][]string{"s1": {"A"}, "s2": {"b", "a"}})
	ts := newCollectionToolset("lead", hs, false)
	if got := collToolNames(t, ts, collCtx{fakeToolCtx: fakeToolCtx{sid: "s1"}, inv: "i1"}); !reflect.DeepEqual(got, []string{"a1", "a2"}) {
		t.Fatalf("s1 got %v", got)
	}
	if got := ts.Servers("s2"); !reflect.DeepEqual(got, []string{"b", "a"}) {
		t.Fatalf("s2 servers %v", got)
	}
	if got := ts.Servers("s3"); len(got) != 0 {
		t.Fatalf("s3 servers %v", got)
	}
}

func TestCollectionToolsetSkipsUnknownServer(t *testing.T) {
	hs := []*mcpcfg.Handle{collHandle(t, "a", false, nil, "a1")}
	withCollectionServers(t, map[string][]string{"s1": {"gone", "a"}})
	ts := newCollectionToolset("lead", hs, false)
	if got := collToolNames(t, ts, collCtx{fakeToolCtx: fakeToolCtx{sid: "s1"}, inv: "i1"}); !reflect.DeepEqual(got, []string{"a1"}) {
		t.Fatalf("got %v", got)
	}
	if got := ts.Servers("s1"); !reflect.DeepEqual(got, []string{"a"}) {
		t.Fatalf("servers %v", got)
	}
}

func TestCollectionToolsetReadOnlyAgent(t *testing.T) {
	hs := []*mcpcfg.Handle{collHandle(t, "rw", false, nil, "w1"), collHandle(t, "ro", true, nil, "r1")}
	withCollectionServers(t, map[string][]string{"s1": {"rw", "ro"}})
	ts := newCollectionToolset("reviewer", hs, true)
	if got := collToolNames(t, ts, collCtx{fakeToolCtx: fakeToolCtx{sid: "s1"}, inv: "i1"}); !reflect.DeepEqual(got, []string{"r1"}) {
		t.Fatalf("got %v", got)
	}
}

func TestCollectionToolsetConnectorParentFollowsEnvironment(t *testing.T) {
	hs := []*mcpcfg.Handle{
		collHandle(t, "iaparc", false, &mcpcfg.Environment{Label: "prod", Default: true}, "prod_tool"),
		collHandle(t, "iaparc-lab", false, &mcpcfg.Environment{Of: "iaparc", Label: "lab"}, "lab_tool"),
	}
	withCollectionServers(t, map[string][]string{"s1": {"iaparc"}, "s2": {"iaparc"}, "s3": {"iaparc"}})
	withBindings(t, map[string]map[string]string{"s1": {"iaparc": "iaparc-lab"}, "s3": {"iaparc": "none"}})
	ts := newCollectionToolset("lead", hs, false)
	if got := collToolNames(t, ts, collCtx{fakeToolCtx: fakeToolCtx{sid: "s1"}, inv: "i1"}); !reflect.DeepEqual(got, []string{"lab_tool"}) {
		t.Fatalf("s1 got %v", got)
	}
	if got := ts.Servers("s1"); !reflect.DeepEqual(got, []string{"iaparc-lab"}) {
		t.Fatalf("s1 servers %v", got)
	}
	if got := collToolNames(t, ts, collCtx{fakeToolCtx: fakeToolCtx{sid: "s2"}, inv: "i1"}); !reflect.DeepEqual(got, []string{"prod_tool"}) {
		t.Fatalf("s2 got %v", got)
	}
	if got := collToolNames(t, ts, collCtx{fakeToolCtx: fakeToolCtx{sid: "s3"}, inv: "i1"}); got != nil {
		t.Fatalf("s3 got %v", got)
	}
}

func TestCollectionToolsetFirstServerWinsToolName(t *testing.T) {
	hs := []*mcpcfg.Handle{collHandle(t, "a", false, nil, "x", "a1"), collHandle(t, "b", false, nil, "x", "b1")}
	withCollectionServers(t, map[string][]string{"s1": {"b", "a"}})
	ts := newCollectionToolset("lead", hs, false)
	ctx := collCtx{fakeToolCtx: fakeToolCtx{sid: "s1"}, inv: "i1"}
	if got := collToolNames(t, ts, ctx); !reflect.DeepEqual(got, []string{"x", "b1", "a1"}) {
		t.Fatalf("got %v", got)
	}
	names := ts.ToolNames(ctx)
	want := map[string]string{"x": "b", "b1": "b", "a1": "a"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("ToolNames %v", names)
	}
}

func TestCollectionToolsetToolNamesCachedPerInvocation(t *testing.T) {
	a := collHandle(t, "a", false, nil, "a1")
	withCollectionServers(t, map[string][]string{"s1": {"a"}})
	ts := newCollectionToolset("lead", []*mcpcfg.Handle{a}, false)
	ctx := collCtx{fakeToolCtx: fakeToolCtx{sid: "s1"}, inv: "i1"}
	ts.ToolNames(ctx)
	ts.ToolNames(ctx)
	if n := a.Toolset.(*fakeListing).calls.Load(); n != 1 {
		t.Fatalf("listed %d times, want 1", n)
	}
	ts.ToolNames(collCtx{fakeToolCtx: fakeToolCtx{sid: "s1"}, inv: "i2"})
	if n := a.Toolset.(*fakeListing).calls.Load(); n != 2 {
		t.Fatalf("listed %d times, want 2", n)
	}
	// Bounded cache.
	for i := 0; i < 600; i++ {
		ts.ToolNames(collCtx{fakeToolCtx: fakeToolCtx{sid: "s1"}, inv: fmt.Sprint("x", i)})
	}
	ts.namesMu.Lock()
	n := len(ts.names)
	ts.namesMu.Unlock()
	if n > collectionNamesMax {
		t.Fatalf("cache holds %d entries", n)
	}
}

func TestCollectionToolsetParallelSessions(t *testing.T) {
	hs := []*mcpcfg.Handle{collHandle(t, "a", false, nil, "a1"), collHandle(t, "b", false, nil, "b1")}
	withCollectionServers(t, map[string][]string{"s1": {"a"}, "s2": {"b"}})
	ts := newCollectionToolset("lead", hs, false)
	var wg sync.WaitGroup
	errs := make(chan string, 200)
	for i := 0; i < 50; i++ {
		for _, c := range []struct{ sid, want string }{{"s1", "a1"}, {"s2", "b1"}} {
			wg.Add(1)
			go func(sid, want string, i int) {
				defer wg.Done()
				ctx := collCtx{fakeToolCtx: fakeToolCtx{sid: sid}, inv: fmt.Sprint(i)}
				list, _ := ts.Tools(ctx)
				if len(list) != 1 || list[0].Name() != want {
					errs <- sid
				}
				if ts.ToolNames(ctx)[want] == "" {
					errs <- sid + " names"
				}
			}(c.sid, c.want, i)
		}
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatalf("wrong tools for %s", e)
	}
}

func collectionToolsetOf(sets []tool.Toolset) *collectionToolset {
	for _, s := range sets {
		if c, ok := s.(*collectionToolset); ok {
			return c
		}
	}
	return nil
}

func TestToolsForAgentConfigMountsCollectionToolset(t *testing.T) {
	hs := []*mcpcfg.Handle{collHandle(t, "a", false, nil, "a1")}
	cfg := RuntimeAgentConfig{Name: "sub", Tools: []string{}, CollectionConnectors: true}
	_, ts, _, _ := toolsForAgentConfig(context.Background(), cfg, RuntimeSettings{}, nil, hs, nil, nil, nil, nil, nil, nil)
	if collectionToolsetOf(ts) == nil {
		t.Fatal("accepting agent has no collection toolset")
	}
	cfg.CollectionConnectors = false
	_, ts, _, _ = toolsForAgentConfig(context.Background(), cfg, RuntimeSettings{}, nil, hs, nil, nil, nil, nil, nil, nil)
	if collectionToolsetOf(ts) != nil {
		t.Fatal("collection_connectors:false agent got a collection toolset")
	}
	// No-op: the toolset leaves the env / deferral type switches alone.
	cfg.CollectionConnectors = true
	_, ts, _, _ = toolsForAgentConfig(context.Background(), cfg, RuntimeSettings{}, nil, hs, nil, nil, nil, nil, nil, nil)
	if len(envToolsetsOf(ts)) != 0 || mcpDeferralOf(ts) != nil {
		t.Fatal("collection toolset seen as an environment or deferral toolset")
	}
}

func TestRouterRootGetsNoCollectionToolset(t *testing.T) {
	cfg := RuntimeAgentConfig{Name: "omnis", CollectionConnectors: true}
	if rootToolsConfig(cfg, true).CollectionConnectors {
		t.Fatal("router root accepts collection connectors")
	}
	if !rootToolsConfig(cfg, false).CollectionConnectors {
		t.Fatal("answering root lost collection connectors")
	}
	if !cfg.CollectionConnectors {
		t.Fatal("rootToolsConfig mutated its input")
	}
}
