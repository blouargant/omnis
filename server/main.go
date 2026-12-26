// Command server exposes the lead agent over an HTTP API (Gin) and serves a
// minimal vanilla-JS web chat UI from web/. One process owns one agent and
// one ADK runner; concurrent chats are isolated by sessionID through the
// runner's in-memory session service.
//
// Invocation forms:
//
//	omnis-server [flags]        run the server in the foreground (default)
//	omnis-server start [flags]  start the server detached in the background,
//	                              recording its PID in $OMNIS_HOME/omnis-server.pid
//	                              and logging to $OMNIS_HOME/logs/omnis-server.log
//	omnis-server stop           signal the background server to shut down
//	omnis-server status         report whether the background server is running
//
// The detached child started by "start" runs the same foreground path; the
// start/stop/status orchestration lives in daemon.go.
//
// Optional env:
//
//	OMNIS_SERVER_TOKEN  Bearer token checked on every /api/* call. When
//	                      empty, token validation is skipped (unauthenticated
//	                      mode). Set it to require a Bearer token.
//
//
//	OMNIS_SERVER_ADDR         Listen address. Default ":8080".
//	OMNIS_HOME                Per-user state root. Default $HOME/.omnis. Every
//	                            mutable file (logs, uploads, mailboxes,
//	                            user config overrides) lands here.
//	OMNIS_CONFIG_DIRS         Colon-separated config search chain (high→low
//	                            precedence). Replaces the default chain of
//	                            .agents : $OMNIS_HOME : /etc/omnis.
//	OMNIS_CONFIG_PATH         Explicit path to agent.json (forwarded to
//	                            agent.NewAgent; bypasses the chain).
//	OMNIS_SKILLS_DIR          Skills directory.
//	OMNIS_WEB_DIR             Static UI directory. Default "web".
//	OMNIS_DEBUG               "1"/"true" to enable debug logging on the agent.
//	OMNIS_SERVER_GC_INTERVAL  How often to garbage-collect orphan log/upload
//	                            files (e.g. "1h", "30m"). Default "1h". Set
//	                            to "0" or "off" to disable.
//
// Plus all OMNIS_* model selectors honored by core/llm.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"github.com/blouargant/omnis/internal/sandbox"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/blouargant/omnis/agent"
	"github.com/blouargant/omnis/core/permissions"
	fstools "github.com/blouargant/omnis/core/tools"
	"github.com/blouargant/omnis/internal/mcp"
	"github.com/blouargant/omnis/internal/paths"
	"github.com/blouargant/omnis/internal/runreg"
	"github.com/blouargant/omnis/internal/sessindex"
	"github.com/blouargant/omnis/internal/sessions"
	"github.com/blouargant/omnis/internal/teammates"
)

// Build metadata, populated via -ldflags at build time (Makefile / goreleaser
// already pass these for ./server):
//
//	-X main.version=... -X main.commit=... -X main.date=...
//
// A "dev" version disables the self-update check.
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	// The read-only sandbox re-executes this binary as its helper; in that
	// mode it never returns (internal/sandbox).
	sandbox.MaybeRunHelper()
	// Background-daemon subcommands are dispatched before run()'s flag parsing.
	// "start" re-execs this binary detached and frees the terminal; "stop"
	// signals it to shut down; "status" reports liveness. Any other first arg
	// (or none) falls through to the normal foreground server — which is also
	// what the detached child runs.
	if args := os.Args[1:]; len(args) > 0 {
		switch strings.ToLower(args[0]) {
		case "start":
			fatalIf(startDaemon(args[1:]))
			return
		case "stop":
			fatalIf(stopDaemon())
			return
		case "status":
			fatalIf(statusDaemon())
			return
		case "help", "--help", "-h":
			printServerUsage()
			return
		}
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "fatal:", err)
		os.Exit(1)
	}
}

// fatalIf prints err and exits non-zero when err is non-nil.
func fatalIf(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "fatal:", err)
		os.Exit(1)
	}
}

