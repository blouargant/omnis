package agent

import (
	"log"
	"sort"
	"sync"
	"time"

	"google.golang.org/adk/v2/tool"

	"github.com/blouargant/omnis/core/adk"
	mcpcfg "github.com/blouargant/omnis/internal/mcp"
)

// Deferred MCP servers.
//
// An MCP server's tool declarations are re-sent on every model call; a
// GitHub-style server with ~90 tools costs ~20k tokens per call whether the
// agent uses it or not. Per agent, the MCP servers it mounts form one deferral
// group: a server declared `deferred: true` is always deferred (and never even
// listed until tool_search wakes it), one declared `deferred: false` never is,
// and the others are deferred, largest first, while the declarations kept
// exceed the budget (RuntimeSettings.MCPDeferredBudget). The decision is taken
// once, at the agent's first model call, and then kept. A deferred server's
// tools are wrapped as deferredTool, so they stay callable and are declared
// once the session activates them.

// mcpListing is what the deferral needs from a server's toolset;
// *mcp.CachedToolset satisfies it.
type mcpListing interface {
	tool.Toolset
	// Listed reports whether a listing has succeeded at least once.
	Listed() bool
	// EstimatedTokens approximates the cached declarations' token cost.
	EstimatedTokens() int
}

// chooseDeferredServers decides which servers are deferred. forced holds each
// server's declared choice (nil = automatic); a forced-true server is always
// deferred, a forced-false one never. Automatic servers are deferred, largest
// first (ties by name), while the sizes of the servers not deferred exceed
// budget. A budget of 0 (or less) defers no automatic server.
func chooseDeferredServers(sizes map[string]int, forced map[string]*bool, budget int) map[string]bool {
	out := map[string]bool{}
	names := make([]string, 0, len(sizes)+len(forced))
	seen := map[string]bool{}
	for n := range sizes {
		if !seen[n] {
			seen[n] = true
			names = append(names, n)
		}
	}
	for n := range forced {
		if !seen[n] {
			seen[n] = true
			names = append(names, n)
		}
	}
	sort.Strings(names)

	kept := 0
	var auto []string
	for _, n := range names {
		switch f := forced[n]; {
		case f != nil && *f:
			out[n] = true
		case f != nil:
			out[n] = false
			kept += sizes[n]
		default:
			out[n] = false
			kept += sizes[n]
			auto = append(auto, n)
		}
	}
	if budget <= 0 {
		return out
	}
	// Largest first, ties by name ascending (names are already sorted).
	sort.SliceStable(auto, func(i, j int) bool { return sizes[auto[i]] > sizes[auto[j]] })
	for _, n := range auto {
		if kept <= budget {
			break
		}
		out[n] = true
		kept -= sizes[n]
	}
	return out
}

// mcpDeferral is one agent's deferral group (one per agent per build).
type mcpDeferral struct {
	budget  int
	set     *deferredSet
	members []*deferredMCPToolset // mount order

	once sync.Once

	mu       sync.Mutex
	decided  bool
	deferred map[string]bool // server → deferred (valid once decided)
	woken    map[string]bool // forced-true servers woken by tool_search
}

// newMCPDeferral returns an empty group with its own deferredSet.
func newMCPDeferral(budget int) *mcpDeferral {
	return &mcpDeferral{budget: budget, set: &deferredSet{}, woken: map[string]bool{}}
}

// add mounts one server in the group and returns its toolset.
func (g *mcpDeferral) add(server string, forced *bool, src mcpListing) *deferredMCPToolset {
	ts := &deferredMCPToolset{group: g, server: server, forced: forced, src: src}
	g.members = append(g.members, ts)
	return ts
}

// servers returns the group's server names in mount order.
func (g *mcpDeferral) servers() []string {
	out := make([]string, len(g.members))
	for i, m := range g.members {
		out[i] = m.server
	}
	return out
}

// mayDefer reports whether any server of the group can end up deferred: a
// forced-true server, or an automatic one under a positive budget.
func (g *mcpDeferral) mayDefer() bool {
	for _, m := range g.members {
		if m.forcedTrue() || (m.forced == nil && g.budget > 0) {
			return true
		}
	}
	return false
}

// decide takes the group's decision once: it lists every server that is not
// forced true (concurrently, through their caches) and applies
// chooseDeferredServers. A server that has not listed counts 0.
func (g *mcpDeferral) decide(ctx adk.ReadonlyContext) {
	g.once.Do(func() {
		forced := map[string]*bool{}
		sizes := map[string]int{}
		needList := false
		for _, m := range g.members {
			forced[m.server] = m.forced
			if m.forced == nil && g.budget > 0 {
				needList = true
			}
		}
		if needList {
			var wg sync.WaitGroup
			var mu sync.Mutex
			for _, m := range g.members {
				if m.forcedTrue() {
					continue
				}
				wg.Add(1)
				go func(m *deferredMCPToolset) {
					defer wg.Done()
					_, _ = m.src.Tools(ctx)
					size := 0
					if m.src.Listed() {
						size = m.src.EstimatedTokens()
					}
					mu.Lock()
					sizes[m.server] += size
					mu.Unlock()
				}(m)
			}
			wg.Wait()
		}
		d := chooseDeferredServers(sizes, forced, g.budget)
		g.mu.Lock()
		g.deferred = d
		g.decided = true
		g.mu.Unlock()
	})
}

func (g *mcpDeferral) isDeferred(server string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.deferred[server]
}

func (g *mcpDeferral) isWoken(server string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.woken[server]
}

