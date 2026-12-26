// Package agent provides a ready-to-use omnis agent that can be
// imported and used by other Go projects.
//
// Usage:
//
//	result, err := agent.NewAgent(ctx, agent.Options{})
//	runner, err := runner.New(result.RunnerConfig)
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/plugin"
	"google.golang.org/adk/v2/runner"
	"google.golang.org/adk/v2/tool"
	"gopkg.in/yaml.v3"

	"github.com/blouargant/omnis/core/events"
	"github.com/blouargant/omnis/core/llm"
	fstools "github.com/blouargant/omnis/core/tools"
	"github.com/blouargant/omnis/internal/a2a"
	"github.com/blouargant/omnis/internal/askuser"
	"github.com/blouargant/omnis/internal/astgrep"
	"github.com/blouargant/omnis/internal/attest"
	"github.com/blouargant/omnis/internal/claudeformat"
	"github.com/blouargant/omnis/internal/codeindex"
	"github.com/blouargant/omnis/internal/configedit"
	"github.com/blouargant/omnis/internal/docindex"
	mcpcfg "github.com/blouargant/omnis/internal/mcp"
	"github.com/blouargant/omnis/internal/paths"
	"github.com/blouargant/omnis/internal/regindex"
	"github.com/blouargant/omnis/internal/registries"
	"github.com/blouargant/omnis/internal/sessindex"
	"github.com/blouargant/omnis/internal/settings"
	"github.com/blouargant/omnis/internal/skills"
	"github.com/blouargant/omnis/internal/testrun"
	"github.com/blouargant/omnis/internal/usercommands"
)

// AgentResult holds the fully configured agent and its supporting components.
type AgentResult struct {
	// Agent is the lead coordinator agent ready to use.
	Agent adkagent.Agent
	// SubAgents are all mounted sub-agents keyed by name.
	SubAgents map[string]adkagent.Agent
	// AgentLoader is the ADK agent loader for the launcher.
	AgentLoader adkagent.Loader
	// RunnerConfig is the ADK runner configuration for this agent.
	RunnerConfig runner.Config
	// Plugins are the plugins wired to this agent.
	Plugins []*plugin.Plugin
	// EventBus is the event bus for this agent.
	EventBus *events.Bus
	// LeaderInputTokenPricePerMillion is the effective leader input token price.
	LeaderInputTokenPricePerMillion float64
	// LeaderOutputTokenPricePerMillion is the effective leader output token price.
	LeaderOutputTokenPricePerMillion float64
	// LeaderCachedInputTokenPricePerMillion is the effective leader cached
	// input token price (Anthropic cache_read / OpenAI prompt cache).
	LeaderCachedInputTokenPricePerMillion float64
	// LeaderCacheCreationTokenPricePerMillion is the effective leader cache
	// creation input token price (Anthropic cache_creation).
	LeaderCacheCreationTokenPricePerMillion float64
	// LeaderAllowFileAttachments controls whether the server embeds user-attached
	// files inline in LLM messages (true) or injects file paths as text (false).
	LeaderAllowFileAttachments bool
	// AskUserRegistry is the shared ask_user question/answer registry.
	// Surfaces (web server, TUI, console) use it to receive questions and
	// deliver answers. Call AskUserRegistry.SetNotify / SetCancel to attach
	// a surface after agent construction.
	AskUserRegistry *askuser.Registry
	// RegisterSession registers a session's leader mailbox in the cross-session
	// registry under displayName. Call this when a new session is created so
	// other sessions can address it by name.
	// userID and sessionID must match those used by the ADK runner for this session.
	RegisterSession func(userID, sessionID, displayName string) error
	// RenameSession updates the cross-session registry when a session is renamed,
	// moving the mailbox address from oldName to newName.
	RenameSession func(oldName, newName string) error
	// UnregisterSession removes a session from the cross-session registry.
	// Call this when a session is deleted so it no longer appears in teammate_list.
	UnregisterSession func(displayName string) error
	// ListSessionRegistry returns a snapshot of the cross-session registry
	// as a display-name → mailbox-address map. Used by the server's GC to
	// detect entries whose underlying session no longer exists.
	ListSessionRegistry func() map[string]string
	// WatchMailbox starts a background goroutine that polls the leader mailbox
	// for (userID, sessionID). onMessage is called with (friendlyFromName, body)
	// whenever a message arrives; the message is consumed by the goroutine and
	// must be handled by the caller (it will NOT appear via teammate_check).
	// The goroutine exits when ctx is cancelled.
	WatchMailbox func(ctx context.Context, userID, sessionID string, onMessage func(from, body string))
}

// Options allows customizing the agent creation.
type Options struct {
	// Repo is the repository root for worktree tools (default: current working directory).
	Repo string
	// MCPSConfigPath is the path to the MCP config file (default: resolved from .agents/mcp_config.json or $HOME/.omnis/mcp_config.json).
	MCPSConfigPath string
	// PermissionsConfigPath is the path to the permissions config (default: resolved from .agents/permissions.json or $HOME/.omnis/permissions.json).
	PermissionsConfigPath string
	// AppName is the application name for the runner (default: "omnis").
	AppName string
	// ConfigPath is the runtime JSON configuration path (default: resolved from .agents/agents.json or $HOME/.omnis/agents.json).
	ConfigPath string
	// ConfigPathStrict returns an error when ConfigPath does not exist.
	ConfigPathStrict bool
	// DebugLogging enables full event payload logging, including model requests.
	DebugLogging bool
	// BackgroundMailboxDelivery declares that the host drains the leader's
	// mailbox in the background (the server's pushManager polls it and injects
	// incoming messages as synthetic turns). When true, the leader's
	// teammate_check tool is omitted — model-driven polling would be redundant
	// with the background drainer and would race it for the single-consumer
	// inbox. Left false in CLI/TUI where no background drainer runs, so the
	// leader keeps teammate_check as its only delivery path.
	BackgroundMailboxDelivery bool
	// DeferModelErrors keeps agent build from aborting when a leader/sub-agent
	// model can't be constructed (typically a missing API key or base URL, e.g.
	// OPENAI_BASE_URL/OPENAI_API_KEY unset). When true, such an agent gets a
	// deferred LLM that surfaces the error at first use instead of at build
	// time, so the server boots and the web UI's provider-health banner reports
	// the unreachable provider. Set by the server; left false in CLI/TUI, which
	// fail fast (a one-shot run is useless without a working model).
	DeferModelErrors bool
	// SessionSpawning declares that the host can materialise the sessions
	// requested by the spawn_session leader tool (it drains SpawnDirectives after
	// each turn and creates + optionally auto-runs the new sessions). Only then is
	// the `spawn` tool group mounted on a coordinating leader. Set by the server;
	// left false in CLI/TUI (single-session surfaces with no session registry),
	// so the tool never mounts there and the feature is a no-op.
	SessionSpawning bool
	// EventSubscriptions declares that the host runs the MCP event watcher and
	// delivers its events as turns (Infrastructure.Events). Only then is the
	// `events` tool group (list_events, event_cursor, watch_event,
	// unwatch_event) mounted on an answering root that mounts an HTTP MCP
	// server. Set by the server; false in CLI/TUI.
	EventSubscriptions bool
}

