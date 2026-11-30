// cached_toolset.go — a tool.Toolset wrapper that caches an MCP server's tool
// listing. ADK calls Toolset.Tools before every model call; the bare
// mcptoolset does a full tools/list each time and fails the whole model
// request when it errors. CachedToolset lists at most once per TTL, keeps the
// last good list on failure and backs off retries, so a listing error never
// fails a request.
package mcp

import (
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
type CachedToolset struct {
	name  string
	inner tool.Toolset
	now   func() time.Time // settable clock for tests

	mu          sync.Mutex
	tools       []tool.Tool
	listed      bool
	expires     time.Time // cached list is fresh until then
	invalidated bool
	retryAt     time.Time     // no re-list before this after a failure
	backoff     time.Duration // current backoff step (0 = no failure pending)
	lastLog     time.Time
}

func newCachedToolset(name string, inner tool.Toolset) *CachedToolset {
	return &CachedToolset{name: name, inner: inner, now: time.Now}
}

// Name returns the server name.
func (c *CachedToolset) Name() string { return c.name }

// Tools returns the cached list, refreshing it when stale. It never errors:
// on a failed listing it returns the last good list (or an empty one).
// Refreshes are synchronous and single-flighted by the mutex.
func (c *CachedToolset) Tools(ctx adk.ReadonlyContext) ([]tool.Tool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	fresh := c.listed && !c.invalidated && now.Before(c.expires)
	if fresh || (c.backoff > 0 && now.Before(c.retryAt)) {
		return c.tools, nil
	}
	list, err := c.inner.Tools(ctx)
	if err != nil {
		if c.backoff == 0 {
			c.backoff = cachedToolsetBackoffMin
		} else if c.backoff *= 2; c.backoff > cachedToolsetBackoffMax {
			c.backoff = cachedToolsetBackoffMax
		}
		c.retryAt = now.Add(c.backoff)
		if c.lastLog.IsZero() || now.Sub(c.lastLog) >= cachedToolsetLogEvery {
			c.lastLog = now
			log.Printf("mcp: server %q: listing tools failed: %v", c.name, err)
		}
		return c.tools, nil
	}
	c.tools = list
	c.listed = true
	c.invalidated = false
	c.backoff = 0
	c.expires = now.Add(cachedToolsetTTL)
	return c.tools, nil
}

// Invalidate makes the next Tools call re-list (a pending failure backoff is
// cleared too: the server just told us its tools changed).
func (c *CachedToolset) Invalidate() {
	c.mu.Lock()
	c.invalidated = true
	c.backoff = 0
	c.mu.Unlock()
}

// Listed reports whether at least one listing succeeded.
func (c *CachedToolset) Listed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.listed
}

// EstimatedTokens approximates the declarations' token cost
// (len(json)/4 per tool; tools without a declaration count 0).
func (c *CachedToolset) EstimatedTokens() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	total := 0
	for _, t := range c.tools {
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
