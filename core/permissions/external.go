package permissions

import (
	"context"
	"fmt"
	"os"
)

// External tool calls: a call made by something other than an agent — an MCP
// App's web page calling a tool of its server — has no ADK tool context, so it
// cannot go through the gate's callback. CheckExternal applies the same rules,
// the session's permission mode and the same approval cache, never more
// permissively than the callback would decide the identical call.

type defaultAskClearedKey struct{}

// WithDefaultAskCleared marks ctx so CheckExternal skips a mode-default ask
// (no rule matched): a PreToolUse hook allowed the call, or the user approved
// its escalation. An explicit ask rule, a deny and a forced ask still apply.
func WithDefaultAskCleared(ctx context.Context) context.Context {
	return context.WithValue(ctx, defaultAskClearedKey{}, true)
}

func defaultAskCleared(ctx context.Context) bool {
	v, _ := ctx.Value(defaultAskClearedKey{}).(bool)
	return v
}

// CheckExternal decides a tool call made outside an agent turn. Order: the
// rules under the session's mode (deny always wins; bypassPermissions allows
// the rest); then, unless forceAsk, a session grant stored under cacheKey, an
// allow rule, or a cleared default ask; otherwise the user is asked through
// ask. The auto-mode judge is never consulted (auto asks). forceAsk (a tool
// its server declares destructive) asks whatever the rules say, except a deny
// and bypassPermissions; in dontAsk, where no card is ever shown, it is denied.
//
// conn, when not nil, applies the connector default (ConnectorDefaultAllows)
// to a call no rule matched, before any card; forceAsk overrides it.
//
// toolName is the tool's permission name (mcp__<server>__<tool>); bareName,
// when not empty, the bare MCP tool name: a deny or ask rule written for it
// still applies, an allow rule written for it never does (an app's call had no
// bare-name allow before).
//
// Session grants made here are kept under cacheKey only: they never cover an
// agent's call, and an agent's grants never cover these. Persisted grants
// ("in this project", "always") are ordinary rules and apply to both.
func (g *Gate) CheckExternal(ctx context.Context, sessionID, cacheKey, toolName, bareName string, args map[string]any, cwd string, forceAsk bool, conn *ExternalConnector, ask func(input, reason string) AskOutcome) (allowed bool, reason string) {
	if g == nil || g.cfg.Source == nil {
		return false, "no permission gate"
	}
	if sessionID == "" {
		return false, "no session"
	}
	if args == nil {
		args = map[string]any{}
	}
	input := flattenArgs(args)
	snap := g.cfg.Source.Snapshot()
	mode := g.modeFor(snap, sessionID)
	v := snap.checkToolVerdict(toolName, bareName, true, args, cwd, mode)
	// The connector default: no rule matched (a mode-default ask, or dontAsk's
	// unmatched deny) and the server's setting allows the tool. A tool its
	// server declares destructive (forceAsk) keeps asking, even under "allow".
	if !forceAsk && conn != nil && v.Unmatched &&
		(v.Decision == DecisionAsk && v.DefaultAsk || v.Decision == DecisionDeny && mode == ModeDontAsk) &&
		ConnectorDefaultAllows(conn.Permissions, conn.Annotations) {
		return true, "allowed by the connector's default"
	}
	if v.Decision == DecisionDeny {
		return false, v.Reason
	}
	if mode == ModeBypass {
		return true, "bypassPermissions mode"
	}

	toolKey := cacheKey + "\x00" + toolName
	probeKey := toolKey + "\x00" + input
	if !forceAsk {
		if g.cache.hasTool(sessionID, toolKey) || g.cache.has(sessionID, probeKey) {
			return true, "allowed for this session"
		}
		if v.Decision == DecisionAllow {
			return true, v.Reason
		}
		if v.DefaultAsk && defaultAskCleared(ctx) {
			return true, "allowed by hook"
		}
	}

	// dontAsk never shows a card: what would ask is denied, a destructive
	// tool covered by an allow rule included.
	if mode == ModeDontAsk {
		if forceAsk {
			return false, "dontAsk mode: the server declares this tool destructive and it needs a confirmation"
		}
		return false, "dontAsk mode: this call would need a confirmation"
	}
	askReason := v.Reason
	if forceAsk {
		askReason = "the server declares this tool destructive — confirm before running"
	}
	if g.cfg.NonInteractive != nil && g.cfg.NonInteractive() {
		return false, "nobody can confirm this call (non-interactive run)"
	}
	if ask == nil {
		return false, "nobody can confirm this call"
	}
	outcome := ask(input, askReason)
	// The user answered a card: auto mode's block counters start over, as
	// after an agent's card.
	g.cfg.Modes.ResetAuto(sessionID)
	switch outcome {
	case OutcomeAllowOnce:
		g.cache.add(sessionID, probeKey)
		return true, "allowed once by the user"
	case OutcomeAllowToolSession:
		g.cache.addTool(sessionID, toolKey)
		return true, "allowed for this session by the user"
	case OutcomeAllowProject:
		g.persist(toolName, input, cwd)
		g.cache.add(sessionID, probeKey)
		return true, "allowed in this project by the user"
	case OutcomeAllowAlways:
		g.persist(toolName, input, "")
		g.cache.add(sessionID, probeKey)
		return true, "allowed always by the user"
	}
	return false, fmt.Sprintf("[REJECTED BY USER] %s", toolName)
}

// ExternalConnector describes the MCP server of an external call for the
// connector default: its normalized `permissions` setting and the tool's
// annotations. Nil ⇒ no connector default (the call asks as before).
type ExternalConnector struct {
	Permissions string
	Annotations *ToolAnnotations
}

func (g *Gate) persist(toolName, input, cwd string) {
	if err := persistApproval(g.cfg.UserConfigPath, toolName, input, cwd); err != nil {
		fmt.Fprintf(os.Stderr, "permissions: persist rule: %v\n", err)
		return
	}
	if g.cfg.OnPersist != nil {
		g.cfg.OnPersist()
	}
}

// EffectiveMode is the session's permission mode as this gate decides it: the
// session's override, else the gate's live snapshot's defaultMode.
func (g *Gate) EffectiveMode(sessionID string) Mode {
	if g == nil || g.cfg.Source == nil {
		return ModeDefault
	}
	return g.modeFor(g.cfg.Source.Snapshot(), sessionID)
}

func (g *Gate) modeFor(snap *Config, sessionID string) Mode {
	mode := snap.Permissions.DefaultMode
	if g.cfg.Modes != nil {
		mode = g.cfg.Modes.EffectiveWith(sessionID, mode)
	}
	return mode
}