func selectionFromAgentConfig(cfg RuntimeAgentConfig) llm.Selection {
	return llm.Selection{
		Provider:         cfg.Provider,
		Model:            cfg.Model,
		BaseURL:          cfg.BaseURL,
		APIKey:           cfg.APIKey,
		DisableStreaming: cfg.DisableStreaming,
		PromptCache:      cfg.PromptCache,
		MaxOutputTokens:  cfg.MaxOutputTokens,
		Vision:           cfg.Vision,
	}
}

// selectionFromModelConfig builds an LLM selection from a models.json catalogue
// entry (RuntimeModelConfig), as opposed to an agent definition. Used for
// internal one-off evaluator calls (the /goal judge) that reference a model by
// `eval_model_ref` rather than belonging to any agent.
func selectionFromModelConfig(cfg RuntimeModelConfig) llm.Selection {
	return llm.Selection{
		Provider:         cfg.Provider,
		Model:            cfg.Model,
		BaseURL:          cfg.BaseURL,
		APIKey:           cfg.APIKey,
		DisableStreaming: cfg.DisableStreaming,
		PromptCache:      cfg.PromptCache,
		MaxOutputTokens:  cfg.MaxOutputTokens,
		Vision:           cfg.Vision,
	}
}

func defaultAgentDescription(name string) string {
	switch name {
	case "leader":
		return "Generic coordinator agent. Specialise it by mounting domain-specific tools, skills, and MCP servers."
	case "investigator":
		return "Gathers evidence with read-only tools (file reads, log inspection, MCP queries) and reports findings."
	case "summariser":
		return "Condenses long content into a structured brief."
	default:
		return "Specialist helper agent."
	}
}

func defaultAgentInstruction(name string) string {
	if s := ReadAgentInstruction(name); s != "" {
		return s
	}
	return ReadAgentInstruction("default")
}

func defaultToolKeys(name string) []string {
	switch name {
	case "investigator":
		return []string{"fs", "mcp"}
	case "summariser":
		return []string{}
	default:
		return []string{}
	}
}

// sessionIndexFn resolves the process-wide past-session search index on demand.
// It is a thunk rather than a resolved *sessindex.Index because that index is
// deliberately opened late and dropped between bursts of searching (see
// Infrastructure.SessionIndex): resolving it eagerly at every squad build — and
// every hot-reload — would parse its metadata sidecar for nothing. Nil, or a
// thunk returning nil, means "no embedder": search_sessions then scans the
// conversation files directly.
type sessionIndexFn func() *sessindex.Index

