package main

import (
	"strings"
	"testing"
)

// A save of mcp_config.json through the parsed editor must keep a server's
// `deferred` flag: dropping it would silently turn an on-demand server back
// into a declared one.
func TestMCPConfigRoundTripKeepsDeferred(t *testing.T) {
	body := `{"servers":{"github":{"command":"gh-mcp","deferred":true},"other":{"command":"x","deferred":false}}}`
	got := roundTripParsedConfig(t, "mcp", body)
	if !strings.Contains(got, `"deferred":true`) || !strings.Contains(got, `"deferred":false`) {
		t.Fatalf("deferred did not survive the round trip:\n%s", got)
	}
}
