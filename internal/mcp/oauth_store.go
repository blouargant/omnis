package mcp

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"github.com/blouargant/omnis/internal/paths"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"
)

const (
	oauthTokensFile  = "mcp-oauth.json"
	oauthClientsFile = "mcp-oauth-clients.json"
)

var (
	oauthRootMu       sync.RWMutex
	oauthRootResolver func(owner string) string

	fileLocksMu sync.Mutex
	fileLocks   = map[string]*sync.Mutex{}
)

// SetOAuthRootResolver installs the owner → state root mapping (the server's
// per-user root in cookie mode). nil restores the default.
func SetOAuthRootResolver(fn func(owner string) string) {
	oauthRootMu.Lock()
	oauthRootResolver = fn
	oauthRootMu.Unlock()
}

// oauthRoot returns the directory holding an owner's OAuth state: the
// resolver's answer, else $OMNIS_HOME.
func oauthRoot(owner string) string {
	oauthRootMu.RLock()
	fn := oauthRootResolver
	oauthRootMu.RUnlock()
	if fn != nil {
		if r := fn(owner); r != "" {
			return r
		}
	}
	return paths.ConfigWriteDir()
}

// lockFor returns the process-wide mutex of one file, so separate store
// handles on the same path still serialise.
func lockFor(path string) *sync.Mutex {
	fileLocksMu.Lock()
	defer fileLocksMu.Unlock()
	m := fileLocks[path]
	if m == nil {
		m = &sync.Mutex{}
		fileLocks[path] = m
	}
	return m
}

// writeJSONAtomic writes v to path (mode 0600) via temp file + rename.
func writeJSONAtomic(path string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if err := tmp.Chmod(0o600); err == nil {
		_, err = tmp.Write(data)
		if cerr := tmp.Close(); err == nil {
			err = cerr
		}
	} else {
		tmp.Close()
	}
	if err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}

// ---- tokens ----

type tokenEntry struct {
	Token  *oauth2.Token `json:"token"`
	Scopes []string      `json:"scopes,omitempty"`
	// Client is how the token is refreshed after a restart (no secret: a
	// configured one is resolved again, a registered one is in the shared
	// client store).
	Client *grantClient `json:"client,omitempty"`
}

// grantClient is the token endpoint and client a token was issued to.
type grantClient struct {
	TokenURL  string           `json:"token_url"`
	ClientID  string           `json:"client_id"`
	AuthStyle oauth2.AuthStyle `json:"auth_style,omitempty"`
	Issuer    string           `json:"issuer,omitempty"`
}

type tokenFile struct {
	Servers map[string]map[string]tokenEntry `json:"servers"`
}

// OAuthTokenStore persists one owner's OAuth tokens, keyed by server name and
// resource URL, in <root>/mcp-oauth.json.
type OAuthTokenStore struct{ path string }

// OAuthTokensIn returns the token store rooted at root.
func OAuthTokensIn(root string) *OAuthTokenStore {
	return &OAuthTokenStore{path: filepath.Join(root, oauthTokensFile)}
}

// read must be called with the file lock held. Only a missing file reads as
// empty; any other failure is returned so writers never rewrite (and so wipe)
// a file they could not read.
func (s *OAuthTokenStore) read() (tokenFile, error) {
	var f tokenFile
	b, err := os.ReadFile(s.path)
	if err == nil {
		err = json.Unmarshal(b, &f)
	} else if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if f.Servers == nil {
		f.Servers = map[string]map[string]tokenEntry{}
	}
	return f, err
}

// Load returns the token stored for (server, resource). A token saved for a
// different resource URL is not returned.
func (s *OAuthTokenStore) Load(server, resource string) (*oauth2.Token, []string, bool) {
	mu := lockFor(s.path)
	mu.Lock()
	defer mu.Unlock()
	f, err := s.read()
	if err != nil {
		return nil, nil, false
	}
	e, ok := f.Servers[server][resource]
	if !ok || e.Token == nil {
		return nil, nil, false
	}
	return e.Token, e.Scopes, true
}

// Save stores tok for (server, resource), replacing any token the server had
// for another resource URL.
func (s *OAuthTokenStore) Save(server, resource string, tok *oauth2.Token, scopes []string) error {
	return s.saveEntry(server, resource, tokenEntry{Token: tok, Scopes: scopes})
}

func (s *OAuthTokenStore) saveEntry(server, resource string, e tokenEntry) error {
	if e.Token == nil {
		return errors.New("mcp oauth: nil token")
	}
	mu := lockFor(s.path)
	mu.Lock()
	defer mu.Unlock()
	f, err := s.read()
	if err != nil {
		return err
	}
	f.Servers[server] = map[string]tokenEntry{resource: e}
	return writeJSONAtomic(s.path, f)
}

// loadEntry returns the whole entry stored for (server, resource).
func (s *OAuthTokenStore) loadEntry(server, resource string) (tokenEntry, bool) {
	mu := lockFor(s.path)
	mu.Lock()
	defer mu.Unlock()
	f, err := s.read()
	if err != nil {
		return tokenEntry{}, false
	}
	e, ok := f.Servers[server][resource]
	if !ok || e.Token == nil {
		return tokenEntry{}, false
	}
	return e, true
}