// toolsForAgentConfig resolves an agent's tools from its declared `tools`
// groups. It is shared by sub-agents and by squad roots (both coordinating
// leaders and leaderless single-agent squads), so a root agent is limited to
// exactly the capability groups it declares.
func toolsForAgentConfig(ctx context.Context, cfg RuntimeAgentConfig, runtime RuntimeSettings, skillTS tool.Toolset, leaderMCPHandles []*mcpcfg.Handle, pool *mcpcfg.Pool, codeIdx *codeindex.Index, regIdx *regindex.Index, docIdx *docindex.Index, sessIdx sessionIndexFn, attestStore *attest.Store) ([]tool.Tool, []tool.Toolset, string, []*mcpcfg.Handle) {
	keys := cfg.Tools
	if keys == nil {
		keys = defaultToolKeys(cfg.Name)
	}

	// Build per-agent skills toolset from the agent's explicit skills list.
	// An empty/nil list means all installed skills in the registry are visible.
	// Always rebuilt per-agent so each agent sees exactly its declared skills,
	// plus the skills of the MCP servers it mounts (agentSkillOptions).
	// The collection toolset (appended after the loop) is built first: the
	// agent's own MCP mounts hide the tool names it provides, and its skill
	// toolset follows the session's collection servers.
	var collTS *collectionToolset
	if cfg.CollectionConnectors {
		collTS = newCollectionToolset(cfg.Name, leaderMCPHandles, cfg.ReadOnly)
		collTS.deferBudget = runtime.MCPDeferredBudget
	}
	resolvedSkillTS := skillTS // fallback if Toolset fails
	if ts, err := skills.ToolsetFor(ctx, cfg.Skills, agentSkillOptionsFor(cfg, keys, promptTextFor(runtime, "skills.rules", cfg.Name, skills.DefaultInstruction), collTS)); err == nil {
		resolvedSkillTS = ts
	}
	// Resolve the candidate MCP handle pool for this agent: by default the
	// leader's handles, unless the agent points at its own mcp_config.json.
	// `mcpHandles` (returned) tracks only handles we *acquired* for this
	// agent, so Instance.Close releases them exactly once.
	resolvedMCPHandles := leaderMCPHandles
	var mcpHandles []*mcpcfg.Handle
	if cfg.MCPConfigPath != "" && cfg.MCPConfigPath != runtime.MCPConfigPath && pool != nil {
		if mc, err := mcpcfg.Load(cfg.MCPConfigPath); err == nil {
			if _, hs, err := pool.AcquireAll(mc); err == nil {
				resolvedMCPHandles = hs
				mcpHandles = hs
			}
		}
	}

	// namedTools allows individual tool names (e.g. "Bash", "Read") to be
	// listed directly in agent.json alongside group keys. A key-backed WebSearch
	// provider overwrites the DDG version; Serper wins over SerpAPI when both are
	// configured (Serper is the recommended provider).
	namedTools := buildNamedToolMap(runtime.SerpAPIKey, runtime.SerperKey)

	// Resolve the "ddg"/"serpapi"/"serper" group keys to AT MOST ONE WebSearch
	// tool before the loop below, following the same Serper > SerpAPI > DDG
	// precedence as namedTools above — see resolveWebSearchTools for why this
	// can't be decided per-key inside the switch.
	webSearchTools := resolveWebSearchTools(keys, runtime.SerpAPIKey, runtime.SerperKey)

	agentTools := []tool.Tool{}
	agentTools = append(agentTools, webSearchTools...)
	toolsets := []tool.Toolset{}
	hasRegistries, hasSettings := false, false
	var mountedMCPNames, mayDeferMCP []string
	collAppended := false
	for _, key := range keys {
		switch key {
		case "fs":
			agentTools = append(agentTools, fstools.New()...)
		case "mcp":
			// Explicit opt-in: only the servers named in cfg.MCPServers
			// (matched case-insensitively against handle Name) are mounted.
			// A connector with environments mounts as one environment
			// toolset, resolved per session (agent/mcp_environments.go); a
			// read-only agent only gets servers the operator declared
			// read_only in mcp_config.json (see agent/read_only.go).
			mounted := mountConnectors(cfg.Name, resolvedMCPHandles, cfg.MCPServers, cfg.ReadOnly)
			for _, m := range mounted {
				mountedMCPNames = append(mountedMCPNames, m.Name)
			}
			// A collection tool replaces the agent's own tool of the same
			// name (agent/collection_mcp.go), deferred or not.
			mounted = filterMountsForCollection(mounted, collTS)
			// The collection toolset goes before the own MCP toolsets: ADK
			// lists toolsets in order, so its Tools refreshes the names the
			// filters read in the same model call.
			if collTS != nil && !collAppended {
				toolsets = append(toolsets, collTS)
				collAppended = true
			}
			toolsets = append(toolsets, mcpMountToolsets(mounted, runtime.MCPDeferredBudget)...)
			mayDeferMCP = mcpMountMayDeferNames(mounted, runtime.MCPDeferredBudget)
		case "Skill":
			if resolvedSkillTS != nil {
				runtime.reach.add("skills.rules", cfg.Name)
				toolsets = append(toolsets, resolvedSkillTS)
			}
		case "softskills":
			// Soft-skills were removed; the key survives in older agent.json
			// overlays and is ignored on purpose.
		case "calc":
			agentTools = append(agentTools, fstools.NewCalcTools()...)
		case "ddg", "serpapi", "serper":
			// Handled once, above the loop, by resolveWebSearchTools. Each of
			// the three tool groups registers a tool named "WebSearch"
			// (core/tools/serper.go, serpapi.go, ddg.go); ADK rejects two
			// tools sharing a name, so appending independently here would
			// break the moment an agent declares more than one of these
			// groups AND the corresponding key is configured — exactly how a
			// configured serper_key broke the shipped web_agent, which
			// declares both "serper" and "ddg" so it can fall back to
			// DuckDuckGo when no key is set.
		case "web":
			agentTools = append(agentTools, fstools.NewWebTools()...)
		case "tests":
			// Targeted, structured test runner (run_tests). Auto-detects the
			// project's framework and parses the output into a pass/fail summary —
			// the verify step of the edit→check loop. Stateless (runs in the
			// session cwd), so no infra wiring needed.
			agentTools = append(agentTools, testrun.Tools()...)
		case "astgrep":
			// Structural search/rewrite (ast_grep_search / ast_grep_rewrite) via
			// the ast-grep CLI. Stateless in the session cwd; the ast-grep binary
			// is auto-installed on first use by the process-wide dependency gate
			// (astgrep.SetDepGate, wired in infrastructure.go).
			agentTools = append(agentTools, astgrep.Tools()...)
		case "registries":
			agentTools = append(agentTools, registries.NewTools(buildRegistriesDeps(runtime))...)
			hasRegistries = true
			// Semantic registry search is mounted alongside the glob browse
			// tools only when an embedder is configured; otherwise the agent
			// falls back to browse_registry (additive contract).
			if regIdx != nil {
				agentTools = append(agentTools, regIdx.Tools()...)
			}
		case "docs":
			// Documentation navigation (list_docs / read_doc / grep_docs) is
			// always available; semantic search_docs is mounted alongside only
			// when an embedder is configured (additive contract).
			agentTools = append(agentTools, docindex.NewNavTools(docindex.Roots)...)
			if docIdx != nil {
				agentTools = append(agentTools, docIdx.Tools()...)
			}
		case "sessions":
			// Search past chat sessions (search_sessions / read_session /
			// list_sessions / report_sessions). Unlike the other semantic groups
			// this one mounts unconditionally: search_sessions falls back to a
			// direct scan of the conversation files when no embedder is
			// configured, so the agent works either way. The index is passed as a
			// thunk so it is opened on the first call rather than at every squad
			// build — it is used in bursts and unloads itself in between.
			agentTools = append(agentTools, sessindex.NewTools(sessindex.Deps{Index: sessIdx})...)
		case "session_history":
			// Read access to past chat sessions for an agent that USES them (the
			// System leader summarising sessions into a file): the sessions group
			// minus report_sessions, which ends the caller's turn and only makes
			// sense as session_search's final report.
			for _, st := range sessindex.NewTools(sessindex.Deps{Index: sessIdx}) {
				if st.Name() != "report_sessions" {
					agentTools = append(agentTools, st)
				}
			}
		case "settings":
			// Read/write omnis settings on the user's behalf (theme, agents,
			// models, permissions, hooks, …). Sensitive changes are gated by the
			// process-wide confirmer installed from infrastructure.go; routine
			// changes apply directly and hot-reload via RequestReload.
			agentTools = append(agentTools, settings.NewTools(buildSettingsDeps())...)
			hasSettings = true
		case "secrets":
			// run_with_secret: a command with a password the model never sees.
			if d := secretToolDeps.Load(); d != nil {
				agentTools = append(agentTools, newRunWithSecretTool(d))
			}
		case "attest":
			// Mount ONLY on a reviewer agent. An agent holding this can approve
			// its own changes, which is exactly the hole internal/attest exists
			// to close (a verdict file would be forgeable by any agent with
			// Write; this tool is the deliberate, narrow write path). A nil store
			// (CLI/examples) mounts nothing, so the group is inert there.
			if attestStore != nil {
				// realSessionID is the SAME resolver hookToolCallbacks uses to key
				// the attestations it reads, so both sides agree by construction.
				agentTools = append(agentTools, attest.Tools(attestStore, realSessionID)...)
			}
		case "code_search":
			// Mounted only when a semantic embedder is configured; otherwise
			// the agent falls back to grep/read (additive contract).
			if codeIdx != nil {
				agentTools = append(agentTools, codeIdx.Tools()...)
				// search_code returns file paths + line ranges; Read, Grep,
				// and Glob are needed to retrieve the actual content. Auto-inject
				// them if not already covered by "fs" or an explicit named key.
				hasFS := false
				for _, k := range keys {
					if k == "fs" {
						hasFS = true
						break
					}
				}
				if !hasFS {
					for _, dep := range []string{"Read", "Grep", "Glob"} {
						already := false
						for _, k := range keys {
							if k == dep {
								already = true
								break
							}
						}
						if !already {
							if t, ok := namedTools[dep]; ok {
								agentTools = append(agentTools, t)
							}
						}
					}
				}
			}
		default:
			if t, ok := namedTools[key]; ok {
				agentTools = append(agentTools, t)
			}
		}
	}
	// The skill rules are stated once, in the skill toolset's own system
	// instruction next to its <available_skills> list.
	var instructionParts []string
	// A group's protocol is the default guide for an agent that mounts it; an
	// instruction that already documents those tools (the Helper's does, in
	// more detail) does not get it a second time.
	ownInstr := cfg.Instruction
	if ownInstr == "" && (hasRegistries || hasSettings) {
		ownInstr = defaultAgentInstruction(cfg.Name)
	}
	if hasRegistries && !strings.Contains(ownInstr, "install_remote_item") {
		instructionParts = append(instructionParts, registries.LoaderProtocol)
	}
	if hasSettings && !strings.Contains(ownInstr, "get_settings") {
		instructionParts = append(instructionParts, settings.LoaderProtocol)
	}
	if p := mcpcfg.BuildLoaderProtocol(mountedMCPNames); p != "" {
		instructionParts = append(instructionParts, p)
		if n := mcpcfg.DeferredLoaderNote(mayDeferMCP); n != "" {
			instructionParts = append(instructionParts, n)
		}
	}

	// Mount remote A2A peers selected by cfg.A2AAgents. The config file is
	// optional; a missing file or unknown name is a silent no-op (already
	// surfaced by the editor before the agent is built).
	if len(cfg.A2AAgents) > 0 && runtime.A2AConfigPath != "" {
		if a2aCfg, err := a2a.LoadMerged(); err == nil {
			selected := selectA2AAgents(a2aCfg, cfg.A2AAgents)
			if a2aTools := a2a.NewTools(selected); len(a2aTools) > 0 {
				agentTools = append(agentTools, a2aTools...)
				instructionParts = append(instructionParts, buildA2AInstruction(selected))
			}
		}
	}

	// MCP servers the session's collection adds (agent/collection_mcp.go):
	// resolved per model call against the squad's global handles, never the
	// agent's own mcp_config_path. Declares nothing for a session whose
	// collection lists no server, and adds no instruction text.
	if collTS != nil && !collAppended {
		toolsets = append(toolsets, collTS)
	}

	extraInstruction := ""
	if len(instructionParts) > 0 {
		extraInstruction = strings.Join(instructionParts, "\n") + "\n"
	}
	return agentTools, toolsets, extraInstruction, mcpHandles
}

