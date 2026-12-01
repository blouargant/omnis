// inputs.go — interactive resolution of "${input:id}" template
// references inside MCP server configs.
//
// At config-load time servers may embed references to user-supplied
// values, e.g. `"Authorization": "Bearer ${input:github_pat}"`. The
// matching input is declared in the top-level `inputs` array (id,
// type, description, password). The resolver prompts the user the
// first time it sees a given id and caches the answer process-wide so
// concurrent sessions sharing the same server reuse the same value.
//
// Password-typed inputs flow through the askuser registry with the
// Question.Password flag set; web/TUI surfaces render a masked input
// for these.
package mcp

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blouargant/omnis/core/events"
	"github.com/blouargant/omnis/internal/askuser"
	"github.com/blouargant/omnis/internal/deps"
)

// inputRefRe matches "${input:id}" anywhere in a string. The id is
// captured in group 1. The pattern follows VS Code's input variable
// syntax exactly.
var inputRefRe = regexp.MustCompile(`\$\{input:([a-zA-Z0-9_.-]+)\}`)

// hasInputReferences reports whether any string field of s contains a
// "${input:id}" reference. Servers without references skip the lazy
// resolver wrapper.
func hasInputReferences(s Server) bool {
	if inputRefRe.MatchString(s.Command) || inputRefRe.MatchString(s.URL) {
		return true
	}
	for _, a := range s.Args {
		if inputRefRe.MatchString(a) {
			return true
		}
	}
	for _, v := range s.Env {
		if inputRefRe.MatchString(v) {
			return true
		}
	}
	for _, v := range s.Headers {
		if inputRefRe.MatchString(v) {
			return true
		}
	}
	return false
}

// InputResolver bridges MCP "${input:id}" references to the askuser
// registry. One resolver is shared across the whole process so a
// credential entered once is reused across sessions and across agent
// generations.
//
// Cache key is the input id alone (not (server, id)) so the same input
// referenced by multiple servers prompts the user exactly once. In the shared
// (cookie-identity) deployment an owner resolver is installed (see
// SetOwnerResolver) and the key becomes (owner, input id), so one user's typed
// credential is never served to another user's prompt.
type InputResolver struct {
	reg *askuser.Registry

	mu       sync.Mutex
	cache    map[string]string
	inflight map[string]chan struct{}
}

// NewInputResolver returns a resolver backed by reg. A nil registry
// disables interactive resolution: a server with template references
// will fail to connect with a clear error.
func NewInputResolver(reg *askuser.Registry) *InputResolver {
	return &InputResolver{
		reg:      reg,
		cache:    map[string]string{},
		inflight: map[string]chan struct{}{},
	}
}

// Resolve returns the user-supplied value for the given input,
// prompting on first call (and coalescing concurrent racers onto a
// single prompt).
func (r *InputResolver) Resolve(ctx context.Context, in Input) (string, error) {
	if r == nil || r.reg == nil {
		return "", fmt.Errorf("mcp input %q: no askuser registry is wired", in.ID)
	}
	if in.ID == "" {
		return "", fmt.Errorf("mcp input: missing id")
	}
	key := inputCacheKey(ctx, in.ID)

	r.mu.Lock()
	if v, ok := r.cache[key]; ok {
		r.mu.Unlock()
		return v, nil
	}
	if wait, ok := r.inflight[key]; ok {
		r.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return "", ctx.Err()
		}
		r.mu.Lock()
		v, ok := r.cache[key]
		r.mu.Unlock()
		if ok {
			return v, nil
		}
		return "", fmt.Errorf("mcp input %q: concurrent resolution failed", in.ID)
	}
	done := make(chan struct{})
	r.inflight[key] = done
	r.mu.Unlock()

	v, err := r.askAndCache(ctx, in, key)
	close(done)
	r.mu.Lock()
	delete(r.inflight, key)
	r.mu.Unlock()
	return v, err
}

// cached returns the answer already given for input id in ctx's turn (per
// owner when an owner resolver is installed), without asking.
func (r *InputResolver) cached(ctx context.Context, id string) (string, bool) {
	if r == nil {
		return "", false
	}
	key := inputCacheKey(ctx, id)
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.cache[key]
	return v, ok
}

func (r *InputResolver) askAndCache(ctx context.Context, in Input, key string) (string, error) {
	q := r.buildQuestion(in)
	ans, err := r.reg.Ask(ctx, sessionIDFromContext(ctx), q)
	if err != nil {
		return "", err
	}
	if ans.Cancelled {
		return "", fmt.Errorf("mcp input %q: user cancelled", in.ID)
	}
	val := answerToValue(in, ans)
	if val == "" && in.Default != "" {
		val = in.Default
	}
	if val == "" {
		return "", fmt.Errorf("mcp input %q: empty answer", in.ID)
	}
	r.mu.Lock()
	r.cache[key] = val
	r.mu.Unlock()
	return val, nil
}