// deleteIf removes the server's entry only while it still holds the token
// whose access token is accessToken (a newer sign-in is kept).
func (s *OAuthTokenStore) deleteIf(server, resource, accessToken string) error {
	mu := lockFor(s.path)
	mu.Lock()
	defer mu.Unlock()
	f, err := s.read()
	if err != nil {
		return err
	}
	e, ok := f.Servers[server][resource]
	if !ok || e.Token == nil || e.Token.AccessToken != accessToken {
		return nil
	}
	delete(f.Servers, server)
	return writeJSONAtomic(s.path, f)
}

// Delete removes every resource's token of a server.
func (s *OAuthTokenStore) Delete(server string) error {
	mu := lockFor(s.path)
	mu.Lock()
	defer mu.Unlock()
	f, err := s.read()
	if err != nil {
		return err
	}
	if _, ok := f.Servers[server]; !ok {
		return nil
	}
	delete(f.Servers, server)
	return writeJSONAtomic(s.path, f)
}

// Servers reports which server names have a token.
func (s *OAuthTokenStore) Servers() map[string]bool {
	mu := lockFor(s.path)
	mu.Lock()
	defer mu.Unlock()
	out := map[string]bool{}
	f, _ := s.read()
	for name, res := range f.Servers {
		if len(res) > 0 {
			out[name] = true
		}
	}
	return out
}

// ---- clients ----

type clientFile struct {
	Clients map[string]*oauthex.ClientCredentials `json:"clients"`
}

// OAuthClientStore persists OAuth client registrations (DCR results or
// pre-registered credentials) shared by every owner, keyed by authorization
// server issuer and redirect URI.
type OAuthClientStore struct{ path string }

// OAuthClientsIn returns the client store rooted at root.
func OAuthClientsIn(root string) *OAuthClientStore {
	return &OAuthClientStore{path: filepath.Join(root, oauthClientsFile)}
}

func clientKey(issuer, redirectURI string) string { return issuer + "\n" + redirectURI }

// read must be called with the file lock held; only a missing file reads as
// empty, any other failure is returned (see OAuthTokenStore.read).
func (s *OAuthClientStore) read() (clientFile, error) {
	var f clientFile
	b, err := os.ReadFile(s.path)
	if err == nil {
		err = json.Unmarshal(b, &f)
	} else if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if f.Clients == nil {
		f.Clients = map[string]*oauthex.ClientCredentials{}
	}
	return f, err
}

// Load returns the client registered for (issuer, redirectURI).
func (s *OAuthClientStore) Load(issuer, redirectURI string) (*oauthex.ClientCredentials, bool) {
	mu := lockFor(s.path)
	mu.Lock()
	defer mu.Unlock()
	f, err := s.read()
	if err != nil {
		return nil, false
	}
	c, ok := f.Clients[clientKey(issuer, redirectURI)]
	if !ok || c == nil {
		return nil, false
	}
	return c, true
}

// Save stores the client registered for (issuer, redirectURI).
func (s *OAuthClientStore) Save(issuer, redirectURI string, c *oauthex.ClientCredentials) error {
	if c == nil {
		return errors.New("mcp oauth: nil client")
	}
	mu := lockFor(s.path)
	mu.Lock()
	defer mu.Unlock()
	f, err := s.read()
	if err != nil {
		return err
	}
	f.Clients[clientKey(issuer, redirectURI)] = c
	return writeJSONAtomic(s.path, f)
}

// Delete forgets the client registered for (issuer, redirectURI).
func (s *OAuthClientStore) Delete(issuer, redirectURI string) error {
	mu := lockFor(s.path)
	mu.Lock()
	defer mu.Unlock()
	f, err := s.read()
	if err != nil {
		return err
	}
	k := clientKey(issuer, redirectURI)
	if _, ok := f.Clients[k]; !ok {
		return nil
	}
	delete(f.Clients, k)
	return writeJSONAtomic(s.path, f)
}

// ---- persisting token source ----

type persistingSource struct {
	mu   sync.Mutex
	src  oauth2.TokenSource
	save func(*oauth2.Token) error
	last string
	seen bool
}

// persistingTokenSource wraps src and calls save whenever the returned token's
// AccessToken differs from the last one successfully saved (first token
// included). A save error does not fail the Token call (the token is still
// valid in memory); the save is retried on the next call.
func persistingTokenSource(src oauth2.TokenSource, save func(*oauth2.Token) error) oauth2.TokenSource {
	return &persistingSource{src: src, save: save}
}

func (p *persistingSource) Token() (*oauth2.Token, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	tok, err := p.src.Token()
	if err != nil {
		return nil, err
	}
	if !p.seen || tok.AccessToken != p.last {
		// Remember the token only once it is saved, so a failed save is
		// retried on the next call instead of losing a rotated token.
		if p.save == nil || p.save(tok) == nil {
			p.seen, p.last = true, tok.AccessToken
		}
	}
	return tok, nil
}
