package agent

import (
	"bytes"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveRuntimeSettingsPrecedence(t *testing.T) {
	t.Setenv("JSON_KEY_ENV", "resolved-json-key")

	dir := t.TempDir()
	setupAgentsRegistry(t, dir, []AgentEntry{
		{Name: "leader", ModelRef: "leader-default"},
		{Name: "investigator", Enabled: ptrBool(false)},
	})

	cfgPath := filepath.Join(dir, "agent.json")
	mustWrite(t, cfgPath, []byte(`{
  "skills_dir": "json-skills",
  "softskills_dir": "json-soft",
  "app_name": "json-app",
  "mcp_config_path": "json-mcp.json",
  "permissions_config_path": "json-perms.json",
  "agents": ["leader", "investigator"]
}`))
	mustWrite(t, filepath.Join(dir, "models.json"), []byte(`{
  "models": {
    "leader-default": {
      "provider": "anthropic",
      "model": "json-default-model",
      "base_url": "https://json-base/v1",
      "api_key": "JSON_KEY_ENV",
      "context_length": 200000,
      "input_token_price_per_million": 3,
      "output_token_price_per_million": 15
    }
  }
}`))

	runtime, err := ResolveRuntimeSettings(Options{
		ConfigPath:       cfgPath,
		ConfigPathStrict: true,
		AppName:          "cli-app",
	})
	if err != nil {
		t.Fatalf("ResolveRuntimeSettings() error = %v", err)
	}

	if got := runtime.AppName; got != "cli-app" {
		t.Fatalf("AppName = %q, want cli-app", got)
	}
	if got := runtime.MCPConfigPath; got != "json-mcp.json" {
		t.Fatalf("MCPConfigPath = %q, want json-mcp.json", got)
	}
	if got := runtime.PermissionsConfigPath; got != "json-perms.json" {
		t.Fatalf("PermissionsConfigPath = %q, want json-perms.json", got)
	}

	leader, ok := runtime.AgentConfig("leader")
	if !ok {
		t.Fatal("leader config missing")
	}
	if got := leader.Provider; got != "anthropic" {
		t.Fatalf("leader.Provider = %q, want anthropic", got)
	}
	if got := leader.Model; got != "json-default-model" {
		t.Fatalf("leader.Model = %q, want json-default-model", got)
	}
	if got := leader.BaseURL; got != "https://json-base/v1" {
		t.Fatalf("leader.BaseURL = %q, want https://json-base/v1", got)
	}
	if got := leader.APIKey; got != "resolved-json-key" {
		t.Fatalf("leader.APIKey = %q, want resolved-json-key", got)
	}
	if got := leader.ContextLength; got != 200000 {
		t.Fatalf("leader.ContextLength = %d, want 200000", got)
	}
	if got := leader.InputTokenPricePerMillion; got != 3 {
		t.Fatalf("leader.InputTokenPricePerMillion = %v, want 3", got)
	}
	if got := leader.OutputTokenPricePerMillion; got != 15 {
		t.Fatalf("leader.OutputTokenPricePerMillion = %v, want 15", got)
	}

	inv, ok := runtime.AgentConfig("investigator")
	if !ok {
		t.Fatal("investigator config missing")
	}
	if inv.Enabled {
		t.Fatal("investigator.Enabled = true, want false")
	}
	if inv.Leader {
		t.Fatal("investigator.Leader = true, want false")
	}
	// No model_ref of its own — inherits the leader's resolved model fields.
	if inv.Provider != "anthropic" || inv.Model != "json-default-model" {
		t.Fatalf("investigator = %#v, want inherited provider=anthropic model=json-default-model", inv)
	}
}

func TestResolveRuntimeSettingsBaseURLFromProviderEnv(t *testing.T) {
	dir := t.TempDir()
	setupAgentsRegistry(t, dir, []AgentEntry{
		{Name: "leader", ModelRef: "default"},
	})

	path := filepath.Join(dir, "agent.json")
	mustWrite(t, path, []byte(`{
  "agents": ["leader"]
}`))
	mustWrite(t, filepath.Join(dir, "models.json"), []byte(`{
  "providers": {
    "compat": {"kind": "openai_compat", "base_url": "BASE_URL_ENV"}
  },
  "models": {
    "default": {"provider_ref": "compat", "model": "fallback"}
  }
}`))
	t.Setenv("BASE_URL_ENV", "https://resolved-base-url/v1")

	runtime, err := ResolveRuntimeSettings(Options{ConfigPath: path, ConfigPathStrict: true})
	if err != nil {
		t.Fatalf("ResolveRuntimeSettings() error = %v", err)
	}
	leader, ok := runtime.AgentConfig("leader")
	if !ok {
		t.Fatal("leader config missing")
	}
	if got := leader.BaseURL; got != "https://resolved-base-url/v1" {
		t.Fatalf("leader.BaseURL = %q, want https://resolved-base-url/v1", got)
	}
}

// TestResolveRuntimeSettingsUnresolvedSerperKeyIsTreatedAsUnconfigured
// reproduces the production incident this fix addresses: agents.json
// declared "serper_key": "SERPER_KEY" (the documented, correct way to
// reference an env var), but SERPER_KEY was never exported into the process
// environment. resolveAPIKeyReference used to fall back to returning the
// literal name "SERPER_KEY" as the "key" — a non-empty, garbage credential
// that made fstools.NewSerperTools register a WebSearch tool (it only skips
// on an EMPTY key), which then beat the working DuckDuckGo fallback in the
// WebSearch provider precedence and failed authentication on every search.
// RuntimeSettings.SerperKey must come out empty so every consumer's existing
// "empty ⇒ not configured" path applies instead.
func TestResolveRuntimeSettingsUnresolvedSerperKeyIsTreatedAsUnconfigured(t *testing.T) {
	dir := t.TempDir()
	setupAgentsRegistry(t, dir, []AgentEntry{
		{Name: "leader"},
	})

	path := filepath.Join(dir, "agent.json")
	mustWrite(t, path, []byte(`{
  "agents": ["leader"],
  "serper_key": "SERPER_KEY"
}`))
	// Deliberately NOT set: t.Setenv("SERPER_KEY", ...) is absent, and make sure
	// nothing in the ambient test environment has leaked it in either.
	os.Unsetenv("SERPER_KEY")

	runtime, err := ResolveRuntimeSettings(Options{ConfigPath: path, ConfigPathStrict: true})
	if err != nil {
		t.Fatalf("ResolveRuntimeSettings() error = %v", err)
	}
	if runtime.SerperKey != "" {
		t.Fatalf("runtime.SerperKey = %q, want empty string (unresolved env-var reference must be treated as unconfigured, not used as a literal credential)", runtime.SerperKey)
	}
}

// TestResolveRuntimeSettingsResolvedSerperKeyUsesEnvValue is the positive
// counterpart: when the referenced variable IS set, its value must still be
// used (the documented, working case must not regress).
func TestResolveRuntimeSettingsResolvedSerperKeyUsesEnvValue(t *testing.T) {
	dir := t.TempDir()
	setupAgentsRegistry(t, dir, []AgentEntry{
		{Name: "leader"},
	})

	path := filepath.Join(dir, "agent.json")
	mustWrite(t, path, []byte(`{
  "agents": ["leader"],
  "serper_key": "SERPER_KEY"
}`))
	t.Setenv("SERPER_KEY", "a-real-serper-key-40-chars-xxxxxxxxxxxxxx")

	runtime, err := ResolveRuntimeSettings(Options{ConfigPath: path, ConfigPathStrict: true})
	if err != nil {
		t.Fatalf("ResolveRuntimeSettings() error = %v", err)
	}
	if runtime.SerperKey != "a-real-serper-key-40-chars-xxxxxxxxxxxxxx" {
		t.Fatalf("runtime.SerperKey = %q, want the resolved env value", runtime.SerperKey)
	}
}

func TestResolveRuntimeSettingsRejectsLegacyModelsInAgentsJSON(t *testing.T) {
	dir := t.TempDir()
	setupAgentsRegistry(t, dir, []AgentEntry{
		{Name: "leader"},
	})

	path := filepath.Join(dir, "agent.json")
	mustWrite(t, path, []byte(`{
  "agents": ["leader"],
  "models": {
    "default": {"provider": "openai_compat", "model": "fallback"}
  }
}`))

	_, err := ResolveRuntimeSettings(Options{ConfigPath: path, ConfigPathStrict: true})
	if err == nil {
		t.Fatal("ResolveRuntimeSettings() error = nil, want hard-break error for legacy models in agents.json")
	}
	if !strings.Contains(err.Error(), "models.json") {
		t.Fatalf("error %q should mention models.json migration path", err)
	}
}

func TestResolveRuntimeSettingsProviderRefInheritance(t *testing.T) {
	t.Setenv("PROVIDER_KEY_ENV", "resolved-provider-key")

	dir := t.TempDir()
	setupAgentsRegistry(t, dir, []AgentEntry{
		{Name: "leader", ModelRef: "anth"},
	})

	path := filepath.Join(dir, "agent.json")
	mustWrite(t, path, []byte(`{
  "agents": ["leader"]
}`))
	mustWrite(t, filepath.Join(dir, "models.json"), []byte(`{
  "providers": {
    "anthropic-prod": {
      "kind": "anthropic",
      "base_url": "https://api.anthropic.com",
      "api_key": "PROVIDER_KEY_ENV"
    }
  },
  "models": {
    "anth": {
      "provider_ref": "anthropic-prod",
      "model": "claude-sonnet-4-6",
      "context_length": 200000
    }
  }
}`))

	runtime, err := ResolveRuntimeSettings(Options{ConfigPath: path, ConfigPathStrict: true})
	if err != nil {
		t.Fatalf("ResolveRuntimeSettings() error = %v", err)
	}
	leader, ok := runtime.AgentConfig("leader")
	if !ok {
		t.Fatal("leader config missing")
	}
	if got := leader.Provider; got != "anthropic" {
		t.Fatalf("leader.Provider = %q, want anthropic (inherited from provider kind)", got)
	}
	if got := leader.BaseURL; got != "https://api.anthropic.com" {
		t.Fatalf("leader.BaseURL = %q, want https://api.anthropic.com", got)
	}
	if got := leader.APIKey; got != "resolved-provider-key" {
		t.Fatalf("leader.APIKey = %q, want resolved-provider-key", got)
	}
}

func TestResolveRuntimeSettingsPromptCacheDefault(t *testing.T) {
	dir := t.TempDir()
	setupAgentsRegistry(t, dir, []AgentEntry{
		{Name: "leader", ModelRef: "compat_default"},
		{Name: "investigator", ModelRef: "compat_off"},
		{Name: "helper", ModelRef: "oai_default"},
		{Name: "summariser", ModelRef: "oai_on"},
	})

	path := filepath.Join(dir, "agent.json")
	mustWrite(t, path, []byte(`{"agents": ["leader","investigator","helper","summariser"]}`))
	mustWrite(t, filepath.Join(dir, "models.json"), []byte(`{
  "providers": {
    "gw":  {"kind": "openai_compat", "base_url": "https://gw.example/x", "api_key": "K"},
    "oai": {"kind": "openai", "api_key": "K"}
  },
  "models": {
    "compat_default": {"provider_ref": "gw",  "model": "Premium"},
    "compat_off":     {"provider_ref": "gw",  "model": "Simple", "prompt_cache": false},
    "oai_default":    {"provider_ref": "oai", "model": "gpt-4o"},
    "oai_on":         {"provider_ref": "oai", "model": "gpt-4o", "prompt_cache": true}
  }
}`))

	runtime, err := ResolveRuntimeSettings(Options{ConfigPath: path, ConfigPathStrict: true})
	if err != nil {
		t.Fatalf("ResolveRuntimeSettings() error = %v", err)
	}

	cases := []struct {
		agent string
		want  bool
		why   string
	}{
		{"leader", true, "openai_compat with no prompt_cache defaults ON"},
		{"investigator", false, "openai_compat with explicit prompt_cache:false is OFF"},
		{"helper", false, "plain openai with no prompt_cache defaults OFF"},
		{"summariser", true, "plain openai with explicit prompt_cache:true is ON"},
	}
	for _, c := range cases {
		cfg, ok := runtime.AgentConfig(c.agent)
		if !ok {
			t.Fatalf("%s config missing", c.agent)
		}
		if cfg.PromptCache != c.want {
			t.Fatalf("%s PromptCache = %v, want %v (%s)", c.agent, cfg.PromptCache, c.want, c.why)
		}
	}
}

func TestResolveRuntimeSettingsMaxOutputTokens(t *testing.T) {
	dir := t.TempDir()
	setupAgentsRegistry(t, dir, []AgentEntry{
		{Name: "leader", ModelRef: "sonnet"},
		{Name: "investigator", ModelRef: "plain"},
	})

	path := filepath.Join(dir, "agent.json")
	mustWrite(t, path, []byte(`{"agents": ["leader","investigator"]}`))
	mustWrite(t, filepath.Join(dir, "models.json"), []byte(`{
  "providers": {"gw": {"kind": "openai_compat", "base_url": "https://gw.example/x", "api_key": "K"}},
  "models": {
    "sonnet": {"provider_ref": "gw", "model": "claude-sonnet-5-5", "max_output_tokens": 32000},
    "plain":  {"provider_ref": "gw", "model": "Simple"}
  }
}`))

	runtime, err := ResolveRuntimeSettings(Options{ConfigPath: path, ConfigPathStrict: true})
	if err != nil {
		t.Fatalf("ResolveRuntimeSettings() error = %v", err)
	}
	for agent, want := range map[string]int{"leader": 32000, "investigator": 0} {
		cfg, ok := runtime.AgentConfig(agent)
		if !ok {
			t.Fatalf("%s config missing", agent)
		}
		if cfg.MaxOutputTokens != want {
			t.Fatalf("%s MaxOutputTokens = %d, want %d", agent, cfg.MaxOutputTokens, want)
		}
		if got := selectionFromAgentConfig(cfg).MaxOutputTokens; got != want {
			t.Fatalf("%s selection MaxOutputTokens = %d, want %d", agent, got, want)
		}
	}
}

func TestResolveRuntimeSettingsUnknownProviderRef(t *testing.T) {
	dir := t.TempDir()
	setupAgentsRegistry(t, dir, []AgentEntry{
		{Name: "leader", ModelRef: "broken"},
	})

	path := filepath.Join(dir, "agent.json")
	mustWrite(t, path, []byte(`{"agents": ["leader"]}`))
	mustWrite(t, filepath.Join(dir, "models.json"), []byte(`{
  "models": {
    "broken": {"provider_ref": "missing", "model": "x"}
  }
}`))

	_, err := ResolveRuntimeSettings(Options{ConfigPath: path, ConfigPathStrict: true})
	if err == nil {
		t.Fatal("ResolveRuntimeSettings() error = nil, want unknown provider_ref error")
	}
}

func TestResolveRuntimeSettingsUnknownModelRef(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.json")
	mustWrite(t, path, []byte(`{
  "agents": [
    {"name": "leader", "model_ref": "does-not-exist"}
  ]
}`))

	_, err := ResolveRuntimeSettings(Options{ConfigPath: path, ConfigPathStrict: true})
	if err == nil {
		t.Fatal("ResolveRuntimeSettings() error = nil, want unknown model_ref error")
	}
}

func TestResolveRuntimeSettingsDefaultsWithoutConfigFile(t *testing.T) {
	// Pin path roots so assertions are stable regardless of the host's
	// real $HOME or ./config layout.
	home := t.TempDir()
	t.Setenv("OMNIS_HOME", home)
	t.Setenv("OMNIS_CONFIG_DIRS", home)

	runtime, err := ResolveRuntimeSettings(Options{})
	if err != nil {
		t.Fatalf("ResolveRuntimeSettings() error = %v", err)
	}
	if got := runtime.AppName; got != "omnis" {
		t.Fatalf("AppName = %q, want omnis", got)
	}
	if _, ok := runtime.AgentConfig("leader"); !ok {
		t.Fatal("default leader config missing")
	}
	if _, ok := runtime.AgentConfig("curator"); ok {
		t.Fatal("the removed curator agent is in the defaults")
	}
}

func TestResolveRuntimeSettingsModelOverride(t *testing.T) {
	writeConfig := func(t *testing.T, overrideJSON string) string {
		t.Helper()
		dir := t.TempDir()
		setupAgentsRegistry(t, dir, []AgentEntry{
			{Name: "leader", ModelRef: "premium"},
			{Name: "investigator", ModelRef: "cheap", Tools: []string{"fs"}},
		})
		path := filepath.Join(dir, "agent.json")
		mustWrite(t, path, []byte(`{"agents": ["leader", "investigator"]}`))
		mustWrite(t, filepath.Join(dir, "models.json"), []byte(`{
  "models": {
    "premium": {"provider": "openai_compat", "model": "big-model", "base_url": "https://premium.example", "context_length": 200000},
    "cheap":   {"provider": "openai_compat", "model": "small-model", "base_url": "https://cheap.example", "context_length": 32000}
  }`+overrideJSON+`
}`))
		return path
	}

	// Enabled → every agent runs on the override model.
	t.Run("enabled", func(t *testing.T) {
		path := writeConfig(t, `,
  "override_model_ref": "cheap",
  "override_model_enabled": true`)
		rs, err := ResolveRuntimeSettings(Options{ConfigPath: path, ConfigPathStrict: true})
		if err != nil {
			t.Fatalf("ResolveRuntimeSettings() error = %v", err)
		}
		for _, name := range []string{"leader", "investigator"} {
			cfg, ok := rs.AgentConfig(name)
			if !ok {
				t.Fatalf("%s config missing", name)
			}
			if cfg.Model != "small-model" || cfg.BaseURL != "https://cheap.example" || cfg.ModelRef != "cheap" {
				t.Fatalf("%s not forced onto override: model=%q base=%q ref=%q", name, cfg.Model, cfg.BaseURL, cfg.ModelRef)
			}
		}
	})

	// Disabled → each agent keeps its own model_ref.
	t.Run("disabled", func(t *testing.T) {
		path := writeConfig(t, `,
  "override_model_ref": "cheap",
  "override_model_enabled": false`)
		rs, err := ResolveRuntimeSettings(Options{ConfigPath: path, ConfigPathStrict: true})
		if err != nil {
			t.Fatalf("ResolveRuntimeSettings() error = %v", err)
		}
		leader, _ := rs.AgentConfig("leader")
		if leader.Model != "big-model" {
			t.Fatalf("leader.Model = %q, want big-model (override disabled)", leader.Model)
		}
		inv, _ := rs.AgentConfig("investigator")
		if inv.Model != "small-model" {
			t.Fatalf("investigator.Model = %q, want small-model (override disabled)", inv.Model)
		}
	})

	// Env override enables it and picks the ref, even when models.json is silent.
	t.Run("env", func(t *testing.T) {
		t.Setenv("OMNIS_OVERRIDE_MODEL_REF", "cheap")
		path := writeConfig(t, ``)
		rs, err := ResolveRuntimeSettings(Options{ConfigPath: path, ConfigPathStrict: true})
		if err != nil {
			t.Fatalf("ResolveRuntimeSettings() error = %v", err)
		}
		leader, _ := rs.AgentConfig("leader")
		if leader.Model != "small-model" {
			t.Fatalf("leader.Model = %q, want small-model (env override)", leader.Model)
		}
	})
}

// token_optimization / bash_output_filters_dir were removed (the bash output
// filters cost accuracy and saved nothing measurable). Configs written before
// the removal still carry the keys; they must keep resolving, the keys ignored.
func TestResolveRuntimeSettingsIgnoresRemovedTokenOptimizationKeys(t *testing.T) {
	dir := t.TempDir()
	setupAgentsRegistry(t, dir, []AgentEntry{
		{Name: "leader"},
	})

	path := filepath.Join(dir, "agent.json")
	mustWrite(t, path, []byte(`{
  "token_optimization": true,
  "bash_output_filters_dir": "config/custom-filters",
  "bash_timeout_seconds": 42,
  "agents": ["leader"]
}`))

	runtime, err := ResolveRuntimeSettings(Options{ConfigPath: path, ConfigPathStrict: true})
	if err != nil {
		t.Fatalf("ResolveRuntimeSettings() error = %v", err)
	}
	if got := runtime.BashTimeoutSeconds; got != 42 {
		t.Fatalf("BashTimeoutSeconds = %d, want 42 (sibling keys must still apply)", got)
	}
}

func TestResolveRuntimeSettingsStrictMissingConfig(t *testing.T) {
	_, err := ResolveRuntimeSettings(Options{ConfigPath: "does-not-exist.json", ConfigPathStrict: true})
	if err == nil {
		t.Fatal("ResolveRuntimeSettings() error = nil, want error for missing config")
	}
}

func TestResolveRuntimeSettingsRequiresLeader(t *testing.T) {
	dir := t.TempDir()
	setupAgentsRegistry(t, dir, []AgentEntry{
		{Name: "investigator"},
	})

	path := filepath.Join(dir, "agent.json")
	mustWrite(t, path, []byte(`{
  "agents": ["investigator"]
}`))

	_, err := ResolveRuntimeSettings(Options{ConfigPath: path, ConfigPathStrict: true})
	if err == nil {
		t.Fatal("ResolveRuntimeSettings() error = nil, want missing leader error")
	}
}

func TestDefaultAgentInstructionsDescribeEvidenceContract(t *testing.T) {
	// Set up a temp registry with instruction files.
	dir := t.TempDir()
	t.Setenv("OMNIS_HOME", dir)
	registryDir := filepath.Join(dir, "registry", "agents")
	if err := os.MkdirAll(registryDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", registryDir, err)
	}

	// Copy instruction files from the real registry.
	for _, name := range []string{"leader", "investigator", "summariser"} {
		srcPath := filepath.Join("..", "registry", "agents", name, "instruction.md")
		content, err := os.ReadFile(srcPath)
		if err != nil {
			t.Fatalf("reading %s: %v", srcPath, err)
		}
		dstDir := filepath.Join(registryDir, name)
		if err := os.MkdirAll(dstDir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dstDir, err)
		}
		dstPath := filepath.Join(dstDir, "instruction.md")
		if err := os.WriteFile(dstPath, content, 0o644); err != nil {
			t.Fatalf("writing %s: %v", dstPath, err)
		}
	}

	// Copy default instruction.
	defaultSrcPath := filepath.Join("..", "registry", "agents", "default.md")
	defaultContent, err := os.ReadFile(defaultSrcPath)
	if err != nil {
		t.Fatalf("reading %s: %v", defaultSrcPath, err)
	}
	defaultDstPath := filepath.Join(registryDir, "default.md")
	if err := os.WriteFile(defaultDstPath, defaultContent, 0o644); err != nil {
		t.Fatalf("writing %s: %v", defaultDstPath, err)
	}

	// Now run the tests with instructions available.
	tests := []struct {
		name string
		want []string
	}{
		{
			name: "leader",
			want: []string{
				"focused evidence questions to the 'investigator' sub-agent",
				"compact cited findings",
				"oversized raw tool output",
				"150-250 lines or 2k-4k tokens",
				"do not summarise concise investigator evidence briefs",
			},
		},
		{
			name: "investigator",
			want: []string{
				"compact evidence brief",
				"exact sources",
				"confidence",
				"open questions",
				"Quote only decisive excerpts",
			},
		},
		{
			name: "summariser",
			want: []string{
				"Preserve source anchors",
				"file paths",
				"line numbers",
				"resource ids",
				"Distinguish facts from guesses",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			instruction := defaultAgentInstruction(tt.name)
			for _, want := range tt.want {
				if !strings.Contains(instruction, want) {
					t.Fatalf("defaultAgentInstruction(%q) missing %q\n%s", tt.name, want, instruction)
				}
			}
		})
	}
}

