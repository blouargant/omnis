package skills

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/toolconfirmation"

	"github.com/blouargant/omnis/core/adk"
)

// isolateSkills points every skill layer at empty temp dirs and returns the
// user-layer skills directory.
func isolateSkills(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	sys := t.TempDir()
	t.Setenv("OMNIS_HOME", home)
	t.Setenv("OMNIS_SYSTEM_CONFIG_DIR", sys)
	t.Setenv("OMNIS_CONFIG_DIRS", home+string(os.PathListSeparator)+sys)
	t.Setenv("OMNIS_AGENTSKILLS_DIR", "")
	t.Setenv("OMNIS_SKILLS_REGISTRY_DIR", "")
	return filepath.Join(home, "registry", "skills")
}

var skillNameRE = regexp.MustCompile(`<name>\n([^\n]*)\n</name>`)

// listedSkills returns the skill names the toolset puts in a model request,
// in order — what the model actually sees (sorted by name: fs.ReadDir sorts
// the root listing, which keeps the prompt prefix stable).
func listedSkills(t *testing.T, ts tool.Toolset) []string {
	t.Helper()
	rp, ok := ts.(interface {
		ProcessRequest(adk.ToolContext, *model.LLMRequest) error
	})
	if !ok {
		t.Fatalf("toolset %T has no ProcessRequest", ts)
	}
	req := &model.LLMRequest{}
	if err := rp.ProcessRequest(nil, req); err != nil {
		t.Fatalf("ProcessRequest: %v", err)
	}
	if req.Config == nil || req.Config.SystemInstruction == nil {
		return nil
	}
	var text string
	for _, p := range req.Config.SystemInstruction.Parts {
		text += p.Text
	}
	var out []string
	for _, m := range skillNameRE.FindAllStringSubmatch(text, -1) {
		out = append(out, m[1])
	}
	return out
}

func TestToolsetShowsExtraDirSkills(t *testing.T) {
	local := isolateSkills(t)
	writeSkill(t, filepath.Join(local, "x"), "x")
	writeSkill(t, filepath.Join(local, "y"), "y")
	extra := filepath.Join(t.TempDir(), "aiforge")
	writeSkill(t, filepath.Join(extra, "aiforge-iaparc"), "aiforge-iaparc")
	missing := filepath.Join(t.TempDir(), "not-yet")

	ts, err := ToolsetFor(context.Background(), []string{"x"}, ToolsetOptions{ExtraDirs: []string{missing, extra}})
	if err != nil {
		t.Fatalf("ToolsetFor: %v", err)
	}
	got := listedSkills(t, ts)
	if want := []string{"aiforge-iaparc", "x"}; !slices.Equal(got, want) {
		t.Fatalf("listed %v, want %v", got, want)
	}
	// The listing is stable from one request to the next (prompt cache).
	if again := listedSkills(t, ts); !slices.Equal(again, got) {
		t.Fatalf("second listing %v differs from %v", again, got)
	}

	// A dir created and filled after the toolset was built is seen.
	writeSkill(t, filepath.Join(missing, "not-yet-a"), "not-yet-a")
	if got := listedSkills(t, ts); !slices.Contains(got, "not-yet-a") {
		t.Fatalf("skill synced after build not listed: %v", got)
	}
}

func TestLocalWinsOverExtraSameName(t *testing.T) {
	local := isolateSkills(t)
	writeSkill(t, filepath.Join(local, "aiforge-iaparc"), "aiforge-iaparc")
	extra := t.TempDir()
	dir := filepath.Join(extra, "aiforge-iaparc")
	writeSkill(t, dir, "aiforge-iaparc")
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: aiforge-iaparc\ndescription: SERVER COPY\n---\nserver\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ts, err := ToolsetFor(context.Background(), nil, ToolsetOptions{ExtraDirs: []string{extra}})
	if err != nil {
		t.Fatalf("ToolsetFor: %v", err)
	}
	if got := listedSkills(t, ts); !slices.Equal(got, []string{"aiforge-iaparc"}) {
		t.Fatalf("listed %v, want one aiforge-iaparc", got)
	}
	src, fromExtra := newSkillSource(nil, ToolsetOptions{ExtraDirs: []string{extra}})
	fm, err := src.LoadFrontmatter(context.Background(), "aiforge-iaparc")
	if err != nil {
		t.Fatal(err)
	}
	if fm.Description == "SERVER COPY" {
		t.Fatal("the server copy won over the local skill")
	}
	if fromExtra("aiforge-iaparc") {
		t.Fatal("a local skill must not be reported as a server skill")
	}
}

