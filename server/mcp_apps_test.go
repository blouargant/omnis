package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	gomcp "github.com/modelcontextprotocol/go-sdk/mcp"

	toolkitagent "github.com/blouargant/omnis/agent"
	"github.com/blouargant/omnis/core/events"
	"github.com/blouargant/omnis/core/permissions"
	"github.com/blouargant/omnis/internal/askuser"
	mcpcfg "github.com/blouargant/omnis/internal/mcp"
	"github.com/blouargant/omnis/internal/sessions"
)

const appShowURI = "ui://app/show.html"

type emptyArgs struct{}

// newFakeAppServer is an MCP server with a UI tool, an app-only tool, a
// model-only tool, and three resources (a good view, a wrong MIME type, a too
// large page).
func newFakeAppServer(t *testing.T, prefix string) *gomcp.Server {
	t.Helper()
	srv := gomcp.NewServer(&gomcp.Implementation{Name: "fake-" + prefix, Version: "0"}, nil)
	ui := func(m map[string]any) gomcp.Meta { return gomcp.Meta{"ui": m} }
	text := func(s string) *gomcp.CallToolResult {
		return &gomcp.CallToolResult{Content: []gomcp.Content{&gomcp.TextContent{Text: s}}}
	}
	gomcp.AddTool(srv, &gomcp.Tool{Name: prefix + "show", Meta: ui(map[string]any{"resourceUri": appShowURI})},
		func(context.Context, *gomcp.CallToolRequest, emptyArgs) (*gomcp.CallToolResult, any, error) {
			return text("shown"), nil, nil
		})
	gomcp.AddTool(srv, &gomcp.Tool{Name: prefix + "refresh", Meta: ui(map[string]any{"visibility": []any{"app"}})},
		func(context.Context, *gomcp.CallToolRequest, emptyArgs) (*gomcp.CallToolResult, any, error) {
			return text("refreshed"), nil, nil
		})
	// An app-only tool whose call fails at the protocol level (raw handler
	// error ⇒ a JSON-RPC error, not an isError result).
	srv.AddTool(&gomcp.Tool{Name: prefix + "boom", InputSchema: json.RawMessage(`{"type":"object"}`),
		Meta: ui(map[string]any{"visibility": []any{"app"}})},
		func(context.Context, *gomcp.CallToolRequest) (*gomcp.CallToolResult, error) {
			return nil, errors.New("backend down token=sk-SECRET-99")
		})
	gomcp.AddTool(srv, &gomcp.Tool{Name: prefix + "secret", Meta: ui(map[string]any{"visibility": []any{"model"}})},
		func(context.Context, *gomcp.CallToolRequest, emptyArgs) (*gomcp.CallToolResult, any, error) {
			return text("secret"), nil, nil
		})
	res := func(uri, mime, body string, meta gomcp.Meta) {
		srv.AddResource(&gomcp.Resource{URI: uri, Name: uri, MIMEType: mime},
			func(context.Context, *gomcp.ReadResourceRequest) (*gomcp.ReadResourceResult, error) {
				return &gomcp.ReadResourceResult{Contents: []*gomcp.ResourceContents{{URI: uri, MIMEType: mime, Text: body, Meta: meta}}}, nil
			})
	}
	res(appShowURI, mcpcfg.AppMimeType, "<p>hi</p>", gomcp.Meta{"ui": map[string]any{
		"csp":           map[string]any{"connectDomains": []any{"https://api.example.com"}},
		"permissions":   map[string]any{"camera": map[string]any{}, "clipboardWrite": map[string]any{}},
		"prefersBorder": true,
	}})
	res("ui://app/plain.html", "text/html", "<p>x</p>", nil)
	srv.AddResource(&gomcp.Resource{URI: "ui://app/fail.html", Name: "fail", MIMEType: mcpcfg.AppMimeType},
		func(context.Context, *gomcp.ReadResourceRequest) (*gomcp.ReadResourceResult, error) {
			return nil, errors.New("backend refused token=sk-SECRET-42")
		})
	res("ui://app/big.html", mcpcfg.AppMimeType, strings.Repeat("a", mcpcfg.UIMaxHTMLBytes+1), nil)
	return srv
}

