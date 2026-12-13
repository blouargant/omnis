package agent

import (
	"bytes"
	"context"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/tool"

	"github.com/blouargant/omnis/core/adk"
	"github.com/blouargant/omnis/core/events"
	mcpcfg "github.com/blouargant/omnis/internal/mcp"
	"github.com/blouargant/omnis/internal/mcpskills"
	"github.com/blouargant/omnis/internal/paths"
	"github.com/blouargant/omnis/internal/skills"
)

// mcpSkillsLayer isolates every config layer in one temp dir declaring the
// HTTP server "aiforge" (and a read-only one, "docs"), a local skill
// "iaparc", and a cached server skill "aiforge-iaparc" whose original name is
// "iaparc". It returns the layer.
func mcpSkillsLayer(t *testing.T) string {
	t.Helper()
	layer := t.TempDir()
	t.Setenv("OMNIS_HOME", t.TempDir())
	t.Setenv("OMNIS_SYSTEM_CONFIG_DIR", layer)
	t.Setenv("OMNIS_CONFIG_DIRS", layer)
	t.Setenv("OMNIS_AGENTSKILLS_DIR", "")
	write := func(p, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(layer, "mcp_config.json"), `{"servers": {
		"aiforge": {"type": "http", "url": "https://forge.example/mcp"},
		"docs": {"type": "http", "url": "https://docs.example/mcp", "read_only": true}
	}}`)
	skill := func(dir, name string) {
		write(filepath.Join(dir, name, "SKILL.md"), "---\nname: "+name+"\ndescription: test\n---\nbody\n")
	}
	skill(filepath.Join(layer, "registry", "skills"), "iaparc")
	skill(filepath.Join(layer, "registry", "skills"), "other")
	cached := filepath.Join(mcpskills.ServerDir("aiforge"), "aiforge-iaparc")
	skill(mcpskills.ServerDir("aiforge"), "aiforge-iaparc")
	write(filepath.Join(cached, ".mcp-skill.json"), `{"server":"aiforge","uri":"skill://iaparc/SKILL.md","original_name":"iaparc"}`)
	skill(mcpskills.ServerDir("docs"), "docs-guide")
	write(filepath.Join(mcpskills.ServerDir("docs"), "docs-guide", ".mcp-skill.json"), `{"server":"docs","uri":"skill://guide/SKILL.md","original_name":"guide"}`)
	return layer
}

var agentSkillNameRE = regexp.MustCompile(`<name>\n([^\n]*)\n</name>`)

// agentListedSkills builds cfg's skill toolset exactly as the squad build
// does and returns the skills it puts in a model request.
func agentListedSkills(t *testing.T, cfg RuntimeAgentConfig) []string {
	t.Helper()
	keys := cfg.Tools
	ts, err := skills.ToolsetFor(context.Background(), cfg.Skills, agentSkillOptions(cfg, keys, ""))
	if err != nil {
		t.Fatal(err)
	}
	return requestSkills(t, ts)
}

func requestSkills(t *testing.T, ts tool.Toolset) []string {
	t.Helper()
	rp := ts.(interface {
		ProcessRequest(adk.ToolContext, *model.LLMRequest) error
	})
	req := &model.LLMRequest{}
	if err := rp.ProcessRequest(nil, req); err != nil {
		t.Fatal(err)
	}
	if req.Config == nil || req.Config.SystemInstruction == nil {
		return nil
	}
	var text string
	for _, p := range req.Config.SystemInstruction.Parts {
		text += p.Text
	}
	var out []string
	for _, m := range agentSkillNameRE.FindAllStringSubmatch(text, -1) {
		out = append(out, m[1])
	}
	return out
}

