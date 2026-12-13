package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/blouargant/omnis/internal/budget"
	"github.com/blouargant/omnis/internal/claudeplugins"
	"github.com/blouargant/omnis/internal/configedit"
	"github.com/blouargant/omnis/internal/hooks"
	mcpcfg "github.com/blouargant/omnis/internal/mcp"
	"github.com/blouargant/omnis/internal/paths"
)

// SquadEntry describes one named group of agents in the JSON runtime config.
// A squad picks a leader and a set of member sub-agents from the top-level
// `agents:` array; squads don't redefine agents. Selecting a squad per
// chat session controls which leader and which sub-agents the session uses.
type SquadEntry struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Leader      string   `json:"leader"`
	Members     []string `json:"members"`
	// Hidden keeps the squad out of the user-facing squad catalogue: it is not
	// offered in the web UI squad picker and the Omnis router is never told it
	// exists, so it can neither be chosen for a new chat nor routed to. It is
	// still fully built and remains resolvable by name (Manager.LookupSquad), so
	// a surface that knows to ask for it can run it directly.
	//
	// This is what lets a squad exist purely as a machine-facing entry point —
	// the Session Search squad, which the search box runs directly so the query
	// reaches the session_search agent with no leader in between, but which has
	// no business appearing as a squad a user starts a chat with.
	Hidden bool `json:"hidden,omitempty"`
}

// AgentEntry describes one agent in the JSON runtime config. Model selection
// is owned exclusively by models.json — an agent picks a model via ModelRef
// and inherits provider/base_url/api_key/context_length/prices from there.
// Older agent.json files may still carry provider/model/base_url/api_key
// fields; Go's JSON decoder silently drops them.
type AgentEntry struct {
	Name                  string   `json:"name"`
	ModelRef              string   `json:"model_ref"`
	Description           string   `json:"description"`
	Instruction           string   `json:"instruction"`
	Enabled               *bool    `json:"enabled"`
	Leader                *bool    `json:"leader"`
	BuiltIn               *bool    `json:"builtin"`
	AllowFileAttachments  *bool    `json:"allow_file_attachments"`
	Tools                 []string `json:"tools"`
	Skills                []string `json:"skills"`
	MCPConfigPath         string   `json:"mcp_config_path"`
	MCPServers            []string `json:"mcp_servers"`
	A2AAgents             []string `json:"a2a_agents,omitempty"`
	PermissionsConfigPath string   `json:"permissions_config_path"`
	// MaxInstances caps how many invocations of this sub-agent the leader may
	// run in parallel from a single tool call. <= 1 (the default) keeps the
	// classic one-at-a-time tool; > 1 exposes a batch/fan-out tool.
	MaxInstances int `json:"max_instances,omitempty"`
	// MaxToolCalls caps how many tool calls this agent may make in ONE user turn.
	// 0 (the default) = uncapped.
	//
	// This is a design limit, not a spend ceiling (that is agents.json
	// `turn_budget`): it bounds how much work the agent does, and when it trips
	// the agent is told to conclude with what it has — the user is never asked.
	// It matters most for a sub-agent, whose cost is QUADRATIC in its tool calls:
	// it runs its own flow loop and re-sends its entire accumulated context —
	// every fetched page included — on each model call. research_critic reached
	// 9.1M prompt tokens from ~20 fetches across 2 invocations, so capping N is
	// worth far more than capping tokens.
	MaxToolCalls int `json:"max_tool_calls,omitempty"`
	// MaxToolCallsPerCall caps the tool calls of ONE invocation of this agent as
	// a sub-agent (0 = uncapped). Unlike MaxToolCalls it is not shared by the
	// parallel instances of a fan-out, so it is the cap a web_agent ×10 can use.
	// See agent/call_cap.go.
	MaxToolCallsPerCall int `json:"max_tool_calls_per_call,omitempty"`
	// ResumableSessions controls durable, re-attachable sessions for this
	// sub-agent: each call returns a `session` handle the leader can pass back as
	// `resume_session` to continue that exact conversation (keeping its prior
	// context) instead of starting fresh. It is a tri-state pointer with an
	// **opt-out** default: nil (absent) ⇒ ENABLED; set it to false to disable and
	// revert the sub-agent to a stateless pure function. Composes with
	// MaxInstances (each parallel task gets its own handle).
	ResumableSessions *bool `json:"resumable_sessions,omitempty"`
	// CollectionConnectors opts this agent out of receiving the tools of the MCP
	// servers chosen in the conversation's collection. Tri-state, opt-out:
	// nil (absent) ⇒ enabled; only an explicit false disables.
	CollectionConnectors *bool `json:"collection_connectors,omitempty"`
	// SubAgents is this agent's OWN team: agents it may delegate to, mounted as
	// agenttool wrappers on its tool list exactly as a squad root mounts its
	// members. It is how an expensive specialist pushes bulk retrieval into a
	// cheap gatherer's context instead of accumulating it in its own (see
	// nested_subagents.go for why that matters and the contract that makes it
	// safe). Names must be enabled agents; the graph must be acyclic.
	//
	// Distinct from a squad's `members`, which is what the LEADER may delegate to.
	// An agent reachable only through `subagents` is built but never handed to the
	// leader, so a pure gatherer can serve one specialist without cluttering the
	// coordinator's tool list.
	SubAgents []string `json:"subagents,omitempty"`
	// DeferredTools lists tool names or path.Match globs ("lsp_*") whose
	// declarations are withheld from every model call until the session loads
	// them with tool_search (or calls one by name). See agent/deferred_tools.go.
	DeferredTools []string `json:"deferred_tools,omitempty"`
	// TurnReminder is a short note appended to every typed user message of
	// this agent's requests when it is a squad root (agent/turn_reminder.go).
	// A rule a weaker model skips at the top of a long system instruction is
	// read when it sits next to the user's words.
	TurnReminder string `json:"turn_reminder,omitempty"`
	// ReadOnly makes the agent unable to change the filesystem outside the
	// scratch directories: Bash runs under the Landlock sandbox, file writes
	// are limited to scratch paths, project-changing tools are removed. See
	// agent/read_only.go.
	ReadOnly bool `json:"read_only,omitempty"`
	// Lessons switches agent lessons (hints learned from this agent's earlier
	// tool errors) for this agent. Opt-out: nil (absent) ⇒ on; only an explicit
	// false turns them off. See agent/lessons_callbacks.go.
	Lessons *bool `json:"lessons,omitempty"`
}

// ProviderEntry describes one reusable provider profile in models.json.
// A provider groups credentials and an endpoint so multiple models can share
// them via `provider_ref` on a ModelEntry.
type ProviderEntry struct {
	Kind    string `json:"kind"`
	BaseURL string `json:"base_url"`
	APIKey  string `json:"api_key"`
}

// ModelEntry describes one reusable model profile in models.json.
// Most fields are inherited from the referenced provider when set; explicit
// fields override the provider's defaults.
type ModelEntry struct {
	ProviderRef                string  `json:"provider_ref"`
	Provider                   string  `json:"provider"`
	Model                      string  `json:"model"`
	BaseURL                    string  `json:"base_url"`
	APIKey                     string  `json:"api_key"`
	ContextLength              int     `json:"context_length"`
	InputTokenPricePerMillion  float64 `json:"input_token_price_per_million"`
	OutputTokenPricePerMillion float64 `json:"output_token_price_per_million"`
	// CachedInputTokenPricePerMillion is the price for prompt tokens served
	// from the provider's prompt cache (Anthropic cache_read,
	// OpenAI prompt_tokens_details.cached_tokens). Defaults to
	// InputTokenPricePerMillion when unset (i.e. no cache discount).
	CachedInputTokenPricePerMillion float64 `json:"cached_input_token_price_per_million"`
	// CacheCreationTokenPricePerMillion is the price for prompt tokens that
	// populate the provider's prompt cache for the first time (Anthropic
	// cache_creation_input_tokens). Defaults to InputTokenPricePerMillion
	// when unset.
	CacheCreationTokenPricePerMillion float64 `json:"cache_creation_token_price_per_million"`
	// Embedding marks this model entry as an embeddings model (not a chat
	// model). The Web UI lists only Embedding:true models in the internal
	// embedding-model selector, and agents never pick one via model_ref.
	Embedding bool `json:"embedding,omitempty"`
	// Dim is the output dimension of an embedding model (e.g. 1536 for
	// text-embedding-3-small, 768 for nomic-embed-text). Ignored for chat
	// models. Zero means "learn from the first response".
	Dim int `json:"dim,omitempty"`
	// DisableStreaming forces agents using this model to call the
	// non-streaming endpoint even when the surface (web UI) requests SSE.
	// Set it for backends whose streamed output misbehaves (e.g. a quantised
	// model behind vLLM/LiteLLM that runs away only when streamed); the
	// non-streaming path delivers the full reply in one turn.
	DisableStreaming bool `json:"disable_streaming,omitempty"`
	// PromptCache enables Anthropic-style prompt caching for agents using this
	// model: the OpenAI-compat adapter adds `cache_control: {"type": "ephemeral"}`
	// breakpoints to the long-lived prefix (system instruction + tool catalogue)
	// and the latest turn so an upstream LiteLLM proxy fronting an Anthropic model
	// caches them.
	//
	// Tri-state (opt-out): nil/absent defaults to ON for `openai_compat`
	// providers — LiteLLM/gateway backends, where a client-side breakpoint is
	// what makes Anthropic caching engage at all, and which we verified silently
	// ignore the annotation when the backing model doesn't cache (Scaleway,
	// Llama/Mistral/GLM behind LiteLLM: HTTP 200, field ignored, no error) — and
	// OFF for a plain `openai` provider (it caches automatically server-side and
	// may reject the unrecognised field). An explicit `false` forces it off, a
	// `true` forces it on for any provider. Resolved by promptCacheEnabled at the
	// ModelEntry→RuntimeModelConfig boundary, so the runtime side stays a plain
	// bool.
	PromptCache *bool `json:"prompt_cache,omitempty"`
	// MaxOutputTokens is the output-token ceiling sent as `max_tokens` on every
	// request to this model (unless the request sets its own). Zero/absent sends
	// none and lets the backend pick its default — which a LiteLLM gateway gets
	// wrong for Anthropic models missing from its bundled cost map: it falls
	// back to 4096 tokens (thinking included) and cuts replies mid-answer.
	MaxOutputTokens int `json:"max_output_tokens,omitempty"`
	// AutoCompactWindow caps the window context compression works against,
	// below the model's context_length (0/absent ⇒ DefaultAutoCompactWindow,
	// 400k). A 1M-window model then summarises near 368k instead of near 920k:
	// every call re-sends the whole context, so a session held near 1M costs
	// ~2.5× more per call for the same work (Claude Code made the same choice in
	// 2.1.334). Set it to the context_length to use the full window.
	AutoCompactWindow int `json:"auto_compact_window,omitempty"`
	// Vision marks a model that accepts images: images an MCP tool returned
	// are then sent to it (absent ⇒ false: the model only sees the text line
	// naming each image).
	Vision *bool `json:"vision,omitempty"`
	// PromptProfile names the category of scaffold prompt texts the agents
	// running this model get (absent ⇒ "guided"). See validProfileName.
	PromptProfile string `json:"prompt_profile,omitempty"`
}

