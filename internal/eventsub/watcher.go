package eventsub

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/blouargant/omnis/internal/mcp"
)

const (
	// chatLifetime is how long a chat subscription lives after creation.
	chatLifetime = 7 * 24 * time.Hour
	// defaultInterval is the poll interval when the server gives none.
	defaultInterval = 5 * time.Second
	// minInterval is the floor of a server-given poll interval.
	minInterval = time.Second
	// backoffStart and backoffMax bound the retry delay after an error.
	backoffStart = 5 * time.Second
	backoffMax   = 5 * time.Minute
	// inputRetry is how often a needs_input subscription tries again: the
	// missing answer only gets cached during a turn of its owner.
	inputRetry = 5 * time.Minute
	// signInRetry is the fallback re-poll of a needs_sign_in subscription: a
	// sign-in wakes it at once (Resume), but the owner key of the callback may
	// not match, and -32024 can also mean an access right granted out of band.
	signInRetry = 15 * time.Minute
	// maxSeen is how many event ids a subscription remembers for dedup.
	maxSeen = 256
)

// ErrNotFound is returned for an unknown subscription id.
var ErrNotFound = errors.New("eventsub: no such subscription")

var errClosed = errors.New("eventsub: watcher closed")

// Poller reads events from an MCP server (satisfied by *mcp.Pool).
type Poller interface {
	PollEvents(ctx context.Context, server, owner string, req mcp.PollRequest) (mcp.PollResult, error)
}

// Batch is the matching events of one poll, delivered as one turn.
type Batch struct {
	Sub       Subscription
	Events    []mcp.Event
	Truncated bool
}

// Deliverer hands a batch to a turn. wait blocks until the woken turn ends
// (nil: nothing to wait for); the subscription does not poll meanwhile.
type Deliverer interface {
	Deliver(ctx context.Context, b Batch) (wait func(), err error)
}

// Watcher runs one polling loop per active subscription of every owner.
type Watcher struct {
	p     Poller
	d     Deliverer
	now   func() time.Time
	root  func(owner string) string
	after func(time.Duration) <-chan time.Time

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu       sync.Mutex
	closed   bool
	stores   map[string]*Store
	loops    map[string]*loop
	onChange func(owner string)
	stopCtx  func() bool
}

type loop struct {
	key    string
	owner  string
	server string
	status Status // guarded by Watcher.mu
	cancel context.CancelFunc
	resume chan struct{}
}

// NewWatcher returns a watcher polling through p and delivering through d;
// root gives the directory of an owner's store.
func NewWatcher(p Poller, d Deliverer, now func() time.Time, root func(owner string) string) *Watcher {
	ctx, cancel := context.WithCancel(context.Background())
	return &Watcher{
		p: p, d: d, now: now, root: root, after: time.After,
		ctx: ctx, cancel: cancel,
		stores: map[string]*Store{},
		loops:  map[string]*loop{},
	}
}

// OnChange registers f, called (outside the watcher's lock, possibly from a
// loop goroutine) after every persisted change of owner's subscriptions. f
// must not block.
func (w *Watcher) OnChange(f func(owner string)) {
	w.mu.Lock()
	w.onChange = f
	w.mu.Unlock()
}

func (w *Watcher) changed(owner string) {
	w.mu.Lock()
	f := w.onChange
	w.mu.Unlock()
	if f != nil {
		f(owner)
	}
}

func loopKey(owner, id string) string { return owner + "\x00" + id }

// storeFor needs w.mu.
func (w *Watcher) storeFor(owner string) *Store {
	st := w.stores[owner]
	if st == nil {
		st = StoreIn(w.root(owner), owner)
		w.stores[owner] = st
	}
	return st
}

