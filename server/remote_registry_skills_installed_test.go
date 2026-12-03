package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// TestSkillBrowseSeesInstallDirCreatedAfterStart: the skills browse route's
// Installed flag used to read a skill directory picked once when the routes
// were mounted, so a skill installed into $OMNIS_HOME/registry/skills — a
// directory that did not exist at start — read "not installed" until a
// restart.
func TestSkillBrowseSeesInstallDirCreatedAfterStart(t *testing.T) {
	gin.SetMode(gin.TestMode)
	home := t.TempDir()
	t.Setenv("OMNIS_HOME", home)
	t.Setenv("OMNIS_CONFIG_DIRS", home)
	sys := filepath.Join(t.TempDir(), "etc")
	t.Setenv("OMNIS_SYSTEM_CONFIG_DIR", sys)
	// The system skill registry exists at start (as /etc/omnis does on a
	// packaged install), so it was the directory picked once at start.
	if err := os.MkdirAll(filepath.Join(sys, "registry", "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OMNIS_SKILLS_REGISTRY_DIR", "")

	// Fake Gitea serving one skill, "alpha", under skills/.
	gitea := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/branches/main"):
			fmt.Fprint(w, `{"commit":{"id":"abc"}}`)
		case strings.Contains(r.URL.Path, "/git/trees/"):
			fmt.Fprint(w, `{"tree":[{"path":"skills/alpha","type":"tree"},{"path":"skills/alpha/SKILL.md","type":"blob"}]}`)
		case strings.HasSuffix(r.URL.Path, "/raw/skills/alpha/SKILL.md"):
			fmt.Fprint(w, "---\nname: alpha\ndescription: a\n---\nbody\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer gitea.Close()
	prev := http.DefaultClient
	http.DefaultClient = gitea.Client()
	defer func() { http.DefaultClient = prev }()

	host := strings.TrimPrefix(gitea.URL, "https://")
	regs := fmt.Sprintf(`[{"id":"r1","name":"t","url":"https://%s/o/repo/src/branch/main/skills","provider":"gitea","kind":"skills"}]`, host)
	if err := os.WriteFile(filepath.Join(home, "remote_registries.json"), []byte(regs), 0o644); err != nil {
		t.Fatal(err)
	}

	// Mount the routes while $OMNIS_HOME/registry/skills does not exist yet.
	deps := resolveSkillsDeps(configFiles{})
	r := gin.New()
	registerSkillsRoutes(r.Group("/api/skills"), deps)

	browse := func() bool {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/skills/remotes/r1/browse", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("browse: HTTP %d %s", w.Code, w.Body.String())
		}
		var resp struct {
			Skills []struct {
				Name      string `json:"name"`
				Installed bool   `json:"installed"`
			} `json:"skills"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if len(resp.Skills) != 1 || resp.Skills[0].Name != "alpha" {
			t.Fatalf("want skill alpha, got %+v", resp.Skills)
		}
		return resp.Skills[0].Installed
	}

	if browse() {
		t.Fatal("alpha reported installed before any install")
	}
	dir := filepath.Join(home, "registry", "skills", "alpha")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: alpha\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !browse() {
		t.Fatal("alpha installed after start but browse still reports it not installed")
	}
}
