// oauth_conn.go — per-owner connections to MCP servers declared
// `auth: oauth`.
//
// A header-authenticated server has one session for the whole process. An
// OAuth server has one per (owner, server): each owner signs in with their own
// account, and their token never reaches another owner's request. Before an
// owner has a token, the server lists one placeholder tool, connect_<server>;
// calling it (or any real tool whose call meets a 401) runs the sign-in. A
// sign-in is only ever asked from a tool call: a 401 met while listing tools
// or opening a session under a model request drops the owner's token and
// falls back to the placeholder.
package mcp

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/toolutils"
	"google.golang.org/genai"

	"github.com/blouargant/omnis/core/adk"
	"github.com/blouargant/omnis/internal/paths"
)

const (
	// connectToolPrefix names the placeholder tool of an OAuth server.
	connectToolPrefix = "connect_"
	// ownerIdleTimeout closes an owner's connection unused that long.
	ownerIdleTimeout = 30 * time.Minute
	// maxOwnerConns bounds the owner connections of one server; the least
	// recently used idle one is closed past it.
	maxOwnerConns = 256

	// OAuthConnected / OAuthNeedsAuth are Handle.OAuthStatus values.
	OAuthConnected = "connected"
	OAuthNeedsAuth = "needs_auth"
)

// errOAuthUnavailable: the surface installed no OAuth environment.
var errOAuthUnavailable = errors.New("OAuth is not available on this surface")

// OAuthEnv is what a surface provides for OAuth sign-ins: the server (web
// cards and a callback route) or the CLI/TUI (a loopback listener).
type OAuthEnv struct {
	// Fetcher returns the authorization-code fetcher of one sign-in.
	Fetcher func(owner, server, sessionID, description string) auth.AuthorizationCodeFetcher
	// RedirectURI is the callback URL of owner's sign-ins.
	RedirectURI func(owner string) (string, error)
	// ClientMetadataURL is the Client ID Metadata Document URL to offer
	// ("" = none, register dynamically instead). May be nil.
	ClientMetadataURL func(owner string) string
	// HTTPClient makes the discovery, registration and token requests
	// (nil = a client with oauthHTTPTimeout; one without a timeout gets it).
	HTTPClient *http.Client
}

// oauthHTTPTimeout bounds every OAuth request (discovery, registration, token
// exchange and refresh). A variable so tests can shorten it.
var oauthHTTPTimeout = 30 * time.Second

// httpClient is the client of every OAuth request. It always has a timeout:
// a hung authorization server must not hold a tool call (or a background
// token refresh) forever.
func (e *OAuthEnv) httpClient() *http.Client {
	if e != nil && e.HTTPClient != nil {
		if e.HTTPClient.Timeout > 0 {
			return e.HTTPClient
		}
		c := *e.HTTPClient
		c.Timeout = oauthHTTPTimeout
		return &c
	}
	return &http.Client{Timeout: oauthHTTPTimeout}
}

// SetOAuth installs the surface's OAuth environment. nil makes every OAuth
// server's tools answer "OAuth is not available on this surface".
func (p *Pool) SetOAuth(env *OAuthEnv) {
	p.oauthMu.Lock()
	p.oauthEnvPtr = env
	p.oauthMu.Unlock()
}

func (p *Pool) oauthEnv() *OAuthEnv {
	p.oauthMu.RLock()
	defer p.oauthMu.RUnlock()
	return p.oauthEnvPtr
}

// oauthServers returns the pooled OAuth toolsets of a server name, newest
// first (several when two generations mount different configurations of it).
func (p *Pool) oauthServers(server string) []*oauthServer {
	p.mu.Lock()
	defer p.mu.Unlock()
	var entries []*poolEntry
	for _, e := range p.entries {
		if o := e.handle.oauth; o != nil && o.srv.Name == server {
			entries = append(entries, e)
		}
	}
	slices.SortFunc(entries, func(a, b *poolEntry) int { return cmp.Compare(b.seq, a.seq) })
	out := make([]*oauthServer, len(entries))
	for i, e := range entries {
		out[i] = e.handle.oauth
	}
	return out
}

// SignOut forgets owner's token for server and closes owner's connection.
func (p *Pool) SignOut(server, owner string) error {
	err := OAuthTokensIn(oauthRoot(owner)).Delete(server)
	for _, o := range p.oauthServers(server) {
		o.dropOwner(owner)
	}
	return err
}

// InvalidateOwner makes the next listing of server for owner re-list (after a
// sign-in completes elsewhere).
func (p *Pool) InvalidateOwner(server, owner string) {
	for _, o := range p.oauthServers(server) {
		o.invalidate(owner)
	}
}

// Connect opens owner's session to the OAuth server named server, running the
// sign-in when owner has no usable token. ctx may carry WithSignInNotify (a
// sign-in started ahead of time from the UI).
func (p *Pool) Connect(ctx context.Context, server, owner string) error {
	list := p.oauthServers(server)
	if len(list) == 0 {
		return fmt.Errorf("mcp: no OAuth server named %q", server)
	}
	ctx, end := beginToolCall(ctx)
	defer end()
	return list[0].connectAhead(withSignInAttemptIfNone(ctx), owner) // the newest configuration
}

// OAuthServers returns the pooled OAuth servers, one per name (its newest
// configuration), sorted by name.
func (p *Pool) OAuthServers() []Server {
	p.mu.Lock()
	newest := map[string]*poolEntry{}
	for _, e := range p.entries {
		o := e.handle.oauth
		if o == nil {
			continue
		}
		if cur := newest[o.srv.Name]; cur == nil || e.seq > cur.seq {
			newest[o.srv.Name] = e
		}
	}
	p.mu.Unlock()
	out := make([]Server, 0, len(newest))
	for _, e := range newest {
		out = append(out, e.handle.oauth.srv)
	}
	slices.SortFunc(out, func(a, b Server) int { return cmp.Compare(a.Name, b.Name) })
	return out
}

