package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/adk/v2/tool"

	"github.com/blouargant/omnis/core/adk"
	"github.com/blouargant/omnis/internal/askuser"
)

const connectedText = "Connected to srv; its tools are available from your next step"

type oauthFixture struct {
	f       *fakeOAuth
	pool    *Pool
	h       *Handle
	signIns *SignIns
	reg     *askuser.Registry
	home    string
	srv     Server
	inputs  []Input
}

type fixtureOpts struct {
	cimd      string
	oauth     *OAuthConfig
	headers   map[string]string
	inputs    []Input
	resolver  bool // the pool gets an InputResolver on the fixture's registry
	prmScopes []string
	setPRM    bool // use prmScopes (even nil) instead of the default
	perms     string
}

// newOAuthFixture mounts one oauth server "srv" backed by a fake AS + MCP
// server. Session "sess-<owner>" belongs to owner; each owner's state lives
// under <home>/users/<owner>.
func newOAuthFixture(t *testing.T, cimdURL string) *oauthFixture {
	return newOAuthFixtureWith(t, fixtureOpts{cimd: cimdURL})
}

func newOAuthFixtureWith(t *testing.T, o fixtureOpts) *oauthFixture {
	t.Helper()
	home := t.TempDir()
	t.Setenv("OMNIS_HOME", home)
	SetOwnerResolver(func(sid string) string { return strings.TrimPrefix(sid, "sess-") })
	SetOAuthRootResolver(func(owner string) string { return filepath.Join(home, "users", owner) })
	t.Cleanup(func() {
		SetOwnerResolver(nil)
		SetOAuthRootResolver(nil)
	})
	f := newFakeOAuth(t, o.cimd != "")
	if o.setPRM {
		f.set(func(f *fakeOAuth) { f.prmScopes = o.prmScopes })
	}
	reg := askuser.NewRegistry()
	s := NewSignIns(reg)
	var resolver *InputResolver
	if o.resolver {
		resolver = NewInputResolver(reg)
	}
	pool := NewPool(resolver)
	pool.SetOAuth(testEnv(s, o.cimd))
	srv := Server{Name: "srv", Type: "http", URL: f.url(), Auth: "oauth", OAuth: o.oauth, Headers: o.headers, Permissions: o.perms}
	h, err := pool.Acquire(srv, o.inputs)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Toolset.(*CachedToolset).Close() })
	return &oauthFixture{f: f, pool: pool, h: h, signIns: s, reg: reg, home: home, srv: srv, inputs: o.inputs}
}

func testEnv(s *SignIns, cimd string) *OAuthEnv {
	return &OAuthEnv{
		Fetcher:           s.Fetcher,
		RedirectURI:       func(string) (string, error) { return "http://127.0.0.1:1/api/mcp/oauth/callback", nil },
		ClientMetadataURL: func(string) string { return cimd },
	}
}

// secondPool mounts the fixture's server in another pool sharing the
// fixture's sign-ins (a second generation, or a restart).
func (fx *oauthFixture) secondPool(t *testing.T) *Handle {
	t.Helper()
	pool := NewPool(nil)
	pool.SetOAuth(testEnv(fx.signIns, ""))
	h, err := pool.Acquire(fx.srv, fx.inputs)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Cached.Close() })
	return h
}

func ownerCtx(t *testing.T, owner string) ctxOnly {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	return ctxOnly{ctx: ctx, sid: "sess-" + owner, callID: "call-" + owner}
}

