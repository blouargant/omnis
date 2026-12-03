package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

type skillsFixture struct {
	r    http.Handler
	sys  string
	home string
}

func newSkillsFixture(t *testing.T) skillsFixture {
	t.Helper()
	sys, home := agentLayersSetup(t)
	seedTwoAgentFleet(t, sys, `{"agents":["leader","helper"],"squads":[{"name":"System","leader":"leader","members":["helper"]}]}`)
	// The agent registry read dir is first-existing-wins, fixed when deps are
	// resolved: seed the user layer so link/unlink read what they wrote.
	for _, n := range []string{"leader", "helper"} {
		b, err := os.ReadFile(filepath.Join(sys, "registry/agents", n, "agent.json"))
		if err != nil {
			t.Fatal(err)
		}
		d := filepath.Join(home, "registry/agents", n)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "agent.json"), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg := configFiles{Agent: filepath.Join(sys, "agents.json")}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	registerSkillsRoutes(r.Group("/api/skills"), resolveSkillsDeps(cfg))
	return skillsFixture{r: r, sys: sys, home: home}
}

// setAgentSkills gives the agent's user-layer copy an explicit skills list.
func (f skillsFixture) setAgentSkills(t *testing.T, name string, skills ...string) {
	t.Helper()
	p := filepath.Join(f.home, "registry/agents", name, "agent.json")
	m := map[string]any{}
	if b, err := os.ReadFile(p); err == nil {
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
	}
	m["skills"] = skills
	b, _ := json.Marshal(m)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f skillsFixture) sysSkill(t *testing.T, name string, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(f.sys, "registry/skills", name)
	for rel, content := range files {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func skillBody(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("json: %v: %s", err, body)
	}
	return m
}

func (f skillsFixture) agentSkills(t *testing.T, name string) []string {
	t.Helper()
	w := do(t, f.r, http.MethodGet, "/api/skills/agents", nil)
	var out struct {
		Agents []struct {
			Name   string   `json:"name"`
			Skills []string `json:"skills"`
		} `json:"agents"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	for _, a := range out.Agents {
		if a.Name == name {
			return a.Skills
		}
	}
	return nil
}

func TestSkillForkCopiesWholeDirectory(t *testing.T) {
	f := newSkillsFixture(t)
	f.sysSkill(t, "s", map[string]string{
		"SKILL.md":        "---\nname: s\ndescription: d\n---\nold\n",
		"references/a.md": "A",
		"b.md":            "B",
	})
	w := do(t, f.r, http.MethodGet, "/api/skills/registry/s", nil)
	if w.Code != 200 {
		t.Fatalf("get: %d %s", w.Code, w.Body.String())
	}
	var mtime time.Time
	_ = mtime.UnmarshalJSON([]byte(`"` + skillBody(t, w.Body.Bytes())["mtime"].(string) + `"`))
	w = do(t, f.r, http.MethodPut, "/api/skills/registry/s", map[string]any{
		"content": "---\nname: s\ndescription: d\n---\nnew\n", "mtime": mtime,
	})
	if w.Code != 200 {
		t.Fatalf("put: %d %s", w.Code, w.Body.String())
	}
	user := filepath.Join(f.home, "registry/skills/s")
	for _, rel := range []string{"SKILL.md", "references/a.md", "b.md"} {
		if _, err := os.Stat(filepath.Join(user, rel)); err != nil {
			t.Errorf("user copy misses %s: %v", rel, err)
		}
	}
	b, _ := os.ReadFile(filepath.Join(user, "SKILL.md"))
	if string(b) != "---\nname: s\ndescription: d\n---\nnew\n" {
		t.Errorf("SKILL.md = %q", b)
	}
}

func TestSkillDeleteShippedOnlyRefused(t *testing.T) {
	f := newSkillsFixture(t)
	dir := f.sysSkill(t, "s", map[string]string{"SKILL.md": "---\nname: s\ndescription: d\n---\n"})
	w := do(t, f.r, http.MethodDelete, "/api/skills/registry/s", nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("want 409, got %d %s", w.Code, w.Body.String())
	}
	if skillBody(t, w.Body.Bytes())["code"] != "NOT_IN_USER_LAYER" {
		t.Errorf("code: %s", w.Body.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "SKILL.md")); err != nil {
		t.Errorf("system dir touched: %v", err)
	}
}

func TestSkillRevertKeepsAgentLinks(t *testing.T) {
	f := newSkillsFixture(t)
	f.sysSkill(t, "s", map[string]string{"SKILL.md": "---\nname: s\ndescription: d\n---\n"})
	// Fork: user copy exists.
	user := filepath.Join(f.home, "registry/skills/s")
	if err := os.MkdirAll(user, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(user, "SKILL.md"), []byte("---\nname: s\ndescription: mine\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// An agent with no skills list sees every skill and cannot be linked
	// (ALL_SKILLS): give helper an explicit list first.
	f.setAgentSkills(t, "helper", "other")
	if w := do(t, f.r, http.MethodPost, "/api/skills/agents/helper/skills/s", nil); w.Code != 204 {
		t.Fatalf("link: %d %s", w.Code, w.Body.String())
	}
	w := do(t, f.r, http.MethodDelete, "/api/skills/registry/s", nil)
	if w.Code != 204 {
		t.Fatalf("delete: %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(user); !os.IsNotExist(err) {
		t.Errorf("user copy still there")
	}
	found := false
	for _, s := range f.agentSkills(t, "helper") {
		if s == "s" {
			found = true
		}
	}
	if !found {
		t.Errorf("agent lost its link")
	}
	w = do(t, f.r, http.MethodGet, "/api/skills/registry/s", nil)
	if got := skillBody(t, w.Body.Bytes())["layer"]; got != "system" {
		t.Errorf("layer = %v", got)
	}
}

func TestSkillUserOnlyDeleteUnchanged(t *testing.T) {
	f := newSkillsFixture(t)
	user := filepath.Join(f.home, "registry/skills/u")
	if err := os.MkdirAll(user, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(user, "SKILL.md"), []byte("---\nname: u\ndescription: d\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A second linked skill keeps the list non-empty once u is unlinked (an
	// empty list would mean every skill: see skills_links_test.go).
	f.sysSkill(t, "keep", map[string]string{"SKILL.md": "---\nname: keep\ndescription: d\n---\n"})
	f.setAgentSkills(t, "helper", "keep")
	for _, s := range []string{"keep", "u"} {
		if w := do(t, f.r, http.MethodPost, "/api/skills/agents/helper/skills/"+s, nil); w.Code != 204 {
			t.Fatalf("link %s: %d %s", s, w.Code, w.Body.String())
		}
	}
	w := do(t, f.r, http.MethodDelete, "/api/skills/registry/u", nil)
	if w.Code != 409 || skillBody(t, w.Body.Bytes())["code"] != "LINKED_IN_AGENTS" {
		t.Fatalf("want 409 LINKED_IN_AGENTS, got %d %s", w.Code, w.Body.String())
	}
	w = do(t, f.r, http.MethodDelete, "/api/skills/registry/u?force=1", nil)
	if w.Code != 204 {
		t.Fatalf("force: %d %s", w.Code, w.Body.String())
	}
	for _, s := range f.agentSkills(t, "helper") {
		if s == "u" {
			t.Errorf("agent still lists u")
		}
	}
}

func TestSkillListLayerAndRequires(t *testing.T) {
	f := newSkillsFixture(t)
	f.sysSkill(t, "s", map[string]string{
		"SKILL.md":      "---\nname: s\ndescription: d\n---\n",
		"requires.json": `{"requires":[{"command":"omnis-no-such-binary-xyz","label":"Nope","install":"pipx install nope"}]}`,
	})
	w := do(t, f.r, http.MethodGet, "/api/skills/registry", nil)
	if w.Code != 200 {
		t.Fatalf("list: %d %s", w.Code, w.Body.String())
	}
	items, _ := skillBody(t, w.Body.Bytes())["skills"].([]any)
	var item map[string]any
	for _, it := range items {
		if m := it.(map[string]any); m["name"] == "s" {
			item = m
		}
	}
	if item == nil {
		t.Fatalf("skill s missing: %s", w.Body.String())
	}
	if item["layer"] != "system" {
		t.Errorf("layer = %v", item["layer"])
	}
	reqs, _ := item["requires"].([]any)
	if len(reqs) != 1 {
		t.Fatalf("requires: %v", item["requires"])
	}
	r0 := reqs[0].(map[string]any)
	if r0["present"] != false || r0["install"] != "pipx install nope" {
		t.Errorf("requires[0] = %v", r0)
	}
}