// OAuthState reports owner's state for the OAuth server named server
// (OAuthConnected / OAuthNeedsAuth), "" when the pool has no such server.
func (p *Pool) OAuthState(server, owner string) string {
	list := p.oauthServers(server)
	if len(list) == 0 {
		return ""
	}
	if list[0].hasToken(owner) {
		return OAuthConnected
	}
	return OAuthNeedsAuth
}

// OAuthStatus reports, for an OAuth server, whether owner has a token
// ("connected") or must sign in ("needs_auth"); "" for any other server.
func (h *Handle) OAuthStatus(owner string) string {
	if h == nil || h.oauth == nil {
		return ""
	}
	if h.oauth.hasToken(owner) {
		return OAuthConnected
	}
	return OAuthNeedsAuth
}

// errUnknownOwner: an owner resolver is installed (a shared deployment) but
// cannot map the session to a user. Such a call is refused rather than run on
// the shared root's token.
var errUnknownOwner = errors.New("mcp: cannot identify the user of this session")

// ownerOf returns the owner of ctx's turn: the owner resolver's answer for the
// user-facing session, "" with no resolver (one user per process). With a
// resolver, a session it cannot map is errUnknownOwner.
func ownerOf(ctx context.Context) (string, error) {
	ownerMu.RLock()
	fn := ownerResolver
	ownerMu.RUnlock()
	if fn == nil {
		return "", nil
	}
	if ctx == nil {
		return "", errUnknownOwner
	}
	if owner := fn(sessionIDFromContext(ctx)); owner != "" {
		return owner, nil
	}
	return "", errUnknownOwner
}

// ownerCacheKey is the listing-cache key of ctx's owner; an unknown owner gets
// its own key, never the shared "" owner's.
func ownerCacheKey(ctx context.Context) string {
	owner, err := ownerOf(ctx)
	if err != nil {
		return "\x00unknown"
	}
	return owner
}

// envVarNameRE is the shape of an environment-variable reference.
var envVarNameRE = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)

// resolveSecretRef resolves a configured secret like the agent config does:
// an env-var-shaped value is read from the environment (unset ⇒ ""), any other
// value is the secret itself.
func resolveSecretRef(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if envVarNameRE.MatchString(v) {
		if s := strings.TrimSpace(os.Getenv(v)); s != "" {
			return s
		}
		log.Printf("mcp oauth: client_secret names environment variable %s, which is not set; no secret is sent", v)
		return ""
	}
	return v
}

// ---- the per-server toolset ----

// oauthServer is the toolset of one OAuth server: one connection per owner.
type oauthServer struct {
	srv    Server
	inputs []Input
	pool   *Pool
	cached *CachedToolset
	now    func() time.Time

	mu     sync.Mutex
	owners map[string]*ownerConn
	closed bool

	issuerMu sync.Mutex
	issuer   string // discovered authorization server (cached)

	srcMu sync.Mutex
	srcs  map[string]*storedSource // owner → the one source of their stored token

	placeholder *connectTool
}

// ownerConn is one owner's session to the server.
type ownerConn struct {
	owner    string
	set      *serverToolset
	auth     *ownerAuth
	lastUse  time.Time
	inflight int
}

func newOAuthServer(s Server, inputs []Input, p *Pool) *oauthServer {
	o := &oauthServer{srv: s, inputs: inputs, pool: p, now: time.Now, owners: map[string]*ownerConn{}, srcs: map[string]*storedSource{}}
	o.placeholder = &connectTool{o: o}
	return o
}

// Name implements tool.Toolset.
func (o *oauthServer) Name() string { return o.srv.Name }

func (o *oauthServer) tokens(owner string) *OAuthTokenStore { return OAuthTokensIn(oauthRoot(owner)) }

func (o *oauthServer) hasToken(owner string) bool {
	_, _, ok := o.tokens(owner).Load(o.srv.Name, o.srv.URL)
	return ok
}

func (o *oauthServer) invalidate(owner string) {
	if o.cached != nil {
		o.cached.InvalidateKey(owner)
	}
}

// Tools lists owner's tools: the server's real tools once owner has a token,
// else the connect_<server> placeholder. Never asks anyone to sign in.
func (o *oauthServer) Tools(rctx adk.ReadonlyContext) ([]tool.Tool, error) {
	ctx := context.Background()
	if rctx != nil {
		ctx = rctx
	}
	owner, oerr := ownerOf(ctx)
	o.sweep()
	if oerr != nil || o.pool.oauthEnv() == nil || !o.hasToken(owner) || !o.inputsReady(ctx) {
		return []tool.Tool{o.placeholder}, nil
	}
	oc, release, err := o.acquire(owner)
	if err != nil {
		return nil, err
	}
	list, err := oc.set.listTools(ctx)
	release()
	if err != nil {
		if !o.hasToken(owner) { // refused: the token was dropped
			o.dropConn(owner, oc)
			return []tool.Tool{o.placeholder}, nil
		}
		return nil, err
	}
	return modelToolsWith(list, o, o.srv.Name, !o.srv.appsOn(), o.srv.effectivePermissions()), nil
}

// callTool runs a call on the session of the calling owner (resolved from ctx
// at call time, so a tool object listed for one owner can never carry
// another's token).
func (o *oauthServer) callTool(ctx context.Context, params *mcp.CallToolParams) (*mcp.CallToolResult, error) {
	owner, err := ownerOf(ctx)
	if err != nil {
		return nil, err
	}
	return o.callToolAs(ctx, owner, params)
}

// callToolAs runs a call on owner's session (owner given by the caller, e.g.
// an MCP Apps view outside any agent turn).
func (o *oauthServer) callToolAs(ctx context.Context, owner string, params *mcp.CallToolParams) (*mcp.CallToolResult, error) {
	var res *mcp.CallToolResult
	err := o.useOwner(ctx, owner, func(ctx context.Context, set *serverToolset) error {
		var err error
		res, err = set.callTool(ctx, params)
		return err
	})
	return res, err
}

