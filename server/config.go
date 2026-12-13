package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/gin-gonic/gin"

	"github.com/blouargant/omnis/agent"
	"github.com/blouargant/omnis/core/permissions"
	"github.com/blouargant/omnis/internal/configedit"
	"github.com/blouargant/omnis/internal/paths"
)

// ServerConfig holds the server-specific settings loaded from config/server.yaml.
// Fields mirror the OMNIS_SERVER_* environment variables; env vars take precedence.
type ServerConfig struct {
	// Addr is the full listen address, e.g. ":8080" or "localhost:9000".
	// Ignored when Port is set and Addr is empty.
	Addr string `yaml:"addr,omitempty" json:"addr,omitempty"`
	// Port is a convenience shorthand when only the port differs from the default.
	// Used only when Addr is empty; resolves to ":<port>".
	Port int `yaml:"port,omitempty" json:"port,omitempty"`
	// Token is the Bearer token required on every /api/* call.
	// Leave empty to run without authentication.
	Token string `yaml:"token,omitempty" json:"token,omitempty"`
	// UserID is the login this server instance serves. A multi-user deployment
	// runs one omnis-server per user (docs/multi-user-containers.md) and sets
	// it to that user's login; empty keeps the single-user default ("web-user").
	// Overridden by OMNIS_USER_ID.
	UserID string `yaml:"user_id,omitempty" json:"user_id,omitempty"`
	// IdentityHeader names the request header the SSO gateway fills with the
	// authenticated login (e.g. "X-Forwarded-User"). When set, every /api/*
	// request must carry it with exactly UserID's value: 401 when missing, 403
	// on a mismatch. Requires UserID — the default would match any misrouted
	// request. Overridden by OMNIS_IDENTITY_HEADER.
	IdentityHeader string `yaml:"identity_header,omitempty" json:"identity_header,omitempty"`
	// IdentityMode selects how requests are identified. "" = single-user /
	// milestone-1 behaviour; "cookie" = a SHARED server identifying each
	// request by a platform session cookie validated with AuthValidateCmd.
	// See docs/superpowers/specs/2026-09-26-shared-cookie-identity-design.md.
	// Overridden by OMNIS_IDENTITY_MODE.
	IdentityMode    string `yaml:"identity_mode,omitempty" json:"identity_mode,omitempty"`
	AuthCookies     string `yaml:"auth_cookies,omitempty" json:"auth_cookies,omitempty"`           // OMNIS_AUTH_COOKIES (comma list)
	AuthValidateCmd string `yaml:"auth_validate_cmd,omitempty" json:"auth_validate_cmd,omitempty"` // OMNIS_AUTH_VALIDATE_CMD
	AuthTokenEnv    string `yaml:"auth_token_env,omitempty" json:"auth_token_env,omitempty"`       // OMNIS_AUTH_TOKEN_ENV
	AuthLoginField  string `yaml:"auth_login_field,omitempty" json:"auth_login_field,omitempty"`   // OMNIS_AUTH_LOGIN_FIELD
	AuthRolesField  string `yaml:"auth_roles_field,omitempty" json:"auth_roles_field,omitempty"`   // OMNIS_AUTH_ROLES_FIELD
	AuthAdminRoles  string `yaml:"auth_admin_roles,omitempty" json:"auth_admin_roles,omitempty"`   // OMNIS_AUTH_ADMIN_ROLES (comma list)
	AuthLoginURL    string `yaml:"auth_login_url,omitempty" json:"auth_login_url,omitempty"`       // OMNIS_AUTH_LOGIN_URL
	AuthCacheTTL    string `yaml:"auth_cache_ttl,omitempty" json:"auth_cache_ttl,omitempty"`       // OMNIS_AUTH_CACHE_TTL (Go duration)
	// A2AEnabled controls whether the A2A protocol server starts alongside the web server.
	A2AEnabled bool `yaml:"a2a_enabled,omitempty" json:"a2a_enabled,omitempty"`
	// A2APort is the port the A2A server listens on (default 8081).
	A2APort int `yaml:"a2a_port,omitempty" json:"a2a_port,omitempty"`
	// PortAutoIncrement, when true, automatically tries the next port when the
	// configured port is already in use (up to 100 attempts). Applies to both
	// the web server port and the A2A port. Ignored when OMNIS_SERVER_ADDR is set.
	PortAutoIncrement bool `yaml:"port_auto_increment,omitempty" json:"port_auto_increment,omitempty"`
	// OpenBrowser, when true, opens the web UI in the default browser after the
	// server starts. Silently skipped when no graphical environment is detected.
	OpenBrowser bool `yaml:"open_browser,omitempty" json:"open_browser,omitempty"`
	// WebDir is the directory containing the static web UI files.
	// Overridden by OMNIS_WEB_DIR. Defaults to "web" (relative to CWD).
	WebDir string `yaml:"web_dir,omitempty" json:"web_dir,omitempty"`
	// BasePath is an optional URL path prefix under which the web UI and all
	// API routes are served, e.g. "/my-company/myself". A leading slash is
	// added automatically if omitted; a trailing slash is trimmed.
	// Leave empty to serve from the root (default).
	BasePath string `yaml:"base_path,omitempty" json:"base_path,omitempty"`
	// PublicURL is the externally reachable origin (plus base path) of this
	// server, used to build OAuth redirect URIs, e.g. "https://omnis.example".
	// A trailing slash is trimmed. Overridden by OMNIS_PUBLIC_URL.
	PublicURL string `yaml:"public_url,omitempty" json:"public_url,omitempty"`
	// AppsOrigin is the second origin MCP Apps views run on (proxy mode), e.g.
	// "https://apps.example.com" or "http://127.0.0.1:8091". The same HTTP
	// server answers it, serving only the sandbox proxy page there. Empty ⇒
	// sealed mode (opaque iframes). Needs PublicURL (omnis's own origin). In
	// cookie mode it must be another site. Overridden by OMNIS_APPS_ORIGIN.
	AppsOrigin string `yaml:"apps_origin,omitempty" json:"apps_origin,omitempty"`
	// AppsAddr adds a second listen address for the apps origin (a port-only
	// setup, e.g. ":8091"). Empty ⇒ the apps origin reaches the main listener.
	AppsAddr string `yaml:"apps_addr,omitempty" json:"apps_addr,omitempty"`
	// UpdateCheck controls the background self-update poller that checks GitHub
	// for a newer stable release. Tri-state: absent (nil) leaves it enabled
	// (the default), false disables it, true forces it on. Always off for "dev"
	// builds. Overridden by OMNIS_UPDATE_CHECK when that env var is set.
	UpdateCheck *bool `yaml:"update_check,omitempty" json:"update_check,omitempty"`
}

// agentSourceLayer returns the config-chain layer ("local", "user", or "system")
// where the named agent's definition file (agent.json) was found. Delegates to
// paths.AgentSourceLayer.
func agentSourceLayer(name string) string {
	return paths.AgentSourceLayer(name)
}

// loadServerConfig reads config/server.yaml from the config search chain.
// Missing file or parse errors are non-fatal — defaults apply.
func loadServerConfig() ServerConfig {
	p := paths.FindConfig("server.yaml")
	if p == "" {
		return ServerConfig{}
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return ServerConfig{}
	}
	var cfg ServerConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		log.Printf("server: warning: failed to parse server.yaml: %v", err)
		return ServerConfig{}
	}
	return cfg
}

