package agent

import (
	"context"
	"log"
	"strings"

	"google.golang.org/adk/v2/tool"

	mcpcfg "github.com/blouargant/omnis/internal/mcp"
	"github.com/blouargant/omnis/internal/skills"
)

// buildLeaderToolsets resolves the leader's effective skills and MCP
// toolsets, applying per-agent overrides on top of the global
// runtime defaults. It returns the individual toolsets (so they can be
// passed to sub-agent wiring), the aggregated slice destined for the
// leader's `Toolsets` field, and the MCP pool handles that the calling
// Instance must release on Close.
func buildLeaderToolsets(
	ctx context.Context,
	runtime RuntimeSettings,
	leaderCfg RuntimeAgentConfig,
	pool *mcpcfg.Pool,
) (skillTS tool.Toolset, mcpToolsets, allToolsets []tool.Toolset, mcpHandles []*mcpcfg.Handle) {
	// Explicit per-agent MCP config path is read verbatim; the default resolves
	// through the layered deep-merge (LoadMerged) so a per-user overlay evolves
	// with package-shipped servers instead of shadowing them.
	loadLeaderMCP := func() (*mcpcfg.Config, error) {
		if leaderCfg.MCPConfigPath != "" {
			return mcpcfg.Load(leaderCfg.MCPConfigPath)
		}
		return mcpcfg.LoadMerged()
	}

	leaderKeys := leaderCfg.Tools
	if leaderKeys == nil {
		leaderKeys = defaultToolKeys(leaderCfg.Name)
	}
	if ts, err := skills.ToolsetFor(ctx, leaderCfg.Skills, agentSkillOptions(leaderCfg, leaderKeys, promptTextFor(runtime, "skills.rules", leaderCfg.Name, skills.DefaultInstruction))); err == nil {
		skillTS = ts
		allToolsets = append(allToolsets, ts)
	}
	if mc, err := loadLeaderMCP(); err == nil && pool != nil {
		if _, hs, err := pool.AcquireAll(mc); err == nil {
			mcpHandles = append(mcpHandles, hs...)
			// Per-agent whitelist (explicit opt-in): the leader sees only
			// the MCP servers it explicitly enables. An empty/unset
			// MCPServers list means no servers are attached.
			selected := filterMCPHandles(hs, leaderCfg.MCPServers)
			for _, h := range selected {
				mcpToolsets = append(mcpToolsets, h.Toolset)
				allToolsets = append(allToolsets, h.Toolset)
			}
		}
	}
	return
}

// filterMCPHandles returns the subset of handles whose Name appears in the
// allow list (case-insensitive, whitespace-trimmed). An empty/nil allow list
// returns no handles — explicit opt-in is required.
func filterMCPHandles(handles []*mcpcfg.Handle, allow []string) []*mcpcfg.Handle {
	if len(handles) == 0 || len(allow) == 0 {
		return nil
	}
	set := make(map[string]struct{}, len(allow))
	for _, n := range allow {
		n = strings.ToLower(strings.TrimSpace(n))
		if n != "" {
			set[n] = struct{}{}
		}
	}
	if len(set) == 0 {
		return nil
	}
	out := make([]*mcpcfg.Handle, 0, len(handles))
	for _, h := range handles {
		if _, ok := set[strings.ToLower(strings.TrimSpace(h.Name))]; ok {
			out = append(out, h)
		}
	}
	return out
}

// mountConnectors returns, for each handle whose name is in allow (in handle
// order, matched like filterMCPHandles), either its own mount or — when the
// handle is the parent of a connector with at least two environments among
// handles (mcpcfg.ConnectorsOf: the environment each handle carries) — one
// environment toolset over the connector's environments. An environment named
// directly mounts alone, like any server — unless its connector is named too,
// in which case it is skipped (logged) so no tool is declared twice. A read-only agent keeps only
// read_only servers (a connector's environments share its read_only); each
// server it skips is logged for agent.
func mountConnectors(agent string, handles []*mcpcfg.Handle, allow []string, readOnly bool) []mcpMount {
	selected := filterMCPHandles(handles, allow)
	if len(selected) == 0 {
		return nil
	}
	cons := mcpcfg.ConnectorsOf(handles)
	var byName map[string]*mcpcfg.Handle
	if len(cons) > 0 {
		byName = make(map[string]*mcpcfg.Handle, len(handles))
		for _, h := range handles {
			byName[strings.ToLower(strings.TrimSpace(h.Name))] = h
		}
	}
	// An environment named directly alongside its connector is already
	// reachable through the connector's toolset: mounting it too would declare
	// the same tool names twice.
	covered := map[string]string{}
	for _, h := range selected {
		if con, ok := cons[strings.ToLower(strings.TrimSpace(h.Name))]; ok {
			for _, e := range con.Envs[1:] {
				covered[strings.ToLower(e.Name)] = con.Name
			}
		}
	}
	out := make([]mcpMount, 0, len(selected))
	for _, h := range selected {
		if con, ok := covered[strings.ToLower(strings.TrimSpace(h.Name))]; ok {
			log.Printf("agent %q: MCP server %q is an environment of connector %q, also listed; mounted through the connector only", agent, h.Name, con)
			continue
		}
		if readOnly && !h.ReadOnly {
			log.Printf("agent %q is read_only: MCP server %q is not mounted (declare \"read_only\": true on it in mcp_config.json if its tools change nothing)", agent, h.Name)
			continue
		}
		if con, ok := cons[strings.ToLower(strings.TrimSpace(h.Name))]; ok {
			if m, ok := newEnvironmentMount(con, byName, readOnly); ok {
				out = append(out, m)
			}
			continue
		}
		out = append(out, handleMount(h))
	}
	return out
}
