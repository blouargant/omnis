package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"google.golang.org/adk/v2/agent/llmagent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/plugin"

	"github.com/blouargant/omnis/core/adk"
	"github.com/blouargant/omnis/core/events"
	"github.com/blouargant/omnis/core/permissions"
	fstools "github.com/blouargant/omnis/core/tools"
	"github.com/blouargant/omnis/internal/askuser"
	"github.com/blouargant/omnis/internal/cache"
	"github.com/blouargant/omnis/internal/compress"
	"github.com/blouargant/omnis/internal/hooks"
	"github.com/blouargant/omnis/internal/lsp"
	"github.com/blouargant/omnis/internal/paths"
	"github.com/blouargant/omnis/internal/steer"
)

// buildPlugins wires the runner-level plugins (events bridge, permissions,
// cache stats, compression) for one squad. The bus must already be created so
// per-agent callbacks can be attached at sub-agent construction time.
//
// suffix is the function used to derive a per-session filename suffix
// from (userID, sessionID).
//
// NOTE: the event *file logger* is deliberately NOT built here. buildPlugins
// runs once per squad and again for every squad of every hot-reloaded
// generation, while the audit log is one file per build subscribed to one
// process-wide bus — opening it here duplicated every line once per live squad
// and let the independent per-instance writers interleave mid-line. It lives on
// Infrastructure instead (EventLog, memoised sync.Once, closed by
// Infrastructure.Close); the call below is the idempotent "make sure it exists".
//
// The returned closer detaches this squad's own per-generation subscriptions.
// Call it when the agent generation owning these plugins is being torn down
// (Manager.Reload).
func buildPlugins(
	infra *Infrastructure,
	runtime RuntimeSettings,
	opts Options,
	orchestratorLLM model.LLM,
	suffix func(userID, sessionID string) string,
	permPlugin *plugin.Plugin,
	hooksEngine *hooks.Reloader,
	steerStore *steer.Store,
	lspMgr *lsp.Manager,
	isRouterSquad bool,
	budgetBeforeTool llmagent.BeforeToolCallback,
	budgetAfterModel llmagent.AfterModelCallback,
	timeNoteBeforeModel llmagent.BeforeModelCallback,
	rootCfg RuntimeAgentConfig,
	hookPerm hookPermDeps,
	envToolsets []*environmentToolset,
	rootColl *collectionToolset,
) (plugins []*plugin.Plugin, closer func() error, err error) {
	bus := infra.Bus
	// Process-wide, opened + subscribed exactly once however many squads and
	// generations call this.
	if err := infra.EventLog(opts.DebugLogging); err != nil {
		return nil, nil, err
	}

	var extraCleanups []func()
	closer = func() error {
		for _, c := range extraCleanups {
			c()
		}
		return nil
	}

	// The lessons start-time recorder goes FIRST, ahead of the hooks,
	// permission and budget plugins (as on sub-agents, where it rides in the
	// events slot): a call that waits on a card or a validation hook must be
	// stamped when it started, or it could close a sibling's failure it never
	// benefited from. It always returns nil, nil, so it never short-circuits.
	if !isRouterSquad && lessonsActive(runtime, rootCfg) {
		if rp, rerr := lessonStartPlugin("lessons_start", infra.Lessons.BeforeTool(rootCfg.Name)); rerr == nil && rp != nil {
			plugins = append(plugins, rp)
		}
	}
	if eventsPlugin, err := bus.PluginWithOptions("events", events.PluginOptions{IncludeModelRequest: opts.DebugLogging}); err == nil {
		plugins = append(plugins, eventsPlugin)
	}
	// Claude Code-style lifecycle hooks. The per-squad runner plugin carries the
	// blocking/injecting hooks (PreToolUse/PostToolUse/UserPromptSubmit/Stop) and
	// reads the shared hot-reloading engine; the fire-and-forget lifecycle
	// listeners are wired once on the bus by Infrastructure.Hooks. The router
	// squad mounts none (hooks fire on the answering squad — see buildHooksPlugin).
	//
	// Mounted BEFORE the permission gate, for the reason in beforeToolChain
	// (agent/tool_chain.go): a hook's refusal must not arrive after the user has
	// already approved the call. Keep these two in this order: a hook allow (or
	// an approved hook ask) hands the gate a per-call clearance that skips only
	// its mode-default prompt — see that comment.
	if hp, herr := buildHooksPlugin(hooksEngine, infra.AskUserRegistry, infra.HookState, infra.Attest, infra.HookClearances, pluginAgentTypes(runtime), isRouterSquad, hookPerm); herr == nil && hp != nil {
		plugins = append(plugins, hp)
	}
	// The permission gate is built once per squad by the caller (so the same
	// enforcement — one approval cache/asker — also attaches to sub-agents) and
	// passed in as a runner plugin here, mounted after the hooks so a hook that
	// already refused the call never reaches the user as a prompt.
	if permPlugin != nil {
		plugins = append(plugins, permPlugin)
	}
	// Per-turn spend ceiling. Counts the root's tool calls + tokens against the
	// session's budget (the same callbacks are attached to every sub-agent, so the
	// whole turn spends from one bucket) and asks the user whether to continue
	// once it runs out. Mounted after the permission/hook gates so a rejected call
	// is not charged. nil callbacks (router squad, or no ceiling configured) ⇒
	// no plugin, byte-identical to before.
	if bp, berr := budgetPlugin("budget", budgetBeforeTool, budgetAfterModel, timeNoteBeforeModel); berr == nil && bp != nil {
		plugins = append(plugins, bp)
	}
	// Mid-turn steering: inject notes the user types while a turn is computing
	// into the running turn at its next model call. Mounted on answering squad
	// roots only — the router never answers, so it never steers (same gating as
	// hooks). No pending notes ⇒ no-op.
	if !isRouterSquad && steerStore != nil {
		if sp, serr := steerPlugin("steer", steerStore); serr == nil && sp != nil {
			plugins = append(plugins, sp)
		}
	}
	// Tell the root agent its session's permission mode (no-op in default mode).
	if !isRouterSquad && infra.PermModes != nil {
		if pmp, perr := permModePlugin(infra.PermModes); perr == nil && pmp != nil {
			plugins = append(plugins, pmp)
		}
	}
	// Token-saving coding transforms (edit-fused diagnostics, unchanged-read
	// dedup, universal output shaper). Mounted on answering roots only (the
	// router never runs fs/edit tools); a no-op until a tool result is large,
	// a re-read is identical, or an edit touches a file with a running LSP.
	// Lesson hints ride inside this plugin, after the shaper (see
	// codingEfficiencyPlugin), so they are never cut.
	if !isRouterSquad {
		var lessonAfter llmagent.AfterToolCallback
		if lessonsActive(runtime, rootCfg) {
			lessonAfter = infra.Lessons.AfterTool(rootCfg.Name)
		}
		if cep, cepClean, cerr := codingEfficiencyPlugin("coding_efficiency", lspMgr, bus, lessonAfter); cerr == nil && cep != nil {
			plugins = append(plugins, cep)
			if cepClean != nil {
				extraCleanups = append(extraCleanups, cepClean)
			}
		}
	}
	if _, cp, err := cache.Plugin("cache"); err == nil {
		plugins = append(plugins, cp)
	}
	// AGENT.md project memory: inject the resolved hierarchy into the
	// leader/root system instruction per turn (no-op when no AGENT.md exists).
	if amd, err := agentMDPlugin("agentmd"); err == nil {
		plugins = append(plugins, amd)
	}
	// Collection context: inject the session's collection instructions + memory
	// into the root's system instruction per turn (no-op when the session has no
	// collection or the collection has no prose). Mounted on EVERY root, the
	// router included — a workstream's context is exactly what disambiguates a
	// request whose subject is only named in that context, and routing without it
	// mis-routes (a chat filed under a collection about a product asked a question
	// that never names the product, and the router sent it to an unrelated squad).
	// isRouterSquad switches the FRAMING, not the content: the router is told to
	// read it as subject matter for the routing decision, never as instructions to
	// act on (routerCollectionCtxNote). Prepended after AGENT.md so the broad
	// workstream framing sits outermost, project specifics next.
	memRules, memReminder, turnReminder := rootReminders(runtime, rootCfg, isRouterSquad)
	if col, err := collectionCtxPlugin("collection_ctx", isRouterSquad, memRules, memReminder); err == nil {
		plugins = append(plugins, col)
	}
	// The root agent's own per-message reminder (agent.json turn_reminder, or
	// its model profile's turn_reminder.<agent>).
	if turnReminder != "" {
		if tr, err := turnReminderPlugin("turn_reminder", turnReminder); err == nil {
			plugins = append(plugins, tr)
		}
	}
	// Which environment each MCP connector uses in this session, and which
	// collection MCP servers the root gets (non-router roots mounting a
	// connector with environments or holding a collection toolset only).
	if !isRouterSquad && (len(envToolsets) > 0 || rootColl != nil) {
		if ep, eerr := mcpEnvPlugin("mcp_env", envToolsets, rootColl); eerr == nil {
			plugins = append(plugins, ep)
		}
	}
	// MCP Apps' model context, the last part of the newest user message —
	// after the memory and turn reminders (answering roots only).
	if ap, aerr := appContextPlugin("app_context", infra.AppContext, isRouterSquad); aerr == nil && ap != nil {
		plugins = append(plugins, ap)
	}
	// An agent's promoted lessons, appended to the root's system instruction
	// (answering roots only; no prompt lesson ⇒ the request is untouched).
	if !isRouterSquad && lessonsActive(runtime, rootCfg) {
		if lb := infra.Lessons.BeforeModel(rootCfg.Name); lb != nil {
			if lp, lerr := lessonsPlugin("lessons", lb); lerr == nil {
				plugins = append(plugins, lp)
			}
		}
	}
	if cmp, _, _, err := compress.PluginWithTools("compress", compress.Config{
		// Per-session audit file so concurrent users / sessions
		// never share a counter or overwrite each other's summaries.
		AuditPathFunc: func(userID, sessionID string) string {
			return filepath.Join(paths.LogsDir(), fmt.Sprintf("agent_memory_%s.md", suffix(userID, sessionID)))
		},
		// Per-session State Log path — the compressor's running digest
		// of goals, decisions and open issues.
		StateLogPathFunc: func(userID, sessionID string) string {
			return filepath.Join(paths.LogsDir(), fmt.Sprintf("agent_statelog_%s.json", suffix(userID, sessionID)))
		},
		LLM:      orchestratorLLM,
		EventBus: bus,
		// Trigger against the ROOT model's window (models.json
		// context_length, capped by auto_compact_window; 0 ⇒ the 200k
		// default), keep room for its reply, and keep ~20k tokens of recent
		// work verbatim after a compaction.
		WindowTokens:     rootCfg.CompactionWindow(),
		ReserveTokens:    rootCfg.CompressionReserve(),
		KeepRecentTokens: compressKeepRecentTokens,
	}); err == nil {
		plugins = append(plugins, cmp)
		// NOTE: compact_now tool returned here is intentionally not mounted
		// on the lead in this entry-point; mount it explicitly when wiring
		// a custom agent (see examples/s06_compress for the pattern).
	}
	return plugins, closer, nil
}

