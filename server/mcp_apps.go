package main

// MCP Apps (SEP-1865) routes: the web page of a tool's view ("View") reads its
// UI resource and stored call through them, and sends its server-bound
// requests (tools/call, resources/read) and model context. The View's server
// and resource URI always come from the stored call (mcp.LoadAppCall), never
// from the request. Also the second-origin ("proxy") mode: apps_origin, the
// apps-host middleware and the sandbox proxy page.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	gomcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/net/publicsuffix"

	"github.com/blouargant/omnis/core/events"
	mcpcfg "github.com/blouargant/omnis/internal/mcp"
	"github.com/blouargant/omnis/internal/sessions"
)

const (
	// appRPCMaxBody caps a View request body (rpc, context).
	appRPCMaxBody = 64 << 10
	// appRPCRate is the most requests one View (session, call) may make per
	// second (rpc and context together), shared by every browser showing it.
	appRPCRate = 10
	// appResourceTTL is how long a UI resource read is reused.
	appResourceTTL = 5 * time.Minute
	// The UI resource cache keeps at most this many pages and bytes of HTML;
	// past either, the oldest entries are evicted.
	appResourceCacheMax      = 64
	appResourceCacheMaxBytes = 32 << 20

	appsProxyPage   = "/mcp-app-proxy.html"
	appsProxyScript = "/mcp-app-proxy.js"
)

// JSON-RPC error codes a View gets.
const (
	rpcMethodNotFound = -32601
	rpcInvalidParams  = -32602
	rpcInternalError  = -32603
	rpcDenied         = -32000
)

// appsHost is the MCP Apps state of the server: the apps origin (proxy mode)
// and the per-View rate limiter and UI resource cache.
type appsHost struct {
	// origin is apps_origin ("" ⇒ sealed mode); host is its normalised
	// host[:port] (normalizeHost) and scheme its scheme.
	origin, host, scheme string
	// omnisOrigin is the origin the proxy page may be framed by.
	omnisOrigin string

	mu    sync.Mutex
	rate  map[string]*appRateWindow
	cache map[string]appCachedResource
	now   func() time.Time
}

type appRateWindow struct {
	start time.Time
	n     int
}

type appCachedResource struct {
	res mcpcfg.UIResource
	at  time.Time
}

// newAppsHost returns the MCP Apps state; appsOrigin "" is sealed mode.
func newAppsHost(appsOrigin, omnisOrigin string) *appsHost {
	h := &appsHost{
		origin:      strings.TrimRight(appsOrigin, "/"),
		omnisOrigin: strings.TrimRight(omnisOrigin, "/"),
		rate:        map[string]*appRateWindow{},
		cache:       map[string]appCachedResource{},
		now:         time.Now,
	}
	if u, err := url.Parse(h.origin); err == nil && h.origin != "" {
		h.scheme = strings.ToLower(u.Scheme)
		h.host = normalizeHost(u.Host, h.scheme)
	}
	return h
}

// normalizeHost lower-cases host[:port] and drops the scheme's default port
// (:443 for https, :80 for http), so "https://apps.example.com:443" matches a
// browser's "apps.example.com".
func normalizeHost(host, scheme string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	switch {
	case scheme == "https" && strings.HasSuffix(host, ":443"):
		host = strings.TrimSuffix(host, ":443")
	case scheme == "http" && strings.HasSuffix(host, ":80"):
		host = strings.TrimSuffix(host, ":80")
	}
	return host
}

// isAppsHost reports whether a request Host is the apps origin's.
func (h *appsHost) isAppsHost(reqHost string) bool {
	return h != nil && h.host != "" && normalizeHost(reqHost, h.scheme) == h.host
}

// isAppsRequest reports whether r is for the apps origin: its Host, the first
// X-Forwarded-Host value, or the host= of the first Forwarded element. Any one
// of them matching is enough (fail closed): a reverse proxy that rewrites Host
// to its upstream name must not open omnis's UI and API on the apps origin.
func (h *appsHost) isAppsRequest(r *http.Request) bool {
	if h == nil || h.host == "" {
		return false
	}
	if h.isAppsHost(r.Host) {
		return true
	}
	if xfh := r.Header.Get("X-Forwarded-Host"); xfh != "" {
		first, _, _ := strings.Cut(xfh, ",")
		if h.isAppsHost(first) {
			return true
		}
	}
	if fwd := r.Header.Get("Forwarded"); fwd != "" {
		first, _, _ := strings.Cut(fwd, ",")
		for _, pair := range strings.Split(first, ";") {
			k, v, ok := strings.Cut(strings.TrimSpace(pair), "=")
			if ok && strings.EqualFold(k, "host") && h.isAppsHost(strings.Trim(v, `"`)) {
				return true
			}
		}
	}
	return false
}

