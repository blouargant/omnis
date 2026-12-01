package cli

import (
	"io"
	"regexp"
	"testing"
)

func TestCLIOAuthUsesLoopback(t *testing.T) {
	env, closeFn := OAuthEnv(io.Discard)
	defer closeFn()
	uri, err := env.RedirectURI("")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^http://127\.0\.0\.1:\d+/callback$`).MatchString(uri) {
		t.Fatalf("redirect URI = %q", uri)
	}
	if again, _ := env.RedirectURI(""); again != uri {
		t.Fatalf("redirect URI changed: %q then %q", uri, again)
	}
	if got := env.ClientMetadataURL(""); got != "" {
		t.Fatalf("ClientMetadataURL = %q, want empty", got)
	}
	if env.Fetcher == nil {
		t.Fatal("no fetcher")
	}
}