type appsFixture struct {
	t      *testing.T
	engine http.Handler
	deps   serverDeps
	reg    *sessions.Registry
	sid    string
	infra  *toolkitagent.Infrastructure

	mu     sync.Mutex
	events []map[string]any
	asked  int
}

// newAppsFixture mounts servers "app" and "other" in a real pool and builds a
// Manager whose default squad gate uses perms. The ask-user registry denies
// every card.
func newAppsFixture(t *testing.T, perms string) *appsFixture {
	t.Helper()
	t.Setenv("OMNIS_HOME", t.TempDir())
	bashCwd = newBashCwdStore()
	prev := mcpcfg.AppsEnabled()
	mcpcfg.EnableApps(true)
	t.Cleanup(func() { mcpcfg.EnableApps(prev) })

	pool := mcpcfg.NewPool(nil)
	for _, name := range []string{"app", "other"} {
		prefix := ""
		if name == "other" {
			prefix = "o"
		}
		srv := newFakeAppServer(t, prefix)
		hs := httptest.NewServer(gomcp.NewStreamableHTTPHandler(func(*http.Request) *gomcp.Server { return srv }, nil))
		t.Cleanup(hs.Close)
		h, err := pool.Acquire(mcpcfg.Server{Name: name, Type: "http", URL: hs.URL}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			pool.Release(h)
			if c, ok := h.Toolset.(interface{ Close() error }); ok {
				_ = c.Close()
			}
		})
	}

	f := &appsFixture{t: t}
	path := filepath.Join(t.TempDir(), "permissions.json")
	if err := os.WriteFile(path, []byte(perms), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := permissions.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	var ask *askuser.Registry
	ask = askuser.NewRegistry(askuser.WithNotify(func(q askuser.Question) {
		f.mu.Lock()
		f.asked++
		f.mu.Unlock()
		go func() { _ = ask.Resolve(q.SessionID, q.ID, askuser.Answer{Selected: []string{q.Choices[0]}}) }()
	}))
	modes := permissions.NewModeStore()
	gate, err := permissions.NewGate(permissions.PluginConfig{
		Source: &permissions.Static{C: cfg}, Asker: toolkitagent.NewAskUserPermissionAsker(ask), Modes: modes,
	})
	if err != nil {
		t.Fatal(err)
	}
	bus := events.NewBus()
	bus.On(events.EventAppRPC, func(_ string, p map[string]any) {
		f.mu.Lock()
		f.events = append(f.events, p)
		f.mu.Unlock()
	})
	f.infra = &toolkitagent.Infrastructure{
		Bus: bus, AskUserRegistry: ask, PermModes: modes, MCPPool: pool,
		AppContext: toolkitagent.NewAppContextStore(),
	}
	inst := &toolkitagent.Instance{Generation: 1, DefaultName: toolkitagent.DefaultSquadName,
		Squads: map[string]*toolkitagent.SquadInstance{
			toolkitagent.DefaultSquadName: {Name: toolkitagent.DefaultSquadName, PermGate: gate, PermSource: gate.Source},
		}}
	mgr := toolkitagent.NewManager(f.infra, inst)
	f.reg = sessions.NewEmptyRegistry()
	f.deps = serverDeps{
		Registry: f.reg, Manager: mgr, MCPPool: pool, EventBus: bus,
		RunGuard: newSessionRunGuard(), PushEvents: newSessionPushBroadcaster(),
		LiveTurns: newLiveTurnRegistry(), WebDir: t.TempDir(), rootCtx: context.Background(),
	}
	f.engine = newEngine(f.deps)
	m := f.reg.New(toolkitagent.DefaultSquadName)
	f.sid = m.ID
	mgr.Pin(m.ID)
	return f
}

