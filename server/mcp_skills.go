package main

import (
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"

	"github.com/gin-gonic/gin"

	"github.com/blouargant/omnis/internal/identity"
	mcpcfg "github.com/blouargant/omnis/internal/mcp"
	"github.com/blouargant/omnis/internal/mcpskills"
	"github.com/blouargant/omnis/internal/paths"
	"github.com/blouargant/omnis/internal/sessions"
)

// registerMCPSkillsRoutes mounts the skills-over-MCP routes on the
// authenticated group.
func registerMCPSkillsRoutes(auth *gin.RouterGroup, d serverDeps) {
	auth.GET("/mcp/skills", handleListMCPSkills(d))
	auth.POST("/mcp/:server/skills/sync", handleSyncMCPSkills(d))
}

// handleListMCPSkills serves GET /api/mcp/skills: every configured server's
// skills, last sync and last error.
func handleListMCPSkills(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		out := []mcpskills.Status{}
		if d.MCPSkills != nil {
			out = d.MCPSkills.Status()
		}
		c.JSON(http.StatusOK, gin.H{"servers": out})
	}
}

// handleSyncMCPSkills serves POST /api/mcp/:server/skills/sync: a sync now,
// with the caller's credentials.
func handleSyncMCPSkills(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		server := c.Param("server")
		if d.MCPSkills == nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "unknown MCP server"})
			return
		}
		res, err := d.MCPSkills.SyncNow(c.Request.Context(), server, d.skillOwner(requestLogin(c)))
		switch {
		case err == nil:
			skills := res.Skills
			if skills == nil {
				skills = []string{}
			}
			c.JSON(http.StatusOK, gin.H{"skills": skills})
		case errors.Is(err, mcpskills.ErrUnknownServer):
			c.JSON(http.StatusNotFound, gin.H{"error": "unknown MCP server"})
		case errors.Is(err, mcpcfg.ErrNeedsSignIn):
			c.JSON(http.StatusConflict, gin.H{"error": "Sign in to " + server + " first"})
		case errors.Is(err, mcpcfg.ErrNeedsInput):
			c.JSON(http.StatusConflict, gin.H{"error": server + " needs an input value first"})
		case errors.Is(err, mcpcfg.ErrSkillsUnsupported):
			c.JSON(http.StatusConflict, gin.H{"error": server + " does not publish skills"})
		default:
			log.Printf("server: skills sync of %s failed: %v", server, err)
			c.JSON(http.StatusBadGateway, gin.H{"error": "Skills sync failed for " + server})
		}
	}
}

// skillOwner is the owner a request syncs as: the caller in cookie mode, the
// configured user otherwise.
func (d serverDeps) skillOwner(login string) string {
	if d.Cookie == nil {
		return sessions.UserID()
	}
	return login
}

// skillOwnerCandidates lists the owners a background sync may use, in order.
// Cookie mode: the logins holding a stored MCP OAuth token (their token dir
// mapped back through the session registry), then the other owners of
// visible sessions. Otherwise the configured user.
func (d serverDeps) skillOwnerCandidates() []string {
	if d.Cookie == nil || d.Registry == nil {
		return []string{sessions.UserID()}
	}
	bySegment := map[string]string{}
	visible := map[string]bool{}
	for _, m := range d.Registry.List() {
		snap, ok := d.Registry.Snapshot(m.ID)
		if !ok || snap.UserID == "" {
			continue
		}
		bySegment[identity.LoginSegment(snap.UserID)] = snap.UserID
		if !snap.Hidden {
			visible[snap.UserID] = true
		}
	}
	var withToken []string
	seen := map[string]bool{}
	ents, _ := os.ReadDir(filepath.Join(paths.ConfigWriteDir(), "users"))
	for _, e := range ents {
		login, ok := bySegment[e.Name()]
		if !ok || seen[login] {
			continue
		}
		if _, err := os.Stat(filepath.Join(userRoot(login), "mcp-oauth.json")); err == nil {
			withToken = append(withToken, login)
			seen[login] = true
		}
	}
	sort.Strings(withToken)
	var rest []string
	for login := range visible {
		if !seen[login] {
			rest = append(rest, login)
		}
	}
	sort.Strings(rest)
	return append(withToken, rest...)
}
