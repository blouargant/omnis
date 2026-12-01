package mcp

import (
	"strings"
	"testing"
)

// The placeholder's name is a valid tool name whatever the server is called:
// [A-Za-z0-9_-] only, at most 64 characters.
func TestConnectToolNameSanitized(t *testing.T) {
	name := func(server string) string {
		return (&connectTool{o: &oauthServer{srv: Server{Name: server}}}).Name()
	}
	if got := name("my server.v2/x"); got != "connect_my_server_v2_x" {
		t.Fatalf("name = %q", got)
	}
	if got := name("gh-tools_1"); got != "connect_gh-tools_1" {
		t.Fatalf("name = %q", got)
	}
	long := name(strings.Repeat("a", 100))
	if len(long) != 64 || !strings.HasPrefix(long, "connect_") {
		t.Fatalf("long name = %q (%d)", long, len(long))
	}
}

// When none of the configured scopes is discovered, the configured ones are
// requested (least privilege), never nothing.
func TestNarrowScopesEmptyIntersection(t *testing.T) {
	got := narrowScopes([]string{"read", "write"}, []string{"admin"}, false)
	if len(got) != 1 || got[0] != "admin" {
		t.Fatalf("scopes = %v, want [admin]", got)
	}
}

// An authorization server with neither DCR nor CIMD needs oauth.client_id: the
// error says so.
func TestNoRegistrationMethodNamesClientID(t *testing.T) {
	fx := newOAuthFixture(t, "")
	fx.f.set(func(f *fakeOAuth) { f.noDCR = true })
	ct := runnable(t, fx.tools(t, "alice"), "connect_srv")
	_, err := ct.Run(ownerCtx(t, "alice"), map[string]any{})
	if err == nil || !strings.Contains(err.Error(), "srv requires a pre-registered OAuth client: set oauth.client_id") {
		t.Fatalf("err = %v", err)
	}
}