// printServerUsage documents the omnis-server invocation forms.
func printServerUsage() {
	fmt.Fprint(os.Stderr, `omnis-server — HTTP API server + web UI for the omnis agent.

Usage:
  omnis-server [flags]        run the server in the foreground (default)
  omnis-server start [flags]  start the server detached in the background
  omnis-server stop           stop the background server
  omnis-server status         report whether the background server is running
  omnis-server help           show this help

Flags (foreground / forwarded to the background child):
  --no-browser   disable automatic browser launch at startup

The background server logs to $OMNIS_HOME/logs/omnis-server.log and records its
PID in $OMNIS_HOME/omnis-server.pid. Configuration is read from server.yaml and
the OMNIS_* environment variables (see the package doc).
`)
}

func run() error {
	// Catch SIGHUP before anything else: `omnis mcp` may signal this pid
	// while it boots (see catchReloadSignal); it is served once the manager
	// exists.
	reloadSignals := catchReloadSignal()
	var noBrowser bool
	flag.BoolVar(&noBrowser, "no-browser", false, "disable automatic browser launch at startup")
	flag.Parse()

	serverCfg := loadServerConfig()

	token := strings.TrimSpace(os.Getenv("OMNIS_SERVER_TOKEN"))
	if token == "" {
		token = strings.TrimSpace(serverCfg.Token)
	}
	if token == "" {
		log.Println("server: OMNIS_SERVER_TOKEN not set — running without authentication")
	}

	// Per-user identity (multi-user deployments run one omnis-server per user
	// behind an SSO gateway — docs/multi-user-containers.md). Must run before
	// sessions.NewRegistry(): the registry attributes legacy conversation files
	// to sessions.UserID().
	ident, err := resolveIdentity(serverCfg)
	if err != nil {
		return err
	}
	sessions.SetUserID(ident.UserID)
	cookie, err := resolveCookieIdentity(serverCfg, exec.LookPath)
	if err != nil {
		return err
	}
	if cookie != nil {
		if token != "" {
			log.Println("server: WARNING — OMNIS_SERVER_TOKEN / token is ignored in cookie mode")
		}
		if cookie.cfg.LoginURL == "" {
			log.Println("server: WARNING — auth_login_url is empty: the web UI cannot redirect to the platform login")
		}
		log.Printf("server: SHARED mode — requests identified by cookie %v, validated by %q; trusted users only (no OS isolation between users)", cookie.cfg.Cookies, cookie.cfg.ValidateCmd[0])
	}
	switch {
	case ident.Header != "":
		log.Printf("server: serving user %q — identity header %q enforced on /api/*", sessions.UserID(), ident.Header)
	case ident.UserID != "":
		log.Printf("server: serving user %q (no identity header check)", sessions.UserID())
	}

	var addr string
	var addrFromEnv bool
	if v := os.Getenv("OMNIS_SERVER_ADDR"); v != "" {
		addr = v
		addrFromEnv = true
	} else if serverCfg.Addr != "" {
		addr = serverCfg.Addr
	} else if serverCfg.Port > 0 {
		addr = fmt.Sprintf(":%d", serverCfg.Port)
	} else {
		addr = ":8080"
	}
	if serverCfg.PortAutoIncrement && !addrFromEnv {
		resolved, err := findFreePort(addr)
		if err != nil {
			return err
		}
		addr = resolved
	}
	webDir := envOr("OMNIS_WEB_DIR", serverCfg.WebDir)
	if webDir == "" {
		webDir = "web"
	}
	basePath := normalizeBasePath(envOr("OMNIS_SERVER_BASE_PATH", serverCfg.BasePath))

	publicURL := resolvePublicURL(serverCfg)
	apps, err := resolveApps(serverCfg, publicURL, cookie != nil)
	if err != nil {
		return err
	}

	rootCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	debug, _ := strconv.ParseBool(os.Getenv("OMNIS_DEBUG"))

	agentOpts := agent.Options{
		ConfigPath:       os.Getenv("OMNIS_CONFIG_PATH"),
		ConfigPathStrict: os.Getenv("OMNIS_CONFIG_PATH") != "",
		AppName:          envOr("OMNIS_APP_NAME", "omnis-server"),
		DebugLogging:     debug,
		// The server runs pushManager, which drains each session's leader
		// mailbox in the background and injects incoming messages as synthetic
		// turns. Suppress the leader's redundant per-turn teammate_check poll.
		BackgroundMailboxDelivery: true,
		// Don't abort boot when a model can't be built (e.g. OPENAI_BASE_URL /
		// OPENAI_API_KEY unset): the server starts and the web UI's
		// provider-health banner reports the unreachable provider; turns fail
		// with the real error only if the user actually chats.
		DeferModelErrors: true,
		// The server can materialise sessions requested by the spawn_session
		// leader tool (drainSpawns after each turn), so mount the `spawn` tool
		// group on coordinating leaders that declare it.
		SessionSpawning: true,
		// The server runs the MCP event watcher and delivers its events as
		// turns, so mount the `events` tool group on roots with an HTTP MCP
		// server.
		EventSubscriptions: true,
	}

	log.Printf("server: omnis home: %s", paths.Home())
	log.Printf("server: config search: %v", paths.ConfigSearchDirs())

	// Resolve the JSON config files exposed by the web UI editor up-front
	// so the HTTP handlers never derive paths from URL parameters.
	cfgFiles := resolveConfigFiles(agentOpts)
	skillDeps := resolveSkillsDeps(cfgFiles)

	// MCP Apps: advertised by every MCP client, so this must run before any
	// client is built (capabilities are fixed at NewClient).
	mcp.EnableApps(true)
	defer mcp.EnableApps(false)

	log.Printf("server: building lead agent...")
	infra, err := agent.BuildInfrastructure(rootCtx, agentOpts)
	if err != nil {
		return fmt.Errorf("build infrastructure: %w", err)
	}
	if agentOpts.Repo == "" {
		agentOpts.Repo = infra.Repo
	}
	if agentOpts.AppName == "" {
		agentOpts.AppName = infra.AppName
	}
	firstInst, err := agent.BuildInstance(rootCtx, infra, agentOpts, 1)
	if err != nil {
		infra.Close()
		return fmt.Errorf("build agent: %w", err)
	}
	manager := agent.NewManager(infra, firstInst)
	defer manager.Close()

	// Wire the helper agent's registry-install tools to trigger a hot-reload so
	// a just-installed agent / MCP server / squad / A2A peer is wired into the
	// running fleet without a manual "Reload" click. In-flight sessions stay
	// pinned to their generation; new turns pick up the rebuilt one.
	agent.SetReloadHook(func() {
		if _, err := manager.Reload(rootCtx, agentOpts); err != nil {
			log.Printf("server: registry-install hot-reload failed: %v", err)
			return
		}
		log.Printf("server: hot-reload triggered by registry install (generation=%d)", manager.CurrentGeneration())
	})
	defer agent.SetReloadHook(nil)

	// Make the agent's file-system tools (Bash, Read, Write, Edit, Grep, Glob)
	// operate in each session's working directory — the same per-session cwd the
	// "!cd" shell-escape and the web-UI Folders panel mutate (bashCwd). Sessions
	// that never navigated resolve to the process working directory, so default
	// behaviour is unchanged.
	fstools.SetCwdResolver(func(sessionID string) string { return bashCwd.get(sessionID) })
	defer fstools.SetCwdResolver(nil)

	// Track the files a Bash call writes (a heredoc, sed -i, pandoc -o …) so
	// streamEvents can send file_changed and record new files as produced, as
	// for Write/Edit. Server-only: CLI/TUI/tests leave it off.
	fstools.EnableShellWriteTracking(true)
	defer fstools.EnableShellWriteTracking(false)

	// Durably record a session's working directory whenever it changes (folder
	// navigation, "!cd", "Open Chat here", fork). Persisting it lets a session —
	// and any fork of it — resume in the same environment after a restart rather
	// than falling back to the process root. Server-only: CLI/TUI/tests leave the
	// hook nil, so their cwd stays in-memory and behaviour is unchanged.
	bashCwd.setPersist(func(id, dir string) {
		if err := sessions.SetConversationCwd(id, dir); err != nil {
			log.Printf("server: failed to persist cwd for session %s: %v", id, err)
		}
	})

	// Keep running language servers' open-buffer view current with agent edits:
	// every successful Write/Edit/revert fires file_changed (see server/sse.go),
	// which calls this hook → the LSP manager re-syncs an already-open document.
	// No-op for files no server has open or languages nobody is using.
	agent.SetFileChangeHook(infra.LSP().NotifyChange)
	defer agent.SetFileChangeHook(nil)

	// Settle an interrupted archive before the registry reads the files.
	repairArchives(cookie != nil)
	registry := sessions.NewRegistry()

	// Inject a collection's persistent context (instructions + memory) into the
	// answering root's system instruction for every session filed under it. The
	// resolver maps a session id to its (normalised) collection name; the
	// collection-context plugin then loads that collection's instructions and
	// memory. General/blank collections resolve to "" ⇒ no instructions block,
	// but General's own memory is still injected. Process-wide (the registry
	// survives hot-reload), server-only: CLI/TUI leave it nil.
	agent.SetCollectionResolver(collectionResolver(registry, func(owner string) string {
		if cookie == nil {
			return userRoot("")
		}
		return userRoot(owner)
	}))
	defer agent.SetCollectionResolver(nil)
	// MCP environments: an agent mounting a connector uses the environment the
	// session's collection binds (else the connector's default), read from the
	// session owner's collections.json.
	agent.SetMCPBindingResolver(mcpBindingResolver(registry, func(owner string) string {
		if cookie == nil {
			return userRoot("")
		}
		return userRoot(owner)
	}))
	defer agent.SetMCPBindingResolver(nil)
	// MCP servers added to a collection: the session's collection list, read
	// from the session owner's collections.json.
	agent.SetCollectionServersResolver(collectionServersResolver(registry, func(owner string) string {
		if cookie == nil {
			return userRoot("")
		}
		return userRoot(owner)
	}))
	defer agent.SetCollectionServersResolver(nil)
	// Hidden utility sessions (Settings assistant, drafting assistants, session
	// search) get no collection memory block; their turns are also memory
	// read-only (memoryReadOnlyForSession).
	agent.SetHiddenSessionResolver(func(sessionID string) bool {
		m, ok := registry.Snapshot(sessionID)
		return ok && m.Hidden
	})
	defer agent.SetHiddenSessionResolver(nil)
	// An MCP App's tool call is checked by the gate of the session's current
	// squad (Manager.CheckAppToolCall).
	agent.SetSessionSquadResolver(func(sessionID string) string {
		m, ok := registry.Snapshot(sessionID)
		if !ok {
			return ""
		}
		return m.Squad
	})
	defer agent.SetSessionSquadResolver(nil)
	// Cookie mode: collections are per user, so the injected context is read
	// from the session owner's directory rather than the shared root.
	if cookie != nil {
		agent.SetCollectionRootResolver(func(sessionID string) string {
			if m, ok := registry.Snapshot(sessionID); ok {
				return userRoot(m.UserID)
			}
			return ""
		})
		defer agent.SetCollectionRootResolver(nil)
		// Teammate mailbox + past-session search tools are process-wide; scope
		// them to the calling session's owner so one user's agent can neither
		// list/message another user's sessions nor read their transcripts.
		defer installOwnerScoping(registry)()
	}

	// Periodic garbage collection of orphan files in logs/ and logs/uploads/.
	// Runs an initial sweep synchronously so leftover files from a previous
	// run are cleaned up before the server starts accepting traffic.
	gcInterval, gcEnabled := parseGCInterval(os.Getenv("OMNIS_SERVER_GC_INTERVAL"))
	if gcEnabled {
		log.Printf("server: garbage collector enabled (interval=%s)", gcInterval)
	} else {
		log.Printf("server: garbage collector disabled — running startup sweep only")
	}
	startGC(rootCtx, registry, gcDeps{
		listRegistry: infra.ListSessionRegistry,
		unregister:   infra.UnregisterSession,
	}, gcInterval)

	// Index idle sessions into the past-session search index. Runs on a fixed
	// staleness threshold, so Web UI sessions (which never fire
	// EventSessionEnd) still get indexed.
	startIdleIndexer(rootCtx, IdleIndexerConfig{
		Registry: registry,
		Bus:      infra.Bus,
	})

	// Build/refresh the documentation semantic index in the background at
	// startup (no-op when nothing changed). Lets the Helper answer questions
	// about omnis grounded in its own docs.
	startDocsIndexer(rootCtx, infra, firstInst.Settings)

	// Warm the remote-registry semantic index in the background at startup so the
	// first search_registries call doesn't pay for browsing + embedding every
	// configured registry (no-op when a fresh persisted index is already loaded).
	startRegistryIndexer(rootCtx, infra, firstInst.Settings)

	// Past-session search index. Deliberately NOT warmed at boot, unlike the docs
	// and registry indexes: it is only used in bursts and drops itself from memory
	// between them, so it is opened on first use (a search, or the first session
	// the idle indexer reports) and its idle sweeper is started with it.
	var sessionIndexOnce sync.Once
	sessionIndex := func() *sessindex.Index {
		idx := infra.SessionIndex(rootCtx, firstInst.Settings)
		if idx == nil {
			return nil
		}
		sessionIndexOnce.Do(func() { idx.StartIdleSweeper(rootCtx) })
		return idx
	}
	// Keep it current in the background: the idle-indexer rail above already fires
	// EventSessionIndexNow for every session that goes quiet (and on archive), so
	// this needs no scanner of its own — and on a fresh boot that same pass
	// backfills the whole history.
	registerSessionIndexHook(rootCtx, infra.Bus, sessionIndex)

	runGuard := newSessionRunGuard()
	pushEvents := newSessionPushBroadcaster()
	skillsChangedHook = func(sid string) { pushEvents.broadcast("skills_changed", sid) }
	producedChangedHook = func(sid string) { pushEvents.broadcast("produced_changed", sid) }
	pushEvents.ownerOf = func(sid string) string {
		if m, ok := registry.Snapshot(sid); ok {
			return m.UserID
		}
		return ""
	}

	// Self-update: cache the latest-release check and poll GitHub in the
	// background (no-op for "dev" builds, when OMNIS_UPDATE_CHECK=false, or when
	// server.yaml sets update_check: false).
	updates := newUpdateState(version)
	startUpdatePoller(rootCtx, updates, version, serverCfg.UpdateCheck, pushEvents)

	// Active wake (a completed background task injects a synthetic turn) is on by
	// default; OMNIS_TASK_NOTIFY=false demotes it to a passive UI toast.
	activeWake := true
	if v, err := strconv.ParseBool(strings.TrimSpace(os.Getenv("OMNIS_TASK_NOTIFY"))); err == nil {
		activeWake = v
	}
	pushMgr := newPushManager(runGuard, pushEvents, infra.WatchMailbox, infra.WatchBackground, activeWake)

	// After a hot-reload, sessions stay pinned to their original generation
	// until the next turn. The rebind scanner releases the pin of idle
	// sessions on old generations so those generations can be torn down
	// promptly (frees MCP subprocesses, plugins, etc.) instead of lingering
	// for as long as the chat tab is open.
	startIdleRebind(rootCtx, IdleRebindConfig{
		Manager:     manager,
		Registry:    registry,
		Guard:       runGuard,
		IdleTimeout: resolveRebindIdle(),
	})

	// Register sessions that were persisted from a previous run (their
	// watchers start once the full deps exist — see watchPersistedSessions).
	// Each persisted session pins to the current (only) generation so it
	// keeps using the same agent across future reloads.
	for _, meta := range registry.List() {
		_ = infra.RegisterSession(meta.UserID, meta.ID, func() string {
			if meta.Title != "" {
				return meta.Title
			}
			return meta.ID
		}())
		manager.Pin(meta.ID)
		// Restore the session's working directory so it (and any fork) resumes in
		// the same environment instead of the process root. seed avoids re-writing
		// the value we just loaded.
		if dir := strings.TrimSpace(meta.Cwd); dir != "" {
			bashCwd.seed(meta.ID, dir)
		}
		// Seed the session's permission-mode override (LoadPersistedSessions only
		// maps the field; the live store is filled here).
		if m, ok := permissions.ParseModeStrict(strings.TrimSpace(meta.PermissionMode)); ok && meta.PermissionMode != "" {
			infra.PermModes.Set(meta.ID, m)
		}
		// Restore an in-progress /goal (resume semantics): the condition carries
		// over, the timer/turn count reset. The goal then re-engages on this
		// session's next user turn (the producer loop evaluates it after the turn).
		if infra.GoalStore != nil && strings.TrimSpace(meta.Goal) != "" {
			infra.GoalStore.Restore(meta.ID, meta.Goal)
		}
	}

	// The restart coordinator is a one-shot signal raised by the
	// /api/server/restart handler. The actual shutdown + re-exec is
	// performed below from this goroutine so it cannot race with normal
	// server lifecycle (see comment on restartCoordinator).
	restart := newRestartCoordinator()

	deps := serverDeps{
		Token:               token,
		IdentityHeader:      ident.Header,
		Cookie:              cookie,
		Manager:             manager,
		Registry:            registry,
		WebDir:              webDir,
		BasePath:            basePath,
		PublicURL:           publicURL,
		EventBus:            infra.Bus,
		AskUserRegistry:     infra.AskUserRegistry,
		AgentEvents:         newAgentEventBroadcaster(infra.Bus),
		RegisterSession:     infra.RegisterSession,
		RenameSession:       infra.RenameSession,
		UnregisterSession:   infra.UnregisterSession,
		ListSessionRegistry: infra.ListSessionRegistry,
		WatchMailbox:        infra.WatchMailbox,
		RunGuard:            runGuard,
		LiveTurns:           newLiveTurnRegistry(),
		SteerStore:          infra.SteerStore,
		Budget:              infra.Budget,
		GoalStore:           infra.GoalStore,
		PermModes:           infra.PermModes,
		Scheduler:           infra.Scheduler,
		PushMgr:             pushMgr,
		PushEvents:          pushEvents,
		AgentOptions:        agentOpts,
		rootCtx:             rootCtx,
		ConfigFiles:         cfgFiles,
		SkillsDeps:          skillDeps,
		Restart:             restart,
		Updates:             updates,
		Version:             version,
		SessionIndex:        sessionIndex,
		Suggest:             newSuggestStore(),
		Origins:             newOriginStore(),
		SignIns:             infra.SignIns,
		Secrets:             infra.Secrets,
		MCPPool:             infra.MCPPool,
		MCPSkills:           infra.MCPSkills,
		Apps:                apps,
	}
	// Per-user MCP OAuth: the sign-in card links to the start route under the
	// base path; redirects go to <public base>/api/mcp/oauth/callback. Tokens
	// live under each owner's root in cookie mode ($OMNIS_HOME otherwise).
	infra.SignIns.SetStartPath(func(id string) string {
		return basePath + "/api/mcp/oauth/start?id=" + url.QueryEscape(id)
	})
	infra.MCPPool.SetOAuth(deps.oauthEnv())
	defer infra.MCPPool.SetOAuth(nil)
	if cookie != nil {
		mcp.SetOAuthRootResolver(userRoot)
		defer mcp.SetOAuthRootResolver(nil)
	}
	// MCP event subscriptions: one process-wide watcher polling the owners'
	// subscriptions (resumed from their stores) and delivering events as turns.
	startEventWatcher(&deps, infra.MCPPool, loadEventStores(cookie != nil))
	defer deps.Events.Close()
	// Skills over MCP: sync every configured server now (in the background),
	// then hourly, as the first owner holding a usable credential.
	infra.MCPSkills.SetOwners(deps.skillOwnerCandidates)
	infra.MCPSkills.Start(rootCtx)
	// Stops before the OAuth resolvers above are uninstalled (defers run in
	// reverse), so no sync is in flight without them. Close is idempotent.
	defer infra.MCPSkills.Close()
	// Tell the web UI when an agent tool writes a collection memory.
	defer installMemoryChangeHook(deps)()
	defer installVaultLockedHook(deps)()

	// Mailbox + background-task watchers for the persisted sessions. They get
	// the FULL deps (Cookie included) so an injected turn after a restart hands
	// the owner's token to shell tools once the owner has logged back in.
	watchPersistedSessions(rootCtx, deps)

	// Durable agent questions: store AskUserQuestion prompts in the conversation
	// file so they survive a restart, and restore the ones a previous run left.
	if infra.AskUserRegistry != nil {
		infra.AskUserRegistry.SetPersister(newAskPersister(rootCtx, deps.LiveTurns, registry))
		resume := newResumeCoordinator(infra.AskUserRegistry, registry,
			func(sessionID, userID, modelPrompt, display string) {
				go func() {
					if deps.PushEvents != nil {
						deps.PushEvents.broadcastWithText("turn_started", sessionID, display)
					}
					deps.PushMgr.injectTurnOpts(rootCtx, deps, sessionID, userID, injectOpts{
						AnswerPrompt: modelPrompt, RouterPrompt: modelPrompt,
						PersistPrompt: display, SSEEvent: "mailbox_push",
						SkipIfArchived: true,
					})
				}()
			})
		resume.restore(registry.List())
	}
	engine := newEngine(deps)

	// Start the scheduler timer loop (/loop + /schedule). The fire callback
	// reuses the turn-injection rail; durable routines were loaded by
	// scheduler.New in BuildInfrastructure and resume from here.
	if infra.Scheduler != nil {
		logLockedSchedules(deps)
		go infra.Scheduler.Run(rootCtx, scheduleFire(deps))
	}

	srv := &http.Server{
		Addr:              addr,
		Handler:           engine,
		ReadHeaderTimeout: 10 * time.Second,
		// No WriteTimeout: SSE responses are long-lived.
	}

	// `omnis mcp add/remove` (internal/runreg) finds this server through its
	// run file and asks it to reload with SIGHUP (caught since boot, see
	// catchReloadSignal).
	go serveReloadSignal(rootCtx, reloadSignals, func(ctx context.Context) error {
		if _, err := manager.Reload(ctx, agentOpts); err != nil {
			return err
		}
		log.Printf("server: SIGHUP reload complete (generation=%d)", manager.CurrentGeneration())
		return nil
	})
	if exe, xerr := os.Executable(); xerr == nil {
		cwd, _ := os.Getwd()
		unregister, rerr := runreg.Register(paths.Home(), runreg.Info{
			PID: os.Getpid(), Exe: exe, Cwd: cwd, Addr: addr, BasePath: basePath, Started: time.Now(),
		})
		if rerr != nil {
			log.Printf("server: cannot write run file (omnis mcp will not reload this server): %v", rerr)
		}
		defer unregister()
	}

	errCh := make(chan error, 1)
	go func() {
		log.Printf("server: listening on %s (web dir: %s)", addr, webDir)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()
	// Optional second listener for the MCP Apps origin (port-only setup).
	var appsSrv *http.Server
	if a := strings.TrimSpace(serverCfg.AppsAddr); a != "" && apps.origin != "" {
		// A dedicated handler: this listener serves only the proxy page,
		// whatever Host a browser sends. A bind failure is fatal.
		ln, err := net.Listen("tcp", a)
		if err != nil {
			_ = srv.Close()
			return fmt.Errorf("apps_addr %s: %w", a, err)
		}
		appsSrv = &http.Server{Handler: appsOnlyHandler(deps), ReadHeaderTimeout: 10 * time.Second}
		go func() {
			log.Printf("server: MCP Apps origin %s listening on %s", apps.origin, a)
			if err := appsSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Printf("server: MCP Apps listener: %v", err)
			}
		}()
	}

	if serverCfg.OpenBrowser && !noBrowser {
		host, port, err := net.SplitHostPort(addr)
		if err == nil {
			if host == "" {
				host = "localhost"
			}
			openBrowser("http://" + net.JoinHostPort(host, port) + basePath)
		}
	}

	// Belt: cookie mode already refused a2a_enabled at config time —
	// inbound A2A carries no user identity.
	if serverCfg.A2AEnabled && cookie == nil {
		a2aPort := serverCfg.A2APort
		if a2aPort <= 0 {
			a2aPort = 8081
		}
		a2aAddr := fmt.Sprintf(":%d", a2aPort)
		if serverCfg.PortAutoIncrement {
			resolved, err := findFreePort(a2aAddr)
			if err != nil {
				return err
			}
			a2aAddr = resolved
		}
		a2aSrv := newA2AServer(a2aDeps{
			Manager:         manager,
			Registry:        registry,
			RunGuard:        runGuard,
			PushEvents:      pushEvents,
			PushMgr:         pushMgr,
			RegisterSession: infra.RegisterSession,
			RootCtx:         rootCtx,
		}, token)
		go func() {
			if err := a2aSrv.serve(rootCtx, a2aAddr); err != nil {
				log.Printf("a2a: server error: %v", err)
			}
		}()
	}

	var restartRequested bool
	select {
	case <-rootCtx.Done():
		log.Printf("server: shutdown signal received")
	case err := <-errCh:
		if err != nil {
			return err
		}
	case <-restart.Done():
		restartRequested = true
		log.Printf("server: restart requested")
		// Cancel rootCtx so all goroutines and request handlers watching
		// ctx.Done() (SSE streams in particular) return promptly, allowing
		// srv.Shutdown to complete before the deadline.
		stop()
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if appsSrv != nil {
		_ = appsSrv.Shutdown(shutdownCtx)
	}
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}

	if restartRequested {
		bin, err := os.Executable()
		if err != nil || bin == "" {
			bin = os.Args[0]
		}
		log.Printf("server: re-execing %s", bin)
		if err := reExec(bin, os.Args, os.Environ()); err != nil {
			return fmt.Errorf("re-exec %s: %w", bin, err)
		}
		// reExec replaces this process on success and never returns;
		// reaching this point is impossible without an error above.
	}
	return nil
}

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

