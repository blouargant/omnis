// apps.go — the MCP-client side of MCP Apps (SEP-1865, extension
// io.modelcontextprotocol/ui): advertising the extension, reading a tool's UI
// metadata, keeping app-only tools away from the model, storing each UI call's
// arguments and result for the view, and reading UI resources.
package mcp

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blouargant/omnis/core/toolmedia"
)

const (
	// AppsExtension is the MCP Apps extension id.
	AppsExtension = "io.modelcontextprotocol/ui"
	// AppMimeType is the only MIME type of a UI resource omnis renders.
	AppMimeType = "text/html;profile=mcp-app"
	// UIKey is the tool-result key holding the UIRef (stripped from what the
	// model receives, see core/llm).
	UIKey = toolmedia.UIKey

	// UIMaxHTMLBytes is the largest UI resource accepted (2 MiB).
	UIMaxHTMLBytes = 2 << 20
	// AppCallMaxBytes caps a stored <call id>.app.json (1 MiB).
	AppCallMaxBytes = 1 << 20
)

var (
	// ErrNotUIResource: the URI is not ui:// or the content is not an MCP App.
	ErrNotUIResource = errors.New("mcp: not an MCP Apps UI resource")
	// ErrUITooLarge: the UI resource exceeds UIMaxHTMLBytes.
	ErrUITooLarge = errors.New("mcp: UI resource too large")
	// errAppsOff: MCP Apps are off for the host or the server.
	errAppsOff = errors.New("mcp: MCP Apps are disabled for this server")
	// errNotAppTool: the tool is unknown or not visible to apps.
	errNotAppTool = errors.New("mcp: not a tool an app may call")
)

var appsOn atomic.Bool

// EnableApps turns MCP Apps on for every MCP client built afterwards (set
// once at startup by the web server, before any connection is made). Off
// (CLI, TUI, tests) ⇒ nothing is advertised and no tool result carries a view.
func EnableApps(on bool) { appsOn.Store(on) }

// AppsEnabled reports whether MCP Apps are on.
func AppsEnabled() bool { return appsOn.Load() }

// appsOn reports whether the server keeps MCP Apps (apps absent or true).
func (s Server) appsOn() bool { return s.Apps == nil || *s.Apps }

// appsSettings is the extension's advertised settings.
func appsSettings() map[string]any {
	return map[string]any{"mimeTypes": []string{AppMimeType}}
}

// withAppsCapability adds the MCP Apps extension to a client's capabilities
// when apps are on; off, opts is returned unchanged (byte-identical client).
// The SDK's default roots capability is kept.
func withAppsCapability(opts *mcp.ClientOptions) *mcp.ClientOptions {
	if !AppsEnabled() {
		return opts
	}
	o := mcp.ClientOptions{}
	if opts != nil {
		o = *opts
	}
	if o.Capabilities == nil {
		o.Capabilities = &mcp.ClientCapabilities{RootsV2: &mcp.RootCapabilities{ListChanged: true}}
	}
	o.Capabilities.AddExtension(AppsExtension, appsSettings())
	return &o
}

// statelessExtensions is the extensions map a stateless call declares in its
// client capabilities: its own extension, plus MCP Apps when on, so a server
// sees the same client on both paths.
func statelessExtensions(primary string) map[string]any {
	out := map[string]any{primary: map[string]any{}}
	if AppsEnabled() {
		out[AppsExtension] = appsSettings()
	}
	return out
}

// ---- tool metadata ----

// toolUI is a tool's _meta.ui.
type toolUI struct {
	ResourceURI string
	Visibility  []string
}

func (u toolUI) modelVisible() bool { return slices.Contains(u.Visibility, "model") }
func (u toolUI) appVisible() bool   { return slices.Contains(u.Visibility, "app") }

// parseToolUI reads _meta.ui.resourceUri (kept only when ui://) and
// _meta.ui.visibility (default ["model","app"]). The deprecated flat key
// _meta["ui/resourceUri"] is not read.
func parseToolUI(server string, t *mcp.Tool) toolUI {
	out := toolUI{Visibility: []string{"model", "app"}}
	if t == nil {
		return out
	}
	m, _ := t.Meta["ui"].(map[string]any)
	if m == nil {
		return out
	}
	if uri, _ := m["resourceUri"].(string); uri != "" {
		if strings.HasPrefix(uri, "ui://") {
			out.ResourceURI = uri
		} else if AppsEnabled() {
			logBadUIOnce(server, t.Name, uri)
		}
	}
	if raw, ok := m["visibility"]; ok {
		vis := []string{}
		if list, ok := raw.([]any); ok {
			for _, v := range list {
				if s, _ := v.(string); (s == "model" || s == "app") && !slices.Contains(vis, s) {
					vis = append(vis, s)
				}
			}
		}
		out.Visibility = vis
	}
	return out
}

