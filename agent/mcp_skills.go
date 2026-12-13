package agent

import (
	"context"
	"log"
	"slices"
	"strings"
	"sync"

	"github.com/blouargant/omnis/core/adk"
	"github.com/blouargant/omnis/core/events"
	mcpcfg "github.com/blouargant/omnis/internal/mcp"
	"github.com/blouargant/omnis/internal/mcpskills"
	"github.com/blouargant/omnis/internal/skills"
)

// agentSkillOptions is the skill toolset shape of one agent: the cache dirs
// of the HTTP MCP servers it mounts become extra skill dirs seen by it alone,
// and a local skill sharing the original name of one of those servers'
// skills is hidden for it (it gets one copy: the server's, written for the
// MCP tools it uses). keys are the agent's resolved tool groups.
func agentSkillOptions(cfg RuntimeAgentConfig, keys []string, instruction string) skills.ToolsetOptions {
	o := skills.ToolsetOptions{Instruction: instruction}
	servers, envOf, cons := mountedSkillSet(cfg, keys)
	if len(servers) == 0 {
		return o
	}
	for _, s := range servers {
		o.ExtraDirs = append(o.ExtraDirs, mcpskills.ServerDir(s))
	}
	if len(envOf) > 0 {
		o.ExtraDirsFor = func(ctx context.Context) []string {
			sid := ctxSessionID(ctx)
			chosen := map[string]string{} // connector (lower) → resolved server
			for k, con := range cons {
				if srv, _, ok := (&environmentToolset{connector: con.Name, members: envMembersOf(con)}).Resolved(sid); ok {
					chosen[k] = srv
				}
			}
			var dirs []string
			for _, s := range servers {
				if con, isEnv := envOf[strings.ToLower(s)]; isEnv && !strings.EqualFold(chosen[strings.ToLower(con)], s) {
					continue
				}
				dirs = append(dirs, mcpskills.ServerDir(s))
			}
			return dirs
		}
	}
	// Read on demand (rate-limited by the toolset): a skill synced after the
	// agent was built must hide its local copy too.
	hiders := func() map[string]string { // original name → server skill
		out := map[string]string{}
		for _, s := range servers {
			entries, err := mcpskills.Installed(s)
			if err != nil {
				continue
			}
			for _, e := range entries {
				if e.OriginalName != "" {
					if _, ok := out[e.OriginalName]; !ok {
						out[e.OriginalName] = e.LocalName
					}
				}
			}
		}
		return out
	}
	o.HideFunc = func() []string {
		var out []string
		for n := range hiders() {
			out = append(out, n)
		}
		return out
	}
	agentName := cfg.Name
	o.OnHidden = func(name string) {
		if _, done := hiddenSkillLogged.LoadOrStore(agentName+"\x00"+name, true); done {
			return
		}
		log.Printf("agent %q: local skill %q hidden by MCP server skill %q", agentName, name, hiders()[name])
	}
	return o
}

// agentSkillOptionsFor is agentSkillOptions for an agent that may hold a
// collection toolset (coll, nil ⇒ agentSkillOptions unchanged). An agent with
// the Skill group also sees, per call, the skills of its session's collection
// servers (the mcp-group requirement is waived for them): every configured
// HTTP server with skills becomes an allowed extra dir, and ExtraDirsFor adds
// the dirs of coll.Servers(session) to the agent's own (kept, no duplicate).
func agentSkillOptionsFor(cfg RuntimeAgentConfig, keys []string, instruction string, coll *collectionToolset) skills.ToolsetOptions {
	o := agentSkillOptions(cfg, keys, instruction)
	if coll == nil || !hasTool(keys, "Skill") {
		return o
	}
	cands := collectionSkillServers(cfg)
	if len(cands) == 0 {
		return o
	}
	own := append([]string(nil), o.ExtraDirs...)
	ownFor := o.ExtraDirsFor
	for _, s := range cands {
		if d := mcpskills.ServerDir(s); !slices.Contains(o.ExtraDirs, d) {
			o.ExtraDirs = append(o.ExtraDirs, d)
		}
	}
	byLower := make(map[string]string, len(cands))
	for _, s := range cands {
		byLower[strings.ToLower(s)] = s
	}
	o.ExtraDirsFor = func(ctx context.Context) []string {
		dirs := own
		if ownFor != nil {
			dirs = ownFor(ctx)
		}
		out := append([]string(nil), dirs...)
		for _, srv := range coll.Servers(ctxSessionID(ctx)) {
			s, ok := byLower[strings.ToLower(srv)]
			if !ok {
				continue
			}
			if d := mcpskills.ServerDir(s); !slices.Contains(out, d) {
				out = append(out, d)
			}
		}
		return out
	}
	return o
}

