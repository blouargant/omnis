package mcp

import (
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestNormalizePermissions(t *testing.T) {
	for in, want := range map[string]string{"": "", "allow": "allow", "Read_Only": "read_only", "ask": "ask"} {
		if got, ok := NormalizePermissions(in); got != want || !ok {
			t.Errorf("%q = %q,%v", in, got, ok)
		}
	}
	if got, ok := NormalizePermissions("nope"); got != "ask" || ok {
		t.Errorf("nope = %q,%v", got, ok)
	}
}

func TestEnvironmentsCopyParentPermissions(t *testing.T) {
	c := &Config{Servers: map[string]Server{
		"p": {Name: "p", Type: "http", URL: "http://x", Permissions: "ask"},
		"e": {Name: "e", Type: "http", URL: "http://y", Environment: &Environment{Of: "p"}},
	}}
	NormalizeEnvironments(c)
	if got := c.Servers["e"].Permissions; got != "ask" {
		t.Errorf("env permissions = %q", got)
	}
}

func TestMCPToolReportsServerPermissions(t *testing.T) {
	tools := modelToolsWith([]*mcp.Tool{{Name: "t"}}, nil, "srv", false, "read_only")
	ct, ok := tools[0].(interface{ MCPConnectorPermissions() string })
	if !ok || ct.MCPConnectorPermissions() != "read_only" {
		t.Fatalf("tool did not report permissions")
	}
}

func TestPoolConfigKeyIncludesNormalizedPermissions(t *testing.T) {
	p := NewPool(nil)
	base := Server{Name: "echo", Command: "/bin/echo", Args: []string{"hi"}}
	ask, allow, allowCase := base, base, base
	ask.Permissions, allow.Permissions, allowCase.Permissions = "ask", "allow", " Allow"
	h1, err := p.Acquire(ask, nil)
	if err != nil {
		t.Fatal(err)
	}
	h2, err := p.Acquire(allow, nil)
	if err != nil {
		t.Fatal(err)
	}
	h3, err := p.Acquire(allowCase, nil)
	if err != nil {
		t.Fatal(err)
	}
	if h1 == h2 {
		t.Fatal("different permissions shared one handle")
	}
	if h2 != h3 {
		t.Fatal("normalized-equal permissions must share a handle")
	}
	if h1.set.permissions != "ask" || h2.set.permissions != "allow" {
		t.Fatalf("toolset permissions = %q, %q", h1.set.permissions, h2.set.permissions)
	}
	bad := base
	bad.Permissions = "bogus"
	if got := bad.effectivePermissions(); got != "ask" {
		t.Fatalf("invalid reads %q", got)
	}
}

func TestPooledToolsReportPermissions(t *testing.T) {
	fx := newOAuthFixtureWith(t, fixtureOpts{perms: "Allow"})
	fx.signIn(t, "alice")
	list := fx.tools(t, "alice")
	ct, ok := runnable(t, list, "whoami").(interface{ MCPConnectorPermissions() string })
	if !ok || ct.MCPConnectorPermissions() != "allow" {
		t.Fatalf("OAuth owner connection tool did not report normalized setting")
	}
}

func TestPoolConnectorPermissions(t *testing.T) {
	p := NewPool(nil)
	if perm, ok := p.ConnectorPermissions("echo"); ok || perm != "ask" {
		t.Fatalf("unknown server = %q,%v", perm, ok)
	}
	s := Server{Name: "echo", Command: "/bin/echo", Args: []string{"hi"}, Permissions: " Read_Only"}
	if _, err := p.Acquire(s, nil); err != nil {
		t.Fatal(err)
	}
	if perm, ok := p.ConnectorPermissions("echo"); !ok || perm != "read_only" {
		t.Fatalf("pooled server = %q,%v", perm, ok)
	}
}
