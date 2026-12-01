package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
)

// fakeOAuth is a local authorization server plus an MCP server at /mcp
// protected by auth.RequireBearerToken, all on one httptest server.
//
// /authorize answers with a redirect to the client's redirect URI carrying a
// code (the test reads the Location instead of following it); the user the
// code is for is the test_user query parameter the test adds.
type fakeOAuth struct {
	srv *httptest.Server

	// cimd makes the AS advertise client_id_metadata_document_supported.
	cimd bool
	// prmScopes is the protected resource's scopes_supported.
	prmScopes []string
	// requireScope, when set, answers 403 insufficient_scope to a token
	// without it.
	requireScope string
	// pingErr is the outcome of the "pingback" tool's ping: the tool revokes
	// every token, then pings the client (a server-initiated request the
	// client answers with a POST).
	pingErr error
	// tokenDelay holds every /token answer back this long (a hung AS).
	tokenDelay time.Duration
	// noDCR hides the registration endpoint (an AS like GitHub's).
	noDCR bool

	mu         sync.Mutex
	registers  int
	clients    map[string]bool     // registered client ids
	codes      map[string]fcode    // code → grant
	tokens     map[string]ftoken   // access token → grant
	refreshes  map[string]frefresh // refresh token → grant
	allTeams   []string            // every X-Team header received at /mcp
	resources  []string            // every resource parameter received
	clientIDs  []string            // every client_id received at /authorize
	authHeader []string            // every Authorization header at /mcp
	authorizes int
	scopes     []string            // every scope parameter received at /authorize
	teams      map[string][]string // token user → X-Team headers received
	seq        int
}

type fcode struct {
	user, clientID, challenge, redirect, scope string
}

type ftoken struct {
	user  string
	exp   time.Time
	scope string
}

type frefresh struct {
	user, clientID, scope string
}

