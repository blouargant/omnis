package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"golang.org/x/oauth2"

	"github.com/blouargant/omnis/core/permissions"
	"github.com/blouargant/omnis/internal/askuser"
	mcpcfg "github.com/blouargant/omnis/internal/mcp"
	"github.com/blouargant/omnis/internal/sessions"
)

const testAuthorizeURL = "https://idp.example/authorize?client_id=c&state="

// pendingOut is what a test fetcher returned.
type pendingOut struct {
	res *auth.AuthorizationResult
	err error
}

// startPending registers a pending sign-in for (owner, server) the way a tool
// call does, in notify mode, and returns its start path and the fetcher's
// outcome.
func startPending(t *testing.T, s *mcpcfg.SignIns, owner, server, state string) (string, chan pendingOut) {
	t.Helper()
	paths := make(chan string, 1)
	ctx, cancel := context.WithCancel(mcpcfg.ToolCallContextForTest(context.Background()))
	t.Cleanup(cancel)
	ctx = mcpcfg.WithSignInNotify(ctx, func(p string) { paths <- p })
	out := make(chan pendingOut, 1)
	go func() {
		r, err := s.Fetcher(owner, server, "", "")(ctx, &auth.AuthorizationArgs{URL: testAuthorizeURL + url.QueryEscape(state)})
		out <- pendingOut{r, err}
	}()
	select {
	case p := <-paths:
		return p, out
	case <-time.After(2 * time.Second):
		t.Fatal("no start path")
	}
	return "", nil
}

// newOAuthTestEngine is a single-user (bearer) engine with sign-ins and a pool.
func newOAuthTestEngine(t *testing.T, mutate func(*serverDeps)) (*gin.Engine, serverDeps) {
	t.Helper()
	t.Setenv("OMNIS_HOME", t.TempDir())
	d := serverDeps{
		Token:      "tok",
		Registry:   sessions.NewEmptyRegistry(),
		WebDir:     t.TempDir(),
		PushEvents: newSessionPushBroadcaster(),
		RunGuard:   newSessionRunGuard(),
		LiveTurns:  newLiveTurnRegistry(),
		rootCtx:    t.Context(),
		SignIns:    mcpcfg.NewSignIns(askuser.NewRegistry()),
		MCPPool:    mcpcfg.NewPool(nil),
		Origins:    newOriginStore(),
	}
	if mutate != nil {
		mutate(&d)
	}
	return newEngine(d), d
}

func doGet(r http.Handler, path string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", path, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func bearer(method, path, body string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Content-Type", "application/json")
	return req
}

func serve(r http.Handler, req *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestStartRedirectsOnce(t *testing.T) {
	r, d := newOAuthTestEngine(t, nil)
	path, _ := startPending(t, d.SignIns, "", "github", "st-1")
	if !strings.HasPrefix(path, "/api/mcp/oauth/start?id=") {
		t.Fatalf("start path = %q", path)
	}
	w := doGet(r, path, nil)
	if w.Code != http.StatusFound || w.Header().Get("Location") != testAuthorizeURL+"st-1" {
		t.Fatalf("first GET = %d %q", w.Code, w.Header().Get("Location"))
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q", w.Header().Get("Cache-Control"))
	}
	again := doGet(r, path, nil)
	if again.Code != http.StatusBadRequest || !strings.Contains(again.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("second GET = %d %s", again.Code, again.Header().Get("Content-Type"))
	}
	unknown := doGet(r, "/api/mcp/oauth/start?id=nope", nil)
	if unknown.Code != http.StatusBadRequest || unknown.Body.String() != again.Body.String() {
		t.Fatalf("unknown id must answer the same page: %d", unknown.Code)
	}
	if strings.Contains(again.Body.String(), "st-1") || strings.Contains(unknown.Body.String(), "nope") {
		t.Fatal("error page reflects request input")
	}
}

func TestCallbackStateSingleUse(t *testing.T) {
	r, d := newOAuthTestEngine(t, nil)
	path, out := startPending(t, d.SignIns, "", "github", "st-1")
	if w := doGet(r, path, nil); w.Code != http.StatusFound {
		t.Fatalf("start = %d", w.Code)
	}
	w := doGet(r, "/api/mcp/oauth/callback?code=c1&state=st-1&iss=https%3A%2F%2Fidp.example", map[string]string{"Accept-Language": "fr-FR,fr;q=0.9,en;q=0.8"})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Connecté à github") {
		t.Fatalf("callback = %d %s", w.Code, w.Body)
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q", w.Header().Get("Cache-Control"))
	}
	if strings.Contains(w.Body.String(), "c1") {
		t.Fatal("callback page reflects the code")
	}
	got := <-out
	if got.err != nil || got.res.Code != "c1" || got.res.Iss != "https://idp.example" {
		t.Fatalf("fetcher got %+v %v", got.res, got.err)
	}
	replay := doGet(r, "/api/mcp/oauth/callback?code=c2&state=st-1", nil)
	unknown := doGet(r, "/api/mcp/oauth/callback?code=c2&state=other", nil)
	if replay.Code != http.StatusBadRequest || replay.Body.String() != unknown.Body.String() {
		t.Fatalf("replay = %d, unknown = %d (bodies equal: %v)", replay.Code, unknown.Code, replay.Body.String() == unknown.Body.String())
	}
	if en := doGet(r, "/api/mcp/oauth/callback?state=x", nil); !strings.Contains(en.Body.String(), "Sign-in failed") {
		t.Fatalf("English fallback missing: %s", en.Body)
	}
}

func TestCallbackDeclined(t *testing.T) {
	r, d := newOAuthTestEngine(t, nil)
	path, out := startPending(t, d.SignIns, "", "github", "st-1")
	doGet(r, path, nil)
	w := doGet(r, "/api/mcp/oauth/callback?error=access_denied&state=st-1", map[string]string{"Accept-Language": "de"})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Anmeldung bei github wurde abgebrochen") {
		t.Fatalf("declined callback = %d %s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), "access_denied") {
		t.Fatal("page reflects the error parameter")
	}
	if got := <-out; !errors.Is(got.err, mcpcfg.ErrSignInDeclined) {
		t.Fatalf("fetcher err = %v", got.err)
	}
	if again := doGet(r, "/api/mcp/oauth/callback?error=access_denied&state=st-1", nil); again.Code != http.StatusBadRequest {
		t.Fatalf("second decline = %d", again.Code)
	}
}

func newCookieOAuthEngine(t *testing.T) (*gin.Engine, serverDeps) {
	t.Helper()
	t.Setenv("OMNIS_HOME", t.TempDir())
	mcpcfg.SetOAuthRootResolver(userRoot)
	t.Cleanup(func() { mcpcfg.SetOAuthRootResolver(nil) })
	d := serverDeps{
		Registry:   sessions.NewEmptyRegistry(),
		WebDir:     t.TempDir(),
		Cookie:     testCookieAuth(),
		PushEvents: newSessionPushBroadcaster(),
		RunGuard:   newSessionRunGuard(),
		LiveTurns:  newLiveTurnRegistry(),
		rootCtx:    t.Context(),
		SignIns:    mcpcfg.NewSignIns(askuser.NewRegistry()),
		MCPPool:    mcpcfg.NewPool(nil),
		Origins:    newOriginStore(),
	}
	return newEngine(d), d
}

func TestCallbackRejectsOtherOwner(t *testing.T) {
	r, d := newCookieOAuthEngine(t)
	path, out := startPending(t, d.SignIns, "alice", "github", "st-1")
	unknownStart := doAs(r, "tb", "GET", "/api/mcp/oauth/start?id=nope")
	if w := doAs(r, "tb", "GET", path); w.Code != http.StatusBadRequest || w.Body.String() != unknownStart.Body.String() {
		t.Fatalf("bob start = %d (same page as unknown: %v)", w.Code, w.Body.String() == unknownStart.Body.String())
	}
	if w := doAs(r, "ta", "GET", path); w.Code != http.StatusFound {
		t.Fatalf("alice start = %d", w.Code)
	}
	unknown := doAs(r, "tb", "GET", "/api/mcp/oauth/callback?code=c&state=nope")
	bob := doAs(r, "tb", "GET", "/api/mcp/oauth/callback?code=c&state=st-1")
	if bob.Code != http.StatusBadRequest || bob.Body.String() != unknown.Body.String() {
		t.Fatalf("bob callback = %d (same page as unknown: %v)", bob.Code, bob.Body.String() == unknown.Body.String())
	}
	select {
	case o := <-out:
		t.Fatalf("fetcher returned on bob's callback: %+v", o)
	case <-time.After(50 * time.Millisecond):
	}
	if w := doAs(r, "ta", "GET", "/api/mcp/oauth/callback?code=c&state=st-1"); w.Code != http.StatusOK {
		t.Fatalf("alice callback = %d (sign-in must still be pending)", w.Code)
	}
	if o := <-out; o.err != nil || o.res.Code != "c" {
		t.Fatalf("fetcher got %+v", o)
	}
	if w := doGet(r, path, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("start without the cookie = %d", w.Code)
	}
}

// R9: the provider's redirect may arrive without the platform cookie (a
// SameSite=Strict cookie is not sent on a cross-site redirect). The callback
// then relies on the state alone; an invalid cookie counts as absent.
func TestCallbackWithoutCookieUsesState(t *testing.T) {
	r, d := newCookieOAuthEngine(t)
	path, out := startPending(t, d.SignIns, "alice", "github", "st-1")
	if w := doAs(r, "ta", "GET", path); w.Code != http.StatusFound {
		t.Fatalf("alice start = %d", w.Code)
	}
	w := doGet(r, "/api/mcp/oauth/callback?code=c&state=st-1", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Connected to github") {
		t.Fatalf("cookieless callback = %d %s", w.Code, w.Body)
	}
	if o := <-out; o.err != nil || o.res.Code != "c" {
		t.Fatalf("fetcher got %+v", o)
	}
	if w := doGet(r, "/api/mcp/oauth/callback?code=c&state=st-1", nil); w.Code != http.StatusBadRequest {
		t.Fatalf("cookieless replay = %d", w.Code)
	}

	// error= path, with a cookie the validator rejects (counts as absent).
	path, out = startPending(t, d.SignIns, "alice", "github", "st-2")
	doAs(r, "ta", "GET", path)
	if w := doAs(r, "bogus", "GET", "/api/mcp/oauth/callback?error=access_denied&state=st-2"); w.Code != http.StatusOK {
		t.Fatalf("decline with an invalid cookie = %d %s", w.Code, w.Body)
	}
	if o := <-out; !errors.Is(o.err, mcpcfg.ErrSignInDeclined) {
		t.Fatalf("fetcher err = %v", o.err)
	}

	// error= path with another owner's cookie: the R7 page, still pending.
	path, out = startPending(t, d.SignIns, "alice", "github", "st-3")
	doAs(r, "ta", "GET", path)
	unknown := doAs(r, "tb", "GET", "/api/mcp/oauth/callback?error=access_denied&state=nope")
	bob := doAs(r, "tb", "GET", "/api/mcp/oauth/callback?error=access_denied&state=st-3")
	if bob.Code != http.StatusBadRequest || bob.Body.String() != unknown.Body.String() {
		t.Fatalf("bob decline = %d", bob.Code)
	}
	if w := doAs(r, "ta", "GET", "/api/mcp/oauth/callback?code=c&state=st-3"); w.Code != http.StatusOK {
		t.Fatalf("alice after bob's decline = %d (must still be pending)", w.Code)
	}
	<-out
}

func TestClientMetadataDocument(t *testing.T) {
	r, _ := newOAuthTestEngine(t, func(d *serverDeps) {
		d.BasePath = "/base"
		d.PublicURL = "https://omnis.example/base"
	})
	w := doGet(r, "/base/oauth/client-metadata.json", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET = %d", w.Code)
	}
	var doc map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"client_id":                  "https://omnis.example/base/oauth/client-metadata.json",
		"client_name":                "Omnis",
		"redirect_uris":              []any{"https://omnis.example/base/api/mcp/oauth/callback"},
		"token_endpoint_auth_method": "none",
		"grant_types":                []any{"authorization_code", "refresh_token"},
		"response_types":             []any{"code"},
	}
	for k, v := range want {
		gb, _ := json.Marshal(doc[k])
		wb, _ := json.Marshal(v)
		if string(gb) != string(wb) {
			t.Errorf("%s = %s, want %s", k, gb, wb)
		}
	}
	if len(doc) != len(want) {
		t.Errorf("unexpected keys: %v", doc)
	}

	rh, _ := newOAuthTestEngine(t, func(d *serverDeps) { d.PublicURL = "http://omnis.example" })
	if w := doGet(rh, "/oauth/client-metadata.json", nil); w.Code != http.StatusNotFound {
		t.Fatalf("http public base = %d, want 404", w.Code)
	}
	// No public_url: no document, even at an https request origin (R13: a
	// request-derived base is not a stable client id; such sign-ins use DCR).
	rn, _ := newOAuthTestEngine(t, nil)
	if w := doGet(rn, "/oauth/client-metadata.json", nil); w.Code != http.StatusNotFound {
		t.Fatalf("plain http request = %d, want 404", w.Code)
	}
	req := httptest.NewRequest("GET", "/oauth/client-metadata.json", nil)
	req.Host = "omnis.example"
	req.Header.Set("X-Forwarded-Proto", "https")
	if w = serve(rn, req); w.Code != http.StatusNotFound {
		t.Fatalf("forwarded https without public_url = %d %s, want 404", w.Code, w.Body)
	}
}

func TestPublicBaseOrder(t *testing.T) {
	_, d := newOAuthTestEngine(t, func(d *serverDeps) { d.PublicURL = "https://pub.example/x" })
	d.Origins.record("", "https://other.example")
	if b, err := d.publicBase(""); err != nil || b != "https://pub.example/x" {
		t.Fatalf("public_url = %q, %v", b, err)
	}
	if u := d.clientMetadataURL(""); u != "https://pub.example/x/oauth/client-metadata.json" {
		t.Fatalf("https public_url: client metadata URL = %q", u)
	}

	r, d := newOAuthTestEngine(t, func(d *serverDeps) { d.BasePath = "/b" })
	if _, err := d.publicBase(""); err == nil || !strings.Contains(err.Error(), "set public_url in server.yaml") {
		t.Fatalf("no origin: err = %v", err)
	}
	req := bearer("GET", "/b/api/mcp/oauth", "")
	req.Host = "omnis.example"
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	if w := serve(r, req); w.Code != http.StatusOK {
		t.Fatalf("authenticated request = %d %s", w.Code, w.Body)
	}
	if b, err := d.publicBase(""); err != nil || b != "https://omnis.example/b" {
		t.Fatalf("recorded origin = %q, %v", b, err)
	}
	// A request-derived https base registers dynamically: no CIMD (R13).
	if u := d.clientMetadataURL(""); u != "" {
		t.Fatalf("request-derived base offered CIMD %q", u)
	}
	// A non-browser request does not replace a browser origin.
	script := bearer("GET", "/b/api/mcp/oauth", "")
	script.Host = "localhost:8080"
	serve(r, script)
	if b, _ := d.publicBase(""); b != "https://omnis.example/b" {
		t.Fatalf("script request replaced the browser origin: %q", b)
	}
	// An unauthenticated request records nothing.
	_, d2 := newOAuthTestEngine(t, nil)
	r2 := newEngine(d2)
	anon := httptest.NewRequest("GET", "/api/mcp/oauth", nil)
	anon.Host = "evil.example"
	anon.Header.Set("Sec-Fetch-Site", "same-origin")
	serve(r2, anon)
	if _, err := d2.publicBase(""); err == nil {
		t.Fatal("unauthenticated request recorded an origin")
	}
	// An http base offers no client metadata document.
	d2.Origins.record("", "http://plain.example")
	if u := d2.clientMetadataURL(""); u != "" {
		t.Fatalf("http base offered CIMD %q", u)
	}
}

func TestOriginStorePerOwner(t *testing.T) {
	r, d := newCookieOAuthEngine(t)
	req := httptest.NewRequest("GET", "/api/mcp/oauth", nil)
	req.Host = "alice.example"
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.AddCookie(&http.Cookie{Name: "plat_token", Value: "ta"})
	serve(r, req)
	if b, err := d.publicBase("alice"); err != nil || b != "http://alice.example" {
		t.Fatalf("alice = %q, %v", b, err)
	}
	if _, err := d.publicBase("bob"); err == nil {
		t.Fatal("bob got alice's origin")
	}
}

