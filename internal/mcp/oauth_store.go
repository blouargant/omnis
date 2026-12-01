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

// read must be called with the file lock held. A missing or unparseable file
// reads as empty.
func (s *OAuthTokenStore) read() tokenFile {
	var f tokenFile
	if b, err := os.ReadFile(s.path); err == nil {
		_ = json.Unmarshal(b, &f)
	}
	if f.Servers == nil {
		f.Servers = map[string]map[string]tokenEntry{}
	}
	return f
}

// Load returns the token stored for (server, resource). A token saved for a
// different resource URL is not returned.
func (s *OAuthTokenStore) Load(server, resource string) (*oauth2.Token, []string, bool) {
	mu := lockFor(s.path)
	mu.Lock()
	defer mu.Unlock()
	e, ok := s.read().Servers[server][resource]
	if !ok || e.Token == nil {
		return nil, nil, false
	}
	return e.Token, e.Scopes, true
}

// Save stores tok for (server, resource), replacing any token the server had
// for another resource URL.
func (s *OAuthTokenStore) Save(server, resource string, tok *oauth2.Token, scopes []string) error {
	if tok == nil {
		return errors.New("mcp oauth: nil token")
	}
	mu := lockFor(s.path)
	mu.Lock()
	defer mu.Unlock()
	f := s.read()
	f.Servers[server] = map[string]tokenEntry{resource: {Token: tok, Scopes: scopes}}
	return writeJSONAtomic(s.path, f)
}

// Delete removes every resource's token of a server.
func (s *OAuthTokenStore) Delete(server string) error {
	mu := lockFor(s.path)
	mu.Lock()
	defer mu.Unlock()
	f := s.read()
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
	for name, res := range s.read().Servers {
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

func (s *OAuthClientStore) read() clientFile {
	var f clientFile
	if b, err := os.ReadFile(s.path); err == nil {
		_ = json.Unmarshal(b, &f)
	}
	if f.Clients == nil {
		f.Clients = map[string]*oauthex.ClientCredentials{}
	}
	return f
}

func (s *OAuthClientStore) Load(issuer, redirectURI string) (*oauthex.ClientCredentials, bool) {
	mu := lockFor(s.path)
	mu.Lock()
	defer mu.Unlock()
	c, ok := s.read().Clients[clientKey(issuer, redirectURI)]
	if !ok || c == nil {
		return nil, false
	}
	return c, true
}

func (s *OAuthClientStore) Save(issuer, redirectURI string, c *oauthex.ClientCredentials) error {
	if c == nil {
		return errors.New("mcp oauth: nil client")
	}
	mu := lockFor(s.path)
	mu.Lock()
	defer mu.Unlock()
	f := s.read()
	f.Clients[clientKey(issuer, redirectURI)] = c
	return writeJSONAtomic(s.path, f)
}

func (s *OAuthClientStore) Delete(issuer, redirectURI string) error {
	mu := lockFor(s.path)
	mu.Lock()
	defer mu.Unlock()
	f := s.read()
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
// AccessToken differs from the last one seen (first token included). A save
// error does not fail the Token call: the token is still valid in memory.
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
		p.seen, p.last = true, tok.AccessToken
		if p.save != nil {
			_ = p.save(tok)
		}
	}
	return tok, nil
}

