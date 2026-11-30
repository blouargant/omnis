package agent

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/blouargant/omnis/internal/configedit"
)

// A user overlay written by the Settings toggle (vision: false) must turn off
// a model the system layer marks vision: true.
func TestVisionOverlayFalseOverridesSystemTrue(t *testing.T) {
	system := map[string]any{
		"providers": map[string]any{"gw": map[string]any{"kind": "openai_compat", "base_url": "https://gw.example/x", "api_key": "K"}},
		"models": map[string]any{
			"vis": map[string]any{"provider_ref": "gw", "model": "Premium", "vision": true},
		},
	}
	desired := map[string]any{
		"providers": map[string]any{"gw": map[string]any{"kind": "openai_compat", "base_url": "https://gw.example/x", "api_key": "K"}},
		"models": map[string]any{
			"vis": map[string]any{"provider_ref": "gw", "model": "Premium", "vision": false},
		},
	}
	overlay := configedit.DiffSection("models.json", system, desired)
	if len(overlay) == 0 {
		t.Fatal("unticking vision produced an empty overlay")
	}
	merged := configedit.MergeSection("models.json", []map[string]any{system, overlay})
	raw, err := json.Marshal(merged)
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	setupAgentsRegistry(t, dir, []AgentEntry{{Name: "leader", ModelRef: "vis"}})
	path := filepath.Join(dir, "agent.json")
	mustWrite(t, path, []byte(`{"agents": ["leader"]}`))
	mustWrite(t, filepath.Join(dir, "models.json"), raw)
	rs, err := ResolveRuntimeSettings(Options{ConfigPath: path, ConfigPathStrict: true})
	if err != nil {
		t.Fatalf("ResolveRuntimeSettings() error = %v", err)
	}
	if rs.Models["vis"].Vision {
		t.Fatalf("model vis: Vision = true after a vision:false overlay (merged %s)", raw)
	}
	if cfg, _ := rs.AgentConfig("leader"); cfg.Vision {
		t.Fatal("leader: Vision = true after a vision:false overlay")
	}
}
