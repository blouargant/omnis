package agent

import (
	"fmt"
	"path"
	"sort"
	"strings"
	"sync"

	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
	"google.golang.org/adk/v2/tool/toolutils"
	"google.golang.org/genai"

	"github.com/blouargant/omnis/core/adk"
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
	active map[string]map[string]bool // session id → tool name → active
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

// ProcessRequest always registers the tool for dispatch (so a call by name
// works and activates it), but adds its declaration only when active. It
// registers THIS wrapper, whose Run activates before delegating.
func (t *deferredTool) ProcessRequest(ctx adk.ToolContext, req *model.LLMRequest) error {
	if t.set.isActive(ctx.SessionID(), t.Name()) {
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
	t.set.activate(ctx.SessionID(), t.Name())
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
	if ts := newToolSearchTool(set, group); ts != nil {
		out = append(out, ts)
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

func newToolSearchTool(set *deferredSet, group *mcpDeferral) tool.Tool {
	names := make([]string, len(set.tools))
	for i, t := range set.tools {
		names[i] = t.Name()
	}
	var serverLines []string
	if group != nil {
		for _, m := range group.members {
			if m.forcedTrue() || (m.forced == nil && group.budget > 0) {
				serverLines = append(serverLines, m.server+": MCP tools, search by keyword or by server name.")
			}
		}
	}
	catalog := ""
	if len(names) > 0 {
		catalog = "Deferred tools: " + strings.Join(names, ", ") + "."
	}
	for _, l := range serverLines {
		if catalog != "" {
			catalog += "\n"
		}
		catalog += l
	}
	desc := "Loads tools that are not declared by default to keep requests small. " +
		"Search by keywords or exact names; the matching tools become available for the rest of the session and you call them directly afterwards."
	if len(names) > 0 {
		desc += " " + catalog
	} else if catalog != "" {
		desc += "\n" + catalog
	}
	t, err := functiontool.New(functiontool.Config{Name: toolSearchName, Description: desc},
		func(ctx adk.ToolContext, in toolSearchIn) (toolSearchOut, error) {
			hits := searchAllDeferred(ctx, set, group, in.Query)
			if len(hits) == 0 {
				return toolSearchOut{Note: "No deferred tool matches. " + catalog}, nil
			}
			out := toolSearchOut{Note: "Loaded. Call these tools directly from now on."}
			loaded := make([]string, 0, len(hits))
			for _, h := range hits {
				out.Loaded = append(out.Loaded, toolSearchHit{Name: h.Name(), Description: h.Description()})
				loaded = append(loaded, h.Name())
			}
			set.activate(ctx.SessionID(), loaded...)
			return out, nil
		})
	if err != nil {
		return nil
	}
	return t
}

// searchAllDeferred searches the static deferred tools and the group's
// deferred MCP tools. A term naming a server boosts that server's tools and,
// for a server only listed on demand (forced true), wakes it first. When
// nothing matches and some such servers are still asleep, they are all woken
// and the search runs once more.
func searchAllDeferred(ctx adk.ToolContext, set *deferredSet, group *mcpDeferral, query string) []*deferredTool {
	terms := searchTerms(query)
	if len(terms) == 0 {
		return nil
	}
	set.mu.Lock()
	static := set.tools
	set.mu.Unlock()
	if group == nil {
		return rankDeferred(static, terms, nil)
	}
	serverTerms := map[string]bool{}
	for _, m := range group.members {
		for _, term := range terms {
			if strings.EqualFold(m.server, term) {
				serverTerms[m.server] = true
				if m.forcedTrue() {
					group.wake(ctx, m.server)
				}
			}
		}
	}
	hits := rankDeferred(deferredCandidates(ctx, static, group), terms, serverTerms)
	if len(hits) > 0 {
		return hits
	}
	asleep := false
	for _, m := range group.members {
		if m.forcedTrue() && !group.isWoken(m.server) {
			group.wake(ctx, m.server)
			asleep = true
		}
	}
	if !asleep {
		return nil
	}
	return rankDeferred(deferredCandidates(ctx, static, group), terms, serverTerms)
}

// deferredCandidates returns the static deferred tools then the group's
// deferred MCP tools, one per name.
func deferredCandidates(ctx adk.ReadonlyContext, static []*deferredTool, group *mcpDeferral) []*deferredTool {
	seen := map[string]bool{}
	out := make([]*deferredTool, 0, len(static))
	for _, t := range static {
		seen[t.Name()] = true
		out = append(out, t)
	}
	for _, t := range group.deferredTools(ctx) {
		if !seen[t.Name()] {
			seen[t.Name()] = true
			out = append(out, t)
		}
	}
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
	return rankDeferred(tools, searchTerms(query), nil)
}

// rankDeferred ranks tools against terms: an exact name wins outright;
// otherwise each term scores 3 in the name and 1 in the description, and a
// tool of a server named in servers scores 2 more.
func rankDeferred(tools []*deferredTool, terms []string, servers map[string]bool) []*deferredTool {
	if len(terms) == 0 {
		return nil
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
		return exact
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
		if t.server != "" && servers[t.server] {
			s += 2
		}
		if s > 0 {
			ranked = append(ranked, scored{t, s})
		}
	}
	sort.SliceStable(ranked, func(i, j int) bool { return ranked[i].s > ranked[j].s })
	if len(ranked) > toolSearchMaxResults {
		ranked = ranked[:toolSearchMaxResults]
	}
	out := make([]*deferredTool, len(ranked))
	for i, r := range ranked {
		out[i] = r.t
	}
	return out
}
