package eventsub

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/blouargant/omnis/internal/mcp"
)

// ---- fakes -----------------------------------------------------------------

type fakeClock struct {
	mu     sync.Mutex
	t      time.Time
	timers []*fakeTimer
	durs   []time.Duration
}

type fakeTimer struct {
	at    time.Time
	ch    chan time.Time
	fired bool
}

func newClock() *fakeClock {
	return &fakeClock{t: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	ft := &fakeTimer{at: c.t.Add(d), ch: make(chan time.Time, 1)}
	c.timers = append(c.timers, ft)
	c.durs = append(c.durs, d)
	return ft.ch
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
	for _, ft := range c.timers {
		if !ft.fired && !ft.at.After(c.t) {
			ft.fired = true
			ft.ch <- c.t
		}
	}
}

func (c *fakeClock) timerCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.durs)
}

func (c *fakeClock) lastDur() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.durs[len(c.durs)-1]
}

// waitTimers blocks until at least n timers were requested.
func (c *fakeClock) waitTimers(t *testing.T, n int) {
	t.Helper()
	waitFor(t, func() bool { return c.timerCount() >= n })
}

type pollFn func(i int, req mcp.PollRequest) (mcp.PollResult, error)

type fakePoller struct {
	mu    sync.Mutex
	n     int
	fn    pollFn
	calls chan mcp.PollRequest
}

func newPoller(fn pollFn) *fakePoller {
	return &fakePoller{fn: fn, calls: make(chan mcp.PollRequest, 100)}
}

func (p *fakePoller) PollEvents(ctx context.Context, server, owner string, req mcp.PollRequest) (mcp.PollResult, error) {
	p.mu.Lock()
	i := p.n
	p.n++
	fn := p.fn
	p.mu.Unlock()
	res, err := fn(i, req)
	p.calls <- req
	return res, err
}

func (p *fakePoller) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.n
}

// next waits for the next poll and returns its request.
func (p *fakePoller) next(t *testing.T) mcp.PollRequest {
	t.Helper()
	select {
	case r := <-p.calls:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("no poll")
		return mcp.PollRequest{}
	}
}

type deliverFn func(i int, b Batch) (func(), error)

type fakeDeliverer struct {
	mu sync.Mutex
	n  int
	ok []Batch
	fn deliverFn
}

func (d *fakeDeliverer) Deliver(ctx context.Context, b Batch) (func(), error) {
	d.mu.Lock()
	i := d.n
	d.n++
	fn := d.fn
	d.mu.Unlock()
	var wait func()
	var err error
	if fn != nil {
		wait, err = fn(i, b)
	}
	if err == nil {
		d.mu.Lock()
		d.ok = append(d.ok, b)
		d.mu.Unlock()
	}
	return wait, err
}

func (d *fakeDeliverer) calls() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.n
}

func (d *fakeDeliverer) delivered() []Batch {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]Batch(nil), d.ok...)
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met")
		}
		time.Sleep(time.Millisecond)
	}
}

func strp(s string) *string { return &s }

func ev(id, kind, class string) mcp.Event {
	data, _ := json.Marshal(map[string]string{"kind": kind, "id": id, "status_class": class})
	return mcp.Event{EventID: id, Name: "workload.status", Data: data}
}

type rig struct {
	w    *Watcher
	clk  *fakeClock
	p    *fakePoller
	d    *fakeDeliverer
	root string
}

func newRig(t *testing.T, fn pollFn, dfn deliverFn) *rig {
	t.Helper()
	r := &rig{clk: newClock(), p: newPoller(fn), d: &fakeDeliverer{fn: dfn}, root: t.TempDir()}
	r.w = r.newWatcher()
	t.Cleanup(r.w.Close)
	return r
}

func (r *rig) newWatcher() *Watcher {
	w := NewWatcher(r.p, r.d, r.clk.Now, func(string) string { return r.root })
	w.after = r.clk.After
	return w
}

func (r *rig) stored(t *testing.T, id string) (Subscription, bool) {
	t.Helper()
	s, ok, err := StoreIn(r.root, "alice").Get(id)
	if err != nil {
		t.Fatal(err)
	}
	return s, ok
}

func baseSub(kind Kind) Subscription {
	return Subscription{Owner: "alice", Server: "srv", Event: "workload.status", Kind: kind,
		Match: map[string][]string{"kind": {"job_run"}}, SessionID: "s1"}
}

// ---- tests -----------------------------------------------------------------

