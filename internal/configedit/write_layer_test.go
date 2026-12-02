package configedit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// layerEnv isolates the three config layers: a temp system dir, a temp
// OMNIS_HOME and a temp cwd (the project layer). It returns (system, home, cwd).
func layerEnv(t *testing.T) (string, string, string) {
	t.Helper()
	sys, home, cwd := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("OMNIS_CONFIG_DIRS", "")
	t.Setenv("OMNIS_CONFIG_PATH", "")
	t.Setenv("OMNIS_SYSTEM_CONFIG_DIR", sys)
	t.Setenv("OMNIS_HOME", home)
	t.Chdir(cwd)
	return sys, home, cwd
}

func readJSONFile(t *testing.T, p string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("parse %s: %v", p, err)
	}
	return m
}

func TestWriteSectionToLayerUserDelta(t *testing.T) {
	sys, home, _ := layerEnv(t)
	a := map[string]any{"type": "http", "url": "https://a"}
	if err := os.WriteFile(filepath.Join(sys, "mcp_config.json"),
		[]byte(`{"servers":{"a":{"type":"http","url":"https://a"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	desired := map[string]any{"servers": map[string]any{
		"a": a,
		"b": map[string]any{"type": "http", "url": "https://x"},
	}}
	p, err := WriteSectionToLayer("mcp", desired, "user")
	if err != nil {
		t.Fatal(err)
	}
	if p != filepath.Join(home, "mcp_config.json") {
		t.Fatalf("path = %s", p)
	}
	servers, _ := readJSONFile(t, p)["servers"].(map[string]any)
	if _, ok := servers["b"]; !ok {
		t.Fatalf("b missing: %v", servers)
	}
	if _, ok := servers["a"]; ok {
		t.Fatalf("a should not be copied into the user layer: %v", servers)
	}
}

func TestWriteSectionToLayerLocalCreatesDir(t *testing.T) {
	_, home, cwd := layerEnv(t)
	desired := map[string]any{"servers": map[string]any{"b": map[string]any{"type": "http", "url": "https://x"}}}
	p, err := WriteSectionToLayer("mcp", desired, "local")
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(cwd, ".agents", "mcp_config.json")
	if !filepath.IsAbs(p) {
		t.Fatalf("path %q is not absolute", p)
	}
	if abs, _ := filepath.Abs(p); abs != want {
		t.Fatalf("path = %s, want %s", abs, want)
	}
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("local file not written: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "mcp_config.json")); err == nil {
		t.Fatal("user layer must not be written")
	}
}

func TestWriteSectionToLayerRejectsSystem(t *testing.T) {
	layerEnv(t)
	if _, err := WriteSectionToLayer("mcp", map[string]any{}, "system"); err == nil {
		t.Fatal("expected an error for the system layer")
	}
}

// I3: a layer outside the configured search chain would never be read.
func TestWriteSectionToLayerRefusesLayerOutsideChain(t *testing.T) {
	sys, _, _ := layerEnv(t)
	t.Setenv("OMNIS_CONFIG_DIRS", sys)
	if _, err := WriteSectionToLayer("mcp", map[string]any{"servers": map[string]any{}}, "user"); err == nil {
		t.Fatal("expected an error: $OMNIS_HOME is not in OMNIS_CONFIG_DIRS")
	}
}
