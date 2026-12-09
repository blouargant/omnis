package agent

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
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

// profiledSettings: leader runs a "light" model, investigator a guided one.
func profiledSettings(global map[string]string, profiles map[string]map[string]string) RuntimeSettings {
	return RuntimeSettings{
		Agents: []RuntimeAgentConfig{
			{Name: "leader", PromptProfile: "light", TurnReminder: "LEADER-REMIND"},
			{Name: "investigator", PromptProfile: "guided"},
			{Name: "coder", PromptProfile: "light"},
			{Name: "omnis", PromptProfile: "light", TurnReminder: "ROUTER-REMIND"},
		},
		PromptOverrides: global,
		PromptProfiles:  profiles,
		reach:           newPromptReach(),
	}
}

func TestProfileTextWinsForItsAgentsOnly(t *testing.T) {
	rt := profiledSettings(map[string]string{"block.choice": "GLOBAL-CHOICE"},
		map[string]map[string]string{"light": {"block.choice": "LIGHT-CHOICE", "skills.rules": "LIGHT-SKILLS"}})
	if b := choicePolicyBlockFor(rt, "leader", false); !strings.Contains(b, "LIGHT-CHOICE") || strings.Contains(b, "GLOBAL-CHOICE") {
		t.Errorf("leader block:\n%s", b)
	}
	if b := choicePolicyBlockFor(rt, "investigator", false); !strings.Contains(b, "GLOBAL-CHOICE") || strings.Contains(b, "LIGHT-CHOICE") {
		t.Errorf("investigator block:\n%s", b)
	}
	if got := promptTextFor(rt, "skills.rules", "investigator", "DEF"); got != "DEF" {
		t.Errorf("investigator skills.rules = %q", got)
	}
	if got := promptTextFor(rt, "skills.rules", "leader", "DEF"); got != "LIGHT-SKILLS" {
		t.Errorf("leader skills.rules = %q", got)
	}
	// No agent ⇒ the global meaning.
	if got := promptText(rt, "block.choice", "DEF"); got != "GLOBAL-CHOICE" {
		t.Errorf("promptText = %q", got)
	}
	// memory.reminder dropped for the profile only.
	rt.PromptProfiles["light"]["memory.reminder"] = ""
	if r := memoryReminderText(rt, "leader"); r == nil || *r != "" {
		t.Errorf("leader memory reminder = %v", r)
	}
	if r := memoryReminderText(rt, "investigator"); r != nil {
		t.Errorf("investigator memory reminder = %q", *r)
	}
}

func TestTurnReminderPerProfile(t *testing.T) {
	rt := profiledSettings(nil, map[string]map[string]string{"light": {"turn_reminder.leader": "", "turn_reminder.coder": "X"}})
	cfg := func(n string) RuntimeAgentConfig {
		c, _ := rt.AgentConfig(n)
		return c
	}
	if got := turnReminderFor(rt, cfg("leader")); got != "" {
		t.Errorf("leader reminder = %q, want dropped", got)
	}
	if got := turnReminderFor(rt, cfg("coder")); got != "X" {
		t.Errorf("coder reminder = %q, want X", got)
	}
	plain := profiledSettings(nil, nil)
	c, _ := plain.AgentConfig("leader")
	if got := turnReminderFor(plain, c); got != "LEADER-REMIND" {
		t.Errorf("no profile reminder = %q", got)
	}
}

func TestRouterGetsNoRemindersWhateverProfile(t *testing.T) {
	rt := profiledSettings(nil, map[string]map[string]string{"light": {
		"turn_reminder.omnis": "ROUTER-X", "memory.reminder": "MEM-X", "memory.rules": "RULES-X"}})
	c, _ := rt.AgentConfig("omnis")
	rules, mem, turn := rootReminders(rt, c, true)
	if rules != "" || mem != nil || turn != "" {
		t.Errorf("router got rules=%q mem=%v turn=%q", rules, mem, turn)
	}
	rules, mem, turn = rootReminders(rt, c, false)
	if rules != "RULES-X" || mem == nil || *mem != "MEM-X" || turn != "ROUTER-X" {
		t.Errorf("answering root got rules=%q mem=%v turn=%q", rules, mem, turn)
	}
}

func TestProfileWarnings(t *testing.T) {
	_, lo := promptLayers(t)
	writeAgentDef(t, lo, "leader", `{"name": "leader", "enabled": true, "leader": true, "model_ref": "lite", "tools": []}`)
	mustWrite(t, filepath.Join(lo, "agents.json"), []byte(`{"agents": ["leader"], "router_squad": "none"}`))
	mustWrite(t, filepath.Join(lo, "models.json"), []byte(profileModels))
	writePromptFile(t, lo, `{
	  "prompts": {"turn_reminder.leader": "G"},
	  "profiles": {
	    "light": {"block.nope": "x", "turn_reminder.nobody": "y", "block.choice": "", "memory.reminder": "", "turn_reminder.leader": "Z"},
	    "unused": {"block.choice": "u"}
	  }
	}`)
	rt, err := ResolveRuntimeSettings(Options{})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	joined := strings.Join(rt.ConfigWarnings, "\n")
	for _, s := range []string{`"block.nope"`, `turn_reminder.nobody`, `"turn_reminder.leader": only valid inside a profile`, `"block.choice": empty text`, `"unused"`} {
		if strings.Count(joined, s) != 1 {
			t.Errorf("warnings lack exactly one %q:\n%s", s, joined)
		}
	}
	light := rt.PromptProfiles["light"]
	if light["turn_reminder.leader"] != "Z" {
		t.Errorf("light = %v", light)
	}
	if v, ok := light["memory.reminder"]; !ok || v != "" {
		t.Errorf("memory.reminder drop not kept: %v", light)
	}
	for _, id := range []string{"block.nope", "turn_reminder.nobody", "block.choice"} {
		if _, ok := light[id]; ok {
			t.Errorf("%s kept in profile", id)
		}
	}
	if _, ok := rt.PromptOverrides["turn_reminder.leader"]; ok {
		t.Errorf("global turn_reminder kept")
	}
}

