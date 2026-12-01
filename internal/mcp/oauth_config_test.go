package mcp

import "testing"

func TestServerUsesOAuth(t *testing.T) {
	cases := []struct {
		s    Server
		want bool
	}{
		{Server{Type: "http", URL: "https://x/mcp", Auth: "OAuth"}, true},
		{Server{Type: "http", URL: "https://x/mcp", Auth: "none"}, false},
		{Server{Command: "x", Auth: "oauth"}, false},
	}
	for i, c := range cases {
		if got := c.s.UsesOAuth(); got != c.want {
			t.Errorf("case %d: got %v want %v", i, got, c.want)
		}
	}
}

func TestConfigKeyIncludesAuth(t *testing.T) {
	a := Server{Type: "http", URL: "https://x/mcp"}
	b := a
	b.Auth = "oauth"
	if configKey(a) == configKey(b) {
		t.Fatal("auth must change the config key")
	}
	c := b
	c.OAuth = &OAuthConfig{ClientID: "c"}
	if configKey(b) == configKey(c) {
		t.Fatal("oauth client must change the config key")
	}
}