func (fx *oauthFixture) tools(t *testing.T, owner string) []tool.Tool {
	t.Helper()
	list, err := fx.h.Toolset.Tools(ownerCtx(t, owner))
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func toolNames(list []tool.Tool) []string {
	var out []string
	for _, tl := range list {
		out = append(out, tl.Name())
	}
	return out
}

func runnable(t *testing.T, list []tool.Tool, name string) interface {
	Run(adk.ToolContext, any) (map[string]any, error)
} {
	t.Helper()
	for _, tl := range list {
		if tl.Name() == name {
			r, ok := tl.(interface {
				Run(adk.ToolContext, any) (map[string]any, error)
			})
			if !ok {
				t.Fatalf("%s is not runnable", name)
			}
			return r
		}
	}
	t.Fatalf("tool %q not in %v", name, toolNames(list))
	return nil
}

// completeSignIn plays the user: it waits for the card on owner's session,
// opens it, authorizes at the fake AS and hands the callback over.
func (fx *oauthFixture) completeSignIn(t *testing.T, owner string) {
	t.Helper()
	q := waitQuestions(t, fx.reg, "sess-"+owner, 1)[0]
	if q.Kind != askuser.KindOAuth {
		t.Fatalf("question kind %q", q.Kind)
	}
	authURL, err := fx.signIns.Start(idFromLink(t, q.Link), owner)
	if err != nil {
		t.Fatal(err)
	}
	code, state := fx.f.authorizeAs(t, authURL, owner)
	if _, err := fx.signIns.Complete(state, code, "", owner); err != nil {
		t.Fatal(err)
	}
}

// signIn calls connect_srv as owner and completes the sign-in.
func (fx *oauthFixture) signIn(t *testing.T, owner string) {
	t.Helper()
	ct := runnable(t, fx.tools(t, owner), "connect_srv")
	type res struct {
		out map[string]any
		err error
	}
	done := make(chan res, 1)
	go func() {
		out, err := ct.Run(ownerCtx(t, owner), map[string]any{})
		done <- res{out, err}
	}()
	fx.completeSignIn(t, owner)
	r := <-done
	if r.err != nil {
		t.Fatalf("connect_srv: %v", r.err)
	}
	if got := r.out["output"]; got != connectedText {
		t.Fatalf("connect_srv output = %v", got)
	}
}

func (fx *oauthFixture) hasToken(owner string) bool {
	_, _, ok := OAuthTokensIn(filepath.Join(fx.home, "users", owner)).Load("srv", fx.f.url())
	return ok
}

func TestOAuthPlaceholderBeforeSignIn(t *testing.T) {
	fx := newOAuthFixture(t, "")
	list := fx.tools(t, "alice")
	if got := toolNames(list); len(got) != 1 || got[0] != "connect_srv" {
		t.Fatalf("tools = %v, want [connect_srv]", got)
	}
	d, ok := list[0].(interface{ Description() string })
	if !ok || d.Description() != "Sign in to srv to use its tools: "+fx.f.url() {
		t.Fatalf("description = %q", d.Description())
	}
	at, ok := list[0].(AnnotatedTool)
	if !ok || at.MCPAnnotations() == nil || !at.MCPAnnotations().ReadOnlyHint {
		t.Fatal("placeholder must be annotated read-only")
	}
	if n := len(fx.reg.Pending("sess-alice")); n != 0 {
		t.Fatalf("%d questions raised by listing", n)
	}
	if _, authorizes, _, _, _ := fx.f.snapshot(); authorizes != 0 {
		t.Fatalf("/authorize hit %d times", authorizes)
	}
	if st := fx.h.OAuthStatus("alice"); st != "needs_auth" {
		t.Fatalf("status = %q", st)
	}
}

func TestOAuthSignInThenRealTools(t *testing.T) {
	fx := newOAuthFixture(t, "")
	fx.signIn(t, "alice")
	if !fx.hasToken("alice") {
		t.Fatal("no token stored for alice")
	}
	info, err := os.Stat(filepath.Join(fx.home, "users", "alice", oauthTokensFile))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("token file: %v %v", info, err)
	}
	list := fx.tools(t, "alice")
	if got := toolNames(list); !isRealList(got) {
		t.Fatalf("tools = %v, want [whoami]", got)
	}
	out, err := runnable(t, list, "whoami").Run(ownerCtx(t, "alice"), map[string]any{})
	if err != nil || out["output"] != "alice" {
		t.Fatalf("whoami = %v, %v", out, err)
	}
	if st := fx.h.OAuthStatus("alice"); st != "connected" {
		t.Fatalf("status = %q", st)
	}
}