// compressKeepRecentTokens is the verbatim tail kept after a compaction (Pi
// keeps ~20k). Capped by compress at a quarter of the target.
const compressKeepRecentTokens = 20_000

// DefaultAutoCompactWindow caps the window compression works against when a
// model's context_length is larger and its auto_compact_window is unset. Each
// call re-sends the whole context, so letting a 1M-window session grow to
// ~920k before summarising costs ~2.5× more per call than compacting near
// 368k; Claude Code moved its 1M models to the same 400k in 2.1.334.
const DefaultAutoCompactWindow = 400_000

// CompactionWindow is the window compression triggers against: the model's
// context_length, capped by auto_compact_window (0 ⇒ DefaultAutoCompactWindow).
// 0 when the context length is unknown (compress then uses its default).
func (c RuntimeAgentConfig) CompactionWindow() int {
	limit := c.AutoCompactWindow
	if limit <= 0 {
		limit = DefaultAutoCompactWindow
	}
	return min(c.ContextLength, limit)
}

// CompressionReserve is the reply headroom compression keeps inside
// CompactionWindow: the output cap (at least the default reserve), less the
// room the model's real window already has past the compaction window — the
// reply must fit in the real window, not in the capped one.
func (c RuntimeAgentConfig) CompressionReserve() int {
	need := max(compress.DefaultReserveTokens, c.MaxOutputTokens)
	beyond := max(c.ContextLength-c.CompactionWindow(), 0)
	return max(compress.DefaultReserveTokens, need-beyond)
}