func (h *appsHost) mode() string {
	if h.origin != "" {
		return "proxy"
	}
	return "sealed"
}

// allow reports whether key may make one more request now (fixed one-second
// window from its first request).
func (h *appsHost) allow(key string) bool {
	now := h.now()
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.rate) > 4096 { // drop stale windows
		for k, w := range h.rate {
			if now.Sub(w.start) >= time.Second {
				delete(h.rate, k)
			}
		}
	}
	w := h.rate[key]
	if w == nil || now.Sub(w.start) >= time.Second {
		h.rate[key] = &appRateWindow{start: now, n: 1}
		return true
	}
	if w.n >= appRPCRate {
		return false
	}
	w.n++
	return true
}

func (h *appsHost) cached(key string) (mcpcfg.UIResource, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	c, ok := h.cache[key]
	if !ok || h.now().Sub(c.at) >= appResourceTTL {
		delete(h.cache, key)
		return mcpcfg.UIResource{}, false
	}
	return c.res, true
}

// store caches res under key, then evicts expired entries and, oldest first,
// whatever exceeds appResourceCacheMax entries or appResourceCacheMaxBytes of
// HTML (the newest entry is always kept).
func (h *appsHost) store(key string, res mcpcfg.UIResource) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	h.cache[key] = appCachedResource{res: res, at: now}
	total := 0
	for k, c := range h.cache {
		if now.Sub(c.at) >= appResourceTTL {
			delete(h.cache, k)
			continue
		}
		total += len(c.res.HTML)
	}
	for len(h.cache) > 1 && (len(h.cache) > appResourceCacheMax || total > appResourceCacheMaxBytes) {
		oldest := ""
		var at time.Time
		for k, c := range h.cache {
			if k != key && (oldest == "" || c.at.Before(at)) {
				oldest, at = k, c.at
			}
		}
		total -= len(h.cache[oldest].res.HTML)
		delete(h.cache, oldest)
	}
}

// checkAppsOrigin validates apps_origin against omnis's own origin. The apps
// origin must be an http(s) origin (no path) other than omnis's. In cookie mode
// it must also be another site: the platform cookie is scoped by host, not
// port, and may be shared by sibling subdomains, so the same host or the same
// registrable domain is refused.
func checkAppsOrigin(appsOrigin, omnisOrigin string, cookieMode bool) error {
	apps, err := parseOrigin(appsOrigin)
	if err != nil {
		return fmt.Errorf("apps_origin: %w", err)
	}
	omnis, err := parseOrigin(omnisOrigin)
	if err != nil {
		return fmt.Errorf("apps_origin needs omnis's own origin (public_url): %w", err)
	}
	if apps.Scheme == omnis.Scheme && strings.EqualFold(apps.Host, omnis.Host) {
		return fmt.Errorf("apps_origin %q is omnis's own origin: it must be another origin", appsOrigin)
	}
	if !cookieMode {
		return nil
	}
	ah, oh := strings.ToLower(apps.Hostname()), strings.ToLower(omnis.Hostname())
	if ah == oh {
		return fmt.Errorf("apps_origin %q shares omnis's host %q: in cookie mode it must be another site", appsOrigin, oh)
	}
	if net.ParseIP(ah) == nil && net.ParseIP(oh) == nil {
		ad, err1 := publicsuffix.EffectiveTLDPlusOne(ah)
		od, err2 := publicsuffix.EffectiveTLDPlusOne(oh)
		if err1 == nil && err2 == nil && ad == od {
			return fmt.Errorf("apps_origin %q shares omnis's site %q: in cookie mode it must be another site", appsOrigin, od)
		}
	}
	return nil
}

func parseOrigin(s string) (*url.URL, error) {
	if strings.TrimSpace(s) == "" {
		return nil, errors.New("empty origin")
	}
	u, err := url.Parse(s)
	if err != nil {
		return nil, err
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return nil, fmt.Errorf("%q is not an http(s) origin", s)
	}
	return u, nil
}

