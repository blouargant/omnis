package permissions

import (
	"encoding/json"
	"strings"
	"sync"
	"time"
)

const consentTTL = 10 * time.Minute

// Consents records calls the user approved in the agent's own question
// (AskUserQuestion with `authorizes`): the user's yes covers that exact call
// once, so the permission card does not ask a second time. Grants are keyed
// by the user-facing session + tool + canonical JSON of the arguments,
// consumed once, expire after 10 minutes and are never persisted.
type Consents struct {
	mu sync.Mutex
	m  map[string]time.Time
}

// NewConsents returns an empty store.
func NewConsents() *Consents { return &Consents{m: map[string]time.Time{}} }

func consentKey(sessionID, tool string, args map[string]any) (string, bool) {
	if args == nil {
		args = map[string]any{}
	}
	b, err := json.Marshal(args) // map keys are sorted: canonical
	if err != nil {
		return "", false
	}
	return sessionID + "\x00" + tool + "\x00" + string(b), true
}

// Grant records the user's approval of one call. Nil-safe.
func (c *Consents) Grant(sessionID, tool string, args map[string]any) {
	if c == nil || tool == "" {
		return
	}
	k, ok := consentKey(sessionID, tool, args)
	if !ok {
		return
	}
	t0 := now()
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, at := range c.m {
		if t0.Sub(at) > consentTTL {
			delete(c.m, key)
		}
	}
	c.m[k] = t0
}

// Take consumes a grant for a call made under any of toolNames (bare and
// permission name) with these arguments. Nil-safe.
func (c *Consents) Take(sessionID string, toolNames []string, args map[string]any) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, n := range toolNames {
		if n == "" {
			continue
		}
		k, ok := consentKey(sessionID, n, args)
		if !ok {
			return false
		}
		if at, found := c.m[k]; found {
			delete(c.m, k)
			if now().Sub(at) <= consentTTL {
				return true
			}
		}
	}
	return false
}

// Revoke drops a grant for this exact call (a later "no" to the same
// question). Nil-safe.
func (c *Consents) Revoke(sessionID, tool string, args map[string]any) {
	if c == nil {
		return
	}
	if k, ok := consentKey(sessionID, tool, args); ok {
		c.mu.Lock()
		delete(c.m, k)
		c.mu.Unlock()
	}
}

// DropTool drops a session's grants for any of toolNames, whatever their
// arguments (the user denied a call of that tool on its card). Nil-safe.
func (c *Consents) DropTool(sessionID string, toolNames []string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, n := range toolNames {
		if n == "" {
			continue
		}
		prefix := sessionID + "\x00" + n + "\x00"
		for k := range c.m {
			if strings.HasPrefix(k, prefix) {
				delete(c.m, k)
			}
		}
	}
}

// Forget drops a session's grants. Nil-safe.
func (c *Consents) Forget(sessionID string) {
	if c == nil {
		return
	}
	prefix := sessionID + "\x00"
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.m {
		if strings.HasPrefix(k, prefix) {
			delete(c.m, k)
		}
	}
}
