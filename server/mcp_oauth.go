package main

// Per-user OAuth for MCP servers (spec 2026-12-01): the start and callback
// routes a browser tab follows, the client metadata document, the sign-in
// ahead of time / sign-out routes, and the public base the redirect URI is
// built from.

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/blouargant/omnis/core/events"
	"github.com/blouargant/omnis/internal/identity"
	mcpcfg "github.com/blouargant/omnis/internal/mcp"
	"github.com/blouargant/omnis/internal/sessions"
)

const (
	// oauthCallbackPath is the redirect URI's path under the public base.
	oauthCallbackPath = "/api/mcp/oauth/callback"
	// clientMetadataPath is the Client ID Metadata Document's path.
	clientMetadataPath = "/oauth/client-metadata.json"
	// signInConnectWindow bounds a sign-in started ahead of time: the
	// 10-minute sign-in life plus room for the token exchange after a late
	// callback.
	signInConnectWindow = 11 * time.Minute
	// startAheadWait bounds how long POST …/start waits for a start path. It
	// only expires when another call's sign-in for the same (owner, server)
	// is already pending (that one has a card of its own).
	startAheadWait = 30 * time.Second
	// tokenWait bounds how long the callback's follow-up waits for the token
	// exchange before reporting the owner's state.
	tokenWait = 30 * time.Second
)

// errNoPublicBase is the sign-in error when no redirect URI can be built.
var errNoPublicBase = errors.New("mcp: no public URL for the OAuth redirect: set public_url in server.yaml")

// oauthConnect opens owner's session to server (a seam for tests).
var oauthConnect = func(p *mcpcfg.Pool, ctx context.Context, server, owner string) error {
	return p.Connect(ctx, server, owner)
}

// ---- public base ----

// originStore keeps, per owner, the origin of their latest authenticated
// browser request (scheme://host).
type originStore struct {
	mu sync.Mutex
	m  map[string]string
}

func newOriginStore() *originStore { return &originStore{m: map[string]string{}} }

func (s *originStore) record(owner, origin string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.m[owner] = origin
	s.mu.Unlock()
}

func (s *originStore) get(owner string) string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m[owner]
}

// requestOrigin is the scheme://host the request was addressed to: the scheme
// from X-Forwarded-Proto, else TLS; "" when the Host is unusable.
func requestOrigin(r *http.Request) string {
	host := strings.TrimSpace(r.Host)
	if host == "" || len(host) > 255 || strings.ContainsAny(host, "/\\@?# \t\r\n") {
		return ""
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if p := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0])); p == "http" || p == "https" {
		scheme = p
	}
	return scheme + "://" + strings.ToLower(host)
}

// fromBrowser reports whether a request looks browser-initiated.
func fromBrowser(r *http.Request) bool {
	h := r.Header
	return h.Get("Sec-Fetch-Site") != "" || h.Get("Origin") != "" || h.Get("Referer") != ""
}

// recordBrowserOrigin stores the caller's origin after authentication. A
// request that does not look like a browser's only fills an empty slot, so a
// script cannot replace the origin the user's browser reaches omnis at.
func recordBrowserOrigin(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		if d.Origins != nil {
			if o := requestOrigin(c.Request); o != "" {
				owner := requestLogin(c)
				if fromBrowser(c.Request) || d.Origins.get(owner) == "" {
					d.Origins.record(owner, o)
				}
			}
		}
		c.Next()
	}
}

// publicBase is the base URL owner's browser reaches omnis at: public_url,
// else their latest browser origin plus the base path.
func (d serverDeps) publicBase(owner string) (string, error) {
	if d.PublicURL != "" {
		return d.PublicURL, nil
	}
	if o := d.Origins.get(owner); o != "" {
		return o + d.BasePath, nil
	}
	return "", errNoPublicBase
}

// oauthRedirectURI is the callback URL of owner's sign-ins.
func (d serverDeps) oauthRedirectURI(owner string) (string, error) {
	b, err := d.publicBase(owner)
	if err != nil {
		return "", err
	}
	return b + oauthCallbackPath, nil
}

// clientMetadataURL is the Client ID Metadata Document URL to offer, "" unless
// public_url is set and https. A request-derived base is never a client id:
// it is not stable (it follows whichever address a browser used), so such
// sign-ins register dynamically instead (R13).
func (d serverDeps) clientMetadataURL(string) string {
	if !isHTTPS(d.PublicURL) {
		return ""
	}
	return d.PublicURL + clientMetadataPath
}

func isHTTPS(u string) bool { return strings.HasPrefix(strings.ToLower(u), "https://") }