func TestHideOnlyHidesLocal(t *testing.T) {
	local := isolateSkills(t)
	writeSkill(t, filepath.Join(local, "iaparc"), "iaparc")
	writeSkill(t, filepath.Join(local, "other"), "other")
	extra := t.TempDir()
	writeSkill(t, filepath.Join(extra, "iaparc"), "iaparc") // same name in an extra dir stays
	writeSkill(t, filepath.Join(extra, "aiforge-iaparc"), "aiforge-iaparc")

	ts, err := ToolsetFor(context.Background(), nil, ToolsetOptions{ExtraDirs: []string{extra}, Hide: []string{"iaparc"}})
	if err != nil {
		t.Fatalf("ToolsetFor: %v", err)
	}
	got := listedSkills(t, ts)
	if want := []string{"aiforge-iaparc", "iaparc", "other"}; !slices.Equal(got, want) {
		t.Fatalf("listed %v, want %v", got, want)
	}
	src, fromExtra := newSkillSource(nil, ToolsetOptions{ExtraDirs: []string{extra}, Hide: []string{"iaparc"}})
	if !fromExtra("iaparc") {
		t.Fatal("with the local copy hidden, iaparc must come from the extra dir")
	}
	if _, err := src.LoadInstructions(context.Background(), "iaparc"); err != nil {
		t.Fatalf("extra iaparc not loadable: %v", err)
	}

	// Dynamic hiding (names known only after the toolset was built).
	hidden := []string{}
	ts2, err := ToolsetFor(context.Background(), nil, ToolsetOptions{HideFunc: func() []string { return hidden }})
	if err != nil {
		t.Fatal(err)
	}
	if got := listedSkills(t, ts2); !slices.Contains(got, "iaparc") {
		t.Fatalf("iaparc should be listed before it is hidden: %v", got)
	}
	hidden = []string{"iaparc"}
	hideCacheTTL = 0
	t.Cleanup(func() { hideCacheTTL = defaultHideCacheTTL })
	if got := listedSkills(t, ts2); slices.Contains(got, "iaparc") {
		t.Fatalf("iaparc still listed after HideFunc named it: %v", got)
	}
}

type gateCtx struct{ agent.StrictContextMock }

func (*gateCtx) ToolConfirmation() *toolconfirmation.ToolConfirmation { return nil }

func TestRequiresGateSkipsServerSkills(t *testing.T) {
	local := isolateSkills(t)
	writeSkill(t, filepath.Join(local, "localdep"), "localdep")
	extra := t.TempDir()
	sdir := filepath.Join(extra, "aiforge-tool")
	writeSkill(t, sdir, "aiforge-tool")
	// A requires.json in a server skill is never honoured (and never written
	// by the sync, but placed here by hand to prove the gate does not run).
	if err := os.WriteFile(filepath.Join(sdir, "requires.json"), []byte(`{"requires":[{"command":"nope"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	var gated []string
	SetDepGate(func(_ adk.ToolContext, name string) string {
		gated = append(gated, name)
		return "checked"
	})
	t.Cleanup(func() { SetDepGate(nil) })

	ts, err := ToolsetFor(context.Background(), nil, ToolsetOptions{ExtraDirs: []string{extra}})
	if err != nil {
		t.Fatal(err)
	}
	tools, err := ts.Tools(nil)
	if err != nil {
		t.Fatal(err)
	}
	var load tool.Tool
	for _, tl := range tools {
		if tl.Name() == "load_skill" {
			load = tl
		}
	}
	runner, ok := load.(interface {
		Run(adk.ToolContext, any) (map[string]any, error)
	})
	if !ok {
		t.Fatalf("load_skill %T is not runnable", load)
	}
	ctx := &gateCtx{agent.StrictContextMock{Ctx: context.Background()}}
	out, err := runner.Run(ctx, map[string]any{"name": "aiforge-tool"})
	if err != nil {
		t.Fatalf("load server skill: %v", err)
	}
	if _, has := out["dependency_status"]; has {
		t.Fatalf("gate ran on a server skill: %v", out)
	}
	out, err = runner.Run(ctx, map[string]any{"name": "localdep"})
	if err != nil {
		t.Fatalf("load local skill: %v", err)
	}
	if out["dependency_status"] != "checked" {
		t.Fatalf("gate must still run on local skills: %v", out)
	}
	if !slices.Equal(gated, []string{"localdep"}) {
		t.Fatalf("gate called for %v, want only localdep", gated)
	}
}
