package mcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
)

// loopbackSignInTimeout is how long a printed sign-in URL stays valid (a
// variable so tests can shorten it).
var loopbackSignInTimeout = 10 * time.Minute

// Loopback receives OAuth callbacks on 127.0.0.1 for the CLI and the TUI: one
// listener, started on first use and kept for the Loopback's life, serves the
// redirect URI http://127.0.0.1:<port>/callback of every sign-in.
type Loopback struct {
	open func(url string) error
	out  io.Writer

	mu       sync.Mutex
	redirect string
	srv      *http.Server
	closed   bool
	done     chan struct{}             // closed by Close
	waiters  map[string]loopbackWaiter // by OAuth state
}

type loopbackOutcome struct {
	res *auth.AuthorizationResult
	err error
}

type loopbackWaiter struct {
	server string
	ch     chan loopbackOutcome // buffer 1
}

// NewLoopback returns a Loopback that prints sign-in URLs to out and tries to
// open them with open.
func NewLoopback(open func(url string) error, out io.Writer) *Loopback {
	return &Loopback{open: open, out: out, done: make(chan struct{}), waiters: map[string]loopbackWaiter{}}
}

// RedirectURI starts the listener if needed and returns its callback URL.
func (l *Loopback) RedirectURI() (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return "", errors.New("mcp: loopback closed")
	}
	if l.redirect != "" {
		return l.redirect, nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("mcp: loopback listener: %w", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/callback", l.handleCallback)
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	l.srv = srv
	go func() { _ = srv.Serve(ln) }()
	l.redirect = fmt.Sprintf("http://%s/callback", ln.Addr().String())
	return l.redirect, nil
}

func (l *Loopback) handleCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	state := q.Get("state")
	l.mu.Lock()
	wt, ok := l.waiters[state]
	if ok {
		delete(l.waiters, state)
	}
	l.mu.Unlock()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if state == "" || !ok {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, loopbackPage("Sign-in failed", "This sign-in link is unknown or was already used. Return to omnis and try again."))
		return
	}
	if q.Get("error") != "" {
		// The provider refused (e.g. access_denied): the user declined.
		wt.ch <- loopbackOutcome{err: declinedError(wt.server)}
		_, _ = io.WriteString(w, loopbackPage("Sign-in cancelled", "You can close this tab and return to omnis."))
		return
	}
	wt.ch <- loopbackOutcome{res: &auth.AuthorizationResult{Code: q.Get("code"), State: state, Iss: q.Get("iss")}}
	_, _ = io.WriteString(w, loopbackPage("Connected", "You can close this tab and return to omnis."))
}

func loopbackPage(title, body string) string {
	return "<!doctype html><html><head><meta charset=\"utf-8\"><title>" + title +
		"</title></head><body style=\"font-family:sans-serif;margin:3em\"><h1>" + title +
		"</h1><p>" + body + "</p></body></html>"
}

// Fetcher returns the AuthorizationCodeFetcher of one server: it prints the
// URL, tries to open it, and waits for the callback carrying its state.
func (l *Loopback) Fetcher(server string) auth.AuthorizationCodeFetcher {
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
		ch := make(chan loopbackOutcome, 1)
		l.mu.Lock()
		if l.closed || l.redirect == "" {
			l.mu.Unlock()
			return nil, errors.New("mcp: loopback listener not started")
		}
		if _, dup := l.waiters[state]; dup {
			l.mu.Unlock()
			return nil, errors.New("mcp: duplicate OAuth state")
		}
		l.waiters[state] = loopbackWaiter{server: server, ch: ch}
		closed := l.done
		l.mu.Unlock()
		defer func() {
			l.mu.Lock()
			if l.waiters[state].ch == ch {
				delete(l.waiters, state)
			}
			l.mu.Unlock()
		}()

		if l.out != nil {
			fmt.Fprintf(l.out, "Sign in to %s: %s\n", server, args.URL)
		}
		if l.open != nil {
			_ = l.open(args.URL) // the printed URL is the fallback
		}
		timer := time.NewTimer(loopbackSignInTimeout)
		defer timer.Stop()
		select {
		case <-timer.C:
			return nil, ErrSignInExpired
		case o := <-ch:
			return o.res, o.err
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-closed:
			return nil, errors.New("mcp: loopback closed before the sign-in completed")
		}
	}
}

// Close stops the listener and releases waiting fetchers with an error.
func (l *Loopback) Close() {
	l.mu.Lock()
	srv := l.srv
	if !l.closed {
		close(l.done)
	}
	l.closed = true
	l.srv = nil
	l.mu.Unlock()
	if srv != nil {
		_ = srv.Close()
	}
}

// LoopbackEnv is the OAuth environment of the CLI and the TUI: sign-ins are
// completed through lb's loopback listener, and no Client ID Metadata
// Document is offered (a loopback client has no public URL), so servers see a
// dynamically registered client.
func LoopbackEnv(lb *Loopback) *OAuthEnv {
	return &OAuthEnv{
		Fetcher: func(_, server, _, _ string) auth.AuthorizationCodeFetcher {
			return lb.Fetcher(server)
		},
		RedirectURI:       func(string) (string, error) { return lb.RedirectURI() },
		ClientMetadataURL: func(string) string { return "" },
	}
}