func TestMatches(t *testing.T) {
	data := json.RawMessage(`{"kind":"job_run","id":"j1","name":"train","status_class":"failed","status":"Failed","reason":"OOM","n":3,"ok":true,"project":{"id":"p1"}}`)
	cases := []struct {
		match map[string][]string
		want  bool
	}{
		{nil, true},
		{map[string][]string{}, true},
		{map[string][]string{"kind": {"job_run"}}, true},
		{map[string][]string{"kind": {"job_run"}, "status_class": {"succeeded", "failed", "interrupted", "cancelled"}}, true},
		{map[string][]string{"kind": {"job_run"}, "status_class": {"succeeded"}}, false},
		{map[string][]string{"kind": {"production"}}, false},
		{map[string][]string{"missing": {"x"}}, false},
		{map[string][]string{"project.id": {"p1"}}, true},
		{map[string][]string{"project.id": {"p2"}}, false},
		{map[string][]string{"n": {"3"}, "ok": {"true"}}, true},
		{map[string][]string{"kind": {}}, false},
	}
	for i, c := range cases {
		if got := Matches(data, c.match); got != c.want {
			t.Errorf("case %d %v: got %v want %v", i, c.match, got, c.want)
		}
	}
	if Matches(json.RawMessage(`[1,2]`), map[string][]string{"kind": {"x"}}) {
		t.Error("non-object data matched")
	}
	if !Matches(json.RawMessage(`not json`), nil) {
		t.Error("empty match must match anything")
	}
}

func TestAddFixesStartingCursor(t *testing.T) {
	r := newRig(t, func(i int, req mcp.PollRequest) (mcp.PollResult, error) {
		if i == 0 {
			return mcp.PollResult{Events: []mcp.Event{ev("e0", "job_run", "failed")}, Cursor: strp("c0")}, nil
		}
		return mcp.PollResult{Cursor: req.Cursor}, nil
	}, nil)
	got, err := r.w.Add(baseSub(KindChat))
	if err != nil {
		t.Fatal(err)
	}
	first := r.p.next(t)
	if first.Cursor != nil || first.Name != "workload.status" {
		t.Fatalf("first poll %+v", first)
	}
	if got.ID == "" || got.Cursor == nil || *got.Cursor != "c0" || got.Status != StatusActive {
		t.Fatalf("returned %+v", got)
	}
	st, ok := r.stored(t, got.ID)
	if !ok || st.Cursor == nil || *st.Cursor != "c0" {
		t.Fatalf("stored %+v %v", st, ok)
	}
	// The loop waits an interval, then polls from c0.
	r.clk.waitTimers(t, 1)
	r.clk.Advance(5 * time.Second)
	if req := r.p.next(t); req.Cursor == nil || *req.Cursor != "c0" {
		t.Fatalf("second poll %+v", req)
	}
	if r.d.calls() != 0 {
		t.Fatalf("delivered %d batches from the starting poll", r.d.calls())
	}
}

func TestCursorAdvancesOnlyAfterDelivery(t *testing.T) {
	r := newRig(t, func(i int, req mcp.PollRequest) (mcp.PollResult, error) {
		return mcp.PollResult{Events: []mcp.Event{ev("e1", "job_run", "failed"), ev("x1", "workspace", "ready")}, Cursor: strp("c1")}, nil
	}, func(i int, b Batch) (func(), error) {
		if i == 0 {
			return nil, errors.New("queue full")
		}
		return nil, nil
	})
	s := baseSub(KindStanding)
	s.Cursor = strp("c0")
	sub, err := r.w.Add(s)
	if err != nil {
		t.Fatal(err)
	}
	if req := r.p.next(t); *req.Cursor != "c0" {
		t.Fatalf("poll 1 cursor %v", *req.Cursor)
	}
	waitFor(t, func() bool { st, _ := r.stored(t, sub.ID); return st.Status == StatusError })
	st, _ := r.stored(t, sub.ID)
	if *st.Cursor != "c0" || st.LastError == "" || len(st.SeenIDs) != 0 {
		t.Fatalf("after failed delivery %+v", st)
	}
	r.clk.waitTimers(t, 1)
	if d := r.clk.lastDur(); d != 5*time.Second {
		t.Fatalf("backoff %v", d)
	}
	r.clk.Advance(5 * time.Second)
	if req := r.p.next(t); *req.Cursor != "c0" {
		t.Fatalf("retry cursor %v", *req.Cursor)
	}
	waitFor(t, func() bool { return len(r.d.delivered()) == 1 })
	b := r.d.delivered()[0]
	if len(b.Events) != 1 || b.Events[0].EventID != "e1" {
		t.Fatalf("batch %+v", b)
	}
	waitFor(t, func() bool { st, _ := r.stored(t, sub.ID); return st.Cursor != nil && *st.Cursor == "c1" })
	st, _ = r.stored(t, sub.ID)
	if st.Status != StatusActive || st.LastError != "" || len(st.SeenIDs) != 2 || st.LastEventAt.IsZero() {
		t.Fatalf("after delivery %+v", st)
	}

	// Restart from the store: the server re-sends e1 (no ack yet); nothing is
	// delivered twice.
	r.w.Close()
	w2 := r.newWatcher()
	defer w2.Close()
	stores, err := LoadAll(r.root, false, "alice", seg)
	if err != nil || len(stores) != 1 {
		t.Fatalf("LoadAll %v %v", stores, err)
	}
	before := r.p.count()
	w2.Start(context.Background(), stores)
	waitFor(t, func() bool { return r.p.count() > before })
	time.Sleep(20 * time.Millisecond)
	if n := len(r.d.delivered()); n != 1 {
		t.Fatalf("delivered %d times", n)
	}
}

