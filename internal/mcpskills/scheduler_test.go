package mcpskills

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/blouargant/omnis/internal/mcp"
)

// countingSource wraps a fakeSource, records every listing (server, owner)
// and can fail per owner.
type countingSource struct {
	*fakeSource
	mu      sync.Mutex
	calls   []string // "server/owner"
	ownerEr map[string]error
	called  chan string
}

func newCountingSource() *countingSource {
	return &countingSource{fakeSource: &fakeSource{}, ownerEr: map[string]error{}, called: make(chan string, 64)}
}

func (c *countingSource) ListSkills(ctx context.Context, server, owner string) ([]mcp.ServerSkill, error) {
	c.mu.Lock()
	c.calls = append(c.calls, server+"/"+owner)
	err := c.ownerEr[owner]
	c.mu.Unlock()
	defer func() { c.called <- server + "/" + owner }()
	if err != nil {
		return nil, err
	}
	return c.fakeSource.ListSkills(ctx, server, owner)
}

func (c *countingSource) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.calls)
}

// fakeClock is a settable now.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (f *fakeClock) now() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return f.t }
func (f *fakeClock) add(d time.Duration) {
	f.mu.Lock()
	f.t = f.t.Add(d)
	f.mu.Unlock()
}

// waitCall waits for one listing and returns "server/owner".
func waitCall(t *testing.T, c *countingSource) string {
	t.Helper()
	select {
	case s := <-c.called:
		return s
	case <-time.After(5 * time.Second):
		t.Fatal("no sync happened")
	}
	return ""
}

// noCall asserts no listing happens for a short while.
func noCall(t *testing.T, c *countingSource) {
	t.Helper()
	select {
	case s := <-c.called:
		t.Fatalf("unexpected sync %s", s)
	case <-time.After(150 * time.Millisecond):
	}
}

// waitIdle waits until no sync of server is running (the call channel fires
// inside Sync, before its result is recorded).
func waitIdle(t *testing.T, s *Scheduler, server string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		st := s.state[server]
		busy := st != nil && (st.running || st.pending)
		s.mu.Unlock()
		if !busy {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("sync still running")
}

func testScheduler(src Source, servers []string, owners []string, clk *fakeClock) (*Scheduler, chan time.Time) {
	s := NewScheduler(src, func() []string { return servers }, func() []string { return owners }, clk.now)
	ticks := make(chan time.Time)
	s.newTicker = func(time.Duration) (<-chan time.Time, func()) { return ticks, func() {} }
	return s, ticks
}

func TestSchedulerSyncsAtStartAndHourly(t *testing.T) {
	setHome(t)
	src := newCountingSource()
	clk := &fakeClock{t: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)}
	s, ticks := testScheduler(src, []string{"forge"}, []string{""}, clk)
	defer s.Close()

	s.Start(context.Background())
	if got := waitCall(t, src); got != "forge/" {
		t.Fatalf("startup sync = %q", got)
	}
	waitIdle(t, s, "forge")

	// A tick within the hour does nothing.
	clk.add(30 * time.Minute)
	ticks <- clk.now()
	noCall(t, src)

	// A tick an hour after the last attempt syncs again.
	clk.add(31 * time.Minute)
	ticks <- clk.now()
	waitCall(t, src)
	waitIdle(t, s, "forge")
	if n := src.count(); n != 2 {
		t.Fatalf("syncs = %d, want 2", n)
	}
	st := s.Status()
	if len(st) != 1 || st[0].Server != "forge" || st[0].LastSync.IsZero() || st[0].LastError != "" {
		t.Fatalf("status = %+v", st)
	}
}

func TestSchedulerTriesNextOwner(t *testing.T) {
	setHome(t)
	src := newCountingSource()
	src.addSkill("iaparc", map[string]string{"SKILL.md": skillMD})
	src.ownerEr["alice"] = mcp.ErrNeedsSignIn
	src.ownerEr["bob"] = mcp.ErrNeedsInput
	clk := &fakeClock{t: time.Now()}
	s, _ := testScheduler(src, []string{"forge"}, []string{"alice", "bob", "carol", "dave"}, clk)
	defer s.Close()

	s.Trigger("forge")
	for _, want := range []string{"forge/alice", "forge/bob", "forge/carol"} {
		if got := waitCall(t, src); got != want {
			t.Fatalf("call = %q, want %q", got, want)
		}
	}
	waitIdle(t, s, "forge")
	noCall(t, src) // dave is never asked: carol succeeded
	st := s.Status()
	if len(st) != 1 || len(st[0].Skills) != 1 || st[0].Skills[0] != "forge-iaparc" || st[0].LastError != "" {
		t.Fatalf("status = %+v", st)
	}
}