// collectionSkillServers names the HTTP servers of the merged MCP config
// whose skills a collection may bring to cfg: skills not disabled, distinct
// cache dirs, read_only ones only for a read-only agent.
func collectionSkillServers(cfg RuntimeAgentConfig) []string {
	mc, err := mcpcfg.LoadMerged()
	if err != nil {
		log.Printf("agent %q: collection MCP server skills not loaded: %v", cfg.Name, err)
		return nil
	}
	configured := mcpcfg.ConfiguredHTTPServers(mc)
	names := make([]string, 0, len(configured))
	for _, s := range configured {
		names = append(names, s.Name)
	}
	distinct := map[string]bool{}
	for _, n := range mcpskills.DistinctServers(names) {
		distinct[n] = true
	}
	var out []string
	for _, s := range configured {
		if distinct[s.Name] && (!cfg.ReadOnly || s.ReadOnly) {
			out = append(out, s.Name)
		}
	}
	return out
}

// hiddenSkillLogged remembers the (agent, local skill) pairs already logged
// as hidden by a server skill.
var hiddenSkillLogged sync.Map

// mountedSkillServers names, in the agent's mcp_servers order, the servers
// whose skills the agent sees: it has the Skill and mcp groups, the server
// is an HTTP server of its MCP config whose skills are not disabled, and —
// for a read-only agent — the server is declared read_only (the same rule
// as for mounting its tools).
func mountedSkillServers(cfg RuntimeAgentConfig, keys []string) []string {
	names, _, _ := mountedSkillSet(cfg, keys)
	return names
}

// envMembersOf is a connector's environments as resolveEnvironment takes them.
func envMembersOf(con mcpcfg.Connector) []envMember {
	out := make([]envMember, 0, len(con.Envs))
	for _, s := range con.Envs {
		m := envMember{Server: s.Name}
		if s.Environment != nil {
			m.Label, m.Default = s.Environment.Label, s.Environment.Default
		}
		out = append(out, m)
	}
	return out
}

// ctxSessionID resolves the user-facing session of a context the way
// envSessionID does for a toolset listing: the steering tag, then the
// root-session tag, then the context's own session when it has one.
func ctxSessionID(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if id := steerSessionID(ctx); id != "" {
		return id
	}
	if id := events.RootSessionFromContext(ctx); id != "" {
		return id
	}
	if rc, ok := ctx.(adk.ReadonlyContext); ok {
		return rc.SessionID()
	}
	return ""
}

// mountedSkillSet is mountedSkillServers plus the environment structure: a
// connector the agent mounts contributes all its environments' servers (those
// with skills), envOf maps each such server (lower-cased) to its connector
// name, and cons holds the mounted connectors by lower-cased name.
func mountedSkillSet(cfg RuntimeAgentConfig, keys []string) (out []string, envOf map[string]string, cons map[string]mcpcfg.Connector) {
	if !hasTool(keys, "Skill") || !hasTool(keys, "mcp") || len(cfg.MCPServers) == 0 {
		return nil, nil, nil
	}
	var mc *mcpcfg.Config
	var err error
	if cfg.MCPConfigPath != "" {
		mc, err = mcpcfg.Load(cfg.MCPConfigPath)
	} else {
		mc, err = mcpcfg.LoadMerged()
	}
	if err != nil {
		log.Printf("agent %q: MCP server skills not loaded: %v", cfg.Name, err)
		return nil, nil, nil
	}
	configured := mcpcfg.ConfiguredHTTPServers(mc)
	names := make([]string, 0, len(configured))
	for _, s := range configured {
		names = append(names, s.Name)
	}
	// Servers sharing a cache dir: only the first (sorted) has skills.
	distinct := map[string]bool{}
	for _, n := range mcpskills.DistinctServers(names) {
		distinct[n] = true
	}
	byName := map[string]mcpcfg.Server{}
	for _, s := range configured {
		if distinct[s.Name] {
			byName[strings.ToLower(s.Name)] = s
		}
	}
	allCons := mcpcfg.Connectors(mc)
	envOf, cons = map[string]string{}, map[string]mcpcfg.Connector{}
	seen := map[string]bool{}
	add := func(s mcpcfg.Server) {
		if seen[s.Name] || (cfg.ReadOnly && !s.ReadOnly) {
			return
		}
		seen[s.Name] = true
		out = append(out, s.Name)
	}
	for _, want := range cfg.MCPServers {
		key := strings.ToLower(strings.TrimSpace(want))
		if con, ok := allCons[key]; ok {
			// A connector: every environment's skills are cached, the
			// session's environment picks which are seen.
			cons[key] = con
			for _, e := range con.Envs {
				if s, ok := byName[strings.ToLower(e.Name)]; ok {
					envOf[strings.ToLower(s.Name)] = con.Name
					add(s)
				}
			}
			continue
		}
		if s, ok := byName[key]; ok {
			add(s)
		}
	}
	return out, envOf, cons
}
