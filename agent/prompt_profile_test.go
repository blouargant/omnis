package agent

import (
	"path/filepath"
	"strings"
	"testing"
)

func resolveProfileSettings(t *testing.T, agents []AgentEntry, names, models string) RuntimeSettings {
	t.Helper()
	dir := t.TempDir()
	setupAgentsRegistry(t, dir, agents)
	path := filepath.Join(dir, "agent.json")
	mustWrite(t, path, []byte(`{"agents": [`+names+`]}`))
	mustWrite(t, filepath.Join(dir, "models.json"), []byte(models))
	rs, err := ResolveRuntimeSettings(Options{ConfigPath: path, ConfigPathStrict: true})
	if err != nil {
		t.Fatalf("ResolveRuntimeSettings() error = %v", err)
	}
	return rs
}

const profileModels = `{
  "providers": {"gw": {"kind": "openai_compat", "base_url": "https://gw.example/x", "api_key": "K"}},
  "models": {
    "lite":  {"provider_ref": "gw", "model": "Small", "prompt_profile": "light"},
    "plain": {"provider_ref": "gw", "model": "Simple"},
    "bad":   {"provider_ref": "gw", "model": "Odd", "prompt_profile": "Light!"}
  }
}`

func agentProfile(t *testing.T, rs RuntimeSettings, name string) string {
	t.Helper()
	cfg, ok := rs.AgentConfig(name)
	if !ok {
		t.Fatalf("%s config missing", name)
	}
	return cfg.PromptProfile
}

func TestAgentGetsModelProfile(t *testing.T) {
	rs := resolveProfileSettings(t, []AgentEntry{
		{Name: "leader", ModelRef: "lite"}, {Name: "investigator", ModelRef: "plain"},
	}, `"leader","investigator"`, profileModels)
	if got := agentProfile(t, rs, "leader"); got != "light" {
		t.Fatalf("leader profile = %q, want light", got)
	}
	if got := agentProfile(t, rs, "investigator"); got != "guided" {
		t.Fatalf("investigator profile = %q, want guided", got)
	}
}

func TestProfileFollowsLeaderInheritance(t *testing.T) {
	rs := resolveProfileSettings(t, []AgentEntry{
		{Name: "leader", ModelRef: "lite"}, {Name: "investigator"},
	}, `"leader","investigator"`, profileModels)
	if got := agentProfile(t, rs, "investigator"); got != "light" {
		t.Fatalf("inheriting agent profile = %q, want light", got)
	}
}

func TestProfileFollowsSingleModelOverride(t *testing.T) {
	rs := resolveProfileSettings(t, []AgentEntry{
		{Name: "leader", ModelRef: "plain"}, {Name: "investigator", ModelRef: "plain"},
	}, `"leader","investigator"`, profileModels)
	rs.OverrideModelRef, rs.OverrideModelEnabled = "lite", true
	applyModelOverride(&rs)
	if got := agentProfile(t, rs, "investigator"); got != "light" {
		t.Fatalf("override profile = %q, want light", got)
	}
}

func TestInvalidProfileNameIsWarning(t *testing.T) {
	rs := resolveProfileSettings(t, []AgentEntry{
		{Name: "leader", ModelRef: "bad"},
	}, `"leader"`, profileModels)
	if got := agentProfile(t, rs, "leader"); got != "guided" {
		t.Fatalf("profile = %q, want guided", got)
	}
	found := false
	for _, w := range rs.ConfigWarnings {
		if strings.Contains(w, "prompt_profile") && strings.Contains(w, "bad") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no warning in %v", rs.ConfigWarnings)
	}
}

func TestValidProfileName(t *testing.T) {
	for s, want := range map[string]bool{"light": true, "a-b_c1": true, "Light!": false, "": false, "1a": false, strings.Repeat("a", 33): false} {
		if validProfileName(s) != want {
			t.Fatalf("validProfileName(%q) != %v", s, want)
		}
	}
}
