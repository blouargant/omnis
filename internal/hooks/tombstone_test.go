package hooks

import (
	"os"
	"path/filepath"
	"testing"
)

const (
	entryA = `{"matcher":"Bash","hooks":[{"type":"command","command":"a.sh","fail_closed":true}]}`
	entryB = `{"matcher":"Edit","hooks":[{"type":"command","command":"b.sh"}]}`
)

func writeHooks(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func preToolCommands(c *Config) []string {
	var out []string
	for _, m := range c.events[PreToolUse] {
		for _, h := range m.Hooks {
			out = append(out, h.Command)
		}
	}
	return out
}

func TestHooksMergeHonoursTombstones(t *testing.T) {
	dir := t.TempDir()
	base := writeHooks(t, dir, "base.json", `{"hooks":{"PreToolUse":[`+entryA+`,`+entryB+`],"Stop":[`+entryB+`]}}`)

	t.Run("matcher tombstone", func(t *testing.T) {
		// Same entry, keys in another order: still deep-equal.
		ov := writeHooks(t, dir, "ov1.json", `{"hook_matchers_removed":{"PreToolUse":[{"hooks":[{"fail_closed":true,"command":"a.sh","type":"command"}],"matcher":"Bash"}]}}`)
		r := NewReloader(base, []string{ov})
		got := preToolCommands(r.Snapshot())
		if len(got) != 1 || got[0] != "b.sh" {
			t.Fatalf("PreToolUse = %v, want [b.sh]", got)
		}
	})

	t.Run("not deep-equal keeps it", func(t *testing.T) {
		ov := writeHooks(t, dir, "ov2.json", `{"hook_matchers_removed":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"a.sh"}]}]}}`)
		r := NewReloader(base, []string{ov})
		if got := preToolCommands(r.Snapshot()); len(got) != 2 {
			t.Fatalf("PreToolUse = %v", got)
		}
	})

	t.Run("event tombstone", func(t *testing.T) {
		ov := writeHooks(t, dir, "ov3.json", `{"hooks_removed":["PreToolUse"]}`)
		r := NewReloader(base, []string{ov})
		s := r.Snapshot()
		if got := preToolCommands(s); len(got) != 0 {
			t.Fatalf("PreToolUse = %v", got)
		}
		if len(s.events[Stop]) != 1 {
			t.Fatalf("Stop lost")
		}
	})

	t.Run("layer tombstone after its additions", func(t *testing.T) {
		ov := writeHooks(t, dir, "ov4.json", `{"hooks":{"PreToolUse":[`+entryA+`]},"hook_matchers_removed":{"PreToolUse":[`+entryA+`]}}`)
		r := NewReloader(base, []string{ov})
		if got := preToolCommands(r.Snapshot()); len(got) != 1 || got[0] != "b.sh" {
			t.Fatalf("PreToolUse = %v", got)
		}
	})

	t.Run("plugin layer is never affected", func(t *testing.T) {
		ov := writeHooks(t, dir, "ov5.json", `{"hook_matchers_removed":{"PreToolUse":[`+entryA+`]}}`)
		plug := writeHooks(t, dir, "plugin.json", `{"hooks":{"PreToolUse":[`+entryA+`]},"hook_matchers_removed":{"PreToolUse":[`+entryB+`]},"hooks_removed":["Stop"]}`)
		r := NewReloader(base, []string{ov})
		r.SetPluginLayers([]PluginLayer{{Name: "p", Root: dir, Path: plug}})
		s := r.Snapshot()
		got := preToolCommands(s)
		if len(got) != 2 || got[0] != "b.sh" || got[1] != "a.sh" {
			t.Fatalf("PreToolUse = %v, want [b.sh a.sh]", got)
		}
		if len(s.events[Stop]) != 1 {
			t.Fatalf("a plugin's hooks_removed removed a config hook")
		}
	})
}

// RemovedBaseGuards names the shipped fail_closed entries a higher layer
// dropped (logged on each load); a plain hook dropped the same way is not one.
func TestRemovedBaseGuards(t *testing.T) {
	dir := t.TempDir()
	base, err := Load(writeHooks(t, dir, "g-base.json", `{"hooks":{"PreToolUse":[`+entryA+`,`+entryB+`]}}`))
	if err != nil {
		t.Fatal(err)
	}
	over, err := Load(writeHooks(t, dir, "g-ov.json", `{"hook_matchers_removed":{"PreToolUse":[`+entryA+`,`+entryB+`]}}`))
	if err != nil {
		t.Fatal(err)
	}
	got := RemovedBaseGuards(base, Merge(base, over))
	if len(got) != 1 || got[0] != `PreToolUse matcher "Bash"` {
		t.Fatalf("removed = %v", got)
	}
	ev, _ := Load(writeHooks(t, dir, "g-ev.json", `{"hooks_removed":["PreToolUse"]}`))
	if got := RemovedBaseGuards(base, Merge(base, ev)); len(got) != 1 {
		t.Fatalf("event tombstone: %v", got)
	}
	if got := RemovedBaseGuards(base, Merge(base)); len(got) != 0 {
		t.Fatalf("nothing removed: %v", got)
	}
}