// readResourceAs runs a resources/read on owner's session.
func (o *oauthServer) readResourceAs(ctx context.Context, owner string, params *mcp.ReadResourceParams) (*mcp.ReadResourceResult, error) {
	var res *mcp.ReadResourceResult
	err := o.useOwner(ctx, owner, func(ctx context.Context, set *serverToolset) error {
		var err error
		res, err = set.readResource(ctx, params)
		return err
	})
	return res, err
}

// useOwner runs fn on owner's connection; a token refused during the call
// drops the connection.
func (o *oauthServer) useOwner(ctx context.Context, owner string, fn func(context.Context, *serverToolset) error) error {
	if o.pool.oauthEnv() == nil {
		return errOAuthUnavailable
	}
	oc, release, err := o.acquire(owner)
	if err != nil {
		return err
	}
	err = fn(withSignInAttempt(ctx), oc.set)
	release()
	if err != nil {
		if e := oc.auth.takeErr(); e != nil {
			err = e
		}
	}
	if !o.hasToken(owner) { // refused during the call (or its replies)
		o.dropConn(owner, oc)
	}
	return err
}

// connect opens owner's session, signing in when needed. ctx must allow a
// sign-in (beginToolCall).
func (o *oauthServer) connect(ctx context.Context, owner string) error {
	if o.pool.oauthEnv() == nil {
		return errOAuthUnavailable
	}
	if !o.hasToken(owner) {
		// A session left open after its token was refused would let this
		// connect "succeed" without signing in.
		o.mu.Lock()
		stale := o.owners[owner]
		o.mu.Unlock()
		if stale != nil {
			o.dropConn(owner, stale)
		}
	}
	oc, release, err := o.acquire(owner)
	if err != nil {
		return err
	}
	_, err = oc.set.getSession(withSignInAttempt(ctx))
	release()
	if err != nil {
		if e := oc.auth.takeErr(); e != nil {
			return e
		}
		return err
	}
	o.invalidate(owner)
	return nil
}

// acquire returns owner's connection (creating it) marked in use; release
// must be called once the use ends.
func (o *oauthServer) acquire(owner string) (*ownerConn, func(), error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return nil, nil, mcp.ErrConnectionClosed
	}
	oc := o.owners[owner]
	if oc == nil {
		oc = o.newOwnerConnLocked(owner)
	}
	oc.inflight++
	oc.lastUse = o.now()
	release := func() {
		o.mu.Lock()
		oc.inflight--
		oc.lastUse = o.now()
		o.mu.Unlock()
	}
	return oc, release, nil
}

// newOwnerConnLocked builds owner's connection and registers it; o.mu must be
// held.
func (o *oauthServer) newOwnerConnLocked(owner string) *ownerConn {
	if len(o.owners) >= maxOwnerConns {
		o.evictLocked()
	}
	oc := o.buildOwnerConn(owner)
	o.owners[owner] = oc
	return oc
}

// buildOwnerConn builds a connection for owner without registering it.
func (o *oauthServer) buildOwnerConn(owner string) *ownerConn {
	a := &ownerAuth{o: o, owner: owner, sem: make(chan struct{}, 1)}
	if o.hasToken(owner) {
		a.ts = o.ownerSource(owner)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "omnis", Version: "dev"}, withAppsCapability(&mcp.ClientOptions{
		ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) { o.invalidate(owner) },
	}))
	transport := &ownerTransport{o: o, auth: a}
	set := newServerToolset(o.srv.Name, client, transport)
	set.appsOff = !o.srv.appsOn()
	set.permissions = o.srv.effectivePermissions()
	if o.pool != nil {
		set.onList = o.pool.recordTools
	}
	return &ownerConn{owner: owner, set: set, auth: a}
}

// connectAhead signs owner in from the UI (Pool.Connect) on a connection of
// its own, closed once it ends. Using the owner's shared connection would make
// an abandoned UI sign-in hold its toolset lock: the agent's next call could
// then neither use nor replace that connection, and would wait for the UI
// sign-in to expire instead of raising its own card (SignIns lets a card
// supersede a sign-in the user never opened).
func (o *oauthServer) connectAhead(ctx context.Context, owner string) error {
	if o.pool.oauthEnv() == nil {
		return errOAuthUnavailable
	}
	oc := o.buildOwnerConn(owner)
	_, err := oc.set.getSession(withSignInAttempt(ctx))
	if cerr := oc.set.Close(); cerr != nil {
		log.Printf("mcp %s: closing a sign-in connection: %v", o.srv.Name, cerr)
	}
	if err != nil {
		if e := oc.auth.takeErr(); e != nil {
			return e
		}
		return err
	}
	// The owner's shared connection, if idle, was built before this token
	// existed: let the next call build a fresh one that loads it.
	o.mu.Lock()
	stale := o.owners[owner]
	o.mu.Unlock()
	if stale != nil {
		o.dropConn(owner, stale)
	}
	o.invalidate(owner)
	return nil
}

// evictLocked closes the least recently used idle connection.
func (o *oauthServer) evictLocked() {
	var victim *ownerConn
	for _, oc := range o.owners {
		if oc.inflight == 0 && (victim == nil || oc.lastUse.Before(victim.lastUse)) {
			victim = oc
		}
	}
	if victim != nil {
		delete(o.owners, victim.owner)
		go o.closeConn(victim)
	}
}

// sweep closes the connections unused for ownerIdleTimeout (tokens stay).
func (o *oauthServer) sweep() {
	o.mu.Lock()
	now := o.now()
	var idle []*ownerConn
	for owner, oc := range o.owners {
		if oc.inflight == 0 && now.Sub(oc.lastUse) >= ownerIdleTimeout {
			delete(o.owners, owner)
			idle = append(idle, oc)
		}
	}
	o.mu.Unlock()
	for _, oc := range idle {
		o.closeConn(oc)
	}
}

func (o *oauthServer) closeConn(oc *ownerConn) {
	if err := oc.set.Close(); err != nil {
		log.Printf("mcp %s: closing an owner connection: %v", o.srv.Name, err)
	}
	if o.cached != nil {
		o.cached.forgetKey(oc.owner)
	}
}

