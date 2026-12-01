package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"google.golang.org/adk/v2/tool"

	"github.com/blouargant/omnis/core/adk"
	"github.com/blouargant/omnis/internal/askuser"
	mcpcfg "github.com/blouargant/omnis/internal/mcp"
)

// flowAS is a minimal authorization server + protected MCP server (a trimmed
// copy of internal/mcp's test fake): DCR, /authorize answering a redirect with
// a code for the test_user parameter, /token, and a whoami tool.
type flowAS struct {
	srv    *httptest.Server
	mu     sync.Mutex
	seq    int
	codes  map[string]string // code → user
	tokens map[string]string // access token → user
}

type flowEmpty struct{}

func newFlowAS(t *testing.T) *flowAS {
	t.Helper()
	f := &flowAS{codes: map[string]string{}, tokens: map[string]string{}}
	mux := http.NewServeMux()
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                f.srv.URL,
			"authorization_endpoint":                f.srv.URL + "/authorize",
			"token_endpoint":                        f.srv.URL + "/token",
			"registration_endpoint":                 f.srv.URL + "/register",
			"response_types_supported":              []string{"code"},
			"code_challenge_methods_supported":      []string{"S256"},
			"token_endpoint_auth_methods_supported": []string{"none"},
			"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
		})
	})
	mux.HandleFunc("/register", func(w http.ResponseWriter, r *http.Request) {
		var meta oauthex.ClientRegistrationMetadata
		_ = json.NewDecoder(r.Body).Decode(&meta)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"client_id": "client-1", "redirect_uris": meta.RedirectURIs, "token_endpoint_auth_method": "none"})
	})
	mux.HandleFunc("/authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		f.mu.Lock()
		f.seq++
		code := fmt.Sprintf("code-%d", f.seq)
		f.codes[code] = q.Get("test_user")
		f.mu.Unlock()
		loc, _ := url.Parse(q.Get("redirect_uri"))
		lq := loc.Query()
		lq.Set("code", code)
		lq.Set("state", q.Get("state"))
		loc.RawQuery = lq.Encode()
		http.Redirect(w, r, loc.String(), http.StatusFound)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		user, ok := f.codes[r.Form.Get("code")]
		delete(f.codes, r.Form.Get("code"))
		f.seq++
		at := fmt.Sprintf("at-%d", f.seq)
		if ok {
			f.tokens[at] = user
		}
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if !ok {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": at, "token_type": "Bearer", "expires_in": 3600})
	})
	mux.HandleFunc("/.well-known/oauth-protected-resource/mcp", func(w http.ResponseWriter, r *http.Request) {
		auth.ProtectedResourceMetadataHandler(&oauthex.ProtectedResourceMetadata{
			Resource: f.srv.URL + "/mcp", AuthorizationServers: []string{f.srv.URL},
		}).ServeHTTP(w, r)
	})
	server := mcp.NewServer(&mcp.Implementation{Name: "fake", Version: "0"}, nil)
	mcp.AddTool(server, &mcp.Tool{Name: "whoami", Description: "returns the caller"},
		func(_ context.Context, req *mcp.CallToolRequest, _ flowEmpty) (*mcp.CallToolResult, any, error) {
			user := ""
			if req.Extra != nil && req.Extra.TokenInfo != nil {
				user = req.Extra.TokenInfo.UserID
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: user}}}, nil, nil
		})
	verify := func(_ context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		user, ok := f.tokens[token]
		if !ok {
			return nil, auth.ErrInvalidToken
		}
		return &auth.TokenInfo{UserID: user, Expiration: time.Now().Add(time.Hour)}, nil
	}
	mux.Handle("/mcp", auth.RequireBearerToken(verify, &auth.RequireBearerTokenOptions{
		ResourceMetadataURL: f.srv.URL + "/.well-known/oauth-protected-resource/mcp",
	})(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)))
	return f
}

// flowToolCtx is the tool context of one call on session sid.
type flowToolCtx struct {
	adk.ToolContext
	ctx context.Context
	sid string
}

