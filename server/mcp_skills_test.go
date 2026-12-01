package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	mcpcfg "github.com/blouargant/omnis/internal/mcp"
	"github.com/blouargant/omnis/internal/mcpskills"
	"github.com/blouargant/omnis/internal/sessions"
)

// skillsSource is a skills server with no skills that records the owner of
// every listing and can fail.
type skillsSource struct {
	mu     sync.Mutex
	err    error
	called chan string
}

func newSkillsSource() *skillsSource { return &skillsSource{called: make(chan string, 16)} }

func (s *skillsSource) ListSkills(ctx context.Context, server, owner string) ([]mcpcfg.ServerSkill, error) {
	s.mu.Lock()
	err := s.err
	s.mu.Unlock()
	s.called <- server + "/" + owner
	return nil, err
}

func (s *skillsSource) ReadSkillFile(ctx context.Context, server, owner, uri string) ([]byte, error) {
	return nil, errors.New("no files")
}

func newSkillsScheduler(t *testing.T, src mcpskills.Source, owners []string) *mcpskills.Scheduler {
	t.Helper()
	s := mcpskills.NewScheduler(src, func() []string { return []string{"forge"} },
		func() []string { return owners }, time.Now)
	t.Cleanup(s.Close)
	return s
}

func TestSkillsRoutes(t *testing.T) {
	r, d := newCookieOAuthEngine(t)
	src := newSkillsSource()
	d.MCPSkills = newSkillsScheduler(t, src, []string{"alice"})
	r = newEngine(d)

	w := doAs(r, "ta", "GET", "/api/mcp/skills")
	if w.Code != http.StatusOK {
		t.Fatalf("GET = %d %s", w.Code, w.Body)
	}
	var got struct {
		Servers []mcpskills.Status `json:"servers"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got.Servers) != 1 || got.Servers[0].Server != "forge" {
		t.Fatalf("GET body = %s (%v)", w.Body, err)
	}

	// The sync runs as the caller.
	w = doAs(r, "tb", "POST", "/api/mcp/forge/skills/sync")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"skills":[]`) {
		t.Fatalf("POST = %d %s", w.Code, w.Body)
	}
	if owner := <-src.called; owner != "forge/bob" {
		t.Fatalf("synced as %q", owner)
	}

	if w := doAs(r, "ta", "POST", "/api/mcp/nope/skills/sync"); w.Code != http.StatusNotFound {
		t.Fatalf("unknown server = %d", w.Code)
	}

	src.mu.Lock()
	src.err = errors.New("upstream said: secret body")
	src.mu.Unlock()
	w = doAs(r, "ta", "POST", "/api/mcp/forge/skills/sync")
	if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "Skills sync failed for forge") || strings.Contains(w.Body.String(), "secret") {
		t.Fatalf("failed sync = %d %s", w.Code, w.Body)
	}
	<-src.called

	// A caller who only needs to sign in or answer an input gets 409 and a
	// fixed text naming the server (nothing the server sent).
	for _, tc := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("mcp forge: secret detail: %w", mcpcfg.ErrNeedsSignIn), "Sign in to forge first"},
		{fmt.Errorf("mcp forge: secret detail: %w", mcpcfg.ErrNeedsInput), "forge needs an input value first"},
	} {
		src.mu.Lock()
		src.err = tc.err
		src.mu.Unlock()
		w = doAs(r, "ta", "POST", "/api/mcp/forge/skills/sync")
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), tc.want) || strings.Contains(w.Body.String(), "secret") {
			t.Fatalf("%v: = %d %s", tc.err, w.Code, w.Body)
		}
		<-src.called
	}

	src.mu.Lock()
	src.err = mcpcfg.ErrSkillsUnsupported
	src.mu.Unlock()
	if w := doAs(r, "ta", "POST", "/api/mcp/forge/skills/sync"); w.Code != http.StatusConflict {
		t.Fatalf("unsupported = %d %s", w.Code, w.Body)
	}

	// Without an authenticated caller the routes are refused.
	if w := doAs(r, "nobody", "GET", "/api/mcp/skills"); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous = %d", w.Code)
	}
}

func TestAuthConnectedTriggersSync(t *testing.T) {
	t.Setenv("OMNIS_HOME", t.TempDir())
	src := newSkillsSource()
	d := serverDeps{MCPSkills: newSkillsScheduler(t, src, []string{"alice"})}
	d.notifyAuthChanged("forge", "alice", mcpcfg.OAuthNeedsAuth)
	select {
	case s := <-src.called:
		t.Fatalf("needs-auth synced %s", s)
	case <-time.After(100 * time.Millisecond):
	}
	d.notifyAuthChanged("forge", "alice", mcpcfg.OAuthConnected)
	select {
	case s := <-src.called:
		if s != "forge/alice" {
			t.Fatalf("synced %s", s)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no sync after sign-in")
	}
}

func TestSkillOwnerCandidates(t *testing.T) {
	t.Setenv("OMNIS_HOME", t.TempDir())
	reg := sessions.NewEmptyRegistry()
	add := func(id, user string, hidden bool) {
		reg.Add(&sessions.SessionMeta{ID: id, UserID: user, Hidden: hidden})
	}
	add("s1", "carol", false)
	add("s2", "alice", false)
	add("s3", "bob", true) // hidden only: a candidate through its token
	add("s4", "dave", true)
	add("s5", "alice", false)
	tok := filepath.Join(userRoot("bob"), "mcp-oauth.json")
	if err := os.MkdirAll(filepath.Dir(tok), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tok, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A token dir no session maps back to is skipped.
	stray := filepath.Join(userRoot("ghost"), "mcp-oauth.json")
	_ = os.MkdirAll(filepath.Dir(stray), 0o700)
	_ = os.WriteFile(stray, []byte("{}"), 0o600)

	cookie := serverDeps{Registry: reg, Cookie: testCookieAuth()}
	if got := cookie.skillOwnerCandidates(); !reflect.DeepEqual(got, []string{"bob", "alice", "carol"}) {
		t.Fatalf("cookie candidates = %v", got)
	}
	single := serverDeps{Registry: reg}
	if got := single.skillOwnerCandidates(); !reflect.DeepEqual(got, []string{sessions.UserID()}) {
		t.Fatalf("single-user candidates = %v", got)
	}
}
