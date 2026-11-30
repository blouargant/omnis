package mcp

import (
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"google.golang.org/adk/v2/tool"
	"google.golang.org/genai"

	"github.com/blouargant/omnis/core/adk"
)

type fakeTool struct {
	tool.Tool
	decl *genai.FunctionDeclaration
}

func (f fakeTool) Declaration() *genai.FunctionDeclaration { return f.decl }

type fakeToolset struct {
	calls int
	tools []tool.Tool
	err   error
}

func (f *fakeToolset) Name() string { return "fake" }
func (f *fakeToolset) Tools(adk.ReadonlyContext) ([]tool.Tool, error) {
	f.calls++
	return f.tools, f.err
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newTestCached(inner *fakeToolset) (*CachedToolset, *clock) {
	c := newCachedToolset("srv", inner)
	clk := &clock{t: time.Unix(1000, 0)}
	c.now = clk.now
	return c, clk
}

func TestCachedToolsetListsOnce(t *testing.T) {
	in := &fakeToolset{tools: []tool.Tool{fakeTool{}}}
	c, _ := newTestCached(in)
	a, _ := c.Tools(nil)
	b, err := c.Tools(nil)
	if err != nil || in.calls != 1 || len(a) != 1 || len(b) != 1 {
		t.Fatalf("calls=%d len=%d/%d err=%v", in.calls, len(a), len(b), err)
	}
	if !c.Listed() || c.Name() != "srv" {
		t.Fatal("Listed/Name")
	}
}

func TestCachedToolsetTTL(t *testing.T) {
	in := &fakeToolset{}
	c, clk := newTestCached(in)
	c.Tools(nil)
	clk.t = clk.t.Add(5*time.Minute + time.Second)
	c.Tools(nil)
	if in.calls != 2 {
		t.Fatalf("calls=%d", in.calls)
	}
}

func TestCachedToolsetInvalidate(t *testing.T) {
	in := &fakeToolset{}
	c, _ := newTestCached(in)
	c.Tools(nil)
	c.Invalidate()
	c.Tools(nil)
	if in.calls != 2 {
		t.Fatalf("calls=%d", in.calls)
	}
}

func TestCachedToolsetErrorKeepsLastGood(t *testing.T) {
	in := &fakeToolset{tools: []tool.Tool{fakeTool{}}}
	c, _ := newTestCached(in)
	c.Tools(nil)
	in.err = errors.New("boom")
	c.Invalidate()
	got, err := c.Tools(nil)
	if err != nil || len(got) != 1 || !c.Listed() {
		t.Fatalf("got=%d err=%v", len(got), err)
	}
}

func TestCachedToolsetErrorNoListYet(t *testing.T) {
	in := &fakeToolset{err: errors.New("boom")}
	c, _ := newTestCached(in)
	got, err := c.Tools(nil)
	if err != nil || len(got) != 0 || c.Listed() {
		t.Fatalf("got=%d err=%v listed=%v", len(got), err, c.Listed())
	}
}

func TestCachedToolsetBackoff(t *testing.T) {
	in := &fakeToolset{err: errors.New("boom")}
	c, clk := newTestCached(in)
	t0 := clk.t
	c.Tools(nil)
	for _, d := range []time.Duration{time.Second, 4 * time.Second} {
		clk.t = t0.Add(d)
		c.Tools(nil)
	}
	if in.calls != 1 {
		t.Fatalf("calls=%d, want 1", in.calls)
	}
	clk.t = t0.Add(5 * time.Second)
	c.Tools(nil)
	if in.calls != 2 {
		t.Fatalf("calls=%d, want 2", in.calls)
	}
	clk.t = t0.Add(5*time.Second + 9*time.Second)
	c.Tools(nil)
	if in.calls != 2 {
		t.Fatalf("calls=%d, want 2 (retry at +10s)", in.calls)
	}
	clk.t = t0.Add(15 * time.Second)
	c.Tools(nil)
	if in.calls != 3 {
		t.Fatalf("calls=%d, want 3", in.calls)
	}
	// Drive to the cap.
	for i := 0; i < 20; i++ {
		clk.t = clk.t.Add(time.Hour)
		c.Tools(nil)
	}
	before := in.calls
	last := clk.t
	clk.t = last.Add(5*time.Minute - time.Second)
	c.Tools(nil)
	if in.calls != before {
		t.Fatal("retried before the 5 min cap")
	}
	clk.t = last.Add(5 * time.Minute)
	c.Tools(nil)
	if in.calls != before+1 {
		t.Fatalf("calls=%d, want %d", in.calls, before+1)
	}
}

func TestCachedToolsetEstimatedTokens(t *testing.T) {
	d1 := &genai.FunctionDeclaration{Name: "a", Description: "first tool"}
	d2 := &genai.FunctionDeclaration{Name: "b", Description: "second tool, longer"}
	in := &fakeToolset{tools: []tool.Tool{fakeTool{decl: d1}, fakeTool{decl: d2}, fakeTool{}}}
	c, _ := newTestCached(in)
	c.Tools(nil)
	want := 0
	for _, d := range []*genai.FunctionDeclaration{d1, d2} {
		b, _ := json.Marshal(d)
		want += len(b) / 4
	}
	if got := c.EstimatedTokens(); got != want || got == 0 {
		t.Fatalf("got %d want %d", got, want)
	}
}

type blockingToolset struct {
	entered chan struct{}
	release chan struct{}
	calls   int
	mu      sync.Mutex
	tools   []tool.Tool
}

func (b *blockingToolset) Name() string { return "blocking" }
func (b *blockingToolset) Tools(adk.ReadonlyContext) ([]tool.Tool, error) {
	b.mu.Lock()
	b.calls++
	b.mu.Unlock()
	b.entered <- struct{}{}
	<-b.release
	return b.tools, nil
}

func TestCachedToolsetAccessorsDoNotBlockOnListing(t *testing.T) {
	d := &genai.FunctionDeclaration{Name: "a", Description: "x"}
	in := &blockingToolset{entered: make(chan struct{}), release: make(chan struct{}), tools: []tool.Tool{fakeTool{decl: d}}}
	c := newCachedToolset("srv", in)
	done := make(chan struct{})
	go func() { c.Tools(nil); close(done) }()
	<-in.entered // first listing is now blocked

	fin := make(chan struct{})
	go func() { _ = c.Listed(); _ = c.EstimatedTokens(); close(fin) }()
	select {
	case <-fin:
	case <-time.After(2 * time.Second):
		t.Fatal("accessors blocked behind an in-flight listing")
	}

	c.Invalidate() // during the listing
	in.release <- struct{}{}
	<-done
	if !c.Listed() {
		t.Fatal("not listed")
	}
	go func() { c.Tools(nil) }()
	<-in.entered // re-lists because of the mid-listing invalidation
	in.release <- struct{}{}
	in.mu.Lock()
	defer in.mu.Unlock()
	if in.calls != 2 {
		t.Fatalf("calls=%d, want 2", in.calls)
	}
}

func TestCachedToolsetCachedCallerDoesNotWaitForRefresh(t *testing.T) {
	in := &blockingToolset{entered: make(chan struct{}), release: make(chan struct{}), tools: []tool.Tool{fakeTool{}}}
	c := newCachedToolset("srv", in)
	go func() { c.Tools(nil) }()
	<-in.entered
	in.release <- struct{}{}
	for !c.Listed() {
		time.Sleep(time.Millisecond)
	}
	c.Invalidate()
	go func() { c.Tools(nil) }() // starts the refresh, blocks
	<-in.entered
	got := make(chan int)
	go func() { l, _ := c.Tools(nil); got <- len(l) }()
	select {
	case n := <-got:
		if n != 1 {
			t.Fatalf("len=%d", n)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("caller with a cached list waited for the refresh")
	}
	in.release <- struct{}{}
}
