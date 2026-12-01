package agent

import (
	"log"
	"strings"
	"sync"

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
	servers := mountedSkillServers(cfg, keys)
	if len(servers) == 0 {
		return o
	}
	for _, s := range servers {
		o.ExtraDirs = append(o.ExtraDirs, mcpskills.ServerDir(s))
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

// hiddenSkillLogged remembers the (agent, local skill) pairs already logged
// as hidden by a server skill.
var hiddenSkillLogged sync.Map

// mountedSkillServers names, in the agent's mcp_servers order, the servers
// whose skills the agent sees: it has the Skill and mcp groups, the server
// is an HTTP server of its MCP config whose skills are not disabled, and —
// for a read-only agent — the server is declared read_only (the same rule
// as for mounting its tools).
func mountedSkillServers(cfg RuntimeAgentConfig, keys []string) []string {
	if !hasTool(keys, "Skill") || !hasTool(keys, "mcp") || len(cfg.MCPServers) == 0 {
		return nil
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
		return nil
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
	var out []string
	seen := map[string]bool{}
	for _, want := range cfg.MCPServers {
		s, ok := byName[strings.ToLower(strings.TrimSpace(want))]
		if !ok || seen[s.Name] || (cfg.ReadOnly && !s.ReadOnly) {
			continue
		}
		seen[s.Name] = true
		out = append(out, s.Name)
	}
	return out
}
