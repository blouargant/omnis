package agent

import (
	"log"
	"slices"
	"sort"
	"strings"
	"sync"

	"google.golang.org/adk/v2/tool"

	"github.com/blouargant/omnis/core/adk"
	mcpcfg "github.com/blouargant/omnis/internal/mcp"
	"github.com/blouargant/omnis/internal/skills"
)

// MCP servers added to a collection.
//
// A collection may list MCP servers (collections.json profile mcp_servers);
// every agent of a conversation filed under it that accepts collection
// connectors (RuntimeAgentConfig.CollectionConnectors — every agent but the
// router root and the agents that opt out) gets their tools at the next model
// call. Each such agent carries one collectionToolset whose Tools(ctx) resolves
// the session's list and delegates to the listed servers' own toolsets, so the
// agents are never rebuilt. With no resolver installed, or an empty list, it
// returns no tool: nothing is declared (no-op contract).

// collectionServersResolver, when set, maps a user-facing session id to its
// collection's MCP server names. The server installs one backed by the session
// registry and collections.json (the agent package cannot import
// internal/sessions); nil ⇒ no collection servers.
var (
	collectionServersMu       sync.RWMutex
	collectionServersResolver func(sessionID string) []string
)

// SetCollectionServersResolver installs the session → collection MCP servers
// resolver. The list it returns names real servers of mcp_config.json, in the
// collection's order (matched case-insensitively). Pass nil to clear it. Safe
// for concurrent use.
func SetCollectionServersResolver(f func(sessionID string) []string) {
	collectionServersMu.Lock()
	collectionServersResolver = f
	collectionServersMu.Unlock()
}

// collectionServers is the session's list, lower-cased, trimmed, without
// empty or repeated names, in order.
func collectionServers(sessionID string) []string {
	collectionServersMu.RLock()
	f := collectionServersResolver
	collectionServersMu.RUnlock()
	if f == nil {
		return nil
	}
	raw := f(sessionID)
	if len(raw) == 0 {
		return nil
	}
	out := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, n := range raw {
		n = strings.ToLower(strings.TrimSpace(n))
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	return out
}

// unknownCollectionLogged remembers the (session, server) pairs already logged
// for a collection server missing from the pool. Bounded like badBindingLogged.
var (
	unknownCollectionMu     sync.Mutex
	unknownCollectionLogged = map[string]bool{}
)

func logUnknownCollectionServerOnce(sessionID, server string) bool {
	k := sessionID + "\x00" + server
	unknownCollectionMu.Lock()
	defer unknownCollectionMu.Unlock()
	if unknownCollectionLogged[k] {
		return false
	}
	if len(unknownCollectionLogged) >= badBindingLogMax {
		unknownCollectionLogged = map[string]bool{}
	}
	unknownCollectionLogged[k] = true
	return true
}

// collectionNamesMax bounds the ToolNames cache; past it the cache is reset.
const collectionNamesMax = 256

// collectionMember is one collection server mounted for a session: the real
// server whose tools are offered and its toolset.
type collectionMember struct {
	Server  string
	Toolset tool.Toolset
	// Handle is the real server's pool handle (deferred flag, cached listing).
	Handle *mcpcfg.Handle
}

// collectionToolset offers, per session, the tools of the session's
// collection servers. One per accepting agent.
type collectionToolset struct {
	agent    string
	readOnly bool
	// byName holds the handles, keyed by lower-cased server name.
	byName map[string]*mcpcfg.Handle
	// envs holds, per lower-cased connector parent, its environments (read_only
	// ones only for a read-only agent; nil when none remains).
	envs map[string]*environmentToolset

	roLogMu sync.Mutex
	roLog   map[string]bool

	namesMu sync.Mutex
	names   map[string]map[string]string // session\x00invocation → tool → server

	// deferBudget is the agent's mcp_deferred_budget (set at build), used
	// when the agent carries tool_search (collection_mcp_defer.go).
	deferBudget int
	// deferral is set by attachDeferral; nil ⇒ every server declared.
	deferral *collectionDeferral

	hidMu sync.Mutex
	hid   map[string]map[string][]string // session → own toolset → collection servers hiding its tools

	// reserved holds the agent's static (non-MCP) tool names, set at build
	// by reserve: a collection tool of the same name is dropped (ADK rejects
	// two tools sharing a name), the agent's fixed capability wins.
	resMu       sync.RWMutex
	reserved    map[string]bool
	reservedLog map[string]bool // server\x00tool already logged
}

// newCollectionToolset builds the collection toolset of agent over the
// generation's global MCP handles.
func newCollectionToolset(agent string, handles []*mcpcfg.Handle, readOnly bool) *collectionToolset {
	t := &collectionToolset{
		agent:    agent,
		readOnly: readOnly,
		byName:   make(map[string]*mcpcfg.Handle, len(handles)),
		roLog:    map[string]bool{},
		names:    map[string]map[string]string{},
		hid:      map[string]map[string][]string{},
	}
	for _, h := range handles {
		if h == nil {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(h.Name))
		if _, dup := t.byName[k]; !dup {
			t.byName[k] = h
		}
	}
	cons := mcpcfg.ConnectorsOf(handles)
	if len(cons) > 0 {
		t.envs = make(map[string]*environmentToolset, len(cons))
		for k, con := range cons {
			if m, ok := newEnvironmentMount(con, t.byName, readOnly); ok {
				t.envs[k] = m.Toolset.(*environmentToolset)
			} else {
				t.envs[k] = nil
			}
		}
	}
	return t
}

// Name returns "collection".
func (t *collectionToolset) Name() string { return "collection" }

// logReadOnlyOnce reports whether the skip of server for this read-only agent
// is to be logged now.
func (t *collectionToolset) logReadOnlyOnce(server string) bool {
	t.roLogMu.Lock()
	defer t.roLogMu.Unlock()
	if t.roLog[server] {
		return false
	}
	t.roLog[server] = true
	return true
}

// members resolves the session's collection servers to mounted members, in
// list order, one per real server.
func (t *collectionToolset) members(sessionID string) []collectionMember {
	list := collectionServers(sessionID)
	if len(list) == 0 {
		return nil
	}
	var out []collectionMember
	seen := map[string]bool{}
	for _, name := range list {
		h, ok := t.byName[name]
		if !ok {
			if logUnknownCollectionServerOnce(sessionID, name) {
				log.Printf("mcp: session %q: collection server %q is not declared or not loaded: skipped", sessionID, name)
			}
			continue
		}
		if ets, isConnector := t.envs[name]; isConnector {
			if ets == nil {
				if t.readOnly && t.logReadOnlyOnce(name) {
					log.Printf("agent %q is read_only: collection MCP server %q is not mounted (no read_only environment)", t.agent, h.Name)
				}
				continue
			}
			m, ok := resolveEnvironment(sessionID, ets.connector, ets.members)
			if !ok || m.Handle == nil || m.Handle.Toolset == nil {
				continue
			}
			key := strings.ToLower(m.Server)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, collectionMember{Server: m.Server, Toolset: m.Handle.Toolset, Handle: m.Handle})
			continue
		}
		if t.readOnly && !h.ReadOnly {
			if t.logReadOnlyOnce(name) {
				log.Printf("agent %q is read_only: collection MCP server %q is not mounted (declare \"read_only\": true on it in mcp_config.json if its tools change nothing)", t.agent, h.Name)
			}
			continue
		}
		if h.Toolset == nil || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, collectionMember{Server: h.Name, Toolset: h.Toolset, Handle: h})
	}
	return out
}

