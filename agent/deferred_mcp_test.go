package agent

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/tool"

	"github.com/blouargant/omnis/core/adk"
	mcpcfg "github.com/blouargant/omnis/internal/mcp"
)

// fakeListing stands in for an *mcp.CachedToolset.
type fakeListing struct {
	name   string
	mu     sync.Mutex
	tools  []tool.Tool
	tokens int
	fail   bool
	listed bool
	calls  atomic.Int32
}

func (f *fakeListing) Name() string { return f.name }

func (f *fakeListing) Tools(adk.ReadonlyContext) ([]tool.Tool, error) {
	f.calls.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return nil, nil // a cached toolset never errors; it stays unlisted
	}
	f.listed = true
	return f.tools, nil
}

func (f *fakeListing) Listed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.listed
}

func (f *fakeListing) EstimatedTokens() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.listed {
		return 0
	}
	return f.tokens
}

func (f *fakeListing) set(fn func(*fakeListing)) {
	f.mu.Lock()
	fn(f)
	f.mu.Unlock()
}

func bp(b bool) *bool { return &b }

func TestChooseDeferredServers(t *testing.T) {
	cases := []struct {
		name   string
		sizes  map[string]int
		forced map[string]*bool
		budget int
		want   []string // deferred servers
	}{
		{"fits", map[string]int{"a": 2000, "b": 3000}, nil, 10000, nil},
		{"one big", map[string]int{"gh": 20000, "small": 1500}, nil, 10000, []string{"gh"}},
		{"largest only", map[string]int{"a": 6000, "b": 5000, "c": 4000}, nil, 10000, []string{"a"}},
		{"forced false", map[string]int{"big": 30000, "x": 2000}, map[string]*bool{"big": bp(false)}, 10000, []string{"x"}},
		{"forced true", map[string]int{"t": 100}, map[string]*bool{"t": bp(true)}, 10000, []string{"t"}},
		{"budget 0", map[string]int{"gh": 20000}, nil, 0, nil},
		{"tie by name", map[string]int{"a": 6000, "b": 6000}, nil, 10000, []string{"a"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := chooseDeferredServers(c.sizes, c.forced, c.budget)
			var deferred []string
			for _, n := range []string{"a", "b", "c", "big", "gh", "small", "t", "x"} {
				if got[n] {
					deferred = append(deferred, n)
				}
			}
			if !reflect.DeepEqual(deferred, c.want) {
				t.Fatalf("deferred = %v, want %v", deferred, c.want)
			}
		})
	}
}

func TestDecisionTakenOnce(t *testing.T) {
	g := newMCPDeferral(10000)
	a := &fakeListing{name: "a", tools: []tool.Tool{echoTool(t, "a_x", "")}, tokens: 20000}
	b := &fakeListing{name: "b", tools: []tool.Tool{echoTool(t, "b_x", "")}, tokens: 1000}
	ta, tb := g.add("a", nil, a), g.add("b", nil, b)
	for range 2 {
		if _, err := ta.Tools(nil); err != nil {
			t.Fatal(err)
		}
		if _, err := tb.Tools(nil); err != nil {
			t.Fatal(err)
		}
	}
	// Decision lists each server once; each of the four Tools calls lists its
	// own server once more.
	if a.calls.Load() != 3 || b.calls.Load() != 3 {
		t.Fatalf("listings a=%d b=%d, want 3 each", a.calls.Load(), b.calls.Load())
	}
	if !g.isDeferred("a") || g.isDeferred("b") {
		t.Fatalf("deferred = %v", g.deferred)
	}
}

func TestDecisionWithFailingServer(t *testing.T) {
	g := newMCPDeferral(10000)
	down := &fakeListing{name: "down", fail: true, tokens: 50000}
	up := &fakeListing{name: "up", tools: []tool.Tool{echoTool(t, "up_x", "")}, tokens: 2000}
	td, tu := g.add("down", nil, down), g.add("up", nil, up)

	if got, _ := tu.Tools(nil); len(got) != 1 || got[0].Name() != "up_x" {
		t.Fatalf("up tools = %v", got)
	}
	if got, _ := td.Tools(nil); len(got) != 0 {
		t.Fatalf("down tools = %v", got)
	}
	if g.isDeferred("down") || g.isDeferred("up") {
		t.Fatalf("unreachable server must count 0 and stay declared: %v", g.deferred)
	}

	// The server comes back with a big list: it is declared, not re-decided.
	down.set(func(f *fakeListing) {
		f.fail = false
		f.tools = []tool.Tool{echoTool(t, "down_x", "")}
	})
	got, _ := td.Tools(nil)
	if len(got) != 1 {
		t.Fatalf("down tools = %v", got)
	}
	if _, wrapped := got[0].(*deferredTool); wrapped {
		t.Fatal("decision was recomputed: down's tool is deferred")
	}
}

