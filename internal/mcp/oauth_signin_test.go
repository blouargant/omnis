package mcp

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blouargant/omnis/internal/askuser"
	"github.com/modelcontextprotocol/go-sdk/auth"
)

func authURLWithState(state string) string {
	return "https://idp.example/authorize?client_id=c&state=" + url.QueryEscape(state)
}

func newTestSignIns() (*SignIns, *askuser.Registry) {
	reg := askuser.NewRegistry()
	s := NewSignIns(reg)
	s.SetStartPath(func(id string) string { return "/base/api/mcp/oauth/start?id=" + id })
	return s, reg
}

func waitQuestions(t *testing.T, reg *askuser.Registry, session string, n int) []askuser.Question {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if qs := reg.Pending(session); len(qs) == n {
			return qs
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("want %d questions on %s, got %d", n, session, len(reg.Pending(session)))
	return nil
}

type fetchOut struct {
	res *auth.AuthorizationResult
	err error
}

func runFetch(ctx context.Context, f auth.AuthorizationCodeFetcher, state string) chan fetchOut {
	ch := make(chan fetchOut, 1)
	go func() {
		r, err := f(ctx, &auth.AuthorizationArgs{URL: authURLWithState(state)})
		ch <- fetchOut{r, err}
	}()
	return ch
}

func idFromLink(t *testing.T, link string) string {
	t.Helper()
	u, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	id := u.Query().Get("id")
	if id == "" {
		t.Fatalf("no id in %q", link)
	}
	return id
}

func TestFetcherRefusesOutsideToolCall(t *testing.T) {
	s, reg := newTestSignIns()
	_, err := s.Fetcher("alice", "github", "s1", "")(context.Background(), &auth.AuthorizationArgs{URL: authURLWithState("st")})
	if !errors.Is(err, ErrSignInOutsideToolCall) {
		t.Fatalf("err = %v, want ErrSignInOutsideToolCall", err)
	}
	if n := len(reg.Pending("s1")); n != 0 {
		t.Fatalf("%d questions registered", n)
	}
	if err := checkSignIn(context.Background(), ""); !errors.Is(err, ErrSignInOutsideToolCall) {
		t.Fatalf("checkSignIn = %v", err)
	}
	if err := checkSignIn(inToolCall(context.Background()), ""); err != nil {
		t.Fatalf("checkSignIn in tool call = %v", err)
	}
}

func TestFetcherNonInteractive(t *testing.T) {
	t.Setenv("OMNIS_NON_INTERACTIVE", "1")
	s, reg := newTestSignIns()
	ctx := inToolCall(context.Background())
	_, err := s.Fetcher("alice", "github", "s1", "")(ctx, &auth.AuthorizationArgs{URL: authURLWithState("st")})
	if !errors.Is(err, ErrNonInteractive) {
		t.Fatalf("err = %v, want ErrNonInteractive", err)
	}
	if got, want := err.Error(), "Sign in to github first (omnis cannot ask anyone in this run)"; got != want {
		t.Fatalf("message = %q, want %q", got, want)
	}
	if n := len(reg.Pending("s1")); n != 0 {
		t.Fatalf("%d questions registered", n)
	}
	if err := checkSignIn(ctx, ""); !errors.Is(err, ErrNonInteractive) {
		t.Fatalf("checkSignIn = %v", err)
	}
}

func TestSignInHappyPath(t *testing.T) {
	s, reg := newTestSignIns()
	ctx := inToolCall(context.Background())
	out := runFetch(ctx, s.Fetcher("alice", "github", "s1", "GitHub tools"), "st-1")

	q := waitQuestions(t, reg, "s1", 1)[0]
	if q.Kind != askuser.KindOAuth || q.Prompt != "Sign in to github" {
		t.Fatalf("question = %+v", q)
	}
	if q.Item == nil || q.Item.Kind != "mcp" || q.Item.Name != "github" {
		t.Fatalf("item = %+v", q.Item)
	}
	if !strings.HasPrefix(q.Link, "/base/api/mcp/oauth/start?id=") {
		t.Fatalf("link = %q", q.Link)
	}
	if q.Durable {
		t.Fatal("sign-in questions must not be durable")
	}
	id := idFromLink(t, q.Link)
	authURL, err := s.Start(id, "alice")
	if err != nil || authURL != authURLWithState("st-1") {
		t.Fatalf("Start = %q, %v", authURL, err)
	}
	server, err := s.Complete("st-1", "c", "iss", "alice")
	if err != nil || server != "github" {
		t.Fatalf("Complete = %q, %v", server, err)
	}
	got := <-out
	if got.err != nil {
		t.Fatal(got.err)
	}
	if *got.res != (auth.AuthorizationResult{Code: "c", State: "st-1", Iss: "iss"}) {
		t.Fatalf("result = %+v", got.res)
	}
	waitQuestions(t, reg, "s1", 0)
}

func TestStartWrongOwnerAndSingleUse(t *testing.T) {
	s, reg := newTestSignIns()
	ctx, cancel := context.WithCancel(inToolCall(context.Background()))
	defer cancel()
	runFetch(ctx, s.Fetcher("alice", "github", "s1", ""), "st")
	id := idFromLink(t, waitQuestions(t, reg, "s1", 1)[0].Link)
	if _, err := s.Start(id, "bob"); !errors.Is(err, ErrWrongOwner) {
		t.Fatalf("wrong owner: %v", err)
	}
	if _, err := s.Start(id, "alice"); err != nil {
		t.Fatalf("owner start after a wrong-owner attempt: %v", err)
	}
	if _, err := s.Start(id, "alice"); err == nil {
		t.Fatal("second Start of the same id must fail")
	}
	if _, err := s.Start("nope", "alice"); err == nil {
		t.Fatal("unknown id must fail")
	}
}

func TestCompleteWrongOwner(t *testing.T) {
	s, reg := newTestSignIns()
	ctx, cancel := context.WithCancel(inToolCall(context.Background()))
	defer cancel()
	out := runFetch(ctx, s.Fetcher("alice", "github", "s1", ""), "st")
	waitQuestions(t, reg, "s1", 1)
	if _, err := s.Complete("st", "c", "", "bob"); !errors.Is(err, ErrWrongOwner) {
		t.Fatalf("err = %v", err)
	}
	select {
	case o := <-out:
		t.Fatalf("fetcher returned on a wrong-owner callback: %+v", o)
	case <-time.After(50 * time.Millisecond):
	}
	if _, err := s.Complete("st", "c", "", "alice"); err != nil {
		t.Fatalf("owner complete: %v", err)
	}
	if o := <-out; o.err != nil || o.res.Code != "c" {
		t.Fatalf("got %+v", o)
	}
}

func TestCompleteStateSingleUse(t *testing.T) {
	s, reg := newTestSignIns()
	ctx := inToolCall(context.Background())
	out := runFetch(ctx, s.Fetcher("alice", "github", "s1", ""), "st")
	waitQuestions(t, reg, "s1", 1)
	if _, err := s.Complete("st", "c", "", "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Complete("st", "c2", "", "alice"); err == nil {
		t.Fatal("second Complete with the same state must fail")
	}
	<-out
}

// fakeClock drives SignIns' clock and timers from a test.
type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []fakeTimer
}

type fakeTimer struct {
	at time.Time
	ch chan time.Time
}

func newFakeClock(s *SignIns) *fakeClock {
	c := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	s.now = c.Now
	s.after = c.After
	return c
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }

func (c *fakeClock) After(d time.Duration) (<-chan time.Time, func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch := make(chan time.Time, 1)
	c.timers = append(c.timers, fakeTimer{c.now.Add(d), ch})
	return ch, func() {}
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	keep := c.timers[:0]
	for _, t := range c.timers {
		if !t.at.After(c.now) {
			t.ch <- c.now
		} else {
			keep = append(keep, t)
		}
	}
	c.timers = keep
}

func (c *fakeClock) waitTimers(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		got := len(c.timers)
		c.mu.Unlock()
		if got >= n {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("want %d armed timers", n)
}

// Notify mode: the pending sign-in lives 10 minutes from its creation.
func TestPendingExpires(t *testing.T) {
	s, _ := newTestSignIns()
	clock := newFakeClock(s)
	paths := make(chan string, 1)
	ctx := WithSignInNotify(inToolCall(context.Background()), func(p string) { paths <- p })
	out := runFetch(ctx, s.Fetcher("alice", "github", "s1", ""), "st")
	id := idFromLink(t, <-paths)
	clock.waitTimers(t, 1)
	clock.Advance(10*time.Minute + time.Second)
	if o := <-out; !errors.Is(o.err, ErrSignInExpired) {
		t.Fatalf("fetcher: %+v", o)
	}
	if _, err := s.Start(id, "alice"); err == nil {
		t.Fatal("Start after expiry must fail")
	}
	if _, err := s.Complete("st", "c", "", "alice"); err == nil {
		t.Fatal("Complete after expiry must fail")
	}
}

// Question mode: a card never clicked never expires.
func TestQuestionModeNoDeadlineBeforeStart(t *testing.T) {
	s, reg := newTestSignIns()
	clock := newFakeClock(s)
	out := runFetch(inToolCall(context.Background()), s.Fetcher("alice", "github", "s1", ""), "st")
	id := idFromLink(t, waitQuestions(t, reg, "s1", 1)[0].Link)
	clock.Advance(time.Hour)
	if _, err := s.Start(id, "alice"); err != nil {
		t.Fatalf("Start an hour later: %v", err)
	}
	if _, err := s.Complete("st", "c", "", "alice"); err != nil {
		t.Fatal(err)
	}
	if o := <-out; o.err != nil || o.res.Code != "c" {
		t.Fatalf("got %+v", o)
	}
}

// Question mode: the 10 minutes start at Start (the click).
func TestQuestionModeExpiresAfterStart(t *testing.T) {
	s, reg := newTestSignIns()
	clock := newFakeClock(s)
	out := runFetch(inToolCall(context.Background()), s.Fetcher("alice", "github", "s1", ""), "st")
	id := idFromLink(t, waitQuestions(t, reg, "s1", 1)[0].Link)
	if _, err := s.Start(id, "alice"); err != nil {
		t.Fatal(err)
	}
	clock.waitTimers(t, 1)
	clock.Advance(11 * time.Minute)
	if o := <-out; !errors.Is(o.err, ErrSignInExpired) {
		t.Fatalf("fetcher: %+v", o)
	}
	if _, err := s.Complete("st", "c", "", "alice"); err == nil {
		t.Fatal("Complete after expiry must fail")
	}
	waitQuestions(t, reg, "s1", 0)
}

// A non-cancelled answer that is not a sign-in ends the wait as a decline.
func TestSignInStrayAnswerDeclines(t *testing.T) {
	s, reg := newTestSignIns()
	out := runFetch(inToolCall(context.Background()), s.Fetcher("alice", "github", "s1", ""), "st")
	q := waitQuestions(t, reg, "s1", 1)[0]
	if err := reg.Resolve("s1", q.ID, askuser.Answer{Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	if o := <-out; !errors.Is(o.err, ErrSignInDeclined) {
		t.Fatalf("got %+v", o)
	}
}

// A waiter whose first caller was cancelled starts its own sign-in.
func TestWaiterRestartsAfterFirstCancelled(t *testing.T) {
	s, reg := newTestSignIns()
	base := inToolCall(context.Background())
	firstCtx, cancelFirst := context.WithCancel(base)
	first := runFetch(firstCtx, s.Fetcher("alice", "github", "s1", ""), "st-1")
	firstQ := waitQuestions(t, reg, "s1", 1)[0]
	second := runFetch(base, s.Fetcher("alice", "github", "s1", ""), "st-2")
	time.Sleep(30 * time.Millisecond)
	cancelFirst()
	if o := <-first; !errors.Is(o.err, context.Canceled) {
		t.Fatalf("first: %+v", o)
	}
	// Wait for the second caller's own card (the first's is dismissed).
	var q askuser.Question
	deadline := time.Now().Add(2 * time.Second)
	for q.ID == "" && time.Now().Before(deadline) {
		for _, c := range reg.Pending("s1") {
			if c.ID != firstQ.ID {
				q = c
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	if q.ID == "" {
		t.Fatal("the waiter raised no card of its own")
	}
	if _, err := s.Start(idFromLink(t, q.Link), "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Complete("st-2", "c", "", "alice"); err != nil {
		t.Fatal(err)
	}
	if o := <-second; o.err != nil || o.res.State != "st-2" {
		t.Fatalf("second: %+v", o)
	}
}

func TestSignInCancelled(t *testing.T) {
	s, reg := newTestSignIns()
	out := runFetch(inToolCall(context.Background()), s.Fetcher("alice", "github", "s1", ""), "st")
	q := waitQuestions(t, reg, "s1", 1)[0]
	if err := reg.Resolve("s1", q.ID, askuser.Answer{Cancelled: true}); err != nil {
		t.Fatal(err)
	}
	o := <-out
	if !errors.Is(o.err, ErrSignInDeclined) {
		t.Fatalf("err = %v", o.err)
	}
	if got, want := o.err.Error(), "The user declined to sign in to github"; got != want {
		t.Fatalf("message = %q, want %q", got, want)
	}
	// The pending entry is gone: its state no longer completes.
	if _, err := s.Complete("st", "c", "", "alice"); err == nil {
		t.Fatal("state of a declined sign-in must not complete")
	}
}

func TestSignInContextCancel(t *testing.T) {
	s, reg := newTestSignIns()
	ctx, cancel := context.WithCancel(inToolCall(context.Background()))
	out := runFetch(ctx, s.Fetcher("alice", "github", "s1", ""), "st")
	waitQuestions(t, reg, "s1", 1)
	cancel()
	if o := <-out; !errors.Is(o.err, context.Canceled) {
		t.Fatalf("err = %v", o.err)
	}
	waitQuestions(t, reg, "s1", 0)
}

func TestOneSignInPerOwnerServer(t *testing.T) {
	s, reg := newTestSignIns()
	ctx := inToolCall(context.Background())
	first := runFetch(ctx, s.Fetcher("alice", "github", "s1", ""), "st-1")
	waitQuestions(t, reg, "s1", 1)
	second := runFetch(ctx, s.Fetcher("alice", "github", "s1", ""), "st-2")
	time.Sleep(50 * time.Millisecond)
	if n := len(reg.Pending("s1")); n != 1 {
		t.Fatalf("%d questions, want 1", n)
	}
	// Another owner gets its own card.
	other, cancel := context.WithCancel(ctx)
	defer cancel()
	runFetch(other, s.Fetcher("bob", "github", "s1", ""), "st-3")
	waitQuestions(t, reg, "s1", 2)

	if _, err := s.Complete("st-1", "c", "", "alice"); err != nil {
		t.Fatal(err)
	}
	if o := <-first; o.err != nil || o.res.Code != "c" {
		t.Fatalf("first = %+v", o)
	}
	// The waiter cannot use a code bound to another state/verifier: it is told
	// the sign-in finished elsewhere, so its caller retries with the stored token.
	if o := <-second; !errors.Is(o.err, ErrSignedInElsewhere) {
		t.Fatalf("second = %+v", o)
	}
}

func TestSignInNotifyNoQuestion(t *testing.T) {
	s, reg := newTestSignIns()
	var mu sync.Mutex
	var paths []string
	ctx := WithSignInNotify(inToolCall(context.Background()), func(p string) {
		mu.Lock()
		paths = append(paths, p)
		mu.Unlock()
	})
	out := runFetch(ctx, s.Fetcher("alice", "github", "s1", ""), "st")
	var path string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		if len(paths) > 0 {
			path = paths[0]
		}
		mu.Unlock()
		if path != "" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if path == "" {
		t.Fatal("notify never called")
	}
	if n := len(reg.Pending("s1")); n != 0 {
		t.Fatalf("%d questions registered, want none", n)
	}
	if _, err := s.Start(idFromLink(t, path), "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Complete("st", "c", "", "alice"); err != nil {
		t.Fatal(err)
	}
	if o := <-out; o.err != nil || o.res.Code != "c" {
		t.Fatalf("got %+v", o)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(paths) != 1 {
		t.Fatalf("notify called %d times", len(paths))
	}
}

func TestFetcherRejectsURLWithoutState(t *testing.T) {
	s, _ := newTestSignIns()
	_, err := s.Fetcher("alice", "github", "s1", "")(inToolCall(context.Background()), &auth.AuthorizationArgs{URL: "https://idp.example/authorize"})
	if err == nil {
		t.Fatal("want an error for a URL without state")
	}
}

// An expired sign-in does not make a new call for the same (owner, server)
// wait on it.
func TestExpiredSignInDoesNotBlockNew(t *testing.T) {
	s, reg := newTestSignIns()
	clock := newFakeClock(s)
	ctx, cancel := context.WithCancel(inToolCall(context.Background()))
	defer cancel()
	notified := make(chan string, 1)
	runFetch(WithSignInNotify(ctx, func(p string) { notified <- p }), s.Fetcher("alice", "github", "s1", ""), "old")
	<-notified
	clock.mu.Lock()
	clock.now = clock.now.Add(11 * time.Minute) // expired, timer not fired: the entry stays
	clock.mu.Unlock()
	out := runFetch(ctx, s.Fetcher("alice", "github", "s1", ""), "new")
	waitQuestions(t, reg, "s1", 1)
	if _, err := s.Complete("new", "c", "", "alice"); err != nil {
		t.Fatal(err)
	}
	if o := <-out; o.err != nil || o.res.State != "new" {
		t.Fatalf("got %+v", o)
	}
}

// A callback carrying error= (the user refused at the provider) ends the
// pending sign-in as declined, once, and only for its owner.
func TestDeclineEndsSignIn(t *testing.T) {
	for _, mode := range []string{"question", "notify"} {
		t.Run(mode, func(t *testing.T) {
			s, reg := newTestSignIns()
			ctx := inToolCall(context.Background())
			notified := make(chan string, 1)
			if mode == "notify" {
				ctx = WithSignInNotify(ctx, func(p string) { notified <- p })
			}
			out := runFetch(ctx, s.Fetcher("alice", "github", "s1", ""), "st")
			if mode == "notify" {
				<-notified
			} else {
				waitQuestions(t, reg, "s1", 1)
			}
			if _, err := s.Decline("st", "bob"); !errors.Is(err, ErrWrongOwner) {
				t.Fatalf("wrong owner: %v", err)
			}
			select {
			case o := <-out:
				t.Fatalf("fetcher returned on a wrong-owner decline: %+v", o)
			case <-time.After(50 * time.Millisecond):
			}
			server, err := s.Decline("st", "alice")
			if err != nil || server != "github" {
				t.Fatalf("Decline = %q, %v", server, err)
			}
			o := <-out
			if !errors.Is(o.err, ErrSignInDeclined) || o.err.Error() != "The user declined to sign in to github" {
				t.Fatalf("fetcher err = %v", o.err)
			}
			if _, err := s.Decline("st", "alice"); !errors.Is(err, ErrUnknownSignIn) {
				t.Fatalf("second decline: %v", err)
			}
			if _, err := s.Complete("st", "c", "", "alice"); !errors.Is(err, ErrUnknownSignIn) {
				t.Fatalf("complete after decline: %v", err)
			}
			waitQuestions(t, reg, "s1", 0)
		})
	}
}

// CompleteAny / DeclineAny serve a callback that carries no identity: the
// state alone (256-bit, single use) authenticates it.
func TestCompleteAndDeclineWithoutOwner(t *testing.T) {
	s, reg := newTestSignIns()
	ctx := inToolCall(context.Background())
	out := runFetch(ctx, s.Fetcher("alice", "github", "s1", ""), "st")
	waitQuestions(t, reg, "s1", 1)
	server, owner, err := s.CompleteAny("st", "c", "iss")
	if err != nil || server != "github" || owner != "alice" {
		t.Fatalf("CompleteAny = %q, %q, %v", server, owner, err)
	}
	if o := <-out; o.err != nil || o.res.Code != "c" {
		t.Fatalf("got %+v", o)
	}
	if _, _, err := s.CompleteAny("st", "c", ""); !errors.Is(err, ErrUnknownSignIn) {
		t.Fatalf("replay: %v", err)
	}

	out = runFetch(ctx, s.Fetcher("alice", "github", "s2", ""), "st2")
	waitQuestions(t, reg, "s2", 1)
	if server, err := s.DeclineAny("st2"); err != nil || server != "github" {
		t.Fatalf("DeclineAny = %q, %v", server, err)
	}
	if o := <-out; !errors.Is(o.err, ErrSignInDeclined) {
		t.Fatalf("err = %v", o.err)
	}
	if _, err := s.DeclineAny("st2"); !errors.Is(err, ErrUnknownSignIn) {
		t.Fatalf("second DeclineAny: %v", err)
	}
}

// inToolCall marks ctx as a tool call for the whole test.
func inToolCall(ctx context.Context) context.Context { return ToolCallContextForTest(ctx) }

// An unattended turn (scheduled routine, mailbox, background notification,
// spawn result, A2A) never raises a sign-in card, even inside a tool call:
// nobody is watching it, so it refuses with the non-interactive error.
func TestWithoutSignInRefuses(t *testing.T) {
	s, reg := newTestSignIns()
	ctx := WithoutSignIn(inToolCall(context.Background()))
	_, err := s.Fetcher("alice", "github", "s1", "")(ctx, &auth.AuthorizationArgs{URL: authURLWithState("st")})
	if !errors.Is(err, ErrNonInteractive) {
		t.Fatalf("err = %v, want ErrNonInteractive", err)
	}
	if n := len(reg.Pending("s1")); n != 0 {
		t.Fatalf("%d questions registered", n)
	}
	// A normal (attended) tool call is still allowed to ask.
	if err := checkSignIn(inToolCall(context.Background()), "github"); err != nil {
		t.Fatalf("attended tool call refused: %v", err)
	}
}

// A sign-in started from the UI (notify mode, no card) and never opened must
// not block the owner's agent: a tool call supersedes it with a card of its own.
func TestQuestionCallSupersedesUnstartedNotifySignIn(t *testing.T) {
	s, reg := newTestSignIns()
	paths := make(chan string, 1)
	nctx := WithSignInNotify(inToolCall(context.Background()), func(p string) { paths <- p })
	old := runFetch(nctx, s.Fetcher("alice", "github", "", ""), "st-ui")
	oldID := idFromLink(t, <-paths)
	if s.Pending("alice", "github") {
		t.Fatal("an unopened UI sign-in must not count as pending")
	}

	out := runFetch(inToolCall(context.Background()), s.Fetcher("alice", "github", "s1", ""), "st-call")
	q := waitQuestions(t, reg, "s1", 1)[0]
	if o := <-old; !errors.Is(o.err, ErrSignInSuperseded) {
		t.Fatalf("old fetcher: %+v", o)
	}
	if _, err := s.Start(oldID, "alice"); err == nil {
		t.Fatal("the superseded start id must be dead")
	}
	if _, err := s.Start(idFromLink(t, q.Link), "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Complete("st-call", "c", "", "alice"); err != nil {
		t.Fatal(err)
	}
	if o := <-out; o.err != nil || o.res.Code != "c" {
		t.Fatalf("new fetcher: %+v", o)
	}
	if s.Pending("alice", "github") {
		t.Fatal("Pending after completion")
	}
}

// Once the user opened the UI sign-in, a tool call waits for it instead.
func TestQuestionCallWaitsForStartedNotifySignIn(t *testing.T) {
	s, reg := newTestSignIns()
	paths := make(chan string, 1)
	nctx := WithSignInNotify(inToolCall(context.Background()), func(p string) { paths <- p })
	old := runFetch(nctx, s.Fetcher("alice", "github", "", ""), "st-ui")
	if _, err := s.Start(idFromLink(t, <-paths), "alice"); err != nil {
		t.Fatal(err)
	}
	out := runFetch(inToolCall(context.Background()), s.Fetcher("alice", "github", "s1", ""), "st-call")
	time.Sleep(50 * time.Millisecond)
	if n := len(reg.Pending("s1")); n != 0 {
		t.Fatalf("%d cards raised while the UI sign-in runs", n)
	}
	if _, err := s.Complete("st-ui", "c", "", "alice"); err != nil {
		t.Fatal(err)
	}
	if o := <-old; o.err != nil {
		t.Fatalf("UI fetcher: %+v", o)
	}
	if o := <-out; !errors.Is(o.err, ErrSignedInElsewhere) {
		t.Fatalf("tool call: %+v", o)
	}
}