// Start resumes the subscriptions of stores (from LoadAll). The loops stop
// when ctx ends or on Close.
func (w *Watcher) Start(ctx context.Context, stores []*Store) {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	if w.stopCtx == nil {
		w.stopCtx = context.AfterFunc(ctx, w.cancel)
	}
	var changedOwners []string
	for _, st := range stores {
		w.stores[st.Owner()] = st
		list, err := st.List()
		if err != nil {
			log.Printf("eventsub: %v", err)
			continue
		}
		for _, s := range list {
			if s.Owner == "" {
				s.Owner = st.Owner()
			} else if s.Owner != st.Owner() {
				log.Printf("eventsub: skipping subscription %s: owner %q in the store of %q", s.ID, s.Owner, st.Owner())
				continue
			}
			if s.Status == StatusExpired || w.expired(s) {
				if err := st.Delete(s.ID); err != nil {
					log.Printf("eventsub: %v", err)
				}
				changedOwners = append(changedOwners, st.Owner())
				continue
			}
			switch s.Status {
			case StatusPaused, StatusUnsupported:
			default:
				if w.loops[loopKey(s.Owner, s.ID)] == nil {
					w.startLoopLocked(s, 0)
				}
			}
		}
	}
	w.mu.Unlock()
	for _, o := range changedOwners {
		w.changed(o)
	}
}

// Add creates a subscription for s.Owner. A nil Cursor first polls "from now"
// to fix the starting position (nothing from that poll is delivered); an
// error of that poll is returned and nothing is stored.
func (w *Watcher) Add(s Subscription) (Subscription, error) {
	if s.Owner == "" || s.Server == "" || s.Event == "" {
		return Subscription{}, errors.New("eventsub: owner, server and event are required")
	}
	if s.Kind != KindChat && s.Kind != KindStanding {
		return Subscription{}, fmt.Errorf("eventsub: unknown kind %q", s.Kind)
	}
	if s.ID == "" {
		s.ID = NewID()
	}
	if s.CreatedAt.IsZero() {
		s.CreatedAt = w.now()
	}
	if s.Kind == KindChat && s.ExpiresAt.IsZero() {
		s.ExpiresAt = s.CreatedAt.Add(chatLifetime)
	}
	s.Status = StatusActive
	s.LastError = ""

	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return Subscription{}, errClosed
	}
	st := w.storeFor(s.Owner)
	w.mu.Unlock()
	list, err := st.List()
	if err != nil {
		return Subscription{}, err
	}
	if len(list) >= MaxPerOwner {
		return Subscription{}, ErrTooMany
	}

	delay := time.Duration(0)
	if s.Cursor == nil {
		res, err := w.p.PollEvents(w.ctx, s.Server, s.Owner, mcp.PollRequest{Name: s.Event, Arguments: s.Arguments})
		if err != nil {
			return Subscription{}, err
		}
		s.Cursor = res.Cursor
		s.SeenIDs = addSeen(s.SeenIDs, res.Events)
		delay = interval(res)
	}

	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return Subscription{}, errClosed
	}
	if w.loops[loopKey(s.Owner, s.ID)] != nil {
		w.mu.Unlock()
		return Subscription{}, fmt.Errorf("eventsub: subscription %s already exists", s.ID)
	}
	if err := st.Put(s); err != nil {
		w.mu.Unlock()
		return Subscription{}, err
	}
	w.startLoopLocked(s, delay)
	w.mu.Unlock()
	w.changed(s.Owner)
	return s, nil
}

// Remove stops and deletes a subscription.
func (w *Watcher) Remove(owner, id string) error {
	w.mu.Lock()
	st := w.storeFor(owner)
	_, ok, err := st.Get(id)
	if err == nil && !ok {
		err = ErrNotFound
	}
	if err == nil {
		w.stopLoopLocked(owner, id)
		err = st.Delete(id)
	}
	w.mu.Unlock()
	if err != nil {
		return err
	}
	w.changed(owner)
	return nil
}

