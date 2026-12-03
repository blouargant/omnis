package main

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blouargant/omnis/internal/hooks"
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

func canon(t *testing.T, s string) string {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatal(err)
	}
	return canonicalJSON(v)
}

func originMap(t *testing.T, out map[string]any, key string) map[string]any {
	t.Helper()
	origins, _ := out["origins"].(map[string]any)
	if origins == nil {
		t.Fatalf("no origins: %v", out)
	}
	m, _ := origins[key].(map[string]any)
	if m == nil {
		t.Fatalf("no origins for %s: %v", key, origins)
	}
	return m
}

func TestPermissionsOriginsMarkLowestLayer(t *testing.T) {
	sys, user := layeredDirs(t)
	writeIn(t, sys, "permissions.json", `{"permissions":{"allow":["Read","Bash(ls *)"]}}`)
	writeIn(t, user, "permissions.json", `{"permissions":{"allow":["Bash(ls *)","Edit"],"deny":["Read(.env)"]}}`)
	out := getParsedMap(t, "permissions")
	allow := originMap(t, out, "permissions.allow")
	want := map[string]string{`"Read"`: "system", `"Bash(ls *)"`: "system", `"Edit"`: "user"}
	if len(allow) != len(want) {
		t.Fatalf("allow origins %v", allow)
	}
	for k, v := range want {
		if allow[k] != v {
			t.Errorf("%s: origin %v want %v", k, allow[k], v)
		}
	}
	if d := originMap(t, out, "permissions.deny"); d[`"Read(.env)"`] != "user" || len(d) != 1 {
		t.Errorf("deny origins %v", d)
	}
}

