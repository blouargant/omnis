package registries

import (
	"os"
	"path/filepath"
	"sort"
	"testing"
)

// agentTreeRef serves a fixed tree and a body per file path.
type agentTreeRef struct {
	tree  []TreeEntry
	files map[string]string
}

func (m agentTreeRef) ProviderName() string { return "fake" }
func (m agentTreeRef) AutoName() string     { return "fake" }
func (m agentTreeRef) TreeEntries(string) ([]TreeEntry, error) {
	return m.tree, nil
}
func (m agentTreeRef) RawFile(p, _ string) ([]byte, int, error) {
	if b, ok := m.files[p]; ok {
		return []byte(b), 200, nil
	}
	return nil, 404, nil
}
func (m agentTreeRef) DirFiles(string, string) ([]InstallableFile, error) { return nil, nil }

// TestBrowseAgentsListsDualFormatAgentOnce reproduces the omnis-registry
// layout: each agent directory ships both agent.json and a Claude-format
// agent.md describing the same agent. Browse used to list each agent twice.
func TestBrowseAgentsListsDualFormatAgentOnce(t *testing.T) {
	claude := func(name string) string {
		return "---\nname: " + name + "\ndescription: claude " + name + "\n---\nbody\n"
	}
	ref := agentTreeRef{
		tree: []TreeEntry{
			{Path: "Coding", Type: "tree"},
			{Path: "Coding/coder", Type: "tree"},
			{Path: "Coding/coder/agent.json", Type: "blob"},
			{Path: "Coding/coder/agent.md", Type: "blob"},
			{Path: "Coding/coder/instruction.md", Type: "blob"},
			// Native agent whose sibling .md is named after it.
			{Path: "Coding/debugger/agent.json", Type: "blob"},
			{Path: "Coding/debugger/debugger.md", Type: "blob"},
			// Claude-only agent: still listed.
			{Path: "DevOps/fluxcd/agent.md", Type: "blob"},
			// Claude file elsewhere naming a native agent: native wins.
			{Path: "Extra/coder.md", Type: "blob"},
		},
		files: map[string]string{
			"Coding/coder/agent.json":     `{"name":"coder","description":"native coder"}`,
			"Coding/coder/agent.md":       claude("coder"),
			"Coding/coder/instruction.md": "You code.",
			"Coding/debugger/agent.json":  `{"name":"debugger","description":"native debugger"}`,
			"Coding/debugger/debugger.md": claude("debugger"),
			"DevOps/fluxcd/agent.md":      claude("fluxcd"),
			"Extra/coder.md":              claude("coder"),
		},
	}
	got, err := BrowseAgents(ref, "", "")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	byName := map[string]AgentInfo{}
	for _, a := range got {
		names = append(names, a.Name)
		byName[a.Name] = a
	}
	sort.Strings(names)
	want := []string{"coder", "debugger", "fluxcd"}
	if len(names) != len(want) {
		t.Fatalf("got agents %v, want %v", names, want)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("got agents %v, want %v", names, want)
		}
	}
	if a := byName["coder"]; a.Format != "" || a.DirPath != "Coding/coder" || a.Description != "native coder" {
		t.Errorf("coder should be the native entry, got %+v", a)
	}
	if a := byName["debugger"]; a.Format != "" {
		t.Errorf("debugger should be the native entry, got %+v", a)
	}
	if a := byName["fluxcd"]; a.Format != FormatClaude {
		t.Errorf("fluxcd should be the Claude entry, got %+v", a)
	}
}

// A Claude-only agent's installed flag still reads the registry dir.
func TestBrowseAgentsInstalledFlag(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "coder"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "coder", AgentManifestFile), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	ref := agentTreeRef{
		tree: []TreeEntry{
			{Path: "coder/agent.json", Type: "blob"},
			{Path: "coder/agent.md", Type: "blob"},
		},
		files: map[string]string{
			"coder/agent.json": `{"name":"coder"}`,
			"coder/agent.md":   "---\nname: coder\n---\n",
		},
	}
	got, err := BrowseAgents(ref, "", dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !got[0].Installed {
		t.Fatalf("want one installed agent, got %+v", got)
	}
}
