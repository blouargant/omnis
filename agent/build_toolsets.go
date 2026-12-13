package agent

import (
	"context"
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
// name is a connector of mc with at least two environments — one environment
// toolset over the connector's environments. An environment named directly
// mounts alone, like any server. A read-only agent keeps only read_only
// servers (for a connector, its read_only environments: all or none). A nil
// mc has no connectors, so every handle mounts as before.
func mountConnectors(handles []*mcpcfg.Handle, mc *mcpcfg.Config, allow []string, readOnly bool) []mcpMount {
	selected := filterMCPHandles(handles, allow)
	if len(selected) == 0 {
		return nil
	}
	cons := mcpcfg.Connectors(mc)
	var byName map[string]*mcpcfg.Handle
	if len(cons) > 0 {
		byName = make(map[string]*mcpcfg.Handle, len(handles))
		for _, h := range handles {
			byName[strings.ToLower(strings.TrimSpace(h.Name))] = h
		}
	}
	out := make([]mcpMount, 0, len(selected))
	for _, h := range selected {
		if con, ok := cons[strings.ToLower(strings.TrimSpace(h.Name))]; ok {
			if m, ok := newEnvironmentMount(con, byName, readOnly); ok {
				out = append(out, m)
			}
			continue
		}
		if readOnly && !h.ReadOnly {
			continue
		}
		out = append(out, handleMount(h))
	}
	return out
}