// storeCall writes a stored UI call for the session and returns its stem.
func storeCall(t *testing.T, sid, stem, server, uri, tool string) string {
	t.Helper()
	call := mcpcfg.AppCall{Server: server, ResourceURI: uri, Tool: tool, Args: map[string]any{"q": "x"},
		Result: &gomcp.CallToolResult{Content: []gomcp.Content{&gomcp.TextContent{Text: "shown"}}}}
	data, err := json.Marshal(call)
	if err != nil {
		t.Fatal(err)
	}
	dir := mcpcfg.MediaDir(sid)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, stem+".app.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	return stem
}

func (f *appsFixture) do(method, path, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	f.engine.ServeHTTP(w, req)
	return w
}

func (f *appsFixture) rpc(call, method, params string) map[string]any {
	f.t.Helper()
	body := `{"call":"` + call + `","method":"` + method + `","params":` + params + `}`
	w := f.do(http.MethodPost, "/api/sessions/"+f.sid+"/apps/rpc", body)
	if w.Code != http.StatusOK {
		f.t.Fatalf("rpc %s: %d %s", method, w.Code, w.Body)
	}
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		f.t.Fatal(err)
	}
	return out
}

func rpcErrCode(out map[string]any) float64 {
	e, _ := out["error"].(map[string]any)
	code, _ := e["code"].(float64)
	return code
}

func TestAppResourceRoute(t *testing.T) {
	f := newAppsFixture(t, `{"permissions":{}}`)
	good := storeCall(t, f.sid, "c1", "app", appShowURI, "show")
	w := f.do(http.MethodGet, "/api/sessions/"+f.sid+"/apps/resource?call="+good, "")
	if w.Code != http.StatusOK {
		t.Fatalf("resource: %d %s", w.Code, w.Body)
	}
	var out struct {
		HTML          string              `json:"html"`
		CSP           map[string][]string `json:"csp"`
		Permissions   []string            `json:"permissions"`
		PrefersBorder *bool               `json:"prefers_border"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.HTML != "<p>hi</p>" || len(out.CSP["connect"]) != 1 || out.CSP["connect"][0] != "https://api.example.com" ||
		len(out.Permissions) != 1 || out.Permissions[0] != "clipboardWrite" || out.PrefersBorder == nil || !*out.PrefersBorder {
		t.Fatalf("resource payload: %s", w.Body)
	}
	for _, k := range []string{"connect", "resource", "frame", "base_uri"} {
		if _, ok := out.CSP[k]; !ok {
			t.Fatalf("csp lacks %q: %s", k, w.Body)
		}
	}
	// The server and uri come from the stored call only: query values are ignored.
	w = f.do(http.MethodGet, "/api/sessions/"+f.sid+"/apps/resource?call="+good+"&server=other&uri=ui://app/big.html", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `\u003cp\u003ehi`) {
		t.Fatalf("query server/uri must be ignored: %d %s", w.Code, w.Body)
	}

	for stem, uri := range map[string]string{
		"mime":  "ui://app/plain.html",
		"notui": "https://example.com/x.html",
		"big":   "ui://app/big.html",
	} {
		storeCall(t, f.sid, stem, "app", uri, "show")
		w := f.do(http.MethodGet, "/api/sessions/"+f.sid+"/apps/resource?call="+stem, "")
		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s: want 422, got %d %s", stem, w.Code, w.Body)
		}
		if strings.Contains(w.Body.String(), uri) {
			t.Fatalf("%s: 422 body must be fixed, got %s", stem, w.Body)
		}
	}
	if w := f.do(http.MethodGet, "/api/sessions/"+f.sid+"/apps/resource?call=absent", ""); w.Code != http.StatusNotFound {
		t.Fatalf("unknown call: %d", w.Code)
	}
	if w := f.do(http.MethodGet, "/api/sessions/"+f.sid+"/apps/resource?call=../x", ""); w.Code != http.StatusNotFound {
		t.Fatalf("bad call name: %d", w.Code)
	}

	// The result route returns the stored call.
	w = f.do(http.MethodGet, "/api/sessions/"+f.sid+"/apps/result?call="+good, "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"tool":"show"`) ||
		!strings.Contains(w.Body.String(), `"arguments":{"q":"x"}`) || !strings.Contains(w.Body.String(), "shown") {
		t.Fatalf("result: %d %s", w.Code, w.Body)
	}
}

