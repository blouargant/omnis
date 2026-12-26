package mcp

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/blouargant/omnis/internal/askuser"
	"github.com/modelcontextprotocol/go-sdk/auth"
)

// signInTTL bounds the life of a pending sign-in: its start id and its OAuth
// state stop working after it.
const signInTTL = 10 * time.Minute

var (
	// ErrSignInOutsideToolCall: a sign-in card may only be raised from a tool
	// call, never while listing tools or opening a session under a model request.
	ErrSignInOutsideToolCall = errors.New("mcp: OAuth sign-in is only possible inside a tool call")
	// ErrNonInteractive: nobody can answer a sign-in card in this process.
	ErrNonInteractive = errors.New("mcp: sign in first (omnis cannot ask anyone in this run)")
	// ErrSignInDeclined: the user cancelled the sign-in card.
	ErrSignInDeclined = errors.New("mcp: the user declined to sign in")
	// ErrWrongOwner: the caller is not the owner of the pending sign-in.
	ErrWrongOwner = errors.New("mcp: sign-in belongs to another user")
	// ErrSignInExpired: the pending sign-in is older than its 10-minute life.
	ErrSignInExpired = errors.New("mcp: sign-in expired")
	// ErrUnknownSignIn: no pending sign-in has this id or state (or it was used).
	ErrUnknownSignIn = errors.New("mcp: unknown or already used sign-in")
	// ErrSignedInElsewhere: a concurrent call for the same (owner, server)
	// completed the sign-in. Its code is bound to that call's state and PKCE
	// verifier, so the waiter cannot use it; its caller retries with the stored
	// token instead.
	ErrSignedInElsewhere = errors.New("mcp: sign-in completed by a concurrent call; retry")
	// ErrSignInSuperseded: a sign-in started from the UI and never opened was
	// replaced by a tool call's card (so an abandoned UI sign-in does not
	// block the owner's agent for its 10-minute life).
	ErrSignInSuperseded = errors.New("mcp: sign-in superseded by a newer one")
)

// serverError is an error whose message names the server while errors.Is
// still matches the sentinel.
type serverError struct {
	sentinel error
	msg      string
}

func (e *serverError) Error() string { return e.msg }
func (e *serverError) Unwrap() error { return e.sentinel }

func nonInteractiveError(server string) error {
	if server == "" {
		return ErrNonInteractive
	}
	return &serverError{ErrNonInteractive, fmt.Sprintf("Sign in to %s first (omnis cannot ask anyone in this run)", server)}
}

func declinedError(server string) error {
	return &serverError{ErrSignInDeclined, fmt.Sprintf("The user declined to sign in to %s", server)}
}

type toolCallSignInKey struct{}
type signInNotifyKey struct{}

// toolCallScope is the permission to ask for a sign-in. It is a pointer with a
// live flag rather than a plain marker because go-sdk keeps the values of the
// context a session was opened with for the session's whole life (its
// background requests and its replies to the server): ending the scope when
// the call returns keeps those from ever raising a card.
type toolCallScope struct{ live atomic.Bool }

// ToolCallContextForTest marks ctx as a tool call for good. It is a test seam
// for other packages' tests (the server's sign-in route tests drive a Fetcher
// directly); production code marks a call with beginToolCall, whose scope ends
// when the call returns.
func ToolCallContextForTest(ctx context.Context) context.Context {
	ctx, _ = beginToolCall(ctx)
	return ctx
}

// beginToolCall marks ctx as a tool call until end is called.
func beginToolCall(ctx context.Context) (context.Context, func()) {
	s := &toolCallScope{}
	s.live.Store(true)
	return context.WithValue(ctx, toolCallSignInKey{}, s), func() { s.live.Store(false) }
}

func toolCallSignIn(ctx context.Context) bool {
	s, _ := ctx.Value(toolCallSignInKey{}).(*toolCallScope)
	return s != nil && s.live.Load()
}

// WithSignInNotify makes the server fetcher hand the start path to notify
// instead of asking a question (a sign-in started ahead of time from the UI).
func WithSignInNotify(ctx context.Context, notify func(startPath string)) context.Context {
	return context.WithValue(ctx, signInNotifyKey{}, notify)
}

func signInNotify(ctx context.Context) func(string) {
	fn, _ := ctx.Value(signInNotifyKey{}).(func(string))
	return fn
}

type noSignInKey struct{}

// WithoutSignIn marks ctx as an unattended turn (a scheduled routine, a /loop,
// a mailbox message, a background-task notification, a spawned task's result,
// an inbound A2A call): nobody is watching it, so a sign-in card would wait
// forever. A tool call under it refuses with the non-interactive error instead.
func WithoutSignIn(ctx context.Context) context.Context {
	return context.WithValue(ctx, noSignInKey{}, true)
}