// TestSubAgentCapabilitiesBlockStatesCallIsSynchronous pins the rule added after
// a knowledge_leader called web_agent SIX times in one turn (167k prompt tokens),
// narrating "le web_agent initialise encore ses outils / je vais attendre ses
// résultats". An agenttool call is synchronous and one-shot: the returned text is
// the final answer, so a leader must never wait on it or re-call it to "let it
// finish", and must stop after two unhelpful attempts.
func TestSubAgentCapabilitiesBlockStatesCallIsSynchronous(t *testing.T) {
	block := buildSubAgentCapabilitiesBlock([]RuntimeAgentConfig{
		{Name: "web_agent", Enabled: true, Tools: []string{"web"}},
	}, RuntimeSettings{})

	for _, want := range []string{
		"synchronous and one-shot",
		"complete, final answer",
		"no initialization phase",
		"never tell the user you are waiting",
		"identical re-call will reproduce it",
		"After two unhelpful attempts on the same sub-agent",
	} {
		if !strings.Contains(block, want) {
			t.Errorf("capabilities block missing %q", want)
		}
	}
}

func TestSubAgentCapabilitiesBlockIncludesRoleUsageGuidance(t *testing.T) {
	block := buildSubAgentCapabilitiesBlock([]RuntimeAgentConfig{
		{Name: "leader", Enabled: true, Leader: true},
		{Name: "investigator", Enabled: true, Tools: []string{"fs", "Skill"}},
		{Name: "summariser", Enabled: true, Tools: []string{}},
	}, RuntimeSettings{})

	want := []string{
		"**investigator**",
		"Delegate focused evidence questions here",
		"compact cited findings",
		"Do not routinely send these reports to summariser",
		"**summariser**",
		"Send oversized raw output",
		"lossy structured brief",
		"preserves source anchors",
	}
	for _, s := range want {
		if !strings.Contains(block, s) {
			t.Fatalf("capabilities block missing %q\n%s", s, block)
		}
	}
	if strings.Contains(block, "**leader**") {
		t.Fatalf("capabilities block should exclude the leader\n%s", block)
	}
}

