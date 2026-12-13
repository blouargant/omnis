// pool.go — refcounted MCP toolset pool. Two agent generations that mount
// the same MCP server share a single backing connection: each Acquire
// bumps the refcount, each Release decrements it. The underlying
// transport (a child process for stdio, an HTTP client for http) is torn
// down when the last reference is released, so a hot-reload that only
// changes one server doesn't restart the others.
package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/adk/v2/tool"
)

// Handle is a refcounted reference to a pooled MCP toolset. Callers receive
// a Handle from Pool.Acquire and must return it via Pool.Release exactly
// once. The Toolset field is the live toolset to mount on an agent.
type Handle struct {
	Name    string
	Toolset tool.Toolset
	// ReadOnly mirrors Server.ReadOnly (part of the dedup key, so a handle
	// shared by two identical servers cannot inherit the other's flag).
	ReadOnly bool
	// Deferred mirrors Server.Deferred (nil = automatic).
	Deferred *bool
	// Cached is the caching wrapper around the server's toolset (== Toolset).
	Cached *CachedToolset
	// Environment mirrors Server.Environment (a copy; nil for a server that is
	// not part of a connector). Part of the dedup key, with the server name,
	// so a shared handle never carries another server's environment.
	Environment *Environment
	key         string
	// oauth is the per-owner toolset of an `auth: oauth` server (nil otherwise).
	oauth *oauthServer
	// set is the shared toolset of any other server (nil for OAuth).
	set *serverToolset
}

// Pool deduplicates MCP toolset construction by configuration key. Two
// servers with identical transport configuration resolve to the same
// Handle and share their underlying connection.
type Pool struct {
	mu       sync.Mutex
	entries  map[string]*poolEntry
	resolver *InputResolver

	statusMu sync.Mutex
	status   map[string]ServerStatus // server name → last connect outcome (pool_status.go)

	seq uint64 // last poolEntry.seq

	oauthMu     sync.RWMutex
	oauthEnvPtr *OAuthEnv // oauth_conn.go

	appMu    sync.Mutex
	appTools map[string]map[string]*mcp.Tool // server → tool name → tool (apps.go)
}

type poolEntry struct {
	handle   *Handle
	refcount int
	seq      uint64  // creation order (newest = highest)
	srv      Server  // the configuration it was built from (events.go)
	inputs   []Input // its Config's input declarations
}

// NewPool returns an empty pool. The optional resolver enables
// interactive resolution of "${input:id}" template references in
// server env / header / arg / url / command fields; pass nil to
// disable (servers with references will then fail at first Connect).
func NewPool(resolver *InputResolver) *Pool {
	return &Pool{
		entries:  map[string]*poolEntry{},
		resolver: resolver,
	}
}

// Acquire returns a Handle for the configured server, sharing the
// underlying connection with any prior Acquire of an identical
// configuration. Inputs is the parent Config's input declarations,
// used to resolve "${input:id}" references at first Connect. The
// caller MUST invoke Pool.Release on the returned handle when it is
// done.
func (p *Pool) Acquire(s Server, inputs []Input) (*Handle, error) {
	key := configKey(s)
	p.mu.Lock()
	defer p.mu.Unlock()
	if e, ok := p.entries[key]; ok {
		e.refcount++
		return e.handle, nil
	}
	if s.UsesOAuth() {
		// One session per (owner, server); see oauth_conn.go.
		o := newOAuthServer(s, inputs, p)
		cached := newCachedToolset(s.Name, o)
		cached.keyOf = ownerCacheKey
		o.cached = cached
		h := &Handle{Name: s.Name, Toolset: cached, Cached: cached, ReadOnly: s.ReadOnly, Deferred: s.Deferred, Environment: copyEnvironment(s.Environment), key: key, oauth: o}
		p.seq++
		p.entries[key] = &poolEntry{handle: h, refcount: 1, seq: p.seq, srv: s, inputs: inputs}
		return h, nil
	}
	transport, err := p.buildPooledTransport(s, inputs)
	if err != nil {
		return nil, err
	}
	transport = p.trackStatus(s.Name, transport)
	// The change handler is built before the cached toolset exists: it
	// captures a pointer filled in right after construction.
	var cached *CachedToolset
	client := mcp.NewClient(&mcp.Implementation{Name: "omnis", Version: "dev"}, withAppsCapability(&mcp.ClientOptions{
		ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) {
			if cached != nil {
				cached.Invalidate()
			}
		},
	}))
	set := newServerToolset(s.Name, client, transport)
	set.appsOff = !s.appsOn()
	set.permissions = s.effectivePermissions()
	set.onList = p.recordTools
	cached = newCachedToolset(s.Name, set)
	h := &Handle{Name: s.Name, Toolset: cached, Cached: cached, ReadOnly: s.ReadOnly, Deferred: s.Deferred, Environment: copyEnvironment(s.Environment), key: key, set: set}
	p.seq++
	p.entries[key] = &poolEntry{handle: h, refcount: 1, seq: p.seq, srv: s, inputs: inputs}
	return h, nil
}