// badUILogged remembers the (server, tool) pairs already logged for a
// non-ui:// resource, so a listing or an AppTool lookup does not log again.
var badUILogged sync.Map

func logBadUIOnce(server, tool, uri string) {
	if _, seen := badUILogged.LoadOrStore(server+"\x00"+tool, true); !seen {
		log.Printf("mcp %s: tool %q: ignoring UI resource %q (not ui://)", server, tool, uri)
	}
}

// ---- the per-server registry of listed tools ----

// recordTools keeps the latest full listing of server (any owner).
func (p *Pool) recordTools(server string, tools []*mcp.Tool) {
	m := make(map[string]*mcp.Tool, len(tools))
	for _, t := range tools {
		if t != nil {
			m[t.Name] = t
		}
	}
	p.appMu.Lock()
	if p.appTools == nil {
		p.appTools = map[string]map[string]*mcp.Tool{}
	}
	p.appTools[server] = m
	p.appMu.Unlock()
}

// newestEntry returns the newest pooled configuration named server.
func (p *Pool) newestEntry(server string) *poolEntry {
	p.mu.Lock()
	defer p.mu.Unlock()
	var best *poolEntry
	for _, e := range p.entries {
		if e.srv.Name == server && (best == nil || cmp.Compare(e.seq, best.seq) > 0) {
			best = e
		}
	}
	return best
}

// ConnectorPermissions returns the normalized `permissions` setting of the
// newest pooled configuration named server ("" automatic, allow, read_only,
// ask). An unknown server reads as "ask" with ok=false.
func (p *Pool) ConnectorPermissions(server string) (perm string, ok bool) {
	e := p.newestEntry(server)
	if e == nil {
		return "ask", false
	}
	return e.srv.effectivePermissions(), true
}

// appEntry returns server's pool entry when MCP Apps are on for it.
func (p *Pool) appEntry(server string) (*poolEntry, error) {
	e := p.newestEntry(server)
	if e == nil {
		return nil, fmt.Errorf("mcp: no server named %q", server)
	}
	if !AppsEnabled() || !e.srv.appsOn() {
		return nil, fmt.Errorf("mcp %s: %w", server, errAppsOff)
	}
	return e, nil
}

// AppTool returns the tool name of server when an app may call it (its
// visibility includes "app"). A model-only tool, an unknown tool or server,
// or apps off for the server ⇒ false.
func (p *Pool) AppTool(server, name string) (*mcp.Tool, bool) {
	if _, err := p.appEntry(server); err != nil {
		return nil, false
	}
	p.appMu.Lock()
	t := p.appTools[server][name]
	p.appMu.Unlock()
	if t == nil || !parseToolUI(server, t).appVisible() {
		return nil, false
	}
	return t, true
}

// ListAppTools lists server's tools once with owner's credential, refreshing
// the registry AppTool reads. AppTool knows a server's tools only after a
// listing, which no agent has made after a restart or for a deferred server:
// a reloaded view calls this before refusing a tool it does not find.
func (p *Pool) ListAppTools(ctx context.Context, server, owner string) error {
	e, err := p.appEntry(server)
	if err != nil {
		return err
	}
	switch {
	case e.handle.oauth != nil:
		return e.handle.oauth.useOwner(ctx, mcpOwner(owner), func(ctx context.Context, set *serverToolset) error {
			_, err := set.listTools(ctx)
			return err
		})
	case e.handle.set != nil:
		_, err := e.handle.set.listTools(ctx)
		return err
	}
	return fmt.Errorf("mcp %s: no session", server)
}

// CallAppTool runs a tools/call for a view, with owner's credential. Only a
// tool AppTool accepts is called.
func (p *Pool) CallAppTool(ctx context.Context, server, owner, tool string, args map[string]any) (*mcp.CallToolResult, error) {
	e, err := p.appEntry(server)
	if err != nil {
		return nil, err
	}
	if _, ok := p.AppTool(server, tool); !ok {
		return nil, fmt.Errorf("mcp %s: %q: %w", server, tool, errNotAppTool)
	}
	if args == nil {
		args = map[string]any{}
	}
	params := &mcp.CallToolParams{Name: tool, Arguments: args}
	switch {
	case e.handle.oauth != nil:
		return e.handle.oauth.callToolAs(ctx, mcpOwner(owner), params)
	case e.handle.set != nil:
		return e.handle.set.callTool(ctx, params)
	}
	return nil, fmt.Errorf("mcp %s: no session", server)
}