// oauthEnv is the server's OAuth environment for the MCP pool.
func (d serverDeps) oauthEnv() *mcpcfg.OAuthEnv {
	return &mcpcfg.OAuthEnv{
		Fetcher:           d.SignIns.Fetcher,
		RedirectURI:       d.oauthRedirectURI,
		ClientMetadataURL: d.clientMetadataURL,
	}
}

// ---- routes ----

// handleClientMetadata serves the Client ID Metadata Document. Its URL is
// its client_id, so it exists only under an https public_url; 404 otherwise
// (see clientMetadataURL).
func handleClientMetadata(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		base := d.PublicURL
		if !isHTTPS(base) {
			c.Status(http.StatusNotFound)
			return
		}
		c.Header("Cache-Control", "no-cache")
		c.JSON(http.StatusOK, gin.H{
			"client_id":                  base + clientMetadataPath,
			"client_name":                "Omnis",
			"redirect_uris":              []string{base + oauthCallbackPath},
			"token_endpoint_auth_method": "none",
			"grant_types":                []string{"authorization_code", "refresh_token"},
			"response_types":             []string{"code"},
		})
	}
}

// optionalCookieIdentity sets the cookie identity when a valid platform
// cookie is present and passes through otherwise: a missing, rejected or
// unverifiable cookie counts as absent.
func optionalCookieIdentity(a *cookieAuth) gin.HandlerFunc {
	return func(c *gin.Context) {
		if tok := identity.TokenFromRequest(c.Request, a.cfg.Cookies); tok != "" {
			if id, err := a.validator.Validate(c.Request.Context(), tok); err == nil {
				if id.Login = identity.NormalizeLogin(id.Login); id.Login != "" {
					c.Set("identity", id)
					c.Request = c.Request.WithContext(identity.WithIdentity(c.Request.Context(), id))
				}
			}
		}
		c.Next()
	}
}

// handleOAuthStart consumes a pending sign-in id and redirects to the
// provider. Unknown, expired, used and other users' ids all get the same page.
func handleOAuthStart(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		if d.SignIns == nil {
			oauthPage(c, http.StatusBadRequest, pageInvalid, "")
			return
		}
		authURL, err := d.SignIns.Start(c.Query("id"), requestLogin(c))
		if err != nil {
			oauthPage(c, http.StatusBadRequest, pageInvalid, "")
			return
		}
		noStore(c)
		c.Redirect(http.StatusFound, authURL)
	}
}

// handleOAuthCallback hands the provider's answer to the waiting sign-in.
func handleOAuthCallback(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		owner := requestLogin(c)
		state := c.Query("state")
		if d.SignIns == nil || state == "" {
			oauthPage(c, http.StatusBadRequest, pageInvalid, "")
			return
		}
		// Cookie mode without a (valid) cookie: the state alone authenticates
		// the callback (see optionalCookieIdentity).
		ownerKnown := d.Cookie == nil || owner != ""
		if _, refused := c.GetQuery("error"); refused {
			var server string
			var err error
			if ownerKnown {
				server, err = d.SignIns.Decline(state, owner)
			} else {
				server, err = d.SignIns.DeclineAny(state)
			}
			if err != nil {
				oauthPage(c, http.StatusBadRequest, pageInvalid, "")
				return
			}
			oauthPage(c, http.StatusOK, pageDeclined, server)
			return
		}
		code := c.Query("code")
		if code == "" {
			oauthPage(c, http.StatusBadRequest, pageInvalid, "")
			return
		}
		var server string
		var err error
		if ownerKnown {
			server, err = d.SignIns.Complete(state, code, c.Query("iss"), owner)
		} else {
			server, owner, err = d.SignIns.CompleteAny(state, code, c.Query("iss"))
		}
		if err != nil {
			oauthPage(c, http.StatusBadRequest, pageInvalid, "")
			return
		}
		go d.afterSignIn(server, owner)
		oauthPage(c, http.StatusOK, pageConnected, server)
	}
}

// afterSignIn waits for the token exchange the callback unblocked, then makes
// the owner's next listing re-list and tells their browsers.
func (d serverDeps) afterSignIn(server, owner string) {
	if d.MCPPool == nil {
		d.notifyAuthChanged(server, owner, mcpcfg.OAuthConnected)
		return
	}
	ctx := d.rootCtx
	if ctx == nil {
		ctx = context.Background()
	}
	deadline := time.Now().Add(tokenWait)
	state := d.MCPPool.OAuthState(server, owner)
	for state == mcpcfg.OAuthNeedsAuth && time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
		state = d.MCPPool.OAuthState(server, owner)
	}
	if state == "" {
		return
	}
	d.MCPPool.InvalidateOwner(server, owner)
	d.notifyAuthChanged(server, owner, state)
}

