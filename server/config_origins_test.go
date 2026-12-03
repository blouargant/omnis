package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// layeredDirs sets up a system and a user layer; returns their dirs.
func layeredDirs(t *testing.T) (sys, user string) {
	t.Helper()
	sys, user = t.TempDir(), t.TempDir()
	t.Setenv("OMNIS_HOME", user)
	t.Setenv("OMNIS_SYSTEM_CONFIG_DIR", sys)
	t.Setenv("OMNIS_CONFIG_DIRS", user+":"+sys)
	return
}

func writeIn(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func getParsedMap(t *testing.T, name string) map[string]any {
	t.Helper()
	r := newTestEngine(t, editorFiles())
	w := do(t, r, http.MethodGet, "/api/config/parsed/"+name, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("get: %d %s", w.Code, w.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPermissionsOriginsMarkLowestLayer(t *testing.T) {
	sys, user := layeredDirs(t)
	writeIn(t, sys, "permissions.json", `{"permissions":{"allow":["Read","Bash(ls *)"]}}`)
	writeIn(t, user, "permissions.json", `{"permissions":{"allow":["Bash(ls *)","Edit"],"deny":["Read(.env)"]}}`)
	out := getParsedMap(t, "permissions")
	origins, _ := out["origins"].(map[string]any)
	if origins == nil {
		t.Fatalf("no origins: %v", out)
	}
	data := out["data"].(map[string]any)["permissions"].(map[string]any)
	allow := data["allow"].([]any)
	got := origins["permissions.allow"].([]any)
	if len(got) != len(allow) {
		t.Fatalf("not aligned: %v vs %v", got, allow)
	}
	want := map[string]string{"Read": "system", "Bash(ls *)": "system", "Edit": "user"}
	for i, e := range allow {
		if got[i] != want[e.(string)] {
			t.Errorf("%v: origin %v want %v", e, got[i], want[e.(string)])
		}
	}
	if d := origins["permissions.deny"].([]any); len(d) != 1 || d[0] != "user" {
		t.Errorf("deny origins %v", d)
	}
}

func TestHooksOriginsAligned(t *testing.T) {
	sys, user := layeredDirs(t)
	m1 := `{"matcher":"Bash","hooks":[{"type":"command","command":"a"}]}`
	m2 := `{"matcher":"Edit","hooks":[{"type":"command","command":"b"}]}`
	writeIn(t, sys, "hooks.json", `{"hooks":{"PreToolUse":[`+m1+`]}}`)
	writeIn(t, user, "hooks.json", `{"hooks":{"PreToolUse":[`+m2+`]}}`)
	out := getParsedMap(t, "hooks")
	origins := out["origins"].(map[string]any)
	got := origins["hooks.PreToolUse"]
	if !reflect.DeepEqual(got, []any{"system", "user"}) {
		t.Fatalf("origins %v", got)
	}
}

func TestOriginsAbsentForOtherSections(t *testing.T) {
	layeredDirs(t)
	out := getParsedMap(t, "mcp")
	if _, ok := out["origins"]; ok {
		t.Fatal("origins on mcp")
	}
}
