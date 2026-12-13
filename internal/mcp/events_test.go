package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"github.com/blouargant/omnis/internal/askuser"
)

// fakeEvents is an HTTP MCP endpoint answering events/list and events/poll
// statelessly. It records every request.
type fakeEvents struct {
	t   *testing.T
	srv *httptest.Server

	mu       sync.Mutex
	reqs     []recordedReq
	status   int    // HTTP status to answer with (0 = 200)
	rpcError *int   // JSON-RPC error code to answer with
	sse      bool   // answer as one text/event-stream message
	result   string // raw JSON result (default per method)
}

type recordedReq struct {
	header http.Header
	body   map[string]any
}

func newFakeEvents(t *testing.T) *fakeEvents {
	t.Helper()
	f := &fakeEvents{t: t}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeEvents) serve(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	f.mu.Lock()
	f.reqs = append(f.reqs, recordedReq{header: r.Header.Clone(), body: body})
	status, rpcErr, sse, result := f.status, f.rpcError, f.sse, f.result
	f.mu.Unlock()
	if status != 0 && status != http.StatusOK {
		w.WriteHeader(status)
		return
	}
	id, _ := json.Marshal(body["id"])
	var msg string
	if rpcErr != nil {
		msg = `{"jsonrpc":"2.0","id":` + string(id) + `,"error":{"code":` + itoa(*rpcErr) + `,"message":"nope"}}`
	} else {
		if result == "" {
			switch body["method"] {
			case "events/list":
				result = workloadStatusList
			default:
				result = `{"events":[],"cursor":"c1","truncated":false,"hasMore":false,"nextPollMs":30000}`
			}
		}
		msg = `{"jsonrpc":"2.0","id":` + string(id) + `,"result":` + result + `}`
	}
	if sse {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: message\ndata: "+msg+"\n\n")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, msg)
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func (f *fakeEvents) set(fn func(*fakeEvents)) { f.mu.Lock(); fn(f); f.mu.Unlock() }

func (f *fakeEvents) requests() []recordedReq {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedReq(nil), f.reqs...)
}

const workloadStatusList = `{"events":[{"name":"workload.status","description":"A production, workspace or job run changed status class.","delivery":["poll","webhook"],
"inputSchema":{"type":"object","additionalProperties":false,"properties":{"kind":{"type":"string","enum":["production","workspace","job_run"]},"status_classes":{"type":"array","items":{"type":"string","enum":["ready","succeeded","failed","stopped","cancelled","interrupted"]}},"object":{"type":"string"},"project":{"type":"string"},"team":{"type":"string"},"metaproject":{"type":"string"}}},
"payloadSchema":{"type":"object","properties":{"kind":{"type":"string"},"id":{"type":"string"},"name":{"type":"string"},"status_class":{"type":"string"},"status":{"type":"string"},"reason":{"type":"string"},"project_id":{"type":"string"},"project_name":{"type":"string"},"team_id":{"type":"string"},"team_name":{"type":"string"},"metaproject_id":{"type":"string"},"metaproject_name":{"type":"string"}}}}]}`

// eventsPool mounts the fake as a plain (header-authenticated) HTTP server.
func eventsPool(t *testing.T, f *fakeEvents, headers map[string]string, inputs []Input, resolver *InputResolver) *Pool {
	t.Helper()
	pool := NewPool(resolver)
	h, err := pool.Acquire(Server{Name: "ev", Type: "http", URL: f.srv.URL, Headers: headers}, inputs)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Cached.Close() })
	return pool
}

func evCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestPollSendsStatelessHeaders(t *testing.T) {
	f := newFakeEvents(t)
	pool := eventsPool(t, f, nil, nil, nil)
	_, err := pool.PollEvents(evCtx(t), "ev", "", PollRequest{
		Name:      "workload.status",
		Arguments: map[string]any{"kind": "job_run"},
		MaxEvents: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	reqs := f.requests()
	if len(reqs) != 1 {
		t.Fatalf("%d requests, want 1", len(reqs))
	}
	h := reqs[0].header
	for k, want := range map[string]string{
		"Content-Type":         "application/json",
		"Accept":               "application/json, text/event-stream",
		"Mcp-Method":           "events/poll",
		"Mcp-Name":             "workload.status",
		"Mcp-Protocol-Version": "2026-07-28",
	} {
		if got := h.Get(k); got != want {
			t.Errorf("header %s = %q, want %q", k, got, want)
		}
	}
	if h.Get("Mcp-Session-Id") != "" {
		t.Errorf("Mcp-Session-Id sent: %q", h.Get("Mcp-Session-Id"))
	}
	body := reqs[0].body
	if body["jsonrpc"] != "2.0" || body["method"] != "events/poll" {
		t.Fatalf("body = %v", body)
	}
	params, _ := body["params"].(map[string]any)
	if params["name"] != "workload.status" {
		t.Errorf("params.name = %v", params["name"])
	}
	if c, ok := params["cursor"]; !ok || c != nil {
		t.Errorf("params.cursor = %v (present %v), want JSON null", c, ok)
	}
	if params["maxEvents"] != float64(10) {
		t.Errorf("params.maxEvents = %v", params["maxEvents"])
	}
	if args, _ := params["arguments"].(map[string]any); args["kind"] != "job_run" {
		t.Errorf("params.arguments = %v", params["arguments"])
	}
	meta, _ := params["_meta"].(map[string]any)
	// SEP-2575 per-request keys are prefixed (IA Parc rejects the bare
	// names with -32602 "missing or invalid _meta field").
	if meta["io.modelcontextprotocol/protocolVersion"] != "2026-07-28" {
		t.Errorf("_meta protocolVersion = %v", meta)
	}
	if ci, _ := meta["io.modelcontextprotocol/clientInfo"].(map[string]any); ci["name"] != "omnis" {
		t.Errorf("_meta clientInfo = %v", meta)
	}
	if _, bare := meta["protocolVersion"]; bare {
		t.Errorf("_meta carries the unprefixed protocolVersion: %v", meta)
	}
	caps, _ := meta["io.modelcontextprotocol/clientCapabilities"].(map[string]any)
	exts, _ := caps["extensions"].(map[string]any)
	if _, ok := exts["io.modelcontextprotocol/events"]; !ok {
		t.Errorf("client capabilities = %v", meta["io.modelcontextprotocol/clientCapabilities"])
	}

	// Ids increment per request; a set cursor is sent as a string.
	c := "c1"
	if _, err := pool.PollEvents(evCtx(t), "ev", "", PollRequest{Name: "workload.status", Cursor: &c}); err != nil {
		t.Fatal(err)
	}
	reqs = f.requests()
	if reqs[0].body["id"] == reqs[1].body["id"] {
		t.Errorf("same JSON-RPC id twice: %v", reqs[0].body["id"])
	}
	if p, _ := reqs[1].body["params"].(map[string]any); p["cursor"] != "c1" {
		t.Errorf("second cursor = %v", p["cursor"])
	}
}

const pollResultJSON = `{"events":[{"eventId":"e1","name":"workload.status","timestamp":"2026-12-01T10:00:00Z","data":{"kind":"job_run","id":"j1","status_class":"failed"},"cursor":"c1"}],"cursor":"c2","truncated":true,"hasMore":true,"nextPollMs":30000}`

func TestPollParsesResult(t *testing.T) {
	for _, sse := range []bool{false, true} {
		f := newFakeEvents(t)
		f.set(func(f *fakeEvents) { f.result, f.sse = pollResultJSON, sse })
		pool := eventsPool(t, f, nil, nil, nil)
		res, err := pool.PollEvents(evCtx(t), "ev", "", PollRequest{Name: "workload.status"})
		if err != nil {
			t.Fatalf("sse=%v: %v", sse, err)
		}
		if res.Cursor == nil || *res.Cursor != "c2" || !res.Truncated || !res.HasMore || res.NextPollMs != 30000 {
			t.Fatalf("sse=%v: result = %+v", sse, res)
		}
		if len(res.Events) != 1 {
			t.Fatalf("sse=%v: %d events", sse, len(res.Events))
		}
		e := res.Events[0]
		if e.EventID != "e1" || e.Name != "workload.status" || e.Timestamp != "2026-12-01T10:00:00Z" || e.Cursor == nil || *e.Cursor != "c1" {
			t.Fatalf("sse=%v: event = %+v", sse, e)
		}
		var data map[string]any
		if err := json.Unmarshal(e.Data, &data); err != nil || data["status_class"] != "failed" {
			t.Fatalf("sse=%v: data = %s (%v)", sse, e.Data, err)
		}
	}
}

func TestEventsErrorMapping(t *testing.T) {
	code := func(n int) *int { return &n }
	cases := []struct {
		name string
		set  func(*fakeEvents)
		want error
	}{
		{"-32601", func(f *fakeEvents) { f.rpcError = code(-32601) }, ErrEventsUnsupported},
		{"http 401", func(f *fakeEvents) { f.status = http.StatusUnauthorized }, ErrNeedsSignIn},
		{"-32024", func(f *fakeEvents) { f.rpcError = code(-32024) }, ErrNeedsSignIn},
	}
	for _, tc := range cases {
		f := newFakeEvents(t)
		f.set(tc.set)
		pool := eventsPool(t, f, nil, nil, nil)
		_, err := pool.PollEvents(evCtx(t), "ev", "", PollRequest{Name: "workload.status"})
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: poll err = %v, want %v", tc.name, err, tc.want)
		}
		_, err = pool.ListEvents(evCtx(t), "ev", "")
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: list err = %v, want %v", tc.name, err, tc.want)
		}
	}

	// A server that is not pooled, or not HTTP, is named in the error.
	f := newFakeEvents(t)
	pool := eventsPool(t, f, nil, nil, nil)
	if _, err := pool.PollEvents(evCtx(t), "nope", "", PollRequest{Name: "x"}); err == nil || err.Error() != `mcp: no HTTP server named "nope"` || !errors.Is(err, ErrServerNotPooled) {
		t.Errorf("unknown server err = %v", err)
	}
	h, err := pool.Acquire(Server{Name: "local", Command: "true"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Release(h)
	if _, err := pool.ListEvents(evCtx(t), "local", ""); err == nil || err.Error() != `mcp: no HTTP server named "local"` {
		t.Errorf("stdio server err = %v", err)
	}
	if got := pool.EventServers(); len(got) != 1 || got[0] != "ev" {
		t.Errorf("EventServers = %v", got)
	}
}

func TestPollUsesOwnerToken(t *testing.T) {
	home := t.TempDir()
	t.Setenv("OMNIS_HOME", home)
	SetOAuthRootResolver(func(owner string) string { return filepath.Join(home, "users", owner) })
	t.Cleanup(func() { SetOAuthRootResolver(nil) })
	// A shared deployment installs the owner resolver with the root resolver.
	SetOwnerResolver(func(sid string) string { return sid })
	t.Cleanup(func() { SetOwnerResolver(nil) })

	f := newFakeEvents(t)
	reg := askuser.NewRegistry()
	pool := NewPool(NewInputResolver(reg))
	pool.SetOAuth(&OAuthEnv{Fetcher: NewSignIns(reg).Fetcher})
	srv := Server{Name: "ev", Type: "http", URL: f.srv.URL, Auth: "oauth"}
	h, err := pool.Acquire(srv, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Cached.Close() })
	tok := &oauth2.Token{AccessToken: "alice-secret-token", Expiry: time.Now().Add(time.Hour)}
	if err := OAuthTokensIn(oauthRoot("alice")).Save("ev", f.srv.URL, tok, nil); err != nil {
		t.Fatal(err)
	}

	if _, err := pool.PollEvents(evCtx(t), "ev", "alice", PollRequest{Name: "workload.status"}); err != nil {
		t.Fatal(err)
	}
	reqs := f.requests()
	if len(reqs) != 1 || reqs[0].header.Get("Authorization") != "Bearer alice-secret-token" {
		t.Fatalf("alice requests = %d, auth %q", len(reqs), reqs[0].header.Get("Authorization"))
	}

	_, err = pool.PollEvents(evCtx(t), "ev", "bob", PollRequest{Name: "workload.status"})
	if !errors.Is(err, ErrNeedsSignIn) {
		t.Fatalf("bob err = %v, want ErrNeedsSignIn", err)
	}
	if n := len(f.requests()); n != 1 {
		t.Fatalf("bob sent a request (%d total)", n)
	}
	if q := reg.Pending(""); len(q) != 0 {
		t.Fatalf("questions raised: %v", q)
	}
	if strings.Contains(err.Error(), "alice-secret-token") {
		t.Fatalf("token in error: %v", err)
	}
}

func TestPollResolvesInputHeadersWithoutPrompt(t *testing.T) {
	SetOwnerResolver(func(sid string) string { return strings.TrimPrefix(sid, "sess-") })
	t.Cleanup(func() { SetOwnerResolver(nil) })

	f := newFakeEvents(t)
	reg := askuser.NewRegistry()
	resolver := NewInputResolver(reg)
	inputs := []Input{{ID: "team", Type: "promptString", Description: "Team"}}
	pool := eventsPool(t, f, map[string]string{"X-Team": "${input:team}"}, inputs, resolver)

	resolver.mu.Lock()
	resolver.cache[inputCacheKeyFor("alice", "team")] = "red"
	resolver.mu.Unlock()

	if _, err := pool.PollEvents(evCtx(t), "ev", "alice", PollRequest{Name: "workload.status"}); err != nil {
		t.Fatal(err)
	}
	if got := f.requests()[0].header.Get("X-Team"); got != "red" {
		t.Fatalf("X-Team = %q, want red", got)
	}

	_, err := pool.PollEvents(evCtx(t), "ev", "bob", PollRequest{Name: "workload.status"})
	if !errors.Is(err, ErrNeedsInput) {
		t.Fatalf("bob err = %v, want ErrNeedsInput", err)
	}
	if n := len(f.requests()); n != 1 {
		t.Fatalf("bob sent a request (%d total)", n)
	}
	for _, sid := range []string{"", "sess-bob", "sess-alice"} {
		if q := reg.Pending(sid); len(q) != 0 {
			t.Fatalf("questions raised for %q: %v", sid, q)
		}
	}
}

func TestListEventsParsesTypes(t *testing.T) {
	f := newFakeEvents(t)
	pool := eventsPool(t, f, nil, nil, nil)
	types, err := pool.ListEvents(evCtx(t), "ev", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(types) != 1 {
		t.Fatalf("%d types", len(types))
	}
	et := types[0]
	if et.Name != "workload.status" || !strings.Contains(et.Description, "job run") {
		t.Fatalf("type = %+v", et)
	}
	if len(et.Delivery) != 2 || et.Delivery[0] != "poll" || et.Delivery[1] != "webhook" {
		t.Fatalf("delivery = %v", et.Delivery)
	}
	var in struct {
		AdditionalProperties bool                       `json:"additionalProperties"`
		Properties           map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(et.InputSchema, &in); err != nil || in.AdditionalProperties || len(in.Properties) != 6 {
		t.Fatalf("inputSchema = %s (%v)", et.InputSchema, err)
	}
	var out struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(et.PayloadSchema, &out); err != nil || len(out.Properties) != 12 {
		t.Fatalf("payloadSchema = %s (%v)", et.PayloadSchema, err)
	}
	req := f.requests()[0]
	if req.header.Get("Mcp-Method") != "events/list" || req.header.Get("Mcp-Name") != "" {
		t.Fatalf("list headers = %v", req.header)
	}
}

// An expired stored token is refreshed for the poll (and the new one saved);
// a refresh the authorization server refuses is ErrNeedsSignIn, with no
// request to the MCP server.
func TestPollRefreshesStoredToken(t *testing.T) {
	home := t.TempDir()
	t.Setenv("OMNIS_HOME", home)
	SetOAuthRootResolver(func(owner string) string { return filepath.Join(home, "users", owner) })
	t.Cleanup(func() { SetOAuthRootResolver(nil) })
	// A shared deployment: the owner resolver goes with the root resolver.
	SetOwnerResolver(func(sid string) string { return sid })
	t.Cleanup(func() { SetOwnerResolver(nil) })

	var refuse bool
	var mu sync.Mutex
	as := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if refuse {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":"invalid_grant"}`)
			return
		}
		_, _ = io.WriteString(w, `{"access_token":"fresh-token","token_type":"Bearer","expires_in":3600,"refresh_token":"r2"}`)
	}))
	t.Cleanup(as.Close)

	f := newFakeEvents(t)
	pool := NewPool(nil)
	pool.SetOAuth(&OAuthEnv{})
	h, err := pool.Acquire(Server{Name: "ev", Type: "http", URL: f.srv.URL, Auth: "oauth"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Cached.Close() })
	expired := tokenEntry{
		Token:  &oauth2.Token{AccessToken: "stale", RefreshToken: "r1", Expiry: time.Now().Add(-time.Hour)},
		Client: &grantClient{TokenURL: as.URL, ClientID: "cid"},
	}
	for _, owner := range []string{"alice", "bob"} {
		if err := OAuthTokensIn(oauthRoot(owner)).saveEntry("ev", f.srv.URL, expired); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := pool.PollEvents(evCtx(t), "ev", "alice", PollRequest{Name: "workload.status"}); err != nil {
		t.Fatal(err)
	}
	if got := f.requests()[0].header.Get("Authorization"); got != "Bearer fresh-token" {
		t.Fatalf("Authorization = %q", got)
	}
	if tok, _, ok := OAuthTokensIn(oauthRoot("alice")).Load("ev", f.srv.URL); !ok || tok.AccessToken != "fresh-token" {
		t.Fatalf("refreshed token not saved: %v %v", tok, ok)
	}

	mu.Lock()
	refuse = true
	mu.Unlock()
	_, err = pool.PollEvents(evCtx(t), "ev", "bob", PollRequest{Name: "workload.status"})
	if !errors.Is(err, ErrNeedsSignIn) {
		t.Fatalf("bob err = %v, want ErrNeedsSignIn", err)
	}
	if n := len(f.requests()); n != 1 {
		t.Fatalf("a request was sent without a token (%d total)", n)
	}
}

// rotatingAS is a token endpoint that rotates refresh tokens and refuses a
// refresh token already used (reuse detection).
type rotatingAS struct {
	srv     *httptest.Server
	mu      sync.Mutex
	valid   string
	n       int
	refused int
}

func newRotatingAS(t *testing.T, first string) *rotatingAS {
	t.Helper()
	as := &rotatingAS{valid: first}
	as.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		time.Sleep(20 * time.Millisecond) // widen the race window
		as.mu.Lock()
		defer as.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.Form.Get("refresh_token") != as.valid {
			as.refused++
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":"invalid_grant"}`)
			return
		}
		as.n++
		as.valid = "r" + itoa(as.n+1)
		_, _ = io.WriteString(w, `{"access_token":"fresh-`+itoa(as.n)+`","token_type":"Bearer","expires_in":3600,"refresh_token":"`+as.valid+`"}`)
	}))
	t.Cleanup(as.srv.Close)
	return as
}

