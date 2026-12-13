package agent

import (
	"fmt"
	"path"
	"sort"
	"strings"
	"sync"

	gomcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
	"google.golang.org/adk/v2/tool/toolutils"
	"google.golang.org/genai"

	"github.com/blouargant/omnis/core/adk"
	"github.com/blouargant/omnis/core/permissions"
	mcpcfg "github.com/blouargant/omnis/internal/mcp"
)

// Deferred tools (agent.json `deferred_tools`).
//
// Every declared tool's schema is re-sent on every model call. An agent that
// holds tools it rarely uses pays for them on every step: the Coding squad's
// coder declared 51 tools (~9.4k tokens) and, over six benchmark trials, used
// nine of them. A deferred tool stays CALLABLE — it is registered in the
// request's dispatch map — but its declaration is left out until the session
// activates it, either through tool_search or by calling it by name (the
// tool_search description lists every deferred name). Once active it is
// declared on every later call of that session. Idea taken from Pi's
// tool_search; see CLAUDE.md "Deferred tools".

// toolSearchName is the tool that finds and loads deferred tools.
const toolSearchName = "tool_search"

// toolSearchMaxResults bounds how many tools one search loads.
const toolSearchMaxResults = 12

// deferredSet holds one agent's deferred tools and, per session, which of
// them are active.
type deferredSet struct {
	tools []*deferredTool // sorted by name

	mu     sync.Mutex
	active map[string]map[string]bool // user-facing session id (realSessionID) → tool name → active
}

func (s *deferredSet) isActive(sessionID, name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active[sessionID][name]
}

func (s *deferredSet) activate(sessionID string, names ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active == nil {
		s.active = map[string]map[string]bool{}
	}
	m := s.active[sessionID]
	if m == nil {
		m = map[string]bool{}
		s.active[sessionID] = m
	}
	for _, n := range names {
		m[n] = true
	}
}

// deferredTool wraps a tool whose declaration is withheld until activated.
type deferredTool struct {
	inner runnableTool
	set   *deferredSet
	// server is the MCP server the tool comes from (empty for a tool
	// deferred by agent.json `deferred_tools`).
	server string
}

func (t *deferredTool) Name() string        { return t.inner.Name() }
func (t *deferredTool) Description() string { return t.inner.Description() }
func (t *deferredTool) IsLongRunning() bool { return t.inner.IsLongRunning() }

func (t *deferredTool) Declaration() *genai.FunctionDeclaration { return t.inner.Declaration() }

// MCPAnnotations forwards the wrapped MCP tool's annotations (nil for a tool
// that has none). A tool of a deferred server that was never woken is not
// listed at all, so there is nothing to forward until it is loaded.
func (t *deferredTool) MCPAnnotations() *gomcp.ToolAnnotations {
	if at, ok := t.inner.(mcpcfg.AnnotatedTool); ok {
		return at.MCPAnnotations()
	}
	return nil
}

// MCPConnectorPermissions forwards the wrapped MCP tool's server setting.
func (t *deferredTool) MCPConnectorPermissions() string {
	if ct, ok := t.inner.(interface{ MCPConnectorPermissions() string }); ok {
		return ct.MCPConnectorPermissions()
	}
	return ""
}

// PermissionName forwards the wrapped tool's permission name
// (mcp__<server>__<tool> for an MCP tool), so the gate, hooks and persisted
// rules see a deferred MCP tool exactly as a declared one.
func (t *deferredTool) PermissionName() string { return permissions.PermissionName(t.inner) }

// OmnisSignInPlaceholder forwards the MCP sign-in placeholder's marker, which
// the permission gate keys on (core/permissions.IsSignInPlaceholder).
func (t *deferredTool) OmnisSignInPlaceholder() bool {
	return permissions.IsSignInPlaceholder(t.inner)
}

// ProcessRequest always registers the tool for dispatch (so a call by name
// works and activates it), but adds its declaration only when active. It
// registers THIS wrapper, whose Run activates before delegating.
func (t *deferredTool) ProcessRequest(ctx adk.ToolContext, req *model.LLMRequest) error {
	if t.set.isActive(realSessionID(ctx), t.Name()) {
		return toolutils.PackTool(req, t)
	}
	if req.Tools == nil {
		req.Tools = map[string]any{}
	}
	if _, dup := req.Tools[t.Name()]; dup {
		return fmt.Errorf("duplicate tool: %q", t.Name())
	}
	req.Tools[t.Name()] = t
	return nil
}

