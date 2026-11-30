package permissions

import (
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/adk/v2/tool"
)

// ToolAnnotations are the hints an MCP server declares about one of its tools
// (read-only, destructive…). They are the server's own claims, never verified,
// so they may only TIGHTEN a decision: a destructive tool goes to the user
// instead of the auto-mode judge, and the judge sees them as a hint. A
// read-only hint never loosens anything.
type ToolAnnotations = mcp.ToolAnnotations

// annotatedTool mirrors internal/mcp.AnnotatedTool (this package must not
// import internal/mcp): a tool carrying its MCP server's annotations.
type annotatedTool interface {
	MCPAnnotations() *mcp.ToolAnnotations
}

// AnnotationsOf returns t's MCP annotations, or nil when it has none (not an
// MCP tool, or a server that declared none).
func AnnotationsOf(t tool.Tool) *ToolAnnotations {
	if at, ok := t.(annotatedTool); ok {
		return at.MCPAnnotations()
	}
	return nil
}

// IsDestructive reports whether a says the tool is destructive. A nil hint
// means unknown and is not destructive here.
func IsDestructive(a *ToolAnnotations) bool {
	return a != nil && a.DestructiveHint != nil && *a.DestructiveHint
}

// DestructiveDeniedMessage is the output of a destructive call refused in auto
// mode when nobody can confirm it.
func DestructiveDeniedMessage(tool string) string {
	return fmt.Sprintf(DeniedPrefix+" %s: destructive tool, needs the user's confirmation", tool)
}
