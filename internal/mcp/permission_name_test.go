package mcp

import (
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/blouargant/omnis/core/permissions"
)

func TestMCPToolPermissionNameIsQualified(t *testing.T) {
	tools := modelTools([]*mcp.Tool{{Name: "show_counter"}}, nil, "fake", false)
	if len(tools) != 1 {
		t.Fatalf("tools = %d", len(tools))
	}
	tl := tools[0]
	if tl.Name() != "show_counter" {
		t.Errorf("model-facing name changed: %q", tl.Name())
	}
	if got := permissions.PermissionName(tl); got != "mcp__fake__show_counter" {
		t.Errorf("permission name = %q, want mcp__fake__show_counter", got)
	}
	if got := permissions.PermissionName(tl); got != permissions.MCPToolName("fake", "show_counter") {
		t.Errorf("must equal MCPToolName: %q", got)
	}
}

func TestSignInPlaceholderKeepsItsOwnName(t *testing.T) {
	var c any = &connectTool{}
	if _, ok := c.(permissions.PermissionNamed); ok {
		t.Fatal("connect_<server> must keep its own name and marker, not a qualified permission name")
	}
}