func TestAppResourceRouteOtherOwner(t *testing.T) {
	r, _, aliceSID, _ := newCookieTestEngine(t)
	storeCall(t, aliceSID, "c1", "app", appShowURI, "show")
	for _, p := range []string{"/apps/resource?call=c1", "/apps/result?call=c1"} {
		if w := doAs(r, "tb", http.MethodGet, "/api/sessions/"+aliceSID+p); w.Code != http.StatusNotFound {
			t.Fatalf("bob reading alice's %s: %d", p, w.Code)
		}
	}
	if w := doWithBody(r, "tb", http.MethodPost, "/api/sessions/"+aliceSID+"/apps/rpc", `{"call":"c1","method":"ping"}`); w.Code != http.StatusNotFound {
		t.Fatalf("bob rpc on alice's session: %d", w.Code)
	}
}

func TestAppRPCRefusesOtherServerAndModelOnlyTool(t *testing.T) {
	f := newAppsFixture(t, `{"permissions":{"defaultMode":"bypassPermissions"}}`)
	call := storeCall(t, f.sid, "c1", "app", appShowURI, "show")

	// An app-only tool of the view's own server works, after a listing the
	// route makes itself (no agent ever listed the server here).
	out := f.rpc(call, "tools/call", `{"name":"refresh","arguments":{}}`)
	res, _ := out["result"].(map[string]any)
	if res == nil || !strings.Contains(mustJSON(t, res), "refreshed") {
		t.Fatalf("app tool: %v", out)
	}
	// A model-only tool, a tool of another server, an unknown tool: -32601.
	for _, name := range []string{"secret", "orefresh", "nope"} {
		if code := rpcErrCode(f.rpc(call, "tools/call", `{"name":"`+name+`"}`)); code != -32601 {
			t.Fatalf("%s: code %v", name, code)
		}
	}
	// Other methods: -32601.
	if code := rpcErrCode(f.rpc(call, "sampling/createMessage", `{}`)); code != -32601 {
		t.Fatalf("unknown method: code %v", code)
	}
	// resources/read of the view's own server.
	out = f.rpc(call, "resources/read", `{"uri":"`+appShowURI+`"}`)
	if !strings.Contains(mustJSON(t, out["result"]), `\u003cp\u003ehi`) {
		t.Fatalf("resources/read: %v", out)
	}
	// Archived ⇒ 409; unknown ⇒ 404.
	f.reg.SetArchived(f.sid, true)
	if w := f.do(http.MethodPost, "/api/sessions/"+f.sid+"/apps/rpc", `{"call":"c1","method":"tools/call","params":{"name":"refresh"}}`); w.Code != http.StatusConflict {
		t.Fatalf("archived: %d", w.Code)
	}
	if w := f.do(http.MethodPost, "/api/sessions/nope/apps/rpc", `{"call":"c1","method":"ping"}`); w.Code != http.StatusNotFound {
		t.Fatalf("unknown session: %d", w.Code)
	}
}

func TestAppServerErrorsStayInTheLog(t *testing.T) {
	f := newAppsFixture(t, `{"permissions":{}}`)
	call := storeCall(t, f.sid, "fail", "app", "ui://app/fail.html", "show")
	w := f.do(http.MethodGet, "/api/sessions/"+f.sid+"/apps/resource?call="+call, "")
	if w.Code != http.StatusBadGateway || strings.Contains(w.Body.String(), "SECRET") || !strings.Contains(w.Body.String(), "MCP server error") {
		t.Fatalf("resource error leaked or wrong: %d %s", w.Code, w.Body)
	}
	good := storeCall(t, f.sid, "c1", "app", appShowURI, "show")
	out := f.rpc(good, "resources/read", `{"uri":"ui://app/fail.html"}`)
	if b := mustJSON(t, out); strings.Contains(b, "SECRET") || !strings.Contains(b, "MCP server error") {
		t.Fatalf("resources/read error leaked or wrong: %s", b)
	}
}

