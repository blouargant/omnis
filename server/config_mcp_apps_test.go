package main

import (
	"strings"
	"testing"
)

// A save of mcp_config.json through the parsed editor must keep a server's
// `apps: false`: dropping it would silently turn a server's app cards back on.
func TestMCPConfigRoundTripKeepsApps(t *testing.T) {
	body := `{"servers":{"a":{"type":"http","url":"https://x/mcp","apps":false},"b":{"type":"http","url":"https://y/mcp"}}}`
	got := roundTripParsedConfig(t, "mcp", body)
	if !strings.Contains(got, `"apps":false`) {
		t.Fatalf("apps:false did not survive the round trip:\n%s", got)
	}
	if strings.Count(got, `"apps"`) != 1 {
		t.Fatalf("apps key added to a server that had none:\n%s", got)
	}
}
