package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mcpcfg "github.com/blouargant/omnis/internal/mcp"
	"github.com/blouargant/omnis/internal/sessions"
)

func TestAppResourceCacheIsBoundedByCount(t *testing.T) {
	h := newAppsHost("", "")
	base := time.Unix(1000, 0)
	tick := 0
	h.now = func() time.Time { tick++; return base.Add(time.Duration(tick) * time.Millisecond) }
	for i := 0; i < appResourceCacheMax+10; i++ {
		h.store(fmt.Sprintf("k%d", i), mcpcfg.UIResource{HTML: "x"})
	}
	if n := len(h.cache); n != appResourceCacheMax {
		t.Fatalf("cache holds %d entries, want %d", n, appResourceCacheMax)
	}
	if _, ok := h.cached("k0"); ok {
		t.Fatal("the oldest entry should have been evicted")
	}
	if _, ok := h.cached(fmt.Sprintf("k%d", appResourceCacheMax+9)); !ok {
		t.Fatal("the newest entry should be kept")
	}
}

func TestAppResourceCacheIsBoundedByBytes(t *testing.T) {
	h := newAppsHost("", "")
	base := time.Unix(1000, 0)
	tick := 0
	h.now = func() time.Time { tick++; return base.Add(time.Duration(tick) * time.Millisecond) }
	big := strings.Repeat("a", 2<<20) // 2 MiB, the largest page a server may send
	for i := 0; i < 20; i++ {
		h.store(fmt.Sprintf("k%d", i), mcpcfg.UIResource{HTML: big})
	}
	total := 0
	for _, c := range h.cache {
		total += len(c.res.HTML)
	}
	if total > appResourceCacheMaxBytes {
		t.Fatalf("cache holds %d bytes, want ≤ %d", total, appResourceCacheMaxBytes)
	}
	if _, ok := h.cached("k19"); !ok {
		t.Fatal("the newest entry should be kept")
	}
	if _, ok := h.cached("k0"); ok {
		t.Fatal("the oldest entry should have been evicted")
	}
}

// The context route shares the rpc route's per-(session, call) limiter.
func TestAppContextRateLimit(t *testing.T) {
	f := newAppsFixture(t, `{"permissions":{}}`)
	f.deps.Apps = newAppsHost("", "")
	f.deps.Apps.now = func() time.Time { return time.Unix(5000, 0) } // one window
	f.engine = newEngine(f.deps)
	call := storeCall(t, f.sid, "c1", "app", appShowURI, "show")
	body := `{"call":"` + call + `","text":"x"}`
	for i := 0; i < appRPCRate; i++ {
		if w := f.do(http.MethodPost, "/api/sessions/"+f.sid+"/apps/context", body); w.Code != http.StatusNoContent {
			t.Fatalf("request %d: %d %s", i+1, w.Code, w.Body)
		}
	}
	if w := f.do(http.MethodPost, "/api/sessions/"+f.sid+"/apps/context", body); w.Code != http.StatusTooManyRequests {
		t.Fatalf("request over the rate: %d", w.Code)
	}
	// the budget is shared with rpc for the same View
	if w := f.do(http.MethodPost, "/api/sessions/"+f.sid+"/apps/rpc", `{"call":"`+call+`","method":"ping"}`); w.Code != http.StatusTooManyRequests {
		t.Fatalf("rpc after the context budget: %d", w.Code)
	}
}

// R18: with a base_path, the card still loads <apps_origin>/mcp-app-proxy.html
// at the root, so both the main engine (apps Host) and the apps_addr listener
// serve the proxy page and its script at the root path.
func TestAppsProxyAtRootWithBasePath(t *testing.T) {
	t.Setenv("OMNIS_HOME", t.TempDir())
	web := t.TempDir()
	for _, n := range []string{"mcp-app-proxy.html", "mcp-app-proxy.js", "app.js", "index.html"} {
		if err := os.WriteFile(filepath.Join(web, n), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	d := serverDeps{Registry: sessions.NewEmptyRegistry(), WebDir: web, rootCtx: context.Background(),
		BasePath: "/omnis",
		Apps:     newAppsHost("http://apps.example.com:8091", "https://omnis.example.com")}
	for name, h := range map[string]http.Handler{"engine": newEngine(d), "apps_addr": appsOnlyHandler(d)} {
		get := func(path string) *httptest.ResponseRecorder {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Host = "apps.example.com:8091"
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			return w
		}
		for _, p := range []string{"/mcp-app-proxy.html", "/mcp-app-proxy.js"} {
			w := get(p)
			if w.Code != http.StatusOK || w.Header().Get("Content-Security-Policy") != "frame-ancestors https://omnis.example.com" {
				t.Fatalf("%s %s: %d %q", name, p, w.Code, w.Header().Get("Content-Security-Policy"))
			}
		}
		for _, p := range []string{"/omnis/mcp-app-proxy.html", "/omnis/api/health", "/omnis/", "/api/health"} {
			if w := get(p); w.Code != http.StatusNotFound {
				t.Fatalf("%s %s: %d", name, p, w.Code)
			}
		}
	}
	// omnis's own host never serves the proxy page (neither path).
	h := newEngine(d)
	for _, p := range []string{"/mcp-app-proxy.html", "/omnis/mcp-app-proxy.html"} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		req.Host = "omnis.example.com"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code == http.StatusOK && strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors") {
			t.Fatalf("omnis host served the proxy at %s", p)
		}
	}
}