// dropConn closes owner's connection if it is still oc and no call uses it
// (a call in flight may be signing in again).
func (o *oauthServer) dropConn(owner string, oc *ownerConn) {
	o.mu.Lock()
	if o.owners[owner] != oc || oc.inflight > 0 {
		o.mu.Unlock()
		return
	}
	delete(o.owners, owner)
	o.mu.Unlock()
	o.closeConn(oc)
	o.invalidate(owner)
}

// dropOwner closes owner's connection, whatever it is.
func (o *oauthServer) dropOwner(owner string) {
	o.mu.Lock()
	oc := o.owners[owner]
	delete(o.owners, owner)
	o.mu.Unlock()
	if oc != nil {
		o.closeConn(oc)
	}
	o.invalidate(owner)
}

// hasConn reports whether owner has an open connection entry (tests).
func (o *oauthServer) hasConn(owner string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	_, ok := o.owners[owner]
	return ok
}

// Close closes every owner connection.
func (o *oauthServer) Close() error {
	o.mu.Lock()
	o.closed = true
	conns := make([]*ownerConn, 0, len(o.owners))
	for _, oc := range o.owners {
		conns = append(conns, oc)
	}
	o.owners = map[string]*ownerConn{}
	o.mu.Unlock()
	var first error
	for _, oc := range conns {
		if err := oc.set.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// signedIn is called once owner's sign-in succeeded.
func (o *oauthServer) signedIn(owner string) {
	o.invalidate(owner)
	o.pool.InvalidateOwner(o.srv.Name, owner)
}

// errInputsNeeded: a header's ${input:} has no answer yet for this owner and
// none may be asked here (outside a tool call).
var errInputsNeeded = errors.New("mcp: an input of this server's headers must be answered first")

// ownerTransport opens owner's connection with the server's headers, their
// ${input:} references resolved for owner (Authorization is the OAuth
// handler's and is never taken from the configuration).
type ownerTransport struct {
	o    *oauthServer
	auth *ownerAuth
}

func (t *ownerTransport) Connect(ctx context.Context) (mcp.Connection, error) {
	headers, err := t.o.resolveHeaders(ctx, toolCallSignIn(ctx))
	if err != nil {
		return nil, err
	}
	return (&mcp.StreamableClientTransport{
		Endpoint:     t.o.srv.URL,
		HTTPClient:   httpClientWithHeaders(headers),
		OAuthHandler: t.auth,
	}).Connect(ctx)
}

// resolveHeaders returns the configured headers minus Authorization, with
// every ${input:} reference replaced by ctx's owner's answer. It asks only
// when ask is set; otherwise a missing answer is errInputsNeeded.
func (o *oauthServer) resolveHeaders(ctx context.Context, ask bool) (map[string]string, error) {
	out := make(map[string]string, len(o.srv.Headers))
	for k, v := range o.srv.Headers {
		if strings.EqualFold(k, "Authorization") {
			continue
		}
		var rerr error
		val := inputRefRe.ReplaceAllStringFunc(v, func(m string) string {
			if rerr != nil {
				return m
			}
			id := inputRefRe.FindStringSubmatch(m)[1]
			in, ok := lookupInput(o.inputs, id)
			switch {
			case !ok:
				rerr = fmt.Errorf("mcp server %q: header %s uses unknown input %q", o.srv.Name, k, id)
			case o.pool.resolver == nil:
				rerr = fmt.Errorf("mcp server %q: header %s needs input %q, but omnis cannot ask for inputs here", o.srv.Name, k, id)
			default:
				if val, ok := o.pool.resolver.cached(ctx, id); ok {
					return val
				}
				if !ask {
					rerr = errInputsNeeded
					return m
				}
				val, err := o.pool.resolver.Resolve(ctx, in)
				if err != nil {
					rerr = err
					return m
				}
				return val
			}
			return m
		})
		if rerr != nil {
			return nil, rerr
		}
		out[k] = val
	}
	return out, nil
}

// inputsReady reports whether every header input has an answer for ctx's
// owner (a listing must not ask).
func (o *oauthServer) inputsReady(ctx context.Context) bool {
	_, err := o.resolveHeaders(ctx, false)
	return err == nil
}

// discoverIssuer finds the authorization server of the protected resource the
// way go-sdk does (RFC 9728 metadata from the challenge, then at the
// endpoint's path, then at the root; else the server's origin), so a client
// registration can be looked up before go-sdk runs the flow.
func (o *oauthServer) discoverIssuer(ctx context.Context, challenges []oauthex.Challenge, hc *http.Client) (string, error) {
	o.issuerMu.Lock()
	defer o.issuerMu.Unlock()
	if o.issuer != "" {
		return o.issuer, nil
	}
	ru, err := url.Parse(o.srv.URL)
	if err != nil {
		return "", fmt.Errorf("mcp %s: invalid url: %w", o.srv.Name, err)
	}
	type candidate struct{ metaURL, resource string }
	var cands []candidate
	for _, c := range challenges {
		if strings.EqualFold(c.Scheme, "bearer") && c.Params["resource_metadata"] != "" {
			cands = append(cands, candidate{c.Params["resource_metadata"], o.srv.URL})
			break
		}
	}
	mu := *ru
	mu.RawQuery, mu.Fragment = "", ""
	mu.Path = "/.well-known/oauth-protected-resource/" + strings.TrimLeft(ru.Path, "/")
	cands = append(cands, candidate{mu.String(), o.srv.URL})
	root := *ru
	root.Path, root.RawQuery, root.Fragment = "", "", ""
	mu.Path = "/.well-known/oauth-protected-resource"
	cands = append(cands, candidate{mu.String(), root.String()})
	for _, c := range cands {
		prm, err := oauthex.GetProtectedResourceMetadata(ctx, c.metaURL, c.resource, hc)
		if err != nil || prm == nil {
			continue
		}
		if len(prm.AuthorizationServers) == 0 {
			return "", fmt.Errorf("mcp %s: protected resource metadata names no authorization server", o.srv.Name)
		}
		o.issuer = prm.AuthorizationServers[0]
		return o.issuer, nil
	}
	o.issuer = root.String()
	return o.issuer, nil
}

// ---- the per-owner OAuth handler ----

// ownerAuth is owner's auth.OAuthHandler for one server. It serves the stored
// token (refreshed and written back) and, on a 401 inside a tool call, runs
// go-sdk's authorization-code flow.
type ownerAuth struct {
	o     *oauthServer
	owner string
	sem   chan struct{} // one authorization at a time

	mu       sync.Mutex
	ts       oauth2.TokenSource
	inner    *auth.AuthorizationCodeHandler
	innerKey string // issuer + "\n" + redirect URI of inner
	stored   bool   // inner uses a client from the shared client store
	issuer   string
	redirect string
	lastErr  error
	stepUp   bool // the running authorization answers insufficient_scope
}

// TokenSource implements auth.OAuthHandler.
func (a *ownerAuth) TokenSource(context.Context) (oauth2.TokenSource, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.ts == nil {
		return nil, nil
	}
	return a.ts, nil
}

func (a *ownerAuth) setErr(err error) {
	a.mu.Lock()
	a.lastErr = err
	a.mu.Unlock()
}

// fail records a sign-in failure for the call (and for takeErr).
func (a *ownerAuth) fail(ctx context.Context, err error) {
	attemptFrom(ctx).set(err)
	a.setErr(err)
}

// signInAttempt remembers, for one tool call or connect, that a sign-in
// already failed.
type signInAttempt struct {
	mu  sync.Mutex
	err error
}

type signInAttemptKey struct{}

// withSignInAttempt gives ctx its own attempt record.
func withSignInAttempt(ctx context.Context) context.Context {
	return context.WithValue(ctx, signInAttemptKey{}, &signInAttempt{})
}

func withSignInAttemptIfNone(ctx context.Context) context.Context {
	if attemptFrom(ctx) != nil {
		return ctx
	}
	return withSignInAttempt(ctx)
}

func attemptFrom(ctx context.Context) *signInAttempt {
	at, _ := ctx.Value(signInAttemptKey{}).(*signInAttempt)
	return at
}

func (at *signInAttempt) set(err error) {
	if at == nil {
		return
	}
	at.mu.Lock()
	if at.err == nil {
		at.err = err
	}
	at.mu.Unlock()
}

func (at *signInAttempt) failure() error {
	if at == nil {
		return nil
	}
	at.mu.Lock()
	defer at.mu.Unlock()
	return at.err
}

// takeErr returns and clears the last sign-in failure.
func (a *ownerAuth) takeErr() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	err := a.lastErr
	a.lastErr = nil
	return err
}

func (a *ownerAuth) currentAccessToken() string {
	a.mu.Lock()
	ts := a.ts
	a.mu.Unlock()
	if ts == nil {
		return ""
	}
	tok, err := ts.Token()
	if err != nil || tok == nil {
		return ""
	}
	return tok.AccessToken
}

func drainClose(resp *http.Response) {
	if resp != nil && resp.Body != nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
}

// bearerError is the error of the Bearer challenge.
func bearerError(cs []oauthex.Challenge) string {
	for _, c := range cs {
		if strings.EqualFold(c.Scheme, "bearer") && c.Params["error"] != "" {
			return c.Params["error"]
		}
	}
	return ""
}

// Authorize implements auth.OAuthHandler.
func (a *ownerAuth) Authorize(ctx context.Context, req *http.Request, resp *http.Response) error {
	challenges, _ := oauthex.ParseWWWAuthenticate(resp.Header.Values("WWW-Authenticate"))
	if resp.StatusCode == http.StatusForbidden && bearerError(challenges) != "insufficient_scope" {
		// As go-sdk: only insufficient_scope steps up; retry and let the
		// response surface.
		drainClose(resp)
		return nil
	}
	sent := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")
	if err := checkSignIn(ctx, a.o.srv.Name); err != nil {
		// No sign-in possible here (a listing, a session's background
		// request, an unattended run): decide at once, never behind another
		// call's open card.
		drainClose(resp)
		if cur := a.currentAccessToken(); cur != "" && cur != sent {
			return nil // another call signed in or refreshed meanwhile
		}
		if resp.StatusCode == http.StatusUnauthorized {
			a.dropToken(sent)
		}
		a.fail(ctx, err)
		return err
	}
	select {
	case a.sem <- struct{}{}:
	case <-ctx.Done():
		drainClose(resp)
		return ctx.Err()
	}
	defer func() { <-a.sem }()

	// Another call signed in or refreshed since this request went out.
	if cur := a.currentAccessToken(); cur != "" && cur != sent {
		drainClose(resp)
		return nil
	}
	// One call asks at most once: go-sdk may send several requests while
	// connecting (a discovery, then a legacy initialize), each meeting the
	// same 401 once the user declined.
	if err := attemptFrom(ctx).failure(); err != nil {
		drainClose(resp)
		a.setErr(err)
		return err
	}
	h, err := a.handler(ctx, challenges)
	if err != nil {
		drainClose(resp)
		a.fail(ctx, err)
		return err
	}
	a.mu.Lock()
	a.stepUp = resp.StatusCode == http.StatusForbidden // insufficient_scope (checked above)
	a.mu.Unlock()
	err = h.Authorize(ctx, req, resp) // closes resp
	switch {
	case err == nil:
		a.o.signedIn(a.owner)
		return nil
	case errors.Is(err, ErrSignedInElsewhere):
		// A concurrent call's sign-in succeeded; its token is stored once
		// its code exchange ends.
		if ts := a.awaitStoredToken(ctx); ts != nil {
			a.mu.Lock()
			a.ts = ts
			a.mu.Unlock()
			a.o.signedIn(a.owner)
			return nil
		}
	case isInvalidClient(err):
		a.forgetStoredClient()
	case isNoRegistrationMethod(err):
		err = fmt.Errorf("%s requires a pre-registered OAuth client: set oauth.client_id (%w)", a.o.srv.Name, err)
	}
	a.fail(ctx, err)
	return err
}

// isNoRegistrationMethod reports go-sdk's error for an authorization server
// that offers neither dynamic registration nor a client metadata document,
// with no configured client id. go-sdk has no sentinel for it.
func isNoRegistrationMethod(err error) bool {
	return err != nil && strings.Contains(err.Error(), "no configured client registration methods are supported")
}

// signedInElsewhereWait bounds the wait for a concurrent call's token.
const signedInElsewhereWait = 30 * time.Second

// awaitStoredToken waits for owner's stored token (the concurrent sign-in's
// code exchange runs after its fetcher returned).
func (a *ownerAuth) awaitStoredToken(ctx context.Context) oauth2.TokenSource {
	deadline := time.Now().Add(signedInElsewhereWait)
	for {
		if a.o.hasToken(a.owner) {
			return a.o.ownerSource(a.owner)
		}
		if time.Now().After(deadline) {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// dropToken forgets owner's refused token (sent; "" when none was sent
// because its refresh failed).
func (a *ownerAuth) dropToken(sent string) {
	store := a.o.tokens(a.owner)
	var err error
	if sent == "" {
		err = store.Delete(a.o.srv.Name)
	} else {
		err = store.deleteIf(a.o.srv.Name, a.o.srv.URL, sent)
	}
	if err != nil {
		log.Printf("mcp %s: dropping a refused token: %v", a.o.srv.Name, err)
	}
	a.mu.Lock()
	a.ts = nil
	a.mu.Unlock()
	a.o.invalidate(a.owner)
}

// forgetStoredClient drops a stored client the provider rejected, so the next
// sign-in registers again.
func (a *ownerAuth) forgetStoredClient() {
	a.mu.Lock()
	stored, issuer, redirect := a.stored, a.issuer, a.redirect
	if stored {
		a.inner = nil
	}
	a.mu.Unlock()
	if !stored {
		return
	}
	if err := OAuthClientsIn(paths.ConfigWriteDir()).Delete(issuer, redirect); err != nil {
		log.Printf("mcp %s: forgetting a rejected client: %v", a.o.srv.Name, err)
	}
}

// isInvalidClient reports an OAuth error response "invalid_client" (RFC 6749
// §5.2): the client was deleted or never existed at the provider.
func isInvalidClient(err error) bool {
	var re *oauth2.RetrieveError
	return errors.As(err, &re) && re.ErrorCode == "invalid_client"
}

// handler returns the authorization-code handler for the current issuer and
// redirect URI, building it when either changed.
func (a *ownerAuth) handler(ctx context.Context, challenges []oauthex.Challenge) (*auth.AuthorizationCodeHandler, error) {
	env := a.o.pool.oauthEnv()
	if env == nil || env.Fetcher == nil || env.RedirectURI == nil {
		return nil, errOAuthUnavailable
	}
	redirect, err := env.RedirectURI(a.owner)
	if err != nil {
		return nil, err
	}
	issuer, err := a.o.discoverIssuer(ctx, challenges, env.httpClient())
	if err != nil {
		return nil, err
	}
	key := issuer + "\n" + redirect
	a.mu.Lock()
	if a.inner != nil && a.innerKey == key {
		h := a.inner
		a.mu.Unlock()
		return h, nil
	}
	a.mu.Unlock()

	name, conf := a.o.srv.Name, a.o.srv.OAuth
	cimd := ""
	if env.ClientMetadataURL != nil {
		cimd = env.ClientMetadataURL(a.owner)
	}
	cfg := &auth.AuthorizationCodeHandlerConfig{
		RedirectURL: redirect,
		AuthorizationCodeFetcher: func(ctx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
			return env.Fetcher(a.owner, name, sessionIDFromContext(ctx), a.o.srv.URL)(ctx, args)
		},
		RequestRefreshToken: true,
		Client:              env.httpClient(),
		DynamicClientRegistrationConfig: &auth.DynamicClientRegistrationConfig{
			Metadata: &oauthex.ClientRegistrationMetadata{
				ClientName:              "Omnis",
				RedirectURIs:            []string{redirect},
				TokenEndpointAuthMethod: "none",
				GrantTypes:              []string{"authorization_code", "refresh_token"},
				ResponseTypes:           []string{"code"},
			},
		},
	}
	if cimd != "" {
		cfg.ClientIDMetadataDocumentConfig = &auth.ClientIDMetadataDocumentConfig{URL: cimd}
	}
	stored := false
	configuredID := ""
	if conf != nil && strings.TrimSpace(conf.ClientID) != "" {
		configuredID = strings.TrimSpace(conf.ClientID)
		creds := &oauthex.ClientCredentials{ClientID: configuredID}
		if secret := resolveSecretRef(conf.ClientSecret); secret != "" {
			creds.ClientSecretAuth = &oauthex.ClientSecretAuth{ClientSecret: secret}
		}
		cfg.PreregisteredClient = creds
	} else if c, ok := OAuthClientsIn(paths.ConfigWriteDir()).Load(issuer, redirect); ok {
		cfg.PreregisteredClient = c
		stored = true
	}
	if conf != nil && len(conf.Scopes) > 0 {
		configured := append([]string(nil), conf.Scopes...)
		cfg.ScopeFilter = func(discovered []string) []string {
			a.mu.Lock()
			stepUp := a.stepUp
			a.mu.Unlock()
			return narrowScopes(discovered, configured, stepUp)
		}
	}
	cfg.NewTokenSource = func(ctx context.Context, c *oauth2.Config, tok *oauth2.Token) (oauth2.TokenSource, error) {
		var base oauth2.TokenSource = oauth2.StaticTokenSource(tok)
		if tok.RefreshToken != "" {
			base = c.TokenSource(ctx, tok)
		}
		// A client go-sdk registered is shared with every owner.
		if !stored && c.ClientID != configuredID && c.ClientID != cimd {
			creds := &oauthex.ClientCredentials{ClientID: c.ClientID}
			if c.ClientSecret != "" {
				creds.ClientSecretAuth = &oauthex.ClientSecretAuth{ClientSecret: c.ClientSecret}
			}
			if err := OAuthClientsIn(paths.ConfigWriteDir()).Save(issuer, redirect, creds); err != nil {
				log.Printf("mcp %s: saving the registered client: %v", name, err)
			}
		}
		gc := &grantClient{TokenURL: c.Endpoint.TokenURL, ClientID: c.ClientID, AuthStyle: c.Endpoint.AuthStyle, Issuer: issuer}
		ts := a.persisting(base, gc, append([]string(nil), c.Scopes...))
		a.mu.Lock()
		a.ts = ts
		a.mu.Unlock()
		return ts, nil
	}
	h, err := auth.NewAuthorizationCodeHandler(cfg)
	if err != nil {
		return nil, fmt.Errorf("mcp %s: %w", name, err)
	}
	a.mu.Lock()
	a.inner, a.innerKey, a.stored, a.issuer, a.redirect = h, key, stored, issuer, redirect
	a.mu.Unlock()
	return h, nil
}

// narrowScopes applies oauth.scopes to the scopes go-sdk is about to request:
// the discovered ones that are configured, or the configured list when none
// were discovered. On a step-up the scopes come from the insufficient_scope
// challenge and are all kept (dropping one would loop on the same 403), with
// the configured ones added so a new handler does not lose them.
func narrowScopes(discovered, configured []string, stepUp bool) []string {
	if stepUp {
		out := append([]string(nil), discovered...)
		for _, c := range configured {
			if !slices.Contains(out, c) {
				out = append(out, c)
			}
		}
		return out
	}
	if len(discovered) == 0 {
		return append([]string(nil), configured...)
	}
	var out []string
	for _, d := range discovered {
		if slices.Contains(configured, d) {
			out = append(out, d)
		}
	}
	if len(out) == 0 {
		// None of the configured scopes is advertised: ask for the configured
		// ones (least privilege), never for nothing (which providers read as
		// "the default scopes").
		return append([]string(nil), configured...)
	}
	return out
}

// persisting wraps a token source so each new token is written to owner's
// store with how to refresh it.
func (a *ownerAuth) persisting(base oauth2.TokenSource, gc *grantClient, scopes []string) oauth2.TokenSource {
	store, name, resource := a.o.tokens(a.owner), a.o.srv.Name, a.o.srv.URL
	return persistingTokenSource(base, func(t *oauth2.Token) error {
		err := store.saveEntry(name, resource, tokenEntry{Token: t, Scopes: scopes, Client: gc})
		if err != nil {
			log.Printf("mcp %s: saving a token: %v", name, err)
		}
		return err
	})
}

// savedSource returns the source of owner's stored token, refreshing it with
// the client it was issued to; nil when owner has none.
func (a *ownerAuth) savedSource() oauth2.TokenSource {
	e, ok := a.o.tokens(a.owner).loadEntry(a.o.srv.Name, a.o.srv.URL)
	if !ok {
		return nil
	}
	var base oauth2.TokenSource = oauth2.StaticTokenSource(e.Token)
	if e.Token.RefreshToken != "" && e.Client != nil && e.Client.TokenURL != "" {
		cfg := &oauth2.Config{
			ClientID:     e.Client.ClientID,
			ClientSecret: a.secretFor(e.Client),
			Endpoint:     oauth2.Endpoint{TokenURL: e.Client.TokenURL, AuthStyle: e.Client.AuthStyle},
		}
		ctx := context.WithValue(context.Background(), oauth2.HTTPClient, a.o.pool.oauthEnv().httpClient())
		base = &rejectedClientSource{src: cfg.TokenSource(ctx, e.Token), a: a, gc: e.Client}
	}
	return a.persisting(base, e.Client, e.Scopes)
}

// storedSource is the one refreshing source of an owner's stored token,
// shared by the owner's connections and the events polls: two sources
// holding the same refresh token would each spend it, and a provider rotating
// refresh tokens refuses the second use (or revokes the whole grant).
type storedSource struct {
	mu   sync.Mutex
	ts   oauth2.TokenSource
	base *oauth2.Token // the stored token ts was built from
	cur  *oauth2.Token // the last token ts returned
}

// ownerSource returns a token source reading owner's stored token through
// the shared source (see storedToken).
func (o *oauthServer) ownerSource(owner string) oauth2.TokenSource {
	return ownerStoredSource{o: o, owner: owner}
}

type ownerStoredSource struct {
	o     *oauthServer
	owner string
}

func (s ownerStoredSource) Token() (*oauth2.Token, error) { return s.o.storedToken(s.owner) }

// sameToken reports whether a and b are the same grant state.
func sameToken(a, b *oauth2.Token) bool {
	return a != nil && b != nil && a.AccessToken == b.AccessToken && a.RefreshToken == b.RefreshToken
}

// storedToken returns owner's stored token, refreshed when it expired, one
// caller at a time per owner. The source is rebuilt only when the stored
// entry was replaced by someone else (a new sign-in); no stored token is an
// invalid_grant error, so go-sdk sends no header and a 401 follows.
func (o *oauthServer) storedToken(owner string) (*oauth2.Token, error) {
	o.srcMu.Lock()
	ss := o.srcs[owner]
	if ss == nil {
		ss = &storedSource{}
		o.srcs[owner] = ss
	}
	o.srcMu.Unlock()

	ss.mu.Lock()
	defer ss.mu.Unlock()
	e, ok := o.tokens(owner).loadEntry(o.srv.Name, o.srv.URL)
	if !ok || e.Token == nil {
		ss.ts, ss.base, ss.cur = nil, nil, nil
		return nil, &oauth2.RetrieveError{ErrorCode: "invalid_grant", ErrorDescription: "no stored token"}
	}
	if ss.ts == nil || !(sameToken(e.Token, ss.base) || sameToken(e.Token, ss.cur)) {
		ss.ts = (&ownerAuth{o: o, owner: owner, sem: make(chan struct{}, 1)}).savedSource()
		ss.base, ss.cur = e.Token, nil
		if ss.ts == nil {
			return nil, &oauth2.RetrieveError{ErrorCode: "invalid_grant", ErrorDescription: "no stored token"}
		}
	}
	tok, err := ss.ts.Token()
	if err != nil {
		return nil, err
	}
	ss.cur = tok
	return tok, nil
}

// storedAccessToken returns owner's access token for a request made outside
// any tool call (an events poll): through the token source of owner's open
// connection when there is one, else the shared source of the stored token
// (refreshed when it expired, bounded by the OAuth HTTP client's timeout). It
// never signs anyone in: no token, or a refresh the authorization server
// refused, is ErrNeedsSignIn.
func (o *oauthServer) storedAccessToken(owner string) (string, error) {
	var ts oauth2.TokenSource
	o.mu.Lock()
	oc := o.owners[owner]
	o.mu.Unlock()
	if oc != nil {
		oc.auth.mu.Lock()
		ts = oc.auth.ts
		oc.auth.mu.Unlock()
	}
	if ts == nil {
		ts = o.ownerSource(owner)
	}
	tok, err := ts.Token()
	if err != nil {
		var re *oauth2.RetrieveError
		if errors.As(err, &re) {
			return "", ErrNeedsSignIn
		}
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return "", fmt.Errorf("refreshing the access token failed: %w", err)
	}
	if tok == nil || tok.AccessToken == "" {
		return "", ErrNeedsSignIn
	}
	return tok.AccessToken, nil
}

// secretFor returns the secret of the client a stored token was issued to: the
// configured one, or the one registered in the shared client store.
func (a *ownerAuth) secretFor(gc *grantClient) string {
	if conf := a.o.srv.OAuth; conf != nil && strings.TrimSpace(conf.ClientID) == gc.ClientID {
		return resolveSecretRef(conf.ClientSecret)
	}
	env := a.o.pool.oauthEnv()
	if gc.Issuer == "" || env == nil || env.RedirectURI == nil {
		return ""
	}
	redirect, err := env.RedirectURI(a.owner)
	if err != nil {
		return ""
	}
	c, ok := OAuthClientsIn(paths.ConfigWriteDir()).Load(gc.Issuer, redirect)
	if !ok || c.ClientID != gc.ClientID || c.ClientSecretAuth == nil {
		return ""
	}
	return c.ClientSecretAuth.ClientSecret
}

// rejectedClientSource turns a refresh refused with invalid_client into
// invalid_grant (so go-sdk sends no header and the 401 leads to a new
// sign-in) and drops that client from the shared store.
type rejectedClientSource struct {
	src oauth2.TokenSource
	a   *ownerAuth
	gc  *grantClient
}

func (r *rejectedClientSource) Token() (*oauth2.Token, error) {
	tok, err := r.src.Token()
	var re *oauth2.RetrieveError
	if err == nil || !errors.As(err, &re) || re.ErrorCode != "invalid_client" {
		return tok, err
	}
	if env := r.a.o.pool.oauthEnv(); r.gc.Issuer != "" && env != nil && env.RedirectURI != nil {
		if redirect, rerr := env.RedirectURI(r.a.owner); rerr == nil {
			store := OAuthClientsIn(paths.ConfigWriteDir())
			if c, ok := store.Load(r.gc.Issuer, redirect); ok && c.ClientID == r.gc.ClientID {
				_ = store.Delete(r.gc.Issuer, redirect)
			}
		}
	}
	return nil, &oauth2.RetrieveError{Response: re.Response, Body: re.Body, ErrorCode: "invalid_grant", ErrorDescription: re.ErrorDescription}
}

// ---- the placeholder tool ----

// connectTool is connect_<server>: the one tool of an OAuth server before its
// caller signed in. Calling it runs the sign-in.
type connectTool struct{ o *oauthServer }

func (c *connectTool) Name() string { return connectToolName(c.o.srv.Name) }

// connectToolName is connect_<server> as a valid tool name: every character
// outside [A-Za-z0-9_-] becomes '_', and the whole is cut to 64 characters.
func connectToolName(server string) string {
	b := []byte(connectToolPrefix)
	for _, r := range server {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			b = append(b, byte(r))
		default:
			b = append(b, '_')
		}
		if len(b) >= maxToolNameLen {
			break
		}
	}
	return string(b[:min(len(b), maxToolNameLen)])
}

// maxToolNameLen is the longest tool name providers accept.
const maxToolNameLen = 64

func (c *connectTool) Description() string {
	return fmt.Sprintf("Sign in to %s to use its tools: %s", c.o.srv.Name, c.o.srv.URL)
}
func (c *connectTool) IsLongRunning() bool { return false }
func (c *connectTool) Declaration() *genai.FunctionDeclaration {
	return &genai.FunctionDeclaration{
		Name:        c.Name(),
		Description: c.Description(),
		// One optional parameter: some providers drop streamed calls to a
		// tool without parameters.
		ParametersJsonSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"reason": map[string]any{"type": "string", "description": "Why you need this server (optional)."},
			},
		},
	}
}

// OmnisSignInPlaceholder marks this tool for the permission gate
// (core/permissions.SignInPlaceholder): it only opens a sign-in card, and a
// name or argument rule could not tell it from a real tool called connect_x.
func (c *connectTool) OmnisSignInPlaceholder() bool { return true }

func (c *connectTool) MCPAnnotations() *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{ReadOnlyHint: true}
}
func (c *connectTool) ProcessRequest(_ adk.ToolContext, req *model.LLMRequest) error {
	return toolutils.PackTool(req, c)
}

// Run signs the caller in.
func (c *connectTool) Run(ctx adk.ToolContext, _ any) (map[string]any, error) {
	cctx, end := toolCallContext(ctx)
	defer end()
	owner, err := ownerOf(cctx)
	if err != nil {
		return nil, err
	}
	if err := c.o.connect(cctx, owner); err != nil {
		return nil, err
	}
	return map[string]any{"output": fmt.Sprintf("Connected to %s; its tools are available from your next step", c.o.srv.Name)}, nil
}

var (
	_ tool.Toolset      = (*oauthServer)(nil)
	_ io.Closer         = (*oauthServer)(nil)
	_ auth.OAuthHandler = (*ownerAuth)(nil)
	_ AnnotatedTool     = (*connectTool)(nil)
	_ toolCaller        = (*oauthServer)(nil)
)