// SetPaused pauses (stops polling) or resumes a subscription. Resuming one in
// needs_sign_in, needs_input or error retries it at once.
func (w *Watcher) SetPaused(owner, id string, paused bool) error {
	w.mu.Lock()
	removed, err := w.setPausedLocked(owner, id, paused)
	w.mu.Unlock()
	if err == nil || removed {
		w.changed(owner)
	}
	return err
}

// setPausedLocked reports whether it removed an expired subscription.
func (w *Watcher) setPausedLocked(owner, id string, paused bool) (removed bool, err error) {
	if w.closed {
		return false, errClosed
	}
	st := w.storeFor(owner)
	s, ok, err := st.Get(id)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, ErrNotFound
	}
	if w.expired(s) {
		w.stopLoopLocked(owner, id)
		if err := st.Delete(id); err != nil {
			return false, err
		}
		return true, ErrNotFound
	}
	if paused {
		w.stopLoopLocked(owner, id)
		s.Status = StatusPaused
		return false, st.Put(s)
	}
	switch s.Status {
	case StatusPaused:
	case StatusNeedsSignIn, StatusNeedsInput, StatusError:
		// Leaving a stuck state by hand: retry now. The stored status stays
		// until that poll answers.
		w.stopLoopLocked(owner, id)
		retry := s
		retry.Status = StatusActive
		w.startLoopLocked(retry, 0)
		return false, nil
	default:
		return false, nil
	}
	s.Status = StatusActive
	s.LastError = ""
	if err := st.Put(s); err != nil {
		return false, err
	}
	w.startLoopLocked(s, 0)
	return false, nil
}

// Edit applies f to a subscription of owner (its ID, Owner and Kind are kept)
// and restarts its loop, if it has one, with the new fields: the running loop
// holds its own copy and would otherwise write the old one back.
func (w *Watcher) Edit(owner, id string, f func(*Subscription)) (Subscription, error) {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return Subscription{}, errClosed
	}
	st := w.storeFor(owner)
	s, ok, err := st.Get(id)
	if err == nil && !ok {
		err = ErrNotFound
	}
	if err != nil {
		w.mu.Unlock()
		return Subscription{}, err
	}
	keepID, keepOwner, keepKind := s.ID, s.Owner, s.Kind
	f(&s)
	s.ID, s.Owner, s.Kind = keepID, keepOwner, keepKind
	if err := st.Put(s); err != nil {
		w.mu.Unlock()
		return Subscription{}, err
	}
	if w.loops[loopKey(owner, id)] != nil {
		w.stopLoopLocked(owner, id)
		w.startLoopLocked(s, 0)
	}
	w.mu.Unlock()
	w.changed(owner)
	return s, nil
}

// RemoveForSession removes owner's chat subscriptions bound to sessionID.
func (w *Watcher) RemoveForSession(owner, sessionID string) {
	for _, s := range w.List(owner) {
		if s.Kind == KindChat && s.SessionID == sessionID {
			if err := w.Remove(owner, s.ID); err != nil && !errors.Is(err, ErrNotFound) {
				log.Printf("eventsub: %v", err)
			}
		}
	}
}

// Resume wakes owner's subscriptions on server waiting for a sign-in or an
// input answer, so they poll again now (they also retry on their own: every
// 15 minutes for a sign-in, every 5 for an input).
func (w *Watcher) Resume(owner, server string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, l := range w.loops {
		if l.owner == owner && l.server == server &&
			(l.status == StatusNeedsSignIn || l.status == StatusNeedsInput) {
			select {
			case l.resume <- struct{}{}:
			default:
			}
		}
	}
}

// List returns owner's subscriptions (nil on a read error, logged).
func (w *Watcher) List(owner string) []Subscription {
	list, err := w.ListErr(owner)
	if err != nil {
		log.Printf("eventsub: %v", err)
	}
	return list
}

