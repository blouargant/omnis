package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blouargant/omnis/internal/eventsub"
	"github.com/blouargant/omnis/internal/mcp"
)

// fakeEventSource stands in for *mcp.Pool.
type fakeEventSource struct {
	list   []mcp.EventType
	cursor *string
	err    error
	polls  []string // "server/owner/event"
	reqs   []mcp.PollRequest
}

func (f *fakeEventSource) ListEvents(_ context.Context, server, owner string) ([]mcp.EventType, error) {
	return f.list, f.err
}

func (f *fakeEventSource) PollEvents(_ context.Context, server, owner string, req mcp.PollRequest) (mcp.PollResult, error) {
	f.polls = append(f.polls, server+"/"+owner+"/"+req.Name)
	f.reqs = append(f.reqs, req)
	return mcp.PollResult{Cursor: f.cursor}, f.err
}

// fakeEventWatcher stands in for *eventsub.Watcher.
type fakeEventWatcher struct {
	mu      sync.Mutex
	subs    []eventsub.Subscription
	addErr  error
	block   chan struct{} // Add waits on it when set
	removed []string
}

func (f *fakeEventWatcher) Add(s eventsub.Subscription) (eventsub.Subscription, error) {
	if f.block != nil {
		<-f.block
	}
	if f.addErr != nil {
		return eventsub.Subscription{}, f.addErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	s.ID = fmt.Sprintf("sub%d", len(f.subs)+1)
	f.subs = append(f.subs, s)
	return s, nil
}

func (f *fakeEventWatcher) Remove(owner, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, s := range f.subs {
		if s.Owner == owner && s.ID == id {
			f.subs = slices.Delete(f.subs, i, i+1)
			f.removed = append(f.removed, id)
			return nil
		}
	}
	return eventsub.ErrNotFound
}

func (f *fakeEventWatcher) List(owner string) []eventsub.Subscription {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []eventsub.Subscription
	for _, s := range f.subs {
		if s.Owner == owner {
			out = append(out, s)
		}
	}
	return out
}

func newTestEventsTools(src *fakeEventSource, w *fakeEventWatcher) *eventsTools {
	return &eventsTools{
		servers: []string{"forge"},
		src:     src,
		watcher: func() eventWatcher {
			if w == nil {
				return nil
			}
			return w
		},
	}
}

func TestEventsToolsMountedOnlyWithHTTPServer(t *testing.T) {
	on := Options{EventSubscriptions: true}
	http := []string{"Forge", "github"}
	cases := []struct {
		name     string
		opts     Options
		router   bool
		mounts   []string
		wantSrvs []string
	}{
		{"no HTTP server", on, false, []string{"filesystem"}, nil},
		{"no MCP server", on, false, nil, nil},
		{"router", on, true, []string{"forge"}, nil},
		{"option off", Options{}, false, []string{"forge"}, nil},
		{"mounted HTTP server", on, false, []string{"forge", "filesystem"}, []string{"Forge"}},
	}
	for _, c := range cases {
		got := eventsToolServers(c.opts, c.router, c.mounts, http)
		if !slices.Equal(got, c.wantSrvs) {
			t.Errorf("%s: servers = %v, want %v", c.name, got, c.wantSrvs)
		}
	}
	tools := newTestEventsTools(&fakeEventSource{}, &fakeEventWatcher{}).tools()
	var names []string
	for _, tl := range tools {
		names = append(names, tl.Name())
	}
	want := []string{"list_events", "event_cursor", "watch_event", "unwatch_event"}
	if !slices.Equal(names, want) {
		t.Fatalf("tools = %v, want %v", names, want)
	}
	for _, n := range want {
		if !omnisUnderscoreTools[n] {
			t.Errorf("%s missing from omnisUnderscoreTools", n)
		}
	}
}

func TestWatchEventBindsSessionAndOwner(t *testing.T) {
	mcp.SetOwnerResolver(func(sid string) string {
		if sid == "s1" {
			return "alice"
		}
		return ""
	})
	t.Cleanup(func() { mcp.SetOwnerResolver(nil) })
	owner, err := eventsOwner("s1", "web-user")
	if err != nil || owner != "alice" {
		t.Fatalf("owner = %q, %v; want alice from the resolver", owner, err)
	}
	if _, err := eventsOwner("unknown", "web-user"); err == nil {
		t.Fatal("a session the resolver cannot map must be refused")
	}

	w := &fakeEventWatcher{}
	et := newTestEventsTools(&fakeEventSource{}, w)
	out, err := et.watch(context.Background(), owner, "s1", watchEventIn{
		Server: "FORGE", Event: "job.finished", Since: "c5",
		Arguments: map[string]any{"job": "42"}, Note: "tell the user",
		Match: map[string][]string{"status": {"failed"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if out.SubscriptionID != "sub1" || out.Note != "" {
		t.Fatalf("out = %+v", out)
	}
	s := w.subs[0]
	if s.Kind != eventsub.KindChat || s.SessionID != "s1" || s.Owner != "alice" ||
		s.Server != "forge" || s.Event != "job.finished" || s.Cursor == nil || *s.Cursor != "c5" ||
		!s.Once || s.Note != "tell the user" || s.Arguments["job"] != "42" || s.Match["status"][0] != "failed" {
		t.Fatalf("subscription = %+v", s)
	}
	if !s.ExpiresAt.IsZero() {
		t.Fatal("the tool must leave ExpiresAt to the watcher")
	}
	once := false
	if _, err := et.watch(context.Background(), owner, "s1", watchEventIn{Server: "forge", Event: "e", Once: &once}); err != nil {
		t.Fatal(err)
	}
	if w.subs[1].Once {
		t.Fatal("once=false must be honoured")
	}
}

func TestEventsOwnerWithoutResolverIsTheSessionUser(t *testing.T) {
	mcp.SetOwnerResolver(nil)
	owner, err := eventsOwner("s1", "web-user")
	if err != nil || owner != "web-user" {
		t.Fatalf("owner = %q, %v", owner, err)
	}
}

func TestWatchEventWithoutSinceAddsNote(t *testing.T) {
	w := &fakeEventWatcher{}
	et := newTestEventsTools(&fakeEventSource{}, w)
	out, err := et.watch(context.Background(), "alice", "s1", watchEventIn{Server: "forge", Event: "job.finished"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Note, "Watching starts now: if the job may already have ended, read its current state with your tools.") {
		t.Fatalf("note = %q", out.Note)
	}
	if w.subs[0].Cursor != nil {
		t.Fatal("without since the watcher must start from now (nil cursor)")
	}
}

func TestUnwatchOnlyOwnSession(t *testing.T) {
	w := &fakeEventWatcher{subs: []eventsub.Subscription{
		{ID: "a", Owner: "alice", Kind: eventsub.KindChat, SessionID: "s1"},
		{ID: "b", Owner: "alice", Kind: eventsub.KindChat, SessionID: "s2"},
		{ID: "c", Owner: "alice", Kind: eventsub.KindStanding},
		{ID: "d", Owner: "bob", Kind: eventsub.KindChat, SessionID: "s1"},
	}}
	et := newTestEventsTools(&fakeEventSource{}, w)
	for _, id := range []string{"b", "c", "d", "zz"} {
		if err := et.unwatch("alice", "s1", id); err == nil || !strings.Contains(err.Error(), "unknown subscription") {
			t.Errorf("unwatch %s: err = %v", id, err)
		}
	}
	if err := et.unwatch("alice", "s1", "a"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(w.removed, []string{"a"}) {
		t.Fatalf("removed = %v", w.removed)
	}
}

func TestWatchEventRejectsOtherServer(t *testing.T) {
	w := &fakeEventWatcher{}
	src := &fakeEventSource{}
	et := newTestEventsTools(src, w)
	if _, err := et.watch(context.Background(), "alice", "s1", watchEventIn{Server: "github", Event: "e"}); err == nil {
		t.Fatal("a server the agent does not mount must be refused")
	}
	if _, err := et.cursor(context.Background(), "alice", "github", "e"); err == nil {
		t.Fatal("event_cursor on another server must be refused")
	}
	if _, err := et.list(context.Background(), "alice", "github"); err == nil {
		t.Fatal("list_events on another server must be refused")
	}
	if len(w.subs) != 0 || len(src.polls) != 0 {
		t.Fatal("nothing may reach the server")
	}
}

func TestEventCursorAndList(t *testing.T) {
	c := "pos-9"
	src := &fakeEventSource{cursor: &c, list: []mcp.EventType{{Name: "job.finished", Description: "d", Delivery: []string{"poll"}, InputSchema: []byte(`{"type":"object"}`)}}}
	et := newTestEventsTools(src, &fakeEventWatcher{})
	cur, err := et.cursor(context.Background(), "alice", "forge", "job.finished")
	if err != nil || cur.Cursor != "pos-9" {
		t.Fatalf("cursor = %+v, %v", cur, err)
	}
	if !slices.Equal(src.polls, []string{"forge/alice/job.finished"}) || src.reqs[0].Cursor != nil {
		t.Fatalf("event_cursor must poll from now: polls = %v", src.polls)
	}
	l, err := et.list(context.Background(), "alice", "forge")
	if err != nil || len(l.Events) != 1 || l.Events[0].Name != "job.finished" || string(l.Events[0].InputSchema) != `{"type":"object"}` {
		t.Fatalf("list = %+v, %v", l, err)
	}
}

func TestEventsToolErrorsAreReadable(t *testing.T) {
	cases := map[error]string{
		fmt.Errorf("x: %w", mcp.ErrEventsUnsupported): "forge does not publish events",
		fmt.Errorf("x: %w", mcp.ErrNeedsSignIn):       "Sign in to forge first (call connect_forge); if already signed in, the user may lack access to this event",
		fmt.Errorf("x: %w", mcp.ErrNeedsInput):        "forge needs a value you have not given yet: call one of its tools first",
		eventsub.ErrTooMany:                           "too many event subscriptions (50)",
	}
	for in, want := range cases {
		et := newTestEventsTools(&fakeEventSource{err: in}, &fakeEventWatcher{addErr: in})
		if _, err := et.list(context.Background(), "alice", "forge"); err == nil || err.Error() != want {
			t.Errorf("list %v ⇒ %v, want %q", in, err, want)
		}
		if _, err := et.watch(context.Background(), "alice", "s1", watchEventIn{Server: "forge", Event: "e"}); err == nil || err.Error() != want {
			t.Errorf("watch %v ⇒ %v, want %q", in, err, want)
		}
	}
}

func TestEventsToolsWithoutWatcher(t *testing.T) {
	et := newTestEventsTools(&fakeEventSource{}, nil)
	_, err := et.watch(context.Background(), "alice", "s1", watchEventIn{Server: "forge", Event: "e"})
	if err == nil || err.Error() != "event subscriptions are not available here" {
		t.Fatalf("err = %v", err)
	}
	if err := et.unwatch("alice", "s1", "a"); err == nil || err.Error() != "event subscriptions are not available here" {
		t.Fatalf("err = %v", err)
	}
}

// A slow first poll must not outlive the tool call: the tool returns when its
// context ends, and a subscription created afterwards is removed.
func TestWatchEventGivesUpWithTheToolContext(t *testing.T) {
	w := &fakeEventWatcher{block: make(chan struct{})}
	et := newTestEventsTools(&fakeEventSource{}, w)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := et.watch(ctx, "alice", "s1", watchEventIn{Server: "forge", Event: "e"}); err == nil {
		t.Fatal("expected an error when the tool context ends first")
	}
	close(w.block)
	deadline := time.Now().Add(2 * time.Second)
	for {
		w.mu.Lock()
		n, r := len(w.subs), len(w.removed)
		w.mu.Unlock()
		if n == 0 && r == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("late subscription not removed: subs=%d removed=%d", n, r)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// The group reaches a real squad build: a root that mounts an HTTP MCP server
// gets the four tools when the surface delivers events, and none otherwise.
func TestEventsToolsMountedOnBuiltRoot(t *testing.T) {
	layer := t.TempDir()
	t.Setenv("OMNIS_HOME", t.TempDir())
	t.Setenv("OMNIS_SYSTEM_CONFIG_DIR", layer)
	t.Setenv("OMNIS_CONFIG_DIRS", layer)
	t.Setenv("OMNIS_AGENTSKILLS_DIR", "")
	writeAgentDef(t, layer, "leader", `{
		"name": "leader", "enabled": true, "leader": true,
		"description": "Coordinator.", "tools": [], "mcp_servers": ["forge"]
	}`)
	for name, body := range map[string]string{
		"agents.json":     `{"agents": ["leader"], "router_squad": "none", "squads": [{"name": "default", "leader": "leader", "members": []}]}`,
		"mcp_config.json": `{"servers": {"forge": {"type": "http", "url": "http://127.0.0.1:1/mcp", "deferred": false}}}`,
	} {
		if err := os.WriteFile(filepath.Join(layer, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, on := range []bool{true, false} {
		ctx := context.Background()
		opts := Options{DeferModelErrors: true, EventSubscriptions: on}
		infra, err := BuildInfrastructure(ctx, opts)
		if err != nil {
			t.Fatal(err)
		}
		inst, err := BuildInstance(ctx, infra, opts, 1)
		if err != nil {
			infra.Close()
			t.Fatal(err)
		}
		got := agentToolNames(t, inst.Squad("default").Leader)
		for _, n := range []string{"list_events", "event_cursor", "watch_event", "unwatch_event"} {
			if has(got, n) != on {
				t.Errorf("EventSubscriptions=%v: %s mounted = %v (tools %v)", on, n, has(got, n), got)
			}
		}
		infra.Close()
	}
}

// With since, the watcher skips its own first poll, so watch_event checks the
// arguments with one poll from since before creating anything: a rejection
// is reported to the model at once, and nothing is stored.
func TestWatchEventWithSinceValidatesFirst(t *testing.T) {
	for in, want := range map[error]string{
		errors.New("invalid params: additionalProperties"): "invalid params: additionalProperties",
		fmt.Errorf("x: %w", mcp.ErrNeedsInput):             "forge needs a value you have not given yet: call one of its tools first",
		fmt.Errorf("x: %w", mcp.ErrEventsUnsupported):      "forge does not publish events",
	} {
		w := &fakeEventWatcher{}
		src := &fakeEventSource{err: in}
		et := newTestEventsTools(src, w)
		_, err := et.watch(context.Background(), "alice", "s1", watchEventIn{Server: "forge", Event: "e", Since: "c5",
			Arguments: map[string]any{"ids": []string{"x"}}})
		if err == nil || err.Error() != want {
			t.Errorf("%v ⇒ %v, want %q", in, err, want)
		}
		if len(w.subs) != 0 {
			t.Errorf("%v: subscription created despite the rejection", in)
		}
		if len(src.reqs) != 1 || src.reqs[0].Cursor == nil || *src.reqs[0].Cursor != "c5" ||
			src.reqs[0].Arguments["ids"] == nil || src.reqs[0].MaxEvents != 1 {
			t.Errorf("%v: validation poll = %+v", in, src.reqs)
		}
	}
	// Accepted: the subscription keeps since as its cursor (the loop fetches
	// the events again from there).
	c := "c9"
	w := &fakeEventWatcher{}
	et := newTestEventsTools(&fakeEventSource{cursor: &c}, w)
	if _, err := et.watch(context.Background(), "alice", "s1", watchEventIn{Server: "forge", Event: "e", Since: "c5"}); err != nil {
		t.Fatal(err)
	}
	if len(w.subs) != 1 || *w.subs[0].Cursor != "c5" {
		t.Fatalf("subs = %+v", w.subs)
	}
}

func TestWatchEventResolvesConnectorToEnvironment(t *testing.T) {
	ets, _ := envFixture(t, true)
	withBindings(t, map[string]map[string]string{"sid1": {"iaparc": "iaparc-lab"}})
	w := &fakeEventWatcher{}
	et := newTestEventsTools(&fakeEventSource{}, w)
	et.envs = []*environmentToolset{ets}
	if _, err := et.watch(context.Background(), "alice", "sid1", watchEventIn{Server: "iaparc", Event: "job.done"}); err != nil {
		t.Fatal(err)
	}
	if got := w.subs[0].Server; got != "iaparc-lab" {
		t.Fatalf("stored server = %q", got)
	}
}

func TestWatchEventConnectorWithoutEnvironmentErrors(t *testing.T) {
	ets, _ := envFixture(t, false)
	withBindings(t, nil)
	et := newTestEventsTools(&fakeEventSource{}, &fakeEventWatcher{})
	et.envs = []*environmentToolset{ets}
	_, err := et.watch(context.Background(), "alice", "sid1", watchEventIn{Server: "iaparc", Event: "job.done"})
	if err == nil || !strings.Contains(err.Error(), `MCP connector "iaparc" has no environment selected in this collection`) {
		t.Fatalf("err = %v", err)
	}
}

func TestWatchEventAcceptsCollectionServer(t *testing.T) {
	coll := newCollectionToolset("lead", []*mcp.Handle{{Name: "Forge-Test", Toolset: &fakeListing{name: "Forge-Test"}}, {Name: "stdio", Toolset: &fakeListing{name: "stdio"}}}, false)
	withCollectionServers(t, map[string][]string{"sid1": {"forge-test", "stdio"}})
	w := &fakeEventWatcher{}
	et := newTestEventsTools(&fakeEventSource{}, w)
	et.coll = coll
	et.capable = []string{"forge", "Forge-Test"}
	if _, err := et.watch(context.Background(), "alice", "sid1", watchEventIn{Server: "forge-test", Event: "job.done"}); err != nil {
		t.Fatal(err)
	}
	if got := w.subs[0].Server; got != "Forge-Test" {
		t.Fatalf("stored server = %q", got)
	}
	// A collection server without events is refused, and another session sees
	// none of them.
	if _, err := et.server("sid1", "stdio"); err == nil {
		t.Fatal("stdio server accepted")
	}
	if _, err := et.server("sid2", "forge-test"); err == nil {
		t.Fatal("other session accepted the collection server")
	}
}