func TestNoPollWhileTurnRunning(t *testing.T) {
	release := make(chan struct{})
	r := newRig(t, func(i int, req mcp.PollRequest) (mcp.PollResult, error) {
		switch i {
		case 0:
			return mcp.PollResult{Events: []mcp.Event{ev("e1", "job_run", "failed")}, Cursor: strp("c1"), NextPollMs: 1000}, nil
		case 1:
			return mcp.PollResult{Events: []mcp.Event{ev("e2", "job_run", "failed"), ev("e3", "job_run", "succeeded")}, Cursor: strp("c2")}, nil
		}
		return mcp.PollResult{Cursor: req.Cursor}, nil
	}, func(i int, b Batch) (func(), error) {
		if i == 0 {
			return func() { <-release }, nil
		}
		return nil, nil
	})
	s := baseSub(KindChat)
	s.Cursor = strp("c0")
	s.Once = false
	if _, err := r.w.Add(s); err != nil {
		t.Fatal(err)
	}
	r.p.next(t)
	waitFor(t, func() bool { return r.d.calls() == 1 })
	timers := r.clk.timerCount()
	r.clk.Advance(time.Hour)
	time.Sleep(30 * time.Millisecond)
	if r.p.count() != 1 || r.clk.timerCount() != timers {
		t.Fatalf("polled (%d) or slept while the turn was running", r.p.count())
	}
	close(release)
	r.clk.waitTimers(t, timers+1)
	r.clk.Advance(time.Second)
	r.p.next(t)
	waitFor(t, func() bool { return len(r.d.delivered()) == 2 })
	if b := r.d.delivered()[1]; len(b.Events) != 2 {
		t.Fatalf("second batch %+v", b)
	}
}

func TestOnceRemovesAfterFirstDelivery(t *testing.T) {
	r := newRig(t, func(i int, req mcp.PollRequest) (mcp.PollResult, error) {
		return mcp.PollResult{Events: []mcp.Event{ev("e1", "job_run", "failed")}, Cursor: strp("c1")}, nil
	}, nil)
	s := baseSub(KindChat)
	s.Cursor = strp("c0")
	s.Once = true
	sub, err := r.w.Add(s)
	if err != nil {
		t.Fatal(err)
	}
	r.p.next(t)
	waitFor(t, func() bool { _, ok := r.stored(t, sub.ID); return !ok })
	if len(r.d.delivered()) != 1 || len(r.w.List("alice")) != 0 {
		t.Fatal("once subscription not removed after delivery")
	}
	r.clk.Advance(time.Hour)
	time.Sleep(20 * time.Millisecond)
	if r.p.count() != 1 {
		t.Fatalf("polled after removal: %d", r.p.count())
	}
}

func TestChatExpiresAfterSevenDays(t *testing.T) {
	r := newRig(t, func(i int, req mcp.PollRequest) (mcp.PollResult, error) {
		return mcp.PollResult{Cursor: strp("c0")}, nil
	}, nil)
	sub, err := r.w.Add(baseSub(KindChat))
	if err != nil {
		t.Fatal(err)
	}
	if want := r.clk.Now().Add(7 * 24 * time.Hour); !sub.ExpiresAt.Equal(want) || !sub.CreatedAt.Equal(r.clk.Now()) {
		t.Fatalf("expires %v created %v", sub.ExpiresAt, sub.CreatedAt)
	}
	r.p.next(t)
	r.clk.waitTimers(t, 1)
	polls := r.p.count()
	r.clk.Advance(7*24*time.Hour + time.Second)
	waitFor(t, func() bool { _, ok := r.stored(t, sub.ID); return !ok })
	if r.p.count() != polls {
		t.Fatal("polled an expired subscription")
	}
	if r.d.calls() != 0 {
		t.Fatal("delivered")
	}
}