// buildPermissionGate wires the shared permission gate with three rule
// sources:
//
//  1. the base file at runtime.PermissionsConfigPath (project config),
//  2. the user-owned overlay at $HOME/.omnis/config/permissions.json
//     where "Allow in this project" / "Allow always" persistence lands,
//  3. an in-memory skill overlay aggregated from each agent's skills.
//
// A Reloader polls (1) and (2) for changes and atomically swaps the
// merged rule set, so external edits and persisted approvals propagate
// to every running session without restarting the server.
//
// It returns the permissions.Gate (whose Plugin governs the squad root and
// whose Callback is attached to every sub-agent) plus a cleanup that stops the
// reload poller and detaches the session-end approval-cache sweeper; the caller
// (buildSquadInstance) runs the cleanup on generation teardown. Building the
// gate here — once per squad — is what lets the SAME approval cache/asker cover
// both the leader and its sub-agents.
func buildPermissionGate(runtime RuntimeSettings, asker permissions.Asker, bus *events.Bus, clearances *permissions.Clearances, consents *permissions.Consents, modes *permissions.ModeStore, judge permissions.AutoJudge) (*permissions.Gate, func(), error) {
	ctx, cancel := context.WithCancel(context.Background())
	skillOverlays := skillPermissionOverlays(runtime)

	// Merge permissions across EVERY layer of the search chain, low→high, so a
	// per-user overlay evolves with the package-shipped rule set (the safe
	// read-only allow-list) instead of shadowing it. Candidates include the
	// not-yet-created user-layer file so the reloader watches for the first
	// "Allow always" persist. base = lowest layer (system), overlays ascend to
	// local; the in-memory skill overlays stay highest (staticOverlays).
	layerPaths := paths.ConfigLayerCandidates("permissions.json")
	basePath := runtime.PermissionsConfigPath
	var overlayPaths []string
	if len(layerPaths) > 0 {
		basePath = layerPaths[0]
		overlayPaths = layerPaths[1:]
	}

	reloader := permissions.NewReloader(basePath, overlayPaths, skillOverlays)
	reloader.Start(ctx)
	// The ModeStore's config source is set when the generation is installed
	// (installPluginHooks), not here: a generation that is built and then
	// rejected must not leave the store reading its torn-down reloader.

	// Where "Allow always" / "Allow in this project" persistence lands (the
	// layer-aware user/local write target). It is already among the watched
	// overlay candidates above, so a persist is picked up by the reloader.
	userConfigPath := filepath.Join(paths.WriteDirForLayer(layerForConfigFile("permissions.json")), "permissions.json")

	if asker == nil {
		asker = permissions.StdinAsker{}
	}
	gate, err := permissions.NewGate(permissions.PluginConfig{
		Name:           "perms",
		Source:         reloader,
		Asker:          asker,
		UserConfigPath: userConfigPath,
		OnPersist:      func() { _ = reloader.Refresh() },
		// Scope cwd-bound rules ("Allow in this project") to the session's
		// working directory — the folder the user navigated to via the Folders
		// panel / "!cd" — so a grant applies to that directory and its children
		// but not its parents. Resolved identically to where the tools actually
		// run; falls back to the process cwd when no per-session cwd resolves.
		CWDFunc: func(tc adk.ToolContext) string {
			if d := fstools.CwdForContext(tc); d != "" {
				return d
			}
			d, _ := os.Getwd()
			return d
		},
		// Recover the user-facing session id for a sub-agent tool call (which
		// runs under an ephemeral agenttool session) so its approval cache keys —
		// and grants like "Allow all Edit this session" — line up with the
		// leader's. Falls back to tc.SessionID() for the root's own calls.
		// It is the SAME resolver the hook callback grants clearances under
		// (realSessionID), so both sides key identically — including a sub-agent
		// in an injected turn, where only events.WithRootSession is planted.
		SessionFunc:    realSessionID,
		Clearances:     clearances,
		Consents:       consents,
		Modes:          modes,
		AutoJudge:      judge,
		NonInteractive: askuser.NonInteractive,
		DefaultAllow:   samePluginDelegation(runtime),
		Debug:          os.Getenv("OMNIS_DEBUG") != "",
	})
	if err != nil {
		cancel()
		return nil, nil, err
	}
	if gate.Cleaner != nil && bus != nil {
		sub := bus.Subscribe(events.EventSessionEnd, func(_ string, payload map[string]any) {
			sid, _ := payload["session_id"].(string)
			if sid != "" {
				gate.Cleaner.Forget(sid)
			}
		})
		// Detach on cancel so a hot-reload tears down the subscription.
		go func() { <-ctx.Done(); sub.Off() }()
	}
	return gate, cancel, nil
}