func (t *deferredTool) Run(ctx adk.ToolContext, args any) (map[string]any, error) {
	t.set.activate(realSessionID(ctx), t.Name())
	return t.inner.Run(ctx, args)
}

// matchesDeferred reports whether name matches one of the patterns (tool
// names or path.Match globs such as "lsp_*").
func matchesDeferred(patterns []string, name string) bool {
	for _, p := range patterns {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if p == name {
			return true
		}
		if ok, err := path.Match(p, name); err == nil && ok {
			return true
		}
	}
	return false
}

// applyDeferredTools wraps the tools matching patterns and appends ONE
// tool_search tool covering them and the agent's deferred MCP servers (the
// deferral group found in toolsets, see deferred_mcp.go). With no pattern
// matching a deferrable tool and no MCP server that may be deferred, tools is
// returned unchanged. A tool that cannot be wrapped (it is not a plain
// runnable function tool) stays declared.
func applyDeferredTools(patterns []string, tools []tool.Tool, toolsets []tool.Toolset) []tool.Tool {
	group := mcpDeferralOf(toolsets)
	if group != nil && !group.mayDefer() {
		group = nil
	}
	if len(patterns) == 0 && group == nil {
		return tools
	}
	// One set per agent: the MCP group's when there is one, so static and MCP
	// tools share one activation map and one tool_search.
	set := &deferredSet{}
	if group != nil {
		set = group.set
	}
	var static []*deferredTool
	out := make([]tool.Tool, 0, len(tools)+1)
	for _, t := range tools {
		rt, ok := t.(runnableTool)
		if !ok || t.Name() == toolSearchName || !matchesDeferred(patterns, t.Name()) {
			out = append(out, t)
			continue
		}
		dt := &deferredTool{inner: rt, set: set}
		static = append(static, dt)
		out = append(out, dt)
	}
	if len(static) == 0 && group == nil {
		return tools
	}
	sort.Slice(static, func(i, j int) bool { return static[i].Name() < static[j].Name() })
	set.mu.Lock()
	set.tools = static
	set.mu.Unlock()
	coll := collectionOf(toolsets)
	if ts := newToolSearchTool(set, group, coll); ts != nil {
		out = append(out, ts)
		// Ruling R1: an agent that carries tool_search also defers its
		// collection's large servers, per session, into the same set.
		if coll != nil {
			budget := coll.deferBudget
			if group != nil {
				budget = group.budget
			}
			coll.attachDeferral(set, budget, ownDeclaredFor(group))
		}
	}
	return out
}

// mcpDeferralOf returns the deferral group of the agent's MCP toolsets, or
// nil when none is mounted (one group per agent).
func mcpDeferralOf(toolsets []tool.Toolset) *mcpDeferral {
	for _, ts := range toolsets {
		if d, ok := ts.(*deferredMCPToolset); ok {
			return d.group
		}
	}
	return nil
}

type toolSearchIn struct {
	Query string `json:"query" jsonschema:"Keywords or exact tool names, e.g. \"rename symbol\" or \"lsp_rename lsp_references\""`
}

type toolSearchHit struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type toolSearchOut struct {
	Loaded []toolSearchHit `json:"loaded"`
	Note   string          `json:"note"`
}