// AcquireAll resolves every server in c into pooled Handles, returning the
// toolsets in declaration order and the handles for later Release. On error
// every handle acquired so far is rolled back.
func (p *Pool) AcquireAll(c *Config) ([]tool.Toolset, []*Handle, error) {
	if c == nil {
		return nil, nil, nil
	}
	servers := c.ServerList()
	toolsets := make([]tool.Toolset, 0, len(servers))
	handles := make([]*Handle, 0, len(servers))
	for _, s := range servers {
		h, err := p.Acquire(s, c.Inputs)
		if err != nil {
			for _, prev := range handles {
				p.Release(prev)
			}
			return nil, nil, err
		}
		toolsets = append(toolsets, h.Toolset)
		handles = append(handles, h)
	}
	return toolsets, handles, nil
}

// Release decrements the handle's refcount. When the refcount hits zero
// the entry is removed from the pool; the session is not closed here (a
// generation still draining may hold the toolset) — it ends when the toolset
// is closed (CachedToolset.Close → serverToolset.Close) or the process exits.
func (p *Pool) Release(h *Handle) {
	if h == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	e, ok := p.entries[h.key]
	if !ok {
		return
	}
	e.refcount--
	if e.refcount <= 0 {
		delete(p.entries, h.key)
	}
}

// Refcount returns the current refcount for a configuration. Returns zero
// when the pool has no entry for that configuration. Useful for tests.
func (p *Pool) Refcount(s Server) int {
	key := configKey(s)
	p.mu.Lock()
	defer p.mu.Unlock()
	if e, ok := p.entries[key]; ok {
		return e.refcount
	}
	return 0
}

// buildPooledTransport constructs the transport for a pooled handle.
// Servers whose env / headers / args / url / command contain a
// "${input:id}" template reference get a lazyTransport wrapper that
// defers the real transport build until first Connect — so the user
// is prompted at first tool use (when a session context exists)
// rather than at agent build time.
func (p *Pool) buildPooledTransport(s Server, inputs []Input) (mcp.Transport, error) {
	// A server with template references OR declared dependencies defers to the
	// lazy transport so both credential prompts and the dependency gate fire at
	// first tool use (when a session context exists), not at agent-build time.
	if hasInputReferences(s) || len(s.Requires) > 0 {
		return newLazyTransport(s, inputs, p.resolver), nil
	}
	return buildTransport(s)
}

// configKey returns a stable digest of the server configuration. Map
// fields (env, headers) are sorted so two semantically equal
// configurations always produce the same key. The transport kind is
// prefixed so a stdio and an http server with otherwise empty fields
// don't collide.
func configKey(s Server) string {
	h := sha256.New()
	if s.ReadOnly {
		h.Write([]byte("read_only\x00"))
	}
	if p := s.effectivePermissions(); p != "" {
		h.Write([]byte("permissions=" + p + "\x00"))
	}
	if !s.appsOn() {
		h.Write([]byte("apps=false\x00"))
	}
	if s.Deferred != nil {
		if *s.Deferred {
			h.Write([]byte("deferred=true\x00"))
		} else {
			h.Write([]byte("deferred=false\x00"))
		}
	}
	if e := s.Environment; e != nil {
		// The handle carries the environment and its server name: two
		// environments never share a handle with each other or a plain server.
		d := "0"
		if e.Default {
			d = "1"
		}
		h.Write([]byte("env=" + s.Name + "\x00" + e.Of + "\x00" + e.Label + "\x00" + d + "\x00"))
	}
	if a := strings.ToLower(strings.TrimSpace(s.Auth)); a != "" && a != "none" {
		h.Write([]byte("auth=" + a + "\x00"))
	}
	if o := s.OAuth; o != nil {
		h.Write([]byte("oauth=" + o.ClientID + "\x00" + o.ClientSecret + "\x00"))
		for _, sc := range o.Scopes {
			h.Write([]byte(sc))
			h.Write([]byte{0})
		}
	}
	kind := s.TransportKind()
	h.Write([]byte(kind))
	h.Write([]byte{0})
	switch kind {
	case TransportHTTP:
		h.Write([]byte(s.URL))
		h.Write([]byte{0})
		writeSortedMap(h, s.Headers)
	default:
		h.Write([]byte(s.Command))
		h.Write([]byte{0})
		for _, a := range s.Args {
			h.Write([]byte(a))
			h.Write([]byte{0})
		}
		writeSortedMap(h, s.Env)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// writeSortedMap streams k=v\0 pairs into h in lexicographic key order
// so two equal maps hash identically regardless of iteration order.
func writeSortedMap(h interface{ Write([]byte) (int, error) }, m map[string]string) {
	if len(m) == 0 {
		return
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		_, _ = h.Write([]byte(k))
		_, _ = h.Write([]byte{'='})
		_, _ = h.Write([]byte(m[k]))
		_, _ = h.Write([]byte{0})
	}
}

// ListedToolNames returns the cached tool names of the pooled server called
// name, and whether it was ever listed. It never connects: a server the pool
// does not hold, or never listed, answers (nil, false).
func (p *Pool) ListedToolNames(name string) ([]string, bool) {
	p.mu.Lock()
	var cached []*CachedToolset
	for _, e := range p.entries {
		if e.handle != nil && e.handle.Name == name && e.handle.Cached != nil {
			cached = append(cached, e.handle.Cached)
		}
	}
	p.mu.Unlock()
	for _, c := range cached {
		if names, ok := c.ListedToolNames(); ok {
			return names, true
		}
	}
	return nil, false
}
