package main

import (
	"archive/zip"
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/blouargant/omnis/agent"
	"github.com/blouargant/omnis/internal/paths"
)

// Plugin skill dirs are published during runtime resolution, after the server
// built its skills deps: the routes must still see them.
func TestSkillPluginDirsPublishedAfterDepsAreSeen(t *testing.T) {
	sys, home := pluginServerEnv(t, "", "")
	paths.SetPluginSkillDirs(nil)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	// Deps first, as server/main.go does, then the runtime resolution that
	// publishes the plugin skill dirs.
	registerSkillsRoutes(r.Group("/api/skills"), resolveSkillsDeps(configFiles{Agent: filepath.Join(sys, "agents.json")}))
	if _, err := agent.ResolveRuntimeSettings(agent.Options{ConfigPathStrict: true}); err != nil {
		t.Fatal(err)
	}
	f := skillsFixture{r: r, sys: sys, home: home}

	w := do(t, f.r, http.MethodGet, "/api/skills/registry", nil)
	var item map[string]any
	for _, it := range skillBody(t, w.Body.Bytes())["skills"].([]any) {
		if m := it.(map[string]any); m["name"] == "demo-skill" {
			item = m
		}
	}
	if item == nil || item["layer"] != "plugin" {
		t.Fatalf("plugin skill missing or wrong layer: %v", item)
	}
	if w := do(t, f.r, http.MethodGet, "/api/skills/registry/demo-skill", nil); w.Code != 200 {
		t.Fatalf("get: %d %s", w.Code, w.Body.String())
	}
	plugCopy := filepath.Join(os.Getenv("OMNIS_AGENTSKILLS_DIR"), "claude/demo/skills/demo-skill/SKILL.md")
	orig, err := os.ReadFile(plugCopy)
	if err != nil {
		t.Fatal(err)
	}
	if w := putSkill(t, f, "demo-skill", "---\nname: demo-skill\ndescription: d\n---\nedited\n"); w.Code != 200 {
		t.Fatalf("put: %d %s", w.Code, w.Body.String())
	}
	if b, err := os.ReadFile(filepath.Join(home, "registry/skills/demo-skill/SKILL.md")); err != nil || !strings.Contains(string(b), "edited") {
		t.Errorf("not forked into the user layer: %v %q", err, b)
	}
	if b, _ := os.ReadFile(plugCopy); string(b) != string(orig) {
		t.Errorf("plugin copy touched")
	}
}

func TestSkillCreateRefusesNameOfLowerLayer(t *testing.T) {
	f := newSkillsFixture(t)
	f.sysSkill(t, "s", map[string]string{"SKILL.md": "---\nname: s\ndescription: d\n---\nreal\n"})
	w := do(t, f.r, http.MethodPost, "/api/skills/registry", map[string]any{"name": "s"})
	if w.Code != http.StatusConflict || skillBody(t, w.Body.Bytes())["code"] != "NAME_TAKEN" {
		t.Fatalf("want 409 NAME_TAKEN, got %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(filepath.Join(f.home, "registry/skills/s")); !os.IsNotExist(err) {
		t.Errorf("something written: %v", err)
	}
}

func zipSkill(t *testing.T, name, body string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create(name + "/SKILL.md")
	_, _ = w.Write([]byte(body))
	_ = zw.Close()
	return buf.Bytes()
}

func uploadSkill(t *testing.T, f skillsFixture, query string, data []byte) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "s.zip")
	_, _ = fw.Write(data)
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/skills/registry/upload"+query, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	w := httptest.NewRecorder()
	f.r.ServeHTTP(w, req)
	return w
}

func TestSkillUploadOverLowerLayerNeedsOverwrite(t *testing.T) {
	f := newSkillsFixture(t)
	f.sysSkill(t, "s", map[string]string{"SKILL.md": "---\nname: s\ndescription: d\n---\nreal\n"})
	data := zipSkill(t, "s", "---\nname: s\ndescription: up\n---\nup\n")
	w := uploadSkill(t, f, "", data)
	if w.Code != http.StatusConflict || skillBody(t, w.Body.Bytes())["code"] != "NAME_TAKEN" {
		t.Fatalf("want 409 NAME_TAKEN, got %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(filepath.Join(f.home, "registry/skills/s")); !os.IsNotExist(err) {
		t.Errorf("something written: %v", err)
	}
	if w := uploadSkill(t, f, "?overwrite=1", data); w.Code != http.StatusCreated {
		t.Fatalf("overwrite: %d %s", w.Code, w.Body.String())
	}
	if b, _ := os.ReadFile(filepath.Join(f.home, "registry/skills/s/SKILL.md")); !strings.Contains(string(b), "up") {
		t.Errorf("upload not installed: %q", b)
	}
}

func TestSkillUploadTooLargeIs413(t *testing.T) {
	f := newSkillsFixture(t)
	w := uploadSkill(t, f, "", bytes.Repeat([]byte("x"), maxUploadCompressed+1024))
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("want 413, got %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "MiB") {
		t.Errorf("no size message: %s", w.Body.String())
	}
}

func TestCollectResourcesWalksWholeSkill(t *testing.T) {
	dir := t.TempDir()
	for _, rel := range []string{"SKILL.md", "projects.md", "apply/hub.md", "references/a.md", ".mcp-skill.json", ".git/config", "requires.json"} {
		p := filepath.Join(dir, rel)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := collectResources(dir)
	want := []string{"apply/hub.md", "projects.md", "references/a.md", "requires.json"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v want %v", got, want)
	}
	if got := collectResources(filepath.Join(dir, "missing")); got == nil || len(got) != 0 {
		t.Errorf("missing dir: %v", got)
	}
}