// modelsConfigFile is the on-disk shape of models.json.
type modelsConfigFile struct {
	Providers map[string]ProviderEntry `json:"providers"`
	Models    map[string]ModelEntry    `json:"models"`
	// EmbedModelRef names the model used as the internal semantic embedder.
	// Lives here so the Web UI Models panel can manage the whole embedding
	// config (the embedding model entries + which one is active) in one place.
	// An agents.json `embed_model_ref` or OMNIS_EMBED_MODEL_REF env override it.
	EmbedModelRef string `json:"embed_model_ref,omitempty"`
	// EvalModelRef names the model used for internal one-off evaluator calls —
	// currently the /goal completion judge (condition + transcript → yes/no).
	// It is a cheap "small fast model" role, distinct from any agent's model_ref;
	// when empty the evaluator falls back to the session's leader model so /goal
	// works out-of-the-box. An agents.json `eval_model_ref` or the
	// OMNIS_GOAL_MODEL_REF env override it. Mirrors EmbedModelRef precisely.
	EvalModelRef string `json:"eval_model_ref,omitempty"`
	// StopJudgeModelRef names the model of the unattended stop judge; unset or
	// unresolvable falls back to EvalModelRef. agents.json `stop_judge_model_ref`
	// and OMNIS_STOP_JUDGE_MODEL_REF override it.
	StopJudgeModelRef string `json:"stop_judge_model_ref,omitempty"`
	// OverrideModelRef names a single model that, when OverrideModelEnabled is
	// true, is forced onto EVERY agent — a temporary "run the whole fleet on one
	// model" switch (see applyModelOverride). The chosen ref is kept even while
	// disabled so toggling the flag flips between the single model and the
	// per-agent multi-model config without re-picking. OMNIS_OVERRIDE_MODEL_REF /
	// OMNIS_OVERRIDE_MODEL_ENABLED override these. The internal embedder and the
	// /goal evaluator models are deliberately unaffected (a chat model can't
	// embed, and the evaluator is an internal, non-agent role).
	OverrideModelRef     string `json:"override_model_ref,omitempty"`
	OverrideModelEnabled bool   `json:"override_model_enabled,omitempty"`
	// ClaudeModelMap overrides, alias by alias, which catalogue model a Claude
	// Code plugin agent's `model:` alias stands for (defaultClaudeModelMap).
	ClaudeModelMap map[string]string `json:"claude_model_map,omitempty"`
}

type runtimeConfigFile struct {
	// DisabledPlugins names the Claude Code plugins that are installed but
	// switched off: their agents, squad, skills and hooks are not loaded.
	DisabledPlugins       []string `json:"disabled_plugins,omitempty"`
	AppName               string   `json:"app_name"`
	BashTimeoutSeconds    int      `json:"bash_timeout_seconds"`
	MCPConfigPath         string   `json:"mcp_config_path"`
	PermissionsConfigPath string   `json:"permissions_config_path"`
	HooksConfigPath       string   `json:"hooks_config_path"`
	SerpAPIKey            string   `json:"serpapi_key"`
	SerperKey             string   `json:"serper_key"`
	// EmbedModelRef names the model in models.json used for internal semantic
	// embedding (code, registry, docs and session search). It must reference a
	// model entry flagged `"embedding": true`. Empty disables semantic recall
	// unless the OMNIS_EMBED_* environment provides an embedder instead.
	EmbedModelRef string `json:"embed_model_ref,omitempty"`
	// EvalModelRef overrides models.json `eval_model_ref` (the /goal evaluator
	// model). OMNIS_GOAL_MODEL_REF overrides this in turn.
	EvalModelRef string `json:"eval_model_ref,omitempty"`
	// StopJudgeModelRef overrides models.json `stop_judge_model_ref`.
	StopJudgeModelRef string       `json:"stop_judge_model_ref,omitempty"`
	Agents            []string     `json:"agents"`
	Squads            []SquadEntry `json:"squads"`
	// RouterSquad names the squad that acts as the Omnis router — the default
	// agent for new chats, which routes each request to the best-suited squad.
	// A pointer so we can distinguish absent (nil → default to "omnis") from an
	// explicit opt-out ("none"/""). Overridable by OMNIS_ROUTER_SQUAD.
	RouterSquad *string `json:"router_squad,omitempty"`
	// StartSquad names the squad new chats start on instead of the router — for
	// a deployment dedicated to one domain. Routing stays enabled: the start
	// squad can still hand an out-of-scope request back to the router.
	// Overridable by OMNIS_START_SQUAD. Unknown/hidden names are ignored.
	StartSquad string `json:"start_squad,omitempty"`
	// TurnBudget caps what one turn may spend before the user is asked whether
	// to continue. Absent → the defaults; either field set to 0 removes that
	// axis; both 0 makes turns unbounded (the pre-budget behaviour).
	// Overridable by OMNIS_TURN_MAX_TOOL_CALLS / OMNIS_TURN_MAX_TOKENS.
	TurnBudget *turnBudgetFile `json:"turn_budget,omitempty"`
	// MCPDeferredBudget is the token budget above which MCP tools are loaded
	// on demand. Absent -> 10000; 0 disables automatic deferral (only
	// `deferred: true` servers are then deferred); negative -> 0.
	// Overridable by OMNIS_MCP_DEFERRED_BUDGET.
	MCPDeferredBudget *int `json:"mcp_deferred_budget,omitempty"`
	// Lessons is the fleet-wide agent-lessons switch. Absent ⇒ off.
	// OMNIS_LESSONS (when set) overrides it.
	Lessons *lessonsFile `json:"lessons,omitempty"`
	// PluginMCPServers maps a Claude Code plugin name to the MCP servers (from
	// mcp_config.json) mounted on every agent of that plugin, e.g.
	// {"iapcli": ["aiforge"]}. Unknown servers are dropped with a log line.
	PluginMCPServers map[string][]string `json:"plugin_mcp_servers,omitempty"`
	// Models is no longer a supported field in agents.json. It is detected
	// here only to produce a clear migration error. Move the block to
	// models.json (see RuntimeSettings.ModelsConfigPath).
	LegacyModels json.RawMessage `json:"models,omitempty"`
}

// lessonsFile is the agents.json shape of the agent-lessons switch.
type lessonsFile struct {
	Enabled *bool `json:"enabled,omitempty"`
}

// turnBudgetFile is the agents.json shape of the per-turn spend ceiling.
// Pointers so an explicit 0 ("no ceiling on this axis") is distinguishable from
// an absent field ("use the default").
type turnBudgetFile struct {
	MaxToolCalls *int   `json:"max_tool_calls,omitempty"`
	MaxTokens    *int64 `json:"max_tokens,omitempty"`
	// MaxSeconds is the turn's wall-clock limit the agents are told about
	// (never enforced, never asks). 0/absent = none. OMNIS_TURN_MAX_SECONDS.
	MaxSeconds *int `json:"max_seconds,omitempty"`
}

// RuntimeProviderConfig is one normalized provider profile.
type RuntimeProviderConfig struct {
	Name    string
	Kind    string
	BaseURL string
	APIKey  string
}

// RuntimeModelConfig is one normalized model profile.
type RuntimeModelConfig struct {
	Name                              string
	Provider                          string
	Model                             string
	BaseURL                           string
	APIKey                            string
	ContextLength                     int
	InputTokenPricePerMillion         float64
	OutputTokenPricePerMillion        float64
	CachedInputTokenPricePerMillion   float64
	CacheCreationTokenPricePerMillion float64
	Embedding                         bool
	Dim                               int
	DisableStreaming                  bool
	PromptCache                       bool
	MaxOutputTokens                   int
	AutoCompactWindow                 int
	Vision                            bool
	PromptProfile                     string
}

// RuntimeAgentConfig is one fully-resolved agent configuration entry.
type RuntimeAgentConfig struct {
	Name     string
	ModelRef string
	// ConfiguredModelRef is the model_ref the agent itself declares. Unlike
	// ModelRef it is never rewritten by the single-model override, so editors
	// show (and save) the agent's own choice.
	ConfiguredModelRef                string
	Provider                          string
	Model                             string
	BaseURL                           string
	APIKey                            string
	ContextLength                     int
	InputTokenPricePerMillion         float64
	OutputTokenPricePerMillion        float64
	CachedInputTokenPricePerMillion   float64
	CacheCreationTokenPricePerMillion float64
	DisableStreaming                  bool
	PromptCache                       bool
	MaxOutputTokens                   int
	AutoCompactWindow                 int
	Vision                            bool
	PromptProfile                     string
	Description                       string
	Instruction                       string
	Enabled                           bool
	Leader                            bool
	BuiltIn                           bool
	AllowFileAttachments              bool
	Tools                             []string
	// Skills is the explicit list of skill names this agent can access from
	// the shared registry. Nil/empty means all installed skills are visible.
	Skills        []string
	MCPConfigPath string
	// MCPServers is the per-agent whitelist of MCP server names (matching
	// `name` fields in the resolved mcp_config.json). An empty / unset list
	// means the agent gets NO MCP servers — opt-in is explicit.
	MCPServers            []string
	PermissionsConfigPath string
	// A2AAgents is the per-agent list of A2A agent names this agent can reach.
	A2AAgents []string
	// MaxInstances is the resolved parallel-invocation cap (always >= 1).
	MaxInstances int
	// MaxToolCalls is this agent's per-turn tool-call cap (0 = uncapped).
	MaxToolCalls int
	// MaxToolCallsPerCall is the cap per sub-agent invocation (0 = uncapped).
	MaxToolCallsPerCall int
	// ResumableSessions is the resolved (opt-out default applied) flag for durable,
	// re-attachable sub-agent sessions: true unless the agent explicitly opted out.
	// The leader can resume a prior call via its returned handle. See AgentEntry.
	ResumableSessions bool
	// CollectionConnectors is the resolved opt-out flag (true unless the agent
	// set collection_connectors:false). See AgentEntry.
	CollectionConnectors bool
	// SubAgents is this agent's own delegable team (see AgentEntry.SubAgents).
	// Validated as an acyclic graph over enabled agents by validateSubAgentGraph.
	SubAgents []string
	// DeferredTools is the trimmed agent.json deferred_tools list (case kept:
	// tool names are case-sensitive).
	DeferredTools []string
	// TurnReminder is agent.json turn_reminder, trimmed (see AgentEntry).
	TurnReminder string
	// ReadOnly is agent.json read_only (see AgentEntry.ReadOnly).
	ReadOnly bool
	// Lessons is agent.json lessons with its opt-out default applied (true
	// unless explicitly false). The fleet-wide switch is RuntimeSettings.LessonsEnabled.
	Lessons bool
	// Plugin is the Claude Code plugin this agent comes from ("demo"), and
	// PluginType its qualified Claude name ("demo:worker"); both "" for an
	// agent that is not a plugin's.
	Plugin     string
	PluginType string
}

// RuntimeSquadConfig is one normalized squad: a named group composed of an
// existing leader agent plus a set of member sub-agents. Members are
// references by name into RuntimeSettings.Agents; the squad itself does not
// own agent definitions, skills, tools or MCP — those live on the agents.
type RuntimeSquadConfig struct {
	Name        string
	Description string
	Leader      string
	Members     []string
	// Hidden — see SquadEntry.Hidden. Excluded from the router catalogue and the
	// web UI squad list; still built and resolvable by name.
	Hidden bool
	// Plugin is the Claude Code plugin that provides this squad ("" otherwise).
	Plugin string
}

