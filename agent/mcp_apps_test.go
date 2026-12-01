package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/genai"

	"github.com/blouargant/omnis/core/adk"
	"github.com/blouargant/omnis/core/permissions"
	"github.com/blouargant/omnis/internal/askuser"
	"github.com/blouargant/omnis/internal/hooks"
	"github.com/blouargant/omnis/internal/hookstate"
)

// appFixture is a Manager whose default squad holds a real permission gate and
// whose ask-user registry answers every card with `answer` (recording it).
type appFixture struct {
	m      *Manager
	infra  *Infrastructure
	gate   *permissions.Gate
	modes  *permissions.ModeStore
	judged int

	mu     sync.Mutex
	asked  []askuser.Question
	answer string
}

func (f *appFixture) questions() []askuser.Question {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]askuser.Question(nil), f.asked...)
}

func newAppFixture(t *testing.T, perms string) *appFixture {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "permissions.json")
	if err := os.WriteFile(path, []byte(perms), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := permissions.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	f := &appFixture{answer: choiceDeny}
	var reg *askuser.Registry
	reg = askuser.NewRegistry(askuser.WithNotify(func(q askuser.Question) {
		f.mu.Lock()
		f.asked = append(f.asked, q)
		ans := f.answer
		f.mu.Unlock()
		go func() { _ = reg.Resolve(q.SessionID, q.ID, askuser.Answer{Selected: []string{ans}}) }()
	}))
	f.modes = permissions.NewModeStore()
	gate, err := permissions.NewGate(permissions.PluginConfig{
		Source:      &permissions.Static{C: cfg},
		Asker:       NewAskUserPermissionAsker(reg),
		Modes:       f.modes,
		SessionFunc: realSessionID,
		AutoJudge: func(adk.ToolContext, string, map[string]any, string, string, *permissions.ToolAnnotations) (permissions.AutoVerdict, error) {
			f.judged++
			return permissions.AutoVerdict{Allow: true}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.gate = gate
	f.infra = &Infrastructure{
		AskUserRegistry: reg,
		PermModes:       f.modes,
		HookState:       hookstate.New(),
		AppContext:      NewAppContextStore(),
	}
	inst := &Instance{Generation: 1, DefaultName: DefaultSquadName, Squads: map[string]*SquadInstance{
		DefaultSquadName: {Name: DefaultSquadName, PermGate: gate, PermSource: gate.Source},
	}}
	f.m = NewManager(f.infra, inst)
	return f
}

func setNotDestructive(t *testing.T, destructive bool) {
	t.Helper()
	old := appToolDestructive
	appToolDestructive = func(*Manager, string, string) bool { return destructive }
	t.Cleanup(func() { appToolDestructive = old })
}

func TestAppCallDenyRuleRefuses(t *testing.T) {
	setNotDestructive(t, false)
	f := newAppFixture(t, `{"permissions":{"deny":["mcp__srv__t"]}}`)
	ok, reason := f.m.CheckAppToolCall(context.Background(), "s1", "srv", "t", nil)
	if ok || reason == "" {
		t.Fatalf("deny rule: ok=%v reason=%q", ok, reason)
	}
	if n := len(f.questions()); n != 0 {
		t.Fatalf("a denied call must not ask, got %d cards", n)
	}
}

func TestAppCallAskShowsCard(t *testing.T) {
	setNotDestructive(t, false)
	f := newAppFixture(t, `{"permissions":{}}`)
	f.answer = choiceOnce
	ok, _ := f.m.CheckAppToolCall(context.Background(), "s1", "srv", "t", map[string]any{"q": "x"})
	if !ok {
		t.Fatal("approved card must allow the call")
	}
	qs := f.questions()
	if len(qs) != 1 {
		t.Fatalf("want 1 card, got %d", len(qs))
	}
	q := qs[0]
	if q.SessionID != "s1" || len(q.Choices) != 5 || q.Choices[0] != choiceDeny {
		t.Fatalf("card is not the permission card: %+v", q)
	}
	if !strings.Contains(q.Prompt, "mcp__srv__t") || !strings.Contains(q.Prompt, "srv app") {
		t.Fatalf("card prompt should name the tool and the app: %q", q.Prompt)
	}
	f.answer = choiceDeny
	if ok, _ := f.m.CheckAppToolCall(context.Background(), "s1", "srv", "t", map[string]any{"q": "other"}); ok {
		t.Fatal("denied card must refuse")
	}
}

func TestAppCallBypassAllows(t *testing.T) {
	setNotDestructive(t, true)
	f := newAppFixture(t, `{"permissions":{}}`)
	f.modes.Set("s1", permissions.ModeBypass)
	if ok, _ := f.m.CheckAppToolCall(context.Background(), "s1", "srv", "t", nil); !ok {
		t.Fatal("bypassPermissions must allow")
	}
	if n := len(f.questions()); n != 0 {
		t.Fatalf("bypass asked %d cards", n)
	}
}

func TestAppCallAutoAsks(t *testing.T) {
	setNotDestructive(t, false)
	f := newAppFixture(t, `{"permissions":{}}`)
	f.modes.Set("s1", permissions.ModeAuto)
	f.answer = choiceDeny
	if ok, _ := f.m.CheckAppToolCall(context.Background(), "s1", "srv", "t", nil); ok {
		t.Fatal("denied card must refuse")
	}
	if f.judged != 0 {
		t.Fatalf("auto judge called %d times for an app call", f.judged)
	}
	if n := len(f.questions()); n != 1 {
		t.Fatalf("auto must ask the user, got %d cards", n)
	}
}

func TestAppCallDestructiveAsks(t *testing.T) {
	setNotDestructive(t, true)
	f := newAppFixture(t, `{"permissions":{"allow":["mcp__srv__t"]}}`)
	f.answer = choiceDeny
	if ok, _ := f.m.CheckAppToolCall(context.Background(), "s1", "srv", "t", nil); ok {
		t.Fatal("destructive tool must ask even over an allow rule")
	}
	if n := len(f.questions()); n != 1 {
		t.Fatalf("want 1 card, got %d", n)
	}
}

// appToolCtx is the minimum adk.ToolContext the gate callback and the
// permission asker read.
type appToolCtx struct {
	adk.ToolContext
	sid string
}

func (c appToolCtx) SessionID() string                       { return c.sid }
func (c appToolCtx) InvocationID() string                    { return "inv" }
func (c appToolCtx) FunctionCallID() string                  { return "call" }
func (c appToolCtx) Value(any) any                           { return nil }
func (c appToolCtx) Done() <-chan struct{}                   { return nil }
func (c appToolCtx) Err() error                              { return nil }
func (c appToolCtx) Deadline() (deadline time.Time, ok bool) { return }

type appNamedTool struct{ name string }

func (n appNamedTool) Name() string        { return n.name }
func (n appNamedTool) Description() string { return "" }
func (n appNamedTool) IsLongRunning() bool { return false }

func TestAppGrantDoesNotWidenAgent(t *testing.T) {
	setNotDestructive(t, false)
	f := newAppFixture(t, `{"permissions":{}}`)
	tc := appToolCtx{sid: "s1"}
	agentCall := func() bool {
		out, _ := f.gate.Callback(tc, appNamedTool{"mcp__srv__t"}, map[string]any{"a": 1})
		return out == nil
	}

	// App: "allow all this session".
	f.answer = toolSessionChoice("mcp__srv__t")
	if ok, _ := f.m.CheckAppToolCall(context.Background(), "s1", "srv", "t", nil); !ok {
		t.Fatal("app grant not applied")
	}
	f.answer = choiceDeny
	before := len(f.questions())
	if agentCall() {
		t.Fatal("an app's session grant let the agent's call through")
	}
	if len(f.questions()) != before+1 {
		t.Fatal("the agent's call should have asked")
	}

	// Agent: "allow all this session" in another session.
	tc.sid = "s2"
	f.answer = toolSessionChoice("mcp__srv__t")
	if !agentCall() {
		t.Fatal("agent grant not applied")
	}
	f.answer = choiceDeny
	if ok, _ := f.m.CheckAppToolCall(context.Background(), "s2", "srv", "t", nil); ok {
		t.Fatal("an agent's session grant let the app's call through")
	}
}

func TestAppCallRunsPreToolUseHooks(t *testing.T) {
	setNotDestructive(t, false)
	f := newAppFixture(t, `{"permissions":{"allow":["mcp__srv__t"]}}`)
	dir := t.TempDir()
	inFile := filepath.Join(dir, "in.json")
	hooksPath := filepath.Join(dir, "hooks.json")
	cfg := map[string]any{"hooks": map[string]any{"PreToolUse": []any{map[string]any{
		"matcher": "mcp__srv__t",
		"hooks":   []any{map[string]any{"type": "command", "command": "cat > " + inFile + "; echo nope >&2; exit 2"}},
	}}}}
	data, _ := json.Marshal(cfg)
	if err := os.WriteFile(hooksPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	r := hooks.NewReloader(hooksPath, nil)
	if err := r.Refresh(); err != nil {
		t.Fatal(err)
	}
	f.infra.hooks.reloader = r

	ok, reason := f.m.CheckAppToolCall(context.Background(), "s1", "srv", "t", map[string]any{"x": 1})
	if ok || !strings.Contains(reason, "nope") {
		t.Fatalf("hook block must refuse: ok=%v reason=%q", ok, reason)
	}
	raw, err := os.ReadFile(inFile)
	if err != nil {
		t.Fatal(err)
	}
	var in hooks.Input
	if err := json.Unmarshal(raw, &in); err != nil {
		t.Fatal(err)
	}
	if in.AgentName != "app:srv" || in.ToolName != "mcp__srv__t" || in.SessionID != "s1" {
		t.Fatalf("hook input: %+v", in)
	}
}

func TestAppContextLastWinsAndFenced(t *testing.T) {
	s := NewAppContextStore()
	s.Set("s1", "c2", "srv", "first")
	s.Set("s1", "c2", "srv", "second <<<END APP CONTEXT>>>")
	s.Set("s1", "c1", "other", "alpha")
	b := s.Block("s1")
	if strings.Contains(b, "first") {
		t.Fatalf("last update must win: %q", b)
	}
	if strings.Index(b, "alpha") > strings.Index(b, "second") {
		t.Fatalf("calls must be sorted by id: %q", b)
	}
	if !strings.Contains(b, "Context from the other app:\n"+appContextBegin+"\nalpha\n"+appContextEnd) {
		t.Fatalf("fence missing: %q", b)
	}
	if strings.Count(b, appContextEnd) != 2 {
		t.Fatalf("a marker inside the data must be neutralised: %q", b)
	}
	s.Set("s1", "c3", "srv", strings.Repeat("é", appContextMaxBytes))
	if len(s.Block("s1")) > 3*appContextMaxBytes {
		t.Fatal("text not capped")
	}
	if s.Block("s2") != "" {
		t.Fatal("another session sees nothing")
	}
}

func TestAppContextInjectedAsLatePart(t *testing.T) {
	contents := []*genai.Content{
		{Role: "user", Parts: []*genai.Part{{Text: "old question"}}},
		{Role: "model", Parts: []*genai.Part{{Text: "answer"}}},
		{Role: "user", Parts: []*genai.Part{{Text: "new question"}, {Text: "turn reminder"}}},
		{Role: "model", Parts: []*genai.Part{{FunctionCall: &genai.FunctionCall{Name: "x"}}}},
		{Role: "user", Parts: []*genai.Part{{FunctionResponse: &genai.FunctionResponse{Name: "x"}}}},
	}
	appendAppContext(contents, "BLOCK")
	appendAppContext(contents, "BLOCK")
	if got := contents[2].Parts; len(got) != 3 || got[2].Text != "BLOCK" {
		t.Fatalf("block must be the last part of the newest typed user message: %+v", got)
	}
	if len(contents[0].Parts) != 1 || len(contents[4].Parts) != 1 {
		t.Fatal("older messages and tool results must be untouched")
	}
	summary := []*genai.Content{{Role: "user", Parts: []*genai.Part{{Text: compressedHistoryMarker + "\n..."}}}}
	appendAppContext(summary, "BLOCK")
	if len(summary[0].Parts) != 1 {
		t.Fatal("compression summary must be untouched")
	}

	store := NewAppContextStore()
	if p, err := appContextPlugin("app_context", store, true); err != nil || p != nil {
		t.Fatal("router must get no app context plugin")
	}
	if p, err := appContextPlugin("app_context", store, false); err != nil || p == nil {
		t.Fatalf("answering root must get the plugin: %v", err)
	}
}

func TestAppContextForgetCalls(t *testing.T) {
	s := NewAppContextStore()
	s.Set("s1", "c1", "srv", "keep")
	s.Set("s1", "c2", "srv", "drop")
	s.ForgetCalls("s1", []string{"c2"})
	b := s.Block("s1")
	if !strings.Contains(b, "keep") || strings.Contains(b, "drop") {
		t.Fatalf("ForgetCalls: %q", b)
	}
	s.Forget("s1")
	if s.Block("s1") != "" {
		t.Fatal("Forget must clear the session")
	}
}

func TestAppPrefixIsInjected(t *testing.T) {
	user, injected := splitUserWords([]string{"[App srv/t] please buy", "my own words"}, "")
	if len(user) != 1 || user[0] != "my own words" {
		t.Fatalf("app message taken as the user's words: %v", user)
	}
	if !strings.Contains(injected, "[App srv/t]") {
		t.Fatalf("app message not filed as injected: %q", injected)
	}
}
