package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type permSettingTool struct {
	permNamedRunnable
	setting string
}

func (p *permSettingTool) MCPConnectorPermissions() string { return p.setting }

func TestDeferredToolForwardsConnectorPermissions(t *testing.T) {
	d := &deferredTool{inner: &permSettingTool{permNamedRunnable: permNamedRunnable{name: "t"}, setting: "read_only"}}
	if got := d.MCPConnectorPermissions(); got != "read_only" {
		t.Fatalf("got %q", got)
	}
	if got := (&deferredTool{inner: &permNamedRunnable{name: "x"}}).MCPConnectorPermissions(); got != "" {
		t.Fatalf("plain tool: %q", got)
	}
}

func TestInvalidMCPPermissionsReachConfigWarnings(t *testing.T) {
	_, lo := promptLayers(t)
	writeAgentDef(t, lo, "leader", `{"name": "leader", "enabled": true, "leader": true, "tools": []}`)
	if err := os.WriteFile(filepath.Join(lo, "agents.json"), []byte(`{"agents": ["leader"], "router_squad": "none"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lo, "mcp_config.json"), []byte(`{"servers": {"a": {"type":"http","url":"http://127.0.0.1:1/mcp","permissions":"bogus"}, "b": {"type":"http","url":"http://127.0.0.1:1/mcp","permissions":"allow"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	rt, err := ResolveRuntimeSettings(Options{})
	if err != nil {
		t.Fatal(err)
	}
	j := strings.Join(rt.ConfigWarnings, "\n")
	if !strings.Contains(j, `"a"`) || strings.Contains(j, `"b"`) {
		t.Errorf("ConfigWarnings = %v", rt.ConfigWarnings)
	}
}