func TestSchedulerNoUsableOwnerRecordsError(t *testing.T) {
	setHome(t)
	src := newCountingSource()
	src.ownerEr["alice"] = mcp.ErrNeedsSignIn
	clk := &fakeClock{t: time.Now()}
	s, _ := testScheduler(src, []string{"forge"}, []string{"alice"}, clk)
	defer s.Close()
	s.Trigger("forge")
	waitCall(t, src)
	waitIdle(t, s, "forge")
	if st := s.Status(); st[0].LastError == "" || !st[0].LastSync.IsZero() {
		t.Fatalf("status = %+v", st)
	}
}

func TestSchedulerRemembersUnsupported(t *testing.T) {
	setHome(t)
	src := newCountingSource()
	src.listErr = mcp.ErrSkillsUnsupported
	clk := &fakeClock{t: time.Now()}
	s, ticks := testScheduler(src, []string{"forge"}, []string{""}, clk)
	defer s.Close()

	s.Start(context.Background())
	waitCall(t, src)
	waitIdle(t, s, "forge")

	clk.add(2 * time.Hour)
	ticks <- clk.now()
	s.Trigger("forge")
	noCall(t, src)
	if _, err := s.SyncNow(context.Background(), "forge", ""); !errors.Is(err, mcp.ErrSkillsUnsupported) {
		t.Fatalf("SyncNow err = %v", err)
	}
	noCall(t, src)
	if st := s.Status(); !st[0].Unsupported {
		t.Fatalf("status = %+v", st)
	}

	s.Reset()
	if st := s.Status(); st[0].Unsupported {
		t.Fatalf("status after Reset = %+v", st)
	}
	ticks <- clk.now()
	waitCall(t, src)
	if n := src.count(); n != 2 {
		t.Fatalf("listings = %d, want 2", n)
	}
}

func TestSchedulerTriggerDoesNotStack(t *testing.T) {
	setHome(t)
	src := newCountingSource()
	block := make(chan struct{})
	gate := &gatedSource{countingSource: src, block: block}
	clk := &fakeClock{t: time.Now()}
	s, _ := testScheduler(gate, []string{"forge"}, []string{""}, clk)
	defer s.Close()

	s.Trigger("forge")
	waitEntered(t, gate)
	for i := 0; i < 5; i++ {
		s.Trigger("forge")
	}
	close(block)
	waitIdle(t, s, "forge")
	// The running sync plus exactly one pending re-run.
	if n := src.count(); n != 2 {
		t.Fatalf("listings = %d, want 2", n)
	}
}

// gatedSource blocks every listing until block is closed.
type gatedSource struct {
	*countingSource
	block   chan struct{}
	entered sync.Once
	in      chan struct{}
	inOnce  sync.Once
}

func (g *gatedSource) init() { g.inOnce.Do(func() { g.in = make(chan struct{}) }) }

func (g *gatedSource) ListSkills(ctx context.Context, server, owner string) ([]mcp.ServerSkill, error) {
	g.init()
	g.entered.Do(func() { close(g.in) })
	<-g.block
	return g.countingSource.ListSkills(ctx, server, owner)
}

func waitEntered(t *testing.T, g *gatedSource) {
	t.Helper()
	g.init()
	select {
	case <-g.in:
	case <-time.After(5 * time.Second):
		t.Fatal("sync never started")
	}
}

func TestSyncFailureKeepsCache(t *testing.T) {
	setHome(t)
	src := newCountingSource()
	src.addSkill("iaparc", map[string]string{"SKILL.md": skillMD})
	clk := &fakeClock{t: time.Now()}
	s, _ := testScheduler(src, []string{"forge"}, []string{""}, clk)
	defer s.Close()

	if _, err := s.SyncNow(context.Background(), "forge", ""); err != nil {
		t.Fatal(err)
	}
	waitCall(t, src)
	src.mu.Lock()
	src.ownerEr[""] = errors.New("boom")
	src.mu.Unlock()
	if _, err := s.SyncNow(context.Background(), "forge", ""); err == nil {
		t.Fatal("want error")
	}
	if _, err := os.Stat(filepath.Join(ServerDir("forge"), "forge-iaparc", "SKILL.md")); err != nil {
		t.Fatalf("cache lost: %v", err)
	}
	st := s.Status()
	if st[0].LastError == "" || len(st[0].Skills) != 1 || st[0].LastSync.IsZero() {
		t.Fatalf("status = %+v", st)
	}
}