func TestDecisionFixedWhenListGrows(t *testing.T) {
	g := newMCPDeferral(10000)
	big := &fakeListing{name: "big", tools: []tool.Tool{echoTool(t, "big_1", "")}, tokens: 20000}
	small := &fakeListing{name: "small", tools: []tool.Tool{echoTool(t, "small_1", "")}, tokens: 1000}
	tb, ts := g.add("big", nil, big), g.add("small", nil, small)
	_, _ = tb.Tools(nil)
	_, _ = ts.Tools(nil)

	big.set(func(f *fakeListing) {
		f.tools = append(f.tools, echoTool(t, "big_2", ""))
		f.tokens = 1 // shrinking must not re-decide either
	})
	small.set(func(f *fakeListing) {
		f.tools = append(f.tools, echoTool(t, "small_2", ""))
		f.tokens = 90000
	})

	gotBig, _ := tb.Tools(nil)
	if len(gotBig) != 2 {
		t.Fatalf("big tools = %v", gotBig)
	}
	for _, tl := range gotBig {
		dt, ok := tl.(*deferredTool)
		if !ok || dt.server != "big" || dt.set != g.set {
			t.Fatalf("%s should be deferred under server big", tl.Name())
		}
	}
	gotSmall, _ := ts.Tools(nil)
	if len(gotSmall) != 2 {
		t.Fatalf("small tools = %v", gotSmall)
	}
	for _, tl := range gotSmall {
		if _, ok := tl.(*deferredTool); ok {
			t.Fatalf("%s should be declared", tl.Name())
		}
	}
}

func TestForcedDeferredServerStaysUnconnected(t *testing.T) {
	g := newMCPDeferral(10000)
	gh := &fakeListing{name: "gh", tools: []tool.Tool{echoTool(t, "create_issue", "")}, tokens: 100}
	other := &fakeListing{name: "other", tools: []tool.Tool{echoTool(t, "o", "")}, tokens: 100}
	tg, to := g.add("gh", bp(true), gh), g.add("other", nil, other)
	if !g.mayDefer() {
		t.Fatal("a forced-true server may defer")
	}
	for range 10 {
		if got, err := tg.Tools(nil); err != nil || got != nil {
			t.Fatalf("Tools = %v, %v", got, err)
		}
		_, _ = to.Tools(nil)
	}
	if n := gh.calls.Load(); n != 0 {
		t.Fatalf("forced-true server listed %d times before wake", n)
	}
	if got := g.deferredTools(nil); len(got) != 0 {
		t.Fatalf("deferredTools before wake = %v", got)
	}

	woke := g.wake(nil, "gh")
	if len(woke) != 1 || woke[0].Name() != "create_issue" || woke[0].server != "gh" {
		t.Fatalf("wake = %v", woke)
	}
	got, _ := tg.Tools(nil)
	if len(got) != 1 {
		t.Fatalf("after wake Tools = %v", got)
	}
	if _, ok := got[0].(*deferredTool); !ok {
		t.Fatal("woken tool must stay deferred")
	}
	if dt := g.deferredTools(nil); len(dt) != 1 || dt[0].Name() != "create_issue" {
		t.Fatalf("deferredTools after wake = %v", dt)
	}
}

