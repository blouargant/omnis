package main

import (
	"log"
	"net/http"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"

	mcpcfg "github.com/blouargant/omnis/internal/mcp"
)

type mcpServerView struct {
	Name  string `json:"name"`
	State string `json:"state"`
	Error string `json:"error,omitempty"`
	// Auth is "oauth" for a per-user OAuth server; OAuthState is then the
	// session owner's state ("connected" / "needs_auth").
	Auth       string `json:"auth,omitempty"`
	OAuthState string `json:"oauth_state,omitempty"`
	// From is "collection" for a server the session's collection adds.
	From string `json:"from,omitempty"`
	// Type is the transport ("http" / "stdio") from mcp_config.json.
	Type string `json:"type,omitempty"`
}

// setMCPViewTypes fills each view's transport from the merged config.
func setMCPViewTypes(views []mcpServerView, cfg *mcpcfg.Config) {
	if cfg == nil {
		return
	}
	for i := range views {
		if s, ok := cfg.Servers[views[i].Name]; ok {
			views[i].Type = s.TransportKind()
		}
	}
}

// mcpStatusView joins a squad's MCP server names with the pool's connection
// states; a server the pool has no state for is "idle" (never connected).
// oauthState (nil-safe) reports an OAuth server's state for the session's
// owner, "" for any other server.
func mcpStatusView(names []string, status map[string]mcpcfg.ServerStatus, oauthState func(name string) string) []mcpServerView {
	out := make([]mcpServerView, 0, len(names))
	for _, n := range names {
		v := mcpServerView{Name: n, State: mcpcfg.StateIdle}
		if st, ok := status[n]; ok {
			v.State, v.Error = st.State, st.Err
		}
		if oauthState != nil {
			if s := oauthState(n); s != "" {
				v.Auth, v.OAuthState = "oauth", s
			}
		}
		out = append(out, v)
	}
	return out
}

// handleSessionMCP serves GET /api/sessions/:id/mcp — the MCP servers of the
// squad the session is currently on, with the shared pool's connection state.
// Read-only: it never starts a server.
func handleSessionMCP(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.Param("id")
		meta, ok := d.Registry.Get(id)
		if !ok {
			c.JSON(http.StatusNotFound, gin.H{"error": "session not found"})
			return
		}
		var names []string
		var status map[string]mcpcfg.ServerStatus
		var oauthState func(string) string
		if d.Manager == nil {
			// No agents to read the squad from: every connector is reported.
		} else {
			names = d.Manager.SquadMCPServers(id, meta.Squad)
			if infra := d.Manager.Infra(); infra != nil && infra.MCPPool != nil {
				pool := infra.MCPPool
				status = pool.Status()
				owner := d.ownerRootLogin(meta.UserID)
				oauthState = func(name string) string { return pool.OAuthState(name, owner) }
			}
		}
		if names == nil {
			names = []string{}
		}
		views := mcpStatusView(names, status, oauthState)
		// Servers the session's collection adds (never on the router squad,
		// nor when the squad's root opts out with collection_connectors:false).
		router := d.Manager.RouterSquad()
		if (router == "" || !strings.EqualFold(meta.Squad, router)) && d.Manager.SquadRootAcceptsCollection(id, meta.Squad) {
			have := map[string]bool{}
			for _, n := range names {
				have[strings.ToLower(n)] = true
			}
			var extra []string
			cfg, _ := mcpcfg.LoadMerged()
			for _, n := range collectionServerList(d.Registry, func(owner string) string { return userRoot(d.ownerRootLogin(owner)) }, id) {
				if cfg == nil || have[n] {
					continue
				}
				for k := range cfg.Servers {
					if strings.EqualFold(k, n) {
						have[n] = true
						extra = append(extra, k)
						break
					}
				}
			}
			cv := mcpStatusView(extra, status, oauthState)
			for i := range cv {
				cv[i].From = "collection"
			}
			views = append(views, cv...)
		}
		if cfg, err := mcpcfg.LoadMerged(); err == nil {
			setMCPViewTypes(views, cfg)
		}
		if d.Manager == nil {
			c.JSON(http.StatusOK, gin.H{"servers": views, "environments": sessionMCPEnvironments(id, nil)})
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"servers": views,
			// Per connector the squad mounts: the environment this session
			// resolves to ({server, label}), or null for none.
			"environments": sessionMCPEnvironments(id, names),
		})
	}
}

// handleMCPStatus serves GET /api/mcp/status — every MCP server of the merged
// mcp_config.json (sorted by name), with the shared pool's connection state and
// the caller's OAuth state. Process-wide and read-only: it never starts a server,
// so a server never connected reads "idle".
func handleMCPStatus(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		cfg, err := mcpcfg.LoadMerged()
		if err != nil {
			log.Printf("mcp status: load mcp_config.json: %v", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "cannot read the MCP server configuration"})
			return
		}
		names := make([]string, 0, len(cfg.Servers))
		for n := range cfg.Servers {
			names = append(names, n)
		}
		sort.Strings(names)
		var status map[string]mcpcfg.ServerStatus
		var oauthState func(string) string
		if d.MCPPool != nil {
			pool := d.MCPPool
			status = pool.Status()
			owner := requestLogin(c)
			oauthState = func(name string) string { return pool.OAuthState(name, owner) }
		}
		c.JSON(http.StatusOK, gin.H{"servers": mcpStatusView(names, status, oauthState)})
	}
}