// reserve records names the agent already holds as static (non-MCP) tools:
// the session's collection tools of the same name are never offered. Called
// at build, once the agent's final tool list is known.
func (t *collectionToolset) reserve(names []string) {
	if t == nil || len(names) == 0 {
		return
	}
	t.resMu.Lock()
	defer t.resMu.Unlock()
	if t.reserved == nil {
		t.reserved = make(map[string]bool, len(names))
	}
	for _, n := range names {
		if n != "" {
			t.reserved[n] = true
		}
	}
}

func (t *collectionToolset) isReserved(name string) bool {
	t.resMu.RLock()
	defer t.resMu.RUnlock()
	return t.reserved[name]
}

// logReservedOnce logs, once per (server, tool), that a collection tool was
// dropped because the agent already has a tool of that name.
func (t *collectionToolset) logReservedOnce(server, name string) {
	k := server + "\x00" + name
	t.resMu.Lock()
	if t.reservedLog == nil {
		t.reservedLog = map[string]bool{}
	}
	if t.reservedLog[k] {
		t.resMu.Unlock()
		return
	}
	if len(t.reservedLog) >= badBindingLogMax {
		t.reservedLog = map[string]bool{}
	}
	t.reservedLog[k] = true
	t.resMu.Unlock()
	log.Printf("agent %q: collection MCP server %q tool %q not offered: the agent already has a tool of that name", t.agent, server, name)
}

// reserveCollectionNames records, on the collection toolset among toolsets
// (none ⇒ no-op), the names of the agent's static tools and of its skill
// toolset: the only tools besides MCP ones a collection tool could collide
// with. The agent's own MCP toolsets are filtered the other way round
// (collectionFilteredToolset).
func reserveCollectionNames(tools []tool.Tool, toolsets []tool.Toolset) {
	coll := collectionOf(toolsets)
	if coll == nil {
		return
	}
	names := make([]string, 0, len(tools)+3)
	for _, tl := range tools {
		names = append(names, tl.Name())
	}
	for _, ts := range toolsets {
		names = append(names, skills.StaticToolNames(ts)...)
	}
	coll.reserve(names)
}

