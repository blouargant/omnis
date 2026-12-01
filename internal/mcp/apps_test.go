package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/adk/v2/tool"
)

// withApps turns the MCP Apps extension on for the test.
func withApps(t *testing.T, on bool) {
	t.Helper()
	prev := AppsEnabled()
	EnableApps(on)
	t.Cleanup(func() { EnableApps(prev) })
}

// capsRecorder keeps the client capabilities each tool call carried.
type capsRecorder struct {
	mu   sync.Mutex
	caps []*mcp.ClientCapabilities
}

func (c *capsRecorder) add(v *mcp.ClientCapabilities) {
	c.mu.Lock()
	c.caps = append(c.caps, v)
	c.mu.Unlock()
}

func (c *capsRecorder) last(t *testing.T) *mcp.ClientCapabilities {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.caps) == 0 {
		t.Fatal("no call recorded")
	}
	return c.caps[len(c.caps)-1]
}

type showIn struct {
	Q string `json:"q,omitempty"`
}

const showURI = "ui://srv/show.html"

// newAppServer is an MCP server with UI tools and UI resources.
func newAppServer(t *testing.T, rec *capsRecorder, huge bool) *mcp.Server {
	t.Helper()
	srv := newTestServer(nil)
	uiMeta := func(m map[string]any) mcp.Meta { return mcp.Meta{"ui": m} }
	mcp.AddTool(srv, &mcp.Tool{Name: "show", Description: "shows", Meta: uiMeta(map[string]any{"resourceUri": showURI})},
		func(_ context.Context, req *mcp.CallToolRequest, in showIn) (*mcp.CallToolResult, any, error) {
			if rec != nil {
				rec.add(req.ClientCapabilities())
			}
			content := []mcp.Content{&mcp.TextContent{Text: "shown " + in.Q}}
			if huge {
				content = append(content, &mcp.ImageContent{MIMEType: "image/png", Data: make([]byte, 2<<20)})
			}
			return &mcp.CallToolResult{Content: content, StructuredContent: map[string]any{"q": in.Q}}, nil, nil
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "refresh", Description: "app only " + strings.Repeat("long text ", 400),
		Meta: uiMeta(map[string]any{"resourceUri": showURI, "visibility": []any{"app"}})},
		func(context.Context, *mcp.CallToolRequest, emptyIn) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "refreshed"}}}, nil, nil
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "secret_model", Meta: uiMeta(map[string]any{"visibility": []any{"model"}})},
		func(context.Context, *mcp.CallToolRequest, emptyIn) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "m"}}}, nil, nil
		})
	html := func(uri, mime, body string, meta mcp.Meta) {
		srv.AddResource(&mcp.Resource{URI: uri, Name: uri, MIMEType: mime},
			func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
				return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: uri, MIMEType: mime, Text: body, Meta: meta}}}, nil
			})
	}
	html(showURI, AppMimeType, "<p>hi</p>", mcp.Meta{"ui": map[string]any{
		"csp": map[string]any{
			"connectDomains":  []any{"https://api.example.com", "javascript:x", "*", "http://evil.com", "http://localhost:3000"},
			"resourceDomains": []any{"https://*.cdn.example.com", "https://cdn.example.com/path"},
			"frameDomains":    []any{"https://youtube.com"},
			"baseUriDomains":  []any{"'self'"},
		},
		"permissions":   map[string]any{"clipboardWrite": map[string]any{}, "camera": map[string]any{}},
		"prefersBorder": true,
	}})
	html("ui://srv/plain.html", "text/html", "<p>x</p>", nil)
	html("ui://srv/big.html", AppMimeType, strings.Repeat("a", UIMaxHTMLBytes+1), nil)
	return srv
}

// appPool mounts srv over HTTP as server "app".
func appPool(t *testing.T, srv *mcp.Server, apps *bool) (*Pool, *Handle) {
	t.Helper()
	hs := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil))
	t.Cleanup(hs.Close)
	pool := NewPool(nil)
	h, err := pool.Acquire(Server{Name: "app", Type: "http", URL: hs.URL, Apps: apps}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Toolset.(interface{ Close() error }).Close() })
	return pool, h
}