// buildSettingsDeps wires the settings tool group to the process-wide hot-reload
// trigger so a settings change applies to the running fleet without a manual
// reload. The settings tools resolve config paths lazily through internal/paths
// + internal/configedit (re-resolved per call), so no runtime snapshot is
// needed here. CLI/TUI leave requestReload returning false (changes apply on the
// next start). The sensitive-change confirmer is installed separately and
// process-wide (settings.SetConfirmer in infrastructure.go).
func buildSettingsDeps() settings.Deps {
	return settings.Deps{RequestReload: requestReload}
}

// buildRegistriesDeps wires the registries tool group to the live runtime
// settings. Paths are resolved lazily so a user adding a registry or
// installing a skill via the Web UI is reflected on the next tool call.
func buildRegistriesDeps(runtime RuntimeSettings) registries.Deps {
	// Snapshot the agent skills lists at build time. A hot-reload rebuilds
	// the toolset, so in-flight tool calls keep the snapshot they started with.
	agentSkills := make(map[string][]string, len(runtime.Agents))
	for _, a := range runtime.Agents {
		agentSkills[a.Name] = a.Skills
	}
	return registries.Deps{
		RegistryDir: func() string {
			if v := strings.TrimSpace(os.Getenv("OMNIS_SKILLS_REGISTRY_DIR")); v != "" {
				return v
			}
			return paths.SkillsRegistryDir()
		},
		ConfigPath: func() string { return registries.ReadConfigPath() },
		ListAgentSkills: func() map[string][]string {
			return agentSkills
		},
		AddSkillToAgent: func(agentName, skillName string) (bool, error) {
			// Layered writer: reads the merged entry, writes only the delta to
			// the agent's target layer, never narrows an "all skills" agent.
			if !registries.SkillNameRe.MatchString(skillName) {
				return false, fmt.Errorf("skill name %q is not valid", skillName)
			}
			added, _, err := configedit.LinkAgentSkill(agentName, skillName)
			if errors.Is(err, configedit.ErrAgentSeesAllSkills) {
				return false, fmt.Errorf("agent %q: %w", agentName, registries.ErrAgentSeesAllSkills)
			}
			return added, err
		},

		AgentsRegistryDir: func() string {
			if v := strings.TrimSpace(os.Getenv("OMNIS_AGENTS_REGISTRY_DIR")); v != "" {
				return v
			}
			return paths.AgentsRegistryDir()
		},

		InstalledMCPNames:     installedMCPNames,
		InstalledSquadNames:   installedSquadNames,
		InstalledA2ANames:     installedA2ANames,
		InstalledCommandNames: installedCommandNames,
		InstalledPermissionPatterns: func() map[string]bool {
			return registries.InstalledPermissionPatterns(paths.FindConfig("permissions.json"))
		},

		RequestReload: requestReload,

		InstallMCP: func(ref registries.RepoRef, token, dirPath string) (string, bool, error) {
			// Shared resolver handles both mcp.md (YAML frontmatter) and JSON
			// manifests, so the helper agent's install matches the web UI.
			serverName, srv, inputs, _, err := registries.ResolveMCPServer(ref, token, dirPath)
			if err != nil {
				return "", false, err
			}
			writePath := filepath.Join(paths.WriteDirForLayer(layerForConfigFile("mcp_config.json")), "mcp_config.json")
			added, err := registries.MergeMCPServer(paths.FindConfig("mcp_config.json"), writePath, serverName, srv, inputs)
			return serverName, added, err
		},

		InstallPermission: func(ref registries.RepoRef, token, dirPath string) (string, bool, error) {
			raw, err := registries.FetchPermissionJSON(ref, token, dirPath)
			if err != nil {
				return "", false, err
			}
			writePath := filepath.Join(paths.WriteDirForLayer(layerForConfigFile("permissions.json")), "permissions.json")
			added, err := registries.MergePermissionsFile(paths.FindConfig("permissions.json"), writePath, raw)
			return registries.PermissionSetName(dirPath), added > 0, err
		},

		InstallAgent: func(ref registries.RepoRef, token, dirPath string, enable bool) (string, bool, error) {
			// $OMNIS_AGENTS_REGISTRY_DIR is an explicit operator override and
			// always wins. Otherwise the install follows the layer where the
			// project's agents.json already lives (or user when there is no
			// project-local one).
			layer := layerForConfigFile("agents.json")
			agentsDir := paths.AgentsRegistryWriteDirForLayer(layer)
			if v := strings.TrimSpace(os.Getenv("OMNIS_AGENTS_REGISTRY_DIR")); v != "" {
				agentsDir = v
			}
			if err := os.MkdirAll(agentsDir, 0o755); err != nil {
				return "", false, err
			}
			agentName, err := registries.InstallAgent(ref, token, dirPath, agentsDir)
			if err != nil {
				return "", false, err
			}
			enabled := false
			if enable {
				enabled, _ = appendAgentNameToConfig(paths.FindConfig("agents.json"),
					filepath.Join(paths.WriteDirForLayer(layer), "agents.json"), agentName)
			}
			return agentName, enabled, nil
		},

		InstallSquad: func(ref registries.RepoRef, token, dirPath string) (string, bool, error) {
			body, err := registries.FetchSquadJSON(ref, token, dirPath)
			if err != nil {
				return "", false, err
			}
			type squadJSON struct {
				Name        string   `json:"name"`
				Description string   `json:"description"`
				Leader      string   `json:"leader"`
				Members     []string `json:"members"`
			}
			var sq squadJSON
			if err := json.Unmarshal(body, &sq); err != nil {
				return "", false, fmt.Errorf("parse squad.json: %w", err)
			}
			if sq.Name == "" {
				sq.Name = dirPath
				if i := strings.LastIndex(dirPath, "/"); i >= 0 {
					sq.Name = dirPath[i+1:]
				}
			}
			if sq.Name == "" {
				return "", false, fmt.Errorf("could not determine squad name")
			}
			cfgPath := paths.FindConfig("agents.json")
			data, _ := os.ReadFile(cfgPath)
			var cfg map[string]any
			if len(data) > 0 {
				if err := json.Unmarshal(data, &cfg); err != nil {
					return "", false, fmt.Errorf("decode agents.json: %w", err)
				}
			}
			if cfg == nil {
				cfg = map[string]any{}
			}
			entry := map[string]any{
				"name": sq.Name, "description": sq.Description,
				"leader": sq.Leader, "members": sq.Members,
			}
			rawSquads, _ := cfg["squads"].([]any)
			added := true
			for i, item := range rawSquads {
				m, ok := item.(map[string]any)
				if !ok {
					continue
				}
				if name, _ := m["name"].(string); strings.EqualFold(strings.TrimSpace(name), sq.Name) {
					rawSquads[i] = entry
					added = false
					break
				}
			}
			if added {
				rawSquads = append(rawSquads, entry)
			}
			cfg["squads"] = rawSquads
			out, err := json.MarshalIndent(cfg, "", "  ")
			if err != nil {
				return "", false, fmt.Errorf("encode agents.json: %w", err)
			}
			writePath := filepath.Join(paths.WriteDirForLayer(layerForConfigFile("agents.json")), "agents.json")
			if err := os.MkdirAll(filepath.Dir(writePath), 0o755); err != nil {
				return "", false, err
			}
			return sq.Name, added, os.WriteFile(writePath, append(out, '\n'), 0o644)
		},

		InstallA2A: func(ref registries.RepoRef, token, dirPath string) (string, bool, error) {
			body, err := registries.FetchA2AAgentJSON(ref, token, dirPath)
			if err != nil {
				return "", false, err
			}
			agentName := dirPath
			if i := strings.LastIndex(dirPath, "/"); i >= 0 {
				agentName = dirPath[i+1:]
			}
			var nameCheck struct {
				Name string `json:"name,omitempty"`
			}
			if json.Unmarshal(body, &nameCheck) == nil && strings.TrimSpace(nameCheck.Name) != "" {
				agentName = strings.TrimSpace(nameCheck.Name)
			}
			var ag a2a.Agent
			if err := json.Unmarshal(body, &ag); err != nil {
				return "", false, fmt.Errorf("parse a2a.json: %w", err)
			}
			ag.Name = agentName
			cfgPath := paths.FindConfig("a2a_config.json")
			cfg, err := a2a.Load(cfgPath)
			if err != nil {
				return "", false, fmt.Errorf("load a2a_config.json: %w", err)
			}
			_, already := cfg.Agents[agentName]
			if cfg.Agents == nil {
				cfg.Agents = map[string]a2a.Agent{}
			}
			cfg.Agents[agentName] = ag
			out, err := json.MarshalIndent(cfg, "", "  ")
			if err != nil {
				return "", false, fmt.Errorf("marshal a2a_config.json: %w", err)
			}
			writePath := filepath.Join(paths.WriteDirForLayer(layerForConfigFile("a2a_config.json")), "a2a_config.json")
			if err := os.MkdirAll(filepath.Dir(writePath), 0o755); err != nil {
				return "", false, err
			}
			return agentName, !already, os.WriteFile(writePath, append(out, '\n'), 0o644)
		},

		InstallCommand: func(ref registries.RepoRef, token, dirPath string) (string, bool, error) {
			raw, err := registries.FetchCommandMD(ref, token, dirPath)
			if err != nil {
				return "", false, err
			}
			def, err := claudeformat.ParseCommandMarkdown(raw)
			if err != nil {
				return "", false, fmt.Errorf("parse command: %w", err)
			}
			// Name resolution: frontmatter > filename leaf (mirrors the server's
			// command install in server/remote_registry_commands.go).
			name := def.Name
			if name == "" {
				leaf := dirPath
				if i := strings.LastIndex(dirPath, "/"); i >= 0 {
					leaf = dirPath[i+1:]
				}
				name = strings.TrimSuffix(leaf, ".md")
			}
			cmd := usercommands.Command{
				Name:        name,
				Description: def.Description,
				Args:        def.ArgumentHint,
				Prompt:      def.Prompt,
			}
			if err := usercommands.Validate(&cmd); err != nil {
				return "", false, err
			}
			_, added, err := usercommands.Upsert(usercommands.DefaultPath(), cmd, "")
			if err != nil {
				return "", false, err
			}
			return cmd.Name, added, nil
		},
	}
}