// Deployment requirement (proxy mode): the reverse proxy in front of omnis must
// preserve the Host of a request for the apps hostname, or set
// X-Forwarded-Host (or Forwarded host=) to it; otherwise the apps origin is
// indistinguishable from omnis's. A dedicated apps_addr listener, which serves
// only the proxy page whatever the Host, is the recommended setup.
//
// appsHostMiddleware runs first on every request: on the apps host only the
// sandbox proxy page and its script are served — here, at the ROOT path (the
// card loads <apps_origin>/mcp-app-proxy.html whatever omnis's base_path) —
// and every other request, the API and the assets included, answers 404, so a
// View sharing the proxy's origin can never reach omnis. Other hosts pass
// through. appsHost "" ⇒ no-op.
func appsHostMiddleware(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !d.Apps.isAppsRequest(c.Request) {
			c.Next()
			return
		}
		if c.Request.Method == http.MethodGet {
			if file, ctype, ok := appsProxyFile(c.Request.URL.Path); ok {
				serveAppsProxy(c, d, file, ctype)
				c.Abort()
				return
			}
		}
		c.AbortWithStatus(http.StatusNotFound)
	}
}

// appsProxyFile maps a root request path to the proxy file it serves.
func appsProxyFile(path string) (file, ctype string, ok bool) {
	switch path {
	case appsProxyPage:
		return "mcp-app-proxy.html", "text/html; charset=utf-8", true
	case appsProxyScript:
		return "mcp-app-proxy.js", "text/javascript; charset=utf-8", true
	}
	return "", "", false
}

// serveAppsProxy writes a proxy file. Its CSP is frame-ancestors only: the
// View's srcdoc frame inherits this page's policy, so any script-src or
// default-src here would block every View's inline script; the View's own
// injected <meta> CSP governs the View.
func serveAppsProxy(c *gin.Context, d serverDeps, file, ctype string) {
	c.Header("Content-Type", ctype)
	c.Header("Cache-Control", "no-cache")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "frame-ancestors "+d.Apps.omnisOrigin)
	c.File(filepath.Join(d.WebDir, file))
}

// appsOnlyHandler is the handler of the apps_addr listener: the proxy page and
// its script at the root path, whatever the Host and base_path; everything
// else 404.
func appsOnlyHandler(d serverDeps) http.Handler {
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.Use(gin.Recovery())
	r.NoRoute(func(c *gin.Context) {
		if c.Request.Method == http.MethodGet {
			if file, ctype, ok := appsProxyFile(c.Request.URL.Path); ok {
				serveAppsProxy(c, d, file, ctype)
				return
			}
		}
		c.AbortWithStatus(http.StatusNotFound)
	})
	return r
}

// appMCPError is what a View gets for an MCP server failure: the detail
// (which may carry a provider's or credential's text) only goes to the log.
const appMCPError = "MCP server error"

func logAppError(sid, server, what string, err error) {
	log.Printf("mcp apps: session %s server %s: %s: %v", sid, server, what, err)
}

// handleAppsMode serves GET /api/mcp/apps.
func handleAppsMode(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"mode": d.Apps.mode(), "apps_origin": d.Apps.origin})
	}
}

// loadViewCall resolves the session and the stored UI call named by call.
// Writes the error response and returns ok=false on failure.
func loadViewCall(c *gin.Context, d serverDeps, call string, write bool) (*sessions.SessionMeta, *mcpcfg.AppCall, bool) {
	id := c.Param("id")
	meta, ok := d.Registry.Snapshot(id)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "session not found"})
		return nil, nil, false
	}
	if write && meta.Archived {
		c.JSON(http.StatusConflict, gin.H{"error": "session is archived"})
		return nil, nil, false
	}
	stored, err := mcpcfg.LoadAppCall(id, call)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "app call not found"})
		return nil, nil, false
	}
	return &meta, stored, true
}

// handleAppResource serves GET /api/sessions/:id/apps/resource?call=.
func handleAppResource(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		meta, call, ok := loadViewCall(c, d, c.Query("call"), false)
		if !ok {
			return
		}
		res, err := d.readUIResource(c, meta.UserID, call.Server, call.ResourceURI)
		if err != nil {
			switch {
			case errors.Is(err, mcpcfg.ErrNotUIResource):
				c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "not an MCP App UI resource"})
			case errors.Is(err, mcpcfg.ErrUITooLarge):
				c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "the MCP App UI resource is too large"})
			default:
				logAppError(meta.ID, call.Server, "reading the UI resource", err)
				c.JSON(http.StatusBadGateway, gin.H{"error": appMCPError})
			}
			return
		}
		nonNil := func(s []string) []string {
			if s == nil {
				return []string{}
			}
			return s
		}
		c.JSON(http.StatusOK, gin.H{
			"html": res.HTML,
			"csp": gin.H{
				"connect":  nonNil(res.CSP.Connect),
				"resource": nonNil(res.CSP.Resource),
				"frame":    nonNil(res.CSP.Frame),
				"base_uri": nonNil(res.CSP.BaseURI),
			},
			"permissions":    grantablePermissions(res.Permissions),
			"prefers_border": res.PrefersBorder,
		})
	}
}