func TestSubAgentCapabilitiesBlockIncludesBriefingGuidance(t *testing.T) {
	block := buildSubAgentCapabilitiesBlock([]RuntimeAgentConfig{
		{Name: "investigator", Enabled: true, Tools: []string{"fs"}},
	}, RuntimeSettings{})

	want := []string{
		"Briefing a sub-agent",
		"fresh session",
		"ONLY the `request` string",
		"file paths it should read",
		"prior findings",
		"20-line rule",
		"scratch file",
		"$OMNIS_HOME/logs/brief_",
	}
	for _, s := range want {
		if !strings.Contains(block, s) {
			t.Fatalf("capabilities block missing briefing guidance %q\n%s", s, block)
		}
	}
}

func TestSubAgentCapabilitiesBlockSurfacesMCPServers(t *testing.T) {
	block := buildSubAgentCapabilitiesBlock([]RuntimeAgentConfig{
		{Name: "investigator", Enabled: true, Tools: []string{"Bash", "mcp"}, MCPServers: []string{"github", "kubernetes"}},
		{Name: "summariser", Enabled: true, Tools: []string{"mcp"}},
		{Name: "web_agent", Enabled: true, Tools: []string{"Bash"}, MCPServers: []string{"github"}},
	}, RuntimeSettings{})

	if !strings.Contains(block, "MCP servers: github, kubernetes") {
		t.Fatalf("expected investigator MCP servers line in block:\n%s", block)
	}
	if strings.Contains(block, "**summariser**") && strings.Contains(block[strings.Index(block, "**summariser**"):], "MCP servers:") {
		t.Fatalf("summariser has no MCPServers configured; line should not appear\n%s", block)
	}
	if strings.Contains(block, "**web_agent**") && strings.Contains(block[strings.Index(block, "**web_agent**"):], "MCP servers:") {
		t.Fatalf("web_agent has no `mcp` tool group; line should not appear\n%s", block)
	}
}