func TestProfileReviewRules(t *testing.T) {
	_, lo := promptLayers(t)
	writeAgentDef(t, lo, "leader", `{"name": "leader", "enabled": true, "leader": true, "model_ref": "lite", "tools": []}`)
	mustWrite(t, filepath.Join(lo, "agents.json"), []byte(`{"agents": ["leader"], "router_squad": "none"}`))
	mustWrite(t, filepath.Join(lo, "models.json"), []byte(profileModels))
	writePromptFile(t, lo, `{"profiles": {
	  "light": {"tool.Read": "R", "turn_reminder.Leader": "MIXED"},
	  "guided": {"block.choice": "G"}
	}}`)
	rt, err := ResolveRuntimeSettings(Options{})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	joined := strings.Join(rt.ConfigWarnings, "\n")
	for _, s := range []string{"tool descriptions are global", "use prompts for guided agents"} {
		if strings.Count(joined, s) != 1 {
			t.Errorf("warnings lack exactly one %q:\n%s", s, joined)
		}
	}
	if _, ok := rt.PromptProfiles["guided"]; ok {
		t.Errorf("guided profile kept: %v", rt.PromptProfiles)
	}
	if _, ok := rt.PromptProfiles["light"]["tool.Read"]; ok {
		t.Errorf("tool.Read kept in profile")
	}
	cfg, _ := rt.AgentConfig("leader")
	if got := turnReminderFor(rt, cfg); got != "MIXED" {
		t.Errorf("turn_reminder.Leader not applied: %q", got)
	}
	// A profile tool text never reaches the tool description.
	rt.PromptProfiles["light"]["tool.Read"] = "PROFILE"
	if _, ok := toolOverride(rt, "Read"); ok {
		t.Errorf("profile tool text used")
	}
}

func TestGlobalOverrideShadowedByProfileWarns(t *testing.T) {
	_, lo := promptLayers(t)
	writeAgentDef(t, lo, "leader", `{"name": "leader", "enabled": true, "leader": true, "model_ref": "lite", "tools": []}`)
	mustWrite(t, filepath.Join(lo, "agents.json"), []byte(`{"agents": ["leader"], "router_squad": "none"}`))
	mustWrite(t, filepath.Join(lo, "models.json"), []byte(profileModels))
	writePromptFile(t, lo, `{
	  "prompts": {"memory.rules": "MINE", "block.choice": "MY-CHOICE"},
	  "profiles": {
	    "light": {"memory.rules": "LIGHT"},
	    "unused": {"block.choice": "U"}
	  }
	}`)
	rt, err := ResolveRuntimeSettings(Options{})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	joined := strings.Join(rt.ConfigWarnings, "\n")
	want := `prompt override "memory.rules": replaced by profile "light" for agents on that profile`
	if strings.Count(joined, want) != 1 {
		t.Errorf("warnings lack exactly one %q:\n%s", want, joined)
	}
	// A profile no model or agent uses shadows nothing.
	if strings.Contains(joined, `"block.choice": replaced`) {
		t.Errorf("unused profile reported as shadowing:\n%s", joined)
	}
}

// TestShippedPromptProfiles loads the repo's config/ (and registry/) as the
// only config layer: the shipped light profile must resolve with no warning,
// hold exactly the ids it was benched with, and premium must use it.
func TestShippedPromptProfiles(t *testing.T) {
	// The developer profile exports OMNIS_CONFIG_PATH, which bypasses the merge.
	t.Setenv("OMNIS_CONFIG_PATH", "")
	os.Unsetenv("OMNIS_CONFIG_PATH")
	_, lo := promptLayers(t)
	entries, err := os.ReadDir("../config")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		abs, _ := filepath.Abs(filepath.Join("../config", e.Name()))
		if err := os.Symlink(abs, filepath.Join(lo, e.Name())); err != nil {
			t.Fatal(err)
		}
	}
	reg, _ := filepath.Abs("../registry")
	if err := os.Symlink(reg, filepath.Join(lo, "registry")); err != nil {
		t.Fatal(err)
	}
	rt, err := ResolveRuntimeSettings(Options{})
	if err != nil {
		t.Fatalf("resolve shipped config: %v", err)
	}
	for _, w := range rt.ConfigWarnings {
		if strings.Contains(w, "prompt profile") || strings.Contains(w, "prompt override") || strings.Contains(w, "prompt_profile") {
			t.Errorf("shipped config warning: %s", w)
		}
	}
	var got []string
	for id := range rt.PromptProfiles["light"] {
		got = append(got, id)
	}
	sort.Strings(got)
	want := []string{"block.choice", "block.subagents", "memory.reminder", "memory.rules", "turn_reminder.leader"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("light profile ids = %v, want %v", got, want)
	}
	if p := rt.Models["premium"].PromptProfile; p != "light" {
		t.Errorf("premium profile = %q, want light", p)
	}
}