// installedMCPNames returns the set of MCP server names currently in
// mcp_config.json. Shared by buildRegistriesDeps (browse Installed flag) and
// the regindex Config (index Installed annotation).
func installedMCPNames() map[string]bool {
	cfg, err := mcpcfg.LoadMerged()
	if err != nil {
		return map[string]bool{}
	}
	out := make(map[string]bool, len(cfg.Servers))
	for _, s := range cfg.ServerList() {
		out[s.Name] = true
	}
	return out
}

// installedSquadNames returns the set of squad names currently listed in
// agents.json.
func installedSquadNames() map[string]bool {
	cfg, _, err := configedit.LoadMergedSection("agents.json")
	if err != nil || cfg == nil {
		return map[string]bool{}
	}
	rawSquads, _ := cfg["squads"].([]any)
	out := make(map[string]bool, len(rawSquads))
	for _, item := range rawSquads {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if name, _ := m["name"].(string); name != "" {
			out[strings.TrimSpace(name)] = true
		}
	}
	return out
}

// installedA2ANames returns the set of A2A agent names currently in
// a2a_config.json.
func installedA2ANames() map[string]bool {
	cfg, err := a2a.LoadMerged()
	if err != nil {
		return map[string]bool{}
	}
	out := make(map[string]bool, len(cfg.Agents))
	for _, ag := range cfg.AgentList() {
		out[ag.Name] = true
	}
	return out
}

