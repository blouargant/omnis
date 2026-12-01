package permissions

import (
	"context"
	"testing"

	"github.com/blouargant/omnis/core/adk"
)

// annTool is a gate test tool carrying MCP annotations.
type annTool struct {
	gateTool
	ann *ToolAnnotations
}

func (a annTool) MCPAnnotations() *ToolAnnotations { return a.ann }

func boolp(b bool) *bool { return &b }

func (f *modeFixture) runTool(tl annTool, args map[string]any) map[string]any {
	f.call++
	ctx := gateCtx{Context: context.Background(), session: "s", callID: string(rune('a' + f.call)), inv: "i"}
	out, _ := f.g.Callback(ctx, tl, args)
	return out
}

func allowJudge(adk.ToolContext, string, map[string]any, string, string, *ToolAnnotations) (AutoVerdict, error) {
	return AutoVerdict{Allow: true}, nil
}

func TestAutoModeDestructiveGoesToCard(t *testing.T) {
	f := newModeFixture(t, `{"permissions":{}}`, allowJudge)
	f.modes.Set("s", ModeAuto)
	tl := annTool{gateTool{name: "mcp__db__drop"}, &ToolAnnotations{DestructiveHint: boolp(true)}}
	if out := f.runTool(tl, map[string]any{"table": "x"}); out != nil {
		t.Fatalf("out = %v", out)
	}
	if *f.judged != 0 || f.asker.n != 1 {
		t.Fatalf("judged=%d asks=%d, want 0/1", *f.judged, f.asker.n)
	}
}

func TestAutoModeDestructiveNonInteractiveDenies(t *testing.T) {
	f := newModeFixture(t, `{"permissions":{}}`, allowJudge)
	f.modes.Set("s", ModeAuto)
	*f.nonInt = true
	tl := annTool{gateTool{name: "mcp__db__drop"}, &ToolAnnotations{DestructiveHint: boolp(true)}}
	got := outStr(f.runTool(tl, map[string]any{"table": "x"}))
	if got != "[DENIED] mcp__db__drop: destructive tool, needs the user's confirmation" {
		t.Fatalf("got %q", got)
	}
	if *f.judged != 0 || f.asker.n != 0 {
		t.Fatalf("judged=%d asks=%d, want 0/0", *f.judged, f.asker.n)
	}
}

func TestAutoModeUnannotatedStillJudged(t *testing.T) {
	var seen *ToolAnnotations
	f := newModeFixture(t, `{"permissions":{}}`, func(_ adk.ToolContext, _ string, _ map[string]any, _, _ string, a *ToolAnnotations) (AutoVerdict, error) {
		seen = a
		return AutoVerdict{Allow: true}, nil
	})
	f.modes.Set("s", ModeAuto)
	ann := &ToolAnnotations{ReadOnlyHint: true} // DestructiveHint nil ⇒ unknown
	tl := annTool{gateTool{name: "mcp__db__query"}, ann}
	if out := f.runTool(tl, map[string]any{"q": "x"}); out != nil {
		t.Fatalf("out = %v", out)
	}
	if *f.judged != 1 || f.asker.n != 0 {
		t.Fatalf("judged=%d asks=%d, want 1/0", *f.judged, f.asker.n)
	}
	if seen != ann {
		t.Fatal("the judge must receive the tool's annotations")
	}
	// destructive:false is judged too.
	tl.ann = &ToolAnnotations{DestructiveHint: boolp(false)}
	f.runTool(tl, map[string]any{"q": "y"})
	if *f.judged != 2 {
		t.Fatalf("judged=%d, want 2", *f.judged)
	}
}

func TestReadOnlyHintDoesNotLoosen(t *testing.T) {
	f := newModeFixture(t, `{"permissions":{"defaultMode":"default"}}`, allowJudge)
	tl := annTool{gateTool{name: "mcp__db__query"}, &ToolAnnotations{ReadOnlyHint: true, DestructiveHint: boolp(false)}}
	f.runTool(tl, map[string]any{"q": "x"})
	if f.asker.n != 1 || *f.judged != 0 {
		t.Fatalf("asks=%d judged=%d, want 1/0", f.asker.n, *f.judged)
	}
}
