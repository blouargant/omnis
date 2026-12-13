package agent

import (
	"strings"
	"sync"

	"google.golang.org/adk/v2/tool"

	"github.com/blouargant/omnis/core/adk"
)

// Per-session deferral of collection MCP servers (Ruling R1).
//
// The agent's own MCP servers are sized once per generation (deferred_mcp.go).
// A collection's servers depend on the conversation, so their decision is
// taken per (session, list signature): at the first Tools call that sees that
// list, kept until the list changes. Same rule as the own servers
// (chooseDeferredServers: deferred:true always, deferred:false never, the
// others largest first) against what is left of mcp_deferred_budget after the
// agent's own declared tools. Sizes come from cached listings only: the
// members are listed by the collection toolset anyway (it needs their names),
// and a server whose listing never succeeded counts 0, so it is declared.
//
// Only an agent that already carries tool_search defers collection servers:
// applyDeferredTools calls attachDeferral when it mounts one. Without it every
// collection server is declared (adding tool_search would change the agent's
// declarations, breaking the no-op contract).

// collectionDeferral is what attachDeferral hands to the collection toolset.
type collectionDeferral struct {
	set    *deferredSet
	budget int
	// ownDeclared approximates the token size the agent's own MCP keeps
	// declared (see ownDeclaredFor).
	ownDeclared func(ctx adk.ReadonlyContext) int

	mu        sync.Mutex
	decisions map[string]map[string]bool // session\x00signature → server → deferred
}

// collectionDecisionsMax bounds the decisions map; past it the map is reset.
const collectionDecisionsMax = 256

// attachDeferral makes the toolset defer its large servers into set (the
// agent's deferredSet, shared with its tool_search). budget is the agent's
// mcp_deferred_budget; ownDeclared (may be nil ⇒ 0) returns the size the
// agent's own MCP declares. Called at build, before any use.
func (t *collectionToolset) attachDeferral(set *deferredSet, budget int, ownDeclared func(ctx adk.ReadonlyContext) int) {
	if set == nil {
		return
	}
	t.deferral = &collectionDeferral{set: set, budget: budget, ownDeclared: ownDeclared, decisions: map[string]map[string]bool{}}
}

// decision returns the session's deferral decision for the listed members
// (server → deferred), taking it if this (session, list) has none yet. nil
// without deferral or members.
func (t *collectionToolset) decision(ctx adk.ReadonlyContext, ms []collectionMember) map[string]bool {
	d := t.deferral
	if d == nil || len(ms) == 0 {
		return nil
	}
	sig := make([]string, len(ms))
	for i, m := range ms {
		sig[i] = strings.ToLower(m.Server)
	}
	key := envSessionID(ctx) + "\x00" + strings.Join(sig, "\x00")
	d.mu.Lock()
	dec, ok := d.decisions[key]
	d.mu.Unlock()
	if ok {
		return dec
	}

	sizes := map[string]int{}
	forced := map[string]*bool{}
	for _, m := range ms {
		forced[m.Server] = nil
		if m.Handle != nil {
			forced[m.Server] = m.Handle.Deferred
		}
		sizes[m.Server] = memberSize(m)
	}
	own := 0
	if d.budget > 0 && d.ownDeclared != nil {
		own = d.ownDeclared(ctx)
	}
	dec = chooseCollectionDeferred(sizes, forced, d.budget, own)

	d.mu.Lock()
	if prev, ok := d.decisions[key]; ok {
		dec = prev // a concurrent call decided first: keep one decision
	} else {
		if len(d.decisions) >= collectionDecisionsMax {
			d.decisions = map[string]map[string]bool{}
		}
		d.decisions[key] = dec
	}
	d.mu.Unlock()
	return dec
}

// chooseCollectionDeferred applies chooseDeferredServers against the budget
// left after own. With no budget left (but a positive budget), every
// automatic server that has a size is deferred.
func chooseCollectionDeferred(sizes map[string]int, forced map[string]*bool, budget, own int) map[string]bool {
	if budget <= 0 {
		return chooseDeferredServers(sizes, forced, 0)
	}
	left := budget - own
	if left > 0 {
		return chooseDeferredServers(sizes, forced, left)
	}
	out := chooseDeferredServers(sizes, forced, 0)
	for n, size := range sizes {
		if forced[n] == nil && size > 0 {
			out[n] = true
		}
	}
	return out
}