func (c flowToolCtx) SessionID() string           { return c.sid }
func (c flowToolCtx) FunctionCallID() string      { return "call-1" }
func (c flowToolCtx) Deadline() (time.Time, bool) { return c.ctx.Deadline() }
func (c flowToolCtx) Done() <-chan struct{}       { return c.ctx.Done() }
func (c flowToolCtx) Err() error                  { return c.ctx.Err() }
func (c flowToolCtx) Value(k any) any             { return c.ctx.Value(k) }

type runnableTool interface {
	Run(adk.ToolContext, any) (map[string]any, error)
}

func findTool(t *testing.T, list []tool.Tool, name string) runnableTool {
	t.Helper()
	for _, tl := range list {
		if tl.Name() == name {
			if r, ok := tl.(runnableTool); ok {
				return r
			}
		}
	}
	var names []string
	for _, tl := range list {
		names = append(names, tl.Name())
	}
	t.Fatalf("tool %q not in %v", name, names)
	return nil
}

// The whole web sign-in, end to end: a tool call raises an oauth card, the
// browser opens its start link, approves at the provider and comes back to the
// callback; the token is stored and the real tool then runs as that user.
func TestMCPOAuthWebFlowEndToEnd(t *testing.T) {
	as := newFlowAS(t)
	reg := askuser.NewRegistry()
	r, d := newOAuthTestEngine(t, func(d *serverDeps) {
		d.PublicURL = "http://omnis.test"
		d.AskUserRegistry = reg
		d.SignIns = mcpcfg.NewSignIns(reg)
	})
	d.MCPPool.SetOAuth(d.oauthEnv())
	t.Cleanup(func() { d.MCPPool.SetOAuth(nil) })
	srv := mcpcfg.Server{Name: "gh", Type: "http", URL: as.srv.URL + "/mcp", Auth: "oauth"}
	h, err := d.MCPPool.Acquire(srv, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		d.MCPPool.Release(h)
		_ = h.Cached.Close() // ends the owner's MCP session before the AS stops
	})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	tc := flowToolCtx{ctx: ctx, sid: "s1"}
	list, err := h.Toolset.Tools(tc)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := findTool(t, list, "connect_gh").Run(tc, map[string]any{})
		done <- err
	}()

	// The card.
	var q askuser.Question
	for deadline := time.Now().Add(5 * time.Second); ; {
		if qs := reg.Pending("s1"); len(qs) == 1 {
			q = qs[0]
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no sign-in card")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if q.Kind != askuser.KindOAuth || q.Item == nil || q.Item.Name != "gh" {
		t.Fatalf("card = %+v", q)
	}

	// The browser opens the card's link ...
	w := doGet(r, q.Link, nil)
	if w.Code != http.StatusFound {
		t.Fatalf("start = %d %s", w.Code, w.Body)
	}
	authURL, _ := url.Parse(w.Header().Get("Location"))
	if !strings.HasPrefix(authURL.String(), as.srv.URL+"/authorize") {
		t.Fatalf("start redirect = %q", authURL)
	}
	// ... approves at the provider as alice ...
	aq := authURL.Query()
	aq.Set("test_user", "alice")
	authURL.RawQuery = aq.Encode()
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noFollow.Get(authURL.String())
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	cb, _ := url.Parse(resp.Header.Get("Location"))
	if cb.Host != "omnis.test" || cb.Path != "/api/mcp/oauth/callback" {
		t.Fatalf("provider redirect = %q", cb)
	}
	// ... and comes back to omnis.
	if w := doGet(r, cb.Path+"?"+cb.RawQuery, nil); w.Code != http.StatusOK {
		t.Fatalf("callback = %d %s", w.Code, w.Body)
	}
	if err := <-done; err != nil {
		t.Fatalf("connect_gh: %v", err)
	}
	if n := len(reg.Pending("s1")); n != 0 {
		t.Fatalf("card still pending (%d)", n)
	}
	if _, _, ok := mcpcfg.OAuthTokensIn(os.Getenv("OMNIS_HOME")).Load("gh", srv.URL); !ok {
		t.Fatal("token not stored")
	}

	// The real tool now runs as alice.
	list, err = h.Toolset.Tools(tc)
	if err != nil {
		t.Fatal(err)
	}
	out, err := findTool(t, list, "whoami").Run(tc, map[string]any{})
	if err != nil || out["output"] != "alice" {
		t.Fatalf("whoami = %v, %v", out, err)
	}
}