// ---- UI resources ----

// CSPDomains are the origins a view may reach, per CSP directive.
type CSPDomains struct {
	Connect  []string `json:"connect,omitempty"`
	Resource []string `json:"resource,omitempty"`
	Frame    []string `json:"frame,omitempty"`
	BaseURI  []string `json:"base_uri,omitempty"`
}

// UIResource is a UI resource read for a view.
type UIResource struct {
	HTML          string
	CSP           CSPDomains
	Permissions   []string
	PrefersBorder *bool
}

// ReadUIResource reads a ui:// resource of server with owner's credential: the
// MIME type must be exactly AppMimeType, the HTML at most UIMaxHTMLBytes, and
// only valid CSP origins (ValidCSPDomain) are kept.
func (p *Pool) ReadUIResource(ctx context.Context, server, owner, uri string) (UIResource, error) {
	if !strings.HasPrefix(uri, "ui://") {
		return UIResource{}, fmt.Errorf("mcp %s: %q: %w", server, uri, ErrNotUIResource)
	}
	e, err := p.appEntry(server)
	if err != nil {
		return UIResource{}, err
	}
	params := &mcp.ReadResourceParams{URI: uri}
	var res *mcp.ReadResourceResult
	switch {
	case e.handle.oauth != nil:
		res, err = e.handle.oauth.readResourceAs(ctx, mcpOwner(owner), params)
	case e.handle.set != nil:
		res, err = e.handle.set.readResource(ctx, params)
	default:
		err = fmt.Errorf("mcp %s: no session", server)
	}
	if err != nil {
		return UIResource{}, err
	}
	if res == nil || len(res.Contents) == 0 || res.Contents[0] == nil {
		return UIResource{}, fmt.Errorf("mcp %s: %q: no content: %w", server, uri, ErrNotUIResource)
	}
	c := res.Contents[0]
	if c.MIMEType != AppMimeType {
		return UIResource{}, fmt.Errorf("mcp %s: %q has MIME type %q: %w", server, uri, c.MIMEType, ErrNotUIResource)
	}
	html := c.Text
	if html == "" && len(c.Blob) > 0 {
		html = string(c.Blob)
	}
	if len(html) > UIMaxHTMLBytes {
		return UIResource{}, fmt.Errorf("mcp %s: %q: %d bytes: %w", server, uri, len(html), ErrUITooLarge)
	}
	out := UIResource{HTML: html}
	meta, _ := c.Meta["ui"].(map[string]any)
	if meta == nil {
		meta, _ = res.Meta["ui"].(map[string]any)
	}
	if meta != nil {
		parseUIResourceMeta(server, uri, meta, &out)
	}
	return out, nil
}

// parseUIResourceMeta reads _meta.ui.csp, permissions and prefersBorder.
func parseUIResourceMeta(server, uri string, meta map[string]any, out *UIResource) {
	if csp, ok := meta["csp"].(map[string]any); ok {
		out.CSP.Connect = cspList(server, uri, csp["connectDomains"])
		out.CSP.Resource = cspList(server, uri, csp["resourceDomains"])
		out.CSP.Frame = cspList(server, uri, csp["frameDomains"])
		out.CSP.BaseURI = cspList(server, uri, csp["baseUriDomains"])
	}
	switch perms := meta["permissions"].(type) {
	case map[string]any:
		for k := range perms {
			out.Permissions = append(out.Permissions, k)
		}
	case []any:
		for _, v := range perms {
			if s, ok := v.(string); ok && s != "" {
				out.Permissions = append(out.Permissions, s)
			}
		}
	}
	slices.Sort(out.Permissions)
	out.Permissions = slices.Compact(out.Permissions)
	if b, ok := meta["prefersBorder"].(bool); ok {
		out.PrefersBorder = &b
	}
}

// cspList keeps the valid origins of a CSP domain list, logging the others.
func cspList(server, uri string, v any) []string {
	list, _ := v.([]any)
	var out []string
	for _, item := range list {
		d, _ := item.(string)
		if ValidCSPDomain(d) {
			out = append(out, d)
		} else {
			log.Printf("mcp %s: UI resource %q: dropping CSP domain %q", server, uri, d)
		}
	}
	return out
}