// DefaultSquadName is the name of the squad used when a session does not
// specify one (the general-purpose, hands-on local/system squad). Always
// present in RuntimeSettings.Squads after resolution (synthesised when the
// config file does not declare one).
const DefaultSquadName = "system"

// RuntimeSettings is the merged runtime configuration after precedence
// resolution: defaults -> JSON -> ENV -> Options.
type RuntimeSettings struct {
	// ConfigWarnings lists configuration problems that were worked around
	// rather than failing the resolution (e.g. a squad dropped because its
	// leader is no longer an enabled agent). Shown in Settings.
	ConfigWarnings []string
	// PromptOverrides replaces shared prompt texts by id (prompt_overrides.json,
	// see prompt_overrides.go). Nil when no layer has the file.
	PromptOverrides map[string]string
	// PromptProfiles holds, per prompt profile (a model's prompt_profile),
	// the texts replacing the global ones for the agents on such a model
	// (prompt_overrides.json "profiles"). Nil when none is declared.
	PromptProfiles map[string]map[string]string
	// reach records which agents each prompt text reaches while a generation
	// is built (BuildInstance sets it; nil elsewhere, where recording is a no-op).
	reach                 *promptReach
	ConfigPath            string
	ModelsConfigPath      string
	Providers             map[string]RuntimeProviderConfig
	AppName               string
	BashTimeoutSeconds    int
	MCPConfigPath         string
	PermissionsConfigPath string
	// HooksConfigPath is the resolved path to hooks.json, defining Claude
	// Code-style lifecycle hooks (shell commands fired before/after tools, on
	// prompt submit, on stop, etc.). Empty/missing means no hooks.
	HooksConfigPath string
	// PluginHookLayers is the hooks declaration of each enabled Claude Code
	// plugin that has one, applied on top of hooks.json.
	PluginHookLayers []hooks.PluginLayer
	// A2AConfigPath is the resolved path to a2a_config.json, defining remote
	// A2A agent endpoints that any agent's `a2a_agents` list can reference.
	A2AConfigPath string
	SerpAPIKey    string
	// SerperKey is the Serper.dev API key (recommended, cheaper web-search
	// provider). Resolved as an env-var name first, like SerpAPIKey.
	SerperKey string
	// EmbedModelRef names the model in Models used as the internal embedder for
	// semantic recall. Empty means no config-selected embedder (the OMNIS_EMBED_*
	// environment may still provide one).
	EmbedModelRef string
	// EvalModelRef names the model in Models used for internal one-off evaluator
	// calls (the /goal completion judge). Empty means the evaluator falls back to
	// the session's leader model. See modelsConfigFile.EvalModelRef.
	EvalModelRef string
	// StopJudgeModelRef names the model in Models used by the unattended stop
	// judge; empty or unresolvable falls back to the evaluator model.
	StopJudgeModelRef string
	// OverrideModelRef / OverrideModelEnabled implement the "single model for all
	// agents" switch: when enabled and the ref resolves in Models, every agent's
	// model connection + pricing fields are overwritten with that model
	// (applyModelOverride). Disabled restores the per-agent config. Sourced from
	// models.json + OMNIS_OVERRIDE_MODEL_REF / OMNIS_OVERRIDE_MODEL_ENABLED.
	OverrideModelRef     string
	OverrideModelEnabled bool
	Models               map[string]RuntimeModelConfig
	Agents               []RuntimeAgentConfig
	// Squads is the normalised list of named agent groups. Always contains
	// at least one entry named DefaultSquadName.
	Squads []RuntimeSquadConfig
	// RouterSquad is the resolved name of the Omnis router squad (the default
	// agent for new chats). Empty means routing is disabled (opt-out). The
	// router agent + leaderless squad are injected by ensureRouterSquad in the
	// build path when missing.
	RouterSquad string
	// StartSquad is the resolved squad new chats start on, or "" to start on the
	// router (or the default squad when routing is off). See Manager.StartSquad.
	StartSquad string
	// TurnBudget is the resolved per-turn spend ceiling. When a turn crosses it
	// the user is asked whether to continue; an unlimited value (both axes zero)
	// disables the gate entirely. See internal/budget and agent/budget_plugin.go.
	TurnBudget budget.Limits
	// MCPDeferredBudget is the resolved token budget for eagerly declared MCP
	// tools. 0 disables automatic deferral: only servers declared
	// `deferred: true` are then deferred. See defaultMCPDeferredBudget.
	MCPDeferredBudget int
	// LessonsEnabled is the resolved fleet-wide agent-lessons switch:
	// OMNIS_LESSONS (when set) > agents.json lessons.enabled > off.
	LessonsEnabled bool
}

// AgentConfig returns the effective config for one agent name.
func (s RuntimeSettings) AgentConfig(name string) (RuntimeAgentConfig, bool) {
	needle := strings.ToLower(strings.TrimSpace(name))
	if needle == "" {
		return RuntimeAgentConfig{}, false
	}
	for _, cfg := range s.Agents {
		if strings.ToLower(strings.TrimSpace(cfg.Name)) == needle {
			return cfg, true
		}
	}
	return RuntimeAgentConfig{}, false
}

// LeaderConfig returns the mandatory leader agent configuration.
func (s RuntimeSettings) LeaderConfig() (RuntimeAgentConfig, bool) {
	return s.AgentConfig("leader")
}

// Squad returns the squad with the given name (case-insensitive).
func (s RuntimeSettings) Squad(name string) (RuntimeSquadConfig, bool) {
	needle := strings.ToLower(strings.TrimSpace(name))
	if needle == "" {
		return RuntimeSquadConfig{}, false
	}
	for _, sq := range s.Squads {
		if sq.Name == needle {
			return sq, true
		}
	}
	return RuntimeSquadConfig{}, false
}

// DefaultSquad returns the squad named DefaultSquadName. Callers can rely on
// it being present after ResolveRuntimeSettings.
func (s RuntimeSettings) DefaultSquad() (RuntimeSquadConfig, bool) {
	return s.Squad(DefaultSquadName)
}

