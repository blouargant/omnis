package agent

import (
	"log"
	"strings"
	"sync"

	"google.golang.org/adk/v2/tool"

	"github.com/blouargant/omnis/core/adk"
	"github.com/blouargant/omnis/core/events"
	mcpcfg "github.com/blouargant/omnis/internal/mcp"
)

// MCP environments.
//
// A connector (an http MCP server with environments, see
// internal/mcp/environments.go) is several real servers presented as one: an
// agent mounting it gets one environment toolset whose Tools(ctx) resolves
// the session's environment — the collection's binding, else the connector's
// default, else none — at every model call, and delegates to that
// environment's own toolset. The tools returned call their own server, so
// routing the listing routes the calls.

// bindingNone is the binding value meaning "no environment", even when the
// connector has a default.
const bindingNone = "none"

// mcpBindingResolver, when set, maps a user-facing session id to its MCP
// environment bindings (lower-cased connector → real server name or "none").
// The server installs one backed by the session registry and collections.json
// (the agent package cannot import internal/sessions); nil ⇒ no bindings.
var (
	mcpBindingMu       sync.RWMutex
	mcpBindingResolver func(sessionID string) map[string]string
)

// SetMCPBindingResolver installs the session → MCP environment bindings
// resolver. The map it returns is keyed by lower-cased connector name; a
// value is the real server name of one of the connector's environments, or
// "none" for no environment (even when the connector has a default). An
// absent key, or an empty value, means the connector's default environment.
// Pass nil to clear it. Safe for concurrent use.
func SetMCPBindingResolver(f func(sessionID string) map[string]string) {
	mcpBindingMu.Lock()
	mcpBindingResolver = f
	mcpBindingMu.Unlock()
}

func mcpBindings(sessionID string) map[string]string {
	mcpBindingMu.RLock()
	f := mcpBindingResolver
	mcpBindingMu.RUnlock()
	if f == nil {
		return nil
	}
	return f(sessionID)
}

// envMember is one environment of a connector as mounted on an agent.
type envMember struct {
	Server  string
	Label   string
	Default bool
	Handle  *mcpcfg.Handle

	// listing overrides Handle.Cached as the cache read for sizing (tests).
	listing mcpListing
}

// src is the member's cached listing, or nil.
func (m envMember) src() mcpListing {
	if m.listing != nil {
		return m.listing
	}
	if m.Handle != nil && m.Handle.Cached != nil {
		return m.Handle.Cached
	}
	return nil
}

// badBindingLogged remembers the (session, connector) pairs already logged
// for a binding naming a server that is not one of the connector's
// environments. Bounded: reset past badBindingLogMax entries (a pair may then
// be logged again).
var (
	badBindingMu     sync.Mutex
	badBindingLogged = map[string]bool{}
)

const badBindingLogMax = 1024

// logBadBindingOnce reports whether the (session, connector) pair is to be
// logged now, recording it.
func logBadBindingOnce(sessionID, connector string) bool {
	k := sessionID + "\x00" + connector
	badBindingMu.Lock()
	defer badBindingMu.Unlock()
	if badBindingLogged[k] {
		return false
	}
	if len(badBindingLogged) >= badBindingLogMax {
		badBindingLogged = map[string]bool{}
	}
	badBindingLogged[k] = true
	return true
}

// resolveEnvironment picks the environment of connector for sessionID: the
// session's binding, else the default environment, else none. A binding to
// "none" is none; a binding naming a server not in envs is none (logged once
// per session and connector), never another environment.
func resolveEnvironment(sessionID, connector string, envs []envMember) (envMember, bool) {
	key := strings.ToLower(strings.TrimSpace(connector))
	if b, ok := mcpBindings(sessionID)[key]; ok {
		b = strings.TrimSpace(b)
		if b != "" {
			if strings.EqualFold(b, bindingNone) {
				return envMember{}, false
			}
			for _, m := range envs {
				if strings.EqualFold(m.Server, b) {
					return m, true
				}
			}
			if logBadBindingOnce(sessionID, key) {
				log.Printf("mcp: session %q binds connector %q to %q, which is not one of its environments: no environment", sessionID, connector, b)
			}
			return envMember{}, false
		}
	}
	for _, m := range envs {
		if m.Default {
			return m, true
		}
	}
	return envMember{}, false
}