// Servers names the real servers the session's collection mounts on this
// agent, in list order.
func (t *collectionToolset) Servers(sessionID string) []string {
	ms := t.members(sessionID)
	if len(ms) == 0 {
		return nil
	}
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m.Server
	}
	return out
}

// list lists the session's collection tools, a tool name taken by an earlier
// server in the list being dropped, and the tool → server map.
func (t *collectionToolset) list(ctx adk.ReadonlyContext) ([]tool.Tool, map[string]string, error) {
	out, names, _, err := t.listMembers(ctx)
	return out, names, err
}

// listMembers is list plus the members listed.
func (t *collectionToolset) listMembers(ctx adk.ReadonlyContext) ([]tool.Tool, map[string]string, []collectionMember, error) {
	ms := t.members(envSessionID(ctx))
	if len(ms) == 0 {
		return nil, nil, nil, nil
	}
	var out []tool.Tool
	names := map[string]string{}
	for _, m := range ms {
		tools, err := m.Toolset.Tools(ctx)
		if err != nil {
			log.Printf("mcp: collection server %q: %v", m.Server, err)
			continue
		}
		for _, tl := range tools {
			if _, taken := names[tl.Name()]; taken {
				continue
			}
			if t.isReserved(tl.Name()) {
				t.logReservedOnce(m.Server, tl.Name())
				continue
			}
			names[tl.Name()] = m.Server
			out = append(out, tl)
		}
	}
	return out, names, ms, nil
}

// Tools returns the session's collection tools (none without servers). It
// always stores the names it just computed for this (session, invocation):
// the toolset sits before the agent's own MCP toolsets, so their filters,
// called after it in the same model call, read fresh names even when a
// server's listing changed since an earlier call of the invocation.
//
// When the agent carries tool_search (attachDeferral), the tools of the
// servers deferred for this session are returned wrapped as deferredTool:
// callable, declared once activated. Their names still count as the
// collection's, so the agent's own duplicates stay hidden.
func (t *collectionToolset) Tools(ctx adk.ReadonlyContext) ([]tool.Tool, error) {
	out, names, ms, err := t.listMembers(ctx)
	if names == nil {
		names = map[string]string{}
	}
	t.storeNames(namesKey(ctx), names)
	if dec := t.decision(ctx, ms); len(dec) > 0 {
		out = t.wrapDeferred(out, names, dec)
	}
	return out, err
}

// ToolNames maps each collection tool name of this call's session to its
// server. Computed once per (session, invocation) and cached.
func (t *collectionToolset) ToolNames(ctx adk.ReadonlyContext) map[string]string {
	key := namesKey(ctx)
	t.namesMu.Lock()
	if m, ok := t.names[key]; ok {
		t.namesMu.Unlock()
		return m
	}
	t.namesMu.Unlock()
	_, names, _ := t.list(ctx)
	if names == nil {
		names = map[string]string{}
	}
	t.storeNames(key, names)
	return names
}

func (t *collectionToolset) storeNames(key string, names map[string]string) {
	t.namesMu.Lock()
	defer t.namesMu.Unlock()
	if _, ok := t.names[key]; !ok && len(t.names) >= collectionNamesMax {
		t.names = map[string]map[string]string{}
	}
	t.names[key] = names
}

// namesKey is the (session, invocation) key of a listing context.
func namesKey(ctx adk.ReadonlyContext) string {
	return envSessionID(ctx) + "\x00" + safeInvocationID(ctx)
}

// safeInvocationID returns ctx's invocation id, or "" (a test context may
// panic on it).
func safeInvocationID(ctx adk.ReadonlyContext) (id string) {
	if ctx == nil {
		return ""
	}
	defer func() {
		if recover() != nil {
			id = ""
		}
	}()
	return ctx.InvocationID()
}

// rootToolsConfig is the configuration a squad root's tools are built from:
// the router root never receives collection connectors.
func rootToolsConfig(cfg RuntimeAgentConfig, routerRoot bool) RuntimeAgentConfig {
	if routerRoot {
		cfg.CollectionConnectors = false
	}
	return cfg
}

// collectionFilteredToolset is one of the agent's own MCP toolsets with the
// tool names the session's collection provides removed: a collection tool
// replaces the agent's own tool of the same name, so no name is declared
// twice. Tools pass through unwrapped (their MCPAnnotations/PermissionName
// are untouched).
type collectionFilteredToolset struct {
	inner tool.Toolset
	coll  *collectionToolset
}

// Name returns the inner toolset's name.
func (t *collectionFilteredToolset) Name() string { return t.inner.Name() }

