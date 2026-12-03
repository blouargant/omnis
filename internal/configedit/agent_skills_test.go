package configedit

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func shipAgent(t *testing.T, sys, name string, entry map[string]any) {
	t.Helper()
	writeJSON(t, filepath.Join(sys, "registry", "agents", name, "agent.json"), entry)
	if err := os.WriteFile(filepath.Join(sys, "registry", "agents", name, "instruction.md"), []byte("shipped\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func userAgentPath(home, name string) string {
	return filepath.Join(home, "registry", "agents", name, "agent.json")
}

// (1) A shipped agent with an explicit list: the user overlay holds only the
// skills delta (old list + new), never the other fields nor instruction.md.
func TestLinkAgentSkillWritesSkillsDeltaOnly(t *testing.T) {
	sys, home, _ := layerEnv(t)
	shipAgent(t, sys, "coder", map[string]any{
		"name": "coder", "model_ref": "premium",
		"tools": []any{"fs"}, "skills": []any{"review", "debug"},
	})
	added, path, err := LinkAgentSkill("coder", "lint")
	if err != nil || !added {
		t.Fatalf("added=%v err=%v", added, err)
	}
	if path != userAgentPath(home, "coder") {
		t.Fatalf("path = %s", path)
	}
	overlay := readJSONFile(t, path)
	want := []any{"review", "debug", "lint"}
	if !reflect.DeepEqual(overlay["skills"], want) {
		t.Fatalf("skills = %v, want %v", overlay["skills"], want)
	}
	for k := range overlay {
		if k != "skills" && k != "name" {
			t.Fatalf("overlay froze field %q: %v", k, overlay)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "registry", "agents", "coder", "instruction.md")); err == nil {
		t.Fatal("instruction.md must not be written")
	}
	// Idempotent: a second link writes nothing new.
	again, _, err := LinkAgentSkill("coder", "lint")
	if err != nil || again {
		t.Fatalf("second link: added=%v err=%v", again, err)
	}
}

// (2) An agent with no skills list sees every skill: linking is refused and
// nothing is written.
func TestLinkAgentSkillRefusesAllSkillsAgent(t *testing.T) {
	for name, entry := range map[string]map[string]any{
		"absent": {"name": "helper", "tools": []any{"docs"}},
		"empty":  {"name": "helper", "tools": []any{"docs"}, "skills": []any{}},
	} {
		t.Run(name, func(t *testing.T) {
			sys, home, _ := layerEnv(t)
			shipAgent(t, sys, "helper", entry)
			_, _, err := LinkAgentSkill("helper", "lint")
			if !errors.Is(err, ErrAgentSeesAllSkills) {
				t.Fatalf("err = %v, want ErrAgentSeesAllSkills", err)
			}
			if _, err := os.Stat(userAgentPath(home, "helper")); err == nil {
				t.Fatal("nothing must be written")
			}
		})
	}
}

// (3) Unlinking the last skill of an explicit list is refused (empty = all).
func TestUnlinkAgentSkillRefusesEmptyingList(t *testing.T) {
	sys, home, _ := layerEnv(t)
	shipAgent(t, sys, "coder", map[string]any{"name": "coder", "skills": []any{"review"}})
	_, _, err := UnlinkAgentSkill("coder", "review")
	if !errors.Is(err, ErrSkillsWouldBeEmpty) {
		t.Fatalf("err = %v, want ErrSkillsWouldBeEmpty", err)
	}
	if _, err := os.Stat(userAgentPath(home, "coder")); err == nil {
		t.Fatal("nothing must be written")
	}
}

// Unlinking back to the shipped list removes the overlay entirely.
func TestUnlinkAgentSkillBackToShippedDropsOverlay(t *testing.T) {
	sys, home, _ := layerEnv(t)
	shipAgent(t, sys, "coder", map[string]any{"name": "coder", "skills": []any{"review"}})
	if _, _, err := LinkAgentSkill("coder", "lint"); err != nil {
		t.Fatal(err)
	}
	removed, _, err := UnlinkAgentSkill("coder", "lint")
	if err != nil || !removed {
		t.Fatalf("removed=%v err=%v", removed, err)
	}
	if _, err := os.Stat(userAgentPath(home, "coder")); err == nil {
		t.Fatal("overlay should be gone once the list matches the shipped one")
	}
}

// (4) A user overlay already holding other fields keeps them; the skills list
// is read from the merged entry, not from the overlay alone.
func TestLinkAgentSkillKeepsUserOverlayFields(t *testing.T) {
	sys, home, _ := layerEnv(t)
	shipAgent(t, sys, "coder", map[string]any{
		"name": "coder", "model_ref": "premium", "skills": []any{"review"},
	})
	writeJSON(t, userAgentPath(home, "coder"), map[string]any{"model_ref": "balanced", "max_tool_calls": 7})
	if _, _, err := LinkAgentSkill("coder", "lint"); err != nil {
		t.Fatal(err)
	}
	overlay := readJSONFile(t, userAgentPath(home, "coder"))
	if overlay["model_ref"] != "balanced" || overlay["max_tool_calls"] != float64(7) {
		t.Fatalf("user fields lost: %v", overlay)
	}
	if !reflect.DeepEqual(overlay["skills"], []any{"review", "lint"}) {
		t.Fatalf("skills = %v", overlay["skills"])
	}
	merged, err := MergedAgentEntry("coder")
	if err != nil {
		t.Fatal(err)
	}
	if merged["model_ref"] != "balanced" {
		t.Fatalf("merged model_ref = %v", merged["model_ref"])
	}
}

// A plugin agent (no registry file) is read from the base provider.
func TestLinkAgentSkillPluginBase(t *testing.T) {
	_, home, _ := layerEnv(t)
	SetAgentBaseProvider(func(name string) map[string]any {
		if name == "iaparc_lead" {
			return map[string]any{"name": "iaparc_lead", "skills": []any{"iaparc"}}
		}
		return nil
	})
	t.Cleanup(func() { SetAgentBaseProvider(nil) })
	if _, _, err := LinkAgentSkill("iaparc_lead", "lint"); err != nil {
		t.Fatal(err)
	}
	overlay := readJSONFile(t, userAgentPath(home, "iaparc_lead"))
	if !reflect.DeepEqual(overlay["skills"], []any{"iaparc", "lint"}) {
		t.Fatalf("skills = %v", overlay["skills"])
	}
}
