package agent

import (
	"path/filepath"
	"testing"

	"github.com/blouargant/omnis/internal/compress"
)

// A 1M-window model compacts against the 400k default cap; the reply reserve
// is counted against the real window, so the summary runs near 368k like
// Claude Code's, not 64k earlier.
func TestCompactionWindowCapsLargeModels(t *testing.T) {
	cases := []struct {
		name               string
		cfg                RuntimeAgentConfig
		window, soft, hard int
	}{
		{"1M default cap", RuntimeAgentConfig{ContextLength: 1_000_000, MaxOutputTokens: 64_000}, 400_000, 300_000, 368_000},
		{"1M full window", RuntimeAgentConfig{ContextLength: 1_000_000, MaxOutputTokens: 64_000, AutoCompactWindow: 1_000_000}, 1_000_000, 750_000, 920_000},
		{"256k under cap", RuntimeAgentConfig{ContextLength: 256_000, MaxOutputTokens: 32_768}, 256_000, 181_982, 223_232},
		{"unknown window", RuntimeAgentConfig{}, 200_000, 150_000, 184_000},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w, soft, hard := compress.Limits(tc.cfg.CompactionWindow(), tc.cfg.CompressionReserve())
			// soft is derived from hard with integer maths; allow rounding.
			if w != tc.window || hard != tc.hard || soft < tc.soft-1 || soft > tc.soft+1 {
				t.Fatalf("Limits = (%d, %d, %d), want (%d, ~%d, %d)", w, soft, hard, tc.window, tc.soft, tc.hard)
			}
		})
	}
}

func TestResolveRuntimeSettingsAutoCompactWindow(t *testing.T) {
	dir := t.TempDir()
	setupAgentsRegistry(t, dir, []AgentEntry{
		{Name: "leader", ModelRef: "big"},
		{Name: "investigator", ModelRef: "full"},
	})
	path := filepath.Join(dir, "agent.json")
	mustWrite(t, path, []byte(`{"agents": ["leader","investigator"]}`))
	mustWrite(t, filepath.Join(dir, "models.json"), []byte(`{
  "providers": {"gw": {"kind": "openai_compat", "base_url": "https://gw.example/x", "api_key": "K"}},
  "models": {
    "big":  {"provider_ref": "gw", "model": "claude-sonnet-5-5", "context_length": 1000000},
    "full": {"provider_ref": "gw", "model": "claude-sonnet-5-5", "context_length": 1000000, "auto_compact_window": 1000000}
  }
}`))
	runtime, err := ResolveRuntimeSettings(Options{ConfigPath: path, ConfigPathStrict: true})
	if err != nil {
		t.Fatalf("ResolveRuntimeSettings() error = %v", err)
	}
	for agent, want := range map[string]int{"leader": 400_000, "investigator": 1_000_000} {
		cfg, ok := runtime.AgentConfig(agent)
		if !ok {
			t.Fatalf("%s config missing", agent)
		}
		if got := cfg.CompactionWindow(); got != want {
			t.Fatalf("%s CompactionWindow = %d, want %d", agent, got, want)
		}
	}
}
