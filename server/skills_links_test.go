package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// newFreshSkillsFixture resolves the skills deps on a fresh home: no user
// registry/agents nor registry/skills dir exists yet, so every boot-time
// "first existing dir" is the system layer. preSys seeds the system layer
// before the deps are resolved.
func newFreshSkillsFixture(t *testing.T, helperJSON string, preSys func(sys string)) skillsFixture {
	t.Helper()
	sys, home := agentLayersSetup(t)
	seedTwoAgentFleet(t, sys, `{"agents":["leader","helper"],"squads":[{"name":"System","leader":"leader","members":["helper"]}]}`)
	if helperJSON != "" {
		seedSysAgentEntry(t, sys, "helper", helperJSON)
	}
	if preSys != nil {
		preSys(sys)
	}
	cfg := configFiles{Agent: filepath.Join(sys, "agents.json")}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	registerSkillsRoutes(r.Group("/api/skills"), resolveSkillsDeps(cfg))
	return skillsFixture{r: r, sys: sys, home: home}
}

func writeSkill(t *testing.T, dir, name string) string {
	t.Helper()
	d := filepath.Join(dir, name)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "SKILL.md"), []byte("---\nname: "+name+"\ndescription: d\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return d
}

func writeJSONFile(t *testing.T, p string, v any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(v)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// A link declared in a user overlay created after boot is found and removed;
// the overlay stays a delta.
func TestForceDeleteUnlinksUserLayerOverlay(t *testing.T) {
	f := newFreshSkillsFixture(t, "", nil)
	userSkills := filepath.Join(f.home, "registry/skills")
	writeSkill(t, userSkills, "x")
	writeSkill(t, userSkills, "y")
	overlay := filepath.Join(f.home, "registry/agents/helper/agent.json")
	writeJSONFile(t, overlay, map[string]any{"skills": []string{"x", "y"}})

	w := do(t, f.r, http.MethodDelete, "/api/skills/registry/x?force=1", nil)
	if w.Code != http.StatusNoContent {
		t.Fatalf("force delete: %d %s", w.Code, w.Body.String())
	}
	if got := f.agentSkills(t, "helper"); !slices.Equal(got, []string{"y"}) {
		t.Errorf("merged skills = %v, want [y]", got)
	}
	m := readJSONFile(t, overlay)
	if len(m) != 1 {
		t.Errorf("overlay is not a delta: %v", m)
	}
	if _, err := os.Stat(filepath.Join(userSkills, "x")); !os.IsNotExist(err) {
		t.Errorf("skill dir still there")
	}
}

// A system-layer link is removed with a user overlay holding only skills.
func TestForceDeleteUnlinksSystemAgentAsDelta(t *testing.T) {
	f := newFreshSkillsFixture(t, `{"name":"helper","description":"Helper","enabled":true,"leader":false,"builtin":true,"tools":["Read","Skill"],"skills":["x","y"]}`, nil)
	writeSkill(t, filepath.Join(f.home, "registry/skills"), "x")
	writeSkill(t, filepath.Join(f.sys, "registry/skills"), "y")

	w := do(t, f.r, http.MethodDelete, "/api/skills/registry/x?force=1", nil)
	if w.Code != http.StatusNoContent {
		t.Fatalf("force delete: %d %s", w.Code, w.Body.String())
	}
	m := readJSONFile(t, filepath.Join(f.home, "registry/agents/helper/agent.json"))
	if len(m) != 1 {
		t.Fatalf("overlay = %v, want only skills", m)
	}
	b, _ := json.Marshal(m["skills"])
	if string(b) != `["y"]` {
		t.Errorf("overlay skills = %s", b)
	}
	if _, err := os.Stat(filepath.Join(f.home, "registry/agents/helper/instruction.md")); !os.IsNotExist(err) {
		t.Errorf("instruction forked into the user layer")
	}
}

// Unlinking the last skill of an explicit list would grant every skill: refused.
func TestForceDeleteRefusesEmptyingAgentList(t *testing.T) {
	f := newFreshSkillsFixture(t, `{"name":"helper","description":"Helper","enabled":true,"leader":false,"builtin":true,"tools":["Read","Skill"],"skills":["x"]}`, nil)
	dir := writeSkill(t, filepath.Join(f.home, "registry/skills"), "x")

	w := do(t, f.r, http.MethodDelete, "/api/skills/registry/x?force=1", nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("want 409, got %d %s", w.Code, w.Body.String())
	}
	body := skillBody(t, w.Body.Bytes())
	if body["code"] != "SKILLS_WOULD_BE_EMPTY" || !strings.Contains(w.Body.String(), "helper") {
		t.Errorf("body = %s", w.Body.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "SKILL.md")); err != nil {
		t.Errorf("skill dir touched: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.home, "registry/agents/helper")); !os.IsNotExist(err) {
		t.Errorf("agent overlay written")
	}
	if got := f.agentSkills(t, "helper"); !slices.Equal(got, []string{"x"}) {
		t.Errorf("skills = %v", got)
	}

	// The per-agent unlink route refuses it the same way.
	w = do(t, f.r, http.MethodDelete, "/api/skills/agents/helper/skills/x", nil)
	if w.Code != http.StatusConflict || skillBody(t, w.Body.Bytes())["code"] != "SKILLS_WOULD_BE_EMPTY" {
		t.Errorf("unlink: %d %s", w.Code, w.Body.String())
	}
}

// A skill created in the user layer after boot can be linked; the overlay is a delta.
func TestLinkUserLayerSkill(t *testing.T) {
	f := newFreshSkillsFixture(t, `{"name":"helper","description":"Helper","enabled":true,"leader":false,"builtin":true,"tools":["Read","Skill"],"skills":["base"]}`,
		func(sys string) { writeSkill(t, filepath.Join(sys, "registry/skills"), "base") })
	writeSkill(t, filepath.Join(f.home, "registry/skills"), "z")

	w := do(t, f.r, http.MethodPost, "/api/skills/agents/helper/skills/z", nil)
	if w.Code/100 != 2 {
		t.Fatalf("link: %d %s", w.Code, w.Body.String())
	}
	if got := f.agentSkills(t, "helper"); !slices.Equal(got, []string{"base", "z"}) {
		t.Errorf("skills = %v", got)
	}
	m := readJSONFile(t, filepath.Join(f.home, "registry/agents/helper/agent.json"))
	if len(m) != 1 {
		t.Errorf("overlay = %v", m)
	}

	// Unlink goes back to the shipped list: the overlay is dropped.
	w = do(t, f.r, http.MethodDelete, "/api/skills/agents/helper/skills/z", nil)
	if w.Code/100 != 2 {
		t.Fatalf("unlink: %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(filepath.Join(f.home, "registry/agents/helper/agent.json")); !os.IsNotExist(err) {
		t.Errorf("overlay left behind")
	}
	if got := f.agentSkills(t, "helper"); !slices.Equal(got, []string{"base"}) {
		t.Errorf("skills = %v", got)
	}
}

// Bulk "all" writes a delta; bulk "none" cannot empty an explicit list.
func TestBulkLinkRoutes(t *testing.T) {
	f := newFreshSkillsFixture(t, `{"name":"helper","description":"Helper","enabled":true,"leader":false,"builtin":true,"tools":["Read","Skill"],"skills":["a"]}`,
		func(sys string) { writeSkill(t, filepath.Join(sys, "registry/skills"), "a") })
	writeSkill(t, filepath.Join(f.home, "registry/skills"), "b")

	w := do(t, f.r, http.MethodPost, "/api/skills/agents/helper/skills", map[string]string{"action": "all"})
	if w.Code != 200 {
		t.Fatalf("all: %d %s", w.Code, w.Body.String())
	}
	if got := f.agentSkills(t, "helper"); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("skills = %v", got)
	}
	if m := readJSONFile(t, filepath.Join(f.home, "registry/agents/helper/agent.json")); len(m) != 1 {
		t.Errorf("overlay = %v", m)
	}
	w = do(t, f.r, http.MethodPost, "/api/skills/agents/helper/skills", map[string]string{"action": "none"})
	if w.Code != http.StatusConflict || skillBody(t, w.Body.Bytes())["code"] != "SKILLS_WOULD_BE_EMPTY" {
		t.Errorf("none: %d %s", w.Code, w.Body.String())
	}
}