// buildQuestion translates an Input declaration into the askuser
// Question shape the surfaces know how to render. pickString → single-
// choice with the input's Options; promptString → free-text, with
// Password forwarded so the UI masks the input field.
func (r *InputResolver) buildQuestion(in Input) askuser.Question {
	prompt := in.Description
	if prompt == "" {
		prompt = fmt.Sprintf("Provide a value for MCP input %q", in.ID)
	}
	switch in.Kind() {
	case InputPickString:
		return askuser.Question{
			Kind:    askuser.KindSingle,
			Prompt:  prompt,
			Choices: append([]string(nil), in.Options...),
			Default: in.Default,
		}
	default:
		return askuser.Question{
			Kind:     askuser.KindText,
			Prompt:   prompt,
			Default:  in.Default,
			Password: in.Password,
		}
	}
}

func answerToValue(in Input, ans askuser.Answer) string {
	if in.Kind() == InputPickString {
		if len(ans.Selected) > 0 {
			return ans.Selected[0]
		}
		// Fall back to free-text if a surface returned text instead of
		// a choice (e.g. the "other" path in the stdin asker).
		return ans.Text
	}
	return ans.Text
}

// sessionIDFromContext extracts the active session ID from ctx by
// type-asserting against the ADK ReadonlyContext interface. Plain
// context.Background() returns "".
func sessionIDFromContext(ctx context.Context) string {
	// Prefer the turn's user-facing session. Under a sub-agent, ctx's own
	// SessionID() is agenttool's ephemeral per-call session, which no pane
	// displays and — in cookie mode — no user owns, so a question registered
	// there could never be delivered or answered. Every turn entry point plants
	// the real id with events.WithRootSession and it propagates into sub-agents.
	if id := events.RootSessionFromContext(ctx); id != "" {
		return id
	}
	if sc, ok := ctx.(interface{ SessionID() string }); ok {
		return sc.SessionID()
	}
	return ""
}

var (
	ownerMu       sync.RWMutex
	ownerResolver func(sessionID string) string
)

// SetOwnerResolver installs the process-wide session → owner lookup used to
// scope the input cache per user. Only the shared (cookie-identity) server
// installs one; nil (the default) keeps the single-user behaviour of one
// process-wide cache keyed by input id.
func SetOwnerResolver(fn func(sessionID string) string) {
	ownerMu.Lock()
	ownerResolver = fn
	ownerMu.Unlock()
}

// OwnerForSession returns the owner the installed resolver maps sessionID to
// ("" when it cannot map it); scoped is false when no resolver is installed
// (one user per process).
func OwnerForSession(sessionID string) (owner string, scoped bool) {
	ownerMu.RLock()
	fn := ownerResolver
	ownerMu.RUnlock()
	if fn == nil {
		return "", false
	}
	return fn(sessionID), true
}

// inputCacheKey returns the cache/in-flight key for input id in ctx's turn:
// the bare id with no owner resolver, else (owner, id).
func inputCacheKey(ctx context.Context, id string) string {
	ownerMu.RLock()
	fn := ownerResolver
	ownerMu.RUnlock()
	if fn == nil {
		return id
	}
	return fn(sessionIDFromContext(ctx)) + "\x00" + id
}

// inputCacheKeyFor is inputCacheKey for an owner named explicitly (a request
// made outside any turn, such as a background events poll).
func inputCacheKeyFor(owner, id string) string {
	ownerMu.RLock()
	fn := ownerResolver
	ownerMu.RUnlock()
	if fn == nil {
		return id
	}
	return owner + "\x00" + id
}

// cachedFor returns owner's answer already given for input id, without asking.
func (r *InputResolver) cachedFor(owner, id string) (string, bool) {
	if r == nil {
		return "", false
	}
	key := inputCacheKeyFor(owner, id)
	r.mu.Lock()
	defer r.mu.Unlock()
	v, ok := r.cache[key]
	return v, ok
}