// ListErr returns owner's subscriptions and the store's read error.
func (w *Watcher) ListErr(owner string) ([]Subscription, error) {
	w.mu.Lock()
	st := w.storeFor(owner)
	w.mu.Unlock()
	return st.List()
}

// Close stops every loop and waits for them.
func (w *Watcher) Close() {
	w.mu.Lock()
	w.closed = true
	for k, l := range w.loops {
		l.cancel()
		delete(w.loops, k)
	}
	if w.stopCtx != nil {
		w.stopCtx()
	}
	w.mu.Unlock()
	w.cancel()
	w.wg.Wait()
}

// startLoopLocked needs w.mu.
func (w *Watcher) startLoopLocked(s Subscription, delay time.Duration) {
	ctx, cancel := context.WithCancel(w.ctx)
	l := &loop{key: loopKey(s.Owner, s.ID), owner: s.Owner, server: s.Server,
		status: s.Status, cancel: cancel, resume: make(chan struct{}, 1)}
	w.loops[l.key] = l
	w.wg.Add(1)
	go w.run(ctx, l, s, delay)
}

// stopLoopLocked needs w.mu.
func (w *Watcher) stopLoopLocked(owner, id string) {
	k := loopKey(owner, id)
	if l := w.loops[k]; l != nil {
		l.cancel()
		delete(w.loops, k)
	}
}

// persist writes s if l is still the subscription's loop; false means the
// loop was stopped and must return.
func (w *Watcher) persist(l *loop, s Subscription) bool {
	w.mu.Lock()
	if w.loops[l.key] != l {
		w.mu.Unlock()
		return false
	}
	l.status = s.Status
	err := w.storeFor(s.Owner).Put(s)
	w.mu.Unlock()
	if err != nil {
		log.Printf("eventsub: %v", err)
	}
	w.changed(s.Owner)
	return true
}

// finish deletes s and ends its loop.
func (w *Watcher) finish(l *loop, s Subscription) {
	w.mu.Lock()
	if w.loops[l.key] != l {
		w.mu.Unlock()
		return
	}
	delete(w.loops, l.key)
	l.cancel()
	err := w.storeFor(s.Owner).Delete(s.ID)
	w.mu.Unlock()
	if err != nil {
		log.Printf("eventsub: %v", err)
	}
	w.changed(s.Owner)
}

func (w *Watcher) expired(s Subscription) bool {
	return s.Kind == KindChat && !s.ExpiresAt.IsZero() && !w.now().Before(s.ExpiresAt)
}

// sleep waits d, capped by a chat subscription's
// expiry; a Resume ends it early. False when ctx ended.
func (w *Watcher) sleep(ctx context.Context, l *loop, s Subscription, d time.Duration) bool {
	if s.Kind == KindChat && !s.ExpiresAt.IsZero() {
		until := s.ExpiresAt.Sub(w.now())
		if until <= 0 {
			d = 0
		} else if until < d {
			d = until
		}
	}
	var resume <-chan struct{}
	if s.Status == StatusNeedsSignIn || s.Status == StatusNeedsInput {
		resume = l.resume
	} else {
		select { // drop a token left by a Resume that raced a successful poll
		case <-l.resume:
		default:
		}
	}
	if d == 0 {
		return ctx.Err() == nil
	}
	select {
	case <-ctx.Done():
		return false
	case <-w.after(d):
	case <-resume:
	}
	return true
}