func mustWrite(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// ptrBool is a helper to create a pointer to a boolean value for test struct initialization.
func ptrBool(b bool) *bool {
	return &b
}

// setupAgentsRegistry creates the registry/agents directory structure for tests.
// It writes each agent definition to registry/agents/{name}/agent.json and
// sets OMNIS_HOME to the base directory so paths.AgentsRegistryDir() resolves correctly.
func setupAgentsRegistry(t *testing.T, baseDir string, agents []AgentEntry) {
	t.Helper()
	t.Setenv("OMNIS_HOME", baseDir)
	// Isolate from the machine's INSTALLED registry. These agents land in the user
	// layer, and a per-agent agent.json is deep-merged across layers — so a test
	// agent named "helper" or "leader" silently inherits fields from /etc/omnis's
	// shipped definition of the same name. That made these tests depend on whatever
	// omnis happens to be installed: shipping `subagents` on the real helper broke
	// three of them, because the test's own agents list did not enable the target.
	t.Setenv("OMNIS_SYSTEM_CONFIG_DIR", filepath.Join(baseDir, "no-system-layer"))
	t.Setenv("OMNIS_AGENTSKILLS_DIR", "")
	registryDir := filepath.Join(baseDir, "registry", "agents")
	if err := os.MkdirAll(registryDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", registryDir, err)
	}

	for _, a := range agents {
		name := strings.ToLower(strings.TrimSpace(a.Name))
		if name == "" {
			continue
		}
		agentDir := filepath.Join(registryDir, name)
		if err := os.MkdirAll(agentDir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", agentDir, err)
		}

		agentPath := filepath.Join(agentDir, "agent.json")
		b, _ := json.Marshal(a)
		mustWrite(t, agentPath, b)

		// Copy instruction file if it exists in the real registry.
		srcInstructionPath := filepath.Join("..", "registry", "agents", name, "instruction.md")
		if content, err := os.ReadFile(srcInstructionPath); err == nil {
			dstInstructionPath := filepath.Join(agentDir, "instruction.md")
			mustWrite(t, dstInstructionPath, content)
		}
	}

	// Also copy the default instruction if it exists.
	if content, err := os.ReadFile(filepath.Join("..", "registry", "agents", "default.md")); err == nil {
		mustWrite(t, filepath.Join(registryDir, "default.md"), content)
	}
}

// The curator and reflector agents were removed with soft-skills. A config that
// still names them (a user overlay in $OMNIS_HOME can carry them for years) must
// keep loading: the names are ignored, never an error.
func TestRemovedAgentsInConfigAreIgnored(t *testing.T) {
	dir := t.TempDir()
	setupAgentsRegistry(t, dir, []AgentEntry{
		{Name: "leader"},
		{Name: "investigator"},
	})
	cfgPath := filepath.Join(dir, "agent.json")
	mustWrite(t, cfgPath, []byte(`{
  "agents": ["leader", "investigator", "curator", "reflector"],
  "squads": [{"name": "system", "leader": "leader", "members": ["investigator", "curator"]}]
}`))

	runtime, err := ResolveRuntimeSettings(Options{ConfigPath: cfgPath, ConfigPathStrict: true})
	if err != nil {
		t.Fatalf("ResolveRuntimeSettings() error = %v", err)
	}
	for _, name := range []string{"curator", "reflector"} {
		if _, ok := runtime.AgentConfig(name); ok {
			t.Fatalf("removed agent %q is still in RuntimeSettings", name)
		}
	}
	sq, ok := runtime.Squad("system")
	if !ok {
		t.Fatal("system squad missing")
	}
	if !equalStringSlice(sq.Members, []string{"investigator"}) {
		t.Fatalf("system squad members = %v, want [investigator]", sq.Members)
	}
}

func TestRemovedAgentRegistryForkIsIgnored(t *testing.T) {
	dir := t.TempDir()
	setupAgentsRegistry(t, dir, []AgentEntry{
		{Name: "leader"},
		{Name: "investigator"},
	})
	curatorDir := filepath.Join(dir, "registry", "agents", "curator")
	if err := os.MkdirAll(curatorDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(curatorDir, "agent.json"), []byte(`{"name":"curator","model_ref":"x"}`))
	cfgPath := filepath.Join(dir, "agent.json")
	mustWrite(t, cfgPath, []byte(`{"agents": ["leader", "investigator", "curator", "reflector"]}`))

	runtime, err := ResolveRuntimeSettings(Options{ConfigPath: cfgPath, ConfigPathStrict: true})
	if err != nil {
		t.Fatalf("ResolveRuntimeSettings() error = %v", err)
	}
	if _, ok := runtime.AgentConfig("curator"); ok {
		t.Fatal("removed agent curator is still in RuntimeSettings")
	}
	def, ok := runtime.DefaultSquad()
	if !ok {
		t.Fatal("default squad missing")
	}
	if containsString(def.Members, "curator") {
		t.Fatalf("synthesized default squad includes curator: %v", def.Members)
	}
}

func TestCuratorEnvIsIgnored(t *testing.T) {
	t.Setenv("OMNIS_CURATOR_ENABLED", "true")
	t.Setenv("OMNIS_CURATOR_MIN_TURNS", "5")
	t.Setenv("OMNIS_CURATOR_IDLE_TIMEOUT", "30m")
	dir := t.TempDir()
	setupAgentsRegistry(t, dir, []AgentEntry{{Name: "leader"}, {Name: "investigator"}})
	cfgPath := filepath.Join(dir, "agent.json")
	mustWrite(t, cfgPath, []byte(`{"agents": ["leader", "investigator"]}`))

	runtime, err := ResolveRuntimeSettings(Options{ConfigPath: cfgPath, ConfigPathStrict: true})
	if err != nil {
		t.Fatalf("ResolveRuntimeSettings() error = %v", err)
	}
	if _, ok := runtime.AgentConfig("curator"); ok {
		t.Fatal("curator agent was re-added by the env/options")
	}
}

// The removed-agents notice must not repeat on every resolution (each reload,
// plugin listing and parsed-config GET resolves the settings), and must name
// each removed agent once even when the config lists it in several places.
func TestRemovedAgentsNoticeIsLoggedOnceAndDeduplicated(t *testing.T) {
	dir := t.TempDir()
	setupAgentsRegistry(t, dir, []AgentEntry{
		{Name: "leader"},
		{Name: "investigator"},
	})
	cfgPath := filepath.Join(dir, "agent.json")
	mustWrite(t, cfgPath, []byte(`{
  "agents": ["leader", "investigator", "reflector", "curator"],
  "squads": [{"name": "system", "leader": "leader", "members": ["investigator", "curator", "reflector"]}]
}`))

	removedAgentsLog.mu.Lock()
	removedAgentsLog.last = ""
	removedAgentsLog.mu.Unlock()

	var buf bytes.Buffer
	prevOut, prevFlags := log.Writer(), log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(prevOut)
		log.SetFlags(prevFlags)
	})

	for i := 0; i < 2; i++ {
		if _, err := ResolveRuntimeSettings(Options{ConfigPath: cfgPath, ConfigPathStrict: true}); err != nil {
			t.Fatalf("ResolveRuntimeSettings() #%d error = %v", i+1, err)
		}
	}

	var notices []string
	for _, line := range strings.Split(buf.String(), "\n") {
		if strings.Contains(line, "ignoring removed agents") {
			notices = append(notices, line)
		}
	}
	if len(notices) != 1 {
		t.Fatalf("removed-agents notice logged %d times, want 1:\n%s", len(notices), buf.String())
	}
	if !strings.Contains(notices[0], "[curator reflector]") {
		t.Fatalf("notice = %q, want each name once and sorted: [curator reflector]", notices[0])
	}
}

