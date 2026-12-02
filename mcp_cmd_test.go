package main

import (
	"strings"
	"testing"
)

func TestParseAddArgsClaudeExample(t *testing.T) {
	o, err := parseAddArgs([]string{"--transport", "http", "aiforge-test-oauth", "https://test.iaparc.atoutlinux.net/mcp"})
	if err != nil {
		t.Fatal(err)
	}
	if o.Name != "aiforge-test-oauth" || o.URL != "https://test.iaparc.atoutlinux.net/mcp" || o.Transport != "http" {
		t.Fatalf("got %+v", o)
	}
}

func TestParseAddArgsFlagsAfterPositionals(t *testing.T) {
	o, err := parseAddArgs([]string{"n", "https://x", "--auth", "oauth", "-H", "A: b", "--scope", "project"})
	if err != nil {
		t.Fatal(err)
	}
	if o.Name != "n" || o.URL != "https://x" || o.Auth != "oauth" || o.Headers["A"] != "b" || o.Scope != "project" {
		t.Fatalf("got %+v", o)
	}
}

func TestParseAddArgsStdio(t *testing.T) {
	o, err := parseAddArgs([]string{"-e", "K=v", "n", "--", "npx", "-y", "pkg"})
	if err != nil {
		t.Fatal(err)
	}
	if o.Name != "n" || o.Command != "npx" || strings.Join(o.Args, " ") != "-y pkg" || o.Env["K"] != "v" {
		t.Fatalf("got %+v", o)
	}
}

func TestParseAddArgsRejectsBadHeader(t *testing.T) {
	_, err := parseAddArgs([]string{"-H", "foo", "n", "https://x"})
	if err == nil || !strings.Contains(err.Error(), `invalid header "foo"`) {
		t.Fatalf("err = %v", err)
	}
}

func TestParseAddArgsRejectsBadEnv(t *testing.T) {
	if _, err := parseAddArgs([]string{"-e", "NOVALUE", "n", "--", "x"}); err == nil {
		t.Fatal("expected an error")
	}
}

func TestParseAddArgsDeferredFalse(t *testing.T) {
	o, err := parseAddArgs([]string{"--deferred", "false", "n", "https://x"})
	if err != nil {
		t.Fatal(err)
	}
	if o.Deferred == nil || *o.Deferred {
		t.Fatalf("deferred = %v", o.Deferred)
	}
}

func TestParseAddArgsOAuthAndFlags(t *testing.T) {
	o, err := parseAddArgs([]string{"--auth", "oauth", "--client-id", "c", "--oauth-scope", "a", "--oauth-scope", "b",
		"--read-only", "--force", "n", "https://x"})
	if err != nil {
		t.Fatal(err)
	}
	if o.ClientID != "c" || strings.Join(o.OAuthScopes, ",") != "a,b" || !o.ReadOnly || !o.Force {
		t.Fatalf("got %+v", o)
	}
}

func TestParseAddArgsTooManyPositionals(t *testing.T) {
	if _, err := parseAddArgs([]string{"n", "https://x", "extra"}); err == nil {
		t.Fatal("expected an error")
	}
}