func TestNoMCPDeferralIsNoOp(t *testing.T) {
	g := newMCPDeferral(10000)
	x := &fakeListing{name: "x", tools: []tool.Tool{echoTool(t, "x1", ""), echoTool(t, "x2", "")}, tokens: 50000}
	tx := g.add("x", bp(false), x)
	if g.mayDefer() {
		t.Fatal("all forced false: nothing may defer")
	}
	got, err := tx.Tools(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != x.tools[0] || got[1] != x.tools[1] {
		t.Fatalf("Tools = %v, want the inner tools unchanged", got)
	}

	// Budget 0: automatic servers are never deferred either.
	g0 := newMCPDeferral(0)
	g0.add("y", nil, &fakeListing{name: "y"})
	if g0.mayDefer() {
		t.Fatal("budget 0 with automatic servers: nothing may defer")
	}
}

func TestDeferredMCPToolsetNeverErrors(t *testing.T) {
	g := newMCPDeferral(10000)
	tx := g.add("x", nil, errListing{})
	for range 2 {
		got, err := tx.Tools(nil)
		if err != nil || len(got) != 0 {
			t.Fatalf("Tools = %v, %v; want empty list and nil error", got, err)
		}
	}
	if got := g.servers(); !reflect.DeepEqual(got, []string{"x"}) {
		t.Fatalf("servers = %v", got)
	}
}

type errListing struct{}

func (errListing) Name() string                                   { return "x" }
func (errListing) Tools(adk.ReadonlyContext) ([]tool.Tool, error) { return nil, errors.New("boom") }
func (errListing) Listed() bool                                   { return false }
func (errListing) EstimatedTokens() int                           { return 0 }

func TestMCPToolsetsMountsGroupOnlyWhenSomethingMayDefer(t *testing.T) {
	// A zero CachedToolset is enough: mounting never lists.
	h := func(name string, deferred *bool) *mcpcfg.Handle {
		c := &mcpcfg.CachedToolset{}
		return &mcpcfg.Handle{Name: name, Toolset: c, Cached: c, Deferred: deferred}
	}
	off := []*mcpcfg.Handle{h("a", bp(false)), h("b", bp(false))}
	got := mcpToolsets(off, 10000)
	if len(got) != 2 || got[0] != off[0].Toolset || got[1] != off[1].Toolset {
		t.Fatalf("all forced false: want the handles' own toolsets, got %v", got)
	}
	if got := mcpToolsets([]*mcpcfg.Handle{h("a", nil)}, 0); len(got) != 1 {
		t.Fatalf("got %v", got)
	} else if _, ok := got[0].(*deferredMCPToolset); ok {
		t.Fatal("budget 0: no group")
	}
	if got := mcpToolsets(nil, 10000); len(got) != 0 {
		t.Fatalf("no handles: %v", got)
	}

	mixed := []*mcpcfg.Handle{h("gh", nil), h("fs", bp(false))}
	got = mcpToolsets(mixed, 10000)
	if len(got) != 2 {
		t.Fatalf("got %v", got)
	}
	g0, ok0 := got[0].(*deferredMCPToolset)
	g1, ok1 := got[1].(*deferredMCPToolset)
	if !ok0 || !ok1 || g0.group != g1.group || g0.Name() != "gh" || g1.Name() != "fs" {
		t.Fatalf("want one group over both servers, got %#v", got)
	}
	if !reflect.DeepEqual(g0.group.servers(), []string{"gh", "fs"}) {
		t.Fatalf("servers = %v", g0.group.servers())
	}
}

// mcpAgentTools mounts servers in one deferral group and applies
// applyDeferredTools with static tools; it returns the agent's tools, the
// group's toolsets and the group.
func mcpAgentTools(t *testing.T, budget int, static []tool.Tool, patterns []string, servers ...*fakeServer) ([]tool.Tool, []tool.Toolset, *mcpDeferral) {
	t.Helper()
	g := newMCPDeferral(budget)
	var toolsets []tool.Toolset
	for _, s := range servers {
		toolsets = append(toolsets, g.add(s.listing.name, s.forced, s.listing))
	}
	return applyDeferredTools(patterns, static, toolsets), toolsets, g
}

type fakeServer struct {
	listing *fakeListing
	forced  *bool
}

func server(t *testing.T, name string, tokens int, forced *bool, tools ...string) *fakeServer {
	t.Helper()
	l := &fakeListing{name: name, tokens: tokens}
	for _, n := range tools {
		l.tools = append(l.tools, echoTool(t, n, n+" on "+name))
	}
	return &fakeServer{listing: l, forced: forced}
}

// mcpReq builds one request of session sid: the agent's tools plus every
// toolset's tools, as ADK does.
func mcpReq(t *testing.T, tools []tool.Tool, toolsets []tool.Toolset, sid string) *model.LLMRequest {
	t.Helper()
	all := append([]tool.Tool(nil), tools...)
	for _, ts := range toolsets {
		list, err := ts.Tools(fakeToolCtx{sid: sid})
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, list...)
	}
	return buildReq(t, all, sid)
}