func TestChatExpiryWhileParked(t *testing.T) {
	r := newRig(t, func(i int, req mcp.PollRequest) (mcp.PollResult, error) {
		if i == 0 {
			return mcp.PollResult{Cursor: strp("c0")}, nil
		}
		return mcp.PollResult{}, mcp.ErrNeedsSignIn
	}, nil)
	sub, err := r.w.Add(baseSub(KindChat))
	if err != nil {
		t.Fatal(err)
	}
	r.clk.waitTimers(t, 1)
	r.clk.Advance(5 * time.Second)
	r.p.next(t)
	r.p.next(t)
	waitFor(t, func() bool { st, _ := r.stored(t, sub.ID); return st.Status == StatusNeedsSignIn })
	r.clk.waitTimers(t, 2)
	r.clk.Advance(8 * 24 * time.Hour)
	waitFor(t, func() bool { _, ok := r.stored(t, sub.ID); return !ok })
}

func TestStatusTransitions(t *testing.T) {
	t.Run("needs_sign_in", func(t *testing.T) {
		var mu sync.Mutex
		fail := true
		r := newRig(t, func(i int, req mcp.PollRequest) (mcp.PollResult, error) {
			mu.Lock()
			defer mu.Unlock()
			if fail {
				return mcp.PollResult{}, mcp.ErrNeedsSignIn
			}
			return mcp.PollResult{Cursor: strp("c1")}, nil
		}, nil)
		s := baseSub(KindStanding)
		s.Cursor = strp("c0")
		sub, _ := r.w.Add(s)
		r.p.next(t)
		waitFor(t, func() bool { st, _ := r.stored(t, sub.ID); return st.Status == StatusNeedsSignIn })
		r.clk.waitTimers(t, 1)
		r.clk.Advance(10 * time.Minute) // below the 15-minute fallback
		time.Sleep(20 * time.Millisecond)
		if r.p.count() != 1 {
			t.Fatal("polled while parked for sign-in")
		}
		mu.Lock()
		fail = false
		mu.Unlock()
		r.w.Resume("alice", "other")
		time.Sleep(20 * time.Millisecond)
		if r.p.count() != 1 {
			t.Fatal("resumed by another server")
		}
		r.w.Resume("alice", "srv")
		r.p.next(t)
		waitFor(t, func() bool { st, _ := r.stored(t, sub.ID); return st.Status == StatusActive })
	})
	t.Run("needs_input", func(t *testing.T) {
		r := newRig(t, func(i int, req mcp.PollRequest) (mcp.PollResult, error) {
			if i < 2 {
				return mcp.PollResult{}, mcp.ErrNeedsInput
			}
			return mcp.PollResult{Cursor: strp("c1")}, nil
		}, nil)
		s := baseSub(KindStanding)
		s.Cursor = strp("c0")
		sub, _ := r.w.Add(s)
		r.p.next(t)
		waitFor(t, func() bool { st, _ := r.stored(t, sub.ID); return st.Status == StatusNeedsInput })
		r.clk.waitTimers(t, 1)
		if d := r.clk.lastDur(); d != 5*time.Minute {
			t.Fatalf("needs_input retry %v", d)
		}
		r.clk.Advance(5 * time.Minute)
		r.p.next(t)
		r.clk.waitTimers(t, 2)
		r.w.Resume("alice", "srv")
		r.p.next(t)
		waitFor(t, func() bool { st, _ := r.stored(t, sub.ID); return st.Status == StatusActive })
	})
	t.Run("unsupported", func(t *testing.T) {
		r := newRig(t, func(i int, req mcp.PollRequest) (mcp.PollResult, error) {
			return mcp.PollResult{}, mcp.ErrEventsUnsupported
		}, nil)
		s := baseSub(KindStanding)
		s.Cursor = strp("c0")
		sub, _ := r.w.Add(s)
		r.p.next(t)
		waitFor(t, func() bool { st, _ := r.stored(t, sub.ID); return st.Status == StatusUnsupported })
		r.w.Resume("alice", "srv")
		r.clk.Advance(time.Hour)
		time.Sleep(20 * time.Millisecond)
		if r.p.count() != 1 || r.clk.timerCount() != 0 {
			t.Fatal("unsupported subscription kept polling")
		}
	})
	t.Run("error_backoff", func(t *testing.T) {
		r := newRig(t, func(i int, req mcp.PollRequest) (mcp.PollResult, error) {
			return mcp.PollResult{}, errors.New("boom")
		}, nil)
		s := baseSub(KindStanding)
		s.Cursor = strp("c0")
		sub, _ := r.w.Add(s)
		r.p.next(t)
		waitFor(t, func() bool { st, _ := r.stored(t, sub.ID); return st.Status == StatusError })
		if st, _ := r.stored(t, sub.ID); st.LastError == "" {
			t.Fatal("no last error")
		}
		want := []time.Duration{5, 10, 20, 40, 80, 160, 300, 300}
		for i, w := range want {
			r.clk.waitTimers(t, i+1)
			if d := r.clk.lastDur(); d != w*time.Second {
				t.Fatalf("backoff %d: %v, want %v", i, d, w*time.Second)
			}
			r.clk.Advance(w * time.Second)
			r.p.next(t)
		}
	})
}