// wake marks a forced-true server woken, lists it and returns its wrapped
// tools (used by tool_search). An unknown server returns nil.
func (g *mcpDeferral) wake(ctx adk.ReadonlyContext, server string) []*deferredTool {
	for _, m := range g.members {
		if m.server != server {
			continue
		}
		if m.forcedTrue() {
			g.mu.Lock()
			g.woken[server] = true
			g.mu.Unlock()
		}
		if !m.deferred() {
			return nil
		}
		list, _ := m.src.Tools(ctx)
		return m.wrapAll(list)
	}
	return nil
}

// deferredTools returns the wrapped tools of every deferred server that is
// already listed (automatic) or woken (forced true), for tool_search.
func (g *mcpDeferral) deferredTools(ctx adk.ReadonlyContext) []*deferredTool {
	var out []*deferredTool
	for _, m := range g.members {
		if m.forcedTrue() {
			if !g.isWoken(m.server) {
				continue
			}
		} else if !m.deferred() || !m.src.Listed() {
			continue
		}
		list, _ := m.src.Tools(ctx)
		out = append(out, m.wrapAll(list)...)
	}
	return out
}

// deferredMCPToolset is one server's toolset inside a deferral group.
type deferredMCPToolset struct {
	group  *mcpDeferral
	server string
	forced *bool
	src    mcpListing

	logMu   sync.Mutex
	lastLog time.Time
}

func (t *deferredMCPToolset) forcedTrue() bool { return t.forced != nil && *t.forced }

// deferred reports whether the server is deferred (false until the group has
// decided, for an automatic server).
func (t *deferredMCPToolset) deferred() bool {
	if t.forcedTrue() {
		return true
	}
	return t.group.isDeferred(t.server)
}

// Name returns the server name.
func (t *deferredMCPToolset) Name() string { return t.server }

// logListError logs a listing error, at most once a minute per server.
func (t *deferredMCPToolset) logListError(err error) {
	t.logMu.Lock()
	defer t.logMu.Unlock()
	if now := time.Now(); now.Sub(t.lastLog) >= time.Minute {
		t.lastLog = now
		log.Printf("mcp: listing tools of server %q failed: %v", t.server, err)
	}
}

// Tools returns the server's tools, wrapped as deferred when the server is
// deferred. A forced-true server that tool_search has not woken returns
// nothing and is never listed. It never returns an error: a failed listing
// contributes no tool (logged at most once a minute).
func (t *deferredMCPToolset) Tools(ctx adk.ReadonlyContext) ([]tool.Tool, error) {
	if t.forcedTrue() {
		if !t.group.isWoken(t.server) {
			return nil, nil
		}
	} else {
		t.group.decide(ctx)
	}
	list, err := t.src.Tools(ctx)
	if err != nil {
		// A listing error never fails the request: the server just
		// contributes no tool this time.
		t.logListError(err)
		return nil, nil
	}
	if !t.deferred() {
		return list, nil
	}
	out := make([]tool.Tool, 0, len(list))
	for _, tl := range list {
		if rt, ok := tl.(runnableTool); ok {
			out = append(out, &deferredTool{inner: rt, set: t.group.set, server: t.server})
		} else {
			out = append(out, tl)
		}
	}
	return out, nil
}

// wrapAll wraps the runnable tools of list (others are skipped: they cannot
// be deferred, and Tools returns them declared).
func (t *deferredMCPToolset) wrapAll(list []tool.Tool) []*deferredTool {
	out := make([]*deferredTool, 0, len(list))
	for _, tl := range list {
		if rt, ok := tl.(runnableTool); ok {
			out = append(out, &deferredTool{inner: rt, set: t.group.set, server: t.server})
		}
	}
	return out
}

// mcpToolsets returns the toolsets an agent mounts for its MCP handles (see
// mcpMountToolsets).
func mcpToolsets(handles []*mcpcfg.Handle, budget int) []tool.Toolset {
	return mcpMountToolsets(handleMounts(handles), budget)
}

// mcpMountToolsets returns the toolsets an agent mounts for its MCP mounts:
// one deferral group over the mounts when any may be deferred, else the
// mounts' own toolsets unchanged. A mount without a listing is mounted as is
// (it cannot be measured). A connector keeps its name as the server name of
// its deferred tools.
func mcpMountToolsets(mounts []mcpMount, budget int) []tool.Toolset {
	g := newMCPDeferral(budget)
	for _, m := range mounts {
		if m.Listing != nil {
			g.add(m.Name, m.Deferred, m.Listing)
		}
	}
	out := make([]tool.Toolset, 0, len(mounts))
	if !g.mayDefer() {
		for _, m := range mounts {
			out = append(out, m.Toolset)
		}
		return out
	}
	i := 0
	for _, m := range mounts {
		if m.Listing == nil {
			out = append(out, m.Toolset)
			continue
		}
		out = append(out, g.members[i])
		i++
	}
	return out
}

// mcpMayDeferNames lists the mounted servers that can end up deferred (see
// mcpMountMayDeferNames).
func mcpMayDeferNames(handles []*mcpcfg.Handle, budget int) []string {
	return mcpMountMayDeferNames(handleMounts(handles), budget)
}

// mcpMountMayDeferNames lists the mounts that can end up deferred (a
// forced-true one, or an automatic one under a positive budget), in mount
// order: the servers the loader note tells the model to wake with tool_search.
func mcpMountMayDeferNames(mounts []mcpMount, budget int) []string {
	var out []string
	for _, m := range mounts {
		if m.Listing == nil {
			continue
		}
		if (m.Deferred != nil && *m.Deferred) || (m.Deferred == nil && budget > 0) {
			out = append(out, m.Name)
		}
	}
	return out
}