// Unattended reports whether ctx was marked by WithoutSignIn: a turn nobody is
// watching, where any card would wait forever.
func Unattended(ctx context.Context) bool { return signInDisabled(ctx) }

func signInDisabled(ctx context.Context) bool {
	v, _ := ctx.Value(noSignInKey{}).(bool)
	return v
}

// checkSignIn reports whether a sign-in may be asked from ctx: never in an
// unattended turn, only inside a tool call, and only when someone can answer.
func checkSignIn(ctx context.Context, server string) error {
	if signInDisabled(ctx) {
		return nonInteractiveError(server)
	}
	if !toolCallSignIn(ctx) {
		return ErrSignInOutsideToolCall
	}
	if askuser.NonInteractive() {
		return nonInteractiveError(server)
	}
	return nil
}

// randomToken returns 256 random bits, base64url-encoded.
func randomToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// stateFromAuthURL reads the OAuth state go-sdk put in the authorization URL.
func stateFromAuthURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("mcp: invalid authorization URL: %w", err)
	}
	state := u.Query().Get("state")
	if state == "" {
		return "", errors.New("mcp: authorization URL carries no state")
	}
	return state, nil
}

type pendingSignIn struct {
	id, state, owner, server, session, authURL string
	deadline                                   time.Time                      // zero: no deadline yet (a card not clicked)
	notify                                     bool                           // started from the UI (no card)
	started                                    bool                           // Start consumed the id
	startedCh                                  chan struct{}                  // closed by Start
	completed                                  bool                           // Complete consumed the state
	questionID                                 string                         // the card, when one was asked
	result                                     chan *auth.AuthorizationResult // buffer 1
	declined                                   chan struct{}                  // closed by Decline
	superseded                                 chan struct{}                  // closed when a tool call replaces it
	done                                       chan struct{}                  // closed when the fetcher returns
	err                                        error                          // the fetcher's error, set before done closes
}

// SignIns holds the pending OAuth sign-ins of the server: one per (owner,
// server), reachable by its start id (the card's link) and by its OAuth state
// (the provider's callback).
type SignIns struct {
	reg   *askuser.Registry
	now   func() time.Time
	after func(d time.Duration) (<-chan time.Time, func()) // a timer and its stop

	mu        sync.Mutex
	startPath func(id string) string
	byID      map[string]*pendingSignIn
	byState   map[string]*pendingSignIn
	byKey     map[string]*pendingSignIn
}

// NewSignIns returns an empty set of pending sign-ins asking on reg.
func NewSignIns(reg *askuser.Registry) *SignIns {
	return &SignIns{
		reg:       reg,
		now:       time.Now,
		after:     realAfter,
		startPath: func(id string) string { return "/api/mcp/oauth/start?id=" + url.QueryEscape(id) },
		byID:      map[string]*pendingSignIn{},
		byState:   map[string]*pendingSignIn{},
		byKey:     map[string]*pendingSignIn{},
	}
}

// SetStartPath installs the start URL of a pending id (the server mounts it
// under its base path).
func (s *SignIns) SetStartPath(fn func(id string) string) {
	if fn == nil {
		return
	}
	s.mu.Lock()
	s.startPath = fn
	s.mu.Unlock()
}

func realAfter(d time.Duration) (<-chan time.Time, func()) {
	t := time.NewTimer(d)
	return t.C, func() { t.Stop() }
}

func signInKey(owner, server string) string { return owner + "\x00" + server }

// Fetcher returns the AuthorizationCodeFetcher of one (owner, server) for a
// session: it registers a pending sign-in, asks the user (or notifies, see
// WithSignInNotify) and waits for the callback.
func (s *SignIns) Fetcher(owner, server, sessionID, description string) auth.AuthorizationCodeFetcher {
	return func(ctx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
		if err := checkSignIn(ctx, server); err != nil {
			return nil, err
		}
		if args == nil {
			return nil, errors.New("mcp: no authorization URL")
		}
		state, err := stateFromAuthURL(args.URL)
		if err != nil {
			return nil, err
		}
		notify := signInNotify(ctx)
		for {
			p, first, err := s.register(owner, server, sessionID, state, args.URL, notify != nil)
			if err != nil {
				return nil, err
			}
			if first {
				res, err := s.wait(ctx, p, notify, description)
				s.finish(p, err)
				return res, err
			}
			res, err := s.waitOther(ctx, p)
			// The first caller was stopped (or superseded), not this one:
			// sign in ourselves.
			if (errors.Is(err, context.Canceled) || errors.Is(err, ErrSignInSuperseded)) && ctx.Err() == nil {
				continue
			}
			return res, err
		}
	}
}