func TestOAuthOwnersNeverShareSession(t *testing.T) {
	fx := newOAuthFixture(t, "")
	fx.signIn(t, "alice")
	if got := toolNames(fx.tools(t, "bob")); len(got) != 1 || got[0] != "connect_srv" {
		t.Fatalf("bob's tools = %v, want the placeholder", got)
	}
	fx.signIn(t, "bob")

	// A tool object listed for alice, called in bob's session, runs as bob.
	aliceWho := runnable(t, fx.tools(t, "alice"), "whoami")
	var wg sync.WaitGroup
	errs := make(chan error, 40)
	for i := range 40 {
		owner := []string{"alice", "bob"}[i%2]
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, err := aliceWho.Run(ownerCtx(t, owner), map[string]any{})
			if err != nil {
				errs <- err
				return
			}
			if out["output"] != owner {
				errs <- fmt.Errorf("%s's call answered as %v", owner, out["output"])
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	_, _, _, _, headers := fx.f.snapshot()
	users := map[string]bool{}
	for _, h := range headers {
		if tok := strings.TrimPrefix(h, "Bearer "); tok != "" {
			users[fx.f.tokenUser(tok)] = true
		}
	}
	if !users["alice"] || !users["bob"] || len(users) != 2 {
		t.Fatalf("bearer users = %v", users)
	}
}

func TestRevokedTokenDuringListingFallsBackToPlaceholder(t *testing.T) {
	fx := newOAuthFixture(t, "")
	fx.signIn(t, "alice")
	if got := toolNames(fx.tools(t, "alice")); !isRealList(got) {
		t.Fatalf("tools = %v", got)
	}
	_, authorizesBefore, _, _, _ := fx.f.snapshot()
	fx.f.revoke()
	fx.pool.InvalidateOwner("srv", "alice")
	if got := toolNames(fx.tools(t, "alice")); len(got) != 1 || got[0] != "connect_srv" {
		t.Fatalf("tools after revocation = %v, want the placeholder", got)
	}
	if n := len(fx.reg.Pending("sess-alice")); n != 0 {
		t.Fatalf("%d questions raised by listing", n)
	}
	if _, a, _, _, _ := fx.f.snapshot(); a != authorizesBefore {
		t.Fatal("listing started an authorization")
	}
	if fx.hasToken("alice") {
		t.Fatal("revoked token kept")
	}
}

func TestResourceParameterExact(t *testing.T) {
	fx := newOAuthFixture(t, "")
	fx.signIn(t, "alice")
	_, _, resources, _, _ := fx.f.snapshot()
	if len(resources) < 2 {
		t.Fatalf("resources = %v", resources)
	}
	for _, r := range resources {
		if r != fx.f.url() {
			t.Fatalf("resource %q, want %q", r, fx.f.url())
		}
	}
}

func TestDCRSharedAcrossOwners(t *testing.T) {
	fx := newOAuthFixture(t, "")
	fx.signIn(t, "alice")
	fx.signIn(t, "bob")
	if registers, _, _, _, _ := fx.f.snapshot(); registers != 1 {
		t.Fatalf("/register called %d times", registers)
	}
	b, err := os.ReadFile(filepath.Join(fx.home, oauthClientsFile))
	if err != nil {
		t.Fatal(err)
	}
	var cf clientFile
	if err := json.Unmarshal(b, &cf); err != nil {
		t.Fatal(err)
	}
	if len(cf.Clients) != 1 {
		t.Fatalf("client store has %d entries", len(cf.Clients))
	}
}

func TestCIMDWhenHTTPS(t *testing.T) {
	const cimd = "https://omnis.example/oauth/client-metadata.json"
	fx := newOAuthFixture(t, cimd)
	fx.signIn(t, "alice")
	registers, _, _, clientIDs, _ := fx.f.snapshot()
	if registers != 0 {
		t.Fatalf("/register called %d times", registers)
	}
	if len(clientIDs) == 0 {
		t.Fatal("no authorization")
	}
	for _, id := range clientIDs {
		if id != cimd {
			t.Fatalf("client_id %q, want %q", id, cimd)
		}
	}
}

func TestNonOAuthServerUnchanged(t *testing.T) {
	t.Setenv("OMNIS_HOME", t.TempDir())
	p := NewPool(nil)
	h, err := p.Acquire(Server{Name: "plain", Type: "http", URL: "http://127.0.0.1:1/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if st := h.OAuthStatus("alice"); st != "" {
		t.Fatalf("OAuthStatus = %q", st)
	}
	if h.oauth != nil {
		t.Fatal("plain server got an oauth toolset")
	}
	if _, ok := h.Cached.inner.(*serverToolset); !ok {
		t.Fatalf("inner = %T, want *serverToolset", h.Cached.inner)
	}
	if _, ok := p.Status()["plain"]; !ok {
		t.Fatal("plain server missing from Status")
	}
}

func TestIdleOwnerConnectionClosed(t *testing.T) {
	fx := newOAuthFixture(t, "")
	var mu sync.Mutex
	now := time.Now()
	fx.h.oauth.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	fx.signIn(t, "alice")
	if _, err := runnable(t, fx.tools(t, "alice"), "whoami").Run(ownerCtx(t, "alice"), map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if !fx.h.oauth.hasConn("alice") {
		t.Fatal("alice has no connection")
	}
	mu.Lock()
	now = now.Add(31 * time.Minute)
	mu.Unlock()
	fx.tools(t, "bob") // any use sweeps
	if fx.h.oauth.hasConn("alice") {
		t.Fatal("idle connection kept")
	}
	if !fx.hasToken("alice") {
		t.Fatal("token dropped with the connection")
	}
}

func TestSignOut(t *testing.T) {
	fx := newOAuthFixture(t, "")
	fx.signIn(t, "alice")
	if got := toolNames(fx.tools(t, "alice")); !isRealList(got) {
		t.Fatalf("tools = %v", got)
	}
	if err := fx.pool.SignOut("srv", "alice"); err != nil {
		t.Fatal(err)
	}
	if fx.hasToken("alice") {
		t.Fatal("token kept after sign-out")
	}
	if fx.h.oauth.hasConn("alice") {
		t.Fatal("connection kept after sign-out")
	}
	if got := toolNames(fx.tools(t, "alice")); len(got) != 1 || got[0] != "connect_srv" {
		t.Fatalf("tools after sign-out = %v", got)
	}
}

func TestPoolConnectSignsIn(t *testing.T) {
	fx := newOAuthFixture(t, "")
	links := make(chan string, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ctx = WithSignInNotify(ctx, func(p string) { links <- p })
	done := make(chan error, 1)
	go func() { done <- fx.pool.Connect(ctx, "srv", "alice") }()
	var link string
	select {
	case link = <-links:
	case <-time.After(10 * time.Second):
		t.Fatal("no sign-in link")
	}
	authURL, err := fx.signIns.Start(idFromLink(t, link), "alice")
	if err != nil {
		t.Fatal(err)
	}
	code, state := fx.f.authorizeAs(t, authURL, "alice")
	if _, err := fx.signIns.Complete(state, code, "", "alice"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if got := toolNames(fx.tools(t, "alice")); !isRealList(got) {
		t.Fatalf("tools = %v", got)
	}
}

func TestOAuthPlaceholderNonInteractive(t *testing.T) {
	fx := newOAuthFixture(t, "")
	t.Setenv("OMNIS_NON_INTERACTIVE", "1")
	_, err := runnable(t, fx.tools(t, "alice"), "connect_srv").Run(ownerCtx(t, "alice"), map[string]any{})
	if err == nil || err.Error() != "Sign in to srv first (omnis cannot ask anyone in this run)" {
		t.Fatalf("err = %v", err)
	}
	if n := len(fx.reg.Pending("sess-alice")); n != 0 {
		t.Fatalf("%d questions raised", n)
	}
}

func TestOAuthPlaceholderDeclined(t *testing.T) {
	fx := newOAuthFixture(t, "")
	ct := runnable(t, fx.tools(t, "alice"), "connect_srv")
	done := make(chan error, 1)
	go func() {
		_, err := ct.Run(ownerCtx(t, "alice"), map[string]any{})
		done <- err
	}()
	q := waitQuestions(t, fx.reg, "sess-alice", 1)[0]
	if err := fx.reg.Resolve("sess-alice", q.ID, askuser.Answer{Cancelled: true}); err != nil {
		t.Fatal(err)
	}
	err := <-done
	if err == nil || err.Error() != "The user declined to sign in to srv" {
		t.Fatalf("err = %v", err)
	}
	if n := len(fx.reg.Pending("sess-alice")); n != 0 {
		t.Fatalf("%d more cards raised after the decline", n)
	}
}

func TestOAuthUnavailableWithoutEnv(t *testing.T) {
	fx := newOAuthFixture(t, "")
	fx.pool.SetOAuth(nil)
	_, err := runnable(t, fx.tools(t, "alice"), "connect_srv").Run(ownerCtx(t, "alice"), map[string]any{})
	if err == nil || !errors.Is(err, errOAuthUnavailable) {
		t.Fatalf("err = %v", err)
	}
	if err.Error() != "OAuth is not available on this surface" {
		t.Fatalf("message = %q", err.Error())
	}
}

// A stored token is used after a restart, and refreshed (and written back)
// once expired, with no sign-in.
func TestOAuthStoredTokenRefreshedAfterRestart(t *testing.T) {
	fx := newOAuthFixture(t, "")
	fx.signIn(t, "alice")
	root := filepath.Join(fx.home, "users", "alice")
	store := OAuthTokensIn(root)
	e, ok := store.loadEntry("srv", fx.f.url())
	if !ok || e.Client == nil || e.Client.TokenURL == "" {
		t.Fatalf("stored entry = %+v", e)
	}
	old := e.Token.AccessToken
	e.Token.Expiry = time.Now().Add(-time.Hour)
	if err := store.saveEntry("srv", fx.f.url(), e); err != nil {
		t.Fatal(err)
	}

	// A new pool: nothing in memory.
	h := fx.secondPool(t)
	list, err := h.Toolset.Tools(ownerCtx(t, "alice"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := runnable(t, list, "whoami").Run(ownerCtx(t, "alice"), map[string]any{})
	if err != nil || out["output"] != "alice" {
		t.Fatalf("whoami = %v, %v", out, err)
	}
	if n := len(fx.reg.Pending("sess-alice")); n != 0 {
		t.Fatalf("%d questions raised", n)
	}
	e2, ok := store.loadEntry("srv", fx.f.url())
	if !ok || e2.Token.AccessToken == old {
		t.Fatal("refreshed token not written back")
	}
}

// isRealList reports a listing of the server's real tools (no placeholder).
func isRealList(names []string) bool {
	return len(names) > 0 && slices.Contains(names, "whoami") && !slices.Contains(names, "connect_srv")
}

func TestOAuthAppCallsUseTheOwnersSession(t *testing.T) {
	withApps(t, true)
	fx := newOAuthFixture(t, "")
	fx.signIn(t, "alice")
	fx.signIn(t, "bob")
	for _, owner := range []string{"alice", "bob"} {
		if names := toolNames(fx.tools(t, owner)); slices.Contains(names, "app_whoami") {
			t.Fatalf("%s: app-only tool listed to the model: %v", owner, names)
		}
	}
	for _, owner := range []string{"alice", "bob"} {
		ctx := ownerCtx(t, owner)
		res, err := fx.pool.CallAppTool(ctx, "srv", owner, "app_whoami", nil)
		if err != nil {
			t.Fatalf("%s: CallAppTool: %v", owner, err)
		}
		if tc, ok := res.Content[0].(*mcp.TextContent); !ok || tc.Text != owner {
			t.Fatalf("%s: app call answered as %#v", owner, res.Content[0])
		}
		ui, err := fx.pool.ReadUIResource(ctx, "srv", owner, "ui://srv/who.html")
		if err != nil {
			t.Fatalf("%s: ReadUIResource: %v", owner, err)
		}
		if ui.HTML != "<p>"+owner+"</p>" {
			t.Fatalf("%s: resource read as %q", owner, ui.HTML)
		}
	}
	// An owner with no token is refused, never served another owner's session.
	if _, err := fx.pool.CallAppTool(ownerCtx(t, "carol"), "srv", "carol", "app_whoami", nil); err == nil {
		t.Fatal("carol's app call ran without a sign-in")
	}
}