// notifyAuthChanged sends mcp_auth_changed to owner's browsers.
func (d serverDeps) notifyAuthChanged(server, owner, state string) {
	// A sign-in wakes the owner's event subscriptions waiting for it. Outside
	// cookie mode the callback has no login (""), while the subscriptions
	// belong to the configured user.
	if state == mcpcfg.OAuthConnected && d.Events != nil {
		subOwner := owner
		if d.Cookie == nil {
			subOwner = sessions.UserID()
		}
		d.Events.Resume(subOwner, server)
	}
	// A new credential may unlock the server's skills.
	if state == mcpcfg.OAuthConnected && d.MCPSkills != nil {
		d.MCPSkills.Trigger(server)
	}
	if d.PushEvents == nil {
		return
	}
	d.PushEvents.broadcastOwnedData("mcp_auth_changed", "", owner, map[string]any{"server": server, "state": state})
}

type oauthServerView struct {
	Name  string `json:"name"`
	URL   string `json:"url"`
	State string `json:"state"`
}

// handleOAuthList serves GET /api/mcp/oauth: the OAuth servers and the
// caller's state for each.
func handleOAuthList(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		out := []oauthServerView{}
		if d.MCPPool != nil {
			owner := requestLogin(c)
			for _, s := range d.MCPPool.OAuthServers() {
				out = append(out, oauthServerView{Name: s.Name, URL: s.URL, State: d.MCPPool.OAuthState(s.Name, owner)})
			}
		}
		c.JSON(http.StatusOK, gin.H{"servers": out})
	}
}

// handleOAuthStartAhead serves POST /api/mcp/oauth/:server/start: a sign-in
// started from the UI, without a waiting tool call. It answers the start
// path, or {"state":"connected"} when the caller already has a token.
func handleOAuthStartAhead(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		server, owner := c.Param("server"), requestLogin(c)
		if d.MCPPool == nil || d.MCPPool.OAuthState(server, owner) == "" {
			c.JSON(http.StatusNotFound, gin.H{"error": "unknown OAuth server"})
			return
		}
		var body struct {
			Session string `json:"session"`
		}
		_ = c.ShouldBindJSON(&body) // the body is optional
		if body.Session != "" {
			m, ok := d.Registry.Snapshot(body.Session)
			if !ok || !visibleTo(owner, m.UserID) {
				c.JSON(http.StatusNotFound, gin.H{"error": "session not found"})
				return
			}
		}
		if d.SignIns != nil && d.SignIns.Pending(owner, server) {
			c.JSON(http.StatusConflict, gin.H{"error": signInPendingMessage(server)})
			return
		}
		root := d.rootCtx
		if root == nil {
			root = context.Background()
		}
		// The sign-in outlives this request: it ends when the callback
		// arrives, the sign-in expires or the server stops.
		ctx, cancel := context.WithTimeout(root, signInConnectWindow)
		if body.Session != "" {
			ctx = events.WithRootSession(ctx, body.Session)
		}
		paths := make(chan string, 1)
		ctx = mcpcfg.WithSignInNotify(ctx, func(p string) {
			select {
			case paths <- p:
			default:
			}
		})
		done := make(chan error, 1)
		go func() {
			defer cancel()
			// No announcement here: a completed sign-in is announced once by
			// the callback (afterSignIn); a caller already signed in changed
			// nothing.
			done <- oauthConnect(d.MCPPool, ctx, server, owner)
		}()
		select {
		case p := <-paths:
			c.JSON(http.StatusOK, gin.H{"url": p})
		case err := <-done:
			if errors.Is(err, mcpcfg.ErrSignInSuperseded) {
				// A card (or a newer click) took over before the link came.
				c.JSON(http.StatusConflict, gin.H{"error": signInPendingMessage(server)})
				return
			}
			if err != nil {
				log.Printf("mcp oauth: sign-in to %s could not start: %s", server, signInErrorSummary(err))
				msg := "Sign-in could not start for " + server
				if errors.Is(err, errNoPublicBase) {
					msg += ": set public_url in server.yaml"
				}
				c.JSON(http.StatusBadGateway, gin.H{"error": msg})
				return
			}
			c.JSON(http.StatusOK, gin.H{"state": mcpcfg.OAuthConnected})
		case <-time.After(startAheadWait):
			c.JSON(http.StatusConflict, gin.H{"error": signInPendingMessage(server)})
		case <-c.Request.Context().Done():
		}
	}
}

func signInPendingMessage(server string) string {
	return fmt.Sprintf("a sign-in to %s is already waiting: finish it from its card", server)
}