func listNames(tools []tool.Tool) []string {
	var out []string
	for _, tl := range tools {
		out = append(out, tl.Name())
	}
	return out
}

func TestCapabilityAdvertisedOnlyWhenEnabled(t *testing.T) {
	want := map[string]any{"mimeTypes": []any{AppMimeType}}
	for _, on := range []bool{true, false} {
		withApps(t, on)
		ctx := testCtx(t)
		rec := &capsRecorder{}

		// The pool's client (HTTP).
		_, h := appPool(t, newAppServer(t, rec, false), nil)
		tools, err := h.Toolset.Tools(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := findTool(t, tools, "show").Run(ctx, map[string]any{}); err != nil {
			t.Fatal(err)
		}
		// The toolset's fallback client (in memory).
		ts, _ := toolsetFor(t, newAppServer(t, rec, false))
		tools2, err := ts.Tools(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := findTool(t, tools2, "show").Run(ctx, map[string]any{}); err != nil {
			t.Fatal(err)
		}
		rec.mu.Lock()
		caps := append([]*mcp.ClientCapabilities(nil), rec.caps...)
		rec.mu.Unlock()
		if len(caps) != 2 {
			t.Fatalf("calls = %d", len(caps))
		}
		for i, c := range caps {
			var got any
			if c != nil {
				got = c.Extensions[AppsExtension]
			}
			raw, _ := json.Marshal(got)
			var norm any
			_ = json.Unmarshal(raw, &norm)
			if on && !reflect.DeepEqual(norm, want) {
				t.Fatalf("on, client %d: extension = %#v", i, got)
			}
			if !on && got != nil {
				t.Fatalf("off, client %d: extension advertised: %#v", i, got)
			}
			if c == nil || !c.Roots.ListChanged {
				t.Fatalf("client %d: default roots capability lost: %+v", i, c)
			}
		}
	}
}

func TestStatelessCallAdvertisesApps(t *testing.T) {
	withApps(t, false)
	if got := statelessExtensions(EventsExtension); !reflect.DeepEqual(got, map[string]any{EventsExtension: map[string]any{}}) {
		t.Fatalf("off: %#v", got)
	}
	withApps(t, true)
	got := statelessExtensions(EventsExtension)
	if _, ok := got[EventsExtension]; !ok {
		t.Fatalf("on: events extension lost: %#v", got)
	}
	if !reflect.DeepEqual(got[AppsExtension], map[string]any{"mimeTypes": []string{AppMimeType}}) {
		t.Fatalf("on: apps extension = %#v", got[AppsExtension])
	}
}

func TestToolUIMetaParsed(t *testing.T) {
	cases := []struct {
		name    string
		meta    mcp.Meta
		uri     string
		model   bool
		app     bool
		visible []string
	}{
		{"kept", mcp.Meta{"ui": map[string]any{"resourceUri": "ui://s/a"}}, "ui://s/a", true, true, []string{"model", "app"}},
		{"not ui scheme", mcp.Meta{"ui": map[string]any{"resourceUri": "https://x/a"}}, "", true, true, []string{"model", "app"}},
		{"flat key ignored", mcp.Meta{"ui/resourceUri": "ui://s/a"}, "", true, true, []string{"model", "app"}},
		{"app only", mcp.Meta{"ui": map[string]any{"resourceUri": "ui://s/a", "visibility": []any{"app"}}}, "ui://s/a", false, true, []string{"app"}},
		{"model only", mcp.Meta{"ui": map[string]any{"visibility": []any{"model"}}}, "", true, false, []string{"model"}},
		{"no meta", nil, "", true, true, []string{"model", "app"}},
	}
	for _, c := range cases {
		got := parseToolUI("srv", &mcp.Tool{Name: "t", Meta: c.meta})
		if got.ResourceURI != c.uri || got.modelVisible() != c.model || got.appVisible() != c.app || !reflect.DeepEqual(got.Visibility, c.visible) {
			t.Errorf("%s: got %+v (model=%v app=%v)", c.name, got, got.modelVisible(), got.appVisible())
		}
	}
}

func TestAppOnlyToolHiddenFromModel(t *testing.T) {
	withApps(t, true)
	ctx := testCtx(t)
	pool, h := appPool(t, newAppServer(t, nil, false), nil)
	tools, err := h.Toolset.Tools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	names := listNames(tools)
	if strings.Contains(strings.Join(names, ","), "refresh") {
		t.Fatalf("app-only tool listed to the model: %v", names)
	}
	if !strings.Contains(strings.Join(names, ","), "show") || !strings.Contains(strings.Join(names, ","), "secret_model") {
		t.Fatalf("model tools missing: %v", names)
	}
	if tl, ok := pool.AppTool("app", "refresh"); !ok || tl.Name != "refresh" {
		t.Fatalf("AppTool(refresh) = %v, %v", tl, ok)
	}
	if _, ok := pool.AppTool("app", "show"); !ok {
		t.Fatal("AppTool(show) = false; default visibility includes app")
	}
	if _, ok := pool.AppTool("app", "secret_model"); ok {
		t.Fatal("AppTool(secret_model) = true for a model-only tool")
	}
	if _, ok := pool.AppTool("other", "refresh"); ok {
		t.Fatal("AppTool on an unknown server")
	}
	res, err := pool.CallAppTool(ctx, "app", "", "refresh", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if tc, ok := res.Content[0].(*mcp.TextContent); !ok || tc.Text != "refreshed" {
		t.Fatalf("CallAppTool content = %#v", res.Content)
	}
	if _, err := pool.CallAppTool(ctx, "app", "", "secret_model", nil); err == nil {
		t.Fatal("CallAppTool ran a model-only tool")
	}
}

func TestAppOnlyToolHiddenWhenAppsOff(t *testing.T) {
	withApps(t, false)
	ctx := testCtx(t)
	pool, h := appPool(t, newAppServer(t, nil, false), nil)
	tools, err := h.Toolset.Tools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(listNames(tools), ","), "refresh") {
		t.Fatal("app-only tool listed to the model with apps off")
	}
	if _, ok := pool.AppTool("app", "refresh"); ok {
		t.Fatal("AppTool true with apps off")
	}
	res, err := findTool(t, tools, "show").Run(ctx, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := res[UIKey]; ok {
		t.Fatal("ui key with apps off")
	}
}

func TestUIResultStoredAndStripped(t *testing.T) {
	withApps(t, true)
	ctx := testCtx(t)
	ctx.callID = "call-7"
	_, h := appPool(t, newAppServer(t, nil, false), nil)
	tools, err := h.Toolset.Tools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	out, err := findTool(t, tools, "show").Run(ctx, map[string]any{"q": "x"})
	if err != nil {
		t.Fatal(err)
	}
	want := UIRef{Server: "app", ResourceURI: showURI, Tool: "show", CallID: "call-7", File: "call-7"}
	if out[UIKey] != want {
		t.Fatalf("ui = %#v", out[UIKey])
	}
	call, err := LoadAppCall("sess-1", want.File)
	if err != nil {
		t.Fatal(err)
	}
	if call.Tool != "show" || call.Args["q"] != "x" {
		t.Fatalf("stored call = %+v", call)
	}
	if tc, ok := call.Result.Content[0].(*mcp.TextContent); !ok || tc.Text != "shown x" {
		t.Fatalf("stored content = %#v", call.Result.Content)
	}
	if sc, ok := call.Result.StructuredContent.(map[string]any); !ok || sc["q"] != "x" {
		t.Fatalf("stored structured = %#v", call.Result.StructuredContent)
	}
	if _, err := LoadAppCall("sess-1", "nope"); err == nil {
		t.Fatal("LoadAppCall of an unknown call")
	}
}

func TestUIResultOverCapStoresTextOnly(t *testing.T) {
	withApps(t, true)
	ctx := testCtx(t)
	ctx.callID = "call-big"
	_, h := appPool(t, newAppServer(t, nil, true), nil)
	tools, err := h.Toolset.Tools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	out, err := findTool(t, tools, "show").Run(ctx, map[string]any{"q": "y"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := out[UIKey]; !ok {
		t.Fatal("no ui key")
	}
	path := filepath.Join(MediaDir("sess-1"), "call-big.app.json")
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Size() > AppCallMaxBytes {
		t.Fatalf("stored %d bytes, cap %d", st.Size(), AppCallMaxBytes)
	}
	call, err := LoadAppCall("sess-1", out[UIKey].(UIRef).File)
	if err != nil {
		t.Fatal(err)
	}
	if len(call.Result.Content) != 1 {
		t.Fatalf("content = %d blocks, want the text only", len(call.Result.Content))
	}
	if tc, ok := call.Result.Content[0].(*mcp.TextContent); !ok || tc.Text != "shown y" {
		t.Fatalf("content = %#v", call.Result.Content[0])
	}
}

func TestAppsFalseDisablesUI(t *testing.T) {
	withApps(t, true)
	ctx := testCtx(t)
	ctx.callID = "call-off"
	off := false
	pool, h := appPool(t, newAppServer(t, nil, false), &off)
	tools, err := h.Toolset.Tools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	out, err := findTool(t, tools, "show").Run(ctx, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := out[UIKey]; ok {
		t.Fatal("ui key with apps:false")
	}
	if _, err := os.Stat(filepath.Join(MediaDir("sess-1"), "call-off.app.json")); !os.IsNotExist(err) {
		t.Fatalf("call stored with apps:false: %v", err)
	}
	if _, ok := pool.AppTool("app", "refresh"); ok {
		t.Fatal("AppTool true with apps:false")
	}
	if _, err := pool.CallAppTool(ctx, "app", "", "refresh", nil); err == nil {
		t.Fatal("CallAppTool ran with apps:false")
	}
	if _, err := pool.ReadUIResource(ctx, "app", "", showURI); err == nil {
		t.Fatal("ReadUIResource with apps:false")
	}
}

func TestReadUIResource(t *testing.T) {
	withApps(t, true)
	ctx := testCtx(t)
	pool, _ := appPool(t, newAppServer(t, nil, false), nil)

	res, err := pool.ReadUIResource(ctx, "app", "", showURI)
	if err != nil {
		t.Fatal(err)
	}
	if res.HTML != "<p>hi</p>" {
		t.Fatalf("html = %q", res.HTML)
	}
	wantCSP := CSPDomains{
		Connect:  []string{"https://api.example.com", "http://localhost:3000"},
		Resource: []string{"https://*.cdn.example.com"},
		Frame:    []string{"https://youtube.com"},
	}
	if !reflect.DeepEqual(res.CSP, wantCSP) {
		t.Fatalf("csp = %+v", res.CSP)
	}
	if !reflect.DeepEqual(res.Permissions, []string{"camera", "clipboardWrite"}) {
		t.Fatalf("permissions = %v", res.Permissions)
	}
	if res.PrefersBorder == nil || !*res.PrefersBorder {
		t.Fatalf("prefersBorder = %v", res.PrefersBorder)
	}

	if _, err := pool.ReadUIResource(ctx, "app", "", "ui://srv/plain.html"); !errors.Is(err, ErrNotUIResource) {
		t.Fatalf("mime mismatch: %v", err)
	}
	if _, err := pool.ReadUIResource(ctx, "app", "", "https://x"); !errors.Is(err, ErrNotUIResource) {
		t.Fatalf("https uri: %v", err)
	}
	if _, err := pool.ReadUIResource(ctx, "app", "", "ui://srv/big.html"); !errors.Is(err, ErrUITooLarge) {
		t.Fatalf("too large: %v", err)
	}
	if _, err := pool.ReadUIResource(ctx, "nope", "", showURI); err == nil {
		t.Fatal("unknown server")
	}
}

func TestValidCSPDomain(t *testing.T) {
	good := []string{"https://" + strings.Repeat("a", 63) + ".com", "https://*.a.b", "https://example.com", "https://a.b.example.com:8443", "https://*.example.com",
		"http://localhost", "http://localhost:3000", "http://127.0.0.1:8080", "https://x"}
	bad := []string{"", "*", "javascript:x", "http://evil.com", "https://", "https://a.com/path",
		"https://a.com?x", "'self'", "data:", "https://*", "https://a.*.com", "http://*.localhost",
		"https://a.com:0", "https://a.com:99999", "https://a b.com", "https://user@a.com", "wss://a.com",
		"https://a.com;script-src *", "https://-a.com",
		"https://*.com", "https://*.localhost", "https://" + strings.Repeat("a", 64) + ".com"}
	for _, d := range good {
		if !ValidCSPDomain(d) {
			t.Errorf("ValidCSPDomain(%q) = false", d)
		}
	}
	for _, d := range bad {
		if ValidCSPDomain(d) {
			t.Errorf("ValidCSPDomain(%q) = true", d)
		}
	}
}

func TestConfigKeyIncludesApps(t *testing.T) {
	off := false
	a := Server{Name: "x", Type: "http", URL: "http://h/mcp"}
	b := a
	b.Apps = &off
	if configKey(a) == configKey(b) {
		t.Fatal("apps:false shares the handle of the same server with apps on")
	}
}

func TestSameCallIDKeepsBothViews(t *testing.T) {
	withApps(t, true)
	ctx := testCtx(t)
	ctx.callID = "call_0"
	_, h := appPool(t, newAppServer(t, nil, false), nil)
	tools, err := h.Toolset.Tools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var refs []UIRef
	for _, q := range []string{"a", "b"} {
		out, err := findTool(t, tools, "show").Run(ctx, map[string]any{"q": q})
		if err != nil {
			t.Fatal(err)
		}
		refs = append(refs, out[UIKey].(UIRef))
	}
	if refs[0].CallID != "call_0" || refs[1].CallID != "call_0" {
		t.Fatalf("call ids = %q, %q", refs[0].CallID, refs[1].CallID)
	}
	if refs[0].File == refs[1].File {
		t.Fatalf("both calls stored as %q", refs[0].File)
	}
	for i, q := range []string{"a", "b"} {
		call, err := LoadAppCall("sess-1", refs[i].File)
		if err != nil {
			t.Fatal(err)
		}
		if call.Args["q"] != q {
			t.Fatalf("file %q holds args %v, want q=%s", refs[i].File, call.Args, q)
		}
	}
	for _, bad := range []string{"", "../x", "a/b", "a\\b", ".", "..", "x.app.json"} {
		if _, err := LoadAppCall("sess-1", bad); err == nil {
			t.Errorf("LoadAppCall(%q) accepted", bad)
		}
	}
}

func TestNonUIResourceURILoggedOnce(t *testing.T) {
	var buf strings.Builder
	var mu sync.Mutex
	prevOut, prevFlags := log.Writer(), log.Flags()
	log.SetOutput(writerFunc(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return buf.Write(p) }))
	log.SetFlags(0)
	t.Cleanup(func() { log.SetOutput(prevOut); log.SetFlags(prevFlags) })
	tl := &mcp.Tool{Name: "once", Meta: mcp.Meta{"ui": map[string]any{"resourceUri": "https://x/a"}}}

	withApps(t, false)
	parseToolUI("logsrv", tl)
	mu.Lock()
	if buf.Len() != 0 {
		t.Fatalf("logged with apps off: %q", buf.String())
	}
	mu.Unlock()

	withApps(t, true)
	for range 3 {
		parseToolUI("logsrv", tl)
	}
	parseToolUI("logsrv2", tl)
	mu.Lock()
	defer mu.Unlock()
	if n := strings.Count(buf.String(), "ignoring UI resource"); n != 2 {
		t.Fatalf("logged %d times, want once per (server, tool): %q", n, buf.String())
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }
