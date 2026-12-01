package mcp

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"

	"github.com/blouargant/omnis/internal/askuser"
	"github.com/blouargant/omnis/internal/paths"
)

type runResult struct {
	out map[string]any
	err error
}

// goRun runs a tool as owner in the background.
func (fx *oauthFixture) goRun(t *testing.T, owner, name string) chan runResult {
	t.Helper()
	tl := runnable(t, fx.tools(t, owner), name)
	ch := make(chan runResult, 1)
	go func() {
		out, err := tl.Run(ownerCtx(t, owner), map[string]any{})
		ch <- runResult{out, err}
	}()
	return ch
}

func waitResult(t *testing.T, ch chan runResult, d time.Duration) runResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(d):
		t.Fatalf("call still blocked after %v", d)
	}
	return runResult{}
}

// sortedFields sorts a scope string (go-sdk orders requested scopes randomly).
func sortedFields(s string) string {
	f := strings.Fields(s)
	slices.Sort(f)
	return strings.Join(f, " ")
}

func (fx *oauthFixture) lastScope(t *testing.T) string {
	t.Helper()
	fx.f.mu.Lock()
	defer fx.f.mu.Unlock()
	if len(fx.f.scopes) == 0 {
		t.Fatal("no authorization")
	}
	return fx.f.scopes[len(fx.f.scopes)-1]
}

// The permission to ask belongs to the call: a session opened by connect_srv
// keeps that context's values, and a 401 on its reply to a server request
// (after the call returned) must neither raise a card nor block the owner.
func TestSignInPermissionEndsWithTheCall(t *testing.T) {
	fx := newOAuthFixture(t, "")
	fx.signIn(t, "alice")
	r := waitResult(t, fx.goRun(t, "alice", "pingback"), 5*time.Second)
	_ = r // the ping's reply was refused; the call itself may or may not fail
	if n := len(fx.reg.Pending("sess-alice")); n != 0 {
		t.Fatalf("%d cards raised outside a tool call", n)
	}
	// The owner is not blocked: a new connect raises one card and completes.
	ch := fx.goRun(t, "alice", "connect_srv")
	fx.completeSignIn(t, "alice")
	if r := waitResult(t, ch, 5*time.Second); r.err != nil || r.out["output"] != connectedText {
		t.Fatalf("connect_srv = %v, %v", r.out, r.err)
	}
}

