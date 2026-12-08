package compress

import (
	"context"
	"fmt"
	"iter"
	"strings"
	"sync/atomic"
	"testing"

	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"

	"github.com/blouargant/omnis/core/events"
)

// session simulates the history ADK keeps: it only ever grows, and each model
// call gets a fresh copy of it (ADK clones contents per request).
type session struct{ history []*genai.Content }

func (s *session) step(i int) {
	name := fmt.Sprintf("tool%d", i)
	s.history = append(s.history,
		&genai.Content{Role: "model", Parts: []*genai.Part{{FunctionCall: &genai.FunctionCall{Name: name, Args: map[string]any{"n": i}}}}},
		&genai.Content{Role: "user", Parts: []*genai.Part{{FunctionResponse: &genai.FunctionResponse{Name: name, Response: map[string]any{"result": strings.Repeat(fmt.Sprintf("line %d of output. ", i), 120)}}}}},
	)
}

func (s *session) request() *model.LLMRequest {
	return &model.LLMRequest{Contents: cloneContents(s.history)}
}

func newSession() *session {
	return &session{history: []*genai.Content{text("user", "the goal: build the plan"), text("model", "on it")}}
}

// isPrefix reports whether every content of a is, in order, the start of b.
func isPrefix(a, b []*genai.Content) bool {
	if len(a) > len(b) {
		return false
	}
	for i := range a {
		if contentHash(a[i]) != contentHash(b[i]) {
			return false
		}
	}
	return true
}

// Before the checkpoint, every call past the trigger was compacted again from
// the full history, with a new summary (one model call each) and a request
// whose start changed every time, so the provider's prompt cache missed.
func TestCompactionIsReusedAcrossCalls(t *testing.T) {
	llm := &countingLLM{summary: "## Goal\nbuild the plan"}
	cfg := Config{WindowTokens: 30_000, LLM: llm, KeepRecentTokens: 3_000}
	cfg.applyDefaults()
	m := newManager(cfg)
	s := newSession()

	const steps = 120
	var prev []*genai.Content
	stable, compactions := 0, 0
	for i := range steps {
		s.step(i)
		req := s.request()
		if _, err := m.compressOnce(context.Background(), "u", "s", req); err != nil {
			t.Fatal(err)
		}
		if got := CountContents(req.Contents); got >= m.hardLimit() {
			t.Fatalf("step %d: request at %d tokens, over the hard limit %d", i, got, m.hardLimit())
		}
		if prev != nil {
			// All but the trailing content of the previous request (a later
			// call may legitimately differ only there) must start this one.
			if isPrefix(prev[:len(prev)-1], req.Contents) {
				stable++
			} else {
				compactions++
			}
		}
		prev = req.Contents
	}
	if n := int(llm.calls.Load()); n > 6 {
		t.Errorf("%d summaries over %d calls, want a handful (one per real compaction)", n, steps)
	}
	if compactions > 10 {
		t.Errorf("the request start changed on %d of %d calls, want only at compactions", compactions, steps-1)
	}
	if CountContents(s.history) < 3*m.hardLimit() {
		t.Fatalf("test setup: history (%d tokens) never grew well past the window", CountContents(s.history))
	}
	t.Logf("%d stable calls, %d compactions, %d summaries, history %d tokens", stable, compactions, llm.calls.Load(), CountContents(s.history))
}

// A history that no longer starts with what the checkpoint replaced (a
// rewind, an edited turn) must not get the old summary.
func TestCheckpointDroppedWhenHistoryChanges(t *testing.T) {
	llm := &countingLLM{summary: "## Goal\nold work"}
	cfg := Config{WindowTokens: 20_000, LLM: llm, KeepRecentTokens: 2_000}
	cfg.applyDefaults()
	m := newManager(cfg)
	s := newSession()
	for i := range 60 {
		s.step(i)
		_, _ = m.compressOnce(context.Background(), "u", "s", s.request())
	}
	st := m.state("u", "s")
	if st.ckpt == nil {
		t.Fatal("no checkpoint after the history passed the window")
	}
	// Rewind to before most of what the checkpoint covers, then edit a turn.
	s.history = s.history[:4]
	s.history[2] = text("model", "a different answer")
	req := s.request()
	_, _ = m.compressOnce(context.Background(), "u", "s", req)
	if st.ckpt != nil {
		t.Fatal("checkpoint kept for a history it does not match")
	}
	for _, c := range req.Contents {
		for _, p := range c.Parts {
			if strings.Contains(p.Text, "Compressed history") {
				t.Fatal("the rewound request still carries the old summary")
			}
		}
	}
}

// The stored replacement must not change when a later pass or callback edits
// the request that carried it.
func TestCheckpointReplacementIsNotShared(t *testing.T) {
	llm := &countingLLM{summary: "## Goal\nx"}
	cfg := Config{WindowTokens: 20_000, LLM: llm, KeepRecentTokens: 2_000}
	cfg.applyDefaults()
	m := newManager(cfg)
	s := newSession()
	var req *model.LLMRequest
	for i := range 60 {
		s.step(i)
		req = s.request()
		_, _ = m.compressOnce(context.Background(), "u", "s", req)
	}
	st := m.state("u", "s")
	before := contentHashes(st.ckpt.replacement)
	req.Contents[0].Parts = append(req.Contents[0].Parts, &genai.Part{Text: "a reminder appended by a callback"})
	if after := contentHashes(st.ckpt.replacement); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatal("editing a request changed the stored replacement")
	}
}

// A summary is a model call: it must be reported like one.
func TestSummaryCallsAreReported(t *testing.T) {
	llm := &usageLLM{}
	bus := events.NewBus()
	var seen atomic.Int32
	bus.On(events.EventAfterModel, func(_ string, p map[string]any) {
		if p["agent"] == SummaryAgent {
			seen.Add(1)
		}
	})
	cfg := Config{WindowTokens: 20_000, LLM: llm, KeepRecentTokens: 2_000, EventBus: bus}
	cfg.applyDefaults()
	m := newManager(cfg)
	s := newSession()
	for i := range 60 {
		s.step(i)
		_, _ = m.compressOnce(context.Background(), "u", "s", s.request())
	}
	if llm.calls.Load() == 0 {
		t.Fatal("test setup: no summary was made")
	}
	if seen.Load() != llm.calls.Load() {
		t.Fatalf("%d summaries reported, want %d", seen.Load(), llm.calls.Load())
	}
}

type usageLLM struct{ calls atomic.Int32 }

func (u *usageLLM) Name() string { return "usage" }

func (u *usageLLM) GenerateContent(_ context.Context, _ *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	u.calls.Add(1)
	return func(yield func(*model.LLMResponse, error) bool) {
		yield(&model.LLMResponse{
			Content:       &genai.Content{Role: "model", Parts: []*genai.Part{{Text: "## Goal\nx"}}},
			UsageMetadata: &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 1000, CandidatesTokenCount: 50},
		}, nil)
	}
}