// envSessionID resolves the user-facing session id of a toolset listing, as
// realSessionID does for a tool call: the steering tag, then the root-session
// tag (injected turns, sub-agents), then the context's own session.
func envSessionID(ctx adk.ReadonlyContext) string {
	if ctx == nil {
		return ""
	}
	if id := steerSessionID(ctx); id != "" {
		return id
	}
	if id := events.RootSessionFromContext(ctx); id != "" {
		return id
	}
	return ctx.SessionID()
}

// environmentToolset is a connector's toolset: one per agent mount.
type environmentToolset struct {
	connector string
	members   []envMember
}

// Name returns the connector name.
func (t *environmentToolset) Name() string { return t.connector }

// Tools returns the tools of the session's environment; none resolved (or an
// environment whose server could not be acquired) contributes no tool.
func (t *environmentToolset) Tools(ctx adk.ReadonlyContext) ([]tool.Tool, error) {
	m, ok := resolveEnvironment(envSessionID(ctx), t.connector, t.members)
	if !ok || m.Handle == nil || m.Handle.Toolset == nil {
		return nil, nil
	}
	return m.Handle.Toolset.Tools(ctx)
}

// Listed reports whether any environment's cache holds a listing.
func (t *environmentToolset) Listed() bool {
	for _, m := range t.members {
		if s := m.src(); s != nil && s.Listed() {
			return true
		}
	}
	return false
}

// EstimatedTokens is the largest cached listing among the environments. It
// reads caches only and never lists an environment.
func (t *environmentToolset) EstimatedTokens() int {
	best := 0
	for _, m := range t.members {
		if s := m.src(); s != nil {
			if n := s.EstimatedTokens(); n > best {
				best = n
			}
		}
	}
	return best
}

// Resolved names the environment sessionID resolves to.
func (t *environmentToolset) Resolved(sessionID string) (server, label string, ok bool) {
	m, ok := resolveEnvironment(sessionID, t.connector, t.members)
	if !ok {
		return "", "", false
	}
	return m.Server, m.Label, true
}

// mcpMount is one MCP mount of an agent: a plain server or a connector.
type mcpMount struct {
	Name     string
	Deferred *bool
	// Listing is what the deferral measures (nil: cannot be measured).
	Listing mcpListing
	Toolset tool.Toolset
}

// handleMount is the mount of a plain server handle.
func handleMount(h *mcpcfg.Handle) mcpMount {
	m := mcpMount{Name: h.Name, Deferred: h.Deferred, Toolset: h.Toolset}
	if h.Cached != nil {
		m.Listing = h.Cached
	}
	return m
}

// handleMounts maps plain handles to mounts.
func handleMounts(handles []*mcpcfg.Handle) []mcpMount {
	out := make([]mcpMount, 0, len(handles))
	for _, h := range handles {
		out = append(out, handleMount(h))
	}
	return out
}

// newEnvironmentMount builds the mount of connector con from the handles the
// pool acquired; a read-only agent keeps only read_only environments
// (connector-level, so all or none). ok is false when no environment remains.
func newEnvironmentMount(con mcpcfg.Connector, byName map[string]*mcpcfg.Handle, readOnly bool) (mcpMount, bool) {
	ets := &environmentToolset{connector: con.Name}
	var deferred *bool
	for i, s := range con.Envs {
		h := byName[strings.ToLower(s.Name)]
		if i == 0 && h != nil {
			deferred = h.Deferred // the parent's deferral applies to the connector
		}
		if h == nil || (readOnly && !h.ReadOnly) {
			continue
		}
		m := envMember{Server: s.Name, Handle: h}
		if s.Environment != nil {
			m.Label = s.Environment.Label
			m.Default = s.Environment.Default
		}
		ets.members = append(ets.members, m)
	}
	if len(ets.members) == 0 {
		return mcpMount{}, false
	}
	return mcpMount{Name: con.Name, Deferred: deferred, Listing: ets, Toolset: ets}, true
}

// ResolveSessionEnvironment names the environment of connector con that
// sessionID resolves to, by the same rule the agents' toolsets use: the
// session's binding, else the connector's default, else none (a binding to a
// server that is not one of con's environments is none). For surfaces that
// report the environment in use.
func ResolveSessionEnvironment(sessionID string, con mcpcfg.Connector) (server, label string, ok bool) {
	m, ok := resolveEnvironment(sessionID, con.Name, envMembersOf(con))
	if !ok {
		return "", "", false
	}
	return m.Server, m.Label, true
}