func oauthEventsPool(t *testing.T, f *fakeEvents) (*Pool, *Handle) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("OMNIS_HOME", home)
	SetOAuthRootResolver(func(owner string) string { return filepath.Join(home, "users", owner) })
	t.Cleanup(func() { SetOAuthRootResolver(nil) })
	// A shared deployment: the owner resolver goes with the root resolver.
	SetOwnerResolver(func(sid string) string { return sid })
	t.Cleanup(func() { SetOwnerResolver(nil) })
	pool := NewPool(nil)
	pool.SetOAuth(&OAuthEnv{})
	h, err := pool.Acquire(Server{Name: "ev", Type: "http", URL: f.srv.URL, Auth: "oauth"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Cached.Close() })
	return pool, h
}

// Concurrent polls of one owner with an expired token refresh it once: a
// provider rotating refresh tokens would refuse (or revoke the family on) a
// second use of the same refresh token.
func TestConcurrentPollsRefreshOnce(t *testing.T) {
	f := newFakeEvents(t)
	pool, _ := oauthEventsPool(t, f)
	as := newRotatingAS(t, "r1")
	if err := OAuthTokensIn(oauthRoot("alice")).saveEntry("ev", f.srv.URL, tokenEntry{
		Token:  &oauth2.Token{AccessToken: "stale", RefreshToken: "r1", Expiry: time.Now().Add(-time.Hour)},
		Client: &grantClient{TokenURL: as.srv.URL, ClientID: "cid"},
	}); err != nil {
		t.Fatal(err)
	}
	const n = 8
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := pool.PollEvents(evCtx(t), "ev", "alice", PollRequest{Name: "workload.status"})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("poll: %v", err)
		}
	}
	as.mu.Lock()
	refreshed, refused := as.n, as.refused
	as.mu.Unlock()
	if refreshed != 1 || refused != 0 {
		t.Fatalf("refreshes = %d, refused = %d; want 1 and 0", refreshed, refused)
	}
	for _, r := range f.requests() {
		if r.header.Get("Authorization") != "Bearer fresh-1" {
			t.Fatalf("Authorization = %q", r.header.Get("Authorization"))
		}
	}
}