func acquireOAuth(t *testing.T, pool *mcpcfg.Pool, name, url string) {
	t.Helper()
	h, err := pool.Acquire(mcpcfg.Server{Name: name, Type: "http", URL: url, Auth: "oauth"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Release(h) })
}

type oauthList struct {
	Servers []struct {
		Name, URL, State string
	} `json:"servers"`
}

func listOAuth(t *testing.T, r http.Handler, tok string) oauthList {
	t.Helper()
	w := doAs(r, tok, "GET", "/api/mcp/oauth")
	if w.Code != http.StatusOK {
		t.Fatalf("list = %d %s", w.Code, w.Body)
	}
	var l oauthList
	if err := json.Unmarshal(w.Body.Bytes(), &l); err != nil {
		t.Fatal(err)
	}
	return l
}

func TestOAuthStatusAndSignOut(t *testing.T) {
	r, d := newCookieOAuthEngine(t)
	acquireOAuth(t, d.MCPPool, "gh", "https://gh.example/mcp")
	l := listOAuth(t, r, "ta")
	if len(l.Servers) != 1 || l.Servers[0].Name != "gh" || l.Servers[0].URL != "https://gh.example/mcp" || l.Servers[0].State != "needs_auth" {
		t.Fatalf("list = %+v", l)
	}
	// A completed sign-in stores alice's token.
	if err := mcpcfg.OAuthTokensIn(userRoot("alice")).Save("gh", "https://gh.example/mcp", &oauth2.Token{AccessToken: "secret-access"}, nil); err != nil {
		t.Fatal(err)
	}
	if l := listOAuth(t, r, "ta"); l.Servers[0].State != "connected" {
		t.Fatalf("alice after sign-in = %+v", l)
	}
	if l := listOAuth(t, r, "tb"); l.Servers[0].State != "needs_auth" {
		t.Fatalf("bob sees alice's token: %+v", l)
	}

	srv := httptest.NewServer(r)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	alice := openEvents(t, ctx, srv.URL, "ta")
	bob := openEvents(t, ctx, srv.URL, "tb")
	time.Sleep(100 * time.Millisecond) // let both subscribe

	if w := doAs(r, "ta", "DELETE", "/api/mcp/oauth/gh"); w.Code != http.StatusNoContent {
		t.Fatalf("sign out = %d %s", w.Code, w.Body)
	}
	if l := listOAuth(t, r, "ta"); l.Servers[0].State != "needs_auth" {
		t.Fatalf("alice after sign-out = %+v", l)
	}
	line := waitFor(t, alice, "mcp_auth_changed", "", 2*time.Second)
	if !strings.Contains(line, `"server":"gh"`) || !strings.Contains(line, `"state":"needs_auth"`) || strings.Contains(line, "secret") {
		t.Fatalf("event = %s", line)
	}
	d.PushEvents.broadcastOwned("sentinel", "", "bob")
	waitFor(t, bob, "sentinel", "mcp_auth_changed", 2*time.Second)

	if w := doAs(r, "ta", "DELETE", "/api/mcp/oauth/nope"); w.Code != http.StatusNotFound {
		t.Fatalf("unknown server sign-out = %d", w.Code)
	}
}