func TestAppToolCallServerErrorStaysInTheLog(t *testing.T) {
	f := newAppsFixture(t, `{"permissions":{"defaultMode":"bypassPermissions"}}`)
	call := storeCall(t, f.sid, "c1", "app", appShowURI, "show")
	out := f.rpc(call, "tools/call", `{"name":"boom","arguments":{}}`)
	b := mustJSON(t, out)
	if rpcErrCode(out) != -32603 || strings.Contains(b, "SECRET") || !strings.Contains(b, "MCP server error") {
		t.Fatalf("tools/call failure leaked or wrong: %s", b)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if n := len(f.events); n == 0 || f.events[n-1]["outcome"] != "error" || f.events[n-1]["tool"] != "boom" {
		t.Fatalf("audit: %v", f.events)
	}
}

func TestAppRPCDenyRule(t *testing.T) {
	f := newAppsFixture(t, `{"permissions":{"defaultMode":"bypassPermissions","deny":["mcp__app__refresh"]}}`)
	call := storeCall(t, f.sid, "c1", "app", appShowURI, "show")
	out := f.rpc(call, "tools/call", `{"name":"refresh","arguments":{}}`)
	e, _ := out["error"].(map[string]any)
	if rpcErrCode(out) != -32000 || !strings.HasPrefix(e["message"].(string), "Denied: ") {
		t.Fatalf("deny rule: %v", out)
	}
}

func TestAppRPCRateLimit(t *testing.T) {
	f := newAppsFixture(t, `{"permissions":{}}`)
	call := storeCall(t, f.sid, "c1", "app", appShowURI, "show")
	body := `{"call":"` + call + `","method":"ping"}`
	for i := 0; i < 10; i++ {
		if w := f.do(http.MethodPost, "/api/sessions/"+f.sid+"/apps/rpc", body); w.Code != http.StatusOK {
			t.Fatalf("request %d: %d %s", i+1, w.Code, w.Body)
		}
	}
	if w := f.do(http.MethodPost, "/api/sessions/"+f.sid+"/apps/rpc", body); w.Code != http.StatusTooManyRequests {
		t.Fatalf("11th request: %d", w.Code)
	}
	// A body over 64 KiB is refused.
	big := `{"call":"` + call + `","method":"ping","params":{"x":"` + strings.Repeat("a", 64<<10) + `"}}`
	if w := f.do(http.MethodPost, "/api/sessions/"+f.sid+"/apps/rpc", big); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("big body: %d", w.Code)
	}
}

func TestAppRPCAuditEvent(t *testing.T) {
	f := newAppsFixture(t, `{"permissions":{"defaultMode":"bypassPermissions","deny":["mcp__app__refresh"]}}`)
	call := storeCall(t, f.sid, "c1", "app", appShowURI, "show")
	f.rpc(call, "tools/call", `{"name":"refresh"}`)
	f.rpc(call, "resources/read", `{"uri":"`+appShowURI+`"}`)
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.events) != 2 {
		t.Fatalf("want 2 audit events, got %v", f.events)
	}
	e := f.events[0]
	if e["session_id"] != f.sid || e["server"] != "app" || e["method"] != "tools/call" || e["tool"] != "refresh" || e["outcome"] != "denied" {
		t.Fatalf("tools/call event: %v", e)
	}
	if e := f.events[1]; e["method"] != "resources/read" || e["outcome"] != "ok" {
		t.Fatalf("resources/read event: %v", e)
	}
}