// With an open connection, a poll uses that connection's token source.
func TestPollUsesOpenConnectionToken(t *testing.T) {
	f := newFakeEvents(t)
	pool, h := oauthEventsPool(t, f)
	if err := OAuthTokensIn(oauthRoot("alice")).Save("ev", f.srv.URL, &oauth2.Token{AccessToken: "stored-token", Expiry: time.Now().Add(time.Hour)}, nil); err != nil {
		t.Fatal(err)
	}
	oc, release, err := h.oauth.acquire("alice")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	oc.auth.mu.Lock()
	oc.auth.ts = oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "conn-token"})
	oc.auth.mu.Unlock()
	if _, err := pool.PollEvents(evCtx(t), "ev", "alice", PollRequest{Name: "workload.status"}); err != nil {
		t.Fatal(err)
	}
	if got := f.requests()[0].header.Get("Authorization"); got != "Bearer conn-token" {
		t.Fatalf("Authorization = %q, want the connection's token", got)
	}
}

// A transport error does not echo the request URL (it may hold a resolved
// ${input:} value).
func TestEventsTransportErrorHidesURL(t *testing.T) {
	SetOwnerResolver(nil)
	resolver := NewInputResolver(askuser.NewRegistry())
	resolver.cache[inputCacheKeyFor("", "tok")] = "s3cr3t"
	pool := NewPool(resolver)
	h, err := pool.Acquire(Server{Name: "ev", Type: "http", URL: "http://127.0.0.1:1/mcp?key=${input:tok}"}, []Input{{ID: "tok"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Cached.Close() })
	_, err = pool.PollEvents(evCtx(t), "ev", "", PollRequest{Name: "x"})
	if err == nil || strings.Contains(err.Error(), "s3cr3t") || strings.Contains(err.Error(), "key=") {
		t.Fatalf("err = %v", err)
	}
}

func TestEventsResponseChecks(t *testing.T) {
	// Over-size body.
	big := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(bytes.Repeat([]byte(" "), eventsMaxBody+10))
	}))
	t.Cleanup(big.Close)
	pool := NewPool(nil)
	h, _ := pool.Acquire(Server{Name: "big", Type: "http", URL: big.URL}, nil)
	t.Cleanup(func() { _ = h.Cached.Close() })
	if _, err := pool.PollEvents(evCtx(t), "big", "", PollRequest{Name: "x"}); err == nil || !strings.Contains(err.Error(), "response too large") {
		t.Fatalf("big err = %v", err)
	}

	// A JSON response answering another id is refused.
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":999999999,"result":{"events":[]}}`)
	}))
	t.Cleanup(other.Close)
	h2, _ := pool.Acquire(Server{Name: "other", Type: "http", URL: other.URL}, nil)
	t.Cleanup(func() { _ = h2.Cached.Close() })
	if _, err := pool.PollEvents(evCtx(t), "other", "", PollRequest{Name: "x"}); err == nil || !strings.Contains(err.Error(), "id") {
		t.Fatalf("id mismatch err = %v", err)
	}
}

