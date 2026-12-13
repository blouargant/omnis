// cached_toolset.go — a tool.Toolset wrapper that caches an MCP server's tool
// listing. ADK calls Toolset.Tools before every model call; the bare
// server toolset does a full tools/list each time and fails the whole model
// request when it errors. CachedToolset lists at most once per TTL, keeps the
// last good list on failure and backs off retries, so a listing error never
// fails a request.
package mcp

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"sync"
	"time"

	"google.golang.org/adk/v2/tool"
	"google.golang.org/genai"

	"github.com/blouargant/omnis/core/adk"
)

const (
	cachedToolsetTTL        = 5 * time.Minute
	cachedToolsetBackoffMin = 5 * time.Second
	cachedToolsetBackoffMax = 5 * time.Minute
	cachedToolsetLogEvery   = time.Minute
)

// CachedToolset caches the tool list of one MCP server.
//
// Two locks: each cache's refreshMu single-flights the (possibly slow,
// possibly blocking on a lazy connect or an ask_user) inner listing; mu guards
// the cached state and is only ever held briefly, never across inner.Tools, so
// the read accessors never wait on the network.
//
// An OAuth server lists different tools for each owner (its real tools, or the
// connect_<server> placeholder before sign-in), so its cache is kept per owner
// (keyOf set); every other server has one cache.
type CachedToolset struct {
	name  string
	inner tool.Toolset
	now   func() time.Time // settable clock for tests

	// keyOf returns the cache key of a listing context (the owner for an
	// OAuth server); nil = one cache.
	keyOf func(context.Context) string

	mu      sync.Mutex
	single  listCache
	byKey   map[string]*listCache
	lastLog time.Time
}

// listCache is the cached listing of one key. Its fields are guarded by the
// CachedToolset's mu, except refreshMu.
type listCache struct {
	refreshMu sync.Mutex

	tools       []tool.Tool
	listed      bool
	refreshing  bool
	expires     time.Time // cached list is fresh until then
	invalidated bool
	gen         uint64        // bumped by Invalidate; compared after a listing
	retryAt     time.Time     // no re-list before this after a failure
	backoff     time.Duration // current backoff step (0 = no failure pending)
}

func newCachedToolset(name string, inner tool.Toolset) *CachedToolset {
	return &CachedToolset{name: name, inner: inner, now: time.Now}
}

// Name returns the server name.
func (c *CachedToolset) Name() string { return c.name }

func (c *CachedToolset) clock() time.Time {
	if c.now == nil {
		return time.Now()
	}
	return c.now()
}

// cacheLocked returns the cache of key (creating it); c.mu must be held.
func (c *CachedToolset) cacheLocked(key string) *listCache {
	if c.keyOf == nil {
		return &c.single
	}
	if c.byKey == nil {
		c.byKey = map[string]*listCache{}
	}
	lc := c.byKey[key]
	if lc == nil {
		lc = &listCache{}
		c.byKey[key] = lc
	}
	return lc
}

// usable reports whether the cached state can be returned as is.
func (lc *listCache) usable(now time.Time) bool {
	if lc.listed && !lc.invalidated && now.Before(lc.expires) {
		return true
	}
	return lc.backoff > 0 && now.Before(lc.retryAt)
}

