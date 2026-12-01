package mcp

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"
)

func TestTokenStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	exp := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	tok := &oauth2.Token{AccessToken: "a", RefreshToken: "r", TokenType: "Bearer", Expiry: exp}
	if err := OAuthTokensIn(dir).Save("gh", "https://a/mcp", tok, []string{"read", "write"}); err != nil {
		t.Fatal(err)
	}
	got, scopes, ok := OAuthTokensIn(dir).Load("gh", "https://a/mcp")
	if !ok || got.AccessToken != "a" || got.RefreshToken != "r" || !got.Expiry.Equal(exp) {
		t.Fatalf("bad load: %+v ok=%v", got, ok)
	}
	if len(scopes) != 2 || scopes[0] != "read" || scopes[1] != "write" {
		t.Fatalf("scopes: %v", scopes)
	}
	st, err := os.Stat(filepath.Join(dir, "mcp-oauth.json"))
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode().Perm())
	}
	if _, _, ok := OAuthTokensIn(dir).Load("gh", "https://a/mcp"); !ok {
		t.Fatal("a fresh store should load gh")
	}
	if err := OAuthTokensIn(dir).Delete("gh"); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := OAuthTokensIn(dir).Load("gh", "https://a/mcp"); ok {
		t.Fatal("still present after delete")
	}
}

func TestTokenStoreURLChangeForgets(t *testing.T) {
	dir := t.TempDir()
	s := OAuthTokensIn(dir)
	_ = s.Save("gh", "https://a/mcp", &oauth2.Token{AccessToken: "a"}, nil)
	if _, _, ok := s.Load("gh", "https://b/mcp"); ok {
		t.Fatal("token for another resource must not load")
	}
}

func TestTokenStoreOwnersIsolated(t *testing.T) {
	d1, d2 := t.TempDir(), t.TempDir()
	_ = OAuthTokensIn(d1).Save("gh", "u", &oauth2.Token{AccessToken: "a"}, nil)
	if _, _, ok := OAuthTokensIn(d2).Load("gh", "u"); ok {
		t.Fatal("owner leak")
	}
}

func TestTokenStoreAtomicConcurrent(t *testing.T) {
	dir := t.TempDir()
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			// fresh handle each time: the lock must be per file, not per handle
			if err := OAuthTokensIn(dir).Save(fmt.Sprintf("s%d", i), "u", &oauth2.Token{AccessToken: "t"}, nil); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	for i := 0; i < 50; i++ {
		if _, _, ok := OAuthTokensIn(dir).Load(fmt.Sprintf("s%d", i), "u"); !ok {
			t.Fatalf("s%d missing", i)
		}
	}
}

func TestClientStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	c := &oauthex.ClientCredentials{ClientID: "id", ClientSecretAuth: &oauthex.ClientSecretAuth{ClientSecret: "sec"}, Issuer: "https://iss"}
	if err := OAuthClientsIn(dir).Save("https://iss", "https://x/cb", c); err != nil {
		t.Fatal(err)
	}
	got, ok := OAuthClientsIn(dir).Load("https://iss", "https://x/cb")
	if !ok || got.ClientID != "id" || got.ClientSecretAuth == nil || got.ClientSecretAuth.ClientSecret != "sec" || got.Issuer != "https://iss" {
		t.Fatalf("bad: %+v", got)
	}
	st, _ := os.Stat(filepath.Join(dir, "mcp-oauth-clients.json"))
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode().Perm())
	}
	if err := OAuthClientsIn(dir).Delete("https://iss", "https://x/cb"); err != nil {
		t.Fatal(err)
	}
	if _, ok := OAuthClientsIn(dir).Load("https://iss", "https://x/cb"); ok {
		t.Fatal("still present")
	}
}

func TestClientStoreKeyedByRedirect(t *testing.T) {
	dir := t.TempDir()
	s := OAuthClientsIn(dir)
	_ = s.Save("https://iss", "https://x/cb", &oauthex.ClientCredentials{ClientID: "id"})
	if _, ok := s.Load("https://iss", "https://y/cb"); ok {
		t.Fatal("other redirect must not match")
	}
}

type fakeSource struct {
	toks []*oauth2.Token
	i    int
}

func (f *fakeSource) Token() (*oauth2.Token, error) {
	t := f.toks[f.i]
	if f.i < len(f.toks)-1 {
		f.i++
	}
	return t, nil
}

func TestPersistingTokenSourceSavesOnRefreshOnly(t *testing.T) {
	a, b := &oauth2.Token{AccessToken: "a"}, &oauth2.Token{AccessToken: "b"}
	src := &fakeSource{toks: []*oauth2.Token{a, a, b}}
	var saved []string
	ts := persistingTokenSource(src, func(tok *oauth2.Token) error {
		saved = append(saved, tok.AccessToken)
		return nil
	})
	for i := 0; i < 3; i++ {
		if _, err := ts.Token(); err != nil {
			t.Fatal(err)
		}
	}
	if len(saved) != 2 || saved[0] != "a" || saved[1] != "b" {
		t.Fatalf("saved %v", saved)
	}
}

func TestOAuthRootResolver(t *testing.T) {
	defer SetOAuthRootResolver(nil)
	SetOAuthRootResolver(func(o string) string { return "/r/" + o })
	if oauthRoot("bob") != "/r/bob" {
		t.Fatal(oauthRoot("bob"))
	}
	SetOAuthRootResolver(nil)
	if oauthRoot("bob") == "" {
		t.Fatal("fallback empty")
	}
}

func TestPersistingTokenSourceRetriesFailedSave(t *testing.T) {
	a := &oauth2.Token{AccessToken: "a"}
	src := &fakeSource{toks: []*oauth2.Token{a}}
	calls := 0
	ts := persistingTokenSource(src, func(*oauth2.Token) error {
		calls++
		if calls == 1 {
			return fmt.Errorf("disk full")
		}
		return nil
	})
	for i := 0; i < 3; i++ {
		if _, err := ts.Token(); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 2 {
		t.Fatalf("save calls = %d, want 2 (retry once, then stop)", calls)
	}
}

func TestStoresRefuseToOverwriteCorruptFile(t *testing.T) {
	dir := t.TempDir()
	tp := filepath.Join(dir, "mcp-oauth.json")
	cp := filepath.Join(dir, "mcp-oauth-clients.json")
	junk := []byte("{not json")
	_ = os.WriteFile(tp, junk, 0o600)
	_ = os.WriteFile(cp, junk, 0o600)
	if err := OAuthTokensIn(dir).Save("gh", "u", &oauth2.Token{AccessToken: "a"}, nil); err == nil {
		t.Fatal("token Save must fail on a corrupt file")
	}
	if err := OAuthTokensIn(dir).Delete("gh"); err == nil {
		t.Fatal("token Delete must fail on a corrupt file")
	}
	if err := OAuthClientsIn(dir).Save("i", "r", &oauthex.ClientCredentials{ClientID: "x"}); err == nil {
		t.Fatal("client Save must fail on a corrupt file")
	}
	if err := OAuthClientsIn(dir).Delete("i", "r"); err == nil {
		t.Fatal("client Delete must fail on a corrupt file")
	}
	if _, _, ok := OAuthTokensIn(dir).Load("gh", "u"); ok {
		t.Fatal("Load on corrupt file must report not found")
	}
	for _, p := range []string{tp, cp} {
		if b, _ := os.ReadFile(p); string(b) != string(junk) {
			t.Fatalf("%s was modified: %q", p, b)
		}
	}
}