// With one user per process (no owner resolver) tool calls use the owner ""
// (ownerOf), so a poll for the session's user must use the same token source:
// two refreshing sources over one stored token race on the refresh token.
func TestPollSharesTheToolTokenSourceWithoutOwnerResolver(t *testing.T) {
	t.Setenv("OMNIS_HOME", t.TempDir())
	SetOwnerResolver(nil)
	SetOAuthRootResolver(nil)

	f := newFakeEvents(t)
	reg := askuser.NewRegistry()
	pool := NewPool(NewInputResolver(reg))
	pool.SetOAuth(&OAuthEnv{Fetcher: NewSignIns(reg).Fetcher})
	srv := Server{Name: "ev", Type: "http", URL: f.srv.URL, Auth: "oauth"}
	h, err := pool.Acquire(srv, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Cached.Close() })
	tok := &oauth2.Token{AccessToken: "the-token", Expiry: time.Now().Add(time.Hour)}
	if err := OAuthTokensIn(oauthRoot("")).Save("ev", f.srv.URL, tok, nil); err != nil {
		t.Fatal(err)
	}
	o := h.oauth
	if _, err := o.storedToken(""); err != nil { // the tool side's source
		t.Fatal(err)
	}
	if _, err := pool.PollEvents(evCtx(t), "ev", "web-user", PollRequest{Name: "workload.status"}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.ListEvents(evCtx(t), "ev", "web-user"); err != nil {
		t.Fatal(err)
	}
	o.srcMu.Lock()
	n, shared := len(o.srcs), o.srcs[""] != nil
	o.srcMu.Unlock()
	if n != 1 || !shared {
		t.Fatalf("token sources = %d (shared %v), want the tool's one", n, shared)
	}
	if got := f.requests()[0].header.Get("Authorization"); got != "Bearer the-token" {
		t.Fatalf("Authorization = %q", got)
	}
}