// Keyed by identity, not position: a tombstoned shipped rule leaves the
// others' origins intact, and an entry tombstoned then re-added by a higher
// layer reports that layer.
func TestPermissionsOriginsKeyedByIdentity(t *testing.T) {
	sys, user := layeredDirs(t)
	proj := t.TempDir()
	t.Chdir(proj)
	local := filepath.Join(proj, ".agents")
	if err := os.Mkdir(local, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OMNIS_CONFIG_DIRS", local+":"+user+":"+sys)
	writeIn(t, sys, "permissions.json", `{"permissions":{"deny":["S1",{"rule":"S2","reason":"r"}]}}`)
	writeIn(t, user, "permissions.json", `{"permissions":{"deny":["U1"],"deny_removed":["S1"]}}`)
	writeIn(t, local, "permissions.json", `{"permissions":{"deny":["S1"]}}`)
	out := getParsedMap(t, "permissions")
	deny := originMap(t, out, "permissions.deny")
	if deny[`"S1"`] == "system" || deny[`"S1"`] == "" {
		t.Errorf("re-added S1 origin %v", deny[`"S1"`])
	}
	if got := deny[canon(t, `{"reason":"r","rule":"S2"}`)]; got != "system" {
		t.Errorf("S2 origin %v (%v)", got, deny)
	}
	if deny[`"U1"`] != "user" {
		t.Errorf("U1 origin %v", deny[`"U1"`])
	}
}

func TestHooksOriginsKeyed(t *testing.T) {
	sys, user := layeredDirs(t)
	m1 := `{"matcher":"Bash","hooks":[{"type":"command","command":"a"}]}`
	m2 := `{"matcher":"Edit","hooks":[{"type":"command","command":"b"}]}`
	writeIn(t, sys, "hooks.json", `{"hooks":{"PreToolUse":[`+m1+`]}}`)
	writeIn(t, user, "hooks.json", `{"hooks":{"PreToolUse":[`+m2+`]}}`)
	out := getParsedMap(t, "hooks")
	pre := originMap(t, out, "hooks.PreToolUse")
	if pre[canon(t, m1)] != "system" || pre[canon(t, m2)] != "user" || len(pre) != 2 {
		t.Fatalf("origins %v", pre)
	}
}

// A PUT answers the origins after the write, so the client never keeps stale ones.
func TestPutReturnsOrigins(t *testing.T) {
	sys, _ := layeredDirs(t)
	writeIn(t, sys, "permissions.json", `{"permissions":{"deny":["S1","S2"]}}`)
	r := newTestEngine(t, editorFiles())
	w := do(t, r, http.MethodPut, "/api/config/parsed/permissions", map[string]any{"data": map[string]any{
		"permissions": map[string]any{"deny": []any{"S2", "U1"}}}})
	if w.Code != http.StatusOK {
		t.Fatalf("put %d %s", w.Code, w.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	deny := originMap(t, out, "permissions.deny")
	if deny[`"S2"`] != "system" || deny[`"U1"`] != "user" || len(deny) != 2 {
		t.Fatalf("deny origins %v", deny)
	}
}

func TestOriginsAbsentForOtherSections(t *testing.T) {
	layeredDirs(t)
	out := getParsedMap(t, "mcp")
	if _, ok := out["origins"]; ok {
		t.Fatal("origins on mcp")
	}
}

// Deleting the last (shipped) entry of an event writes per-entry tombstones,
// never hooks_removed, so an entry the package adds to that event later runs.
func TestDeleteLastShippedHookTombstonesEntries(t *testing.T) {
	sys, user := layeredDirs(t)
	shipped, err := os.ReadFile(filepath.Join("..", "config", "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	writeIn(t, sys, "hooks.json", string(shipped))
	r := newTestEngine(t, editorFiles())
	w := do(t, r, http.MethodPut, "/api/config/parsed/hooks", map[string]any{"data": map[string]any{"hooks": map[string]any{}}})
	if w.Code != http.StatusOK {
		t.Fatalf("put %d %s", w.Code, w.Body.String())
	}
	written, err := os.ReadFile(filepath.Join(user, "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	_ = json.Unmarshal(written, &doc)
	if _, ok := doc["hooks_removed"]; ok {
		t.Fatalf("hooks_removed written: %s", written)
	}
	rm, _ := doc["hook_matchers_removed"].(map[string]any)
	if l, _ := rm["PreToolUse"].([]any); len(l) == 0 {
		t.Fatalf("no PreToolUse tombstone: %s", written)
	}
	if out := getParsedMap(t, "hooks"); strings.Contains(mustJSON(t, out["data"]), "PreToolUse") {
		t.Fatalf("shipped hook still merged: %v", out["data"])
	}

	// The package later ships a new PreToolUse guard: it applies.
	var sysDoc map[string]any
	_ = json.Unmarshal(shipped, &sysDoc)
	ev := sysDoc["hooks"].(map[string]any)
	ev["PreToolUse"] = append(ev["PreToolUse"].([]any), map[string]any{
		"matcher": "Edit", "hooks": []any{map[string]any{"type": "command", "command": "new-guard"}}})
	writeIn(t, sys, "hooks.json", mustJSON(t, sysDoc))
	if out := getParsedMap(t, "hooks"); !strings.Contains(mustJSON(t, out["data"]), "new-guard") {
		t.Fatalf("new shipped hook hidden: %v", out["data"])
	}
	base, err := hooks.Load(filepath.Join(sys, "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	over, err := hooks.Load(filepath.Join(user, "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	got := hooks.Merge(base, over).Events(hooks.PreToolUse)
	if len(got) != 1 || got[0].Matcher != "Edit" {
		t.Fatalf("runtime PreToolUse = %+v, want only the new guard", got)
	}
}

// canonicalJSON is byte-identical to the web model's canonical().
func TestCanonicalJSONMatchesWebModel(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	samples := []string{
		`"Bash(rm *)"`,
		`{"rule":"Read(.env)","reason":"secrets","tools":["Read","Grep"],"cwd":"/home/x"}`,
		`{"z":{"b":[1,2.5,{"y":null,"a":true}],"a":"é—ü 日本 <&> \u2028"},"A":-0.000001,"m":1e21,"n":123456789012,"e":1.5e-7}`,
		`{"matcher":"Bash","hooks":[{"type":"command","command":"python3 \"x\"\\n\ty","timeout":60,"fail_closed":true}]}`,
		`{"\ud83d\ude00":1,"\uffff":2,"ctl":"\u0001\u001f\b\f"}`,
		`[[],{},"",0,false]`,
	}
	script := filepath.Join(t.TempDir(), "canon.js")
	model, _ := filepath.Abs(filepath.Join("..", "web", "settings", "permissions-model.js"))
	writeIn(t, filepath.Dir(script), "canon.js",
		`const m=require(`+mustJSON(t, model)+`);const s=JSON.parse(require("fs").readFileSync(0,"utf8"));`+
			`process.stdout.write(JSON.stringify(s.map((x)=>m.canonical(JSON.parse(x)))));`)
	cmd := exec.Command(node, script)
	cmd.Stdin = strings.NewReader(mustJSON(t, samples))
	raw, err := cmd.Output()
	if err != nil {
		t.Fatalf("node: %v", err)
	}
	var js []string
	if err := json.Unmarshal(raw, &js); err != nil {
		t.Fatal(err)
	}
	for i, s := range samples {
		if got := canon(t, s); got != js[i] {
			t.Errorf("sample %d:\n go %s\n js %s", i, got, js[i])
		}
	}
}
