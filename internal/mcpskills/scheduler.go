package mcpskills

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"sync"
	"time"

	"github.com/blouargant/omnis/internal/mcp"
)

const (
	// tickEvery is how often the scheduler looks for a server due a sync.
	tickEvery = time.Minute
	// syncEvery is the least time between two scheduled syncs of one server.
	syncEvery = time.Hour
)

// ErrUnknownServer: the server is not a configured HTTP server with skills.
var ErrUnknownServer = errors.New("mcpskills: unknown server")

// Status is one server's sync state, as Settings shows it.
type Status struct {
	Server      string    `json:"server"`
	Skills      []string  `json:"skills"`
	LastSync    time.Time `json:"last_sync"`
	LastError   string    `json:"last_error,omitempty"`
	Unsupported bool      `json:"unsupported"`
}

// serverState is what the scheduler remembers of one server.
type serverState struct {
	lastAttempt time.Time
	lastSync    time.Time
	lastError   string
	unsupported bool
	running     bool // a background sync is in flight
	pending     bool // a trigger arrived while it ran: run once more
}

// Scheduler keeps every configured server's skill cache current: at Start,
// then at most once an hour per server, and on Trigger / SyncNow. Each sync
// tries the owner candidates in order until one has a usable credential.
type Scheduler struct {
	src     Source
	servers func() []string
	now     func() time.Time

	// newTicker is replaced by tests.
	newTicker func(time.Duration) (<-chan time.Time, func())

	mu      sync.Mutex
	owners  func() []string
	state   map[string]*serverState
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	started bool
	closed  bool
}

// NewScheduler returns a scheduler reading the configured servers (names
// sharing a cache dir reduced to the first, DistinctServers) and the owner
// candidates on every use. now is the clock (time.Now in production).
func NewScheduler(src Source, servers func() []string, owners func() []string, now func() time.Time) *Scheduler {
	if now == nil {
		now = time.Now
	}
	ctx, cancel := context.WithCancel(context.Background())
	distinct := func() []string { return DistinctServers(servers()) }
	return &Scheduler{
		src: src, servers: distinct, owners: owners, now: now,
		newTicker: func(d time.Duration) (<-chan time.Time, func()) {
			t := time.NewTicker(d)
			return t.C, t.Stop
		},
		state:  map[string]*serverState{},
		ctx:    ctx,
		cancel: cancel,
	}
}

// SetOwners replaces the owner candidates (a surface installs its own).
func (s *Scheduler) SetOwners(owners func() []string) {
	s.mu.Lock()
	s.owners = owners
	s.mu.Unlock()
}

// EnsureDirs creates the (empty) cache directory of every configured server,
// so an agent built now sees skills synced later.
func (s *Scheduler) EnsureDirs() {
	for _, server := range s.servers() {
		if err := ensurePrivateDir(ServerDir(server)); err != nil {
			log.Printf("mcpskills: %s: creating the cache dir: %v", server, err)
		}
	}
}

// Start syncs every server now, in the background, then checks every minute
// for servers whose last attempt is an hour old. ctx ends the loop (as does
// Close). A second Start is a no-op.
func (s *Scheduler) Start(ctx context.Context) {
	s.mu.Lock()
	if s.started || s.closed {
		s.mu.Unlock()
		return
	}
	s.started = true
	tick, stop := s.newTicker(tickEvery)
	s.wg.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.wg.Done()
		defer stop()
		s.runDue()
		for {
			select {
			case <-ctx.Done():
				s.cancel() // the syncs in flight end with the loop
				return
			case <-s.ctx.Done():
				return
			case <-tick:
				s.runDue()
			}
		}
	}()
}

// runDue starts a background sync of every server due one.
func (s *Scheduler) runDue() {
	now := s.now()
	for _, server := range s.servers() {
		s.mu.Lock()
		st := s.stateLocked(server)
		due := !st.unsupported && !st.running &&
			(st.lastAttempt.IsZero() || now.Sub(st.lastAttempt) >= syncEvery)
		if due {
			s.startLocked(server)
		}
		s.mu.Unlock()
	}
}

// Trigger syncs server now, in the background. A trigger arriving while the
// server syncs runs it once more afterwards; more triggers add nothing.
func (s *Scheduler) Trigger(server string) {
	if !s.known(server) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.stateLocked(server)
	switch {
	case s.closed, st.unsupported:
	case st.running:
		st.pending = true
	default:
		s.startLocked(server)
	}
}

// startLocked launches the background sync of server. s.mu held.
func (s *Scheduler) startLocked(server string) {
	if s.closed {
		return
	}
	st := s.stateLocked(server)
	st.running = true
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			s.attempt(server)
			s.mu.Lock()
			if !st.pending || st.unsupported || s.closed {
				st.running, st.pending = false, false
				s.mu.Unlock()
				return
			}
			st.pending = false
			s.mu.Unlock()
		}
	}()
}

