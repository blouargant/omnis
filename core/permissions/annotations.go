package permissions

import (
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/adk/v2/tool"
)

// ToolAnnotations are the hints an MCP server declares about one of its tools
// (read-only, destructive…). They are the server's own claims, never verified:
// on their own they only TIGHTEN a decision (a destructive tool goes to the
// user instead of the auto-mode judge, and the judge sees them as a hint). The
// one way they loosen anything is a connector's Permissions setting, chosen by
// the user: Automatic allows a tool that is not destructive (no annotation
// counts as not destructive), Read only allows a tool with readOnlyHint that is
// not destructive.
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

// SignInPlaceholder is implemented by omnis's own MCP sign-in placeholder tool
// (connect_<server>, internal/mcp). The mark is in code, not in the name: a
// real MCP tool may be called connect_x too.
type SignInPlaceholder interface {
	OmnisSignInPlaceholder() bool
}

// IsSignInPlaceholder reports whether t is omnis's sign-in placeholder. The
// gate allows it unless an explicit deny or ask rule matches it: calling it
// only opens a sign-in card.
func IsSignInPlaceholder(t tool.Tool) bool {
	p, ok := t.(SignInPlaceholder)
	return ok && p.OmnisSignInPlaceholder()
}

// ConnectorDefaultAllows is the default rule for an MCP tool no permission
// rule matched, given its server's `permissions` setting: "" (automatic)
// allows unless the tool is destructive, "allow" always allows, "read_only"
// allows only a tool marked read-only, "ask" and any other value never do.
func ConnectorDefaultAllows(permissions string, ann *ToolAnnotations) bool {
	switch permissions {
	case "":
		return !IsDestructive(ann)
	case "allow":
		return true
	case "read_only":
		return ann != nil && ann.ReadOnlyHint && !IsDestructive(ann)
	}
	return false
}

// connectorPermissioned mirrors the method internal/mcp's tools carry.
type connectorPermissioned interface {
	MCPConnectorPermissions() string
}

// ConnectorAllows applies ConnectorDefaultAllows to t using its server's
// setting; a tool that is not an MCP tool never qualifies.
func ConnectorAllows(t tool.Tool) bool {
	cp, ok := t.(connectorPermissioned)
	if !ok {
		return false
	}
	return ConnectorDefaultAllows(cp.MCPConnectorPermissions(), AnnotationsOf(t))
}
