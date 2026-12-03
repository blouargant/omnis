package main

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
)

func putSection(t *testing.T, name string, data any) (int, string) {
	t.Helper()
	r := newTestEngine(t, editorFiles())
	w := do(t, r, http.MethodPut, "/api/config/parsed/"+name, map[string]any{"data": data})
	return w.Code, w.Body.String()
}

func TestPermissionsPutRejectsBadRule(t *testing.T) {
	for _, rule := range []any{map[string]any{"regex": "/(unclosed/"}, "Bash("} {
		p := seedConfigFile(t, "permissions.json", `{"permissions":{"allow":["Read"]}}`)
		before, _ := os.ReadFile(p)
		code, body := putSection(t, "permissions", map[string]any{"permissions": map[string]any{"allow": []any{rule}}})
		if code != http.StatusUnprocessableEntity || !strings.Contains(body, `allow rule`) {
			t.Fatalf("rule %v: want 422, got %d %s", rule, code, body)
		}
		after, _ := os.ReadFile(p)
		if string(before) != string(after) {
			t.Fatal("file changed")
		}
	}
}

func TestPermissionsPutRejectsUnknownMode(t *testing.T) {
	p := seedConfigFile(t, "permissions.json", `{"permissions":{"allow":["Read"]}}`)
	before, _ := os.ReadFile(p)
	code, body := putSection(t, "permissions", map[string]any{"permissions": map[string]any{"defaultMode": "yolo"}})
	if code != http.StatusUnprocessableEntity {
		t.Fatalf("want 422, got %d %s", code, body)
	}
	after, _ := os.ReadFile(p)
	if string(before) != string(after) {
		t.Fatal("file changed")
	}
}

func TestHooksPutRejectsBadMatcher(t *testing.T) {
	p := seedConfigFile(t, "hooks.json", `{"hooks":{}}`)
	before, _ := os.ReadFile(p)
	code, body := putSection(t, "hooks", map[string]any{"hooks": map[string]any{"PreToolUse": []any{
		map[string]any{"matcher": "(", "hooks": []any{map[string]any{"type": "command", "command": "x"}}},
	}}})
	if code != http.StatusUnprocessableEntity || !strings.Contains(body, `PreToolUse matcher \"(\"`) {
		t.Fatalf("want 422, got %d %s", code, body)
	}
	after, _ := os.ReadFile(p)
	if string(before) != string(after) {
		t.Fatal("file changed")
	}
}

// Several bad rules across tiers: the reported one is always the first in
// allow, ask, deny order (not map order).
func TestPermissionsPutReportsFirstBadRuleDeterministically(t *testing.T) {
	for i := 0; i < 20; i++ {
		msg := validateSectionPut("permissions", map[string]any{"permissions": map[string]any{
			"deny":  []any{"Bash("},
			"ask":   []any{"Edit("},
			"allow": []any{"Read("},
		}})
		if !strings.HasPrefix(msg, `allow rule "Read("`) {
			t.Fatalf("run %d: %s", i, msg)
		}
	}
}

func TestPutRejectsMalformedTombstones(t *testing.T) {
	bad := []struct{ name, data string }{
		{"permissions", `{"permissions":{"deny_removed":"Bash(rm *)"}}`},
		{"permissions", `{"permissions":{"allow_removed":{"rule":"Read"}}}`},
		{"hooks", `{"hooks_removed":"PreToolUse"}`},
		{"hooks", `{"hooks_removed":[{"event":"PreToolUse"}]}`},
		{"hooks", `{"hook_matchers_removed":["PreToolUse"]}`},
		{"hooks", `{"hook_matchers_removed":{"PreToolUse":{"matcher":"Bash"}}}`},
		{"hooks", `{"hook_matchers_removed":{"PreToolUse":["Bash"]}}`},
	}
	for _, tc := range bad {
		var data map[string]any
		if err := json.Unmarshal([]byte(tc.data), &data); err != nil {
			t.Fatal(err)
		}
		if msg := validateSectionPut(tc.name, data); msg == "" {
			t.Errorf("%s %s: accepted", tc.name, tc.data)
		}
	}
	good := []struct{ name, data string }{
		{"permissions", `{"permissions":{"deny_removed":["Bash(rm *)",{"regex":"x","tools":["Bash"]}]}}`},
		{"hooks", `{"hooks_removed":["Stop"],"hook_matchers_removed":{"PreToolUse":[{"matcher":"Bash","hooks":[]}]}}`},
	}
	for _, tc := range good {
		var data map[string]any
		_ = json.Unmarshal([]byte(tc.data), &data)
		if msg := validateSectionPut(tc.name, data); msg != "" {
			t.Errorf("%s %s: refused: %s", tc.name, tc.data, msg)
		}
	}
	// Through the route: 422, nothing written.
	p := seedConfigFile(t, "hooks.json", `{"hooks":{}}`)
	before, _ := os.ReadFile(p)
	code, body := putSection(t, "hooks", map[string]any{"hooks_removed": "PreToolUse"})
	if code != http.StatusUnprocessableEntity {
		t.Fatalf("want 422, got %d %s", code, body)
	}
	after, _ := os.ReadFile(p)
	if string(before) != string(after) {
		t.Fatal("file changed")
	}
}

func TestPermissionsPutAcceptsGoodRules(t *testing.T) {
	seedConfigFile(t, "permissions.json", `{"permissions":{}}`)
	code, body := putSection(t, "permissions", map[string]any{"permissions": map[string]any{
		"defaultMode": "acceptEdits", "allow": []any{"Read", map[string]any{"regex": "^ok"}}}})
	if code != http.StatusOK {
		t.Fatalf("%d %s", code, body)
	}
}