// attempt syncs server with the first owner candidate holding a usable
// credential, and records the outcome.
func (s *Scheduler) attempt(server string) {
	s.mu.Lock()
	owners := s.owners
	s.mu.Unlock()
	var cands []string
	if owners != nil {
		cands = owners()
	}
	var lastErr error
	for _, owner := range cands {
		if s.ctx.Err() != nil {
			return
		}
		res, err := Sync(s.ctx, s.src, server, owner)
		if needsCredential(err) {
			lastErr = err
			continue
		}
		s.record(server, res, err)
		return
	}
	if lastErr == nil {
		lastErr = errNoOwner
	}
	s.record(server, Result{}, lastErr)
}

// errNoOwner: there is no candidate owner yet (cookie mode right after boot).
// It is recorded without advancing the last attempt, so the next tick tries
// again once someone has a session.
var errNoOwner = errors.New("mcpskills: no user to sync as")

// needsCredential reports an error that only says the owner has no usable
// credential for the server.
func needsCredential(err error) bool {
	return errors.Is(err, mcp.ErrNeedsSignIn) || errors.Is(err, mcp.ErrNeedsInput)
}

// SyncNow syncs server as owner and waits for it. A server known not to
// publish skills answers mcp.ErrSkillsUnsupported without a request.
func (s *Scheduler) SyncNow(ctx context.Context, server, owner string) (Result, error) {
	if !s.known(server) {
		return Result{}, ErrUnknownServer
	}
	s.mu.Lock()
	unsupported := s.stateLocked(server).unsupported
	s.mu.Unlock()
	if unsupported {
		return Result{}, mcp.ErrSkillsUnsupported
	}
	res, err := Sync(ctx, s.src, server, owner)
	// A caller without a credential says nothing about the server: other
	// users may sync it fine, so the shared state (and the schedule) is left
	// as it was.
	if ctx.Err() == nil && !needsCredential(err) {
		s.record(server, res, err)
	}
	return res, err
}

// record stores the outcome of one sync attempt. A successful sync that
// could not verify some skills still advances last_sync (the listing worked
// and the rest is current) but shows a fixed status text until a clean sync.
func (s *Scheduler) record(server string, res Result, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.stateLocked(server)
	now := s.now()
	if errors.Is(err, errNoOwner) || errors.Is(err, mcp.ErrServerNotPooled) {
		// Nothing was asked of the server: retry at the next tick.
		st.lastError = statusError(err)
		return
	}
	st.lastAttempt = now
	switch {
	case err == nil:
		st.lastSync, st.lastError = now, ""
		if res.Unverified > 0 {
			st.lastError = unverifiedStatus(res.Unverified)
		}
	case errors.Is(err, mcp.ErrSkillsUnsupported):
		st.unsupported, st.lastError = true, ""
	default:
		st.lastError = statusError(err)
		log.Printf("mcpskills: %s: sync failed: %v", server, err)
	}
}

// statusError is the message Settings shows for a failed sync: a fixed text,
// so nothing a server sent reaches the page (the cause is logged).
func statusError(err error) string {
	switch {
	case errors.Is(err, errNoOwner):
		return "No user has a credential for this server yet"
	case errors.Is(err, mcp.ErrServerNotPooled):
		return "The server is not loaded yet"
	case errors.Is(err, mcp.ErrNeedsSignIn):
		return "Sign in to the server to sync its skills"
	case errors.Is(err, mcp.ErrNeedsInput):
		return "Answer the server's inputs to sync its skills"
	default:
		return "Skills sync failed (see the server log)"
	}
}

// unverifiedStatus is the fixed text for a sync that kept the previous copy
// of n skills it could not verify (the causes are logged).
func unverifiedStatus(n int) string {
	if n == 1 {
		return "1 skill could not be verified; previous copy kept"
	}
	return fmt.Sprintf("%d skills could not be verified; previous copy kept", n)
}

// Status reports every configured server, sorted by name. Skills are what
// the cache holds now.
func (s *Scheduler) Status() []Status {
	servers := append([]string(nil), s.servers()...)
	sort.Strings(servers)
	out := make([]Status, 0, len(servers))
	for _, server := range servers {
		st := Status{Server: server, Skills: []string{}}
		if ents, err := Installed(server); err == nil {
			for _, e := range ents {
				st.Skills = append(st.Skills, e.LocalName)
			}
		}
		s.mu.Lock()
		if ss, ok := s.state[server]; ok {
			st.LastSync, st.LastError, st.Unsupported = ss.lastSync, ss.lastError, ss.unsupported
		}
		s.mu.Unlock()
		out = append(out, st)
	}
	return out
}

// Reset forgets which servers do not publish skills (after a config reload),
// so they are asked again at the next tick.
func (s *Scheduler) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, st := range s.state {
		if st.unsupported {
			st.unsupported = false
			st.lastAttempt = time.Time{}
		}
	}
}

// Close stops the loop and every sync in flight, and waits for them. Safe to
// call more than once.
func (s *Scheduler) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.mu.Unlock()
	s.cancel()
	s.wg.Wait()
}

// known reports whether server is configured.
func (s *Scheduler) known(server string) bool {
	for _, n := range s.servers() {
		if n == server {
			return true
		}
	}
	return false
}

func (s *Scheduler) stateLocked(server string) *serverState {
	st, ok := s.state[server]
	if !ok {
		st = &serverState{}
		s.state[server] = st
	}
	return st
}
