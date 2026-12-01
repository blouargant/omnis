package mcp

import (
	"net/http"
	"path/filepath"
	"testing"
	"time"
)

// OAuth traffic always has a timeout: with no client, with a client that has
// none, and a surface's own timeout is kept.
func TestOAuthHTTPClientHasTimeout(t *testing.T) {
	if got := (*OAuthEnv)(nil).httpClient().Timeout; got != oauthHTTPTimeout {
		t.Fatalf("nil env: timeout %v", got)
	}
	if got := (&OAuthEnv{}).httpClient().Timeout; got != oauthHTTPTimeout {
		t.Fatalf("no client: timeout %v", got)
	}
	tr := &http.Transport{}
	c := (&OAuthEnv{HTTPClient: &http.Client{Transport: tr}}).httpClient()
	if c.Timeout != oauthHTTPTimeout || c.Transport != tr {
		t.Fatalf("client without timeout: %+v", c)
	}
	own := &http.Client{Timeout: time.Second}
	if (&OAuthEnv{HTTPClient: own}).httpClient() != own {
		t.Fatal("a surface's own timeout must be kept")
	}
}

// A stored token's refresh runs on a background context: a hung token
// endpoint must not hold the listing past the OAuth HTTP timeout.
func TestStoredTokenRefreshIsBounded(t *testing.T) {
	prev := oauthHTTPTimeout
	oauthHTTPTimeout = 200 * time.Millisecond
	t.Cleanup(func() { oauthHTTPTimeout = prev })

	fx := newOAuthFixture(t, "")
	fx.signIn(t, "alice")
	store := OAuthTokensIn(filepath.Join(fx.home, "users", "alice"))
	e, _ := store.loadEntry("srv", fx.f.url())
	e.Token.Expiry = time.Now().Add(-time.Hour)
	if err := store.saveEntry("srv", fx.f.url(), e); err != nil {
		t.Fatal(err)
	}
	fx.f.set(func(f *fakeOAuth) { f.tokenDelay = 3 * time.Second })

	h := fx.secondPool(t)
	start := time.Now()
	_, _ = h.Toolset.Tools(ownerCtx(t, "alice"))
	if d := time.Since(start); d > 1500*time.Millisecond {
		t.Fatalf("listing waited %v on a hung token endpoint", d)
	}
}
