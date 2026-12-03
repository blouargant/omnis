package configedit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func decodeJSON(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// Editing a shipped hook (dropping fail_closed) writes the new entry plus a
// per-matcher tombstone for the old one, so the merge yields ONE entry.
func TestHooksDiffWritesMatcherTombstone(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "config", "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	base := decodeJSON(t, string(data))
	k := base["hooks"].(map[string]any)["PreToolUse"].([]any)[0]

	desired := decodeJSON(t, string(data))
	kp := desired["hooks"].(map[string]any)["PreToolUse"].([]any)[0].(map[string]any)
	cmd := kp["hooks"].([]any)[0].(map[string]any)
	delete(cmd, "fail_closed")

	overlay := DiffSection("hooks.json", base, desired)
	added, _ := overlay["hooks"].(map[string]any)
	if got := added["PreToolUse"]; !reflect.DeepEqual(got, []any{kp}) {
		t.Fatalf("hooks.PreToolUse = %v", got)
	}
	removed, _ := overlay["hook_matchers_removed"].(map[string]any)
	if got := removed["PreToolUse"]; !reflect.DeepEqual(got, []any{k}) {
		t.Fatalf("hook_matchers_removed.PreToolUse = %v", got)
	}
	if _, ok := overlay["hooks_removed"]; ok {
		t.Fatalf("hooks_removed written for an event still present: %v", overlay)
	}

	// Round-trip through JSON, as a written overlay would.
	b, _ := json.Marshal(overlay)
	merged := MergeSection("hooks.json", []map[string]any{base, decodeJSON(t, string(b))})
	if !reflect.DeepEqual(merged, desired) {
		mb, _ := json.Marshal(merged)
		t.Fatalf("merge = %s", mb)
	}
}

// Dropping a whole event still writes hooks_removed.
func TestHooksDiffEventRemovalStillUsesHooksRemoved(t *testing.T) {
	base := decodeJSON(t, `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"command":"a"}]}],"Stop":[{"hooks":[{"command":"s"}]}]}}`)
	desired := decodeJSON(t, `{"hooks":{"Stop":[{"hooks":[{"command":"s"}]}]}}`)
	overlay := DiffSection("hooks.json", base, desired)
	if !reflect.DeepEqual(overlay["hooks_removed"], []any{"PreToolUse"}) {
		t.Fatalf("overlay = %v", overlay)
	}
	if _, ok := overlay["hook_matchers_removed"]; ok {
		t.Fatalf("overlay = %v", overlay)
	}
	merged := MergeSection("hooks.json", []map[string]any{base, overlay})
	if !reflect.DeepEqual(merged, desired) {
		t.Fatalf("merge = %v", merged)
	}
}

// Object tombstones in a valueList collection (permissions allow_removed with
// an object rule) remove by deep-equal too.
func TestPermissionsObjectTombstoneRemoves(t *testing.T) {
	base := decodeJSON(t, `{"permissions":{"allow":["Read",{"regex":"x","tools":["Bash"]}]}}`)
	over := decodeJSON(t, `{"permissions":{"allow_removed":[{"tools":["Bash"],"regex":"x"}]}}`)
	merged := MergeSection("permissions.json", []map[string]any{base, over})
	want := decodeJSON(t, `{"permissions":{"allow":["Read"]}}`)
	if !reflect.DeepEqual(merged, want) {
		t.Fatalf("merge = %v", merged)
	}
}

// A removal-only edit of a permission tier writes only the tombstone: the
// generic pass over "permissions" must not leave the rest of the base list in
// the overlay (it would fork every shipped rule into the user layer).
func TestPermissionsRemovalWritesOnlyTombstone(t *testing.T) {
	base := decodeJSON(t, `{"permissions":{"defaultMode":"default","allow":["Read","Grep","Glob"],"deny":["Bash(rm *)"]}}`)
	desired := decodeJSON(t, `{"permissions":{"defaultMode":"default","allow":["Read","Glob"],"deny":["Bash(rm *)"]}}`)
	overlay := DiffSection("permissions.json", base, desired)
	want := decodeJSON(t, `{"permissions":{"allow_removed":["Grep"]}}`)
	if !reflect.DeepEqual(overlay, want) {
		t.Fatalf("overlay = %v", overlay)
	}
	if merged := MergeSection("permissions.json", []map[string]any{base, overlay}); !reflect.DeepEqual(merged, desired) {
		t.Fatalf("round trip = %v", merged)
	}
	// A reorder alone writes nothing.
	reordered := decodeJSON(t, `{"permissions":{"defaultMode":"default","allow":["Glob","Read","Grep"],"deny":["Bash(rm *)"]}}`)
	if ov := DiffSection("permissions.json", base, reordered); ov != nil {
		t.Fatalf("reorder overlay = %v", ov)
	}
}