// normalizeNames lower-cases, trims and de-dups a list of names while
// preserving order. Returns nil for an empty input so the field round-trips
// cleanly through JSON.
// trimList trims and de-duplicates entries, keeping their case.
func trimList(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, raw := range in {
		t := strings.TrimSpace(raw)
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out
}

func normalizeNames(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, raw := range in {
		t := strings.ToLower(strings.TrimSpace(raw))
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func normalizeTools(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, raw := range in {
		t := strings.TrimSpace(raw)
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out
}

func defaultAgents() []RuntimeAgentConfig {
	return []RuntimeAgentConfig{
		{
			Name:                 "leader",
			Enabled:              true,
			Leader:               true,
			Lessons:              true,
			CollectionConnectors: true,
		},
		{
			Name:                 "investigator",
			Enabled:              true,
			Tools:                []string{"fs", "mcp"},
			Lessons:              true,
			CollectionConnectors: true,
		},
		{
			Name:                 "summariser",
			Enabled:              true,
			Tools:                []string{},
			Lessons:              true,
			CollectionConnectors: true,
		},
	}
}

// removedAgentNames are agents that no longer exist (the curator and reflector
// went away with soft-skills). Configs naming them keep loading: the names are
// dropped from the agents list, squads and `subagents` teams, never an error —
// user overlays in $OMNIS_HOME will carry them for years.
var removedAgentNames = map[string]bool{"curator": true, "reflector": true}

func isRemovedAgent(name string) bool {
	return removedAgentNames[strings.ToLower(strings.TrimSpace(name))]
}

// removedAgentsLog remembers the last set of removed agent names logged, so
// the notice is printed once per distinct set rather than on every resolution
// (each reload, plugin listing and parsed-config GET resolves the settings).
var removedAgentsLog struct {
	mu   sync.Mutex
	last string
}

// logRemovedAgents logs the removed agent names found in the config, each once
// and sorted, and only when that set differs from the last one logged.
func logRemovedAgents(dropped []string) {
	if len(dropped) == 0 {
		return
	}
	seen := make(map[string]bool, len(dropped))
	names := make([]string, 0, len(dropped))
	for _, n := range dropped {
		if n != "" && !seen[n] {
			seen[n] = true
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return
	}
	sort.Strings(names)
	key := strings.Join(names, ",")
	removedAgentsLog.mu.Lock()
	defer removedAgentsLog.mu.Unlock()
	if key == removedAgentsLog.last {
		return
	}
	removedAgentsLog.last = key
	log.Printf("config: ignoring removed agents %v (soft-skills were removed)", names)
}

// dropRemovedAgents strips the removed agent names from the agents list and
// from every squad (a squad led by one has its leader cleared). It returns the
// dropped occurrences, for logging.
func dropRemovedAgents(cfg *runtimeConfigFile) []string {
	var dropped []string
	keep := cfg.Agents[:0:0]
	for _, name := range cfg.Agents {
		if isRemovedAgent(name) {
			dropped = append(dropped, strings.ToLower(strings.TrimSpace(name)))
			continue
		}
		keep = append(keep, name)
	}
	cfg.Agents = keep
	for i := range cfg.Squads {
		sq := &cfg.Squads[i]
		if isRemovedAgent(sq.Leader) {
			dropped = append(dropped, strings.ToLower(strings.TrimSpace(sq.Leader)))
			sq.Leader = ""
		}
		members := sq.Members[:0:0]
		for _, m := range sq.Members {
			if isRemovedAgent(m) {
				dropped = append(dropped, strings.ToLower(strings.TrimSpace(m)))
				continue
			}
			members = append(members, m)
		}
		sq.Members = members
	}
	return dropped
}

// normalizeSubAgents normalises a `subagents` list and drops the removed agents.
func normalizeSubAgents(in []string) []string {
	out := normalizeNames(in)
	if len(out) == 0 {
		return out
	}
	keep := out[:0]
	for _, n := range out {
		if !removedAgentNames[n] {
			keep = append(keep, n)
		}
	}
	if len(keep) == 0 {
		return nil
	}
	return keep
}

func normalizeProviderCatalog(providers map[string]ProviderEntry) map[string]RuntimeProviderConfig {
	if len(providers) == 0 {
		return map[string]RuntimeProviderConfig{}
	}
	out := make(map[string]RuntimeProviderConfig, len(providers))
	for rawName, p := range providers {
		name := strings.ToLower(strings.TrimSpace(rawName))
		if name == "" {
			continue
		}
		out[name] = RuntimeProviderConfig{
			Name:    name,
			Kind:    strings.TrimSpace(p.Kind),
			BaseURL: resolveBaseURLReference(strings.TrimSpace(p.BaseURL), fmt.Sprintf("provider %q base_url", name)),
			APIKey:  resolveAPIKeyReference(strings.TrimSpace(p.APIKey), fmt.Sprintf("provider %q api_key", name)),
		}
	}
	return out
}

func normalizeModelCatalog(models map[string]ModelEntry, providers map[string]RuntimeProviderConfig) (map[string]RuntimeModelConfig, error) {
	if len(models) == 0 {
		return map[string]RuntimeModelConfig{}, nil
	}
	out := make(map[string]RuntimeModelConfig, len(models))
	for rawName, m := range models {
		name := strings.ToLower(strings.TrimSpace(rawName))
		if name == "" {
			continue
		}
		providerRef := strings.ToLower(strings.TrimSpace(m.ProviderRef))
		var refProvider RuntimeProviderConfig
		if providerRef != "" {
			p, ok := providers[providerRef]
			if !ok {
				return nil, fmt.Errorf("models config: model %q references unknown provider_ref %q", name, providerRef)
			}
			refProvider = p
		}
		provider := firstNonEmpty(strings.TrimSpace(m.Provider), refProvider.Kind)
		out[name] = RuntimeModelConfig{
			Name:     name,
			Provider: provider,
			Model:    strings.TrimSpace(m.Model),
			// Resolve the model's OWN reference first, falling back to the
			// provider's ALREADY-RESOLVED value only when the model doesn't
			// override it (or its override doesn't resolve). Deliberately not
			// `resolveXReference(firstNonEmpty(m.X, refProvider.X))`: refProvider.X
			// has already been through resolveXReference once, and re-running an
			// already-resolved literal secret/URL through the env-var-name
			// heuristic a second time is an unnecessary (if unlikely) way for a
			// working credential to be mistaken for a broken reference.
			BaseURL:                           firstNonEmpty(resolveBaseURLReference(strings.TrimSpace(m.BaseURL), fmt.Sprintf("model %q base_url", name)), refProvider.BaseURL),
			APIKey:                            firstNonEmpty(resolveAPIKeyReference(strings.TrimSpace(m.APIKey), fmt.Sprintf("model %q api_key", name)), refProvider.APIKey),
			ContextLength:                     m.ContextLength,
			InputTokenPricePerMillion:         m.InputTokenPricePerMillion,
			OutputTokenPricePerMillion:        m.OutputTokenPricePerMillion,
			CachedInputTokenPricePerMillion:   m.CachedInputTokenPricePerMillion,
			CacheCreationTokenPricePerMillion: m.CacheCreationTokenPricePerMillion,
			Embedding:                         m.Embedding,
			Dim:                               m.Dim,
			DisableStreaming:                  m.DisableStreaming,
			PromptCache:                       promptCacheEnabled(m.PromptCache, provider),
			MaxOutputTokens:                   max(m.MaxOutputTokens, 0),
			AutoCompactWindow:                 max(m.AutoCompactWindow, 0),
			Vision:                            m.Vision != nil && *m.Vision,
			PromptProfile:                     resolvedProfile(m.PromptProfile),
		}
	}
	return out, nil
}

func resolveAgentEntries(entries []AgentEntry, modelCatalog map[string]RuntimeModelConfig) ([]RuntimeAgentConfig, error) {
	out := make([]RuntimeAgentConfig, 0, len(entries))
	for _, e := range entries {
		name := strings.ToLower(strings.TrimSpace(e.Name))
		if name == "" {
			continue
		}
		modelRef := strings.ToLower(strings.TrimSpace(e.ModelRef))
		refModel := RuntimeModelConfig{}
		if modelRef != "" {
			m, ok := modelCatalog[modelRef]
			if !ok {
				return nil, fmt.Errorf("runtime config: agent %q references unknown model_ref %q", name, modelRef)
			}
			refModel = m
		}
		enabled := true
		if e.Enabled != nil {
			enabled = *e.Enabled
		}
		// Leader flag controls squad-leader eligibility and teammate-tool
		// wiring. The agent literally named "leader" is the canonical default
		// and is always leader-eligible (and always enabled). Any other agent
		// can be marked leader explicitly.
		leader := false
		if e.Leader != nil {
			leader = *e.Leader
		}
		if name == "leader" {
			enabled = true
			leader = true
		}
		allowFileAttachments := false
		if e.AllowFileAttachments != nil {
			allowFileAttachments = *e.AllowFileAttachments
		}
		builtIn := false
		if e.BuiltIn != nil {
			builtIn = *e.BuiltIn
		}
		maxInstances := e.MaxInstances
		if maxInstances < 1 {
			maxInstances = 1
		}
		out = append(out, RuntimeAgentConfig{
			Name:                              name,
			ModelRef:                          modelRef,
			ConfiguredModelRef:                modelRef,
			Provider:                          refModel.Provider,
			Model:                             refModel.Model,
			BaseURL:                           refModel.BaseURL,
			APIKey:                            refModel.APIKey,
			ContextLength:                     refModel.ContextLength,
			InputTokenPricePerMillion:         refModel.InputTokenPricePerMillion,
			OutputTokenPricePerMillion:        refModel.OutputTokenPricePerMillion,
			CachedInputTokenPricePerMillion:   refModel.CachedInputTokenPricePerMillion,
			CacheCreationTokenPricePerMillion: refModel.CacheCreationTokenPricePerMillion,
			DisableStreaming:                  refModel.DisableStreaming,
			PromptCache:                       refModel.PromptCache,
			MaxOutputTokens:                   refModel.MaxOutputTokens,
			AutoCompactWindow:                 refModel.AutoCompactWindow,
			Vision:                            refModel.Vision,
			PromptProfile:                     refModel.PromptProfile,
			Description:                       strings.TrimSpace(e.Description),
			Instruction:                       strings.TrimSpace(e.Instruction),
			Enabled:                           enabled,
			Leader:                            leader,
			BuiltIn:                           builtIn,
			AllowFileAttachments:              allowFileAttachments,
			Tools:                             normalizeTools(e.Tools),
			Skills:                            normalizeNames(e.Skills),
			MCPConfigPath:                     strings.TrimSpace(e.MCPConfigPath),
			MCPServers:                        normalizeNames(e.MCPServers),
			PermissionsConfigPath:             strings.TrimSpace(e.PermissionsConfigPath),
			A2AAgents:                         normalizeNames(e.A2AAgents),
			MaxInstances:                      maxInstances,
			MaxToolCalls:                      maxInt(e.MaxToolCalls, 0),
			MaxToolCallsPerCall:               maxInt(e.MaxToolCallsPerCall, 0),
			ResumableSessions:                 resumableEnabled(e.ResumableSessions),
			CollectionConnectors:              collectionConnectorsEnabled(e.CollectionConnectors),
			SubAgents:                         normalizeSubAgents(e.SubAgents),
			DeferredTools:                     trimList(e.DeferredTools),
			TurnReminder:                      strings.TrimSpace(e.TurnReminder),
			ReadOnly:                          e.ReadOnly,
			Lessons:                           e.Lessons == nil || *e.Lessons,
		})
	}
	return out, nil
}

func inheritAgentModelFromLeader(in RuntimeAgentConfig, leader RuntimeAgentConfig) RuntimeAgentConfig {
	out := in
	if strings.TrimSpace(out.Provider) == "" {
		out.Provider = leader.Provider
	}
	if strings.TrimSpace(out.Model) == "" {
		out.Model = leader.Model
	}
	if strings.TrimSpace(out.BaseURL) == "" {
		out.BaseURL = leader.BaseURL
	}
	if strings.TrimSpace(out.APIKey) == "" {
		out.APIKey = leader.APIKey
	}
	if out.ContextLength == 0 {
		out.ContextLength = leader.ContextLength
		out.AutoCompactWindow = leader.AutoCompactWindow
	}
	if out.ModelRef == "" && out.PromptProfile == "" {
		out.PromptProfile = leader.PromptProfile
	}
	if out.InputTokenPricePerMillion == 0 {
		out.InputTokenPricePerMillion = leader.InputTokenPricePerMillion
	}
	if out.OutputTokenPricePerMillion == 0 {
		out.OutputTokenPricePerMillion = leader.OutputTokenPricePerMillion
	}
	if out.CachedInputTokenPricePerMillion == 0 {
		out.CachedInputTokenPricePerMillion = leader.CachedInputTokenPricePerMillion
	}
	if out.CacheCreationTokenPricePerMillion == 0 {
		out.CacheCreationTokenPricePerMillion = leader.CacheCreationTokenPricePerMillion
	}
	return out
}

func withInheritedModels(agents []RuntimeAgentConfig) ([]RuntimeAgentConfig, error) {
	var leader RuntimeAgentConfig
	foundLeader := false
	for _, a := range agents {
		if a.Name == "leader" {
			leader = a
			foundLeader = true
			break
		}
	}
	if !foundLeader {
		return nil, fmt.Errorf("runtime config: missing mandatory agents entry with name=leader")
	}
	out := make([]RuntimeAgentConfig, 0, len(agents))
	for _, a := range agents {
		if a.Name == "leader" {
			out = append(out, a)
			continue
		}
		out = append(out, inheritAgentModelFromLeader(a, leader))
	}
	return out, nil
}

func mapAgentEntries(entries []RuntimeAgentConfig, fn func(RuntimeAgentConfig) RuntimeAgentConfig) []RuntimeAgentConfig {
	out := make([]RuntimeAgentConfig, 0, len(entries))
	for _, e := range entries {
		out = append(out, fn(e))
	}
	return out
}

func normalizedAgentConfig(in RuntimeAgentConfig) RuntimeAgentConfig {
	return RuntimeAgentConfig{
		Name:                              strings.ToLower(strings.TrimSpace(in.Name)),
		ModelRef:                          strings.ToLower(strings.TrimSpace(in.ModelRef)),
		ConfiguredModelRef:                strings.ToLower(strings.TrimSpace(in.ConfiguredModelRef)),
		Provider:                          strings.TrimSpace(in.Provider),
		Model:                             strings.TrimSpace(in.Model),
		BaseURL:                           strings.TrimSpace(in.BaseURL),
		APIKey:                            strings.TrimSpace(in.APIKey),
		ContextLength:                     in.ContextLength,
		InputTokenPricePerMillion:         in.InputTokenPricePerMillion,
		OutputTokenPricePerMillion:        in.OutputTokenPricePerMillion,
		CachedInputTokenPricePerMillion:   in.CachedInputTokenPricePerMillion,
		CacheCreationTokenPricePerMillion: in.CacheCreationTokenPricePerMillion,
		DisableStreaming:                  in.DisableStreaming,
		PromptCache:                       in.PromptCache,
		MaxOutputTokens:                   in.MaxOutputTokens,
		AutoCompactWindow:                 in.AutoCompactWindow,
		Vision:                            in.Vision,
		PromptProfile:                     in.PromptProfile,
		Description:                       strings.TrimSpace(in.Description),
		Instruction:                       strings.TrimSpace(in.Instruction),
		Enabled:                           in.Enabled,
		Leader:                            in.Leader,
		BuiltIn:                           in.BuiltIn,
		AllowFileAttachments:              in.AllowFileAttachments,
		Tools:                             normalizeTools(in.Tools),
		Skills:                            normalizeNames(in.Skills),
		MCPConfigPath:                     strings.TrimSpace(in.MCPConfigPath),
		MCPServers:                        normalizeNames(in.MCPServers),
		PermissionsConfigPath:             strings.TrimSpace(in.PermissionsConfigPath),
		A2AAgents:                         normalizeNames(in.A2AAgents),
		MaxInstances:                      maxInt(in.MaxInstances, 1),
		MaxToolCalls:                      maxInt(in.MaxToolCalls, 0),
		MaxToolCallsPerCall:               maxInt(in.MaxToolCallsPerCall, 0),
		ResumableSessions:                 in.ResumableSessions,
		CollectionConnectors:              in.CollectionConnectors,
		SubAgents:                         normalizeSubAgents(in.SubAgents),
		DeferredTools:                     trimList(in.DeferredTools),
		TurnReminder:                      strings.TrimSpace(in.TurnReminder),
		ReadOnly:                          in.ReadOnly,
		Lessons:                           in.Lessons,
		Plugin:                            in.Plugin,
		PluginType:                        in.PluginType,
	}
}

// resumableEnabled resolves the per-agent resumable-sessions flag. Durable,
// re-attachable sub-agent sessions are ON by default (opt-out): an absent flag
// (nil) means enabled; only an explicit false disables them.
func resumableEnabled(p *bool) bool {
	return p == nil || *p
}

// collectionConnectorsEnabled resolves the per-agent collection_connectors
// flag: ON by default (opt-out); only an explicit false disables.
func collectionConnectorsEnabled(p *bool) bool {
	return p == nil || *p
}

// promptCacheEnabled resolves the per-model prompt_cache flag (opt-out for
// gateways). An explicit value always wins; when absent (nil) the default is ON
// for `openai_compat` providers and OFF otherwise. Rationale: client-side
// `cache_control` breakpoints are what make Anthropic prompt caching engage
// behind a LiteLLM/OpenAI-compat gateway (an un-annotated request caches 0%),
// and non-caching openai_compat backends (e.g. Scaleway-hosted Llama/Mistral/GLM
// behind LiteLLM) silently ignore the annotation — verified to return HTTP 200
// with the field dropped, never an error. A plain `openai` endpoint caches
// automatically server-side and may reject the unrecognised field, so it stays
// off unless opted in. Only the openai/openai_compat adapters honour the flag
// (see applyModelPrefs); gemini/native-anthropic ignore it regardless.
func promptCacheEnabled(p *bool, provider string) bool {
	if p != nil {
		return *p
	}
	return strings.EqualFold(strings.TrimSpace(provider), "openai_compat")
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// resolveSquadEntries normalises raw JSON squad entries against the agent
// catalogue:
//   - squad names are lower-cased and unique
//   - leader and members reference existing, enabled agents
//   - the squad's leader is an agent marked `leader: true`
//   - members are de-duplicated; the leader is never listed as a member
//
// A broken squad never fails the whole configuration: a squad whose name is
// empty or repeated, whose leader is missing or not a leader, or (leaderless)
// that does not end with exactly one member is dropped; a member that is not
// an enabled agent is dropped from its squad. Each drop is returned as a
// warning (and logged by the caller). Typical cause: a user overlay that still
// names agents of a Claude Code plugin since uninstalled — that must not stop
// the server from starting.
func resolveSquadEntries(entries []SquadEntry, agents []RuntimeAgentConfig) ([]RuntimeSquadConfig, []string) {
	enabled := map[string]RuntimeAgentConfig{}
	for _, a := range agents {
		if a.Enabled {
			enabled[a.Name] = a
		}
	}
	var warnings []string
	warn := func(format string, args ...any) {
		warnings = append(warnings, fmt.Sprintf(format, args...))
	}
	seenName := map[string]bool{}
	out := make([]RuntimeSquadConfig, 0, len(entries))
	for _, e := range entries {
		name := strings.ToLower(strings.TrimSpace(e.Name))
		if name == "" {
			warn("squad with an empty name ignored")
			continue
		}
		if seenName[name] {
			warn("duplicate squad name %q: later entry ignored", name)
			continue
		}
		seenName[name] = true
		leader := strings.ToLower(strings.TrimSpace(e.Leader))
		// A leaderless squad (leader "" or "none") runs a single member agent
		// directly as the runner root — no coordinator. It must declare exactly
		// one member, which need not be marked leader:true.
		leaderless := leader == "" || leader == "none"
		seenMember := map[string]bool{}
		if !leaderless {
			leaderCfg, ok := enabled[leader]
			if !ok {
				warn("squad %q disabled: leader %q is not an enabled agent", name, leader)
				continue
			}
			if !leaderCfg.Leader {
				warn("squad %q disabled: leader %q is not marked as leader: true", name, leader)
				continue
			}
			seenMember[leader] = true
		}
		members := make([]string, 0, len(e.Members))
		var missing []string
		for _, raw := range e.Members {
			m := strings.ToLower(strings.TrimSpace(raw))
			if m == "" || seenMember[m] {
				continue
			}
			seenMember[m] = true
			if _, ok := enabled[m]; !ok {
				missing = append(missing, m)
				continue
			}
			members = append(members, m)
		}
		if leaderless {
			// Normalise the leaderless marker to "" internally; buildSquadInstance
			// keys on an empty Leader.
			leader = ""
			if len(members) != 1 {
				if len(missing) > 0 {
					warn("squad %q disabled: leaderless squad must have exactly one enabled member (got %d; not enabled: %s)", name, len(members), strings.Join(missing, ", "))
				} else {
					warn("squad %q disabled: leaderless squad must have exactly one member (got %d); set a leader to coordinate multiple agents", name, len(members))
				}
				continue
			}
		}
		if len(missing) > 0 {
			warn("squad %q: members not enabled, left out: %s", name, strings.Join(missing, ", "))
		}
		out = append(out, RuntimeSquadConfig{
			Name:        name,
			Description: strings.TrimSpace(e.Description),
			Leader:      leader,
			Members:     members,
			Hidden:      e.Hidden,
		})
	}
	return out, warnings
}

// synthesizeDefaultSquad builds the fallback squad (named DefaultSquadName)
// from the enabled agents when no `squads:` block is present. The leader is
// the agent named "leader" (mandatory); members are every other enabled agent.
func synthesizeDefaultSquad(agents []RuntimeAgentConfig) RuntimeSquadConfig {
	sq := RuntimeSquadConfig{Name: DefaultSquadName, Leader: "leader"}
	for _, a := range agents {
		// A plugin agent belongs to its plugin's squad, not the fallback one.
		if !a.Enabled || a.Name == "leader" || a.Plugin != "" {
			continue
		}
		sq.Members = append(sq.Members, a.Name)
	}
	return sq
}

// ensureDefaultSquad guarantees the squad list contains an entry named
// DefaultSquadName. When the caller provided squads but none is named
// "default", a synthesised default is prepended so the resolved list
// always has a fallback for sessions that don't specify a squad. This
// keeps the editor UX friendly: a user who creates a single non-default
// squad doesn't have to manually re-declare the default one alongside it.
func ensureDefaultSquad(squads []RuntimeSquadConfig, agents []RuntimeAgentConfig) ([]RuntimeSquadConfig, error) {
	for _, sq := range squads {
		if sq.Name == DefaultSquadName {
			return squads, nil
		}
	}
	synth := synthesizeDefaultSquad(agents)
	if len(squads) == 0 {
		return []RuntimeSquadConfig{synth}, nil
	}
	return append([]RuntimeSquadConfig{synth}, squads...), nil
}

// loadAgentFromRegistry loads an agent definition from the registry.
// Path is {registryDir}/{name}/agent.json. If the agent's name field is
// empty, it is inferred from the directory name.
// loadAgentFromRegistry searches registryDirs in order and returns the first
// agent.json found. This mirrors the config 3-layer lookup so that a
// $OMNIS_HOME/registry/agents/<name>/agent.json override takes precedence over
// ./registry/agents/<name>/agent.json without hiding agents that only exist in
// one of the layers.
// loadAgentFromRegistry resolves one agent by name across the registry search
// chain. Unlike a first-existing-wins lookup, it DEEP-MERGES the agent.json from
// every layer (low→high, configedit.MergeGeneric) so a per-user overlay that
// changes one field of a package-shipped agent keeps evolving with package
// updates to the agent's other fields, instead of shadowing the whole entry.
// instruction.md is taken from the highest-precedence layer that has one, and
// its frontmatter overlays the merged agent.json (the Claude Code–style
// markdown-agent contract). registryDirs is high→low precedence.
func loadAgentFromRegistry(name string, registryDirs []string) (AgentEntry, error) {
	// Collect agent.json maps low→high so higher layers overlay lower ones.
	var layers []map[string]any
	found := false
	for i := len(registryDirs) - 1; i >= 0; i-- {
		p := filepath.Join(registryDirs[i], name, "agent.json")
		jsonBytes, err := os.ReadFile(p)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return AgentEntry{}, fmt.Errorf("agent registry %q: %w", p, err)
		}
		var m map[string]any
		if err := json.Unmarshal(jsonBytes, &m); err != nil {
			return AgentEntry{}, fmt.Errorf("agent registry %q: decode json: %w", p, err)
		}
		layers = append(layers, m)
		found = true
	}

	// instruction.md from the highest-precedence layer (high→low, first wins).
	var instrBytes []byte
	instrFound := false
	for _, dir := range registryDirs {
		if ib, err := os.ReadFile(filepath.Join(dir, name, "instruction.md")); err == nil {
			instrBytes = ib
			instrFound = true
			found = true
			break
		}
	}

	if !found {
		return AgentEntry{}, fmt.Errorf("agent %q not found in any registry directory", name)
	}

	var e AgentEntry
	if len(layers) > 0 {
		merged := configedit.MergeGeneric(layers)
		mb, err := json.Marshal(merged)
		if err != nil {
			return AgentEntry{}, fmt.Errorf("agent registry %q: merge: %w", name, err)
		}
		if err := json.Unmarshal(mb, &e); err != nil {
			return AgentEntry{}, fmt.Errorf("agent registry %q: decode merged json: %w", name, err)
		}
	}
	if e.Name == "" {
		e.Name = name
	}
	if instrFound {
		if fm, _ := ParseInstructionMarkdown(instrBytes); fm.HasAny() {
			applyInstructionFrontmatter(&e, fm)
		}
	}
	return e, nil
}

// loadPluginAgentEntry is the entry of a plugin agent: the converted base as
// the lowest layer, then every registry agent.json for that name (low→high,
// registryDirs is high→low), deep-merged, so a user overlay changes only the
// fields it names. The instruction is the highest registry instruction.md for
// the name, else the converted one.
func loadPluginAgentEntry(base AgentEntry, registryDirs []string) (AgentEntry, error) {
	bb, err := json.Marshal(base)
	if err != nil {
		return AgentEntry{}, fmt.Errorf("plugin agent %q: %w", base.Name, err)
	}
	var baseMap map[string]any
	if err := json.Unmarshal(bb, &baseMap); err != nil {
		return AgentEntry{}, fmt.Errorf("plugin agent %q: %w", base.Name, err)
	}
	layers := []map[string]any{baseMap}
	for i := len(registryDirs) - 1; i >= 0; i-- {
		p := filepath.Join(registryDirs[i], base.Name, "agent.json")
		b, err := os.ReadFile(p)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return AgentEntry{}, fmt.Errorf("agent registry %q: %w", p, err)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			return AgentEntry{}, fmt.Errorf("agent registry %q: decode json: %w", p, err)
		}
		layers = append(layers, m)
	}
	mb, err := json.Marshal(configedit.MergeGeneric(layers))
	if err != nil {
		return AgentEntry{}, fmt.Errorf("plugin agent %q: merge: %w", base.Name, err)
	}
	var e AgentEntry
	if err := json.Unmarshal(mb, &e); err != nil {
		return AgentEntry{}, fmt.Errorf("plugin agent %q: decode merged json: %w", base.Name, err)
	}
	e.Name = base.Name
	e.Instruction = base.Instruction
	for _, dir := range registryDirs {
		if ib, err := os.ReadFile(filepath.Join(dir, base.Name, "instruction.md")); err == nil {
			e.Instruction = strings.TrimRight(StripInstructionFrontmatter(ib), "\n")
			if fm, _ := ParseInstructionMarkdown(ib); fm.HasAny() {
				applyInstructionFrontmatter(&e, fm)
			}
			break
		}
	}
	return e, nil
}

// pluginResolution is what the discovered, enabled plugins contribute to a
// resolution: agent entries (registry overlays applied), squads, and which
// plugin each agent / squad belongs to.
type pluginResolution struct {
	agents      []AgentEntry
	squads      []SquadEntry
	owner       map[string]string // agent name → plugin
	typ         map[string]string // agent name → "plugin:agent"
	squadPlugin map[string]string // squad name → plugin
	catalog     *pluginCatalog    // published with skillDirs at the end of a successful resolution
	skillDirs   []string
}

// loadClaudePlugins discovers the Claude Code plugins, replaces the plugin
// catalogue, points the skill search chain at the enabled plugins' skills,
// records their hook layers on out, and converts the enabled ones. A plugin
// agent named like an agent already resolved (an agents.json entry, a default)
// is skipped: the omnis agent wins. A resolution failure of one plugin agent is
// logged and skips that agent — a broken plugin must not take the config down.
func loadClaudePlugins(out *RuntimeSettings, cfg runtimeConfigFile, modelsCfg modelsConfigFile) pluginResolution {
	res := pluginResolution{owner: map[string]string{}, typ: map[string]string{}, squadPlugin: map[string]string{}}

	plugins, warnings := claudeplugins.Discover(paths.ClaudePluginsDir())
	for _, w := range warnings {
		log.Print(w)
	}
	disabled := map[string]bool{}
	for _, n := range cfg.DisabledPlugins {
		disabled[strings.ToLower(strings.TrimSpace(n))] = true
	}
	modelMap := map[string]string{}
	for k, v := range defaultClaudeModelMap {
		modelMap[k] = v
	}
	for k, v := range modelsCfg.ClaudeModelMap {
		modelMap[strings.ToLower(strings.TrimSpace(k))] = strings.ToLower(strings.TrimSpace(v))
	}
	mcpByPlugin := pluginMCPServers(cfg)
	discovered := map[string]bool{}
	for _, p := range plugins {
		discovered[strings.ToLower(p.Name)] = true
	}
	for plugin := range cfg.PluginMCPServers {
		if k := strings.ToLower(strings.TrimSpace(plugin)); !discovered[k] {
			log.Printf("claude plugins: plugin_mcp_servers names plugin %q, which was not discovered; ignored", k)
		}
	}
	cat := newPluginCatalog(plugins, func(n string) bool { return !disabled[n] }, modelMap, out.Models, mcpByPlugin)

	taken := map[string]bool{}
	for _, a := range out.Agents {
		taken[a.Name] = true
	}
	registryDirs := paths.AgentsRegistrySearchDirs()
	var skillDirs []string
	for i := range cat.plugins {
		cp := &cat.plugins[i]
		// Decide the collisions first: an agent omnis already defines is not a
		// plugin agent at all, so it leaves the catalogue too.
		kept := cp.agents[:0:0]
		for _, pa := range cp.agents {
			if taken[pa.Entry.Name] {
				log.Printf("claude plugin %q: agent %q is already defined in omnis; the plugin's agent is skipped", cp.plugin.Name, pa.Entry.Name)
				delete(cat.byAgent, pa.Entry.Name)
				continue
			}
			kept = append(kept, pa)
		}
		cp.agents = kept
		if !cp.enabled {
			continue
		}
		if cp.plugin.SkillsDir != "" {
			skillDirs = append(skillDirs, cp.plugin.SkillsDir)
		}
		if cp.plugin.HooksPath != "" {
			out.PluginHookLayers = append(out.PluginHookLayers, hooks.PluginLayer{Name: cp.plugin.Name, Root: cp.plugin.Dir, Path: cp.plugin.HooksPath})
		}
		merged := map[string]AgentEntry{}
		for _, pa := range cp.agents {
			name := pa.Entry.Name
			e, err := loadPluginAgentEntry(pa.Entry, registryDirs)
			if err != nil {
				log.Printf("claude plugin %q: agent %q skipped: %v", cp.plugin.Name, name, err)
				continue
			}
			taken[name] = true
			merged[name] = e
			res.agents = append(res.agents, e)
			res.owner[name], res.typ[name] = cp.plugin.Name, pa.Type
		}
		if sq := cp.squad; sq != nil {
			cp.squad = pluginSquadFromMerged(cp.plugin.Name, sq, merged)
			if cp.squad != nil {
				res.squads = append(res.squads, *cp.squad)
				res.squadPlugin[strings.ToLower(cp.squad.Name)] = cp.plugin.Name
			}
		}
	}
	res.catalog, res.skillDirs = cat, skillDirs
	return res
}

// pluginMCPServers is agents.json plugin_mcp_servers keyed by lower-cased
// plugin name, each list holding only the servers the MCP config declares (by
// their configured name, once each). An unknown server is dropped with a log
// line, never a failed config. No mapping reads nothing.
func pluginMCPServers(cfg runtimeConfigFile) map[string][]string {
	if len(cfg.PluginMCPServers) == 0 {
		return nil
	}
	var mc *mcpcfg.Config
	var err error
	if p := strings.TrimSpace(cfg.MCPConfigPath); p != "" {
		mc, err = mcpcfg.Load(p)
	} else {
		mc, err = mcpcfg.LoadMerged()
	}
	known := map[string]string{} // lower-cased → configured name
	if err != nil {
		log.Printf("claude plugins: plugin_mcp_servers ignored, the MCP config could not be read: %v", err)
	} else {
		for name := range mc.Servers {
			known[strings.ToLower(name)] = name
		}
	}
	out := map[string][]string{}
	for plugin, servers := range cfg.PluginMCPServers {
		plugin = strings.ToLower(strings.TrimSpace(plugin))
		seen := map[string]bool{}
		for _, s := range servers {
			s = strings.TrimSpace(s)
			name, ok := known[strings.ToLower(s)]
			if !ok {
				log.Printf("claude plugin %q: plugin_mcp_servers names %q, which is not an MCP server of mcp_config.json; dropped", plugin, s)
				continue
			}
			if !seen[name] {
				seen[name] = true
				out[plugin] = append(out[plugin], name)
			}
		}
	}
	return out
}

// pluginSquadFromMerged builds the plugin's squad from the MERGED agent entries
// (user overlays applied): a disabled member is dropped, and the squad itself is
// dropped — with a log line — when its leader is missing, disabled or no longer
// marked leader: true, since resolving such a squad would fail the whole config.
func pluginSquadFromMerged(plugin string, sq *SquadEntry, merged map[string]AgentEntry) *SquadEntry {
	on := func(e AgentEntry) bool { return e.Enabled == nil || *e.Enabled }
	lead, ok := merged[sq.Leader]
	switch {
	case !ok:
		log.Printf("claude plugin %q: its leader %q was skipped, so the squad %q is not offered", plugin, sq.Leader, sq.Name)
		return nil
	case !on(lead):
		log.Printf("claude plugin %q: its leader %q is disabled, so the squad %q is not offered", plugin, sq.Leader, sq.Name)
		return nil
	case lead.Leader == nil || !*lead.Leader:
		log.Printf("claude plugin %q: %q is no longer marked leader: true, so the squad %q is not offered", plugin, sq.Leader, sq.Name)
		return nil
	}
	c := *sq
	c.Members = nil
	for _, m := range sq.Members {
		if e, ok := merged[m]; ok && on(e) {
			c.Members = append(c.Members, m)
		}
	}
	return &c
}

// mergePluginSquads adds the plugin squads to the authored ones. A plugin squad
// whose name an authored squad already has fills that squad's empty
// leader/members/description and leaves everything it sets alone; any other is
// appended. The authored slice is not modified.
func mergePluginSquads(authored, plugin []SquadEntry) []SquadEntry {
	if len(plugin) == 0 {
		return authored
	}
	out := append([]SquadEntry(nil), authored...)
	for _, ps := range plugin {
		merged := false
		for i := range out {
			if strings.ToLower(strings.TrimSpace(out[i].Name)) != strings.ToLower(ps.Name) {
				continue
			}
			if strings.TrimSpace(out[i].Leader) == "" {
				out[i].Leader = ps.Leader
			}
			if len(out[i].Members) == 0 {
				out[i].Members = ps.Members
			}
			if strings.TrimSpace(out[i].Description) == "" {
				out[i].Description = ps.Description
			}
			log.Printf("claude plugins: plugin squad %q folded into the authored squad %q (it only fills that squad's empty leader/members/description)", ps.Name, out[i].Name)
			merged = true
			break
		}
		if !merged {
			out = append(out, ps)
		}
	}
	return out
}

// applyInstructionFrontmatter overlays frontmatter values onto an AgentEntry.
// The model field is intentionally treated as a recommendation only — the
// frontmatter never silently rewires which provider/model the runtime targets.
// The Web UI surfaces unresolved recommendations via a separate channel.
func applyInstructionFrontmatter(e *AgentEntry, fm InstructionFrontmatter) {
	if fm.Name != "" {
		e.Name = fm.Name
	}
	if fm.Description != "" {
		e.Description = fm.Description
	}
	if len(fm.Tools) > 0 {
		e.Tools = fm.Tools
	}
	if len(fm.Skills) > 0 {
		e.Skills = fm.Skills
	}
	if len(fm.MCPServers) > 0 {
		e.MCPServers = fm.MCPServers
	}
}

// ResolveRuntimeSettings loads and merges runtime settings using precedence:
// defaults -> JSON -> ENV -> Options.
func ResolveRuntimeSettings(opts Options) (RuntimeSettings, error) {
	out := RuntimeSettings{
		ConfigPath:            paths.FindConfig("agents.json"),
		ModelsConfigPath:      paths.FindConfig("models.json"),
		AppName:               "omnis",
		BashTimeoutSeconds:    120,
		MCPConfigPath:         paths.FindConfig("mcp_config.json"),
		PermissionsConfigPath: paths.FindConfig("permissions.json"),
		HooksConfigPath:       paths.FindConfig("hooks.json"),
		A2AConfigPath:         paths.FindConfig("a2a_config.json"),
		Providers:             map[string]RuntimeProviderConfig{},
		Models:                map[string]RuntimeModelConfig{},
		Agents:                defaultAgents(),
		MCPDeferredBudget:     defaultMCPDeferredBudget,
		TurnBudget: budget.Limits{
			MaxToolCalls: budget.DefaultMaxToolCalls,
			MaxTokens:    budget.DefaultMaxTokens,
		},
		// Off by default: on a bench built to favour them (four recurring
		// environment traps, 750 sessions, omnis-benches
		// reports/agent-lessons-gain-2026-11-20.md) lessons changed nothing on
		// the production models and gave no significant gain on the cheap one.
		LessonsEnabled: false,
	}

	explicitConfig := strings.TrimSpace(opts.ConfigPath) != ""
	if explicitConfig {
		out.ConfigPath = strings.TrimSpace(opts.ConfigPath)
	}

	cfg, err := loadRuntimeConfig(out.ConfigPath, explicitConfig)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !opts.ConfigPathStrict {
			cfg = runtimeConfigFile{}
		} else {
			return RuntimeSettings{}, err
		}
	}

	// Hard break on the legacy in-line models block. Direct the user to
	// the new models.json file rather than silently honouring stale config.
	if len(cfg.LegacyModels) > 0 && string(cfg.LegacyModels) != "null" {
		return RuntimeSettings{}, fmt.Errorf("runtime config %q: \"models\" must be defined in models.json (move the block to %s and remove it from agents.json)", out.ConfigPath, out.ModelsConfigPath)
	}

	// Load models.json (providers + models). Missing file is always fine:
	// the catalogue is auto-discovered, and agents without a resolvable
	// model_ref simply fall back to inline or leader-inherited fields.
	modelsCfg := modelsConfigFile{}
	if loaded, mErr := loadModelsConfig(out.ModelsConfigPath); mErr == nil {
		modelsCfg = loaded
	} else if !errors.Is(mErr, os.ErrNotExist) {
		return RuntimeSettings{}, mErr
	}
	out.Providers = normalizeProviderCatalog(modelsCfg.Providers)
	out.Models, err = normalizeModelCatalog(modelsCfg.Models, out.Providers)
	if err != nil {
		return RuntimeSettings{}, err
	}
	if strings.TrimSpace(modelsCfg.EmbedModelRef) != "" {
		out.EmbedModelRef = strings.ToLower(strings.TrimSpace(modelsCfg.EmbedModelRef))
	}
	if strings.TrimSpace(modelsCfg.EvalModelRef) != "" {
		out.EvalModelRef = strings.ToLower(strings.TrimSpace(modelsCfg.EvalModelRef))
	}
	if strings.TrimSpace(modelsCfg.StopJudgeModelRef) != "" {
		out.StopJudgeModelRef = strings.ToLower(strings.TrimSpace(modelsCfg.StopJudgeModelRef))
	}
	// Single-model override ("run the whole fleet on one model"). The ref is kept
	// even while disabled, so the toggle flips cleanly between the single model
	// and the per-agent config; applyModelOverride (below) is what enforces it.
	out.OverrideModelRef = strings.ToLower(strings.TrimSpace(modelsCfg.OverrideModelRef))
	out.OverrideModelEnabled = modelsCfg.OverrideModelEnabled

	// File
	if strings.TrimSpace(cfg.AppName) != "" {
		out.AppName = strings.TrimSpace(cfg.AppName)
	}
	if cfg.BashTimeoutSeconds > 0 {
		out.BashTimeoutSeconds = cfg.BashTimeoutSeconds
	}
	// Per-turn spend ceiling. Each axis is set independently so a config can
	// cap tokens but not tool calls (or vice-versa) by pinning the other to 0.
	if l := cfg.Lessons; l != nil && l.Enabled != nil {
		out.LessonsEnabled = *l.Enabled
	}
	if cfg.MCPDeferredBudget != nil {
		out.MCPDeferredBudget = max(*cfg.MCPDeferredBudget, 0)
	}
	if tb := cfg.TurnBudget; tb != nil {
		if tb.MaxToolCalls != nil {
			out.TurnBudget.MaxToolCalls = *tb.MaxToolCalls
		}
		if tb.MaxSeconds != nil && *tb.MaxSeconds > 0 {
			out.TurnBudget.MaxDuration = time.Duration(*tb.MaxSeconds) * time.Second
		}
		if tb.MaxTokens != nil {
			out.TurnBudget.MaxTokens = *tb.MaxTokens
		}
	}
	if strings.TrimSpace(cfg.MCPConfigPath) != "" {
		out.MCPConfigPath = strings.TrimSpace(cfg.MCPConfigPath)
	}
	if strings.TrimSpace(cfg.PermissionsConfigPath) != "" {
		out.PermissionsConfigPath = strings.TrimSpace(cfg.PermissionsConfigPath)
	}
	if strings.TrimSpace(cfg.HooksConfigPath) != "" {
		out.HooksConfigPath = strings.TrimSpace(cfg.HooksConfigPath)
	}
	if strings.TrimSpace(cfg.SerpAPIKey) != "" {
		out.SerpAPIKey = resolveAPIKeyReference(strings.TrimSpace(cfg.SerpAPIKey), "serpapi_key")
	}
	if strings.TrimSpace(cfg.SerperKey) != "" {
		out.SerperKey = resolveAPIKeyReference(strings.TrimSpace(cfg.SerperKey), "serper_key")
	}
	if strings.TrimSpace(cfg.EmbedModelRef) != "" {
		out.EmbedModelRef = strings.ToLower(strings.TrimSpace(cfg.EmbedModelRef))
	}
	if strings.TrimSpace(cfg.EvalModelRef) != "" {
		out.EvalModelRef = strings.ToLower(strings.TrimSpace(cfg.EvalModelRef))
	}
	if strings.TrimSpace(cfg.StopJudgeModelRef) != "" {
		out.StopJudgeModelRef = strings.ToLower(strings.TrimSpace(cfg.StopJudgeModelRef))
	}
	logRemovedAgents(dropRemovedAgents(&cfg))
	if len(cfg.Agents) > 0 {
		agentsRegistryDirs := paths.AgentsRegistrySearchDirs()
		entries := make([]AgentEntry, 0, len(cfg.Agents))
		for _, name := range cfg.Agents {
			e, err := loadAgentFromRegistry(strings.ToLower(strings.TrimSpace(name)), agentsRegistryDirs)
			if err != nil {
				return RuntimeSettings{}, err
			}
			entries = append(entries, e)
		}
		out.Agents, err = resolveAgentEntries(entries, out.Models)
		if err != nil {
			return RuntimeSettings{}, err
		}
	}

	// Claude Code plugins: their agents join whatever the agents list resolved
	// to, and their squads join cfg.Squads before squads are resolved.
	plugins := loadClaudePlugins(&out, cfg, modelsCfg)
	if len(plugins.agents) > 0 {
		pluginResolved, err := resolveAgentEntries(plugins.agents, out.Models)
		if err != nil {
			return RuntimeSettings{}, err
		}
		for i := range pluginResolved {
			pluginResolved[i].Plugin = plugins.owner[pluginResolved[i].Name]
			pluginResolved[i].PluginType = plugins.typ[pluginResolved[i].Name]
		}
		out.Agents = append(out.Agents, pluginResolved...)
	}
	cfg.Squads = mergePluginSquads(cfg.Squads, plugins.squads)

	// ENV
	// Per-turn spend ceiling. `>= 0` (not `> 0`) so an explicit 0 is honoured as
	// "no ceiling on this axis" — setting both to 0 restores unbounded turns.
	if on, ok := lessonsEnvSwitch(); ok {
		out.LessonsEnabled = on
	}
	if raw := strings.TrimSpace(os.Getenv("OMNIS_MCP_DEFERRED_BUDGET")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil {
			out.MCPDeferredBudget = max(v, 0)
		} else {
			log.Printf("agent: ignoring OMNIS_MCP_DEFERRED_BUDGET=%q: not an integer", raw)
		}
	}
	if v, err := strconv.Atoi(strings.TrimSpace(os.Getenv("OMNIS_TURN_MAX_TOOL_CALLS"))); err == nil && v >= 0 {
		out.TurnBudget.MaxToolCalls = v
	}
	if v, err := strconv.Atoi(strings.TrimSpace(os.Getenv("OMNIS_TURN_MAX_SECONDS"))); err == nil && v >= 0 {
		out.TurnBudget.MaxDuration = time.Duration(v) * time.Second
	}
	if v, err := strconv.ParseInt(strings.TrimSpace(os.Getenv("OMNIS_TURN_MAX_TOKENS")), 10, 64); err == nil && v >= 0 {
		out.TurnBudget.MaxTokens = v
	}
	if raw := strings.TrimSpace(os.Getenv("OMNIS_EMBED_MODEL_REF")); raw != "" {
		out.EmbedModelRef = strings.ToLower(raw)
	}
	if raw := strings.TrimSpace(os.Getenv("OMNIS_GOAL_MODEL_REF")); raw != "" {
		out.EvalModelRef = strings.ToLower(raw)
	}
	if raw := strings.TrimSpace(os.Getenv("OMNIS_STOP_JUDGE_MODEL_REF")); raw != "" {
		out.StopJudgeModelRef = strings.ToLower(raw)
	}
	// OMNIS_OVERRIDE_MODEL_REF sets the single-model-override ref and, when
	// non-empty, enables the override; OMNIS_OVERRIDE_MODEL_ENABLED then has the
	// final say on the flag (so the env can force it on/off independently).
	if raw := strings.TrimSpace(os.Getenv("OMNIS_OVERRIDE_MODEL_REF")); raw != "" {
		out.OverrideModelRef = strings.ToLower(raw)
		out.OverrideModelEnabled = true
	}
	if v, ok := parseBoolEnv("OMNIS_OVERRIDE_MODEL_ENABLED"); ok {
		out.OverrideModelEnabled = v
	}

	// Options (highest precedence)
	if strings.TrimSpace(opts.AppName) != "" {
		out.AppName = strings.TrimSpace(opts.AppName)
	}
	if strings.TrimSpace(opts.MCPSConfigPath) != "" {
		out.MCPConfigPath = strings.TrimSpace(opts.MCPSConfigPath)
	}
	if strings.TrimSpace(opts.PermissionsConfigPath) != "" {
		out.PermissionsConfigPath = strings.TrimSpace(opts.PermissionsConfigPath)
	}

	out.Agents = mapAgentEntries(out.Agents, normalizedAgentConfig)
	// Single-model override: when enabled in models.json, force every agent onto
	// one model. Applied before inheritance so it also short-circuits the
	// leader-model inheritance step (and its "no model" error) — a clean global
	// escape hatch. A no-op when disabled / unset / unresolvable.
	applyModelOverride(&out)
	out.Agents, err = withInheritedModels(out.Agents)
	if err != nil {
		return RuntimeSettings{}, err
	}
	for i := range out.Agents {
		out.Agents[i].PromptProfile = resolvedProfile(out.Agents[i].PromptProfile)
	}
	out.ConfigWarnings = append(out.ConfigWarnings, profileWarnings(modelsCfg.Models)...)
	out.ConfigWarnings = append(out.ConfigWarnings, mcpPermissionWarnings(cfg)...)
	if ref := out.StopJudgeModelRef; ref != "" {
		if _, ok := out.Models[ref]; !ok {
			out.ConfigWarnings = append(out.ConfigWarnings, fmt.Sprintf("stop_judge_model_ref %q is not in the model catalogue; the stop judge uses the evaluator model", ref))
		}
	}

	// Nested delegation (`subagents`) is validated against the final agent
	// catalogue: an unknown/disabled target or a cycle can never be built, so it
	// must fail here — loudly, on reload — rather than mid-turn.
	if err := validateSubAgentGraph(out.Agents); err != nil {
		return RuntimeSettings{}, err
	}

	// Squads compose existing agents. Validated against the resolved agent
	// catalogue (post-inheritance) so leader/member references must be
	// enabled, real agents. When the JSON has no squads, synthesize a
	// `default` squad from the enabled agents so callers always have one.
	var squadWarnings []string
	out.Squads, squadWarnings = resolveSquadEntries(cfg.Squads, out.Agents)
	for _, w := range squadWarnings {
		log.Printf("config: %s", w)
	}
	out.ConfigWarnings = append(out.ConfigWarnings, squadWarnings...)
	applyPromptOverrides(&out)
	for i := range out.Squads {
		out.Squads[i].Plugin = plugins.squadPlugin[out.Squads[i].Name]
	}
	out.Squads, err = ensureDefaultSquad(out.Squads, out.Agents)
	if err != nil {
		return RuntimeSettings{}, err
	}

	// Resolve the router squad name (config → OMNIS_ROUTER_SQUAD env; absent
	// defaults to "omnis", "none" disables). The router agent + leaderless
	// squad are injected by ensureRouterSquad in the build path, not here, so
	// config-only tests see an unmodified squad list.
	out.RouterSquad = resolveRouterSquadName(cfg.RouterSquad)
	out.StartSquad = resolveStartSquadName(cfg.StartSquad, out.Squads, out.RouterSquad)

	// Fold each agent's own `max_tool_calls` into the turn budget, so the per-turn
	// gate enforces both the shared spend ceiling and the per-agent design limits
	// from one place. Derived from the resolved agents (after every override), so
	// a hot-reload picks up a changed cap. No caps ⇒ the map stays nil and
	// Limits.Unlimited() is unaffected.
	for _, a := range out.Agents {
		if a.MaxToolCalls > 0 {
			if out.TurnBudget.PerAgent == nil {
				out.TurnBudget.PerAgent = map[string]int{}
			}
			out.TurnBudget.PerAgent[a.Name] = a.MaxToolCalls
		}
	}

	out.ConfigPath = filepath.Clean(out.ConfigPath)
	out.ModelsConfigPath = filepath.Clean(out.ModelsConfigPath)
	publishClaudePlugins(plugins.catalog, plugins.skillDirs)
	return out, nil
}

// applyModelOverride forces every agent onto a single model when the models.json
// "single model for all agents" override is enabled. It overwrites each agent's
// resolved model connection + pricing fields with the chosen catalogue model, so
// the whole fleet runs on one model regardless of each agent's own model_ref.
// Disabled, an empty/unresolvable ref, or a ref that points at an embedding model
// is a no-op — the per-agent multi-model config stands. The internal embedder and
// the /goal evaluator models are deliberately untouched (a chat model can't embed,
// and the evaluator is an internal, non-agent role). It runs before
// withInheritedModels, so it also settles agents that carry no model_ref of their
// own (they'd otherwise inherit the leader's).
func applyModelOverride(rs *RuntimeSettings) {
	if rs == nil || !rs.OverrideModelEnabled {
		return
	}
	ref := strings.ToLower(strings.TrimSpace(rs.OverrideModelRef))
	if ref == "" {
		return
	}
	m, ok := rs.Models[ref]
	if !ok || m.Embedding {
		return
	}
	for i := range rs.Agents {
		rs.Agents[i].ModelRef = ref
		rs.Agents[i].Provider = m.Provider
		rs.Agents[i].Model = m.Model
		rs.Agents[i].BaseURL = m.BaseURL
		rs.Agents[i].APIKey = m.APIKey
		rs.Agents[i].ContextLength = m.ContextLength
		rs.Agents[i].InputTokenPricePerMillion = m.InputTokenPricePerMillion
		rs.Agents[i].OutputTokenPricePerMillion = m.OutputTokenPricePerMillion
		rs.Agents[i].CachedInputTokenPricePerMillion = m.CachedInputTokenPricePerMillion
		rs.Agents[i].CacheCreationTokenPricePerMillion = m.CacheCreationTokenPricePerMillion
		rs.Agents[i].DisableStreaming = m.DisableStreaming
		rs.Agents[i].PromptCache = m.PromptCache
		rs.Agents[i].MaxOutputTokens = m.MaxOutputTokens
		rs.Agents[i].AutoCompactWindow = m.AutoCompactWindow
		rs.Agents[i].Vision = m.Vision
		rs.Agents[i].PromptProfile = m.PromptProfile
	}
}

// envVarNameRE matches strings shaped like an environment variable name:
// upper-case letters, digits, and underscores, starting with a letter. Real
// API keys and base URLs are essentially never shaped like this — they are
// mixed-case and/or contain characters outside this set (e.g. "sk-...",
// "https://...", base64/hex tokens) — so it safely distinguishes "the user
// wrote an env-var reference" from "the user pasted a literal value".
var envVarNameRE = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)

// looksLikeEnvVarName reports whether v is shaped like an environment
// variable name rather than a literal secret/URL. See envVarNameRE.
func looksLikeEnvVarName(v string) bool {
	return envVarNameRE.MatchString(v)
}

// resolveAPIKeyReference interprets v as either a literal API key or the
// name of an environment variable holding the real key — the documented
// contract in CLAUDE.md's "Configuration precedence" section. If an env var
// named v exists and is non-empty, its value is returned.
//
// GOTCHA (do not revert): when v is shaped like an env-var reference (see
// looksLikeEnvVarName) but that variable is unset or empty, the reference
// did NOT resolve — that means "not configured", not "here is a credential
// that happens to look like an env var name". This function used to fall
// back to returning v itself in that case, handing every caller a
// non-empty, garbage "key" indistinguishable from a real one. That silently
// broke production: agents.json had "serper_key": "SERPER_KEY" (the
// documented, correct way to reference an env var) but SERPER_KEY was never
// exported into the server process, so this function returned the literal
// 10-byte string "SERPER_KEY". fstools.NewSerperTools only skips
// registration on an EMPTY key, so it registered a WebSearch tool that then
// won the Serper > SerpAPI > DDG provider precedence over the working
// DuckDuckGo fallback — and every web search failed authentication, with
// nothing logged anywhere. An unresolved name-shaped reference therefore
// returns "" (and logs a warning naming the field and the variable) so every
// caller's existing "empty ⇒ not configured / fall back" path does the
// right thing, exactly like resolveBaseURLReference below already did for
// the same class of mistake.
//
// A literal key that is not name-shaped (virtually every real key: mixed
// case, dashes, digits — e.g. "sk-...") is returned unchanged, exactly as
// before this fix. label identifies the config field for the warning
// message (e.g. "serper_key", `provider "openai-prod" api_key`) — it has no
// effect on resolution.
func resolveAPIKeyReference(v, label string) string {
	if v == "" {
		return ""
	}
	if resolved := os.Getenv(v); resolved != "" {
		return resolved
	}
	if looksLikeEnvVarName(v) {
		log.Printf("config: %s references environment variable %q, which is not set — treating as unconfigured", label, v)
		return ""
	}
	return v
}

// resolveBaseURLReference interprets v as either a literal base URL or the
// name of an environment variable holding the real URL, mirroring
// resolveAPIKeyReference. label identifies the config field for the warning
// message; it has no effect on resolution.
func resolveBaseURLReference(v, label string) string {
	if v == "" {
		return ""
	}
	// If the value looks like a URL already, use it directly.
	// Env var names never contain "://" so this safely distinguishes literals
	// from references — avoiding the trap of returning the raw name as a URL
	// when the env var is unset (which would produce "OPENAI_BASE_URL/chat/completions").
	if strings.Contains(v, "://") {
		return v
	}
	if resolved := os.Getenv(v); resolved != "" {
		return resolved
	}
	log.Printf("config: %s references environment variable %q, which is not set — treating as unconfigured", label, v)
	return ""
}

func parseBoolEnv(name string) (bool, bool) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return false, false
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return false, false
	}
	return v, true
}