func TestMCPDeferredBudget(t *testing.T) {
	resolve := func(t *testing.T, extra string, env string) (int, string) {
		t.Helper()
		dir := t.TempDir()
		setupAgentsRegistry(t, dir, []AgentEntry{{Name: "leader", ModelRef: "default"}})
		path := filepath.Join(dir, "agent.json")
		mustWrite(t, path, []byte(`{"agents": ["leader"]`+extra+`}`))
		mustWrite(t, filepath.Join(dir, "models.json"), []byte(`{
  "providers": {"compat": {"kind": "openai_compat", "base_url": "http://x"}},
  "models": {"default": {"provider_ref": "compat", "model": "m"}}
}`))
		t.Setenv("OMNIS_MCP_DEFERRED_BUDGET", env)
		var buf bytes.Buffer
		log.SetOutput(&buf)
		defer log.SetOutput(os.Stderr)
		rt, err := ResolveRuntimeSettings(Options{ConfigPath: path, ConfigPathStrict: true})
		if err != nil {
			t.Fatal(err)
		}
		return rt.MCPDeferredBudget, buf.String()
	}
	if got, _ := resolve(t, "", ""); got != 10000 {
		t.Fatalf("default = %d", got)
	}
	if got, _ := resolve(t, `, "mcp_deferred_budget": 0`, ""); got != 0 {
		t.Fatalf("zero = %d", got)
	}
	if got, _ := resolve(t, `, "mcp_deferred_budget": 3000`, ""); got != 3000 {
		t.Fatalf("file = %d", got)
	}
	if got, _ := resolve(t, `, "mcp_deferred_budget": -5`, ""); got != 0 {
		t.Fatalf("negative = %d", got)
	}
	if got, _ := resolve(t, `, "mcp_deferred_budget": 3000`, "7000"); got != 7000 {
		t.Fatalf("env = %d", got)
	}
	got, logs := resolve(t, `, "mcp_deferred_budget": 3000`, "abc")
	if got != 3000 || !strings.Contains(logs, "OMNIS_MCP_DEFERRED_BUDGET") {
		t.Fatalf("bad env: got %d, logs %q", got, logs)
	}
}