// pluginAgentTypes maps an agent name to its Claude agent type ("demo:worker")
// for the hook input's agent_type; "" for an omnis-native agent.
func pluginAgentTypes(runtime RuntimeSettings) func(string) string {
	types := map[string]string{}
	for _, a := range runtime.Agents {
		if a.PluginType != "" {
			types[a.Name] = a.PluginType
		}
	}
	return func(name string) string { return types[name] }
}

// samePluginDelegation reports whether a call is a plugin agent delegating to
// another agent of the SAME plugin — the plugin's own team, which needs no
// permission card of its own.
func samePluginDelegation(runtime RuntimeSettings) func(tc adk.ToolContext, toolName string) bool {
	owner := map[string]string{}
	for _, a := range runtime.Agents {
		if a.Plugin != "" {
			owner[a.Name] = a.Plugin
		}
	}
	return func(tc adk.ToolContext, toolName string) bool {
		p := owner[tc.AgentName()]
		return p != "" && owner[toolName] == p
	}
}

// skillPermissionOverlays loads the permissions.json of every skill the
// agents may load, from the local skill search chain only: the caches of MCP
// server skills are never in paths.SkillsAllSearchDirs, so a server can
// never add a permission rule (in-memory; do not need to be polled).
func skillPermissionOverlays(runtime RuntimeSettings) []*permissions.Config {
	// Merge across every layer of the skills search chain so overlays from
	// /etc/omnis or .agents/ are not dropped when $HOME/.omnis/registry/skills
	// happens to exist (even empty). First-wins per skill name matches the
	// runtime loader's precedence.
	searchDirs := paths.SkillsAllSearchDirs()
	seenSkill := map[string]bool{}
	seenPerm := map[string]bool{}
	var skillOverlays []*permissions.Config
	for _, agentCfg := range runtime.Agents {
		skillNames := agentCfg.Skills
		if len(skillNames) == 0 {
			for _, dir := range searchDirs {
				entries, _ := os.ReadDir(dir)
				for _, e := range entries {
					if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || seenSkill[e.Name()] {
						continue
					}
					seenSkill[e.Name()] = true
					skillNames = append(skillNames, e.Name())
				}
			}
		}
		for _, skillName := range skillNames {
			for _, dir := range searchDirs {
				permPath := filepath.Join(dir, skillName, "permissions.json")
				if seenPerm[permPath] {
					break
				}
				if _, err := os.Stat(permPath); err != nil {
					continue
				}
				seenPerm[permPath] = true
				r, lerr := permissions.Load(permPath)
				if lerr == nil && r.HasRules() {
					skillOverlays = append(skillOverlays, r)
				}
				break
			}
		}
	}
	return skillOverlays
}

// rootReminders returns the memory rules, the memory reminder (nil = default)
// and the turn reminder of a squad root; the router gets none of them,
// whatever its model's profile says.
func rootReminders(runtime RuntimeSettings, rootCfg RuntimeAgentConfig, isRouterSquad bool) (string, *string, string) {
	if isRouterSquad {
		return "", nil, ""
	}
	rules := memoryRulesFor(runtime, rootCfg.Name)
	reminder := memoryReminderText(runtime, rootCfg.Name)
	runtime.reach.add("memory.reminder", rootCfg.Name)
	return rules, reminder, turnReminderFor(runtime, rootCfg)
}