func findTool(tools []tool.Tool, name string) tool.Tool {
	for _, tl := range tools {
		if tl.Name() == name {
			return tl
		}
	}
	return nil
}

func searchLoaded(t *testing.T, tools []tool.Tool, sid, query string) []string {
	t.Helper()
	names, _ := searchRun(t, tools, fakeToolCtx{sid: sid}, query)
	return names
}

// searchRun runs tool_search in ctx and returns the loaded names and the note.
func searchRun(t *testing.T, tools []tool.Tool, ctx fakeToolCtx, query string) ([]string, string) {
	t.Helper()
	ts := findTool(tools, toolSearchName)
	if ts == nil {
		t.Fatal("no tool_search")
	}
	out, err := ts.(runnableTool).Run(ctx, map[string]any{"query": query})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	loaded, _ := out["loaded"].([]any)
	for _, l := range loaded {
		m, _ := l.(map[string]any)
		n, _ := m["name"].(string)
		names = append(names, n)
	}
	note, _ := out["note"].(string)
	return names, note
}

// describedServer is a server whose tool descriptions do not name it.
func describedServer(t *testing.T, name string, tokens int, forced *bool, nameDesc ...string) *fakeServer {
	t.Helper()
	l := &fakeListing{name: name, tokens: tokens}
	for i := 0; i+1 < len(nameDesc); i += 2 {
		l.tools = append(l.tools, echoTool(t, nameDesc[i], nameDesc[i+1]))
	}
	return &fakeServer{listing: l, forced: forced}
}

// forgeServer is a 90-tool server: tool_00_write … tool_89_write, whose
// descriptions do not name the server.
func forgeServer(t *testing.T) *fakeServer {
	t.Helper()
	var nd []string
	for i := 0; i < 90; i++ {
		nd = append(nd, fmt.Sprintf("tool_%02d_write", i), "write a record")
	}
	return describedServer(t, "forge", 40000, nil, nd...)
}

func TestToolSearchFindsMCPTool(t *testing.T) {
	gh := server(t, "github", 20000, nil, "create_issue", "list_repos")
	tools, toolsets, _ := mcpAgentTools(t, 1000, []tool.Tool{echoTool(t, "Read", "r")}, nil, gh)
	d := declared(mcpReq(t, tools, toolsets, "s1"))
	if d["create_issue"] || d["list_repos"] || !d[toolSearchName] {
		t.Fatalf("first request: %v", d)
	}
	if got := searchLoaded(t, tools, "s1", "issue"); !reflect.DeepEqual(got, []string{"create_issue"}) {
		t.Fatalf("loaded = %v", got)
	}
	d = declared(mcpReq(t, tools, toolsets, "s1"))
	if !d["create_issue"] || d["list_repos"] {
		t.Fatalf("after search: %v", d)
	}
}

func TestToolSearchServerNameBonusNeedsAKeywordMatch(t *testing.T) {
	fs := describedServer(t, "files", 20000, nil, "list_files", "list files")
	gh := describedServer(t, "github", 20000, nil, "list_repos", "list repositories", "create_issue", "open an issue")
	tools, toolsets, _ := mcpAgentTools(t, 1000, nil, nil, fs, gh)
	_ = mcpReq(t, tools, toolsets, "s1")
	if got := searchLoaded(t, tools, "s1", "list"); !reflect.DeepEqual(got, []string{"list_files", "list_repos"}) {
		t.Fatalf("list: loaded = %v", got)
	}
	// The server name lifts github's matching tool first, and adds no tool
	// of github that matched no keyword.
	if got := searchLoaded(t, tools, "s2", "github list"); !reflect.DeepEqual(got, []string{"list_repos", "list_files"}) {
		t.Fatalf("github list: loaded = %v", got)
	}
}

