package agent

import (
	"context"
	"iter"
	"strings"
	"sync"
	"testing"

	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"

	"github.com/blouargant/omnis/core/events"
)

type fakeStopLLM struct {
	reply string
	usage *genai.GenerateContentResponseUsageMetadata
}

func (f *fakeStopLLM) Name() string { return "fake-stop" }
func (f *fakeStopLLM) GenerateContent(ctx context.Context, req *model.LLMRequest, stream bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		yield(&model.LLMResponse{
			Content:       &genai.Content{Role: "model", Parts: []*genai.Part{{Text: f.reply}}},
			UsageMetadata: f.usage,
		}, nil)
	}
}

func TestParseStopVerdict(t *testing.T) {
	if s, r := parseStopVerdict("STOPPED: asked to continue"); !s || r != "asked to continue" {
		t.Fatalf("got %v %q", s, r)
	}
	if s, r := parseStopVerdict("FINISHED: final answer given"); s || r != "final answer given" {
		t.Fatalf("got %v %q", s, r)
	}
	if s, r := parseStopVerdict("blah"); s || r != "" {
		t.Fatalf("garbage: got %v %q", s, r)
	}
	if s, _ := parseStopVerdict("FINISHED: agent stopped on a missing credential"); s {
		t.Fatal("FINISHED line mentioning stopped must be false")
	}
	if s, r := parseStopVerdict("**STOPPED**: asked to continue"); !s || r != "asked to continue" {
		t.Fatalf("markdown: got %v %q", s, r)
	}
	for _, in := range []string{"Verdict: STOPPED: x", "The agent finished.\nSTOPPED: no", "UNSTOPPED"} {
		if s, r := parseStopVerdict(in); s || r != "" {
			t.Fatalf("%q: want no verdict, got %v %q", in, s, r)
		}
	}
}

func TestStopJudgeRequestHasNoReasoning(t *testing.T) {
	long := "START" + strings.Repeat("x", goalTranscriptCap*2) + "THE-END"
	req := buildStopJudgeRequest("do the thing", long)
	tc := req.Config.ThinkingConfig
	if tc == nil || tc.ThinkingBudget == nil || *tc.ThinkingBudget != 0 {
		t.Fatalf("want ThinkingBudget 0, got %+v", tc)
	}
	txt := req.Contents[0].Parts[0].Text
	if !strings.Contains(txt, "do the thing") || !strings.Contains(txt, "THE-END") || strings.Contains(txt, "START") {
		t.Fatal("task must be present and text capped keeping the tail")
	}
}

func TestStopJudgePromptCoversStopsAndBlockers(t *testing.T) {
	p := strings.ToLower(stopJudgeSystemPrompt)
	for _, w := range []string{"permission", "non-blocking", "announc", "milestone", "stopped", "finished",
		"blocker", "right or wrong", "any language", "could still do", "not whether its result is correct", "optional offer"} {
		if !strings.Contains(p, w) {
			t.Errorf("prompt lacks %q", w)
		}
	}
}

func stopTestManager(t *testing.T, mdl model.LLM) (*Manager, *[]map[string]any) {
	t.Helper()
	bus := events.NewBus()
	var mu sync.Mutex
	var got []map[string]any
	bus.Subscribe(events.EventAfterModel, func(_ string, p map[string]any) {
		mu.Lock()
		got = append(got, p)
		mu.Unlock()
	})
	m := NewManager(&Infrastructure{Bus: bus}, newTestInstance(1))
	old := stopJudgeModel
	stopJudgeModel = func(context.Context, *Manager, *Instance) (model.LLM, error) { return mdl, nil }
	t.Cleanup(func() { stopJudgeModel = old })
	return m, &got
}

func TestJudgeStopEmitsUsage(t *testing.T) {
	m, got := stopTestManager(t, &fakeStopLLM{
		reply: "STOPPED: asks to continue",
		usage: &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 10, CandidatesTokenCount: 3, TotalTokenCount: 13},
	})
	stopped, reason, ok := m.JudgeStop(context.Background(), "s1", "task", "shall I continue?")
	if !ok || !stopped || reason != "asks to continue" {
		t.Fatalf("got %v %q %v", stopped, reason, ok)
	}
	if len(*got) != 1 || (*got)[0]["agent"] != StopJudgeAgent {
		t.Fatalf("want one after_model event for %s, got %v", StopJudgeAgent, *got)
	}
}

func TestJudgeStopDoesNotPin(t *testing.T) {
	m, _ := stopTestManager(t, &fakeStopLLM{reply: "FINISHED: done"})
	before := m.Generations()[1]
	stopped, _, ok := m.JudgeStop(context.Background(), "unknown", "task", "done")
	if !ok || stopped {
		t.Fatalf("got stopped=%v ok=%v", stopped, ok)
	}
	if after := m.Generations()[1]; after != before {
		t.Fatalf("refcount changed %d -> %d", before, after)
	}
}