// loadRuntimeConfig loads agents.json. When explicit is true the single named
// file is read verbatim (the OMNIS_CONFIG_PATH bypass); otherwise every layer of
// the search chain is deep-merged (configedit.MergedBytes) so a per-user overlay
// evolves with package updates instead of shadowing them. A missing file (no
// layer has it, or the explicit path is absent) returns os.ErrNotExist so the
// caller's "missing is fine unless strict" branch still applies.
func loadRuntimeConfig(path string, explicit bool) (runtimeConfigFile, error) {
	var b []byte
	if explicit {
		var err error
		b, err = os.ReadFile(path)
		if err != nil {
			return runtimeConfigFile{}, fmt.Errorf("runtime config %q: %w", path, err)
		}
	} else {
		merged, err := configedit.MergedBytes("agents.json")
		if err != nil {
			return runtimeConfigFile{}, fmt.Errorf("runtime config %q: %w", path, err)
		}
		if merged == nil {
			return runtimeConfigFile{}, fmt.Errorf("runtime config %q: %w", path, os.ErrNotExist)
		}
		b = merged
	}
	var cfg runtimeConfigFile
	if err := json.Unmarshal(b, &cfg); err != nil {
		return runtimeConfigFile{}, fmt.Errorf("runtime config %q: decode json: %w", path, err)
	}
	return cfg, nil
}