// installedCommandNames returns the set of user slash-command names (normalised)
// currently in user_commands.json.
func installedCommandNames() map[string]bool {
	cmds := usercommands.Load(usercommands.DefaultPath())
	out := make(map[string]bool, len(cmds))
	for _, c := range cmds {
		out[usercommands.NormName(c.Name)] = true
	}
	return out
}

// layerForConfigFile returns the layer where the named config file currently
// resides. Files that live under /etc/omnis (or that don't yet exist) fork
// into "user" — omnis never writes back into the system layer.
func layerForConfigFile(filename string) string {
	p := paths.FindConfig(filename)
	if paths.Layer(p) == "local" {
		return "local"
	}
	return "user"
}

// appendAgentNameToConfig appends name to the `agents` list in agents.json
// if not already present. Returns (added, error).
func appendAgentNameToConfig(readPath, writePath, name string) (bool, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return false, fmt.Errorf("agent name is empty")
	}
	data, _ := os.ReadFile(readPath)
	var cfg map[string]any
	if len(data) > 0 {
		if err := json.Unmarshal(data, &cfg); err != nil {
			return false, fmt.Errorf("decode agents.json: %w", err)
		}
	}
	if cfg == nil {
		cfg = map[string]any{}
	}
	rawAgents, _ := cfg["agents"].([]any)
	for _, item := range rawAgents {
		if s, ok := item.(string); ok && strings.EqualFold(strings.TrimSpace(s), name) {
			return false, nil
		}
	}
	cfg["agents"] = append(rawAgents, name)
	out, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return false, fmt.Errorf("encode agents.json: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(writePath), 0o755); err != nil {
		return false, err
	}
	return true, os.WriteFile(writePath, append(out, '\n'), 0o644)
}

// skillCatalogEntry is one skill discovered on disk for documentation
// purposes (front-matter only — body is never read here).
type skillCatalogEntry struct {
	Name        string
	Description string
}

// scanSkillCatalog reads SKILL.md front matter for the given skill names,
// merging entries across every layer of the skills search chain
// (paths.SkillsAllSearchDirs). When skillNames is nil/empty, all skills
// discovered across layers are scanned. First-wins per name, matching the
// runtime loader's precedence. Results are best-effort: unreadable or
// malformed entries are skipped.
func scanSkillCatalog(skillNames []string) []skillCatalogEntry {
	searchDirs := paths.SkillsAllSearchDirs()
	var names []string
	if len(skillNames) == 0 {
		seen := map[string]bool{}
		for _, dir := range searchDirs {
			entries, err := os.ReadDir(dir)
			if err != nil {
				continue
			}
			for _, e := range entries {
				if !e.IsDir() || seen[e.Name()] {
					continue
				}
				seen[e.Name()] = true
				names = append(names, e.Name())
			}
		}
	} else {
		names = skillNames
	}
	var out []skillCatalogEntry
	for _, n := range names {
		for _, dir := range searchDirs {
			b, err := os.ReadFile(filepath.Join(dir, n, "SKILL.md"))
			if err != nil {
				continue
			}
			name, desc := parseSkillFrontMatter(b)
			if name == "" {
				name = n
			}
			out = append(out, skillCatalogEntry{Name: name, Description: desc})
			break
		}
	}
	return out
}

// parseSkillFrontMatter extracts the `name` and `description` keys from the
// YAML block delimited by `---` at the top of a SKILL.md file. Malformed
// front matter degrades gracefully to empty values rather than panicking.
func parseSkillFrontMatter(b []byte) (name, description string) {
	s := string(b)
	if !strings.HasPrefix(s, "---") {
		return "", ""
	}
	rest := strings.TrimPrefix(s, "---")
	rest = strings.TrimLeft(rest, "\r\n")
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return "", ""
	}
	header := rest[:end]

	var fm struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}
	if err := yaml.Unmarshal([]byte(header), &fm); err != nil {
		return "", ""
	}
	return fm.Name, fm.Description
}

// buildSubAgentCapabilitiesBlock generates a structured block of sub-agent
// information for the leader's instruction. It lists all enabled sub-agents
// (excluding the leader) with their descriptions, tools, skill
// catalogs (when the agent has the `skills` tool group), and how to invoke them.
func buildSubAgentCapabilitiesBlock(runtimeAgents []RuntimeAgentConfig, runtime RuntimeSettings) string {
	return buildSubAgentCapabilitiesBlockFor(runtimeAgents, runtime, "")
}

// defaultSubAgentRules is the fixed part of the sub-agent block
// (block.subagents); the header and the per-agent list stay generated.
const defaultSubAgentRules = "Each sub-agent below is a tool: call it by name with a `request`. A call is synchronous and one-shot: the returned text is its complete, final answer, with no initialization phase and nothing running afterwards — never tell the user you are waiting for it. Put independent questions in separate calls of the same response (they run in parallel); combine two only when one needs the other's answer.\n\n" +
	"Briefing a sub-agent: it starts in a fresh session and sees ONLY the `request` string. Give it the file paths it should read, prior findings, constraints and the shape of answer you want; name EVERY skill of its catalog that matches (same-domain skills are complementary) and the MCP server to use when one fits. Past ~20 lines (the 20-line rule), write the brief to a scratch file (e.g. `$OMNIS_HOME/logs/brief_<topic>.md`) and point `request` at it.\n\n" +
	"If the answer is empty or misses the point, an identical re-call will reproduce it: change the brief, the skill or the agent. After two unhelpful attempts on the same sub-agent, stop calling it — do the work yourself, or answer with what you have and say what is unverified. Never use transfer_to_agent."