// signInErrorSummary describes a sign-in failure for the server log without
// its text, which may quote a provider's response body: omnis's own sign-in
// errors by message, anything else by type only.
func signInErrorSummary(err error) string {
	for _, known := range []error{errNoPublicBase, mcpcfg.ErrSignInExpired, mcpcfg.ErrSignInDeclined, mcpcfg.ErrSignInSuperseded,
		mcpcfg.ErrNonInteractive, mcpcfg.ErrSignInOutsideToolCall, context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	return fmt.Sprintf("%T", err)
}

// handleOAuthSignOut serves DELETE /api/mcp/oauth/:server.
func handleOAuthSignOut(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		server, owner := c.Param("server"), requestLogin(c)
		if d.MCPPool == nil || d.MCPPool.OAuthState(server, owner) == "" {
			c.JSON(http.StatusNotFound, gin.H{"error": "unknown OAuth server"})
			return
		}
		if err := d.MCPPool.SignOut(server, owner); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "sign-out failed"})
			return
		}
		d.notifyAuthChanged(server, owner, mcpcfg.OAuthNeedsAuth)
		c.Status(http.StatusNoContent)
	}
}

// ---- the page a sign-in tab ends on ----

type oauthPageKind int

const (
	pageInvalid oauthPageKind = iota
	pageConnected
	pageDeclined
)

// oauthPageText holds, per locale, the title and text of each page; %s is the
// server name (from omnis's own pending entry, never from the request).
var oauthPageText = map[string]map[oauthPageKind][2]string{
	"en": {
		pageConnected: {"Connected", "Connected to %s — you can close this tab."},
		pageDeclined:  {"Sign-in cancelled", "The sign-in to %s was cancelled. You can close this tab."},
		pageInvalid:   {"Sign-in failed", "This sign-in link is invalid, has expired or was already used. Start the sign-in again from omnis."},
	},
	"fr": {
		pageConnected: {"Connecté", "Connecté à %s — vous pouvez fermer cet onglet."},
		pageDeclined:  {"Connexion annulée", "La connexion à %s a été annulée. Vous pouvez fermer cet onglet."},
		pageInvalid:   {"Échec de la connexion", "Ce lien de connexion est invalide, a expiré ou a déjà été utilisé. Relancez la connexion depuis omnis."},
	},
	"es": {
		pageConnected: {"Conectado", "Conectado a %s — puede cerrar esta pestaña."},
		pageDeclined:  {"Inicio de sesión cancelado", "Se canceló el inicio de sesión en %s. Puede cerrar esta pestaña."},
		pageInvalid:   {"Error de inicio de sesión", "Este enlace de inicio de sesión no es válido, ha caducado o ya se ha utilizado. Vuelva a iniciar sesión desde omnis."},
	},
	"de": {
		pageConnected: {"Verbunden", "Mit %s verbunden — Sie können diesen Tab schließen."},
		pageDeclined:  {"Anmeldung abgebrochen", "Die Anmeldung bei %s wurde abgebrochen. Sie können diesen Tab schließen."},
		pageInvalid:   {"Anmeldung fehlgeschlagen", "Dieser Anmeldelink ist ungültig, abgelaufen oder wurde bereits verwendet. Starten Sie die Anmeldung in omnis erneut."},
	},
}

// pageLocale picks the first supported language of Accept-Language (in the
// order the browser lists them), English otherwise.
func pageLocale(acceptLanguage string) string {
	for _, part := range strings.Split(acceptLanguage, ",") {
		tag := strings.ToLower(strings.TrimSpace(strings.SplitN(part, ";", 2)[0]))
		tag = strings.SplitN(tag, "-", 2)[0]
		if _, ok := oauthPageText[tag]; ok {
			return tag
		}
	}
	return "en"
}

func noStore(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
}

func oauthPage(c *gin.Context, status int, kind oauthPageKind, server string) {
	lang := pageLocale(c.GetHeader("Accept-Language"))
	t := oauthPageText[lang][kind]
	title := html.EscapeString(t[0])
	text := t[1]
	if strings.Contains(text, "%s") {
		text = fmt.Sprintf(text, server)
	}
	noStore(c)
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	page := `<!doctype html><html lang="` + lang + `"><head><meta charset="utf-8">` +
		`<meta name="viewport" content="width=device-width, initial-scale=1">` +
		`<title>` + title + `</title><style>` +
		`:root{color-scheme:light dark}body{font-family:system-ui,sans-serif;max-width:32rem;margin:15vh auto;padding:0 1rem;line-height:1.5}` +
		`h1{font-size:1.4rem;font-weight:600}</style></head><body><h1>` + title + `</h1><p>` +
		html.EscapeString(text) + `</p></body></html>`
	c.Data(status, "text/html; charset=utf-8", []byte(page))
}