// configFiles holds the absolute filesystem paths of the JSON files that are
// editable from the web UI. Paths are resolved once at server startup from the
// same precedence used by agent.NewAgent and never come from the HTTP client.
type configFiles struct {
	Agent       string // config/agents.json
	Models      string // config/models.json
	Permissions string // config/permissions.json
	MCP         string // config/mcp_config.json
	A2A         string // config/a2a_config.json
	Hooks       string // config/hooks.json
}

// path returns the **read** path for a whitelisted name. Resolved at
// every call so that after a write lands a new override under
// $OMNIS_HOME/config, subsequent GETs see the highest-precedence layer.
// The boolean is false for any other name.
func (c configFiles) path(name string) (string, bool) {
	filename, ok := configFileNames[name]
	if !ok {
		return "", false
	}
	// Honour any explicit operator-supplied path (CLI flag / env var)
	// stored in the struct fields, but only when the file actually
	// exists at that location — otherwise fall back to the 3-layer
	// search so writes can fork into $OMNIS_HOME on first edit.
	switch name {
	case "agent":
		if c.Agent != "" {
			if st, err := os.Stat(c.Agent); err == nil && !st.IsDir() {
				return c.Agent, true
			}
		}
	case "models":
		if c.Models != "" {
			if st, err := os.Stat(c.Models); err == nil && !st.IsDir() {
				return c.Models, true
			}
		}
	case "permissions":
		if c.Permissions != "" {
			if st, err := os.Stat(c.Permissions); err == nil && !st.IsDir() {
				return c.Permissions, true
			}
		}
	case "mcp":
		if c.MCP != "" {
			if st, err := os.Stat(c.MCP); err == nil && !st.IsDir() {
				return c.MCP, true
			}
		}
	case "a2a":
		if c.A2A != "" {
			if st, err := os.Stat(c.A2A); err == nil && !st.IsDir() {
				return c.A2A, true
			}
		}
	case "hooks":
		if c.Hooks != "" {
			if st, err := os.Stat(c.Hooks); err == nil && !st.IsDir() {
				return c.Hooks, true
			}
		}
	}
	return paths.FindConfig(filename), true
}

// writePath returns the **write** target for a whitelisted name without
// considering layer promotion — used by callers that don't have the parsed
// content available. The layer is the source layer of the current file
// (forks /etc/omnis → $OMNIS_HOME). For content-aware promotion (agents.json
// referencing local-only skills/agents), use writePathFor.
func (c configFiles) writePath(name string) (string, bool) {
	return c.writePathFor(name, nil)
}

// writePathFor returns the **write** target for a whitelisted name with
// content-aware layer selection. When name=="agent", the body is parsed and
// any reference to a local-only agent or skill promotes the write into the
// local layer. For other whitelisted names, the source layer of the file is
// preserved (system → user fork).
func (c configFiles) writePathFor(name string, body []byte) (string, bool) {
	filename, ok := configFileNames[name]
	if !ok {
		return "", false
	}
	readPath, _ := c.path(name)
	var layer string
	if name == "agent" {
		layer = resolveAgentsConfigLayer(readPath, body)
	} else {
		layer = resolveSourceLayer(readPath)
	}
	return filepath.Join(paths.WriteDirForLayer(layer), filename), true
}

// configFileNames maps the editor's whitelisted short names to the underlying
// JSON filenames. Used by both path() and writePath(). Aliases the canonical map
// in internal/configedit so the server and the in-process settings tools agree
// on the whitelist.
var configFileNames = configedit.ConfigFileNames

// resolveConfigFiles determines the absolute paths of the JSON files that
// the web UI may edit. agent.ResolveRuntimeSettings provides the same
// precedence used by agent.NewAgent (defaults → JSON → ENV → Options) so
// the editor always targets the file actually loaded by the running agent.
func resolveConfigFiles(opts agent.Options) configFiles {
	// Every field is cached only when it is an explicit operator override
	// (CLI flag, env var, or per-file path in agents.json) — detected by
	// comparing the resolved path against the startup FindConfig default.
	// When empty, path() falls through to paths.FindConfig at request time
	// so a fork into $OMNIS_HOME on first Save (e.g. when ~/.omnis/models.json
	// did not exist at startup) becomes visible without restart.
	findConfigAgent := paths.FindConfig("agents.json")
	findConfigModels := paths.FindConfig("models.json")
	findConfigPermissions := paths.FindConfig("permissions.json")
	findConfigMCP := paths.FindConfig("mcp_config.json")
	findConfigHooks := paths.FindConfig("hooks.json")

	out := configFiles{}
	if v := strings.TrimSpace(opts.ConfigPath); v != "" && v != findConfigAgent {
		out.Agent = v
	}
	if v := strings.TrimSpace(opts.PermissionsConfigPath); v != "" && v != findConfigPermissions {
		out.Permissions = v
	}
	settings, err := agent.ResolveRuntimeSettings(opts)
	if err == nil {
		if v := strings.TrimSpace(settings.ConfigPath); v != "" && v != findConfigAgent {
			out.Agent = v
		}
		if v := strings.TrimSpace(settings.ModelsConfigPath); v != "" && v != findConfigModels {
			out.Models = v
		}
		if v := strings.TrimSpace(settings.PermissionsConfigPath); v != "" && v != findConfigPermissions {
			out.Permissions = v
		}
		if v := strings.TrimSpace(settings.MCPConfigPath); v != "" && v != findConfigMCP {
			out.MCP = v
		}
		if v := strings.TrimSpace(settings.HooksConfigPath); v != "" && v != findConfigHooks {
			out.Hooks = v
		}
	}
	for _, p := range []*string{&out.Agent, &out.Models, &out.Permissions, &out.MCP, &out.A2A, &out.Hooks} {
		if *p == "" {
			continue
		}
		if abs, err := filepath.Abs(*p); err == nil {
			*p = abs
		}
	}
	return out
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// configFileInfo is the JSON shape returned by /api/config/files.
// Path is intentionally not exposed to the browser: clients reference
// files by their whitelisted name (agent / permissions / mcp).
type configFileInfo struct {
	Name   string    `json:"name"`
	Path   string    `json:"-"`
	Size   int64     `json:"size"`
	MTime  time.Time `json:"mtime"`
	Exists bool      `json:"exists"`
}

// configFilePayload is the JSON shape for read/write of a single file.
// Path is server-internal (see configFileInfo).
type configFilePayload struct {
	Name    string    `json:"name"`
	Path    string    `json:"-"`
	Content string    `json:"content"`
	MTime   time.Time `json:"mtime"`
}

// effectiveMtimePath returns the path that should be used for mtime checks
// and reporting. After the first UI save (fork-on-first-edit), the write
// target under $OMNIS_HOME is authoritative; before the fork, the read source
// is used — ensuring GET and PUT see the same file and stay in sync.
func effectiveMtimePath(readPath, writePath string) string {
	if _, err := os.Stat(writePath); err == nil {
		return writePath
	}
	return readPath
}

// checkMtime verifies the on-disk mtime of path matches want. When want
// is nil it is a no-op. Returns (0, nil) when the caller may proceed,
// otherwise the HTTP status + JSON body to return.
func checkMtime(path string, want *time.Time) (int, gin.H) {
	if want == nil {
		return 0, nil
	}
	st, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			// A zero want means the file didn't exist when the UI loaded it.
			// If it still doesn't exist, this is a valid first write.
			if want.IsZero() {
				return 0, nil
			}
			return http.StatusConflict, gin.H{
				"error": "file no longer exists on disk",
			}
		}
		return http.StatusInternalServerError, gin.H{"error": err.Error()}
	}
	if !st.ModTime().Equal(*want) {
		return http.StatusConflict, gin.H{
			"error": "file changed on disk since it was loaded",
			"mtime": st.ModTime(),
		}
	}
	return 0, nil
}

