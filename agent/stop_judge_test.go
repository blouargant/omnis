package agent

import (
	"context"
	"errors"
	"iter"
	"path/filepath"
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
	old := stopJudgeModelFn
	stopJudgeModelFn = func(context.Context, *Manager, *Instance) (model.LLM, error) { return mdl, nil }
	t.Cleanup(func() { stopJudgeModelFn = old })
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

type errStopLLM struct{}

func (errStopLLM) Name() string { return "err-stop" }
func (errStopLLM) GenerateContent(context.Context, *model.LLMRequest, bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) { yield(nil, errors.New("boom 503")) }
}

func TestJudgeStopSurfacesModelErrors(t *testing.T) {
	m, _ := stopTestManager(t, errStopLLM{})
	_, reason, ok := m.JudgeStop(context.Background(), "s1", "task", "text")
	if ok || !strings.Contains(reason, "boom 503") {
		t.Fatalf("want ok=false with the error, got ok=%v reason=%q", ok, reason)
	}
	old := stopJudgeModelFn
	stopJudgeModelFn = func(context.Context, *Manager, *Instance) (model.LLM, error) { return nil, errors.New("no key") }
	t.Cleanup(func() { stopJudgeModelFn = old })
	_, reason, ok = m.JudgeStop(context.Background(), "s1", "task", "text")
	if ok || !strings.Contains(reason, "no key") {
		t.Fatalf("build error: ok=%v reason=%q", ok, reason)
	}
}

func TestStopJudgeModelRefResolution(t *testing.T) {
	dir := t.TempDir()
	setupAgentsRegistry(t, dir, []AgentEntry{{Name: "leader", ModelRef: "default"}})
	path := filepath.Join(dir, "agent.json")
	write := func(agents string) { mustWrite(t, path, []byte(agents)) }
	mustWrite(t, filepath.Join(dir, "models.json"), []byte(`{
  "providers": {"compat": {"kind": "openai_compat", "base_url": "http://x/v1"}},
  "models": {"default": {"provider_ref": "compat", "model": "m"}, "premium": {"provider_ref": "compat", "model": "p"}},
  "stop_judge_model_ref": "Premium"
}`))
	resolve := func() RuntimeSettings {
		s, err := ResolveRuntimeSettings(Options{ConfigPath: path, ConfigPathStrict: true})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	t.Setenv("OMNIS_STOP_JUDGE_MODEL_REF", "")
	write(`{"agents": ["leader"]}`)
	if got := resolve().StopJudgeModelRef; got != "premium" {
		t.Fatalf("models.json: got %q", got)
	}
	write(`{"agents": ["leader"], "stop_judge_model_ref": "default"}`)
	if got := resolve().StopJudgeModelRef; got != "default" {
		t.Fatalf("agents.json: got %q", got)
	}
	t.Setenv("OMNIS_STOP_JUDGE_MODEL_REF", "premium")
	if got := resolve().StopJudgeModelRef; got != "premium" {
		t.Fatalf("env: got %q", got)
	}
	t.Setenv("OMNIS_STOP_JUDGE_MODEL_REF", "nope")
	s := resolve()
	warned := false
	for _, w := range s.ConfigWarnings {
		if strings.Contains(w, "stop_judge_model_ref") && strings.Contains(w, "nope") {
			warned = true
		}
	}
	if !warned {
		t.Fatalf("unknown ref must warn, got %v", s.ConfigWarnings)
	}
}

func TestManagerStopJudgeModelUsesNamedRef(t *testing.T) {
	m := NewManager(&Infrastructure{}, newTestInstance(1))
	inst := &Instance{Settings: RuntimeSettings{StopJudgeModelRef: "ghost"}}
	// An unknown ref must not error out of the resolver itself: it falls back
	// to evalModel (which here fails on the empty leader config, not on "ghost").
	_, err := m.stopJudgeModel(context.Background(), inst)
	if err != nil && strings.Contains(err.Error(), "ghost") {
		t.Fatalf("unknown ref must fall back, got %v", err)
	}
}