func TestAppContextRoute(t *testing.T) {
	f := newAppsFixture(t, `{"permissions":{}}`)
	call := storeCall(t, f.sid, "c1", "app", appShowURI, "show")
	w := f.do(http.MethodPost, "/api/sessions/"+f.sid+"/apps/context", `{"call":"`+call+`","text":"the user picked row 3"}`)
	if w.Code != http.StatusNoContent {
		t.Fatalf("context: %d %s", w.Code, w.Body)
	}
	if b := f.infra.AppContext.Block(f.sid); !strings.Contains(b, "row 3") || !strings.Contains(b, "app app") {
		t.Fatalf("context block: %q", b)
	}
}

func TestAppsModeRoute(t *testing.T) {
	f := newAppsFixture(t, `{"permissions":{}}`)
	w := f.do(http.MethodGet, "/api/mcp/apps", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"mode":"sealed"`) {
		t.Fatalf("sealed: %d %s", w.Code, w.Body)
	}
	d := f.deps
	d.Apps = newAppsHost("http://127.0.0.1:8091", "http://127.0.0.1:8080")
	w = httptest.NewRecorder()
	newEngine(d).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/mcp/apps", nil))
	if !strings.Contains(w.Body.String(), `"mode":"proxy"`) || !strings.Contains(w.Body.String(), `"apps_origin":"http://127.0.0.1:8091"`) {
		t.Fatalf("proxy: %s", w.Body)
	}
}

func TestAppsHostServesOnlyProxy(t *testing.T) {
	t.Setenv("OMNIS_HOME", t.TempDir())
	web := t.TempDir()
	for _, n := range []string{"mcp-app-proxy.html", "mcp-app-proxy.js", "app.js", "index.html"} {
		if err := os.WriteFile(filepath.Join(web, n), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	d := serverDeps{Registry: sessions.NewEmptyRegistry(), WebDir: web, rootCtx: context.Background(),
		Apps: newAppsHost("http://apps.example.com:8091", "https://omnis.example.com")}
	h := newEngine(d)
	get := func(host, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = host
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	const apps = "apps.example.com:8091"
	for _, p := range []string{"/api/sessions", "/assets/app.js", "/", "/api/health"} {
		if w := get(apps, p); w.Code != http.StatusNotFound {
			t.Fatalf("apps host %s: %d", p, w.Code)
		}
	}
	w := get(apps, "/mcp-app-proxy.html")
	if w.Code != http.StatusOK {
		t.Fatalf("proxy page: %d", w.Code)
	}
	// Only frame-ancestors: the srcdoc View inherits this page's CSP, so any
	// script-src/default-src here would block every View's inline script.
	csp := w.Header().Get("Content-Security-Policy")
	if csp != "frame-ancestors https://omnis.example.com" || strings.Contains(csp, "script-src") || strings.Contains(csp, "default-src") {
		t.Fatalf("CSP %q", csp)
	}
	if w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("nosniff missing")
	}
	for _, p := range []string{"/api/mcp/oauth/callback", "/oauth/client-metadata.json", "/api/terminal/ws"} {
		if w := get(apps, p); w.Code != http.StatusNotFound {
			t.Fatalf("apps host %s: %d", p, w.Code)
		}
	}
	post := httptest.NewRequest(http.MethodPost, "/mcp-app-proxy.html", nil)
	post.Host = apps
	pw := httptest.NewRecorder()
	h.ServeHTTP(pw, post)
	if pw.Code != http.StatusNotFound {
		t.Fatalf("POST proxy: %d", pw.Code)
	}
	// Host matching ignores case and the scheme's default port.
	for _, tc := range []struct{ origin, host string }{
		{"https://apps.example.com:443", "apps.example.com"},
		{"https://apps.example.com", "APPS.Example.com:443"},
		{"http://apps.example.com:80", "apps.example.com"},
		{"http://Apps.Example.com", "apps.example.com:80"},
	} {
		d2 := d
		d2.Apps = newAppsHost(tc.origin, "https://omnis.example.com")
		req := httptest.NewRequest(http.MethodGet, "/mcp-app-proxy.html", nil)
		req.Host = tc.host
		w := httptest.NewRecorder()
		newEngine(d2).ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s vs host %s: proxy %d", tc.origin, tc.host, w.Code)
		}
		req = httptest.NewRequest(http.MethodGet, "/api/health", nil)
		req.Host = tc.host
		w = httptest.NewRecorder()
		newEngine(d2).ServeHTTP(w, req)
		if w.Code != http.StatusNotFound {
			t.Fatalf("%s vs host %s: api %d", tc.origin, tc.host, w.Code)
		}
	}
	// A reverse proxy that rewrites Host: the forwarded headers still mark the
	// request as the apps host (fail closed on any of them).
	for name, hdr := range map[string][2]string{
		"x-forwarded-host":       {"X-Forwarded-Host", "apps.example.com:8091"},
		"x-forwarded-host list":  {"X-Forwarded-Host", "APPS.example.com:8091, omnis.example.com"},
		"forwarded":              {"Forwarded", "for=1.2.3.4;host=apps.example.com:8091;proto=http"},
		"forwarded quoted, list": {"Forwarded", `host="apps.example.com:8091", host=omnis.example.com`},
	} {
		for _, p := range []string{"/api/health", "/", "/assets/app.js"} {
			req := httptest.NewRequest(http.MethodGet, p, nil)
			req.Host = "omnis.example.com"
			req.Header.Set(hdr[0], hdr[1])
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != http.StatusNotFound {
				t.Fatalf("%s %s: %d", name, p, w.Code)
			}
		}
		req := httptest.NewRequest(http.MethodGet, "/mcp-app-proxy.html", nil)
		req.Host = "omnis.example.com"
		req.Header.Set(hdr[0], hdr[1])
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s proxy page: %d", name, w.Code)
		}
	}
	// Forwarded headers naming another host leave omnis reachable.
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	req.Host = "omnis.example.com"
	req.Header.Set("X-Forwarded-Host", "omnis.example.com")
	req.Header.Set("Forwarded", "host=omnis.example.com")
	fw := httptest.NewRecorder()
	h.ServeHTTP(fw, req)
	if fw.Code != http.StatusOK {
		t.Fatalf("forwarded omnis host: %d", fw.Code)
	}
	// The apps_addr listener serves only the proxy, whatever the Host.
	ah := appsOnlyHandler(d)
	for host, want := range map[string]int{"localhost:8091": 200, "127.0.0.1:8091": 200, "omnis.example.com": 200} {
		req := httptest.NewRequest(http.MethodGet, "/mcp-app-proxy.html", nil)
		req.Host = host
		w := httptest.NewRecorder()
		ah.ServeHTTP(w, req)
		if w.Code != want || w.Header().Get("Content-Security-Policy") != "frame-ancestors https://omnis.example.com" {
			t.Fatalf("apps listener %s: %d %q", host, w.Code, w.Header().Get("Content-Security-Policy"))
		}
		for _, p := range []string{"/api/health", "/", "/assets/app.js", "/api/sessions"} {
			req := httptest.NewRequest(http.MethodGet, p, nil)
			req.Host = host
			w := httptest.NewRecorder()
			ah.ServeHTTP(w, req)
			if w.Code != http.StatusNotFound {
				t.Fatalf("apps listener %s %s: %d", host, p, w.Code)
			}
		}
	}
	if w := get(apps, "/mcp-app-proxy.js"); w.Code != http.StatusOK {
		t.Fatalf("proxy script: %d", w.Code)
	}
	// On omnis's own host the proxy page is not served.
	if w := get("omnis.example.com", "/mcp-app-proxy.html"); w.Code != http.StatusNotFound {
		t.Fatalf("proxy on omnis host: %d", w.Code)
	}
	if w := get("omnis.example.com", "/api/health"); w.Code != http.StatusOK {
		t.Fatalf("omnis host health: %d", w.Code)
	}
}

func TestCheckAppsOrigin(t *testing.T) {
	cases := []struct {
		apps, omnis string
		cookie      bool
		ok          bool
	}{
		{"http://127.0.0.1:8091", "http://127.0.0.1:8080", true, false},
		{"https://apps.example.com", "https://omnis.example.com", true, false},
		{"http://127.0.0.1:8091", "http://127.0.0.1:8080", false, true},
		{"https://apps.other-site.net", "https://omnis.example.com", true, true},
		{"https://omnis.example.com", "https://omnis.example.com", false, false},
		{"ftp://apps.example.net", "https://omnis.example.com", false, false},
		{"https://apps.example.net/path", "https://omnis.example.com", false, false},
		{"https://apps.example.net", "", false, false},
	}
	for _, c := range cases {
		err := checkAppsOrigin(c.apps, c.omnis, c.cookie)
		if (err == nil) != c.ok {
			t.Errorf("checkAppsOrigin(%q, %q, %v) = %v", c.apps, c.omnis, c.cookie, err)
		}
	}
}

func TestToolRecordKeepsUIRef(t *testing.T) {
	var r toolRecorder
	big := strings.Repeat("a", maxRecordedBytes*2)
	args, _ := json.Marshal(map[string]any{"name": "show", "call_id": "c1", "args": map[string]any{"q": big}})
	r.observe("tool_call", args)
	resp, _ := json.Marshal(map[string]any{"call_id": "c1", "name": "show", "response": map[string]any{
		"output": big, "ui": map[string]any{"server": "app", "call_id": "c1", "file": "c1", "tool": "show", "resource_uri": appShowURI},
	}})
	r.observe("tool_result", resp)
	calls := r.take()
	if len(calls) != 1 {
		t.Fatalf("calls: %+v", calls)
	}
	var ui mcpcfg.UIRef
	if err := json.Unmarshal(calls[0].UI, &ui); err != nil || ui.File != "c1" || ui.Server != "app" {
		t.Fatalf("ui ref lost: %s (%v)", calls[0].UI, err)
	}
}

func TestRewindForgetsAppContext(t *testing.T) {
	f := newAppsFixture(t, `{"permissions":{}}`)
	ui := func(file string) json.RawMessage {
		b, _ := json.Marshal(mcpcfg.UIRef{Server: "app", CallID: "c", File: file, Tool: "show"})
		return b
	}
	turn := func(file string) sessions.ConversationTurn {
		return sessions.ConversationTurn{UserText: "u", AssistantText: "a", Tools: []sessions.ToolCallRecord{
			{Name: "agent", Children: []sessions.ToolCallRecord{{Name: "mcp__app__show", UI: ui(file)}}},
		}}
	}
	if err := sessions.SaveConversationFile(f.sid, &sessions.ConversationFile{Turns: []sessions.ConversationTurn{turn("keep"), turn("drop")}}); err != nil {
		t.Fatal(err)
	}
	f.infra.AppContext.Set(f.sid, "keep", "app", "kept context")
	f.infra.AppContext.Set(f.sid, "drop", "app", "dropped context")
	if w := f.do(http.MethodPost, "/api/sessions/"+f.sid+"/rewind", `{"turn_index":1}`); w.Code != http.StatusOK {
		t.Fatalf("rewind: %d %s", w.Code, w.Body)
	}
	b := f.infra.AppContext.Block(f.sid)
	if !strings.Contains(b, "kept context") || strings.Contains(b, "dropped context") {
		t.Fatalf("after rewind: %q", b)
	}
	// Delete forgets the session's app context entirely.
	if w := f.do(http.MethodDelete, "/api/sessions/"+f.sid, ""); w.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", w.Code)
	}
	if b := f.infra.AppContext.Block(f.sid); b != "" {
		t.Fatalf("after delete: %q", b)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