// resolvePublicURL returns the externally reachable base URL: env
// OMNIS_PUBLIC_URL over server.yaml public_url, without trailing slash.
func resolvePublicURL(cfg ServerConfig) string {
	return strings.TrimRight(envOr("OMNIS_PUBLIC_URL", strings.TrimSpace(cfg.PublicURL)), "/")
}

// resolveApps reads the MCP Apps origin (OMNIS_APPS_ORIGIN over server.yaml
// apps_origin) and checks it against omnis's own origin, taken from
// public_url. Unset ⇒ sealed mode.
func resolveApps(cfg ServerConfig, publicURL string, cookieMode bool) (*appsHost, error) {
	origin := strings.TrimRight(envOr("OMNIS_APPS_ORIGIN", strings.TrimSpace(cfg.AppsOrigin)), "/")
	if origin == "" {
		if strings.TrimSpace(cfg.AppsAddr) != "" {
			log.Println("server: apps_addr is ignored without apps_origin")
		}
		return newAppsHost("", ""), nil
	}
	omnisOrigin := ""
	if u, err := url.Parse(publicURL); err == nil && u.Scheme != "" && u.Host != "" {
		omnisOrigin = u.Scheme + "://" + u.Host
	}
	if err := checkAppsOrigin(origin, omnisOrigin, cookieMode); err != nil {
		return nil, err
	}
	log.Printf("server: MCP Apps in proxy mode on %s", origin)
	return newAppsHost(origin, omnisOrigin), nil
}