func TestSchedulerSyncNowUnknownServer(t *testing.T) {
	setHome(t)
	s, _ := testScheduler(newCountingSource(), []string{"forge"}, []string{""}, &fakeClock{t: time.Now()})
	defer s.Close()
	if _, err := s.SyncNow(context.Background(), "nope", ""); !errors.Is(err, ErrUnknownServer) {
		t.Fatalf("err = %v", err)
	}
}

func TestEnsureDirs(t *testing.T) {
	setHome(t)
	s, _ := testScheduler(newCountingSource(), []string{"forge", "docs"}, []string{""}, &fakeClock{t: time.Now()})
	defer s.Close()
	s.EnsureDirs()
	for _, srv := range []string{"forge", "docs"} {
		info, err := os.Stat(ServerDir(srv))
		if err != nil || !info.IsDir() {
			t.Fatalf("%s: %v", srv, err)
		}
		if ents, _ := os.ReadDir(ServerDir(srv)); len(ents) != 0 {
			t.Fatalf("%s not empty", srv)
		}
	}
}

// A user without a credential syncing by hand must not change what everybody
// sees, nor push back the background schedule.
func TestSyncNowWithoutCredentialLeavesSharedState(t *testing.T) {
	setHome(t)
	src := newCountingSource()
	src.ownerEr["bob"] = mcp.ErrNeedsSignIn
	clk := &fakeClock{t: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)}
	s, ticks := testScheduler(src, []string{"forge"}, []string{"alice"}, clk)
	defer s.Close()

	s.Start(context.Background())
	waitCall(t, src)
	waitIdle(t, s, "forge")
	before := s.Status()

	clk.add(50 * time.Minute)
	if _, err := s.SyncNow(context.Background(), "forge", "bob"); !errors.Is(err, mcp.ErrNeedsSignIn) {
		t.Fatalf("SyncNow err = %v", err)
	}
	waitCall(t, src)
	if after := s.Status(); after[0].LastError != "" || !after[0].LastSync.Equal(before[0].LastSync) {
		t.Fatalf("status changed: before %+v after %+v", before, after)
	}

	// Due an hour after the background attempt, not after bob's.
	clk.add(10 * time.Minute)
	ticks <- clk.now()
	if got := waitCall(t, src); got != "forge/alice" {
		t.Fatalf("scheduled sync = %q", got)
	}
}