// newToolSearchTool builds tool_search over set, the agent's MCP deferral
// group (may be nil) and its collection toolset (may be nil). The description
// is fixed at build time: it never names collection servers, which depend on
// the conversation.
func newToolSearchTool(set *deferredSet, group *mcpDeferral, coll *collectionToolset) tool.Tool {
	names := make([]string, len(set.tools))
	for i, t := range set.tools {
		names[i] = t.Name()
	}
	var serverLines []string
	if group != nil {
		for _, m := range group.members {
			if m.forcedTrue() || (m.forced == nil && group.budget > 0) {
				serverLines = append(serverLines, m.server+": some MCP tools may be loaded on demand; search by keyword or by server name.")
			}
		}
	}
	staticLine := ""
	if len(names) > 0 {
		staticLine = "Deferred tools: " + strings.Join(names, ", ") + "."
	}
	catalog := staticLine
	for _, l := range serverLines {
		if catalog != "" {
			catalog += "\n"
		}
		catalog += l
	}
	desc := "Loads tools that are not declared by default to keep requests small. " +
		"Search by keywords or exact names; the matching tools become available for the rest of the session and you call them directly afterwards."
	// The server-name sentence only applies when MCP servers may be deferred;
	// an agent with static deferred tools only keeps its former description.
	if len(serverLines) > 0 {
		desc += " A query made only of a server name lists that server's deferred tools without loading them."
	}
	if len(names) > 0 {
		desc += " " + catalog
	} else if catalog != "" {
		desc += "\n" + catalog
	}
	t, err := functiontool.New(functiontool.Config{Name: toolSearchName, Description: desc},
		func(ctx adk.ToolContext, in toolSearchIn) (toolSearchOut, error) {
			r := searchAllDeferred(ctx, set, group, coll, in.Query)
			if len(r.hits) == 0 {
				if r.listOnly {
					return toolSearchOut{Note: r.note}, nil
				}
				note := "No deferred tool matches."
				if len(r.asleep) > 0 {
					note += " Not loaded yet: " + strings.Join(r.asleep, ", ") +
						" — search with a server name to see their tools."
				}
				if staticLine != "" {
					note += " " + staticLine
				}
				if r.note != "" {
					note += " " + r.note
				}
				return toolSearchOut{Note: note}, nil
			}
			note := "Loaded. Call these tools directly from now on."
			if len(r.more) > 0 {
				more := make([]string, len(r.more))
				for i, m := range r.more {
					more[i] = m.Name()
				}
				note += fmt.Sprintf(" %d more matched and were not loaded: %s.", len(more), strings.Join(more, ", "))
			}
			if r.note != "" {
				note += " " + r.note
			}
			out := toolSearchOut{Note: note}
			loaded := make([]string, 0, len(r.hits))
			for _, h := range r.hits {
				out.Loaded = append(out.Loaded, toolSearchHit{Name: h.Name(), Description: h.Description()})
				loaded = append(loaded, h.Name())
			}
			set.activate(realSessionID(ctx), loaded...)
			return out, nil
		})
	if err != nil {
		return nil
	}
	return t
}

// searchResult is what one tool_search finds.
type searchResult struct {
	hits []*deferredTool // to load
	more []*deferredTool // matched but cut by toolSearchMaxResults
	// note is appended to the result's note (already-declared servers);
	// with listOnly it is the whole note (server listings).
	note     string
	listOnly bool // the query named only servers: nothing is loaded
	// asleep lists the forced-true servers not woken yet (for the "no
	// match" note).
	asleep []string
}

// searchAllDeferred searches the static deferred tools, the group's deferred
// MCP tools and the session's deferred collection tools. A term naming a
// server wakes it when it is forced true and only listed on demand; it never
// loads anything by itself. A query made only of server names loads nothing
// and lists the named servers' deferred tools. A server name mixed with
// keywords adds 2 to the score of that server's tools that match a keyword.
// Nothing is woken on a query that names no server.
func searchAllDeferred(ctx adk.ToolContext, set *deferredSet, group *mcpDeferral, coll *collectionToolset, query string) searchResult {
	terms := searchTerms(query)
	if len(terms) == 0 {
		return searchResult{asleep: asleepServers(group)}
	}
	set.mu.Lock()
	static := set.tools
	set.mu.Unlock()
	collServers := coll.deferredServers(ctx)
	if group == nil && len(collServers) == 0 {
		hits, more := rankDeferred(static, terms, nil)
		return searchResult{hits: hits, more: more}
	}

	// Split the terms: server names, then keywords.
	serverTerms := map[string]bool{}
	var named []*deferredMCPToolset
	var namedColl []collServerState
	var keywords []string
	for _, term := range terms {
		isServer := false
		if group != nil {
			for _, m := range group.members {
				if strings.EqualFold(m.server, term) {
					isServer = true
					if !serverTerms[m.server] {
						serverTerms[m.server] = true
						named = append(named, m)
					}
				}
			}
		}
		if st, ok := collServers[term]; ok {
			isServer = true
			if !serverTerms[st.server] {
				serverTerms[st.server] = true
				namedColl = append(namedColl, st)
			}
		}
		if !isServer {
			keywords = append(keywords, term)
		}
	}

	var notes []string
	var listings []string
	if len(named) > 0 {
		group.decide(ctx)
	}
	listing := func(server string, list []*deferredTool) {
		toolNames := make([]string, len(list))
		for i, t := range list {
			toolNames[i] = t.Name()
		}
		sort.Strings(toolNames)
		if len(toolNames) == 0 {
			listings = append(listings, fmt.Sprintf("Server %s has no deferred tool listed (it may be unreachable).", server))
			return
		}
		listings = append(listings, fmt.Sprintf("Server %s has %d deferred tools: %s. Call tool_search with the exact names (or keywords) of the tools you need.",
			server, len(toolNames), strings.Join(toolNames, ", ")))
	}
	for _, m := range named {
		if !m.deferred() {
			notes = append(notes, m.server+"'s tools are already declared; call them directly.")
			continue
		}
		list := group.wake(ctx, m.server) // wakes a forced-true server
		if len(keywords) > 0 {
			continue
		}
		listing(m.server, list)
	}
	if len(namedColl) > 0 {
		collTools := coll.deferredTools(ctx)
		for _, st := range namedColl {
			if !st.deferred {
				notes = append(notes, st.server+"'s tools are already declared; call them directly.")
				continue
			}
			if len(keywords) > 0 {
				continue
			}
			var list []*deferredTool
			for _, t := range collTools {
				if t.server == st.server {
					list = append(list, t)
				}
			}
			listing(st.server, list)
		}
	}

	if len(keywords) == 0 {
		// Only server names: list, load nothing.
		return searchResult{listOnly: true, note: strings.Join(append(listings, notes...), " ")}
	}
	hits, more := rankDeferred(deferredCandidates(ctx, static, group, coll), keywords, serverTerms)
	r := searchResult{hits: hits, more: more, note: strings.Join(notes, " ")}
	if len(hits) == 0 {
		r.asleep = asleepServers(group)
	}
	return r
}

