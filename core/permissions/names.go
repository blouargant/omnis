package permissions

import (
	"log"
	"strings"
	"sync"

	"google.golang.org/adk/v2/tool"
)

// PermissionNamed is implemented by a tool whose permission name differs from
// the name the model calls it by: an MCP tool is called by its bare name but
// evaluated as mcp__<server>__<tool> (Claude Code's naming), by the gate, the
// approval cache, persisted rules, hooks and clearances. Wrappers around such a
// tool must forward it.
type PermissionNamed interface {
	PermissionName() string
}

// PermissionName is the name t is checked, cached, hooked and persisted under:
// its PermissionName when it reports one, else its own name.
func PermissionName(t tool.Tool) string {
	if t == nil {
		return ""
	}
	if pn, ok := t.(PermissionNamed); ok {
		if n := pn.PermissionName(); n != "" {
			return n
		}
	}
	return t.Name()
}

// MCPToolName is the permission name of tool on an MCP server.
func MCPToolName(server, tool string) string { return "mcp__" + server + "__" + tool }

// bareRuleLogged records the rules (string, cwd, tools) already reported as bare-name rules
// matching an MCP tool, so each is logged once per process.
var bareRuleLogged sync.Map

func logBareRule(r *Rule, bare, qualified string) {
	key := r.Rule
	if r.Regex != "" {
		key = "regex:" + r.Regex
	}
	id := key + "\x00" + r.CWD + "\x00" + strings.Join(r.Tools, ",")
	if _, loaded := bareRuleLogged.LoadOrStore(id, true); loaded {
		return
	}
	log.Printf("permissions: rule %q matched MCP tool %q by its bare name; write it as %q", key, bare, qualified)
}

// bareFallbackApplies reports whether rule r, evaluated against the bare name of
// an MCP tool, is a rule written for that name (transition for rules saved
// before MCP tools were evaluated as mcp__<server>__<tool>): a regex rule, or a
// spec naming the tool itself. A class rule such as a bare "Agent" is not.
func bareFallbackApplies(r *Rule, bare string) bool {
	if r.re != nil {
		return true
	}
	sp := r.spec
	if sp == nil {
		return false
	}
	if sp.IsRegex {
		return true
	}
	switch sp.Tool {
	case "Agent":
		return !sp.Bare && strings.EqualFold(strings.TrimSpace(sp.Arg), bare)
	case "mcp":
		return false
	}
	return strings.EqualFold(sp.Tool, bare)
}