// buildSubAgentCapabilitiesBlockFor is buildSubAgentCapabilitiesBlock with the
// overrides, recording block.subagents as reaching owner (the delegating agent).
func buildSubAgentCapabilitiesBlockFor(runtimeAgents []RuntimeAgentConfig, runtime RuntimeSettings, owner string) string {
	var enabled []RuntimeAgentConfig
	for _, cfg := range runtimeAgents {
		if cfg.Name == "leader" || !cfg.Enabled {
			continue
		}
		enabled = append(enabled, cfg)
	}

	if len(enabled) == 0 {
		return ""
	}

	var sb strings.Builder
	sb.WriteString("\n\n# Available Sub-Agents\n\n")
	// One block, ~250 tokens (it was ~900 and told the leader to call "at most
	// one sub-agent at a time", against the fan-out rule: independent questions
	// go in separate calls of the same response, which ADK runs concurrently).
	// Each rule comes from an observed failure: a leader re-calling a sub-agent
	// "to let it finish" six times; bare briefs that made the sub-agent
	// rediscover everything; delegations naming only one of two matching skills.
	sb.WriteString(blockPart(runtime, "block.subagents", owner, defaultSubAgentRules) + "\n\n")

	for _, cfg := range enabled {
		desc := cfg.Description
		if desc == "" {
			desc = defaultAgentDescription(cfg.Name)
		}

		sb.WriteString(fmt.Sprintf("**%s**: %s\n", cfg.Name, desc))
		if guidance := defaultSubAgentUsageGuidance(cfg.Name); guidance != "" {
			sb.WriteString(fmt.Sprintf("  - Use: %s\n", guidance))
		}

		if tools := catalogueTools(cfg); len(tools) > 0 {
			sb.WriteString(fmt.Sprintf("  - Tools: %s\n", strings.Join(tools, ", ")))
		}
		// A read-only agent listed with Write/Edit/Bash looked able to write:
		// in the 2026-12-09 TB4 runs 14 of 34 investigator calls asked it to
		// write or run code under /app, which its sandbox refuses.
		if cfg.ReadOnly {
			sb.WriteString(readOnlyCatalogueNote)
		}

		// Surface mounted MCP servers so the leader can route by domain
		// (e.g. a `github` server → route GitHub-related asks to this agent
		// with an explicit instruction to use that server's tools).
		if hasTool(cfg.Tools, "mcp") && len(cfg.MCPServers) > 0 {
			sb.WriteString(fmt.Sprintf("  - MCP servers: %s\n", strings.Join(cfg.MCPServers, ", ")))
		}

		// Surface the skill catalog when this sub-agent has access to the
		// `skills` tool group, so the leader can route by skill ownership.
		if hasTool(cfg.Tools, "Skill") {
			catalog := scanSkillCatalog(cfg.Skills)
			if len(catalog) > 0 && len(cfg.Skills) == 0 {
				// No explicit list = every installed skill. Their descriptions
				// cost ~100 tokens each and were repeated for every such
				// sub-agent on every call of the leader (2.8k tokens on coder);
				// the names are enough to route by, and the sub-agent reads the
				// descriptions itself when it lists its skills.
				names := make([]string, len(catalog))
				for i, sk := range catalog {
					names[i] = sk.Name
				}
				sb.WriteString(fmt.Sprintf("  - Skills available to this agent: every installed skill (%s)\n", strings.Join(names, ", ")))
			} else if len(catalog) > 0 {
				sb.WriteString("  - Skills available to this agent:\n")
				for _, sk := range catalog {
					if sk.Description != "" {
						sb.WriteString(fmt.Sprintf("      • %s — %s\n", sk.Name, sk.Description))
					} else {
						sb.WriteString(fmt.Sprintf("      • %s\n", sk.Name))
					}
				}
			}
		}

		sb.WriteString("\n")
	}

	return sb.String()
}

func defaultSubAgentUsageGuidance(name string) string {
	switch name {
	case "investigator":
		return "Delegate focused evidence questions here; expect compact cited findings with sources, confidence, and open questions. Do not routinely send these reports to summariser unless they are oversized or poorly structured."
	case "summariser":
		return "Send oversized raw output, verbose reports, or user-requested briefs here; expect a lossy structured brief that preserves source anchors when present."
	case "helper":
		return "Delegate questions about omnis itself (how a feature works, what a config field or env var does) — it answers from omnis's documentation and quotes the source. Also delegate when you need to discover, inspect, install, or link an item from a remote registry; pass the topic and, when linking is needed, the target agent name."
	default:
		return ""
	}
}

// buildNamedToolMap returns a flat map of tool-name → tool covering all
// individually-mountable tools. Callers can list "Bash", "Read", etc. directly
// in agent.json instead of the "fs" group key. A key-backed WebSearch provider
// overwrites the DDG entry; when both keys are set Serper wins over SerpAPI
// (Serper is the recommended, cheaper provider), so it is applied last.
func buildNamedToolMap(serpAPIKey, serperKey string) map[string]tool.Tool {
	m := make(map[string]tool.Tool)
	for _, t := range fstools.New() {
		m[t.Name()] = t
	}
	for _, t := range fstools.NewCalcTools() {
		m[t.Name()] = t
	}
	for _, t := range fstools.NewWebTools() {
		m[t.Name()] = t
	}
	for _, t := range fstools.NewDDGTools() {
		m[t.Name()] = t
	}
	if serpAPIKey != "" {
		for _, t := range fstools.NewSerpAPITools(serpAPIKey) {
			m[t.Name()] = t
		}
	}
	if serperKey != "" {
		for _, t := range fstools.NewSerperTools(serperKey) {
			m[t.Name()] = t
		}
	}
	return m
}

// resolveWebSearchTools implements the WebSearch provider precedence for the
// "ddg" / "serpapi" / "serper" tool GROUPS (as opposed to buildNamedToolMap,
// which resolves the same precedence for individually-named tools listed
// directly in an agent's "tools"). Each provider — core/tools/serper.go,
// serpapi.go, ddg.go — registers a tool literally named "WebSearch"; ADK
// rejects two tools sharing a name (tool/toolutils:
// "duplicate tool: %q"). An agent is free to declare more than one of these
// groups (the shipped web_agent declares both "serper" and "ddg", meaning
// "prefer Serper when configured, otherwise fall back to DuckDuckGo"), so at
// most one WebSearch tool may ever be built from them — chosen here, once,
// rather than by each switch case appending independently.
//
// Precedence: Serper > SerpAPI > DDG, matching buildNamedToolMap and the
// doc comment above it. DDG is the only provider with no key requirement, so
// it is the fallback — but ONLY when the agent actually declared "ddg";
// declaring "serpapi" or "serper" alone with no matching key configured
// yields no WebSearch tool at all, unchanged from each provider's own
// existing nil-on-empty-key behavior (NewSerpAPITools/NewSerperTools).
func resolveWebSearchTools(keys []string, serpAPIKey, serperKey string) []tool.Tool {
	var wantsDDG, wantsSerpAPI, wantsSerper bool
	for _, k := range keys {
		switch k {
		case "ddg":
			wantsDDG = true
		case "serpapi":
			wantsSerpAPI = true
		case "serper":
			wantsSerper = true
		}
	}
	switch {
	case wantsSerper && strings.TrimSpace(serperKey) != "":
		return fstools.NewSerperTools(serperKey)
	case wantsSerpAPI && strings.TrimSpace(serpAPIKey) != "":
		return fstools.NewSerpAPITools(serpAPIKey)
	case wantsDDG:
		return fstools.NewDDGTools()
	}
	return nil
}