// configWriteRequest is the request body for PUT /api/config/file/:name.
type configWriteRequest struct {
	Content string `json:"content"`
	// MTime, when set, must match the on-disk mtime; otherwise the server
	// returns 409 Conflict (optimistic concurrency).
	MTime *time.Time `json:"mtime,omitempty"`
}

// restartCoordinator is a one-shot signal that the HTTP layer raises when
// the user clicks "Restart server" in the web UI. The actual shutdown +
// re-exec is performed by run() in main.go, which observes Done(). Doing
// the work in run() (rather than in a detached goroutine here) avoids the
// race where the main goroutine returns from select on srv.ListenAndServe
// completion before the goroutine has a chance to call syscall.Exec.
type restartCoordinator struct {
	once sync.Once
	ch   chan struct{}
}

func newRestartCoordinator() *restartCoordinator {
	return &restartCoordinator{ch: make(chan struct{})}
}

// trigger raises the restart signal. Idempotent.
func (r *restartCoordinator) trigger() {
	r.once.Do(func() { close(r.ch) })
}

// Done returns a channel that is closed when a restart has been requested.
func (r *restartCoordinator) Done() <-chan struct{} { return r.ch }

// registerConfigRoutes mounts the configuration editor, hot-reload, and
// restart endpoints. The manager is required for hot-reload; pass nil to
// expose the editor and restart endpoint only.
func registerConfigRoutes(rg *gin.RouterGroup, files configFiles, restart *restartCoordinator, manager *agent.Manager, agentOpts agent.Options) {
	rg.GET("/config/files", func(c *gin.Context) {
		// Resolve at request time: after a PUT lands a new override
		// under $OMNIS_HOME/config, the listing reflects it without a
		// server restart.
		agentPath, _ := files.path("agent")
		modelsPath, _ := files.path("models")
		permissionsPath, _ := files.path("permissions")
		mcpPath, _ := files.path("mcp")
		a2aPath, _ := files.path("a2a")
		hooksPath, _ := files.path("hooks")
		out := []configFileInfo{
			describeConfigFile("agent", agentPath),
			describeConfigFile("models", modelsPath),
			describeConfigFile("permissions", permissionsPath),
			describeConfigFile("mcp", mcpPath),
			describeConfigFile("a2a", a2aPath),
			describeConfigFile("hooks", hooksPath),
		}
		c.JSON(http.StatusOK, gin.H{"files": out})
	})

	rg.GET("/config/file/:name", func(c *gin.Context) {
		paramName := c.Param("name")
		path, ok := files.path(paramName)
		if !ok {
			c.JSON(http.StatusNotFound, gin.H{"error": "unknown config file"})
			return
		}
		wpath, _ := files.writePath(paramName)
		data, err := os.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				c.JSON(http.StatusOK, configFilePayload{Name: paramName, Path: path, Content: ""})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		st, _ := os.Stat(effectiveMtimePath(path, wpath))
		var mtime time.Time
		if st != nil {
			mtime = st.ModTime()
		}
		c.JSON(http.StatusOK, configFilePayload{
			Name:    paramName,
			Path:    path,
			Content: string(data),
			MTime:   mtime,
		})
	})

	rg.PUT("/config/file/:name", func(c *gin.Context) {
		readPath, ok := files.path(c.Param("name"))
		if !ok {
			c.JSON(http.StatusNotFound, gin.H{"error": "unknown config file"})
			return
		}
		var req configWriteRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid JSON body"})
			return
		}
		// Parse-only validation: only round-trip through json.Unmarshal
		// when the file isn't empty (an empty editor buffer should still
		// be writable so users can clear a config).
		if strings.TrimSpace(req.Content) != "" {
			var probe any
			if err := json.Unmarshal([]byte(req.Content), &probe); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("invalid JSON: %v", err)})
				return
			}
		}
		writePath, _ := files.writePathFor(c.Param("name"), []byte(req.Content))
		// After the first fork the write target is authoritative; before
		// it the read source is. effectiveMtimePath picks the right one
		// so GET and PUT always agree on which file's mtime to track.
		if status, body := checkMtime(effectiveMtimePath(readPath, writePath), req.MTime); status != 0 {
			c.JSON(status, body)
			return
		}
		if err := os.MkdirAll(filepath.Dir(writePath), 0o755); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		if err := atomicWriteFile(writePath, []byte(req.Content)); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		st, _ := os.Stat(writePath)
		var mtime time.Time
		if st != nil {
			mtime = st.ModTime()
		}
		c.JSON(http.StatusOK, configFilePayload{
			Name:    c.Param("name"),
			Path:    writePath,
			Content: req.Content,
			MTime:   mtime,
		})
	})

	rg.POST("/server/restart", func(c *gin.Context) {
		if restart == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "restart not available"})
			return
		}
		restart.trigger()
		c.JSON(http.StatusAccepted, gin.H{"status": "restarting"})
	})

	// POST /config/reload — rebuild the agent generation from the on-disk
	// JSON. In-flight sessions stay pinned to their existing generation so
	// nothing visible changes for them; new sessions get the reloaded
	// config. The old generation is torn down once its session refcount
	// drops to zero.
	rg.POST("/config/reload", func(c *gin.Context) {
		if manager == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "hot-reload not available"})
			return
		}
		inst, err := manager.Reload(c.Request.Context(), agentOpts)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		gens := manager.Generations()
		var draining int
		for gen, refs := range gens {
			if gen != inst.Generation {
				draining += refs
			}
		}
		log.Printf("server: hot-reload complete (generation=%d, draining=%d)", inst.Generation, draining)
		c.JSON(http.StatusOK, gin.H{
			"generation":        inst.Generation,
			"draining_sessions": draining,
			"generations":       gens,
		})
	})

	// POST /settings/rollback — undo recent settings changes (config-change
	// journal) and hot-reload. Backs the /rollback command and the Helper's
	// rollback_settings tool. Body: {steps?: int, all?: bool}; default undoes the
	// most recent change, all=true reverts everything to the initial state.
	rg.POST("/settings/rollback", func(c *gin.Context) {
		var body struct {
			Steps int  `json:"steps"`
			All   bool `json:"all"`
		}
		_ = c.ShouldBindJSON(&body)
		steps := body.Steps
		switch {
		case body.All:
			steps = -1
		case steps <= 0:
			steps = 1
		}
		res, err := configedit.RollbackHistory(steps)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		reloaded := false
		if manager != nil {
			if _, rerr := manager.Reload(c.Request.Context(), agentOpts); rerr == nil {
				reloaded = true
			}
		}
		c.JSON(http.StatusOK, gin.H{
			"reverted":  res.Reverted,
			"batches":   res.Batches,
			"remaining": res.Remaining,
			"reloaded":  reloaded,
		})
	})

	// GET /settings/history — list the undoable settings changes (newest first)
	// so the UI / Helper can show what /rollback would revert.
	rg.GET("/settings/history", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"changes": configedit.History()})
	})

	// GET /config/status — exposes the current agent generation + a map of
	// generation → pinned-session count so the UI can show a "n sessions
	// draining on previous version" indicator after a reload.
	rg.GET("/config/status", func(c *gin.Context) {
		if manager == nil {
			c.JSON(http.StatusOK, gin.H{
				"hot_reload_available": false,
				"generation":           1,
				"generations":          map[string]int{"1": 0},
			})
			return
		}
		gens := manager.Generations()
		current := manager.CurrentGeneration()
		var draining int
		for gen, refs := range gens {
			if gen != current {
				draining += refs
			}
		}
		var squadNames []string
		if cur := manager.Current(); cur != nil {
			squadNames = cur.SquadNames()
		}
		c.JSON(http.StatusOK, gin.H{
			"hot_reload_available": true,
			"generation":           current,
			"draining_sessions":    draining,
			"generations":          gens,
			"squads":               squadNames,
		})
	})

	// GET /squads — lists the squads available in the current generation.
	// Used by the web UI to populate the new-chat squad picker and to
	// render squad badges on session list entries.
	rg.GET("/squads", func(c *gin.Context) {
		type squadDTO struct {
			Name               string            `json:"name"`
			Description        string            `json:"description"`
			Leader             string            `json:"leader"`
			Members            []string          `json:"members"`
			MemberDescriptions map[string]string `json:"member_descriptions,omitempty"`
		}
		out := struct {
			Default string     `json:"default"`
			Router  string     `json:"router,omitempty"`
			Squads  []squadDTO `json:"squads"`
		}{Default: agent.DefaultSquadName}
		if manager == nil {
			c.JSON(http.StatusOK, out)
			return
		}
		inst := manager.Current()
		if inst == nil {
			c.JSON(http.StatusOK, out)
			return
		}
		// The "default" reported to the UI is the squad new chats start on: the
		// configured start squad (agents.json start_squad), else the Omnis router
		// squad when routing is enabled, else the default squad. This preselects
		// it in the new-chat picker and suppresses a redundant squad badge on
		// default sessions. "router" lets the client recognise a preference it
		// saved back when the router was the default (see loadSquads).
		out.Default = inst.DefaultName
		out.Router = inst.RouterName
		if st := manager.StartSquad(); st != "" {
			out.Default = st
		}
		settings := inst.Settings
		// Build a quick name → description lookup so the UI can render the
		// member list without a second round-trip.
		descByName := map[string]string{}
		for _, a := range settings.Agents {
			if a.Description != "" {
				descByName[a.Name] = a.Description
			}
		}
		for _, sqCfg := range settings.Squads {
			// A hidden squad is a machine-facing entry point (the Session Search
			// squad the search box runs directly), not something a user starts a
			// chat with — keep it out of the picker and the badge lookup.
			if sqCfg.Hidden {
				continue
			}
			members := append([]string(nil), sqCfg.Members...)
			memberDescs := map[string]string{}
			for _, m := range members {
				if d := descByName[m]; d != "" {
					memberDescs[m] = d
				}
			}
			out.Squads = append(out.Squads, squadDTO{
				Name:               sqCfg.Name,
				Description:        sqCfg.Description,
				Leader:             sqCfg.Leader,
				Members:            members,
				MemberDescriptions: memberDescs,
			})
		}
		c.JSON(http.StatusOK, out)
	})

	// GET /config/skill-permissions — read-only view of permissions contributed
	// by skills that are linked into any agent's skills directory. Used by the
	// Web UI to display skill-sourced rules alongside the editable base config.
	rg.GET("/config/skill-permissions", func(c *gin.Context) {
		type ruleDTO struct {
			Pattern string `json:"pattern"`
			Reason  string `json:"reason,omitempty"`
		}
		type contribution struct {
			Skill string    `json:"skill"`
			Deny  []ruleDTO `json:"deny"`
			Allow []ruleDTO `json:"allow"`
			Ask   []ruleDTO `json:"ask"`
		}
		toDTO := func(rs []permissions.Rule) []ruleDTO {
			out := make([]ruleDTO, len(rs))
			for i, r := range rs {
				pat := r.Rule
				if r.Regex != "" {
					pat = "/" + r.Regex + "/"
				}
				out[i] = ruleDTO{Pattern: pat, Reason: r.Reason}
			}
			return out
		}

		agentPath, _ := files.path("agent")
		settings, err := agent.ResolveRuntimeSettings(agent.Options{
			ConfigPath:       agentPath,
			ConfigPathStrict: true,
		})
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}

		// Build a skill-name → first-found-directory map across all search layers.
		skillDirMap := map[string]string{}
		for _, d := range paths.SkillsAllSearchDirs() {
			entries, _ := os.ReadDir(d)
			for _, e := range entries {
				if e.IsDir() && skillDirMap[e.Name()] == "" {
					skillDirMap[e.Name()] = d
				}
			}
		}

		seen := map[string]bool{}
		var contributions []contribution
		for _, agentCfg := range settings.Agents {
			skillNames := agentCfg.Skills
			if len(skillNames) == 0 {
				// No explicit list — use all discovered skills.
				for name := range skillDirMap {
					skillNames = append(skillNames, name)
				}
			}
			for _, skillName := range skillNames {
				dir, ok := skillDirMap[skillName]
				if !ok {
					continue
				}
				permPath := filepath.Join(dir, skillName, "permissions.json")
				if seen[permPath] {
					continue
				}
				seen[permPath] = true
				r, err := permissions.Load(permPath)
				if err != nil || !r.HasRules() {
					continue
				}
				contributions = append(contributions, contribution{
					Skill: skillName,
					Deny:  toDTO(r.Permissions.Deny),
					Allow: toDTO(r.Permissions.Allow),
					Ask:   toDTO(r.Permissions.Ask),
				})
			}
		}

		if contributions == nil {
			contributions = []contribution{}
		}
		c.JSON(http.StatusOK, gin.H{"contributions": contributions})
	})

	// Parsed JSON view: lets the browser render structured forms without
	// reparsing the file client-side. The PUT side accepts arbitrary JSON,
	// pretty-prints it, and writes atomically. Comments and original
	// formatting are NOT preserved by this path — clients should fall back
	// to the raw /config/file/:name endpoint when fidelity matters.
	rg.GET("/config/parsed/:name", func(c *gin.Context) {
		name := c.Param("name")
		path, ok := files.path(name)
		if !ok {
			c.JSON(http.StatusNotFound, gin.H{"error": "unknown config file"})
			return
		}
		wpath, _ := files.writePath(name)
		// Return the MERGED effective view (system → user → local deep-merged),
		// not just the highest-precedence file, so the editor shows the full
		// config that actually takes effect — including package-shipped items a
		// per-user overlay would otherwise shadow. (The agent branch below
		// further resolves per-agent detail from the registry.)
		parsed, configWarnings, status, verr := parsedView(&files, name)
		if verr != nil {
			c.JSON(status, gin.H{"error": verr.Error()})
			return
		}

		st, _ := os.Stat(effectiveMtimePath(path, wpath))
		var mtime time.Time
		if st != nil {
			mtime = st.ModTime()
		}
		etag := viewETag(name, parsed)
		c.Header("ETag", etag)
		resp := gin.H{
			"name":  name,
			"data":  parsed,
			"mtime": mtime,
			"etag":  etag,
		}
		// Problems the resolver worked around (a squad dropped because its
		// leader no longer exists…), so Settings can say why a squad is gone.
		if len(configWarnings) > 0 {
			resp["warnings"] = configWarnings
		}
		// Which layer each permission rule / hook matcher comes from. Not part
		// of the ETag (it covers data only).
		attachOrigins(resp, name)
		c.JSON(http.StatusOK, resp)
	})

	rg.PUT("/config/parsed/:name", func(c *gin.Context) {
		name := c.Param("name")
		readPath, ok := files.path(name)
		if !ok {
			c.JSON(http.StatusNotFound, gin.H{"error": "unknown config file"})
			return
		}
		var req struct {
			Data  any        `json:"data"`
			MTime *time.Time `json:"mtime,omitempty"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid JSON body"})
			return
		}

		// One PUT of a section at a time: the If-Match check below and the
		// write that follows are one step.
		mu := sectionLock(name)
		mu.Lock()
		defer mu.Unlock()

		// Optimistic concurrency: refuse before writing anything (including the
		// per-agent fan-out below) when the section changed since the client's GET.
		if ifm := c.GetHeader("If-Match"); ifm != "" {
			cur, _, st, verr := parsedView(&files, name)
			if verr != nil {
				c.JSON(st, gin.H{"error": verr.Error()})
				return
			}
			if curTag := viewETag(name, cur); !ifMatchMatches(ifm, curTag) {
				c.JSON(http.StatusConflict, gin.H{"error": "changed elsewhere", "etag": curTag})
				return
			}
		}

		// Refuse a permissions/hooks document the runtime would silently
		// degrade (an uncompilable rule is dropped, a bad matcher never fires).
		if msg := validateSectionPut(name, req.Data); msg != "" {
			c.JSON(http.StatusUnprocessableEntity, gin.H{"error": msg})
			return
		}
		// MCP environments: refuse removing a connector's parent while its
		// environments stay, removing an environment a collection binds, and
		// (cookie mode) changing a shared default environment.
		if name == "mcp" {
			envBlockers := mcpEnvironmentBlockers(req.Data, requestLogin(c))
			listBlockers := mcpListedBlockers(req.Data, requestLogin(c))
			if blockers := append(append([]mcpEnvBlocker{}, envBlockers...), listBlockers...); len(blockers) > 0 {
				msg := "this change would break MCP connector environments"
				switch {
				case len(envBlockers) == 0:
					msg = "this change would break collections that use these MCP servers"
				case len(listBlockers) > 0:
					msg = "this change would break MCP connector environments and collections that use these MCP servers"
				}
				c.JSON(http.StatusConflict, gin.H{"error": msg, "blockers": blockers})
				return
			}
		}

		// Track which layers we wrote per-agent files into so we can sweep
		// orphans from each layer after the agents list shrinks.
		touchedAgentLayers := map[string]bool{}
		// Every file this PUT writes or removes goes through txn, so a write
		// the resolve check below refuses can be put back exactly as it was.
		txn := newConfigTxn()
		// sweepOrphans removes the user-layer dirs of agents the list dropped;
		// it runs only once the write is kept (it deletes whole directories,
		// which the transaction does not snapshot).
		var sweepOrphans func()
		// resolvedBefore: whether the agent configuration resolves before this
		// write. Only a configuration that worked is protected by the check: on
		// a broken one, a save may be the repair.
		resolvedBefore := false
		if name == "models" {
			// A models write can orphan an agent's model_ref, which is fatal at
			// resolution: same protection as the agent section.
			_, preErr := agent.ResolveRuntimeSettings(agent.Options{ConfigPathStrict: true})
			resolvedBefore = preErr == nil
		}

		// Special handling for agent config: extract agents and write them
		// to registry/agents/{name}/agent.json instead of inline.
		if name == "agent" {
			if m, ok := req.Data.(map[string]any); ok {
				if agentsList, ok := m["agents"].([]any); ok {
					// Make the plugin catalogue reflect current disk state before
					// IsPluginAgent is consulted (a resolve failure just leaves the
					// previous catalogue; the save proceeds as before).
					_, preErr := agent.ResolveRuntimeSettings(agent.Options{ConfigPathStrict: true})
					resolvedBefore = preErr == nil
					agentNames := make([]string, 0, len(agentsList))
					processed := 0

					for _, item := range agentsList {
						agentMap, ok := item.(map[string]any)
						if !ok {
							continue
						}
						agentName, ok := agentMap["name"].(string)
						if !ok || agentName == "" {
							continue
						}

						// Collect declared skills for layer promotion: a custom
						// agent that references a local-only skill must itself
						// be written into the local layer.
						var declaredSkills []string
						if rawSkills, ok := agentMap["skills"].([]any); ok {
							for _, s := range rawSkills {
								if sn, ok := s.(string); ok && sn != "" {
									declaredSkills = append(declaredSkills, sn)
								}
							}
						}
						layer := agentTargetLayer(agentName, declaredSkills)
						touchedAgentLayers[layer] = true
						agentsRegistry := paths.AgentsRegistryWriteDirForLayer(layer)
						agentDir := filepath.Join(agentsRegistry, agentName)

						// Instruction is stored separately (never inside agent.json).
						var instruction string
						if instr, ok := agentMap["instruction"].(string); ok {
							instruction = instr
						}

						// Build a clean AgentEntry: keep only real config fields (drop
						// instruction + display-only keys) and DROP empty scalar/null
						// values. The GET hands back every agent with its full resolved
						// config — including empty "mcp_config_path"/… and null
						// lists — so without this an UNCHANGED agent would diff non-empty
						// against the shipped agent.json and fork a pointless overlay.
						// Empty arrays are kept: a cleared list (e.g. skills: []) is a
						// deliberate override of a non-empty shipped value.
						//
						// GOTCHA — "model" is DELIBERATELY excluded from this allowlist.
						// AgentEntry (agent/runtime_config.go) has NO Model field at all —
						// model selection is owned exclusively by models.json via
						// model_ref. The GET handler nonetheless surfaces "model" in each
						// agent's map as informational display data: it is
						// RuntimeAgentConfig.Model, the underlying model string RESOLVED
						// from model_ref (or inherited from the leader when model_ref is
						// empty) — exactly like the sibling derived fields "source" and
						// "recommended_model", which are likewise absent from this
						// allowlist. Unlike those two, "model" used to be allowlisted here,
						// which meant it was ALWAYS non-empty for a resolvable agent and
						// NEVER present in any on-disk agent.json (there is no field for it
						// to occupy) — so isEmptyOverlayValue could never filter it and the
						// per-agent delta writer (configedit.AgentEntryOverlayBytes) saw a
						// "new" key on every single save, forking every agent from the
						// system layer into the user layer even when nothing was edited
						// (observed live: 27 stray registry/agents/<name>/agent.json files,
						// 23 containing only {"model": "..."}). This is the CLAUDE.md GOTCHA
						// "a GET must return the AUTHORED config, never the RESOLVED one" —
						// the same family as the squad-normalisation hazard above, but here
						// there is no authored representation to fall back to (the value
						// only exists on the READ side), so the fix belongs on the WRITE
						// side: never let a purely-derived key reach the persisted overlay,
						// regardless of what the client echoes back. See
						// server/config_agent_model_test.go.
						cleanAgent := map[string]any{}
						lowerBase := map[string]any{}
						if b, berr := configedit.AgentEntryBaseBelow(agentName, layer, paths.AgentsRegistrySearchDirs()); berr == nil && b != nil {
							lowerBase = b
						}
						for k, v := range agentMap {
							switch k {
							case "name", "description", "enabled", "leader", "builtin",
								"model_ref", "provider", "base_url", "api_key",
								"tools", "skills", "allow_file_attachments",
								"mcp_config_path", "mcp_servers", "permissions_config_path",
								"a2a_agents", "max_instances", "resumable_sessions", "collection_connectors",
								// A key missing from this list is DROPPED on save. `subagents`
								// and `max_tool_calls` must be here or editing any unrelated
								// field of research_critic would silently strip its gatherer
								// team and its cap, handing retrieval back to the expensive
								// model — the exact regression this feature exists to prevent.
								"subagents", "max_tool_calls", "max_tool_calls_per_call",
								"deferred_tools", "read_only", "lessons", "turn_reminder":
								if isEmptyOverlayValue(v) {
									// An explicit "" over a non-empty value of a lower layer is a
									// deliberate clear (turn_reminder, description…): keep it so
									// the delta writer persists it. Anywhere else it is the
									// echoed default and stays dropped.
									if s, isStr := v.(string); !(isStr && s == "" && lowerBaseHasText(lowerBase, k)) {
										continue
									}
								}
								// "builtin": false is the AgentEntry default (a nil *bool
								// resolves to false), so an echoed false against an agent
								// whose agent.json has no such key (coder, code_docs,
								// code_scout) would diff as a new key and fork a
								// {"builtin": false} overlay on every save. Only a true
								// value is ever authored; drop the default.
								if k == "builtin" && v == false {
									continue
								}
								cleanAgent[k] = v
							}
						}
						// Decided before the frontmatter elision below: whether this save
						// writes a user-layer instruction.md.
						baseInstruction := agent.ReadAgentInstructionBelowLayer(agentName, layer)
						writeInstruction := instruction != "" &&
							strings.TrimRight(instruction, "\n") != baseInstruction
						// The GET hands back the RESOLVED description/tools/skills/
						// mcp_servers, and the resolver lets the instruction.md
						// frontmatter override the authored ones (applyInstructionFrontmatter).
						// A value equal to what the frontmatter dictates is therefore not
						// an authored override: echoing it back (omnis: description in
						// instruction.md vs registry agent.json) forked a stray overlay.
						// Drop it; the frontmatter keeps winning at runtime regardless.
						// ONLY when this save leaves instruction.md alone: the GET strips
						// the frontmatter from the instruction body, so a save that
						// writes an edited body creates a user instruction.md WITHOUT
						// frontmatter that shadows the shipped one. Afterwards nothing
						// supplies those values but agent.json, so they must be kept.
						if fm := agent.ReadAgentInstructionFrontmatter(agentName); !writeInstruction && fm.HasAny() {
							if d, _ := cleanAgent["description"].(string); fm.Description != "" && strings.TrimSpace(d) == fm.Description {
								delete(cleanAgent, "description")
							}
							for key, fmv := range map[string][]string{"tools": fm.Tools, "skills": fm.Skills, "mcp_servers": fm.MCPServers} {
								if len(fmv) > 0 && sameStringList(cleanAgent[key], fmv) {
									delete(cleanAgent, key)
								}
							}
						}

						// Persist only the delta of this agent's entry against the merge
						// of its registry layers below the write layer, so editing one
						// field of a package-shipped agent writes just that field and
						// package updates to its other fields keep flowing through. When
						// the delta is empty — the agent was left unchanged or RESTORED to
						// system defaults — nothing is written and any pre-existing overlay
						// is removed, so the shipped definition is used instead of a shadow
						// copy. (Root-cause fix: the GET returns every agent's full config +
						// instruction, so a save used to round-trip all of them back into
						// the user layer, mirroring the whole registry and shadowing package
						// updates.)
						agentJSON, err := configedit.AgentEntryOverlayBytes(agentName, layer, cleanAgent, paths.AgentsRegistrySearchDirs())
						if err != nil {
							c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("marshal agent: %v", err)})
							return
						}
						writeAgentJSON := strings.TrimSpace(string(agentJSON)) != "{}"

						// The instruction is an override only when it differs from what the
						// agent resolves to with NO user file (the merged instruction body
						// from the layers below the write layer). Equal ⇒ unchanged/restored
						// ⇒ remove the override; different ⇒ write it.

						agentPath := filepath.Join(agentDir, "agent.json")
						instructionPath := filepath.Join(agentDir, "instruction.md")

						if writeAgentJSON || writeInstruction {
							if err := txn.mkdirAll(agentDir); err != nil {
								txn.rollback()
								c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("mkdir registry agent: %v", err)})
								return
							}
						}
						if writeAgentJSON {
							if err := txn.write(agentPath, agentJSON); err != nil {
								txn.rollback()
								c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("write agent: %v", err)})
								return
							}
						} else {
							txn.remove(agentPath) // restore-to-system: drop the overlay
						}
						if writeInstruction {
							if err := txn.write(instructionPath, []byte(instruction)); err != nil {
								txn.rollback()
								c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("write instruction: %v", err)})
								return
							}
						} else {
							txn.remove(instructionPath) // restore-to-system: drop the shadow
						}
						// Drop a now-empty override dir so the user layer carries nothing for
						// a package agent left at (or restored to) its shipped defaults.
						if !writeAgentJSON && !writeInstruction {
							_ = os.Remove(agentDir) // succeeds only when the dir is empty
						}

						processed++
						// A plugin agent is derived from its plugin: it is never listed
						// in agents.json (its overlay above is all that persists).
						if !agent.IsPluginAgent(agentName) {
							agentNames = append(agentNames, agentName)
						}
					}

					// Guard: the loop above skips every entry that is not an agent
					// OBJECT. A payload carrying a plain NAME list — the shape the GET
					// used to fall back to when the config failed to resolve — would
					// therefore save an EMPTY agents list and make the orphan sweep
					// below delete every per-user agent overlay. Refuse it: an
					// intentional "remove every agent" save carries an empty list, not
					// a list of strings.
					if len(agentsList) > 0 && processed == 0 {
						txn.rollback()
						c.JSON(http.StatusBadRequest, gin.H{"error": "agents list contains no agent objects — refusing to save (reload the page and retry)"})
						return
					}

					// Update the main config to reference agents by name only.
					// Store as []any (JSON-shaped), NOT a native []string: the
					// layered diff engine (configedit.DiffSection's valueList
					// branch) type-asserts the value as []any. A []string fails
					// that assertion, so desired.agents reads as empty and EVERY
					// base agent lands in "agents_removed" — emptying the whole
					// fleet on merge when a lower layer (/etc/omnis) declares them.
					agentNamesAny := make([]any, len(agentNames))
					for i, n := range agentNames {
						agentNamesAny[i] = n
					}
					m["agents"] = agentNamesAny

					// Sweep orphan agent dirs from every write layer we touched
					// (and the default user layer). Built-ins under /etc/omnis
					// or non-write read-only locations are never deleted.
					agentSet := make(map[string]bool, len(agentNames))
					for _, n := range agentNames {
						agentSet[n] = true
					}
					// Plugin agents are kept — including those of a DISABLED plugin,
					// which the editor never lists: their overrides must survive a save.
					for _, pl := range agent.ClaudePlugins() {
						for _, n := range pl.Agents {
							agentSet[n] = true
						}
					}
					sweepLayers := map[string]bool{"user": true}
					for l := range touchedAgentLayers {
						sweepLayers[l] = true
					}
					sweepOrphans = func() {
						for layer := range sweepLayers {
							dir := paths.AgentsRegistryWriteDirForLayer(layer)
							entries, err := os.ReadDir(dir)
							if err != nil {
								continue
							}
							for _, entry := range entries {
								if !entry.IsDir() || agentSet[entry.Name()] {
									continue
								}
								_ = os.RemoveAll(filepath.Join(dir, entry.Name()))
							}
						}
					}
				}
			}
		}

		full, err := json.MarshalIndent(req.Data, "", "  ")
		if err != nil {
			txn.rollback()
			c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("cannot serialize to JSON: %v", err)})
			return
		}
		full = append(full, '\n')
		// Resolve the write target with the full body in hand so a top-level
		// agents.json that references local-only elements lands in `.agents/`.
		writePath, _ := files.writePathFor(name, full)
		// Persist only the delta against the merge of all layers BELOW the write
		// target, so the per-user file stays minimal and package updates keep
		// flowing through untouched fields. Non-object payloads fall back to the
		// full body.
		out := full
		if desired, ok := req.Data.(map[string]any); ok {
			filename, _ := configedit.FileNameForSection(name)
			if delta, derr := configedit.OverlayBytes(filename, desired, writePath); derr == nil {
				out = delta
			} else {
				txn.rollback()
				c.JSON(http.StatusInternalServerError, gin.H{"error": derr.Error()})
				return
			}
		}
		if status, body := checkMtime(effectiveMtimePath(readPath, writePath), req.MTime); status != 0 {
			txn.rollback()
			c.JSON(status, body)
			return
		}
		// An empty delta against a file that does not exist yet is a no-op
		// interaction: write nothing (no stray `{}` overlay in the user layer).
		// An existing file is still rewritten, so restoring to defaults works.
		_, statErr := os.Stat(writePath)
		skipWrite := os.IsNotExist(statErr) && strings.TrimSpace(string(out)) == "{}"
		if !skipWrite {
			if err := txn.mkdirAll(filepath.Dir(writePath)); err != nil {
				txn.rollback()
				c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
				return
			}
			if err := txn.write(writePath, out); err != nil {
				txn.rollback()
				c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
				return
			}
		}
		// Pre-write resolve check (agent section). The resolver reads the whole
		// layered configuration from disk (agents.json across layers, every
		// registry/agents/<name>/agent.json, models.json…), so the only faithful
		// way to know whether the configuration still resolves after this write
		// is to resolve it with the write in place. The write above is therefore
		// STAGED: every file went through txn, and a configuration that no longer
		// resolves is rolled back file by file before answering 422 — the net
		// effect on disk is nothing written (and nothing journaled). The section
		// lock is held throughout; another reader may glimpse the staged files
		// for the instant between write and rollback, but no generation is
		// rebuilt from them (the client reloads only after a 200).
		if (name == "agent" || name == "models") && resolvedBefore {
			if _, rerr := agent.ResolveRuntimeSettings(agent.Options{ConfigPathStrict: true}); rerr != nil {
				txn.rollback()
				c.JSON(http.StatusUnprocessableEntity, gin.H{"error": rerr.Error()})
				return
			}
		}
		txn.commit()
		if sweepOrphans != nil {
			sweepOrphans()
		}
		st, _ := os.Stat(writePath)
		var mtime time.Time
		if st != nil {
			mtime = st.ModTime()
		}
		resp := gin.H{
			"name":    name,
			"content": string(out),
			"mtime":   mtime,
		}
		if view, _, vst, verr := parsedView(&files, name); verr == nil && vst == 0 {
			newTag := viewETag(name, view)
			c.Header("ETag", newTag)
			resp["etag"] = newTag
		}
		// The layers after this write, so the client's shipped/user marks
		// follow the written (or undone) entries.
		attachOrigins(resp, name)
		c.JSON(http.StatusOK, resp)
	})
}

func describeConfigFile(name, path string) configFileInfo {
	info := configFileInfo{Name: name, Path: path}
	st, err := os.Stat(path)
	if err != nil {
		return info
	}
	info.Exists = true
	info.Size = st.Size()
	info.MTime = st.ModTime()
	return info
}

// atomicWriteFile writes data to path via a sibling temp file and renames it
// into place, preserving the destination's existing file mode. It delegates to
// internal/configedit so the server and the in-process settings tools share one
// implementation.
func atomicWriteFile(path string, data []byte) error {
	return configedit.AtomicWriteFile(path, data)
}

// declaredAgentKeys returns the keys set by any layer's
// registry/agents/<name>/agent.json (the authored entry, before resolution).
func declaredAgentKeys(name string) map[string]bool {
	out := map[string]bool{}
	for _, dir := range paths.AgentsRegistrySearchDirs() {
		b, err := os.ReadFile(filepath.Join(dir, name, "agent.json"))
		if err != nil {
			continue
		}
		var m map[string]any
		if json.Unmarshal(b, &m) != nil {
			continue
		}
		for k, v := range m {
			if v != nil { // an explicit null declares nothing
				out[k] = true
			}
		}
	}
	return out
}

// agentShipped reports whether a system-layer registry (the package's
// /etc/omnis or the shared Agent-Skills registry) ships the agent.
func agentShipped(name string) bool {
	for _, dir := range paths.AgentsRegistrySearchDirs() {
		if paths.Layer(dir) != "system" {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, name, "agent.json")); err == nil {
			return true
		}
	}
	return false
}

func nonNilStrings(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

// lowerBaseHasText reports whether the merged lower-layer entry declares a
// non-blank string for k.
func lowerBaseHasText(base map[string]any, k string) bool {
	s, ok := base[k].(string)
	return ok && strings.TrimSpace(s) != ""
}

// isEmptyOverlayValue reports whether a per-agent field carries no override
// intent — a nil (JSON null) or an empty/whitespace string. Booleans, numbers,
// and arrays (including an empty one, which is a deliberate "cleared" list) are
// NOT empty. It lets a save drop the noisy empty scalars the GET echoes back
// (empty "model"/"mcp_config_path"/null lists) so an unchanged agent produces an
// empty overlay and no user-layer shadow is forked.
func isEmptyOverlayValue(v any) bool {
	switch t := v.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(t) == ""
	default:
		return false
	}
}

// parsedView is the body of GET /config/parsed/:name: the MERGED authored
// section (for "agent", enriched with the resolved runtime view). status is 0
// on success; otherwise it is the HTTP status to answer with.
func parsedView(files *configFiles, name string) (data any, warnings []string, status int, err error) {
	filename, _ := configedit.FileNameForSection(name)
	merged, _, mErr := configedit.LoadMergedSection(filename)
	if mErr != nil {
		return nil, nil, http.StatusBadRequest, fmt.Errorf("file is not valid JSON: %v", mErr)
	}
	var parsed any
	if merged != nil {
		parsed = merged
	}

	// Special handling for agent config: resolve agents from the registry
	// and return the full RuntimeSettings so the UI sees the resolved
	// agent definitions, not just the names from config/agents.json.
	var configWarnings []string
	if name == "agent" && parsed != nil {
		settings, err := agent.ResolveRuntimeSettings(agent.Options{ConfigPathStrict: true})
		configWarnings = settings.ConfigWarnings
		// A resolve failure must NOT be swallowed. `parsed` then still holds
		// the RAW agents value from agents.json — a list of NAMES, not agent
		// objects — which the editor renders as a fleet of "(unnamed)" rows
		// with an empty detail panel, and whose save is destructive: the PUT
		// skips every non-object entry, so the agents list saves back EMPTY
		// and the orphan sweep deletes every per-user agent overlay. Fail
		// loudly instead — the resolver's message names the offending
		// squad/agent, so the user can repair agents.json in the Raw JSON view.
		if err != nil {
			return nil, nil, http.StatusBadRequest, fmt.Errorf("agent configuration is invalid: %v — repair agents.json in the Raw JSON view", err)
		}
		if parsed != nil {
			// Merge the runtime agents and models back into the parsed config
			// so the UI displays the full agent details.
			if m, ok := parsed.(map[string]any); ok {
				// Build agent objects from resolved configs
				agents := make([]any, 0, len(settings.Agents))
				// Resolve frontmatter once per agent so we can surface
				// recommended_model when the agent ships a "model:" hint
				// (e.g. `model: sonnet`) that the user's models.json
				// catalogue does not provide.
				modelCatalog := settings.Models
				for _, a := range settings.Agents {
					fm := agent.ReadAgentInstructionFrontmatter(a.Name)
					var recommendedModel string
					if fm.Model != "" {
						if _, ok := modelCatalog[strings.ToLower(fm.Model)]; !ok {
							recommendedModel = fm.Model
						}
					}
					agentMap := map[string]any{
						"name":        a.Name,
						"description": a.Description,
						"enabled":     a.Enabled,
						"leader":      a.Leader,
						"builtin":     a.BuiltIn,
						"source":      agentSourceLayer(a.Name),
						// Display-only (absent from the PUT allowlist): a layer
						// below the user's ships this agent, so the editor offers
						// no Delete/Rename (it would come back, or fork).
						"shipped":                 agentShipped(a.Name),
						"model_ref":               a.ConfiguredModelRef,
						"model":                   a.Model,
						"recommended_model":       recommendedModel,
						"tools":                   a.Tools,
						"skills":                  a.Skills,
						"allow_file_attachments":  a.AllowFileAttachments,
						"mcp_config_path":         a.MCPConfigPath,
						"mcp_servers":             a.MCPServers,
						"permissions_config_path": a.PermissionsConfigPath,
						"a2a_agents":              a.A2AAgents,
						"instruction":             agent.ReadAgentInstruction(a.Name),
					}
					// declared: the keys some layer's agent.json of this agent sets.
					// A key a layer declares is always surfaced, default value
					// included: the editor PUTs back what it got, and a key missing
					// from the PUT drops the user's override — so an override that
					// sets a shipped value BACK to its default (web_agent
					// max_instances 10→1, an emptied subagents list) would be lost on
					// the next unrelated save. Undeclared keys keep the "surface only
					// when set" discipline below (no noisy defaults on save).
					declared := declaredAgentKeys(a.Name)
					for _, k := range []string{"tools", "skills", "mcp_servers", "a2a_agents"} {
						if declared[k] {
							if l, ok := agentMap[k].([]string); ok && l == nil {
								agentMap[k] = []string{}
							}
						}
					}
					// Only surface max_instances when it opts into parallelism, so
					// default agents don't grow a noisy "max_instances": 1 on save.
					if a.MaxInstances > 1 || declared["max_instances"] {
						agentMap["max_instances"] = a.MaxInstances
					}
					// Resumable sessions are opt-out (ON by default), so only surface
					// the flag when explicitly disabled — an absent flag means enabled,
					// keeping agent.json clean for the common case. The editor reads
					// `resumable_sessions !== false`, so an omitted key shows as checked.
					if !a.ResumableSessions || declared["resumable_sessions"] {
						agentMap["resumable_sessions"] = a.ResumableSessions
					}
					// Collection connectors are opt-out like lessons: surface only
					// when off (or declared by some layer).
					if !a.CollectionConnectors || declared["collection_connectors"] {
						agentMap["collection_connectors"] = a.CollectionConnectors
					}
					// Same discipline for the agent's own team and its per-turn
					// tool-call cap: surface them only when set, so an agent that has
					// neither keeps a clean agent.json. Both MUST round-trip through
					// the editor — a `subagents` list silently dropped on save would
					// strip a specialist's gatherer and hand its retrieval back to the
					// expensive model.
					if len(a.SubAgents) > 0 || declared["subagents"] {
						agentMap["subagents"] = nonNilStrings(a.SubAgents)
					}
					if a.MaxToolCalls > 0 || declared["max_tool_calls"] {
						agentMap["max_tool_calls"] = a.MaxToolCalls
					}
					if a.MaxToolCallsPerCall > 0 || declared["max_tool_calls_per_call"] {
						agentMap["max_tool_calls_per_call"] = a.MaxToolCallsPerCall
					}
					if len(a.DeferredTools) > 0 || declared["deferred_tools"] {
						agentMap["deferred_tools"] = nonNilStrings(a.DeferredTools)
					}
					if a.TurnReminder != "" || declared["turn_reminder"] {
						agentMap["turn_reminder"] = a.TurnReminder
					}
					if a.ReadOnly || declared["read_only"] {
						agentMap["read_only"] = a.ReadOnly
					}
					// Lessons are opt-out (on by default): surface the flag only when
					// off, so an untouched save writes no `lessons` key.
					if !a.Lessons || declared["lessons"] {
						agentMap["lessons"] = a.Lessons
					}
					// Display-only (absent from the PUT allowlist): marks an agent
					// that comes from a Claude Code plugin so the UI can badge it.
					if a.Plugin != "" {
						agentMap["plugin"] = a.Plugin
					}
					agents = append(agents, agentMap)
				}
				// Sort agents: built-in first, then custom
				sort.SliceStable(agents, func(i, j int) bool {
					aBuiltIn := agents[i].(map[string]any)["builtin"]
					bBuiltIn := agents[j].(map[string]any)["builtin"]
					aIsBuiltIn := aBuiltIn == true
					bIsBuiltIn := bBuiltIn == true
					if aIsBuiltIn != bIsBuiltIn {
						return aIsBuiltIn // built-in comes first
					}
					// Within same category, maintain order
					return false
				})
				m["agents"] = agents

				// Squads: hand back the AUTHORED entries from the merged view
				// (system → user → local) untouched. Do NOT substitute
				// settings.Squads here — resolveSquadEntries NORMALISES a squad
				// (lower-cases its name, rewrites leader "none" → "", drops the
				// leader from its own members list). The editor PUTs back exactly
				// what this GET returned and the delta writer keys squads by
				// `name`, so a save after a normalised GET emitted the WHOLE squad
				// list into the user layer under new (lower-cased) ids *plus* a
				// `squads_removed` tombstone for every shipped one. That froze the
				// fleet: package squad updates stopped flowing through, and a squad
				// left over from an experiment kept referencing an agent that no
				// longer exists — breaking config resolution outright (and, before
				// the guard above, showing every agent as "(unnamed)").
				// The merged view already spans all three layers, so a
				// newly-installed squad under $OMNIS_HOME is visible without the
				// resolved list. Fall back to it only when NO layer declares a
				// squads block, so the synthesized default squad stays visible.
				if declared, ok := m["squads"].([]any); !ok || len(declared) == 0 {
					squads := make([]any, 0, len(settings.Squads))
					for _, sq := range settings.Squads {
						// A plugin's squad is derived from the plugin, never authored:
						// handing it back would persist it into agents.json on save.
						if sq.Plugin != "" {
							continue
						}
						entry := map[string]any{
							"name":        sq.Name,
							"description": sq.Description,
							"leader":      sq.Leader,
							"members":     sq.Members,
						}
						// Round-trip `hidden`: this map is what the editor PUTs
						// back, so a key omitted here is a key DELETED from
						// agents.json on the next save — which would make the
						// Session Search squad surface in the picker and become a
						// routing target the moment the user edits anything else.
						if sq.Hidden {
							entry["hidden"] = true
						}
						squads = append(squads, entry)
					}
					m["squads"] = squads
				}
			}
		}
	}
	return parsed, configWarnings, 0, nil
}

// sameStringList reports whether v (a decoded JSON array or []string) holds
// exactly the strings in want, in order.
func sameStringList(v any, want []string) bool {
	var got []string
	switch t := v.(type) {
	case []string:
		got = t
	case []any:
		for _, e := range t {
			str, ok := e.(string)
			if !ok {
				return false
			}
			got = append(got, str)
		}
	default:
		return false
	}
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}