// Tools returns the cached list, refreshing it when stale. It never errors:
// on a failed listing it returns the last good list (or an empty one). A
// caller that already has a cached list never waits for an in-flight refresh;
// only a caller with nothing cached does.
func (c *CachedToolset) Tools(ctx adk.ReadonlyContext) ([]tool.Tool, error) {
	key := ""
	if c.keyOf != nil {
		var cctx context.Context
		if ctx != nil {
			cctx = ctx
		}
		key = c.keyOf(cctx)
	}
	c.mu.Lock()
	lc := c.cacheLocked(key)
	if lc.usable(c.clock()) || (lc.listed && lc.refreshing) {
		defer c.mu.Unlock()
		return lc.tools, nil
	}
	c.mu.Unlock()

	lc.refreshMu.Lock()
	defer lc.refreshMu.Unlock()

	c.mu.Lock()
	if lc.usable(c.clock()) { // refreshed by whoever held refreshMu before us
		defer c.mu.Unlock()
		return lc.tools, nil
	}
	gen := lc.gen
	lc.refreshing = true
	c.mu.Unlock()

	list, err := c.inner.Tools(ctx)

	c.mu.Lock()
	defer c.mu.Unlock()
	lc.refreshing = false
	now := c.clock()
	if err != nil {
		if lc.backoff == 0 {
			lc.backoff = cachedToolsetBackoffMin
		} else if lc.backoff *= 2; lc.backoff > cachedToolsetBackoffMax {
			lc.backoff = cachedToolsetBackoffMax
		}
		lc.retryAt = now.Add(lc.backoff)
		if c.lastLog.IsZero() || now.Sub(c.lastLog) >= cachedToolsetLogEvery {
			c.lastLog = now
			log.Printf("mcp: server %q: listing tools failed: %v", c.name, err)
		}
		return lc.tools, nil
	}
	lc.tools = list
	lc.listed = true
	lc.invalidated = lc.gen != gen // invalidated mid-listing ⇒ re-list next time
	lc.backoff = 0
	lc.expires = now.Add(cachedToolsetTTL)
	return lc.tools, nil
}

func (lc *listCache) invalidate() {
	lc.invalidated = true
	lc.gen++
	lc.backoff = 0
}

// Invalidate makes the next Tools call re-list (a pending failure backoff is
// cleared too: the server just told us its tools changed). Every key's cache
// is invalidated.
func (c *CachedToolset) Invalidate() {
	c.mu.Lock()
	c.single.invalidate()
	for _, lc := range c.byKey {
		lc.invalidate()
	}
	c.mu.Unlock()
}

// InvalidateKey makes the next Tools call of one key (an OAuth owner) re-list.
func (c *CachedToolset) InvalidateKey(key string) {
	c.mu.Lock()
	if c.keyOf == nil {
		c.single.invalidate()
	} else if lc := c.byKey[key]; lc != nil {
		lc.invalidate()
	}
	c.mu.Unlock()
}

// forgetKey drops one key's cache (an owner whose connection was closed).
func (c *CachedToolset) forgetKey(key string) {
	c.mu.Lock()
	if lc := c.byKey[key]; lc != nil && !lc.refreshing {
		delete(c.byKey, key)
	}
	c.mu.Unlock()
}

// Listed reports whether at least one listing succeeded (for any key).
func (c *CachedToolset) Listed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.single.listed {
		return true
	}
	for _, lc := range c.byKey {
		if lc.listed {
			return true
		}
	}
	return false
}

// EstimatedTokens approximates the declarations' token cost
// (len(json)/4 per tool; tools without a declaration count 0). With one cache
// per key, it is the largest key's: an OAuth server is sized from a real
// listing once some owner has one, else from its placeholder.
func (c *CachedToolset) EstimatedTokens() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	best := estimateTokens(c.single.tools)
	for _, lc := range c.byKey {
		if n := estimateTokens(lc.tools); n > best {
			best = n
		}
	}
	return best
}

func estimateTokens(tools []tool.Tool) int {
	total := 0
	for _, t := range tools {
		d, ok := t.(interface {
			Declaration() *genai.FunctionDeclaration
		})
		if !ok {
			continue
		}
		decl := d.Declaration()
		if decl == nil {
			continue
		}
		if b, err := json.Marshal(decl); err == nil {
			total += len(b) / 4
		}
	}
	return total
}

// Close delegates to the inner toolset when it implements io.Closer.
func (c *CachedToolset) Close() error {
	if cl, ok := c.inner.(io.Closer); ok {
		return cl.Close()
	}
	return nil
}

// ListedToolNames returns the tool names of the last successful listing (the
// union over every key) and whether any listing succeeded. It never lists.
func (c *CachedToolset) ListedToolNames() ([]string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	seen := map[string]bool{}
	var out []string
	add := func(lc *listCache) {
		for _, t := range lc.tools {
			if n := t.Name(); !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	listed := c.single.listed
	add(&c.single)
	for _, lc := range c.byKey {
		listed = listed || lc.listed
		add(lc)
	}
	return out, listed
}
