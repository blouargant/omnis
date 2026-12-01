package agent

import (
	"path/filepath"
	"testing"
)

func TestVisionFlagPlumbed(t *testing.T) {
	dir := t.TempDir()
	setupAgentsRegistry(t, dir, []AgentEntry{
		{Name: "leader", ModelRef: "vis"},
		{Name: "investigator", ModelRef: "plain"},
	})
	path := filepath.Join(dir, "agent.json")
	mustWrite(t, path, []byte(`{"agents": ["leader","investigator"]}`))
	mustWrite(t, filepath.Join(dir, "models.json"), []byte(`{
  "providers": {"gw": {"kind": "openai_compat", "base_url": "https://gw.example/x", "api_key": "K"}},
  "models": {
    "vis":   {"provider_ref": "gw", "model": "Premium", "vision": true},
    "plain": {"provider_ref": "gw", "model": "Simple"}
  }
}`))
	rs, err := ResolveRuntimeSettings(Options{ConfigPath: path, ConfigPathStrict: true})
	if err != nil {
		t.Fatalf("ResolveRuntimeSettings() error = %v", err)
	}
	for _, c := range []struct {
		agent string
		want  bool
	}{{"leader", true}, {"investigator", false}} {
		cfg, ok := rs.AgentConfig(c.agent)
		if !ok {
			t.Fatalf("%s config missing", c.agent)
		}
		if cfg.Vision != c.want || selectionFromAgentConfig(cfg).Vision != c.want {
			t.Fatalf("%s Vision = %v (selection %v), want %v", c.agent, cfg.Vision, selectionFromAgentConfig(cfg).Vision, c.want)
		}
	}
	if !rs.Models["vis"].Vision || !selectionFromModelConfig(rs.Models["vis"]).Vision {
		t.Fatal("model vis: Vision not carried to the model selection")
	}

	// The single-model override carries the flag onto every agent.
	rs.OverrideModelRef, rs.OverrideModelEnabled = "vis", true
	applyModelOverride(&rs)
	if cfg, _ := rs.AgentConfig("investigator"); !cfg.Vision {
		t.Fatal("override onto a vision model: investigator Vision = false")
	}
}
