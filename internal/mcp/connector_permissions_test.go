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