// asleepServers lists the forced-true servers tool_search has not woken.
func asleepServers(group *mcpDeferral) []string {
	if group == nil {
		return nil
	}
	var out []string
	for _, m := range group.members {
		if m.forcedTrue() && !group.isWoken(m.server) {
			out = append(out, m.server)
		}
	}
	return out
}

// deferredCandidates returns the static deferred tools, the group's deferred
// MCP tools, then the session's deferred collection tools, one per name
// (group and coll may be nil). The group's listing is already filtered of the
// names the collection provides, so a hidden duplicate is never a candidate.
func deferredCandidates(ctx adk.ReadonlyContext, static []*deferredTool, group *mcpDeferral, coll *collectionToolset) []*deferredTool {
	seen := map[string]bool{}
	out := make([]*deferredTool, 0, len(static))
	add := func(list []*deferredTool) {
		for _, t := range list {
			if !seen[t.Name()] {
				seen[t.Name()] = true
				out = append(out, t)
			}
		}
	}
	add(static)
	if group != nil {
		add(group.deferredTools(ctx))
	}
	add(coll.deferredTools(ctx))
	return out
}

func searchTerms(query string) []string {
	return strings.FieldsFunc(strings.ToLower(query), func(r rune) bool {
		return r == ' ' || r == ',' || r == '\t' || r == '\n'
	})
}

// searchDeferred ranks tools against query: an exact name wins outright;
// otherwise each query term scores 3 in the name and 1 in the description.
func searchDeferred(tools []*deferredTool, query string) []*deferredTool {
	hits, _ := rankDeferred(tools, searchTerms(query), nil)
	return hits
}

// rankDeferred ranks tools against terms: an exact name wins outright (no
// cap); otherwise each term scores 3 in the name and 1 in the description,
// and a tool that scored on a term and comes from a server named in servers
// scores 2 more. It returns at most toolSearchMaxResults tools, then the
// matches cut by that cap.
func rankDeferred(tools []*deferredTool, terms []string, servers map[string]bool) ([]*deferredTool, []*deferredTool) {
	if len(terms) == 0 {
		return nil, nil
	}
	var exact []*deferredTool
	for _, t := range tools {
		for _, term := range terms {
			if strings.ToLower(t.Name()) == term {
				exact = append(exact, t)
				break
			}
		}
	}
	if len(exact) > 0 {
		return exact, nil
	}
	type scored struct {
		t *deferredTool
		s int
	}
	var ranked []scored
	for _, t := range tools {
		name, desc := strings.ToLower(t.Name()), strings.ToLower(t.Description())
		s := 0
		for _, term := range terms {
			if strings.Contains(name, term) {
				s += 3
			} else if strings.Contains(desc, term) {
				s++
			}
		}
		if s > 0 && t.server != "" && servers[t.server] {
			s += 2
		}
		if s > 0 {
			ranked = append(ranked, scored{t, s})
		}
	}
	sort.SliceStable(ranked, func(i, j int) bool { return ranked[i].s > ranked[j].s })
	var more []*deferredTool
	if len(ranked) > toolSearchMaxResults {
		for _, r := range ranked[toolSearchMaxResults:] {
			more = append(more, r.t)
		}
		ranked = ranked[:toolSearchMaxResults]
	}
	out := make([]*deferredTool, len(ranked))
	for i, r := range ranked {
		out[i] = r.t
	}
	return out, more
}
