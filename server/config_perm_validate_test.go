package main

import (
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

func TestPermissionsPutAcceptsGoodRules(t *testing.T) {
	seedConfigFile(t, "permissions.json", `{"permissions":{}}`)
	code, body := putSection(t, "permissions", map[string]any{"permissions": map[string]any{
		"defaultMode": "acceptEdits", "allow": []any{"Read", map[string]any{"regex": "^ok"}}}})
	if code != http.StatusOK {
		t.Fatalf("%d %s", code, body)
	}
}
