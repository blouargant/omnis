package agent

import (
	"sort"
	"strings"
)

// squadMCPServers returns the MCP server names declared by the agents of a
// squad — its leader, members and their nested `subagents`, transitively —
// sorted and deduplicated. Backs the environment panel's Connecteurs card.
func squadMCPServers(rs RuntimeSettings, squadName string) []string {
	byName := map[string]RuntimeAgentConfig{}
	for _, a := range rs.Agents {
		byName[strings.ToLower(a.Name)] = a
	}
	var queue []string
	for _, sq := range rs.Squads {
		if strings.EqualFold(sq.Name, squadName) {
			if sq.Leader != "" {
				queue = append(queue, sq.Leader)
			}
			queue = append(queue, sq.Members...)
		}
	}
	seenAgent := map[string]bool{}
	servers := map[string]bool{}
	for len(queue) > 0 {
		name := strings.ToLower(queue[0])
		queue = queue[1:]
		if seenAgent[name] {
			continue
		}
		seenAgent[name] = true
		a, ok := byName[name]
		if !ok {
			continue
		}
		for _, s := range a.MCPServers {
			servers[s] = true
		}
		queue = append(queue, a.SubAgents...)
	}
	out := make([]string, 0, len(servers))
	for s := range servers {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// SquadMCPServers returns the MCP servers available to a session running the
// named squad, from the generation the session is pinned to (never pins).
func (m *Manager) SquadMCPServers(sessionID, squadName string) []string {
	inst := m.Peek(sessionID)
	if inst == nil {
		return nil
	}
	return squadMCPServers(inst.Settings, squadName)
}

// ContextWindow returns the compaction window (context_length capped by
// auto_compact_window) and the reply reserve (tokens)
// the compression plugin of the named squad's root uses for a session, from
// the generation the session is pinned to (never pins). Zeros when unknown —
// compress.Limits then applies its defaults.
func (m *Manager) ContextWindow(sessionID, squadName string) (window, reserve int) {
	inst := m.Peek(sessionID)
	if inst == nil {
		return 0, 0
	}
	sq := inst.Squad(squadName)
	if sq == nil {
		sq = inst.Default()
	}
	if sq == nil {
		return 0, 0
	}
	return sq.LeaderCfg.CompactionWindow(), sq.LeaderCfg.CompressionReserve()
}

// squadRootAcceptsCollection reports whether the root agent of the named squad
// (its leader, or the single member of a leaderless squad) receives the
// collection's MCP servers. An unknown squad or root reads as accepting.
func squadRootAcceptsCollection(rs RuntimeSettings, squadName string) bool {
	root := ""
	for _, sq := range rs.Squads {
		if strings.EqualFold(sq.Name, squadName) {
			root = sq.Leader
			if root == "" && len(sq.Members) > 0 {
				root = sq.Members[0]
			}
			break
		}
	}
	if root == "" {
		return true
	}
	if cfg, ok := rs.AgentConfig(root); ok {
		return cfg.CollectionConnectors
	}
	return true
}

// SquadRootAcceptsCollection reports whether the root of the named squad, in
// the generation the session is pinned to, receives collection connectors
// (collection_connectors). Never pins; unknown ⇒ true.
func (m *Manager) SquadRootAcceptsCollection(sessionID, squadName string) bool {
	if m == nil {
		return true
	}
	inst := m.Peek(sessionID)
	if inst == nil {
		return true
	}
	return squadRootAcceptsCollection(inst.Settings, squadName)
}
