package main

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestSkillForkRefusesExistingUserCopy(t *testing.T) {
	f := newSkillsFixture(t)
	f.sysSkill(t, "s", map[string]string{"SKILL.md": "---\nname: s\ndescription: d\n---\n", "b.md": "B"})
	w := do(t, f.r, http.MethodGet, "/api/skills/registry/s", nil)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	// The write dir already holds stray files but no SKILL.md, so the system
	// copy is still the source: the fork must refuse, never RemoveAll.
	user := filepath.Join(f.home, "registry/skills/s")
	if err := os.MkdirAll(user, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(user, "extra.md"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	w = putSkill(t, f, "s", "---\nname: s\ndescription: d\n---\nnew\n")
	if w.Code != http.StatusConflict {
		t.Fatalf("want 409, got %d %s", w.Code, w.Body.String())
	}
	if b, err := os.ReadFile(filepath.Join(user, "extra.md")); err != nil || string(b) != "keep" {
		t.Errorf("stray file touched: %v %q", err, b)
	}
}

func TestSkillExistingUserCopyEditedInPlace(t *testing.T) {
	f := newSkillsFixture(t)
	dir := filepath.Join(f.sys, "registry/skills/s")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: s\ndescription: d\n---\n"), 0o644)
	user := filepath.Join(f.home, "registry/skills/s")
	_ = os.MkdirAll(user, 0o755)
	// A user copy with its own SKILL.md already exists: it wins lookups, so the
	// PUT edits it in place (no fork, no 409) and the system copy is untouched.
	_ = os.WriteFile(filepath.Join(user, "SKILL.md"), []byte("---\nname: s\ndescription: u\n---\n"), 0o644)
	if w := putSkill(t, f, "s", "---\nname: s\ndescription: u\n---\nedit\n"); w.Code != 200 {
		t.Fatalf("put: %d %s", w.Code, w.Body.String())
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "SKILL.md")); string(b) != "---\nname: s\ndescription: d\n---\n" {
		t.Errorf("system copy touched")
	}
}

func TestSkillForkSymlinkCycle(t *testing.T) {
	f := newSkillsFixture(t)
	dir := f.sysSkill(t, "s", map[string]string{"SKILL.md": "---\nname: s\ndescription: d\n---\n", "references/a.md": "A"})
	if err := os.Symlink(".", filepath.Join(dir, "loop")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(".", filepath.Join(dir, "references", "up")); err != nil {
		t.Fatal(err)
	}
	if w := putSkill(t, f, "s", "---\nname: s\ndescription: d\n---\nnew\n"); w.Code != 200 {
		t.Fatalf("put: %d %s", w.Code, w.Body.String())
	}
	user := filepath.Join(f.home, "registry/skills/s")
	if _, err := os.Stat(filepath.Join(user, "references/a.md")); err != nil {
		t.Errorf("a.md missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(user, "loop")); !os.IsNotExist(err) {
		t.Errorf("loop was copied")
	}
	if st, _ := os.Stat(user); st == nil || st.Mode().Perm() != 0o755 {
		t.Errorf("root mode = %v", st)
	}
}