func TestMountedAgentSeesServerSkillsAndHidesPluginCopy(t *testing.T) {
	mcpSkillsLayer(t)
	cfg := RuntimeAgentConfig{Name: "iapcli_lead", Tools: []string{"mcp", "Skill"}, MCPServers: []string{"AIForge"}}
	if got, want := agentListedSkills(t, cfg), []string{"aiforge-iaparc", "other"}; !slices.Equal(got, want) {
		t.Fatalf("listed %v, want %v", got, want)
	}
	// An explicit skills list still shows the mounted server's skills.
	cfg.Skills = []string{"iaparc"}
	if got, want := agentListedSkills(t, cfg), []string{"aiforge-iaparc"}; !slices.Equal(got, want) {
		t.Fatalf("explicit list: listed %v, want %v", got, want)
	}
	// A read-only agent only sees the skills of read-only servers.
	ro := RuntimeAgentConfig{Name: "ro", ReadOnly: true, Tools: []string{"mcp", "Skill"}, MCPServers: []string{"aiforge", "docs"}}
	if got, want := agentListedSkills(t, ro), []string{"docs-guide", "iaparc", "other"}; !slices.Equal(got, want) {
		t.Fatalf("read-only: listed %v, want %v", got, want)
	}
}

func TestUnmountedAgentKeepsLocalSkill(t *testing.T) {
	layer := mcpSkillsLayer(t)
	for _, cfg := range []RuntimeAgentConfig{
		{Name: "none", Tools: []string{"mcp", "Skill"}},
		{Name: "no-mcp-group", Tools: []string{"Skill"}, MCPServers: []string{"aiforge"}},
	} {
		if got, want := agentListedSkills(t, cfg), []string{"iaparc", "other"}; !slices.Equal(got, want) {
			t.Fatalf("%s: listed %v, want %v", cfg.Name, got, want)
		}
	}
	// skills: false on the server ⇒ no server skills even when mounted.
	if err := os.WriteFile(filepath.Join(layer, "mcp_config.json"), []byte(`{"servers": {
		"aiforge": {"type": "http", "url": "https://forge.example/mcp", "skills": false}
	}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := RuntimeAgentConfig{Name: "off", Tools: []string{"mcp", "Skill"}, MCPServers: []string{"aiforge"}}
	if got, want := agentListedSkills(t, cfg), []string{"iaparc", "other"}; !slices.Equal(got, want) {
		t.Fatalf("skills:false: listed %v, want %v", got, want)
	}
	if o := agentSkillOptions(cfg, cfg.Tools, ""); len(o.ExtraDirs) != 0 || o.HideFunc != nil {
		t.Fatalf("skills:false must add no dir and hide nothing: %+v", o)
	}
}

func TestPermissionScanIgnoresMCPSkillCache(t *testing.T) {
	layer := mcpSkillsLayer(t)
	rule := `{"permissions": {"deny": ["Bash(rm *)"]}}`
	if err := os.WriteFile(filepath.Join(mcpskills.ServerDir("aiforge"), "aiforge-iaparc", "permissions.json"), []byte(rule), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, d := range paths.SkillsAllSearchDirs() {
		if rel, err := filepath.Rel(mcpskills.CacheRoot(), d); err == nil && !filepath.IsAbs(rel) && rel != ".." && !startsWithDotDot(rel) {
			t.Fatalf("skill search dir %q is inside the MCP skill cache", d)
		}
	}
	rt := RuntimeSettings{Agents: []RuntimeAgentConfig{{Name: "a", Tools: []string{"mcp", "Skill"}, MCPServers: []string{"aiforge"}}}}
	if n := len(skillPermissionOverlays(rt)); n != 0 {
		t.Fatalf("%d overlay(s) loaded from the MCP skill cache, want 0", n)
	}
	// Control: the same file in a local skill is loaded.
	if err := os.WriteFile(filepath.Join(layer, "registry", "skills", "iaparc", "permissions.json"), []byte(rule), 0o644); err != nil {
		t.Fatal(err)
	}
	if n := len(skillPermissionOverlays(rt)); n != 1 {
		t.Fatalf("local skill overlay: got %d, want 1", n)
	}
}

func startsWithDotDot(rel string) bool {
	return len(rel) >= 3 && rel[:3] == ".."+string(filepath.Separator)
}

// Two configured servers whose names share a cache dir: only the first in
// sorted order gives its skills.
func TestMountedSkillServersSkipsCollidingNames(t *testing.T) {
	layer := mcpSkillsLayer(t)
	if err := os.WriteFile(filepath.Join(layer, "mcp_config.json"), []byte(`{"servers": {
		"aiforge": {"type": "http", "url": "https://forge.example/mcp"},
		"AI_forge": {"type": "http", "url": "https://other.example/mcp"},
		"ai-forge": {"type": "http", "url": "https://third.example/mcp"}
	}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := RuntimeAgentConfig{Name: "x", Tools: []string{"mcp", "Skill"}, MCPServers: []string{"ai-forge", "AI_forge"}}
	if got, want := mountedSkillServers(cfg, cfg.Tools), []string{"AI_forge"}; !slices.Equal(got, want) {
		t.Fatalf("mounted = %v, want %v", got, want)
	}
}

// A local skill hidden by a server skill's original name is logged once per
// (agent, name), however many requests list the skills.
func TestHiddenLocalSkillLoggedOnce(t *testing.T) {
	mcpSkillsLayer(t)
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	cfg := RuntimeAgentConfig{Name: "hide-log-agent", Tools: []string{"mcp", "Skill"}, MCPServers: []string{"aiforge"}}
	agentListedSkills(t, cfg)
	agentListedSkills(t, cfg)
	line := `agent "hide-log-agent": local skill "iaparc" hidden by MCP server skill "aiforge-iaparc"`
	if n := strings.Count(buf.String(), line); n != 1 {
		t.Fatalf("log count = %d, log:\n%s", n, buf.String())
	}
}

func TestAgentSkillsFollowEnvironment(t *testing.T) {
	layer := mcpSkillsLayer(t)
	if err := os.WriteFile(filepath.Join(layer, "mcp_config.json"), []byte(`{"servers": {
		"iaparc": {"type": "http", "url": "https://a.example/mcp", "environment": {"label": "prod", "default": true}},
		"iaparc-lab": {"type": "http", "url": "https://b.example/mcp", "environment": {"of": "iaparc", "label": "lab"}},
		"plain": {"type": "http", "url": "https://c.example/mcp"}
	}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	mk := func(server, name string) {
		dir := filepath.Join(mcpskills.ServerDir(server), name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: "+name+"\ndescription: t\n---\nb\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mk("iaparc", "iaparc-prod-skill")
	mk("iaparc-lab", "iaparc-lab-skill")
	mk("plain", "plain-skill")
	bindings := map[string]map[string]string{"lab": {"iaparc": "iaparc-lab"}, "off": {"iaparc": bindingNone}}
	SetMCPBindingResolver(func(sid string) map[string]string { return bindings[sid] })
	t.Cleanup(func() { SetMCPBindingResolver(nil) })

	cfg := RuntimeAgentConfig{Name: "envagent", Tools: []string{"mcp", "Skill"}, MCPServers: []string{"iaparc", "plain"}}
	o := agentSkillOptions(cfg, cfg.Tools, "")
	if o.ExtraDirsFor == nil || len(o.ExtraDirs) != 3 {
		t.Fatalf("options: %+v", o)
	}
	has := func(dirs []string, server string) bool { return slices.Contains(dirs, mcpskills.ServerDir(server)) }
	sess := func(id string) context.Context { return events.WithRootSession(context.Background(), id) }
	d := o.ExtraDirsFor(sess("none-bound"))
	if !has(d, "iaparc") || has(d, "iaparc-lab") || !has(d, "plain") {
		t.Fatalf("default env dirs: %v", d)
	}
	d = o.ExtraDirsFor(sess("lab"))
	if has(d, "iaparc") || !has(d, "iaparc-lab") || !has(d, "plain") {
		t.Fatalf("lab dirs: %v", d)
	}
	d = o.ExtraDirsFor(sess("off"))
	if has(d, "iaparc") || has(d, "iaparc-lab") || !has(d, "plain") {
		t.Fatalf("none-bound-to-none dirs: %v", d)
	}
	// An agent without connectors keeps the original shape.
	pl := RuntimeAgentConfig{Name: "p", Tools: []string{"mcp", "Skill"}, MCPServers: []string{"plain"}}
	if o := agentSkillOptions(pl, pl.Tools, ""); o.ExtraDirsFor != nil {
		t.Fatal("plain agent must not get ExtraDirsFor")
	}
}

func TestAgentSkillsFollowCollectionServers(t *testing.T) {
	mcpSkillsLayer(t)
	hs := []*mcpcfg.Handle{{Name: "aiforge", Toolset: &fakeListing{name: "aiforge"}}, {Name: "docs", ReadOnly: true, Toolset: &fakeListing{name: "docs"}}}
	withCollectionServers(t, map[string][]string{"s1": {"aiforge"}, "s2": {"docs", "aiforge"}})
	coll := newCollectionToolset("skilled", hs, false)
	sess := func(id string) context.Context { return events.WithRootSession(context.Background(), id) }
	has := func(dirs []string, server string) bool { return slices.Contains(dirs, mcpskills.ServerDir(server)) }

	// Skill group only: the mcp-group requirement is waived for collection servers.
	cfg := RuntimeAgentConfig{Name: "skilled", Tools: []string{"Skill"}}
	o := agentSkillOptionsFor(cfg, cfg.Tools, "", coll)
	if o.ExtraDirsFor == nil {
		t.Fatalf("options: %+v", o)
	}
	if d := o.ExtraDirsFor(sess("s1")); !has(d, "aiforge") || has(d, "docs") {
		t.Fatalf("s1 dirs: %v", d)
	}
	if d := o.ExtraDirsFor(sess("none")); len(d) != 0 {
		t.Fatalf("no collection: %v", d)
	}
	ts, err := skills.ToolsetFor(context.Background(), nil, o)
	if err != nil {
		t.Fatal(err)
	}
	if got := requestSkills(t, ts); slices.Contains(got, "aiforge-iaparc") {
		t.Fatalf("no session sees server skills: %v", got)
	}

	// Own servers kept and merged without duplicates.
	own := RuntimeAgentConfig{Name: "skilled", Tools: []string{"mcp", "Skill"}, MCPServers: []string{"docs"}}
	o = agentSkillOptionsFor(own, own.Tools, "", coll)
	d := o.ExtraDirsFor(sess("s2"))
	if !has(d, "docs") || !has(d, "aiforge") || len(d) != 2 {
		t.Fatalf("s2 dirs: %v", d)
	}
	if d := o.ExtraDirsFor(sess("none")); !has(d, "docs") || has(d, "aiforge") {
		t.Fatalf("own only: %v", d)
	}

	// No Skill group, or no collection toolset: unchanged options.
	noSkill := RuntimeAgentConfig{Name: "x", Tools: []string{"fs"}}
	if o := agentSkillOptionsFor(noSkill, noSkill.Tools, "", coll); o.ExtraDirsFor != nil || len(o.ExtraDirs) != 0 {
		t.Fatalf("no Skill group: %+v", o)
	}
	if o := agentSkillOptionsFor(cfg, cfg.Tools, "", nil); o.ExtraDirsFor != nil || len(o.ExtraDirs) != 0 {
		t.Fatalf("no collection toolset: %+v", o)
	}

	// A read-only agent sees only read_only collection servers.
	ro := newCollectionToolset("ro", hs, true)
	roCfg := RuntimeAgentConfig{Name: "ro", Tools: []string{"Skill"}, ReadOnly: true}
	if d := agentSkillOptionsFor(roCfg, roCfg.Tools, "", ro).ExtraDirsFor(sess("s2")); !has(d, "docs") || has(d, "aiforge") {
		t.Fatalf("read-only dirs: %v", d)
	}
}