// Tools returns the inner tools minus those the session's collection
// provides. With no collection tool the inner list is returned as is.
func (t *collectionFilteredToolset) Tools(ctx adk.ReadonlyContext) ([]tool.Tool, error) {
	list, err := t.inner.Tools(ctx)
	if err != nil || len(list) == 0 {
		if err == nil {
			t.coll.recordHidden(envSessionID(ctx), t.inner.Name(), nil)
		}
		return list, err
	}
	return t.coll.hide(ctx, list, t.inner.Name()), nil
}

// collectionFilteredListing is a filtered toolset that the MCP deferral can
// measure: Listed and EstimatedTokens delegate to the inner listing (the
// estimate counts the hidden tools too). Because tool_search reads the
// deferral's listing, a hidden name is never offered there either.
type collectionFilteredListing struct {
	collectionFilteredToolset
	listing mcpListing
}

// Listed reports whether the inner listing has succeeded once.
func (t *collectionFilteredListing) Listed() bool { return t.listing.Listed() }

// EstimatedTokens returns the inner listing's estimate.
func (t *collectionFilteredListing) EstimatedTokens() int { return t.listing.EstimatedTokens() }

// hide drops from list (the tools of the agent's own toolset own) the tools
// whose name the session's collection provides; list itself is returned when
// none is dropped. Which collection servers hid tools of own is recorded for
// the per-call line (recordHidden).
func (t *collectionToolset) hide(ctx adk.ReadonlyContext, list []tool.Tool, own string) []tool.Tool {
	sid := envSessionID(ctx)
	names := t.ToolNames(ctx)
	var by []string
	for _, tl := range list {
		if srv, ok := names[tl.Name()]; ok && !slices.Contains(by, srv) {
			by = append(by, srv)
		}
	}
	out := list
	if len(by) > 0 {
		out = make([]tool.Tool, 0, len(list))
		for _, tl := range list {
			if _, ok := names[tl.Name()]; !ok {
				out = append(out, tl)
			}
		}
	}
	t.recordHidden(sid, own, by)
	return out
}

// collectionHiddenMax bounds the hidden-record map; past it the map is reset.
const collectionHiddenMax = 256

// recordHidden notes that the collection servers by hid tools of the agent's
// own toolset own in session sid (none ⇒ the entry is cleared).
func (t *collectionToolset) recordHidden(sid, own string, by []string) {
	t.hidMu.Lock()
	defer t.hidMu.Unlock()
	m := t.hid[sid]
	if len(by) == 0 {
		if m != nil {
			delete(m, own)
		}
		return
	}
	if m == nil {
		if len(t.hid) >= collectionHiddenMax {
			t.hid = map[string]map[string][]string{}
		}
		m = map[string][]string{}
		t.hid[sid] = m
	}
	m[own] = by
}

// replaced maps each collection server of session sid to the agent's own
// toolsets whose tools it hid at the latest listing, sorted.
func (t *collectionToolset) replaced(sid string) map[string][]string {
	t.hidMu.Lock()
	defer t.hidMu.Unlock()
	out := map[string][]string{}
	for own, by := range t.hid[sid] {
		for _, srv := range by {
			out[strings.ToLower(srv)] = append(out[strings.ToLower(srv)], own)
		}
	}
	for k := range out {
		sort.Strings(out[k])
	}
	return out
}

// unwrapCollectionFilter returns the toolset a collection filter wraps, or ts.
func unwrapCollectionFilter(ts tool.Toolset) tool.Toolset {
	switch f := ts.(type) {
	case *collectionFilteredListing:
		return f.inner
	case *collectionFilteredToolset:
		return f.inner
	}
	return ts
}

// filterMountsForCollection wraps the agent's own MCP mounts so they hide the
// tools coll provides for the session. coll nil ⇒ mounts unchanged.
func filterMountsForCollection(mounts []mcpMount, coll *collectionToolset) []mcpMount {
	if coll == nil || len(mounts) == 0 {
		return mounts
	}
	out := make([]mcpMount, len(mounts))
	for i, m := range mounts {
		var listing *collectionFilteredListing
		if m.Listing != nil {
			listing = &collectionFilteredListing{
				collectionFilteredToolset: collectionFilteredToolset{inner: m.Listing, coll: coll},
				listing:                   m.Listing,
			}
			m.Listing = listing
		}
		if m.Toolset != nil {
			// Interface comparison: true only when Toolset and Listing are the
			// same pointer (an environment toolset), which all MCP toolsets are.
			if listing != nil && m.Toolset == tool.Toolset(listing.listing) {
				m.Toolset = listing
			} else {
				m.Toolset = &collectionFilteredToolset{inner: m.Toolset, coll: coll}
			}
		}
		out[i] = m
	}
	return out
}