func TestPollIntervalFollowsServer(t *testing.T) {
	r := newRig(t, func(i int, req mcp.PollRequest) (mcp.PollResult, error) {
		switch i {
		case 0:
			return mcp.PollResult{Cursor: strp("c1"), NextPollMs: 30000}, nil
		case 1:
			return mcp.PollResult{Cursor: strp("c2"), NextPollMs: 200}, nil
		case 2:
			return mcp.PollResult{Cursor: strp("c3")}, nil
		case 3:
			return mcp.PollResult{Cursor: strp("c4"), HasMore: true, NextPollMs: 30000}, nil
		}
		return mcp.PollResult{Cursor: req.Cursor}, nil
	}, nil)
	s := baseSub(KindStanding)
	s.Cursor = strp("c0")
	if _, err := r.w.Add(s); err != nil {
		t.Fatal(err)
	}
	r.p.next(t)
	for i, want := range []time.Duration{30 * time.Second, time.Second, 5 * time.Second} {
		r.clk.waitTimers(t, i+1)
		if d := r.clk.lastDur(); d != want {
			t.Fatalf("interval %d: %v want %v", i, d, want)
		}
		r.clk.Advance(want)
		r.p.next(t)
	}
	// Poll 3 said hasMore: poll 4 follows without any clock advance, and the
	// only timer after it is poll 4's own default interval.
	r.p.next(t)
	r.clk.waitTimers(t, 4)
	time.Sleep(10 * time.Millisecond)
	if n, d := r.clk.timerCount(), r.clk.lastDur(); n != 4 || d != 5*time.Second {
		t.Fatalf("hasMore slept (%d timers, last %v)", n, d)
	}
}