// memberSize is the member's cached declaration size: its cached listing's
// estimate once listed, else 0 (never connects).
func memberSize(m collectionMember) int {
	var l mcpListing
	if m.Handle != nil && m.Handle.Cached != nil {
		l = m.Handle.Cached
	} else if ml, ok := m.Toolset.(mcpListing); ok {
		l = ml
	}
	if l == nil || !l.Listed() {
		return 0
	}
	return l.EstimatedTokens()
}

// wrapDeferred wraps the runnable tools of deferred servers.
func (t *collectionToolset) wrapDeferred(list []tool.Tool, names map[string]string, dec map[string]bool) []tool.Tool {
	out := make([]tool.Tool, 0, len(list))
	for _, tl := range list {
		server := names[tl.Name()]
		if rt, ok := tl.(runnableTool); ok && dec[server] {
			out = append(out, &deferredTool{inner: rt, set: t.deferral.set, server: server})
			continue
		}
		out = append(out, tl)
	}
	return out
}

// deferredTools returns the session's deferred collection tools, wrapped
// (for tool_search). nil without deferral.
func (t *collectionToolset) deferredTools(ctx adk.ReadonlyContext) []*deferredTool {
	if t == nil || t.deferral == nil {
		return nil
	}
	list, names, ms, _ := t.listMembers(ctx)
	dec := t.decision(ctx, ms)
	var out []*deferredTool
	for _, tl := range list {
		server := names[tl.Name()]
		if rt, ok := tl.(runnableTool); ok && dec[server] {
			out = append(out, &deferredTool{inner: rt, set: t.deferral.set, server: server})
		}
	}
	return out
}

// deferredServers maps each collection server of the session (lower-cased)
// to whether it is deferred, with its real name. nil without deferral.
func (t *collectionToolset) deferredServers(ctx adk.ReadonlyContext) map[string]collServerState {
	if t == nil || t.deferral == nil {
		return nil
	}
	_, _, ms, _ := t.listMembers(ctx)
	dec := t.decision(ctx, ms)
	out := make(map[string]collServerState, len(ms))
	for _, m := range ms {
		out[strings.ToLower(m.Server)] = collServerState{server: m.Server, deferred: dec[m.Server]}
	}
	return out
}

type collServerState struct {
	server   string
	deferred bool
}

// collectionOf returns the collection toolset among toolsets, or nil.
func collectionOf(toolsets []tool.Toolset) *collectionToolset {
	for _, ts := range toolsets {
		if c, ok := ts.(*collectionToolset); ok {
			return c
		}
	}
	return nil
}

// ownDeclaredFor returns the size the agent's own MCP keeps declared, for the
// collection deferral: the cached estimates of the group's servers that are
// not deferred, once the group has decided (deciding it first if needed — the
// own toolsets would right after, in the same model call). No group ⇒ 0. The
// estimate of a filtered listing counts the tools a collection hides too, and
// servers mounted outside the group (unmeasurable) count 0: an approximation.
func ownDeclaredFor(group *mcpDeferral) func(ctx adk.ReadonlyContext) int {
	if group == nil {
		return nil
	}
	return func(ctx adk.ReadonlyContext) int {
		group.decide(ctx)
		total := 0
		for _, m := range group.members {
			if m.deferred() || !m.src.Listed() {
				continue
			}
			total += m.src.EstimatedTokens()
		}
		return total
	}
}

// deferredNow reports which of session sid's collection servers (lower-cased)
// are deferred by the decision already taken for its current list; nil when
// none is taken yet (or without deferral). It never decides.
func (t *collectionToolset) deferredNow(sid string) map[string]bool {
	if t == nil || t.deferral == nil {
		return nil
	}
	ms := t.members(sid)
	if len(ms) == 0 {
		return nil
	}
	sig := make([]string, len(ms))
	for i, m := range ms {
		sig[i] = strings.ToLower(m.Server)
	}
	d := t.deferral
	d.mu.Lock()
	dec := d.decisions[sid+"\x00"+strings.Join(sig, "\x00")]
	d.mu.Unlock()
	out := map[string]bool{}
	for srv, def := range dec {
		if def {
			out[strings.ToLower(srv)] = true
		}
	}
	return out
}
