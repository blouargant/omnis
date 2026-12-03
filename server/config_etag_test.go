package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

// doIfMatch is like do, with an optional If-Match header.
func doIfMatch(t *testing.T, r http.Handler, method, path string, body any, ifMatch string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if ifMatch != "" {
		req.Header.Set("If-Match", ifMatch)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

type parsedResp struct {
	Data any    `json:"data"`
	ETag string `json:"etag"`
}

func getParsed(t *testing.T, r http.Handler, name string) (parsedResp, string) {
	t.Helper()
	w := do(t, r, http.MethodGet, "/api/config/parsed/"+name, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("get %s: %d %s", name, w.Code, w.Body.String())
	}
	var p parsedResp
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	return p, w.Header().Get("ETag")
}

func TestParsedGetHasETag(t *testing.T) {
	seedConfigFile(t, "mcp_config.json", `{"servers":{"a":{"command":"x"}}}`)
	r := newTestEngine(t, editorFiles())
	p, hdr := getParsed(t, r, "mcp")
	if hdr == "" || p.ETag == "" || hdr != p.ETag {
		t.Fatalf("header %q body %q", hdr, p.ETag)
	}
}

func TestParsedPutIfMatch(t *testing.T) {
	seedConfigFile(t, "mcp_config.json", `{"servers":{"a":{"command":"x"}}}`)
	r := newTestEngine(t, editorFiles())
	p, etag := getParsed(t, r, "mcp")

	w := doIfMatch(t, r, http.MethodPut, "/api/config/parsed/mcp", map[string]any{"data": p.Data}, etag)
	if w.Code != http.StatusOK {
		t.Fatalf("first put: %d %s", w.Code, w.Body.String())
	}
	var ok parsedResp
	_ = json.Unmarshal(w.Body.Bytes(), &ok)
	if ok.ETag == "" {
		t.Fatalf("put response has no etag: %s", w.Body.String())
	}

	// Change command to y with the fresh etag, then try again with the old one.
	p2, _ := getParsed(t, r, "mcp")
	p2.Data.(map[string]any)["servers"].(map[string]any)["a"].(map[string]any)["command"] = "y"
	if w := doIfMatch(t, r, http.MethodPut, "/api/config/parsed/mcp", map[string]any{"data": p2.Data}, ok.ETag); w.Code != http.StatusOK {
		t.Fatalf("second put: %d %s", w.Code, w.Body.String())
	}
	p2.Data.(map[string]any)["servers"].(map[string]any)["a"].(map[string]any)["command"] = "z"
	w = doIfMatch(t, r, http.MethodPut, "/api/config/parsed/mcp", map[string]any{"data": p2.Data}, etag)
	if w.Code != http.StatusConflict {
		t.Fatalf("stale put: want 409, got %d %s", w.Code, w.Body.String())
	}
	cur, _ := getParsed(t, r, "mcp")
	cmd := cur.Data.(map[string]any)["servers"].(map[string]any)["a"].(map[string]any)["command"]
	if cmd != "y" {
		t.Fatalf("command = %v, want y (stale write must not land)", cmd)
	}
}

func TestParsedPutWithoutIfMatch(t *testing.T) {
	seedConfigFile(t, "mcp_config.json", `{"servers":{"a":{"command":"x"}}}`)
	r := newTestEngine(t, editorFiles())
	p, _ := getParsed(t, r, "mcp")
	w := do(t, r, http.MethodPut, "/api/config/parsed/mcp", map[string]any{"data": p.Data})
	if w.Code != http.StatusOK {
		t.Fatalf("put: %d %s", w.Code, w.Body.String())
	}
}

func TestParsedETagStableAcrossNoOp(t *testing.T) {
	seedConfigFile(t, "mcp_config.json", `{"servers":{"a":{"command":"x"}}}`)
	r := newTestEngine(t, editorFiles())
	_, a := getParsed(t, r, "mcp")
	_, b := getParsed(t, r, "mcp")
	if a == "" || a != b {
		t.Fatalf("etags differ: %q %q", a, b)
	}
}

func TestIfMatchMatches(t *testing.T) {
	for _, c := range []struct {
		h, e string
		want bool
	}{
		{"", `"abc"`, true},
		{`"abc"`, `"abc"`, true},
		{`W/"abc"`, `"abc"`, true},
		{`abc`, `"abc"`, true},
		{`"abd"`, `"abc"`, false},
	} {
		if got := ifMatchMatches(c.h, c.e); got != c.want {
			t.Errorf("ifMatchMatches(%q,%q)=%v", c.h, c.e, got)
		}
	}
}

func roundTripKeeps(t *testing.T, name, file, seed string) {
	t.Helper()
	seedConfigFile(t, file, seed)
	r := newTestEngine(t, editorFiles())
	first, etag := getParsed(t, r, name)
	w := doIfMatch(t, r, http.MethodPut, "/api/config/parsed/"+name, map[string]any{"data": first.Data}, etag)
	if w.Code != http.StatusOK {
		t.Fatalf("put: %d %s", w.Code, w.Body.String())
	}
	second, _ := getParsed(t, r, name)
	if !reflect.DeepEqual(first.Data, second.Data) {
		a, _ := json.MarshalIndent(first.Data, "", " ")
		b, _ := json.MarshalIndent(second.Data, "", " ")
		t.Fatalf("round trip changed data:\n%s\n---\n%s", a, b)
	}
}

func TestConnectorsRoundTripKeepsKeys(t *testing.T) {
	roundTripKeeps(t, "mcp", "mcp_config.json", `{"servers":{
	  "s":{"type":"http","url":"https://x/mcp","headers":{"A":"b"},"deferred":false,"read_only":true,
	       "requires":[{"command":"uvx","install":"pipx install uv"}],"skills":false,"apps":false,
	       "auth":"oauth","oauth":{"client_id":"c","scopes":["s"]},"x_unknown":1}},
	  "inputs":[{"id":"tok","type":"promptString","password":true}]}`)
	roundTripKeeps(t, "a2a", "a2a_config.json", `{"agents":{"p":{"url":"http://h/","description":"d",
	  "headers":{"A":"b"},"squad":"s","session_name":"n","create":true}}}`)
}
