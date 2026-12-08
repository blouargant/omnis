// Package adk is omnis's anti-corruption layer over the churny surface of
// google.golang.org/adk. It exists so the ADK v1->v2 migration is a one-file
// change instead of a ~55-file sweep: v2 merges the three context types into
// agent.Context, changes session.NewEvent to take a context, and reworks the
// run/flow runtime. Every omnis package names those seams through the aliases
// and helpers here, so migrating is: repoint the imports below to
// ".../adk/v2/..." and adjust these few lines.
//
// It deliberately does NOT wrap the STABLE ADK types (model.LLM, agent.Agent,
// tool.Tool, session.Event, functiontool) — those are imported directly across
// the codebase and v2 does not break them, so wrapping them would be cost with
// no payoff.
//
// This package imports ONLY google.golang.org/adk/* + stdlib, so it is a pure
// leaf and can never form an import cycle with the rest of omnis.
package adk

import (
	"context"
	"os"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/session"
)

// Context aliases. ADK v2 merged v1's tool.Context and agent.CallbackContext
// into a single agent.Context; agent.ReadonlyContext (toolsets) and
// agent.InvocationContext (run-level plugin callbacks) are still distinct
// types. Call sites use only the alias names on the left.
type (
	// ToolContext is the context a tool handler receives.
	ToolContext = agent.Context
	// CallbackContext is the context a before/after model-or-tool callback receives.
	CallbackContext = agent.Context
	// ReadonlyContext is the read-only context a toolset's Tools method receives.
	ReadonlyContext = agent.ReadonlyContext
	// InvocationContext is the context a run-level (before/after-run, user-message) callback receives.
	InvocationContext = agent.InvocationContext
)

// EndTurnAfterToolCall marks the current function-response event as final, so
// the ADK flow loop stops immediately after this tool call instead of handing
// the model another (possibly looping) turn. It is the host-side turn-
// termination guarantee behind route_to_squad / handoff_to_router, the per-
// agent budget cap, and session-search's report_sessions.
//
// This is THE single place that pokes SkipSummarization. ADK v2 drives even a
// plain LlmAgent through the workflow node runtime, which may change how a run
// terminates; if it does, re-implement termination here (e.g. via a v2 route or
// HITL primitive) and every call site is fixed at once. TestSkipSummarization*
// in this package is the canary that fails the moment the mechanism changes.
func EndTurnAfterToolCall(ctx ToolContext) {
	ctx.Actions().SkipSummarization = true
}

// NewEvent builds a session.Event, threading ctx as ADK v2 requires (the event
// ID and timestamp come from providers installed on ctx).
func NewEvent(ctx context.Context, invocationID string) *session.Event {
	return session.NewEvent(ctx, invocationID)
}

// MaxLLMCallsEnv is the environment variable ADK reads for its default
// per-invocation model-call limit.
const MaxLLMCallsEnv = "ADK_MAX_LLM_CALLS"

// DisableLLMCallLimit turns off ADK v2's default limit of 500 model calls per
// invocation, unless the operator set ADK_MAX_LLM_CALLS. The limit applies to
// every runner, the ones agenttool starts for sub-agents included, and it ends
// the run with a fatal error that loses the turn's work: in the 2026-12-08
// Verda TB4 run a coder turn was killed at 21 of its 60 minutes. omnis bounds a
// turn itself (turn_budget, per-agent caps, the time notes), asking the user
// or letting the agent conclude instead of failing. Setting the variable rather
// than RunConfig.MaxLLMCalls is what reaches agenttool's runners, which build
// their own RunConfig.
func DisableLLMCallLimit() {
	if _, set := os.LookupEnv(MaxLLMCallsEnv); !set {
		_ = os.Setenv(MaxLLMCallsEnv, "0")
	}
}