// With no candidate owner yet, the next tick tries again (no hour wait) and
// the status says why, not "sign in".
func TestSchedulerNoOwnerRetriesNextTick(t *testing.T) {
	setHome(t)
	src := newCountingSource()
	clk := &fakeClock{t: time.Now()}
	var mu sync.Mutex
	var owners []string
	s := NewScheduler(src, func() []string { return []string{"forge"} },
		func() []string { mu.Lock(); defer mu.Unlock(); return owners }, clk.now)
	ticks := make(chan time.Time)
	s.newTicker = func(time.Duration) (<-chan time.Time, func()) { return ticks, func() {} }
	defer s.Close()

	s.Start(context.Background())
	deadline := time.Now().Add(5 * time.Second)
	for s.Status()[0].LastError == "" {
		if time.Now().After(deadline) {
			t.Fatal("no status recorded")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := s.Status()[0].LastError; got != "No user has a credential for this server yet" {
		t.Fatalf("LastError = %q", got)
	}
	waitIdle(t, s, "forge")
	noCall(t, src)

	mu.Lock()
	owners = []string{"alice"}
	mu.Unlock()
	clk.add(time.Minute)
	ticks <- clk.now()
	if got := waitCall(t, src); got != "forge/alice" {
		t.Fatalf("sync = %q", got)
	}
}

// A server not in the MCP pool yet (the CLI/TUI build their instance after
// the scheduler could run) is retried at the next tick, not an hour later,
// with a fixed status text.
func TestSchedulerServerNotPooledRetriesNextTick(t *testing.T) {
	setHome(t)
	src := newCountingSource()
	src.ownerEr[""] = fmt.Errorf("wrapped: %w", mcp.ErrServerNotPooled)
	clk := &fakeClock{t: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)}
	s, ticks := testScheduler(src, []string{"forge"}, []string{""}, clk)
	defer s.Close()

	s.Start(context.Background())
	waitCall(t, src)
	waitIdle(t, s, "forge")
	if got := s.Status()[0].LastError; got != "The server is not loaded yet" {
		t.Fatalf("LastError = %q", got)
	}

	src.mu.Lock()
	delete(src.ownerEr, "")
	src.mu.Unlock()
	clk.add(time.Minute)
	ticks <- clk.now()
	if got := waitCall(t, src); got != "forge/" {
		t.Fatalf("sync = %q", got)
	}
	waitIdle(t, s, "forge")
	if st := s.Status()[0]; st.LastError != "" || st.LastSync.IsZero() {
		t.Fatalf("status = %+v", st)
	}
}

// Two server names that map to the same cache dir would share one cache: the
// first in sorted order is kept, the others are skipped.
func TestDistinctServers(t *testing.T) {
	got := DistinctServers([]string{"forge", "docs", "Forge", "forge!", "for ge"})
	if want := []string{"Forge", "docs", "for ge"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("DistinctServers = %v, want %v", got, want)
	}
}

func TestSchedulerSkipsCollidingServers(t *testing.T) {
	setHome(t)
	s, _ := testScheduler(newCountingSource(), []string{"forge", "Forge"}, []string{""}, &fakeClock{t: time.Now()})
	defer s.Close()
	st := s.Status()
	if len(st) != 1 || st[0].Server != "Forge" {
		t.Fatalf("Status = %+v", st)
	}
	if _, err := s.SyncNow(context.Background(), "forge", ""); !errors.Is(err, ErrUnknownServer) {
		t.Fatalf("SyncNow(skipped) err = %v", err)
	}
}

// A sync that worked but could not verify a skill says so; the cached copy
// stays; the next clean sync clears the text. Background and manual syncs
// record it the same way.
func TestSchedulerReportsUnverifiedSkills(t *testing.T) {
	setHome(t)
	src := newCountingSource()
	src.addSkill("iaparc", map[string]string{"SKILL.md": skillMD, "doc.md": "v1\n"})
	clk := &fakeClock{t: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)}
	s, ticks := testScheduler(src, []string{"forge"}, []string{""}, clk)
	defer s.Close()

	s.Start(context.Background())
	waitCall(t, src)
	waitIdle(t, s, "forge")
	doc := filepath.Join(ServerDir("forge"), "forge-iaparc", "doc.md")

	// Tamper: the manifest announces v2, the server serves other bytes.
	src.fakeSource.mu.Lock()
	src.files["skill://iaparc/doc.md"] = []byte("vX\n")
	for i := range src.skills[0].Resources {
		if src.skills[0].Resources[i].URI == "skill://iaparc/doc.md" {
			src.skills[0].Resources[i].Digest = digestOf([]byte("v2\n"))
		}
	}
	src.fakeSource.mu.Unlock()

	const want = "1 skill could not be verified; previous copy kept"
	clk.add(time.Hour)
	ticks <- clk.now()
	waitCall(t, src)
	waitIdle(t, s, "forge")
	st := s.Status()
	if st[0].LastError != want {
		t.Fatalf("background status = %+v", st[0])
	}
	if !st[0].LastSync.Equal(clk.now()) {
		t.Fatalf("last_sync = %v, want %v (the listing worked)", st[0].LastSync, clk.now())
	}
	if got := readFile(t, doc); got != "v1\n" {
		t.Fatalf("cached file changed: %q", got)
	}

	// A manual sync records the same.
	s.mu.Lock()
	s.state["forge"].lastError = ""
	s.mu.Unlock()
	res, err := s.SyncNow(context.Background(), "forge", "")
	if err != nil || res.Unverified != 1 {
		t.Fatalf("SyncNow res = %+v, err = %v", res, err)
	}
	if st := s.Status(); st[0].LastError != want {
		t.Fatalf("manual status = %+v", st[0])
	}

	// Clean again: the text is cleared.
	src.fakeSource.mu.Lock()
	src.files["skill://iaparc/doc.md"] = []byte("v2\n")
	src.fakeSource.mu.Unlock()
	if _, err := s.SyncNow(context.Background(), "forge", ""); err != nil {
		t.Fatal(err)
	}
	if st := s.Status(); st[0].LastError != "" {
		t.Fatalf("status after clean sync = %+v", st[0])
	}
	if got := readFile(t, doc); got != "v2\n" {
		t.Fatalf("doc.md = %q", got)
	}
}

func TestUnverifiedStatusText(t *testing.T) {
	if got := unverifiedStatus(1); got != "1 skill could not be verified; previous copy kept" {
		t.Fatal(got)
	}
	if got := unverifiedStatus(3); got != "3 skills could not be verified; previous copy kept" {
		t.Fatal(got)
	}
}