func TestRemoveAndPause(t *testing.T) {
	r := newRig(t, func(i int, req mcp.PollRequest) (mcp.PollResult, error) {
		return mcp.PollResult{Cursor: strp("c1")}, nil
	}, nil)
	var mu sync.Mutex
	changes := 0
	r.w.OnChange(func(owner string) {
		mu.Lock()
		changes++
		mu.Unlock()
	})
	s := baseSub(KindChat)
	s.Cursor = strp("c0")
	a, _ := r.w.Add(s)
	b, _ := r.w.Add(s)
	s.SessionID = "s2"
	c, _ := r.w.Add(s)
	if len(r.w.List("alice")) != 3 {
		t.Fatal("list")
	}
	if err := r.w.SetPaused("alice", a.ID, true); err != nil {
		t.Fatal(err)
	}
	if st, _ := r.stored(t, a.ID); st.Status != StatusPaused {
		t.Fatalf("paused status %s", st.Status)
	}
	if err := r.w.SetPaused("alice", a.ID, false); err != nil {
		t.Fatal(err)
	}
	if st, _ := r.stored(t, a.ID); st.Status != StatusActive {
		t.Fatalf("unpaused status %s", st.Status)
	}
	r.w.RemoveForSession("alice", "s1")
	if l := r.w.List("alice"); len(l) != 1 || l[0].ID != c.ID {
		t.Fatalf("after RemoveForSession %+v", l)
	}
	if _, ok := r.stored(t, b.ID); ok {
		t.Fatal("b still stored")
	}
	if err := r.w.Remove("alice", c.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.w.Remove("alice", c.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second remove %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if changes < 6 {
		t.Fatalf("OnChange fired %d times", changes)
	}
}

func TestAddLimitAndErrors(t *testing.T) {
	r := newRig(t, func(i int, req mcp.PollRequest) (mcp.PollResult, error) {
		if req.Cursor == nil {
			return mcp.PollResult{}, mcp.ErrNeedsSignIn
		}
		return mcp.PollResult{Cursor: req.Cursor}, nil
	}, nil)
	if _, err := r.w.Add(baseSub(KindChat)); !errors.Is(err, mcp.ErrNeedsSignIn) {
		t.Fatalf("add with failing first poll: %v", err)
	}
	if len(r.w.List("alice")) != 0 {
		t.Fatal("stored despite failing first poll")
	}
	s := baseSub(KindStanding)
	s.Cursor = strp("c0")
	for i := 0; i < MaxPerOwner; i++ {
		if _, err := r.w.Add(s); err != nil {
			t.Fatal(i, err)
		}
	}
	if _, err := r.w.Add(s); !errors.Is(err, ErrTooMany) {
		t.Fatalf("over limit: %v", err)
	}
}

func TestEmptyTruncatedBatchChatOnly(t *testing.T) {
	poll := func(i int, req mcp.PollRequest) (mcp.PollResult, error) {
		if i == 0 {
			return mcp.PollResult{Events: []mcp.Event{ev("x1", "workspace", "ready")}, Cursor: strp("c1"), Truncated: true}, nil
		}
		return mcp.PollResult{Cursor: req.Cursor}, nil
	}
	t.Run("chat", func(t *testing.T) {
		r := newRig(t, poll, nil)
		s := baseSub(KindChat)
		s.Cursor = strp("c0")
		if _, err := r.w.Add(s); err != nil {
			t.Fatal(err)
		}
		r.p.next(t)
		waitFor(t, func() bool { return len(r.d.delivered()) == 1 })
		if b := r.d.delivered()[0]; !b.Truncated || len(b.Events) != 0 {
			t.Fatalf("batch %+v", b)
		}
	})
	t.Run("standing", func(t *testing.T) {
		r := newRig(t, poll, nil)
		s := baseSub(KindStanding)
		s.Cursor = strp("c0")
		sub, err := r.w.Add(s)
		if err != nil {
			t.Fatal(err)
		}
		r.p.next(t)
		waitFor(t, func() bool { st, _ := r.stored(t, sub.ID); return st.Cursor != nil && *st.Cursor == "c1" })
		st, _ := r.stored(t, sub.ID)
		want := "events may have been missed at " + r.clk.Now().Format(time.RFC3339)
		if st.LastError != want || st.Status != StatusActive {
			t.Fatalf("stored %q %s, want %q", st.LastError, st.Status, want)
		}
		if r.d.calls() != 0 {
			t.Fatal("empty truncated batch delivered for a standing subscription")
		}
	})
	t.Run("standing_nonempty", func(t *testing.T) {
		r := newRig(t, func(i int, req mcp.PollRequest) (mcp.PollResult, error) {
			if i == 0 {
				return mcp.PollResult{Events: []mcp.Event{ev("e1", "job_run", "failed")}, Cursor: strp("c1"), Truncated: true}, nil
			}
			return mcp.PollResult{Cursor: req.Cursor}, nil
		}, nil)
		s := baseSub(KindStanding)
		s.Cursor = strp("c0")
		if _, err := r.w.Add(s); err != nil {
			t.Fatal(err)
		}
		r.p.next(t)
		waitFor(t, func() bool { return len(r.d.delivered()) == 1 })
		if b := r.d.delivered()[0]; !b.Truncated || len(b.Events) != 1 {
			t.Fatalf("batch %+v", b)
		}
	})
}

func TestStartIgnoresForeignOwner(t *testing.T) {
	r := newRig(t, func(i int, req mcp.PollRequest) (mcp.PollResult, error) {
		return mcp.PollResult{Cursor: req.Cursor}, nil
	}, nil)
	st := StoreIn(r.root, "alice")
	// Forge a record naming bob inside alice's file.
	raw, _ := json.Marshal(fileData{Owner: "alice", Subscriptions: []Subscription{
		{ID: "b1", Owner: "bob", Server: "srv", Event: "ev", Kind: KindStanding, Cursor: strp("c0"), Status: StatusActive},
		{ID: "a1", Server: "srv", Event: "ev", Kind: KindStanding, Cursor: strp("c0"), Status: StatusActive},
	}})
	if err := os.WriteFile(filepath.Join(r.root, fileName), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	owners := map[string]bool{}
	pw := &ownerPoller{fakePoller: r.p, seen: func(o string) { mu.Lock(); owners[o] = true; mu.Unlock() }}
	w := NewWatcher(pw, r.d, r.clk.Now, func(string) string { return r.root })
	w.after = r.clk.After
	defer w.Close()
	w.Start(context.Background(), []*Store{st})
	r.p.next(t)
	time.Sleep(20 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if r.p.count() != 1 || owners["bob"] || !owners["alice"] {
		t.Fatalf("polls %d owners %v", r.p.count(), owners)
	}
}

type ownerPoller struct {
	*fakePoller
	seen func(owner string)
}

func (p *ownerPoller) PollEvents(ctx context.Context, server, owner string, req mcp.PollRequest) (mcp.PollResult, error) {
	p.seen(owner)
	return p.fakePoller.PollEvents(ctx, server, owner, req)
}

func TestExpiredChatRemovedWhateverStatus(t *testing.T) {
	r := newRig(t, func(i int, req mcp.PollRequest) (mcp.PollResult, error) {
		return mcp.PollResult{Cursor: req.Cursor}, nil
	}, nil)
	st := StoreIn(r.root, "alice")
	past := r.clk.Now().Add(-time.Hour)
	for _, x := range []struct {
		id     string
		status Status
	}{{"p", StatusPaused}, {"u", StatusUnsupported}, {"a", StatusActive}} {
		s := baseSub(KindChat)
		s.ID, s.Status, s.Cursor, s.ExpiresAt = x.id, x.status, strp("c0"), past
		if err := st.Put(s); err != nil {
			t.Fatal(err)
		}
	}
	r.w.Start(context.Background(), []*Store{st})
	waitFor(t, func() bool { l, _ := st.List(); return len(l) == 0 })
	if r.p.count() != 0 {
		t.Fatal("polled an expired subscription")
	}

	// SetPaused on an expired subscription removes it.
	s := baseSub(KindChat)
	s.Cursor = strp("c0")
	sub, err := r.w.Add(s)
	if err != nil {
		t.Fatal(err)
	}
	r.p.next(t)
	if err := r.w.SetPaused("alice", sub.ID, true); err != nil {
		t.Fatal(err)
	}
	r.clk.Advance(8 * 24 * time.Hour)
	if err := r.w.SetPaused("alice", sub.ID, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unpause expired: %v", err)
	}
	if _, ok := r.stored(t, sub.ID); ok {
		t.Fatal("expired subscription kept by SetPaused")
	}
}

func TestStaleResumeDoesNotShortenInterval(t *testing.T) {
	gate := make(chan struct{})
	r := newRig(t, func(i int, req mcp.PollRequest) (mcp.PollResult, error) {
		switch i {
		case 0:
			return mcp.PollResult{}, mcp.ErrNeedsInput
		case 1:
			<-gate
			return mcp.PollResult{Cursor: strp("c1"), NextPollMs: 30000}, nil
		}
		return mcp.PollResult{Cursor: req.Cursor}, nil
	}, nil)
	s := baseSub(KindStanding)
	s.Cursor = strp("c0")
	sub, _ := r.w.Add(s)
	r.p.next(t)
	waitFor(t, func() bool { st, _ := r.stored(t, sub.ID); return st.Status == StatusNeedsInput })
	r.clk.waitTimers(t, 1)
	r.clk.Advance(5 * time.Minute)
	waitFor(t, func() bool { return r.p.count() == 2 }) // poll 1 in flight
	r.w.Resume("alice", "srv")                          // token buffered during the poll
	close(gate)
	r.p.next(t)
	r.clk.waitTimers(t, 2)
	time.Sleep(20 * time.Millisecond)
	if r.p.count() != 2 {
		t.Fatalf("stale resume token shortened the interval (%d polls)", r.p.count())
	}
}

func TestDeliveredBatchPersistsLastEventAtWithSameCursor(t *testing.T) {
	r := newRig(t, func(i int, req mcp.PollRequest) (mcp.PollResult, error) {
		if i == 0 {
			return mcp.PollResult{Cursor: strp("c0"), Truncated: true}, nil
		}
		return mcp.PollResult{Cursor: req.Cursor}, nil
	}, nil)
	s := baseSub(KindChat)
	s.Once = false
	s.Cursor = strp("c0")
	sub, _ := r.w.Add(s)
	r.p.next(t)
	waitFor(t, func() bool { return len(r.d.delivered()) == 1 })
	waitFor(t, func() bool { st, _ := r.stored(t, sub.ID); return !st.LastEventAt.IsZero() })
}

// Edit changes a subscription's fields and restarts its loop with them, so a
// later persist of the loop never writes the old copy back.
func TestEditRestartsLoopWithNewFields(t *testing.T) {
	r := newRig(t, func(i int, req mcp.PollRequest) (mcp.PollResult, error) {
		if i == 0 {
			return mcp.PollResult{Cursor: strp("c1")}, nil
		}
		return mcp.PollResult{Cursor: strp("c2"), Events: []mcp.Event{ev("e1", "job_run", "done")}}, nil
	}, nil)
	s := baseSub(KindStanding)
	s.Cursor = strp("c0")
	s.Instructions = "old"
	added, err := r.w.Add(s)
	if err != nil {
		t.Fatal(err)
	}
	r.p.next(t) // first loop poll (no events)
	r.clk.waitTimers(t, 1)
	got, err := r.w.Edit("alice", added.ID, func(x *Subscription) { x.Instructions = "new" })
	if err != nil || got.Instructions != "new" {
		t.Fatalf("Edit = %+v, %v", got, err)
	}
	r.p.next(t) // the restarted loop polls at once
	waitFor(t, func() bool { return len(r.d.delivered()) == 1 })
	if b := r.d.delivered()[0]; b.Sub.Instructions != "new" {
		t.Fatalf("delivered with %q", b.Sub.Instructions)
	}
	waitFor(t, func() bool { st, _ := r.stored(t, added.ID); return st.Cursor != nil && *st.Cursor == "c2" })
	if st, _ := r.stored(t, added.ID); st.Instructions != "new" {
		t.Fatalf("stored instructions %q", st.Instructions)
	}
	if _, err := r.w.Edit("alice", "nope", func(*Subscription) {}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown id: %v", err)
	}
}

// needs_sign_in also re-polls on a fallback timer, in case no sign-in callback
// ever reaches Resume (another owner key, a restart, an access right granted
// out of band).
func TestNeedsSignInFallbackRepoll(t *testing.T) {
	var mu sync.Mutex
	fail := true
	r := newRig(t, func(i int, req mcp.PollRequest) (mcp.PollResult, error) {
		mu.Lock()
		defer mu.Unlock()
		if fail {
			return mcp.PollResult{}, mcp.ErrNeedsSignIn
		}
		return mcp.PollResult{Cursor: strp("c1")}, nil
	}, nil)
	s := baseSub(KindStanding)
	s.Cursor = strp("c0")
	sub, _ := r.w.Add(s)
	r.p.next(t)
	waitFor(t, func() bool { st, _ := r.stored(t, sub.ID); return st.Status == StatusNeedsSignIn })
	r.clk.waitTimers(t, 1)
	if d := r.clk.lastDur(); d != 15*time.Minute {
		t.Fatalf("needs_sign_in fallback %v, want 15m", d)
	}
	mu.Lock()
	fail = false
	mu.Unlock()
	r.clk.Advance(15 * time.Minute)
	r.p.next(t)
	waitFor(t, func() bool { st, _ := r.stored(t, sub.ID); return st.Status == StatusActive })
}

// Unpausing a subscription stuck in needs_sign_in, needs_input or error
// retries it at once, without waiting for its timer.
func TestUnpauseRetriesStuckSubscription(t *testing.T) {
	for _, c := range []struct {
		name   string
		err    error
		status Status
	}{
		{"needs_sign_in", mcp.ErrNeedsSignIn, StatusNeedsSignIn},
		{"needs_input", mcp.ErrNeedsInput, StatusNeedsInput},
		{"error", errors.New("boom"), StatusError},
	} {
		t.Run(c.name, func(t *testing.T) {
			var mu sync.Mutex
			fail := true
			r := newRig(t, func(i int, req mcp.PollRequest) (mcp.PollResult, error) {
				mu.Lock()
				defer mu.Unlock()
				if fail {
					return mcp.PollResult{}, c.err
				}
				return mcp.PollResult{Cursor: strp("c1"), NextPollMs: 60000}, nil
			}, nil)
			s := baseSub(KindStanding)
			s.Cursor = strp("c0")
			sub, _ := r.w.Add(s)
			r.p.next(t)
			waitFor(t, func() bool { st, _ := r.stored(t, sub.ID); return st.Status == c.status })
			mu.Lock()
			fail = false
			mu.Unlock()
			if err := r.w.SetPaused("alice", sub.ID, false); err != nil {
				t.Fatal(err)
			}
			r.p.next(t) // no clock advance
			waitFor(t, func() bool { st, _ := r.stored(t, sub.ID); return st.Status == StatusActive })
			if r.p.count() != 2 {
				t.Fatalf("polls %d", r.p.count())
			}
		})
	}
}