// live reports whether p can still complete.
func (s *SignIns) live(p *pendingSignIn) bool {
	return p.deadline.IsZero() || s.now().Before(p.deadline)
}

// register adds a pending sign-in, or returns the live one of (owner, server)
// with first=false.
//
// In notify mode the sign-in lives signInTTL from now. In question mode it has
// no deadline until Start (the click), which gives it signInTTL.
//
// Any new caller supersedes a notify-mode sign-in the user never opened: the
// UI sign-in shows no card, so an abandoned one would otherwise block the
// owner's agent calls, and a second click on Connect, for its whole life.
func (s *SignIns) register(owner, server, session, state, authURL string, notify bool) (*pendingSignIn, bool, error) {
	id, err := randomToken()
	if err != nil {
		return nil, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := signInKey(owner, server)
	// A live sign-in for the same (owner, server) is shared; an expired one
	// (its card can no longer complete) does not block a new one.
	if cur := s.byKey[key]; cur != nil && s.live(cur) {
		// A notify-mode sign-in never opened is superseded by a card (a
		// tool call) and by a new UI attempt (the user clicked Connect
		// again: the old link was abandoned). Anything else is shared.
		if !cur.notify || cur.started {
			return cur, false, nil
		}
		s.supersedeLocked(cur)
	}
	if _, dup := s.byState[state]; dup {
		return nil, false, errors.New("mcp: duplicate OAuth state")
	}
	p := &pendingSignIn{
		id: id, state: state, owner: owner, server: server, session: session, authURL: authURL,
		result:     make(chan *auth.AuthorizationResult, 1),
		declined:   make(chan struct{}),
		superseded: make(chan struct{}),
		startedCh:  make(chan struct{}),
		done:       make(chan struct{}),
		notify:     notify,
	}
	if notify {
		p.deadline = s.now().Add(signInTTL)
	}
	s.byID[id] = p
	s.byState[state] = p
	s.byKey[key] = p
	return p, true, nil
}

// supersedeLocked retires p (a notify-mode sign-in never opened): its id and
// state stop working and its fetcher returns ErrSignInSuperseded, which also
// sends its waiters back to register. s.mu is held.
func (s *SignIns) supersedeLocked(p *pendingSignIn) {
	if s.byID[p.id] == p {
		delete(s.byID, p.id)
	}
	if s.byState[p.state] == p {
		delete(s.byState, p.state)
	}
	if key := signInKey(p.owner, p.server); s.byKey[key] == p {
		delete(s.byKey, key)
	}
	close(p.superseded)
}

// Pending reports whether owner has a live pending sign-in to server.
func (s *SignIns) Pending(owner, server string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.byKey[signInKey(owner, server)]
	// An unopened UI sign-in does not count: a new attempt replaces it.
	return cur != nil && s.live(cur) && (!cur.notify || cur.started)
}

// waitOther waits for the sign-in another call started for the same
// (owner, server).
func (s *SignIns) waitOther(ctx context.Context, p *pendingSignIn) (*auth.AuthorizationResult, error) {
	select {
	case <-p.done:
		if p.err != nil {
			return nil, p.err
		}
		return nil, ErrSignedInElsewhere
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *SignIns) wait(ctx context.Context, p *pendingSignIn, notify func(string), description string) (*auth.AuthorizationResult, error) {
	s.mu.Lock()
	link := s.startPath(p.id)
	s.mu.Unlock()

	if notify != nil {
		notify(link)
		expired, stop := s.after(p.deadline.Sub(s.now()))
		defer stop()
		select {
		case res := <-p.result:
			return res, nil
		case <-p.declined:
			return nil, declinedError(p.server)
		case <-p.superseded:
			return nil, ErrSignInSuperseded
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-expired:
			return nil, ErrSignInExpired
		}
	}

	if s.reg == nil {
		return nil, nonInteractiveError(p.server)
	}
	qid, err := randomToken()
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	p.questionID = qid
	s.mu.Unlock()
	qctx, cancel := context.WithCancel(ctx)
	defer cancel() // dismisses the card if it is still pending
	answers := make(chan askuser.Answer, 1)
	go func() {
		ans, _ := s.reg.Ask(qctx, p.session, askuser.Question{
			ID:     qid,
			Kind:   askuser.KindOAuth,
			Prompt: "Sign in to " + p.server,
			Link:   link,
			Item:   &askuser.QuestionItem{Kind: "mcp", Name: p.server, Source: description},
		})
		answers <- ans
	}()
	started := p.startedCh
	var expired <-chan time.Time
	stopTimer := func() {}
	defer func() { stopTimer() }()
	for {
		select {
		case res := <-p.result:
			return res, nil
		case <-p.declined:
			return nil, declinedError(p.server)
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-started:
			// The user clicked: the sign-in now has signInTTL to complete.
			started = nil
			s.mu.Lock()
			d := p.deadline.Sub(s.now())
			s.mu.Unlock()
			expired, stopTimer = s.after(d)
		case <-expired:
			return nil, ErrSignInExpired
		case ans := <-answers:
			// Complete delivers the result before it resolves the card.
			select {
			case res := <-p.result:
				return res, nil
			default:
			}
			if ans.Cancelled && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			// A cancellation, or any answer that did not sign in, declines.
			return nil, declinedError(p.server)
		}
	}
}

// finish removes the pending sign-in and releases its waiters.
func (s *SignIns) finish(p *pendingSignIn, err error) {
	s.mu.Lock()
	if s.byID[p.id] == p {
		delete(s.byID, p.id)
	}
	if s.byState[p.state] == p {
		delete(s.byState, p.state)
	}
	if key := signInKey(p.owner, p.server); s.byKey[key] == p {
		delete(s.byKey, key)
	}
	p.err = err
	s.mu.Unlock()
	close(p.done)
}

// Start consumes a pending id and returns the provider's authorization URL.
func (s *SignIns) Start(id, owner string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.byID[id]
	if p == nil || p.started {
		return "", ErrUnknownSignIn
	}
	if !s.live(p) {
		delete(s.byID, id)
		return "", ErrSignInExpired
	}
	if p.owner != owner {
		return "", ErrWrongOwner
	}
	p.started = true
	if p.deadline.IsZero() {
		p.deadline = s.now().Add(signInTTL)
	}
	close(p.startedCh)
	delete(s.byID, id)
	return p.authURL, nil
}

// Complete hands the provider's callback to the waiting fetcher and returns
// the server name.
func (s *SignIns) Complete(state, code, iss, owner string) (string, error) {
	server, _, err := s.complete(state, code, iss, owner, true)
	return server, err
}

// CompleteAny is Complete for a callback that carries no identity (the
// provider's redirect arrived without the platform cookie): the state alone
// authenticates it. It also returns the sign-in's owner.
func (s *SignIns) CompleteAny(state, code, iss string) (server, owner string, err error) {
	return s.complete(state, code, iss, "", false)
}

func (s *SignIns) complete(state, code, iss, owner string, checkOwner bool) (string, string, error) {
	s.mu.Lock()
	p := s.byState[state]
	if p == nil || p.completed {
		s.mu.Unlock()
		return "", "", ErrUnknownSignIn
	}
	if !s.live(p) {
		delete(s.byState, state)
		s.mu.Unlock()
		return "", "", ErrSignInExpired
	}
	if checkOwner && p.owner != owner {
		s.mu.Unlock()
		return "", "", ErrWrongOwner
	}
	p.completed = true
	delete(s.byState, state)
	qid, session := p.questionID, p.session
	s.mu.Unlock()

	p.result <- &auth.AuthorizationResult{Code: code, State: state, Iss: iss}
	if qid != "" && s.reg != nil {
		_ = s.reg.Resolve(session, qid, askuser.Answer{Text: "signed in"})
	}
	return p.server, p.owner, nil
}

// Decline ends the pending sign-in of state as declined (the provider
// redirected back with an error, e.g. access_denied) and returns the server
// name. Single use, owner-checked like Complete; the waiting fetcher returns
// ErrSignInDeclined.
func (s *SignIns) Decline(state, owner string) (string, error) {
	return s.decline(state, owner, true)
}

// DeclineAny is Decline for a callback that carries no identity.
func (s *SignIns) DeclineAny(state string) (string, error) {
	return s.decline(state, "", false)
}

func (s *SignIns) decline(state, owner string, checkOwner bool) (string, error) {
	s.mu.Lock()
	p := s.byState[state]
	if p == nil || p.completed {
		s.mu.Unlock()
		return "", ErrUnknownSignIn
	}
	if !s.live(p) {
		delete(s.byState, state)
		s.mu.Unlock()
		return "", ErrSignInExpired
	}
	if checkOwner && p.owner != owner {
		s.mu.Unlock()
		return "", ErrWrongOwner
	}
	p.completed = true
	delete(s.byState, state)
	s.mu.Unlock()
	// The fetcher's deferred cancel dismisses the card.
	close(p.declined)
	return p.server, nil
}
