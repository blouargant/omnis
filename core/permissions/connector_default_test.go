package permissions

import (
	"testing"

	"google.golang.org/adk/v2/tool"
)

func TestConnectorDefaultAllows(t *testing.T) {
	b := func(v bool) *bool { return &v }
	none := (*ToolAnnotations)(nil)
	ro := &ToolAnnotations{ReadOnlyHint: true}
	des := &ToolAnnotations{DestructiveHint: b(true)}
	roDes := &ToolAnnotations{ReadOnlyHint: true, DestructiveHint: b(true)}
	cases := []struct {
		perm string
		ann  *ToolAnnotations
		want bool
	}{
		{"", none, true}, {"", ro, true}, {"", des, false},
		{"allow", none, true}, {"allow", ro, true}, {"allow", des, true},
		{"read_only", none, false}, {"read_only", ro, true}, {"read_only", des, false},
		{"read_only", roDes, false},
		{"ask", none, false}, {"ask", ro, false}, {"ask", des, false},
		{"bogus", none, false}, {"bogus", ro, false},
	}
	for _, c := range cases {
		if got := ConnectorDefaultAllows(c.perm, c.ann); got != c.want {
			t.Errorf("%q %+v = %v, want %v", c.perm, c.ann, got, c.want)
		}
	}
}

type connTool struct {
	tool.Tool
	perm string
	ann  *ToolAnnotations
}

func (c connTool) MCPConnectorPermissions() string  { return c.perm }
func (c connTool) MCPAnnotations() *ToolAnnotations { return c.ann }

func TestConnectorAllows(t *testing.T) {
	d := true
	if ConnectorAllows(nil) {
		t.Error("nil / non-MCP tool must not qualify")
	}
	if !ConnectorAllows(connTool{perm: "allow", ann: &ToolAnnotations{DestructiveHint: &d}}) {
		t.Error("allow must allow")
	}
	if ConnectorAllows(connTool{perm: "", ann: &ToolAnnotations{DestructiveHint: &d}}) {
		t.Error("automatic must not allow destructive")
	}
	if !ConnectorAllows(connTool{perm: "read_only", ann: &ToolAnnotations{ReadOnlyHint: true}}) {
		t.Error("read_only + readOnlyHint must allow")
	}
}