func (w *Watcher) run(ctx context.Context, l *loop, s Subscription, delay time.Duration) {
	defer w.wg.Done()
	var backoff time.Duration
	for {
		d := delay
		switch s.Status {
		case StatusNeedsSignIn:
			d = signInRetry
		case StatusNeedsInput:
			d = inputRetry
		}
		if !w.sleep(ctx, l, s, d) {
			return
		}
		if w.expired(s) {
			s.Status = StatusExpired
			if w.persist(l, s) {
				w.finish(l, s)
			}
			return
		}

		res, err := w.p.PollEvents(ctx, s.Server, s.Owner, mcp.PollRequest{Name: s.Event, Arguments: s.Arguments, Cursor: s.Cursor})
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			s.LastError = err.Error()
			switch {
			case errors.Is(err, mcp.ErrEventsUnsupported):
				s.Status = StatusUnsupported
				w.persist(l, s)
				w.mu.Lock()
				if w.loops[l.key] == l {
					delete(w.loops, l.key)
				}
				l.cancel()
				w.mu.Unlock()
				return
			case errors.Is(err, mcp.ErrNeedsSignIn):
				s.Status = StatusNeedsSignIn
			case errors.Is(err, mcp.ErrNeedsInput):
				s.Status = StatusNeedsInput
			default:
				s.Status = StatusError
				backoff = nextBackoff(backoff)
				delay = backoff
			}
			if !w.persist(l, s) {
				return
			}
			continue
		}

		var fresh []mcp.Event
		for _, e := range res.Events {
			if !seen(s.SeenIDs, e.EventID) {
				fresh = append(fresh, e)
			}
		}
		var matching []mcp.Event
		for _, e := range fresh {
			if Matches(e.Data, s.Match) {
				matching = append(matching, e)
			}
		}

		var wait func()
		delivered := false
		missedNote := ""
		if len(matching) == 0 && res.Truncated && s.Kind == KindStanding {
			// Nothing to start a session for; record the gap instead.
			missedNote = fmt.Sprintf("events may have been missed at %s", w.now().Format(time.RFC3339))
		} else if len(matching) > 0 || res.Truncated {
			wait, err = w.d.Deliver(ctx, Batch{Sub: s, Events: matching, Truncated: res.Truncated})
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				s.Status = StatusError
				s.LastError = err.Error()
				backoff = nextBackoff(backoff)
				delay = backoff
				if !w.persist(l, s) {
					return
				}
				continue
			}
			delivered = true
		}
		backoff = 0
		delay = interval(res)

		dirty := delivered || missedNote != "" || s.Status != StatusActive || s.LastError != "" ||
			len(fresh) > 0 || !sameCursor(s.Cursor, res.Cursor)
		if res.Cursor != nil {
			s.Cursor = res.Cursor
		}
		s.SeenIDs = addSeen(s.SeenIDs, fresh)
		s.Status = StatusActive
		s.LastError = missedNote
		if delivered {
			s.LastEventAt = w.now()
			if s.Once {
				w.finish(l, s)
				return
			}
		}
		if dirty && !w.persist(l, s) {
			return
		}
		if wait != nil && !waitCtx(ctx, wait) {
			return
		}
	}
}

// waitCtx runs wait, giving up (false) when ctx ends first.
func waitCtx(ctx context.Context, wait func()) bool {
	done := make(chan struct{})
	go func() {
		wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-ctx.Done():
		return false
	}
}

func interval(res mcp.PollResult) time.Duration {
	if res.HasMore {
		return 0
	}
	if res.NextPollMs <= 0 {
		return defaultInterval
	}
	d := time.Duration(res.NextPollMs) * time.Millisecond
	if d < minInterval {
		d = minInterval
	}
	return d
}

func nextBackoff(b time.Duration) time.Duration {
	if b == 0 {
		return backoffStart
	}
	b *= 2
	if b > backoffMax {
		b = backoffMax
	}
	return b
}

func sameCursor(a, b *string) bool {
	if b == nil {
		return true // a nil answer keeps the current cursor
	}
	return a != nil && *a == *b
}

func seen(ids []string, id string) bool {
	if id == "" {
		return false
	}
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}

func addSeen(ids []string, events []mcp.Event) []string {
	for _, e := range events {
		if e.EventID != "" {
			ids = append(ids, e.EventID)
		}
	}
	if len(ids) > maxSeen {
		ids = append([]string(nil), ids[len(ids)-maxSeen:]...)
	}
	return ids
}