func TestStartAheadReturnsStartPath(t *testing.T) {
	r, d := newOAuthTestEngine(t, nil)
	acquireOAuth(t, d.MCPPool, "gh", "https://gh.example/mcp")
	var mu sync.Mutex
	var gotOwner, gotServer string
	connected := make(chan struct{})
	prev := oauthConnect
	oauthConnect = func(p *mcpcfg.Pool, ctx context.Context, server, owner string) error {
		mu.Lock()
		gotOwner, gotServer = owner, server
		mu.Unlock()
		res, err := d.SignIns.Fetcher(owner, server, "", "")(mcpcfg.ToolCallContextForTest(ctx), &auth.AuthorizationArgs{URL: testAuthorizeURL + "st-a"})
		if err != nil {
			return err
		}
		if res.Code != "c" {
			return errors.New("wrong code")
		}
		close(connected)
		return nil
	}
	t.Cleanup(func() { oauthConnect = prev })

	w := serve(r, bearer("POST", "/api/mcp/oauth/gh/start", `{}`))
	if w.Code != http.StatusOK {
		t.Fatalf("POST start = %d %s", w.Code, w.Body)
	}
	var body struct{ URL string }
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if !strings.HasPrefix(body.URL, "/api/mcp/oauth/start?id=") {
		t.Fatalf("url = %q", body.URL)
	}
	if loc := doGet(r, body.URL, nil).Header().Get("Location"); loc != testAuthorizeURL+"st-a" {
		t.Fatalf("start redirect = %q", loc)
	}
	if w := doGet(r, "/api/mcp/oauth/callback?code=c&state=st-a", nil); w.Code != http.StatusOK {
		t.Fatalf("callback = %d", w.Code)
	}
	select {
	case <-connected:
	case <-time.After(2 * time.Second):
		t.Fatal("connect never completed")
	}
	mu.Lock()
	if gotOwner != "" || gotServer != "gh" {
		t.Fatalf("connect(%q, %q)", gotServer, gotOwner)
	}
	mu.Unlock()

	if w := serve(r, bearer("POST", "/api/mcp/oauth/nope/start", `{}`)); w.Code != http.StatusNotFound {
		t.Fatalf("unknown server = %d", w.Code)
	}
	// Already connected: Connect returns at once without a start path.
	oauthConnect = func(*mcpcfg.Pool, context.Context, string, string) error { return nil }
	w = serve(r, bearer("POST", "/api/mcp/oauth/gh/start", ``))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"state":"connected"`) {
		t.Fatalf("already connected = %d %s", w.Code, w.Body)
	}
	oauthConnect = func(*mcpcfg.Pool, context.Context, string, string) error {
		return fmt.Errorf("mcp gh: %w", errNoPublicBase)
	}
	w = serve(r, bearer("POST", "/api/mcp/oauth/gh/start", `{}`))
	if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "set public_url") {
		t.Fatalf("connect error = %d %s", w.Code, w.Body)
	}
}

func TestStartAheadRefusesOtherOwnersSession(t *testing.T) {
	r, d := newCookieOAuthEngine(t)
	acquireOAuth(t, d.MCPPool, "gh", "https://gh.example/mcp")
	a := d.Registry.NewFor("alice", "system")
	prev := oauthConnect
	oauthConnect = func(*mcpcfg.Pool, context.Context, string, string) error { return nil }
	t.Cleanup(func() { oauthConnect = prev })
	if w := doWithBody(r, "tb", "POST", "/api/mcp/oauth/gh/start", `{"session":"`+a.ID+`"}`); w.Code != http.StatusNotFound {
		t.Fatalf("bob with alice's session = %d", w.Code)
	}
	if w := doWithBody(r, "ta", "POST", "/api/mcp/oauth/gh/start", `{"session":"`+a.ID+`"}`); w.Code != http.StatusOK {
		t.Fatalf("alice with her session = %d %s", w.Code, w.Body)
	}
}

func TestMCPStatusViewOAuth(t *testing.T) {
	got := mcpStatusView([]string{"fs", "gh"}, nil, func(name string) string {
		if name == "gh" {
			return mcpcfg.OAuthConnected
		}
		return ""
	})
	if got[0].Auth != "" || got[0].OAuthState != "" {
		t.Fatalf("fs = %+v", got[0])
	}
	if got[1].Auth != "oauth" || got[1].OAuthState != "connected" {
		t.Fatalf("gh = %+v", got[1])
	}
}

// connect_<server> is allowed by the gate through its code marker
// (core/permissions.IsSignInPlaceholder), never by a name rule: under the
// shipped rules its call is unmatched (so the gate's placeholder allowance
// applies), and a real MCP tool named connect_x keeps the default ask.
func TestConnectToolAllowListed(t *testing.T) {
	cfg, err := permissions.Load("../config/permissions.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range []map[string]any{nil, {"reason": "list my repos"}} {
		if v := cfg.CheckArgsVerdict("connect_github", args, "/proj"); !v.Unmatched {
			t.Errorf("connect_github %v matched a shipped rule: %+v", args, v)
		}
	}
	if v := cfg.CheckArgsVerdict("connect_vpn", nil, "/proj"); v.Decision != permissions.DecisionAsk {
		t.Errorf("connect_vpn = %+v, want the default ask", v)
	}
}

// A sign-in started ahead of time announces itself once (one
// mcp_auth_changed), not once from the callback and again from the connect.
func TestStartAheadAnnouncesOnce(t *testing.T) {
	r, d := newOAuthTestEngine(t, nil)
	acquireOAuth(t, d.MCPPool, "gh", "https://gh.example/mcp")
	events := d.PushEvents.subscribeAll()
	defer d.PushEvents.unsubscribeAll(events)
	prev := oauthConnect
	oauthConnect = func(p *mcpcfg.Pool, ctx context.Context, server, owner string) error {
		res, err := d.SignIns.Fetcher(owner, server, "", "")(mcpcfg.ToolCallContextForTest(ctx), &auth.AuthorizationArgs{URL: testAuthorizeURL + "st-o"})
		if err != nil {
			return err
		}
		// The token exchange stores the owner's token.
		return mcpcfg.OAuthTokensIn(userRoot(owner)).Save(server, "https://gh.example/mcp", &oauth2.Token{AccessToken: res.Code}, nil)
	}
	t.Cleanup(func() { oauthConnect = prev })
	w := serve(r, bearer("POST", "/api/mcp/oauth/gh/start", `{}`))
	var body struct{ URL string }
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	doGet(r, body.URL, nil)
	if w := doGet(r, "/api/mcp/oauth/callback?code=c&state=st-o", nil); w.Code != http.StatusOK {
		t.Fatalf("callback = %d", w.Code)
	}
	n := 0
	timeout := time.After(1500 * time.Millisecond)
	for done := false; !done; {
		select {
		case m := <-events:
			if m.Event == "mcp_auth_changed" {
				n++
				if m.Data["state"] != "connected" {
					t.Errorf("state = %v", m.Data["state"])
				}
			}
		case <-timeout:
			done = true
		}
	}
	if n != 1 {
		t.Fatalf("mcp_auth_changed sent %d times, want 1", n)
	}
}

// A failing ahead-of-time sign-in answers a fixed message: the provider's
// error text stays in the server log.
func TestStartAheadErrorIsFixed(t *testing.T) {
	r, d := newOAuthTestEngine(t, nil)
	acquireOAuth(t, d.MCPPool, "gh", "https://gh.example/mcp")
	prev := oauthConnect
	oauthConnect = func(*mcpcfg.Pool, context.Context, string, string) error {
		return errors.New(`token endpoint said {"error":"invalid_client","access_token":"leak"}`)
	}
	t.Cleanup(func() { oauthConnect = prev })
	w := serve(r, bearer("POST", "/api/mcp/oauth/gh/start", `{}`))
	if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "Sign-in could not start for gh") || strings.Contains(w.Body.String(), "leak") {
		t.Fatalf("connect error = %d %s", w.Code, w.Body)
	}
}

// A second "sign in ahead" while one is pending answers 409 at once, never
// after waiting startAheadWait.
func TestStartAheadConflictIsImmediate(t *testing.T) {
	r, d := newOAuthTestEngine(t, nil)
	acquireOAuth(t, d.MCPPool, "gh", "https://gh.example/mcp")
	prev := oauthConnect
	oauthConnect = func(*mcpcfg.Pool, context.Context, string, string) error {
		t.Error("Connect must not run while a sign-in is pending")
		return nil
	}
	t.Cleanup(func() { oauthConnect = prev })
	path, _ := startPending(t, d.SignIns, "", "gh", "st-p")
	// Opened: the user is signing in on the provider's page. (An unopened UI
	// sign-in is replaced by a new click instead.)
	pu, err := url.Parse(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.SignIns.Start(pu.Query().Get("id"), ""); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	w := serve(r, bearer("POST", "/api/mcp/oauth/gh/start", `{}`))
	if w.Code != http.StatusConflict {
		t.Fatalf("POST start = %d %s", w.Code, w.Body)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("conflict took %v", d)
	}
}