// grantablePermissions keeps the permissions a View may be granted: only
// clipboardWrite (camera, microphone, geolocation are never granted).
func grantablePermissions(perms []string) []string {
	out := []string{}
	for _, p := range perms {
		if p == "clipboardWrite" {
			out = append(out, p)
			break
		}
	}
	return out
}

// readUIResource reads a UI resource with the session owner's credential,
// cached per (owner, server, uri). The owner is part of the key: an OAuth
// server may answer each user differently.
func (d serverDeps) readUIResource(c *gin.Context, owner, server, uri string) (mcpcfg.UIResource, error) {
	if d.MCPPool == nil {
		return mcpcfg.UIResource{}, errors.New("no MCP pool")
	}
	key := owner + "\x00" + server + "\x00" + uri
	if res, ok := d.Apps.cached(key); ok {
		return res, nil
	}
	res, err := d.MCPPool.ReadUIResource(c.Request.Context(), server, owner, uri)
	if err != nil {
		return res, err
	}
	d.Apps.store(key, res)
	return res, nil
}

// handleAppResult serves GET /api/sessions/:id/apps/result?call=.
func handleAppResult(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		_, call, ok := loadViewCall(c, d, c.Query("call"), false)
		if !ok {
			return
		}
		args := call.Args
		if args == nil {
			args = map[string]any{}
		}
		c.JSON(http.StatusOK, gin.H{"tool": call.Tool, "arguments": args, "result": call.Result})
	}
}