// normalizeBasePath ensures the path starts with "/" and has no trailing
// slash. An empty or root-only input returns "" so the server registers
// routes at the root (Gin treats an empty group prefix as "/").
func normalizeBasePath(p string) string {
	p = strings.TrimRight(strings.TrimSpace(p), "/")
	if p == "" {
		return ""
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return p
}

// findFreePort tries to bind to addr; if the port is in use it increments the
// port number and retries up to 100 times. Returns the first address that can
// be bound. The temporary listener is closed immediately after the check.
func findFreePort(addr string) (string, error) {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return addr, nil // not a host:port form — return as-is
	}
	basePort, err := strconv.Atoi(portStr)
	if err != nil {
		return addr, nil
	}
	for i := 0; i < 100; i++ {
		tryPort := basePort + i
		tryAddr := net.JoinHostPort(host, strconv.Itoa(tryPort))
		ln, err := net.Listen("tcp", tryAddr)
		if err == nil {
			_ = ln.Close()
			if i > 0 {
				log.Printf("server: port %d in use, using %d", basePort, tryPort)
			}
			return tryAddr, nil
		}
	}
	return "", fmt.Errorf("no free port in range %d-%d", basePort, basePort+99)
}

// watchPersistedSessions starts the mailbox + background-task watchers of
// every persisted session with the full server deps, so an injected turn
// carries everything a live one does (notably Cookie → the owner's token).
func watchPersistedSessions(rootCtx context.Context, d serverDeps) {
	if d.PushMgr == nil || d.Registry == nil {
		return
	}
	for _, meta := range d.Registry.List() {
		d.PushMgr.Watch(rootCtx, d, meta.ID, meta.UserID)
	}
}

// installOwnerScoping installs the cookie-mode owner resolvers of the
// process-wide agent tool groups (teammate mailbox, past-session search) and
// of the MCP ${input:id} answer cache (so one user's typed credential is never
// served to another user's prompt), and returns their removal.
func installOwnerScoping(registry *sessions.Registry) func() {
	owner := func(sessionID string) string {
		return ownerOfSession(serverDeps{Registry: registry}, sessionID)
	}
	teammates.SetOwnerResolver(mailboxOwnerResolver(registry))
	sessindex.SetOwnerResolver(owner)
	mcp.SetOwnerResolver(owner)
	return func() {
		teammates.SetOwnerResolver(nil)
		sessindex.SetOwnerResolver(nil)
		mcp.SetOwnerResolver(nil)
	}
}