func TestToolSearchServerNameOnlyListsTools(t *testing.T) {
	forge := forgeServer(t)
	tools, toolsets, _ := mcpAgentTools(t, 1000, nil, nil, forge)
	_ = mcpReq(t, tools, toolsets, "s1")
	got, note := searchRun(t, tools, fakeToolCtx{sid: "s1"}, "forge")
	if len(got) != 0 {
		t.Fatalf("a server-name query loaded %v", got)
	}
	for _, want := range []string{
		"Server forge has 90 deferred tools: tool_00_write, ",
		"tool_89_write. Call tool_search with the exact names (or keywords) of the tools you need.",
	} {
		if !strings.Contains(note, want) {
			t.Fatalf("note lacks %q:\n%s", want, note)
		}
	}
	if d := declared(mcpReq(t, tools, toolsets, "s1")); d["tool_00_write"] {
		t.Fatal("a server-name query declared a tool")
	}
	// The exact name of a tool past the cap is loaded.
	if got := searchLoaded(t, tools, "s1", "tool_89_write"); !reflect.DeepEqual(got, []string{"tool_89_write"}) {
		t.Fatalf("exact name: loaded = %v", got)
	}
}

func TestToolSearchTruncationNote(t *testing.T) {
	forge := forgeServer(t)
	tools, toolsets, _ := mcpAgentTools(t, 1000, nil, nil, forge)
	_ = mcpReq(t, tools, toolsets, "s1")
	got, note := searchRun(t, tools, fakeToolCtx{sid: "s1"}, "write")
	if len(got) != toolSearchMaxResults {
		t.Fatalf("loaded %d tools, want %d", len(got), toolSearchMaxResults)
	}
	if !strings.Contains(note, "78 more matched and were not loaded: tool_12_write, ") ||
		!strings.Contains(note, "tool_89_write.") {
		t.Fatalf("note:\n%s", note)
	}
}

func TestToolSearchAlreadyDeclaredServer(t *testing.T) {
	small := describedServer(t, "files", 100, nil, "list_files", "list files")
	pinned := describedServer(t, "db", 100, bp(false), "query", "run a query")
	tools, toolsets, _ := mcpAgentTools(t, 10000, nil, nil, small, pinned)
	_ = mcpReq(t, tools, toolsets, "s1")
	for _, name := range []string{"files", "db"} {
		got, note := searchRun(t, tools, fakeToolCtx{sid: "s1"}, name)
		if len(got) != 0 {
			t.Fatalf("%s: loaded %v", name, got)
		}
		if want := name + "'s tools are already declared; call them directly."; note != want {
			t.Fatalf("%s: note = %q, want %q", name, note, want)
		}
	}
}

func TestToolSearchWakesForcedServer(t *testing.T) {
	gl := describedServer(t, "gitlab", 100, bp(true), "merge_request", "open a merge request")
	tools, toolsets, g := mcpAgentTools(t, 10000, nil, nil, gl)
	_ = mcpReq(t, tools, toolsets, "s1")
	if gl.listing.calls.Load() != 0 {
		t.Fatal("forced-true server listed before tool_search")
	}
	got, note := searchRun(t, tools, fakeToolCtx{sid: "s1"}, "gitlab")
	if len(got) != 0 || !strings.Contains(note, "Server gitlab has 1 deferred tools: merge_request.") {
		t.Fatalf("loaded = %v, note = %q", got, note)
	}
	if !g.isWoken("gitlab") || gl.listing.calls.Load() == 0 {
		t.Fatal("server not woken")
	}
	if got := searchLoaded(t, tools, "s1", "merge"); !reflect.DeepEqual(got, []string{"merge_request"}) {
		t.Fatalf("loaded = %v", got)
	}
	if !declared(mcpReq(t, tools, toolsets, "s1"))["merge_request"] {
		t.Fatal("loaded tool not declared")
	}
}

