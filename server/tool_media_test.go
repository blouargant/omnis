package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blouargant/omnis/core/toolmedia"
	"github.com/blouargant/omnis/internal/mcp"
	"github.com/blouargant/omnis/internal/sessions"
)

func toolMediaEngine(t *testing.T) (http.Handler, string) {
	t.Helper()
	t.Setenv("OMNIS_HOME", t.TempDir())
	reg := sessions.NewEmptyRegistry()
	m := reg.New("default")
	return newEngine(serverDeps{Registry: reg, rootCtx: context.Background()}), m.ID
}

func writeToolMedia(t *testing.T, sid, name string, data []byte) string {
	t.Helper()
	dir := mcp.MediaDir(sid)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func getPath(h http.Handler, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func TestToolMediaRouteServesFile(t *testing.T) {
	h, sid := toolMediaEngine(t)
	png := []byte("\x89PNG\r\n\x1a\nfake")
	writeToolMedia(t, sid, "call1-image-1.png", png)
	writeToolMedia(t, sid, "call1-audio-1.wav", []byte("RIFFfake"))

	rec := getPath(h, "/api/sessions/"+sid+"/media/call1-image-1.png")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/png" {
		t.Fatalf("content type %q", ct)
	}
	if rec.Body.String() != string(png) {
		t.Fatalf("body %q", rec.Body)
	}
	if v := rec.Header().Get("X-Content-Type-Options"); v != "nosniff" {
		t.Fatalf("X-Content-Type-Options %q", v)
	}
	if v := rec.Header().Get("Content-Security-Policy"); v != "default-src 'none'; sandbox" {
		t.Fatalf("Content-Security-Policy %q", v)
	}
	rec = getPath(h, "/api/sessions/"+sid+"/media/call1-audio-1.wav")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "audio/wav" {
		t.Fatalf("audio: %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	// The pre-existing ?path= route still answers (static `media` + param child).
	if rec := getPath(h, "/api/sessions/"+sid+"/media"); rec.Code != http.StatusBadRequest {
		t.Fatalf("legacy media route: %d", rec.Code)
	}
	// Unknown session, missing file.
	if rec := getPath(h, "/api/sessions/nope/media/call1-image-1.png"); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown session: %d", rec.Code)
	}
	if rec := getPath(h, "/api/sessions/"+sid+"/media/absent.png"); rec.Code != http.StatusNotFound {
		t.Fatalf("missing file: %d", rec.Code)
	}
}

func TestToolMediaRouteRefusesTraversal(t *testing.T) {
	h, sid := toolMediaEngine(t)
	// A secret next to the media directory, and a symlink inside it to the secret.
	secret := filepath.Join(filepath.Dir(mcp.MediaDir(sid)), "secret.png")
	if err := os.MkdirAll(filepath.Dir(secret), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secret, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.png")
	if err := os.WriteFile(outside, []byte("outside"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeToolMedia(t, sid, "ok.png", []byte("ok"))
	if err := os.Symlink(outside, filepath.Join(mcp.MediaDir(sid), "link.png")); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{
		"..%2Fsecret.png",
		"..",
		"..%2F..%2F..%2Fetc%2Fpasswd",
		"%2Fetc%2Fpasswd",
		escapedPath(outside),
		"link.png",
		"a%20b.png",
	} {
		rec := getPath(h, "/api/sessions/"+sid+"/media/"+f)
		if rec.Code == http.StatusOK {
			t.Errorf("%s: served %q", f, rec.Body)
		}
		if strings.Contains(rec.Body.String(), "secret") || strings.Contains(rec.Body.String(), "outside") {
			t.Errorf("%s: leaked content %q", f, rec.Body)
		}
	}
}

// escapedPath percent-encodes the slashes of an absolute path so it lands in :file.
func escapedPath(p string) string { return strings.ReplaceAll(p, "/", "%2F") }

func TestToolMediaRouteOwnerScoped(t *testing.T) {
	r, _, aliceSID, _ := newCookieTestEngine(t)
	writeToolMedia(t, aliceSID, "c-image-1.png", []byte("img"))
	if w := doAs(r, "ta", "GET", "/api/sessions/"+aliceSID+"/media/c-image-1.png"); w.Code != http.StatusOK {
		t.Fatalf("owner: %d %s", w.Code, w.Body)
	}
	if w := doAs(r, "tb", "GET", "/api/sessions/"+aliceSID+"/media/c-image-1.png"); w.Code != http.StatusNotFound {
		t.Fatalf("other owner: %d", w.Code)
	}
}

func TestToolRecordKeepsMediaPastCap(t *testing.T) {
	var r toolRecorder
	refs := []toolmedia.MediaRef{{Kind: "image", MIME: "image/png", File: "c1-image-1.png", Path: "/x/c1-image-1.png", Bytes: 3, Index: 1}}
	call, _ := json.Marshal(map[string]any{"name": "mcp__s__shot", "call_id": "c1", "args": map[string]any{}})
	r.observe("tool_call", call)
	res, _ := json.Marshal(map[string]any{"name": "mcp__s__shot", "call_id": "c1",
		"response": map[string]any{"output": strings.Repeat("x", 20<<10), toolmedia.Key: refs}})
	r.observe("tool_result", res)
	// Sub-agent calls keep their media too.
	ac, _ := json.Marshal(map[string]any{"name": "mcp__s__shot", "agent": "a", "call_id": "c2"})
	r.observe("agent_tool_call", ac)
	ar, _ := json.Marshal(map[string]any{"name": "mcp__s__shot", "call_id": "c2",
		"response": map[string]any{"output": strings.Repeat("y", 20<<10), toolmedia.Key: refs}})
	r.observe("agent_tool_result", ar)

	calls := r.take()
	if len(calls) != 1 {
		t.Fatalf("calls %d", len(calls))
	}
	if len(calls[0].Result) > maxRecordedBytes+64 {
		t.Fatalf("result not capped: %d", len(calls[0].Result))
	}
	if len(calls[0].Media) != 1 || calls[0].Media[0] != refs[0] {
		t.Fatalf("media %+v", calls[0].Media)
	}
	if len(calls[0].Children) != 1 || len(calls[0].Children[0].Media) != 1 {
		t.Fatalf("child media %+v", calls[0].Children)
	}
}