// resolveServerTemplates returns a copy of s with every "${input:id}"
// reference in any string field replaced by the user's answer. The
// inputs slice is searched to look up the matching Input declaration;
// references to undeclared inputs are an error.
func resolveServerTemplates(ctx context.Context, r *InputResolver, s Server, inputs []Input) (Server, error) {
	out := s
	expand := func(text string) (string, error) {
		return r.expand(ctx, text, inputs, s.Name)
	}

	if s.Command != "" {
		v, err := expand(s.Command)
		if err != nil {
			return s, err
		}
		out.Command = v
	}
	if s.URL != "" {
		v, err := expand(s.URL)
		if err != nil {
			return s, err
		}
		out.URL = v
	}
	if len(s.Args) > 0 {
		out.Args = make([]string, len(s.Args))
		for i, a := range s.Args {
			v, err := expand(a)
			if err != nil {
				return s, err
			}
			out.Args[i] = v
		}
	}
	if len(s.Env) > 0 {
		out.Env = make(map[string]string, len(s.Env))
		for k, v := range s.Env {
			vv, err := expand(v)
			if err != nil {
				return s, err
			}
			out.Env[k] = vv
		}
	}
	if len(s.Headers) > 0 {
		out.Headers = make(map[string]string, len(s.Headers))
		for k, v := range s.Headers {
			vv, err := expand(v)
			if err != nil {
				return s, err
			}
			out.Headers[k] = vv
		}
	}
	return out, nil
}

// expand walks text for every "${input:id}" reference and substitutes
// the resolver-supplied value. Returns the original text unchanged
// when no references are present (no allocation on the hot path).
func (r *InputResolver) expand(ctx context.Context, text string, inputs []Input, serverName string) (string, error) {
	if !inputRefRe.MatchString(text) {
		return text, nil
	}
	var resolveErr error
	out := inputRefRe.ReplaceAllStringFunc(text, func(match string) string {
		if resolveErr != nil {
			return match
		}
		sub := inputRefRe.FindStringSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		id := sub[1]
		in, ok := lookupInput(inputs, id)
		if !ok {
			resolveErr = fmt.Errorf("mcp server %q: unknown input %q", serverName, id)
			return match
		}
		v, err := r.Resolve(ctx, in)
		if err != nil {
			resolveErr = err
			return match
		}
		return v
	})
	return out, resolveErr
}

func lookupInput(inputs []Input, id string) (Input, bool) {
	for _, in := range inputs {
		if in.ID == id {
			return in, true
		}
	}
	return Input{}, false
}

// lazyTransport is an mcp.Transport that defers building the underlying
// transport until first Connect, so input prompts fire at first tool
// use (when a session context is available) rather than at agent
// build. All concurrent Connect calls share a single resolution
// attempt via `once`; the resolved server config is cached for the
// lifetime of this transport, so reconnects (after network blips on
// the http transport) don't re-prompt.
type lazyTransport struct {
	server   Server
	inputs   []Input
	resolver *InputResolver

	once     sync.Once
	resolved Server
	err      error
}

func newLazyTransport(s Server, inputs []Input, r *InputResolver) *lazyTransport {
	return &lazyTransport{server: s, inputs: inputs, resolver: r}
}

// Connect resolves any pending template references, then delegates to
// the real transport. Failures are sticky — once init fails, every
// future Connect returns the same error so we never repeatedly pester
// the user for a credential they already declined.
func (l *lazyTransport) Connect(ctx context.Context) (mcp.Connection, error) {
	l.once.Do(func() {
		if err := ensureServerDeps(ctx, l.resolver, l.server); err != nil {
			l.err = err
			return
		}
		resolved, err := resolveServerTemplates(ctx, l.resolver, l.server, l.inputs)
		if err != nil {
			l.err = err
			return
		}
		l.resolved = resolved
	})
	if l.err != nil {
		return nil, l.err
	}
	// Resolution and the dependency gate ran once; only the transport (and,
	// for stdio, the process) is rebuilt on each connect.
	real, err := buildTransport(l.resolved)
	if err != nil {
		return nil, err
	}
	return real.Connect(ctx)
}

// ensureServerDeps enforces a server's declared `requires:` before its first
// connect: each missing binary is installed with user consent (via the askuser
// registry the resolver already carries) through the Bash safety floor, then
// rechecked. A dependency that stays unavailable returns an error — which the
// caller stores as the lazyTransport's sticky error, so the MCP server reports
// as unreachable (the model can fall back) instead of the host degrading
// silently. Servers with no `requires` are a no-op.
func ensureServerDeps(ctx context.Context, r *InputResolver, s Server) error {
	if len(s.Requires) == 0 {
		return nil
	}
	var reg *askuser.Registry
	if r != nil {
		reg = r.reg
	}
	outcomes := deps.Ensure(ctx, sessionIDFromContext(ctx), s.Requires, deps.NewAskuserConfirmer(reg), deps.BashInstaller)
	var unmet []string
	for _, o := range outcomes {
		if !o.Available {
			unmet = append(unmet, fmt.Sprintf("%s (%s)", o.Requirement.Command, o.Reason))
		}
	}
	if len(unmet) > 0 {
		return fmt.Errorf("mcp server %q unavailable — missing dependencies: %s", s.Name, strings.Join(unmet, "; "))
	}
	return nil
}