// A listing under a model request never waits behind another call's card.
func TestListingDoesNotWaitBehindAnOpenCard(t *testing.T) {
	fx := newOAuthFixture(t, "")
	fx.signIn(t, "alice")
	who := runnable(t, fx.tools(t, "alice"), "whoami")
	fx.f.revoke()
	ch := make(chan runResult, 1)
	go func() {
		out, err := who.Run(ownerCtx(t, "alice"), map[string]any{})
		ch <- runResult{out, err}
	}()
	q := waitQuestions(t, fx.reg, "sess-alice", 1)[0]

	fx.pool.InvalidateOwner("srv", "alice")
	listed := make(chan []string, 1)
	go func() { listed <- toolNames(fx.tools(t, "alice")) }()
	select {
	case got := <-listed:
		if len(got) != 1 || got[0] != "connect_srv" {
			t.Fatalf("tools = %v, want the placeholder", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("listing blocked behind the open card")
	}

	// The card still completes and the call goes through.
	authURL, err := fx.signIns.Start(idFromLink(t, q.Link), "alice")
	if err != nil {
		t.Fatal(err)
	}
	code, state := fx.f.authorizeAs(t, authURL, "alice")
	if _, err := fx.signIns.Complete(state, code, "", "alice"); err != nil {
		t.Fatal(err)
	}
	if r := waitResult(t, ch, 5*time.Second); r.err != nil || r.out["output"] != "alice" {
		t.Fatalf("whoami = %v, %v", r.out, r.err)
	}
}

func TestScopesNarrowDiscovered(t *testing.T) {
	fx := newOAuthFixtureWith(t, fixtureOpts{
		oauth:     &OAuthConfig{Scopes: []string{"read", "admin", "other"}},
		prmScopes: []string{"read", "write", "admin"}, setPRM: true,
	})
	fx.signIn(t, "alice")
	if got := sortedFields(fx.lastScope(t)); got != "admin read" {
		t.Fatalf("scope = %q, want admin read", got)
	}
}

func TestScopesConfiguredWhenNoneDiscovered(t *testing.T) {
	fx := newOAuthFixtureWith(t, fixtureOpts{
		oauth:  &OAuthConfig{Scopes: []string{"read", "other"}},
		setPRM: true,
	})
	fx.signIn(t, "alice")
	if got := sortedFields(fx.lastScope(t)); got != "other read" {
		t.Fatalf("scope = %q, want other read", got)
	}
}

func TestInsufficientScopeStepUp(t *testing.T) {
	fx := newOAuthFixtureWith(t, fixtureOpts{oauth: &OAuthConfig{Scopes: []string{"read"}}})
	fx.signIn(t, "alice")
	who := runnable(t, fx.tools(t, "alice"), "whoami")
	fx.f.set(func(f *fakeOAuth) { f.requireScope = "write" })
	ch := make(chan runResult, 1)
	go func() {
		out, err := who.Run(ownerCtx(t, "alice"), map[string]any{})
		ch <- runResult{out, err}
	}()
	fx.completeSignIn(t, "alice")
	if r := waitResult(t, ch, 5*time.Second); r.err != nil || r.out["output"] != "alice" {
		t.Fatalf("whoami = %v, %v", r.out, r.err)
	}
	got := strings.Fields(fx.lastScope(t))
	if !slices.Contains(got, "write") || !slices.Contains(got, "read") {
		t.Fatalf("step-up scope = %v", got)
	}
}

// answerInput waits for owner's input card and answers it.
func (fx *oauthFixture) answerInput(t *testing.T, owner, value string) {
	t.Helper()
	q := waitQuestions(t, fx.reg, "sess-"+owner, 1)[0]
	if q.Kind != askuser.KindText {
		t.Fatalf("question kind %q, want text", q.Kind)
	}
	if err := fx.reg.Resolve("sess-"+owner, q.ID, askuser.Answer{Text: value}); err != nil {
		t.Fatal(err)
	}
}

func TestInputHeadersResolvedPerOwner(t *testing.T) {
	fx := newOAuthFixtureWith(t, fixtureOpts{
		headers:  map[string]string{"X-Team": "${input:team}", "Authorization": "Bearer static"},
		inputs:   []Input{{ID: "team", Type: InputPromptString}},
		resolver: true,
	})
	for owner, team := range map[string]string{"alice": "red", "bob": "blue"} {
		ch := fx.goRun(t, owner, "connect_srv")
		fx.answerInput(t, owner, team)
		fx.completeSignIn(t, owner)
		if r := waitResult(t, ch, 5*time.Second); r.err != nil {
			t.Fatalf("%s connect: %v", owner, r.err)
		}
		if r := waitResult(t, fx.goRun(t, owner, "whoami"), 5*time.Second); r.err != nil || r.out["output"] != owner {
			t.Fatalf("%s whoami = %v, %v", owner, r.out, r.err)
		}
	}
	fx.f.mu.Lock()
	defer fx.f.mu.Unlock()
	for owner, team := range map[string]string{"alice": "red", "bob": "blue"} {
		got := fx.f.teams[owner]
		if len(got) == 0 {
			t.Fatalf("no request from %s", owner)
		}
		for _, v := range got {
			if v != team {
				t.Fatalf("%s sent X-Team %q, want %q", owner, v, team)
			}
		}
	}
	for _, v := range fx.f.allTeams {
		if strings.Contains(v, "${") {
			t.Fatalf("raw template sent: %q", v)
		}
	}
	for _, h := range fx.f.authHeader {
		if h == "Bearer static" {
			t.Fatal("configured Authorization header sent")
		}
	}
}

func TestInputHeadersWithoutResolverFail(t *testing.T) {
	fx := newOAuthFixtureWith(t, fixtureOpts{
		headers: map[string]string{"X-Team": "${input:team}"},
		inputs:  []Input{{ID: "team", Type: InputPromptString}},
	})
	r := waitResult(t, fx.goRun(t, "alice", "connect_srv"), 5*time.Second)
	if r.err == nil || !strings.Contains(r.err.Error(), "input") {
		t.Fatalf("err = %v", r.err)
	}
	fx.f.mu.Lock()
	defer fx.f.mu.Unlock()
	for _, v := range fx.f.allTeams {
		if strings.Contains(v, "${") {
			t.Fatalf("raw template sent: %q", v)
		}
	}
}

// Two generations of the same server sign alice in at once: one card, and
// the second call retries with the token the first one stored.
func TestSignedInElsewhereRetries(t *testing.T) {
	fx := newOAuthFixture(t, "")
	h2 := fx.secondPool(t)
	ch1 := fx.goRun(t, "alice", "connect_srv")
	list2, _ := h2.Toolset.Tools(ownerCtx(t, "alice"))
	ct2 := runnable(t, list2, "connect_srv")
	ch2 := make(chan runResult, 1)
	go func() {
		out, err := ct2.Run(ownerCtx(t, "alice"), map[string]any{})
		ch2 <- runResult{out, err}
	}()
	time.Sleep(300 * time.Millisecond) // both calls reach the fetcher
	fx.completeSignIn(t, "alice")
	for _, ch := range []chan runResult{ch1, ch2} {
		if r := waitResult(t, ch, 5*time.Second); r.err != nil || r.out["output"] != connectedText {
			t.Fatalf("connect_srv = %v, %v", r.out, r.err)
		}
	}
	if _, authorizes, _, _, _ := fx.f.snapshot(); authorizes != 1 {
		t.Fatalf("%d authorizations, want 1", authorizes)
	}
}

const testRedirect = "http://127.0.0.1:1/api/mcp/oauth/callback"

func TestTokenExchangeInvalidClientDropsStoredClient(t *testing.T) {
	fx := newOAuthFixture(t, "")
	clients := OAuthClientsIn(paths.ConfigWriteDir())
	if err := clients.Save(fx.f.srv.URL, testRedirect, &oauthex.ClientCredentials{ClientID: "ghost"}); err != nil {
		t.Fatal(err)
	}
	ch := fx.goRun(t, "alice", "connect_srv")
	fx.completeSignIn(t, "alice")
	if r := waitResult(t, ch, 5*time.Second); r.err == nil || !strings.Contains(r.err.Error(), "invalid_client") {
		t.Fatalf("connect_srv = %v, %v", r.out, r.err)
	}
	if _, ok := clients.Load(fx.f.srv.URL, testRedirect); ok {
		t.Fatal("rejected client kept")
	}
	fx.signIn(t, "alice") // registers a new client
	if registers, _, _, _, _ := fx.f.snapshot(); registers != 1 {
		t.Fatalf("/register called %d times", registers)
	}
}

func TestRefreshInvalidClientFallsBackToPlaceholder(t *testing.T) {
	fx := newOAuthFixture(t, "")
	fx.signIn(t, "alice")
	clients := OAuthClientsIn(paths.ConfigWriteDir())
	c, ok := clients.Load(fx.f.srv.URL, testRedirect)
	if !ok {
		t.Fatal("no stored client")
	}
	fx.f.forgetClient(c.ClientID)
	store := OAuthTokensIn(filepath.Join(fx.home, "users", "alice"))
	e, _ := store.loadEntry("srv", fx.f.url())
	e.Token.Expiry = time.Now().Add(-time.Hour)
	if err := store.saveEntry("srv", fx.f.url(), e); err != nil {
		t.Fatal(err)
	}
	h2 := fx.secondPool(t)
	list, _ := h2.Toolset.Tools(ownerCtx(t, "alice"))
	if got := toolNames(list); len(got) != 1 || got[0] != "connect_srv" {
		t.Fatalf("tools = %v, want the placeholder", got)
	}
	if n := len(fx.reg.Pending("sess-alice")); n != 0 {
		t.Fatalf("%d cards raised", n)
	}
	if _, ok := clients.Load(fx.f.srv.URL, testRedirect); ok {
		t.Fatal("rejected client kept")
	}
	if fx.hasToken("alice") {
		t.Fatal("unrefreshable token kept")
	}
}

func TestConnectToolHasOptionalReason(t *testing.T) {
	fx := newOAuthFixture(t, "")
	ct, ok := runnable(t, fx.tools(t, "alice"), "connect_srv").(*connectTool)
	if !ok {
		t.Fatal("placeholder is not a connectTool")
	}
	b, err := json.Marshal(ct.Declaration().ParametersJsonSchema)
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties map[string]struct {
			Type string `json:"type"`
		} `json:"properties"`
		Required []string `json:"required"`
	}
	if err := json.Unmarshal(b, &schema); err != nil {
		t.Fatal(err)
	}
	if schema.Properties["reason"].Type != "string" || len(schema.Required) != 0 {
		t.Fatalf("schema = %s", b)
	}
}

// Pool.Connect uses the newest configuration of a server.
func TestOAuthServersNewestFirst(t *testing.T) {
	t.Setenv("OMNIS_HOME", t.TempDir())
	p := NewPool(nil)
	var handles []*Handle
	for i := range 5 {
		h, err := p.Acquire(Server{Name: "srv", Type: "http", URL: "http://127.0.0.1:1/mcp", Auth: "oauth",
			Headers: map[string]string{"X-N": string(rune('a' + i))}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		handles = append(handles, h)
	}
	if got := p.oauthServers("srv"); len(got) != 5 || got[0] != handles[4].oauth {
		t.Fatal("newest configuration not first")
	}
}

func TestPoolOAuthServersAndState(t *testing.T) {
	home := t.TempDir()
	t.Setenv("OMNIS_HOME", home)
	pool := NewPool(nil)
	if got := pool.OAuthState("gh", ""); got != "" {
		t.Fatalf("unknown server state = %q", got)
	}
	gh := Server{Name: "gh", Type: "http", URL: "https://gh.example/mcp", Auth: "oauth"}
	plain := Server{Name: "plain", Type: "http", URL: "https://p.example/mcp"}
	for _, s := range []Server{plain, gh} {
		h, err := pool.Acquire(s, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { pool.Release(h) })
	}
	got := pool.OAuthServers()
	if len(got) != 1 || got[0].Name != "gh" || got[0].URL != gh.URL {
		t.Fatalf("OAuthServers = %+v", got)
	}
	if st := pool.OAuthState("gh", ""); st != OAuthNeedsAuth {
		t.Fatalf("state = %q", st)
	}
	if err := OAuthTokensIn(home).Save("gh", gh.URL, &oauth2.Token{AccessToken: "a"}, nil); err != nil {
		t.Fatal(err)
	}
	if st := pool.OAuthState("gh", ""); st != OAuthConnected {
		t.Fatalf("state after token = %q", st)
	}
	if st := pool.OAuthState("plain", ""); st != "" {
		t.Fatalf("plain server state = %q", st)
	}
}

// The placeholder carries the sign-in marker the permission gate keys on; a
// real tool does not, whatever its name.
func TestConnectToolIsMarkedPlaceholder(t *testing.T) {
	fx := newOAuthFixture(t, "")
	pl, ok := runnable(t, fx.tools(t, "alice"), "connect_srv").(interface{ OmnisSignInPlaceholder() bool })
	if !ok || !pl.OmnisSignInPlaceholder() {
		t.Fatal("connect_srv carries no sign-in placeholder marker")
	}
	if _, ok := any(&mcpTool{name: "connect_vpn"}).(interface{ OmnisSignInPlaceholder() bool }); ok {
		t.Fatal("a real MCP tool must not carry the marker")
	}
}