func TestToolSearchNeverWakesOnUnmatchedQuery(t *testing.T) {
	gl := describedServer(t, "gitlab", 100, bp(true), "merge_request", "open a merge request")
	jira := describedServer(t, "jira", 100, bp(true), "create_ticket", "open a ticket")
	tools, _, g := mcpAgentTools(t, 10000, nil, nil, gl, jira)
	got, note := searchRun(t, tools, fakeToolCtx{sid: "s1"}, "merge")
	if len(got) != 0 {
		t.Fatalf("loaded = %v", got)
	}
	if gl.listing.calls.Load() != 0 || jira.listing.calls.Load() != 0 || g.isWoken("gitlab") || g.isWoken("jira") {
		t.Fatal("an unmatched query woke a server")
	}
	if want := "No deferred tool matches. Not loaded yet: gitlab, jira — search with a server name to see their tools."; note != want {
		t.Fatalf("note = %q, want %q", note, want)
	}
}

func TestMCPActivationIsPerSession(t *testing.T) {
	gh := server(t, "github", 20000, nil, "create_issue")
	tools, toolsets, _ := mcpAgentTools(t, 1000, nil, nil, gh)
	_ = mcpReq(t, tools, toolsets, "s1")
	searchLoaded(t, tools, "s1", "create_issue")
	if !declared(mcpReq(t, tools, toolsets, "s1"))["create_issue"] {
		t.Fatal("not loaded in s1")
	}
	if declared(mcpReq(t, tools, toolsets, "s2"))["create_issue"] {
		t.Fatal("a load in s1 leaked into s2")
	}
}

func TestDeferredMCPToolCallableByName(t *testing.T) {
	gh := server(t, "github", 20000, nil, "create_issue")
	tools, toolsets, _ := mcpAgentTools(t, 1000, nil, nil, gh)
	req := mcpReq(t, tools, toolsets, "s1")
	if declared(req)["create_issue"] {
		t.Fatal("declared before activation")
	}
	rt, ok := req.Tools["create_issue"].(runnableTool)
	if !ok {
		t.Fatal("create_issue not dispatchable")
	}
	out, err := rt.Run(fakeToolCtx{sid: "s1"}, map[string]any{"x": "1"})
	if err != nil || out["name"] != "create_issue" {
		t.Fatalf("Run = %v, %v", out, err)
	}
	if !declared(mcpReq(t, tools, toolsets, "s1"))["create_issue"] {
		t.Fatal("a direct call did not load the tool")
	}
	if declared(mcpReq(t, tools, toolsets, "s2"))["create_issue"] {
		t.Fatal("a call in s1 loaded the tool in s2")
	}
}

func TestStaticAndMCPShareOneToolSearch(t *testing.T) {
	gh := server(t, "github", 20000, nil, "create_issue")
	static := []tool.Tool{echoTool(t, "Read", "r"), echoTool(t, "lsp_rename", "rename a symbol")}
	tools, toolsets, g := mcpAgentTools(t, 1000, static, []string{"lsp_*"}, gh)
	n := 0
	for _, tl := range tools {
		if tl.Name() == toolSearchName {
			n++
		}
		if dt, ok := tl.(*deferredTool); ok && dt.set != g.set {
			t.Fatal("static deferred tool not in the group's set")
		}
	}
	if n != 1 {
		t.Fatalf("%d tool_search tools, want 1", n)
	}
	_ = mcpReq(t, tools, toolsets, "s1")
	got := searchLoaded(t, tools, "s1", "lsp_rename create_issue")
	if len(got) != 2 {
		t.Fatalf("loaded = %v", got)
	}
	d := declared(mcpReq(t, tools, toolsets, "s1"))
	if !d["lsp_rename"] || !d["create_issue"] {
		t.Fatalf("after search: %v", d)
	}
}

func TestApplyDeferredToolsNoMCPNoOp(t *testing.T) {
	in := []tool.Tool{echoTool(t, "Read", "r"), echoTool(t, "Write", "w")}
	g := newMCPDeferral(10000)
	off := g.add("x", bp(false), &fakeListing{name: "x"})
	g0 := newMCPDeferral(0)
	auto0 := g0.add("y", nil, &fakeListing{name: "y"})
	plain := &mcpcfg.CachedToolset{}
	for _, toolsets := range [][]tool.Toolset{nil, {off}, {auto0}, {plain}} {
		out := applyDeferredTools(nil, in, toolsets)
		if len(out) != len(in) || &out[0] != &in[0] {
			t.Fatalf("toolsets %v: want the input slice back, got %v", toolsets, out)
		}
		if findTool(out, toolSearchName) != nil {
			t.Fatal("tool_search added")
		}
	}
}