// selectA2AAgents returns the subset of agents defined in cfg whose names
// appear in want, preserving the order of want and silently skipping names
// not present in the config.
func selectA2AAgents(cfg *a2a.Config, want []string) []a2a.Agent {
	if cfg == nil || len(want) == 0 {
		return nil
	}
	out := make([]a2a.Agent, 0, len(want))
	for _, name := range want {
		key := strings.TrimSpace(name)
		if key == "" {
			continue
		}
		if agent, ok := cfg.Agents[key]; ok {
			agent.Name = key
			out = append(out, agent)
		}
	}
	return out
}

// buildA2AInstruction documents the mounted A2A tools so the agent's model
// knows which `a2a_*` tool to call for what, and — critically — does NOT
// confuse them with teammate_* (which is for in-process session mailboxes,
// a different protocol entirely).
func buildA2AInstruction(agents []a2a.Agent) string {
	var sb strings.Builder
	sb.WriteString("\n# Remote A2A Agents\n\n")
	sb.WriteString("The following remote agents are reachable over the Agent-to-Agent (A2A) JSON-RPC protocol. Each is mounted as a separate tool whose name starts with `a2a_`. Call the relevant `a2a_*` tool with a single `prompt` argument describing the task; it returns the remote agent's full text response.\n\n")
	sb.WriteString("IMPORTANT — routing rules:\n")
	sb.WriteString("- To talk to a remote A2A agent listed below, you MUST call its `a2a_*` tool. Do NOT use `teammate_tell`, `teammate_ask`, or any other mailbox tool for these — those are for in-process session mailboxes between omnis sub-agents in this same process, which is a completely different protocol.\n")
	sb.WriteString("- When the user names one of the agents below (e.g. \"ask the X agent\", \"have new-agent do Y\", \"say hello to the a2a agent foo\"), route to its `a2a_*` tool.\n")
	sb.WriteString("- When the user names a specific REMOTE session (e.g. \"the session called teaching-kite\", \"new-agent's session foo\"), pass that name through as the `session_name` argument to the tool. Without `session_name` the call is stateless and the remote has no memory of prior turns; with it the call targets an existing named conversation on the remote and preserves history. Do NOT guess a session name — use only what the user gave you.\n")
	sb.WriteString("- When the user asks to CREATE a new remote session (e.g. \"start a session called foo on new-agent and ask it ...\", \"open a thread named bar with the X agent\"), pass `session_name` AND `create:true`. Session names must be lowercase-kebab-case (letters, digits, dashes — no spaces, no underscores, no uppercase). If the user supplies an invalid name, ask for one that fits the rules rather than transliterating silently.\n")
	sb.WriteString("- The tool returns the remote agent's reply as text. Surface that reply to the user; do not paraphrase unless asked.\n\n")
	sb.WriteString("Available peers:\n")
	for _, a := range agents {
		desc := strings.TrimSpace(a.Description)
		if desc == "" {
			desc = "no description"
		}
		fmt.Fprintf(&sb, "- tool `%s%s` → remote agent %q at %s — %s\n",
			a2a.ToolPrefix, a2a.SanitizeToolName(a.Name), a.Name, a.URL, desc)
	}
	return sb.String()
}

func hasTool(tools []string, key string) bool {
	for _, t := range tools {
		if t == key {
			return true
		}
	}
	return false
}

// NewAgent creates a fully configured omnis agent that can be used
// by other Go projects. It returns the agent, runner config, and supporting
// components.
//
// Internally NewAgent is a thin wrapper around BuildInfrastructure +
// BuildInstance; callers that need to hot-reload the agent (notably the HTTP
// server) should use the lower-level helpers directly along with Manager.
func NewAgent(ctx context.Context, opts Options) (*AgentResult, error) {
	infra, err := BuildInfrastructure(ctx, opts)
	if err != nil {
		return nil, err
	}
	// Propagate the resolved repo back into opts so BuildInstance sees the
	// same value as Infrastructure (worktree tools, etc.).
	if opts.Repo == "" {
		opts.Repo = infra.Repo
	}
	if opts.AppName == "" {
		opts.AppName = infra.AppName
	}
	inst, err := BuildInstance(ctx, infra, opts, 1)
	if err != nil {
		infra.Close()
		return nil, err
	}
	infra.installPluginHooks(inst)
	infra.Lessons.setEnabledValue(inst.Settings.LessonsEnabled)
	return assembleAgentResult(infra, inst), nil
}

// assembleAgentResult bundles the infrastructure and a single instance into
// the legacy AgentResult shape so existing callers (CLI, TUI, examples) keep
// working without code changes.
func assembleAgentResult(infra *Infrastructure, inst *Instance) *AgentResult {
	leaderCfg := inst.LeaderCfg
	return &AgentResult{
		Agent:                                   inst.Leader,
		SubAgents:                               inst.SubAgents,
		Plugins:                                 inst.Plugins,
		EventBus:                                infra.Bus,
		AskUserRegistry:                         infra.AskUserRegistry,
		LeaderInputTokenPricePerMillion:         leaderCfg.InputTokenPricePerMillion,
		LeaderOutputTokenPricePerMillion:        leaderCfg.OutputTokenPricePerMillion,
		LeaderCachedInputTokenPricePerMillion:   leaderCfg.CachedInputTokenPricePerMillion,
		LeaderCacheCreationTokenPricePerMillion: leaderCfg.CacheCreationTokenPricePerMillion,
		LeaderAllowFileAttachments:              inst.LeaderAllowFileAttachments,
		RunnerConfig:                            inst.RunnerConfig,
		AgentLoader:                             inst.AgentLoader,
		RegisterSession:                         infra.RegisterSession,
		RenameSession:                           infra.RenameSession,
		UnregisterSession:                       infra.UnregisterSession,
		ListSessionRegistry:                     infra.ListSessionRegistry,
		WatchMailbox:                            infra.WatchMailbox,
	}
}

// sanitizeID strips characters that are unsafe in a filename so user/session
// IDs can be embedded in per-session memory file paths without risk of path
// traversal or filesystem errors. Anything outside [A-Za-z0-9_.-] is replaced
// with '_'.
func sanitizeID(s string) string {
	b := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z',
			c >= 'A' && c <= 'Z',
			c >= '0' && c <= '9',
			c == '_', c == '-', c == '.':
			b = append(b, c)
		default:
			b = append(b, '_')
		}
	}
	return string(b)
}

// SessionSuffix returns the deterministic per-session filename suffix used
// across all components (tasks, todo, mailbox, audit, statelog). Exposed
// so external callers can reconstruct the
// per-session paths without duplicating the sanitizer.
func SessionSuffix(userID, sessionID string) string {
	u := sanitizeID(userID)
	s := sanitizeID(sessionID)
	if u == "" {
		u = "anon"
	}
	if s == "" {
		s = "default"
	}
	return u + "_" + s
}
