package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func putSkill(t *testing.T, f skillsFixture, name, content string) *httptest.ResponseRecorder {
	t.Helper()
	w := do(t, f.r, http.MethodGet, "/api/skills/registry/"+name, nil)
	var mtime time.Time
	_ = mtime.UnmarshalJSON([]byte(`"` + skillBody(t, w.Body.Bytes())["mtime"].(string) + `"`))
	return do(t, f.r, http.MethodPut, "/api/skills/registry/"+name, map[string]any{"content": content, "mtime": mtime})
}

func TestSkillHigherDirEditedInPlace(t *testing.T) {
	f := newSkillsFixture(t)
	// $OMNIS_HOME/skills sits above registry/skills in the search chain.
	dir := filepath.Join(f.home, "skills", "h")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: h\ndescription: d\n---\nold\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	w := do(t, f.r, http.MethodGet, "/api/skills/registry/h", nil)
	if skillBody(t, w.Body.Bytes())["deletable"] != false {
		t.Errorf("deletable should be false: %s", w.Body.String())
	}
	if w := putSkill(t, f, "h", "---\nname: h\ndescription: d\n---\nnew\n"); w.Code != 200 {
		t.Fatalf("put: %d %s", w.Code, w.Body.String())
	}
	b, _ := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if string(b) != "---\nname: h\ndescription: d\n---\nnew\n" {
		t.Errorf("not edited in place: %q", b)
	}
	if _, err := os.Stat(filepath.Join(f.home, "registry/skills/h")); !os.IsNotExist(err) {
		t.Errorf("registry copy created")
	}
	w = do(t, f.r, http.MethodDelete, "/api/skills/registry/h", nil)
	if w.Code != 409 || !strings.Contains(w.Body.String(), dir) {
		t.Errorf("delete: %d %s", w.Code, w.Body.String())
	}
}

func TestSkillDeletableValues(t *testing.T) {
	f := newSkillsFixture(t)
	f.sysSkill(t, "s", map[string]string{"SKILL.md": "---\nname: s\ndescription: d\n---\n"})
	u := filepath.Join(f.home, "registry/skills/u")
	if err := os.MkdirAll(u, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(u, "SKILL.md"), []byte("---\nname: u\ndescription: d\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := filepath.Join(f.home, "skills", "h")
	_ = os.MkdirAll(h, 0o755)
	_ = os.WriteFile(filepath.Join(h, "SKILL.md"), []byte("---\nname: h\ndescription: d\n---\n"), 0o644)
	w := do(t, f.r, http.MethodGet, "/api/skills/registry", nil)
	got := map[string]any{}
	for _, it := range skillBody(t, w.Body.Bytes())["skills"].([]any) {
		m := it.(map[string]any)
		got[m["name"].(string)] = m["deletable"]
	}
	if got["u"] != true || got["s"] != false || got["h"] != false {
		t.Errorf("deletable = %v", got)
	}
}

func TestSkillForkFollowsSymlinksAndKeepsModes(t *testing.T) {
	f := newSkillsFixture(t)
	real := filepath.Join(t.TempDir(), "real")
	for rel, c := range map[string]string{"SKILL.md": "---\nname: s\ndescription: d\n---\n", "b.md": "B", "scripts/x.sh": "#!/bin/sh\n", "shared/z.md": "Z"} {
		p := filepath.Join(real, rel)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.Chmod(filepath.Join(real, "scripts/x.sh"), 0o755)
	if err := os.Symlink("shared", filepath.Join(real, "linked")); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	_ = os.WriteFile(filepath.Join(outside, "secret"), []byte("x"), 0o644)
	if err := os.Symlink(outside, filepath.Join(real, "escape")); err != nil {
		t.Fatal(err)
	}
	reg := filepath.Join(f.sys, "registry/skills")
	_ = os.MkdirAll(reg, 0o755)
	if err := os.Symlink(real, filepath.Join(reg, "s")); err != nil {
		t.Fatal(err)
	}
	if w := putSkill(t, f, "s", "---\nname: s\ndescription: d\n---\nnew\n"); w.Code != 200 {
		t.Fatalf("put: %d %s", w.Code, w.Body.String())
	}
	user := filepath.Join(f.home, "registry/skills/s")
	for _, rel := range []string{"b.md", "scripts/x.sh", "shared/z.md", "linked/z.md"} {
		if _, err := os.Stat(filepath.Join(user, rel)); err != nil {
			t.Errorf("missing %s: %v", rel, err)
		}
	}
	if st, _ := os.Stat(filepath.Join(user, "scripts/x.sh")); st == nil || st.Mode().Perm() != 0o755 {
		t.Errorf("x.sh mode = %v", st)
	}
	if _, err := os.Stat(filepath.Join(user, "escape")); !os.IsNotExist(err) {
		t.Errorf("escaping symlink copied")
	}
	ents, _ := os.ReadDir(filepath.Join(f.home, "registry/skills"))
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".tmp-") {
			t.Errorf("temp dir left: %s", e.Name())
		}
	}
}
