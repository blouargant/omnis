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
	if err := CheckSignInAllowed(context.Background()); !errors.Is(err, ErrSignInOutsideToolCall) {
		t.Fatalf("CheckSignInAllowed = %v", err)
	}
	if err := CheckSignInAllowed(WithToolCallSignIn(context.Background())); err != nil {
		t.Fatalf("CheckSignInAllowed in tool call = %v", err)
	}
}

func TestFetcherNonInteractive(t *testing.T) {
	t.Setenv("OMNIS_NON_INTERACTIVE", "1")
	s, reg := newTestSignIns()
	ctx := WithToolCallSignIn(context.Background())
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
	if err := CheckSignInAllowed(ctx); !errors.Is(err, ErrNonInteractive) {
		t.Fatalf("CheckSignInAllowed = %v", err)
	}
}

func TestSignInHappyPath(t *testing.T) {
	s, reg := newTestSignIns()
	ctx := WithToolCallSignIn(context.Background())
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
	ctx, cancel := context.WithCancel(WithToolCallSignIn(context.Background()))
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
	ctx, cancel := context.WithCancel(WithToolCallSignIn(context.Background()))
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
	ctx := WithToolCallSignIn(context.Background())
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

func TestPendingExpires(t *testing.T) {
	s, reg := newTestSignIns()
	var mu sync.Mutex
	now := time.Unix(1_700_000_000, 0)
	s.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	ctx, cancel := context.WithCancel(WithToolCallSignIn(context.Background()))
	defer cancel()
	runFetch(ctx, s.Fetcher("alice", "github", "s1", ""), "st")
	id := idFromLink(t, waitQuestions(t, reg, "s1", 1)[0].Link)
	mu.Lock()
	now = now.Add(10*time.Minute + time.Second)
	mu.Unlock()
	if _, err := s.Start(id, "alice"); !errors.Is(err, ErrSignInExpired) {
		t.Fatalf("Start after expiry: %v", err)
	}
	if _, err := s.Complete("st", "c", "", "alice"); !errors.Is(err, ErrSignInExpired) {
		t.Fatalf("Complete after expiry: %v", err)
	}
}

func TestSignInCancelled(t *testing.T) {
	s, reg := newTestSignIns()
	out := runFetch(WithToolCallSignIn(context.Background()), s.Fetcher("alice", "github", "s1", ""), "st")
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
	ctx, cancel := context.WithCancel(WithToolCallSignIn(context.Background()))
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
	ctx := WithToolCallSignIn(context.Background())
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
	ctx := WithSignInNotify(WithToolCallSignIn(context.Background()), func(p string) {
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
	_, err := s.Fetcher("alice", "github", "s1", "")(WithToolCallSignIn(context.Background()), &auth.AuthorizationArgs{URL: "https://idp.example/authorize"})
	if err == nil {
		t.Fatal("want an error for a URL without state")
	}
}

// An expired sign-in (its card can no longer complete) does not make a new
// call for the same (owner, server) wait on it.
func TestExpiredSignInDoesNotBlockNew(t *testing.T) {
	s, reg := newTestSignIns()
	var mu sync.Mutex
	now := time.Unix(1_700_000_000, 0)
	s.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	ctx, cancel := context.WithCancel(WithToolCallSignIn(context.Background()))
	defer cancel()
	runFetch(ctx, s.Fetcher("alice", "github", "s1", ""), "old")
	waitQuestions(t, reg, "s1", 1)
	mu.Lock()
	now = now.Add(11 * time.Minute)
	mu.Unlock()
	out := runFetch(ctx, s.Fetcher("alice", "github", "s1", ""), "new")
	waitQuestions(t, reg, "s1", 2)
	if _, err := s.Complete("new", "c", "", "alice"); err != nil {
		t.Fatal(err)
	}
	if o := <-out; o.err != nil || o.res.State != "new" {
		t.Fatalf("got %+v", o)
	}
}