func TestToolSearchDescriptionListsServers(t *testing.T) {
	gh := server(t, "github", 0, nil)
	fs := server(t, "files", 0, bp(false))
	gl := server(t, "gitlab", 0, bp(true))
	tools, _, _ := mcpAgentTools(t, 10000, nil, nil, gh, fs, gl)
	desc := findTool(tools, toolSearchName).Description()
	for _, want := range []string{
		"github: some MCP tools may be loaded on demand; search by keyword or by server name.",
		"gitlab: some MCP tools may be loaded on demand; search by keyword or by server name.",
	} {
		if !strings.Contains(desc, want) {
			t.Errorf("description lacks %q:\n%s", want, desc)
		}
	}
	if strings.Contains(desc, "files:") || strings.Contains(desc, "Deferred tools:") {
		t.Fatalf("description:\n%s", desc)
	}

	// Static deferred tools keep their names line.
	tools, _, _ = mcpAgentTools(t, 10000, []tool.Tool{echoTool(t, "lsp_hover", "h")}, []string{"lsp_*"}, gh)
	desc = findTool(tools, toolSearchName).Description()
	if !strings.Contains(desc, "Deferred tools: lsp_hover.") || !strings.Contains(desc, "github: some MCP tools") {
		t.Fatalf("description:\n%s", desc)
	}
}

// A sub-agent call runs under agenttool's per-call session; activation is
// keyed on the user-facing session so a later call of the same turn (or
// turn) of that session sees the tool loaded.
func TestDeferredActivationKeyedOnUserFacingSession(t *testing.T) {
	gh := describedServer(t, "github", 20000, nil, "create_issue", "open an issue")
	tools, toolsets, _ := mcpAgentTools(t, 1000, nil, nil, gh)
	reqIn := func(ctx fakeToolCtx) map[string]bool {
		all := append([]tool.Tool(nil), tools...)
		for _, ts := range toolsets {
			list, _ := ts.Tools(ctx)
			all = append(all, list...)
		}
		req := &model.LLMRequest{}
		for _, tl := range all {
			if err := tl.(interface {
				ProcessRequest(adk.ToolContext, *model.LLMRequest) error
			}).ProcessRequest(ctx, req); err != nil {
				t.Fatal(err)
			}
		}
		return declared(req)
	}
	_ = reqIn(fakeToolCtx{sid: "call-1", root: "S"})
	if got, _ := searchRun(t, tools, fakeToolCtx{sid: "call-1", root: "S"}, "issue"); !reflect.DeepEqual(got, []string{"create_issue"}) {
		t.Fatalf("loaded = %v", got)
	}
	if !reqIn(fakeToolCtx{sid: "call-2", root: "S"})["create_issue"] {
		t.Fatal("a load in one call of session S is not active in another call of S")
	}
	if reqIn(fakeToolCtx{sid: "call-3", root: "T"})["create_issue"] {
		t.Fatal("a load in session S leaked into session T")
	}
}

// An oauth server nobody has signed in to lists only its connect_<server>
// placeholder: the deferral sizes it as that one small tool.
func TestDeferralSizesOAuthServerFromPlaceholder(t *testing.T) {
	t.Setenv("OMNIS_HOME", t.TempDir())
	pool := mcpcfg.NewPool(nil)
	h, err := pool.Acquire(mcpcfg.Server{Name: "gh", Type: "http", URL: "http://127.0.0.1:1/mcp", Auth: "oauth"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	g := newMCPDeferral(10000)
	big := &fakeListing{name: "big", tools: []tool.Tool{echoTool(t, "big_x", "")}, tokens: 20000}
	tg, _ := g.add("gh", nil, h.Cached), g.add("big", nil, big)
	got, err := tg.Tools(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name() != "connect_gh" {
		t.Fatalf("tools = %v", got)
	}
	if !h.Cached.Listed() {
		t.Fatal("placeholder listing not counted as listed")
	}
	if n := h.Cached.EstimatedTokens(); n <= 0 || n > 200 {
		t.Fatalf("EstimatedTokens = %d, want one small tool", n)
	}
	if g.isDeferred("gh") || !g.isDeferred("big") {
		t.Fatalf("deferred = %v", g.deferred)
	}
}