// The single-model override rewrites ModelRef on every agent; ConfiguredModelRef
// keeps what the agent itself declares, so the editor never shows (and saves)
// the override as each agent's own choice.
func TestConfiguredModelRefSurvivesOverride(t *testing.T) {
	dir := t.TempDir()
	setupAgentsRegistry(t, dir, []AgentEntry{
		{Name: "leader", ModelRef: "x"},
		{Name: "helper"},
	})
	cfgPath := filepath.Join(dir, "agent.json")
	mustWrite(t, cfgPath, []byte(`{"agents": ["leader", "helper"]}`))
	mustWrite(t, filepath.Join(dir, "models.json"), []byte(`{
  "override_model_enabled": true,
  "override_model_ref": "y",
  "models": {
    "x": {"provider": "openai", "model": "mx"},
    "y": {"provider": "openai", "model": "my"}
  }
}`))
	rs, err := ResolveRuntimeSettings(Options{ConfigPath: cfgPath, ConfigPathStrict: true})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][2]string{}
	for _, a := range rs.Agents {
		got[a.Name] = [2]string{a.ModelRef, a.ConfiguredModelRef}
	}
	if got["leader"] != [2]string{"y", "x"} {
		t.Fatalf("leader = %v, want [y x]", got["leader"])
	}
	if got["helper"] != [2]string{"y", ""} {
		t.Fatalf("helper = %v, want [y \"\"]", got["helper"])
	}
}
