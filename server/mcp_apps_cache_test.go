package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	mcpcfg "github.com/blouargant/omnis/internal/mcp"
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
