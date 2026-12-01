package mcp

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
)

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func TestLoopbackFetcher(t *testing.T) {
	var out syncBuf
	opened := make(chan string, 1)
	lb := NewLoopback(func(u string) error { opened <- u; return errors.New("no browser") }, &out)
	defer lb.Close()

	redirect, err := lb.RedirectURI()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(redirect, "http://127.0.0.1:") || !strings.HasSuffix(redirect, "/callback") {
		t.Fatalf("redirect = %q", redirect)
	}
	if again, _ := lb.RedirectURI(); again != redirect {
		t.Fatalf("redirect changed: %q then %q", redirect, again)
	}

	ctx := WithToolCallSignIn(context.Background())
	done := make(chan fetchOut, 1)
	go func() {
		r, err := lb.Fetcher("github")(ctx, &auth.AuthorizationArgs{URL: authURLWithState("good")})
		done <- fetchOut{r, err}
	}()
	select {
	case u := <-opened:
		if u != authURLWithState("good") {
			t.Fatalf("opened %q", u)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("open never called")
	}
	if want := "Sign in to github: " + authURLWithState("good"); !strings.Contains(out.String(), want) {
		t.Fatalf("output %q lacks %q", out.String(), want)
	}

	resp, err := http.Get(redirect + "?code=c&state=bad")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("wrong state: status %d", resp.StatusCode)
	}
	select {
	case o := <-done:
		t.Fatalf("fetcher returned on a wrong state: %+v", o)
	case <-time.After(50 * time.Millisecond):
	}

	resp, err = http.Get(redirect + "?code=c&state=good&iss=" + url.QueryEscape("https://idp.example"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("good state: status %d", resp.StatusCode)
	}
	o := <-done
	if o.err != nil {
		t.Fatal(o.err)
	}
	if *o.res != (auth.AuthorizationResult{Code: "c", State: "good", Iss: "https://idp.example"}) {
		t.Fatalf("result = %+v", o.res)
	}
}

func TestLoopbackFetcherHonoursContext(t *testing.T) {
	lb := NewLoopback(func(string) error { return nil }, &syncBuf{})
	defer lb.Close()
	if _, err := lb.RedirectURI(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(WithToolCallSignIn(context.Background()))
	done := make(chan error, 1)
	go func() {
		_, err := lb.Fetcher("github")(ctx, &auth.AuthorizationArgs{URL: authURLWithState("s")})
		done <- err
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestLoopbackFetcherRefusesOutsideToolCall(t *testing.T) {
	opened := false
	lb := NewLoopback(func(string) error { opened = true; return nil }, &syncBuf{})
	defer lb.Close()
	_, err := lb.Fetcher("github")(context.Background(), &auth.AuthorizationArgs{URL: authURLWithState("s")})
	if !errors.Is(err, ErrSignInOutsideToolCall) {
		t.Fatalf("err = %v", err)
	}
	if opened {
		t.Fatal("browser opened outside a tool call")
	}
}

func TestLoopbackCallbackErrorDeclines(t *testing.T) {
	lb := NewLoopback(func(string) error { return nil }, &syncBuf{})
	defer lb.Close()
	redirect, err := lb.RedirectURI()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := lb.Fetcher("github")(WithToolCallSignIn(context.Background()), &auth.AuthorizationArgs{URL: authURLWithState("s")})
		done <- err
	}()
	var resp *http.Response
	deadline := time.Now().Add(2 * time.Second)
	for {
		resp, err = http.Get(redirect + "?error=access_denied&state=s")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond) // the fetcher has not registered yet
	}
	err = <-done
	if !errors.Is(err, ErrSignInDeclined) || err.Error() != "The user declined to sign in to github" {
		t.Fatalf("err = %v", err)
	}
}

func TestLoopbackCloseReleasesFetchers(t *testing.T) {
	lb := NewLoopback(func(string) error { return nil }, &syncBuf{})
	if _, err := lb.RedirectURI(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := lb.Fetcher("github")(WithToolCallSignIn(context.Background()), &auth.AuthorizationArgs{URL: authURLWithState("s")})
		done <- err
	}()
	time.Sleep(20 * time.Millisecond)
	lb.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("want an error after Close")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("fetcher still waiting after Close")
	}
}

func TestLoopbackFetcherExpires(t *testing.T) {
	old := loopbackSignInTimeout
	loopbackSignInTimeout = 50 * time.Millisecond
	defer func() { loopbackSignInTimeout = old }()
	lb := NewLoopback(nil, &syncBuf{})
	defer lb.Close()
	if _, err := lb.RedirectURI(); err != nil {
		t.Fatal(err)
	}
	_, err := lb.Fetcher("srv")(WithToolCallSignIn(context.Background()), &auth.AuthorizationArgs{URL: authURLWithState("s")})
	if !errors.Is(err, ErrSignInExpired) {
		t.Fatalf("err = %v, want ErrSignInExpired", err)
	}
}