// loadModelsConfig deep-merges models.json across every layer of the search
// chain. A missing file (no layer has it) returns os.ErrNotExist so the caller's
// graceful "missing is fine" branch applies.
func loadModelsConfig(path string) (modelsConfigFile, error) {
	merged, err := configedit.MergedBytes("models.json")
	if err != nil {
		return modelsConfigFile{}, fmt.Errorf("models config %q: %w", path, err)
	}
	if merged == nil {
		return modelsConfigFile{}, fmt.Errorf("models config %q: %w", path, os.ErrNotExist)
	}
	var cfg modelsConfigFile
	if err := json.Unmarshal(merged, &cfg); err != nil {
		return modelsConfigFile{}, fmt.Errorf("models config %q: decode json: %w", path, err)
	}
	return cfg, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// defaultMCPDeferredBudget is the default token budget for eagerly declared
// MCP tool declarations; beyond it tools are loaded on demand.
const defaultMCPDeferredBudget = 10000

// defaultPromptProfile is the profile of a model that declares none.
const defaultPromptProfile = "guided"

var profileNameRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// validProfileName reports whether s may name a prompt profile.
func validProfileName(s string) bool { return profileNameRE.MatchString(s) }

// resolvedProfile maps an absent or invalid profile name to "guided".
func resolvedProfile(s string) string {
	s = strings.TrimSpace(s)
	if validProfileName(s) {
		return s
	}
	return defaultPromptProfile
}

// profileWarnings reports models naming an invalid prompt_profile (they run
// as "guided"), sorted by model name.
func profileWarnings(models map[string]ModelEntry) []string {
	var warns []string
	for name, m := range models {
		p := strings.TrimSpace(m.PromptProfile)
		if p != "" && !validProfileName(p) {
			warns = append(warns, fmt.Sprintf("model %q: prompt_profile %q is not a valid name (a-z, 0-9, _ and -, up to 32 characters); using %q", strings.ToLower(strings.TrimSpace(name)), p, defaultPromptProfile))
		}
	}
	sort.Strings(warns)
	return warns
}

// mcpPermissionWarnings reports MCP servers whose `permissions` value is not
// one of "", allow, read_only, ask (such a server is treated as "ask"). An
// unreadable MCP config gives no warning here: other paths report it.
func mcpPermissionWarnings(cfg runtimeConfigFile) []string {
	var mc *mcpcfg.Config
	var err error
	if p := strings.TrimSpace(cfg.MCPConfigPath); p != "" {
		mc, err = mcpcfg.Load(p)
	} else {
		mc, err = mcpcfg.LoadMerged()
	}
	if err != nil || mc == nil {
		return nil
	}
	names := make([]string, 0, len(mc.Servers))
	for n := range mc.Servers {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []string
	for _, n := range names {
		if e := mc.Servers[n].Environment; e != nil && e.Of != "" {
			continue // inherited from the connector's parent: warned there
		}
		if _, ok := mcpcfg.NormalizePermissions(mc.Servers[n].Permissions); !ok {
			out = append(out, fmt.Sprintf("mcp server %q: unknown permissions %q; treated as \"ask\"", n, mc.Servers[n].Permissions))
		}
	}
	return out
}
