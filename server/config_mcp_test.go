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

func TestMCPConfigRoundTripKeepsOAuth(t *testing.T) {
	body := `{"servers":{"gh":{"type":"http","url":"https://x/mcp","auth":"oauth","oauth":{"client_id":"c","scopes":["a"]}}}}`
	got := roundTripParsedConfig(t, "mcp", body)
	for _, want := range []string{`"auth":"oauth"`, `"client_id":"c"`, `"scopes":["a"]`} {
		if !strings.Contains(got, want) {
			t.Fatalf("%s did not survive the round trip:\n%s", want, got)
		}
	}
}

func TestPublicURLEnvOverridesYAML(t *testing.T) {
	t.Setenv("OMNIS_PUBLIC_URL", "https://a.example/")
	if got := resolvePublicURL(ServerConfig{PublicURL: "https://b.example"}); got != "https://a.example" {
		t.Fatalf("got %q", got)
	}
	t.Setenv("OMNIS_PUBLIC_URL", "")
	if got := resolvePublicURL(ServerConfig{PublicURL: "https://b.example/"}); got != "https://b.example" {
		t.Fatalf("got %q", got)
	}
}

func TestMCPConfigRoundTripKeepsSkills(t *testing.T) {
	body := `{"servers":{"a":{"type":"http","url":"https://x/mcp","skills":false},"b":{"type":"http","url":"https://y/mcp","skills":true}}}`
	got := roundTripParsedConfig(t, "mcp", body)
	if !strings.Contains(got, `"skills":false`) || !strings.Contains(got, `"skills":true`) {
		t.Fatalf("skills did not survive the round trip:\n%s", got)
	}
}