func newFakeOAuth(t *testing.T, cimd bool) *fakeOAuth {
	t.Helper()
	f := &fakeOAuth{
		cimd:      cimd,
		clients:   map[string]bool{},
		codes:     map[string]fcode{},
		tokens:    map[string]ftoken{},
		refreshes: map[string]frefresh{},
		teams:     map[string][]string{},
		prmScopes: []string{"read"},
	}
	mux := http.NewServeMux()
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)

	mux.HandleFunc("/.well-known/oauth-authorization-server", f.handleASMeta)
	mux.HandleFunc("/authorize", f.handleAuthorize)
	mux.HandleFunc("/token", f.handleToken)
	mux.HandleFunc("/register", f.handleRegister)
	mux.HandleFunc("/.well-known/oauth-protected-resource/mcp", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		scopes := append([]string(nil), f.prmScopes...)
		f.mu.Unlock()
		auth.ProtectedResourceMetadataHandler(&oauthex.ProtectedResourceMetadata{
			Resource:             f.srv.URL + "/mcp",
			AuthorizationServers: []string{f.srv.URL},
			ScopesSupported:      scopes,
		}).ServeHTTP(w, r)
	})

	server := mcp.NewServer(&mcp.Implementation{Name: "fake", Version: "0"}, nil)
	mcp.AddTool(server, &mcp.Tool{Name: "whoami", Description: "returns the caller"},
		func(_ context.Context, req *mcp.CallToolRequest, _ emptyIn) (*mcp.CallToolResult, any, error) {
			user := ""
			if req.Extra != nil && req.Extra.TokenInfo != nil {
				user = req.Extra.TokenInfo.UserID
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: user}}}, nil, nil
		})
	mcp.AddTool(server, &mcp.Tool{Name: "pingback", Description: "revokes, then pings the client"},
		func(ctx context.Context, req *mcp.CallToolRequest, _ emptyIn) (*mcp.CallToolResult, any, error) {
			f.revoke()
			pctx, cancel := context.WithTimeout(ctx, time.Second)
			defer cancel()
			err := req.Session.Ping(pctx, nil)
			f.mu.Lock()
			f.pingErr = err
			f.mu.Unlock()
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "pinged"}}}, nil, nil
		})
	// MCP Apps: an app-only tool and a UI resource, both naming the caller.
	caller := func(extra *mcp.RequestExtra) string {
		if extra != nil && extra.TokenInfo != nil {
			return extra.TokenInfo.UserID
		}
		return ""
	}
	mcp.AddTool(server, &mcp.Tool{Name: "app_whoami", Description: "app only",
		Meta: mcp.Meta{"ui": map[string]any{"resourceUri": "ui://srv/who.html", "visibility": []any{"app"}}}},
		func(_ context.Context, req *mcp.CallToolRequest, _ emptyIn) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: caller(req.Extra)}}}, nil, nil
		})
	server.AddResource(&mcp.Resource{URI: "ui://srv/who.html", Name: "who", MIMEType: "text/html;profile=mcp-app"},
		func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{
				URI: "ui://srv/who.html", MIMEType: "text/html;profile=mcp-app", Text: "<p>" + caller(req.Extra) + "</p>",
			}}}, nil
		})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
	protected := auth.RequireBearerToken(f.verify, &auth.RequireBearerTokenOptions{
		ResourceMetadataURL: f.srv.URL + "/.well-known/oauth-protected-resource/mcp",
	})(handler)
	mux.Handle("/mcp", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		f.mu.Lock()
		f.authHeader = append(f.authHeader, r.Header.Get("Authorization"))
		tk, valid := f.tokens[tok]
		f.allTeams = append(f.allTeams, r.Header.Get("X-Team"))
		if valid {
			f.teams[tk.user] = append(f.teams[tk.user], r.Header.Get("X-Team"))
		}
		need := f.requireScope
		f.mu.Unlock()
		if valid && need != "" && !slices.Contains(strings.Fields(tk.scope), need) {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer error="insufficient_scope", scope=%q, resource_metadata=%q`,
				need, f.srv.URL+"/.well-known/oauth-protected-resource/mcp"))
			http.Error(w, "insufficient scope", http.StatusForbidden)
			return
		}
		protected.ServeHTTP(w, r)
	}))
	return f
}

func (f *fakeOAuth) url() string { return f.srv.URL + "/mcp" }

func (f *fakeOAuth) verify(_ context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	tk, ok := f.tokens[token]
	if !ok {
		return nil, auth.ErrInvalidToken
	}
	return &auth.TokenInfo{UserID: tk.user, Expiration: tk.exp, Scopes: strings.Fields(tk.scope)}, nil
}

// forgetClient makes the AS reject a registered client (invalid_client).
func (f *fakeOAuth) forgetClient(id string) {
	f.mu.Lock()
	delete(f.clients, id)
	f.mu.Unlock()
}

func (f *fakeOAuth) set(fn func(*fakeOAuth)) {
	f.mu.Lock()
	fn(f)
	f.mu.Unlock()
}

// revoke invalidates every token issued so far (new sign-ins still work).
func (f *fakeOAuth) revoke() {
	f.mu.Lock()
	f.tokens = map[string]ftoken{}
	f.refreshes = map[string]frefresh{}
	f.mu.Unlock()
}

func (f *fakeOAuth) handleASMeta(w http.ResponseWriter, _ *http.Request) {
	meta := map[string]any{
		"issuer":                                f.srv.URL,
		"authorization_endpoint":                f.srv.URL + "/authorize",
		"token_endpoint":                        f.srv.URL + "/token",
		"response_types_supported":              []string{"code"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"none"},
		"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
	}
	f.mu.Lock()
	noDCR := f.noDCR
	f.mu.Unlock()
	if !noDCR {
		meta["registration_endpoint"] = f.srv.URL + "/register"
	}
	if f.cimd {
		meta["client_id_metadata_document_supported"] = true
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(meta)
}

func (f *fakeOAuth) handleRegister(w http.ResponseWriter, r *http.Request) {
	var meta oauthex.ClientRegistrationMetadata
	if err := json.NewDecoder(r.Body).Decode(&meta); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	f.registers++
	f.seq++
	id := fmt.Sprintf("client-%d", f.seq)
	f.clients[id] = true
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"client_id":                  id,
		"redirect_uris":              meta.RedirectURIs,
		"token_endpoint_auth_method": "none",
	})
}

func (f *fakeOAuth) handleAuthorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
		http.Error(w, "PKCE S256 required", http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.authorizes++
	f.resources = append(f.resources, q.Get("resource"))
	f.clientIDs = append(f.clientIDs, q.Get("client_id"))
	f.scopes = append(f.scopes, q.Get("scope"))
	f.seq++
	code := fmt.Sprintf("code-%d", f.seq)
	f.codes[code] = fcode{user: q.Get("test_user"), clientID: q.Get("client_id"), challenge: q.Get("code_challenge"), redirect: q.Get("redirect_uri"), scope: q.Get("scope")}
	loc, _ := url.Parse(q.Get("redirect_uri"))
	lq := loc.Query()
	lq.Set("code", code)
	lq.Set("state", q.Get("state"))
	loc.RawQuery = lq.Encode()
	http.Redirect(w, r, loc.String(), http.StatusFound)
}

func (f *fakeOAuth) handleToken(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	delay := f.tokenDelay
	f.mu.Unlock()
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-r.Context().Done():
			return
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if res := r.Form.Get("resource"); res != "" {
		f.resources = append(f.resources, res)
	}
	tokErr := func(code string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
	}
	cid := r.Form.Get("client_id")
	if u, _, ok := r.BasicAuth(); ok {
		cid, _ = url.QueryUnescape(u)
	}
	if !f.clients[cid] && !strings.HasPrefix(cid, "https://") {
		tokErr("invalid_client")
		return
	}
	var user, scope string
	switch r.Form.Get("grant_type") {
	case "authorization_code":
		c, ok := f.codes[r.Form.Get("code")]
		if !ok {
			tokErr("invalid_grant")
			return
		}
		delete(f.codes, r.Form.Get("code"))
		sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
		if base64.RawURLEncoding.EncodeToString(sum[:]) != c.challenge {
			tokErr("invalid_grant")
			return
		}
		if cid != c.clientID {
			tokErr("invalid_client")
			return
		}
		user, scope = c.user, c.scope
	case "refresh_token":
		g, ok := f.refreshes[r.Form.Get("refresh_token")]
		if !ok {
			tokErr("invalid_grant")
			return
		}
		user, scope = g.user, g.scope
	default:
		tokErr("unsupported_grant_type")
		return
	}
	f.seq++
	at := fmt.Sprintf("at-%s-%d", user, f.seq)
	rt := fmt.Sprintf("rt-%s-%d", user, f.seq)
	f.tokens[at] = ftoken{user: user, exp: time.Now().Add(time.Hour), scope: scope}
	f.refreshes[rt] = frefresh{user: user, clientID: cid, scope: scope}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token":  at,
		"token_type":    "Bearer",
		"refresh_token": rt,
		"expires_in":    3600,
		"scope":         scope,
	})
}

// snapshot returns copies of the recorded values.
func (f *fakeOAuth) snapshot() (registers, authorizes int, resources, clientIDs, headers []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.registers, f.authorizes,
		append([]string(nil), f.resources...),
		append([]string(nil), f.clientIDs...),
		append([]string(nil), f.authHeader...)
}

// tokenUser returns the user an access token was issued to.
func (f *fakeOAuth) tokenUser(at string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tokens[at].user
}

// authorizeAs plays the browser: it opens the authorization URL as user and
// returns the code and state of the redirect.
func (f *fakeOAuth) authorizeAs(t *testing.T, authURL, user string) (code, state string) {
	t.Helper()
	u, err := url.Parse(authURL)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("test_user", user)
	u.RawQuery = q.Encode()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Get(u.String())
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("authorize status %d", resp.StatusCode)
	}
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return loc.Query().Get("code"), loc.Query().Get("state")
}