type appRPCRequest struct {
	Call   string          `json:"call"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type appRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// readAppBody reads a View request body (≤ appRPCMaxBody, else 413).
func readAppBody(c *gin.Context, v any) bool {
	data, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, appRPCMaxBody))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "request body too large"})
		} else {
			c.JSON(http.StatusBadRequest, gin.H{"error": "unreadable body"})
		}
		return false
	}
	if err := json.Unmarshal(data, v); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid JSON body"})
		return false
	}
	return true
}

// handleAppRPC serves POST /api/sessions/:id/apps/rpc {call, method, params}:
// a View's server-bound request, run against the server of its stored call
// with the session owner's credential. Answers {result} or {error}.
func handleAppRPC(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req appRPCRequest
		if !readAppBody(c, &req) {
			return
		}
		meta, call, ok := loadViewCall(c, d, req.Call, true)
		if !ok {
			return
		}
		audit := func(tool, outcome string) {
			if d.EventBus == nil {
				return
			}
			d.EventBus.Emit(events.EventAppRPC, map[string]any{
				"session_id": meta.ID, "server": call.Server, "method": req.Method,
				"tool": tool, "outcome": outcome,
			})
		}
		if !d.Apps.allow(meta.ID + "\x00" + req.Call) {
			audit("", "rate_limited")
			c.JSON(http.StatusTooManyRequests, gin.H{"error": "too many requests"})
			return
		}
		reply := func(tool, outcome string, result any, rpcErr *appRPCError) {
			audit(tool, outcome)
			if rpcErr != nil {
				c.JSON(http.StatusOK, gin.H{"error": rpcErr})
				return
			}
			c.JSON(http.StatusOK, gin.H{"result": result})
		}
		switch req.Method {
		case "ping":
			reply("", "ok", map[string]any{}, nil)
		case "tools/call":
			d.appToolCall(c, meta, call, req.Params, reply)
		case "resources/read":
			var p struct {
				URI string `json:"uri"`
			}
			if len(req.Params) > 0 {
				_ = json.Unmarshal(req.Params, &p)
			}
			if p.URI == "" {
				reply("", "invalid", nil, &appRPCError{rpcInvalidParams, "uri is required"})
				return
			}
			res, err := d.readUIResource(c, meta.UserID, call.Server, p.URI)
			switch {
			case errors.Is(err, mcpcfg.ErrNotUIResource), errors.Is(err, mcpcfg.ErrUITooLarge):
				reply("", "invalid", nil, &appRPCError{rpcInvalidParams, "not a readable MCP App resource"})
			case err != nil:
				logAppError(meta.ID, call.Server, "resources/read", err)
				reply("", "error", nil, &appRPCError{rpcInternalError, appMCPError})
			default:
				reply("", "ok", map[string]any{"contents": []map[string]any{{
					"uri": p.URI, "mimeType": mcpcfg.AppMimeType, "text": res.HTML,
				}}}, nil)
			}
		default:
			reply("", "not_found", nil, &appRPCError{rpcMethodNotFound, "Method not found"})
		}
	}
}

// appToolCall runs a View's tools/call: only an app-visible tool of the View's
// own server, after the hooks and permission rules (CheckAppToolCall), then the
// PostToolUse hooks.
func (d serverDeps) appToolCall(c *gin.Context, meta *sessions.SessionMeta, call *mcpcfg.AppCall,
	raw json.RawMessage, reply func(tool, outcome string, result any, rpcErr *appRPCError)) {
	var p struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if len(raw) > 0 && json.Unmarshal(raw, &p) != nil || p.Name == "" {
		reply(p.Name, "invalid", nil, &appRPCError{rpcInvalidParams, "name is required"})
		return
	}
	if p.Arguments == nil {
		p.Arguments = map[string]any{}
	}
	if d.MCPPool == nil || d.Manager == nil {
		reply(p.Name, "not_found", nil, &appRPCError{rpcMethodNotFound, "tool not available to this app"})
		return
	}
	ctx := c.Request.Context()
	owner := meta.UserID
	if _, ok := d.MCPPool.AppTool(call.Server, p.Name); !ok {
		// AppTool knows a server's tools only after a listing: list once.
		_ = d.MCPPool.ListAppTools(ctx, call.Server, owner)
		if _, ok := d.MCPPool.AppTool(call.Server, p.Name); !ok {
			reply(p.Name, "not_found", nil, &appRPCError{rpcMethodNotFound, "tool not available to this app"})
			return
		}
	}
	if allowed, reason := d.Manager.CheckAppToolCall(ctx, meta.ID, call.Server, p.Name, p.Arguments); !allowed {
		reply(p.Name, "denied", nil, &appRPCError{rpcDenied, "Denied: " + reason})
		return
	}
	res, err := d.MCPPool.CallAppTool(ctx, call.Server, owner, p.Name, p.Arguments)
	if err != nil {
		logAppError(meta.ID, call.Server, "tools/call "+p.Name, err)
		reply(p.Name, "error", nil, &appRPCError{rpcInternalError, appMCPError})
		return
	}
	var resMap map[string]any
	if raw, err := json.Marshal(res); err == nil {
		_ = json.Unmarshal(raw, &resMap)
	}
	if blocked, reason := d.Manager.RunAppPostHooks(ctx, meta.ID, call.Server, p.Name, p.Arguments, resMap); blocked {
		reply(p.Name, "blocked", &gomcp.CallToolResult{
			Content: []gomcp.Content{&gomcp.TextContent{Text: "[BLOCKED BY HOOK] " + reason}},
			IsError: true,
		}, nil)
		return
	}
	reply(p.Name, "ok", res, nil)
}

// handleAppContext serves POST /api/sessions/:id/apps/context {call, text}:
// the View's model context (last one wins per session and call).
func handleAppContext(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Call string `json:"call"`
			Text string `json:"text"`
		}
		if !readAppBody(c, &req) {
			return
		}
		meta, call, ok := loadViewCall(c, d, req.Call, true)
		if !ok {
			return
		}
		// Same per-(session, call) budget as the rpc route.
		if !d.Apps.allow(meta.ID + "\x00" + req.Call) {
			c.JSON(http.StatusTooManyRequests, gin.H{"error": "too many requests"})
			return
		}
		if d.Manager != nil && d.Manager.Infra() != nil {
			d.Manager.Infra().AppContext.Set(meta.ID, req.Call, call.Server, req.Text)
		}
		c.Status(http.StatusNoContent)
	}
}

// appCallFilesOf returns the stored-call stems (UIRef.File) of the UI calls
// recorded in turns, sub-agent calls included: the app-context keys a rewind
// past those turns drops.
func appCallFilesOf(turns []sessions.ConversationTurn) []string {
	var out []string
	var walk func([]sessions.ToolCallRecord)
	walk = func(recs []sessions.ToolCallRecord) {
		for _, r := range recs {
			if len(r.UI) > 0 {
				var ref mcpcfg.UIRef
				if json.Unmarshal(r.UI, &ref) == nil && ref.File != "" {
					out = append(out, ref.File)
				}
			}
			walk(r.Children)
		}
	}
	for _, t := range turns {
		walk(t.Tools)
	}
	return out
}
