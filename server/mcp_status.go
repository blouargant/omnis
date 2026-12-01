package main

import (
	"net/http"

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
		if d.Manager == nil {
			c.JSON(http.StatusOK, gin.H{"servers": []mcpServerView{}})
			return
		}
		names := d.Manager.SquadMCPServers(id, meta.Squad)
		var status map[string]mcpcfg.ServerStatus
		var oauthState func(string) string
		if infra := d.Manager.Infra(); infra != nil && infra.MCPPool != nil {
			pool := infra.MCPPool
			status = pool.Status()
			owner := d.ownerRootLogin(meta.UserID)
			oauthState = func(name string) string { return pool.OAuthState(name, owner) }
		}
		c.JSON(http.StatusOK, gin.H{"servers": mcpStatusView(names, status, oauthState)})
	}
}