var cspLabelRE = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?$`)

// ValidCSPDomain reports whether d is an origin a view may name in its CSP:
// https://host[:port] (host optionally led by "*."), or
// http://localhost|127.0.0.1[:port]. Anything else (a path, a scheme keyword,
// a bare "*", another scheme) is false.
func ValidCSPDomain(d string) bool {
	var rest string
	secure := false
	switch {
	case strings.HasPrefix(d, "https://"):
		rest, secure = strings.TrimPrefix(d, "https://"), true
	case strings.HasPrefix(d, "http://"):
		rest = strings.TrimPrefix(d, "http://")
	default:
		return false
	}
	host, port, hasPort := strings.Cut(rest, ":")
	if hasPort {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
			return false
		}
	}
	if !secure {
		return host == "localhost" || host == "127.0.0.1"
	}
	host, wild := strings.CutPrefix(host, "*.")
	if host == "" {
		return false
	}
	labels := strings.Split(host, ".")
	if wild && len(labels) < 2 { // *.com, *.localhost: a whole namespace
		return false
	}
	for _, label := range labels {
		if len(label) > 63 || !cspLabelRE.MatchString(label) {
			return false
		}
	}
	return true
}

// ---- stored call data ----

// UIRef is the tool-result value under UIKey: which view a call shows.
type UIRef struct {
	Server      string `json:"server"`
	ResourceURI string `json:"resource_uri"`
	Tool        string `json:"tool"`
	CallID      string `json:"call_id"`
	// File is the stem of the stored call data (LoadAppCall's key): the
	// sanitised call id, suffixed -2, -3, … when a server reused the id.
	File string `json:"file"`
}

// AppCall is one UI tool call as stored for its view:
// <MediaDir(session)>/<call id>.app.json (<call id>-2.app.json, … when a
// server reused the id; UIRef.File names it).
type AppCall struct {
	Server      string              `json:"server,omitempty"`
	ResourceURI string              `json:"resource_uri,omitempty"`
	Tool        string              `json:"tool"`
	Args        map[string]any      `json:"args"`
	Result      *mcp.CallToolResult `json:"result"`
}

const appCallExt = ".app.json"

// appCallStemRE is the charset of a stored call's stem (sanitiseName's, plus
// the -N collision suffix).
var appCallStemRE = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// LoadAppCall reads a stored UI call by its file stem (UIRef.File).
func LoadAppCall(sessionID, file string) (*AppCall, error) {
	if !appCallStemRE.MatchString(file) {
		return nil, fmt.Errorf("mcp: invalid stored app call name %q", file)
	}
	data, err := os.ReadFile(filepath.Join(MediaDir(sessionID), file+appCallExt))
	if err != nil {
		return nil, err
	}
	var c AppCall
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("mcp: stored app call %q: %w", file, err)
	}
	return &c, nil
}

// saveAppCall stores a UI call's arguments and full result and returns its
// UIRef. Over AppCallMaxBytes only the text content is kept (logged). A call
// with no id, or a write failure, yields no view.
func saveAppCall(sessionID, callID, server, tool, uri string, args any, res *mcp.CallToolResult) (UIRef, bool) {
	if callID == "" || res == nil {
		return UIRef{}, false
	}
	call := AppCall{Server: server, ResourceURI: uri, Tool: tool, Args: argsMap(args), Result: res}
	data, err := json.Marshal(call)
	if err == nil && len(data) > AppCallMaxBytes {
		log.Printf("mcp %s: tool %q call %s: result of %d bytes over %d, the view gets its text only", server, tool, callID, len(data), AppCallMaxBytes)
		var texts []mcp.Content
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok && tc != nil {
				texts = append(texts, tc)
			}
		}
		call.Result = &mcp.CallToolResult{Content: texts, IsError: res.IsError}
		data, err = json.Marshal(call)
		if err == nil && len(data) > AppCallMaxBytes {
			err = fmt.Errorf("text content alone is %d bytes", len(data))
		}
	}
	// A new file per call, never replacing one: some backends reuse call
	// ids (call_0) across turns, and an earlier view must keep its data.
	var file string
	if err == nil {
		dir := MediaDir(sessionID)
		if err = os.MkdirAll(dir, 0o755); err == nil {
			file, _, err = writeNewFile(dir, sanitiseName(callID), appCallExt, data)
		}
	}
	if err != nil {
		log.Printf("mcp %s: tool %q call %s: not storing the view's data: %v", server, tool, callID, err)
		return UIRef{}, false
	}
	return UIRef{Server: server, ResourceURI: uri, Tool: tool, CallID: callID, File: strings.TrimSuffix(file, appCallExt)}, true
}

// argsMap returns the call's arguments as a map.
func argsMap(args any) map[string]any {
	if m, ok := args.(map[string]any); ok {
		return m
	}
	out := map[string]any{}
	if args == nil {
		return out
	}
	if raw, err := json.Marshal(args); err == nil {
		_ = json.Unmarshal(raw, &out)
	}
	return out
}
