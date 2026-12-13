// omnis — the all-in-one harness binary.
//
// Usage:
//
//	omnis [flags] [prompt...]    # CLI mode (REPL when stdin is a TTY,
//	                            # one-shot when a prompt arg or piped input
//	                            # is provided)
//	omnis [flags] run [prompt]   # explicit CLI form
//	omnis [flags] tui            # tview chat UI
//	omnis version                # print version information
//
// The HTTP API server lives in the separate `omnis-server` binary (see
// ./server). The 3-mode contract is intentional: command line, TUI, server.
//
// See `omnis --help` for the full flag reference.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/blouargant/omnis/internal/sandbox"

	"google.golang.org/adk/v2/runner"

	"github.com/blouargant/omnis/agent"
	"github.com/blouargant/omnis/core/events"
	"github.com/blouargant/omnis/core/permissions"
	"github.com/blouargant/omnis/internal/claudeformat"
	"github.com/blouargant/omnis/internal/cli"
	"github.com/blouargant/omnis/internal/paths"
	"github.com/blouargant/omnis/internal/registries"
	"github.com/blouargant/omnis/internal/sessions"
	"github.com/blouargant/omnis/internal/tui"
)

// Build metadata, populated via -ldflags in the Makefile:
//
//	-X main.version=... -X main.commit=... -X main.date=...
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

// options holds CLI flags consumed before the subcommand keyword.
type options struct {
	appName    string
	configPath string
	debug      bool
	// permissionMode is the --permission-mode launch flag (empty = config).
	permissionMode string
}

// newFlagSet wires the global omnis flags onto opts and returns the
// flag.FlagSet so callers can either Parse() or print usage.
func newFlagSet(opts *options) *flag.FlagSet {
	fs := flag.NewFlagSet("omnis", flag.ContinueOnError)
	// -softskills and -curator-enabled went away with soft-skills; they stay
	// registered so existing command lines and scripts keep parsing.
	fs.String("softskills", "", "Deprecated, ignored")
	fs.StringVar(&opts.appName, "name", opts.appName, "Application name")
	fs.StringVar(&opts.configPath, "config", "", "Path to runtime JSON config file (default: config/agents.json)")
	fs.String("curator-enabled", "", "Deprecated, ignored")
	fs.BoolVar(&opts.debug, "debug", false, "Log full conversation/event payloads")
	fs.BoolVar(&opts.debug, "d", false, "Log full conversation/event payloads (shorthand)")
	fs.StringVar(&opts.permissionMode, "permission-mode", "", "Start the session in a permission mode (default, acceptEdits, plan, auto, dontAsk, bypassPermissions)")
	fs.Usage = func() { printUsage(fs) }
	return fs
}

// parseFlags extracts our own flags from args and returns the remainder
// (intended for subcommand dispatch).
func parseFlags(args []string) (options, []string, error) {
	opts := options{}
	fs := newFlagSet(&opts)
	if err := fs.Parse(args); err != nil {
		return opts, nil, err
	}
	return opts, fs.Args(), nil
}

func printUsage(fs *flag.FlagSet) {
	fmt.Fprintf(os.Stderr, `omnis — single-binary harness for the agent toolkit.

Usage:
  omnis [flags] [prompt...]      run a one-shot turn (or REPL if stdin is a TTY)
  omnis [flags] run [prompt]     same as above; the explicit form
  omnis [flags] tui              launch the interactive TUI
  omnis [flags] reindex-docs        rebuild the documentation semantic index
  omnis [flags] reindex-sessions    rebuild the past-session search index
  omnis [flags] embed-test [text]   probe the configured embedder (semantic recall)
  omnis import-agent <file|-|URL> import a Claude Code sub-agent (.md or .json)
  omnis mcp add|remove|list|get  manage MCP servers (see: omnis mcp help)
  omnis version                  print version information
  omnis help                     show this help

Flags (must appear before any subcommand or prompt):
`)
	fs.PrintDefaults()
	fmt.Fprintf(os.Stderr, "\nThe HTTP API server is a separate binary: omnis-server (see ./server).\n")
}

func main() {
	// The read-only sandbox re-executes this binary as its helper; in that
	// mode it never returns (internal/sandbox).
	sandbox.MaybeRunHelper()
	ctx := context.Background()
	opts, rest, err := parseFlags(os.Args[1:])
	if err != nil {
		os.Exit(2)
	}
	if opts.configPath == "" {
		opts.configPath = strings.TrimSpace(os.Getenv("OMNIS_CONFIG_PATH"))
	}
	if err := run(ctx, opts, rest); err != nil {
		fmt.Fprintln(os.Stderr, "fatal:", err)
		os.Exit(1)
	}
}

// run dispatches to the correct subcommand based on the first remaining
// argument. When no subcommand keyword is present, the remaining args are
// joined as a one-shot prompt for the CLI; an empty arg list yields a REPL
// (if stdin is a TTY) or a one-shot reading piped stdin.
func run(ctx context.Context, opts options, args []string) error {
	if len(args) > 0 {
		switch strings.ToLower(args[0]) {
		case "version", "--version", "-v":
			fmt.Printf("omnis %s (commit %s, built %s)\n", version, commit, date)
			return nil
		case "help", "--help", "-h":
			var dummy options
			printUsage(newFlagSet(&dummy))
			return nil
		case "reindex-docs":
			return runReindexDocs(ctx, opts, args[1:])
		case "reindex-sessions":
			return runReindexSessions(ctx, opts, args[1:])
		case "embed-test":
			return runEmbedTest(ctx, opts, args[1:])
		case "judge-stop": // hidden: offline replay for omnis-benches
			return runJudgeStop(ctx, opts, args[1:])
		case "tui":
			return runTUI(ctx, opts)
		case "run":
			return runCLI(ctx, opts, args[1:])
		case "import-agent":
			return runImportAgent(args[1:])
		case "permissions":
			return runPermissions(args[1:])
		case "mcp":
			return runMCP(args[1:])
		case "curate", "reindex-precedents":
			// Removed with soft-skills. Refuse them explicitly: falling
			// through would read the words as a prompt and spend a real
			// model call on them.
			return fmt.Errorf("%q was removed with soft-skills", "omnis "+strings.ToLower(args[0]))
		}
	}
	return runCLI(ctx, opts, args)
}

// runCLI builds the agent and hands off to internal/cli. When promptArgs is
// non-empty they are joined as the one-shot prompt; otherwise the CLI
// auto-detects between REPL (TTY) and stdin-piped one-shot.
func runCLI(ctx context.Context, opts options, promptArgs []string) error {
	// Build the same Infrastructure+Manager combo the TUI/server use (rather
	// than a bare runner) so the CLI gets the Omnis routing dispatch loop:
	// the router routes each request to the best-suited squad and squads can
	// hand control back. The default-squad runner is still passed for
	// back-compat with examples that build a bare runner.
	agentOpts := agent.Options{
		AppName:          opts.appName,
		ConfigPath:       opts.configPath,
		ConfigPathStrict: opts.configPath != "",
		DebugLogging:     opts.debug,
	}
	infra, err := agent.BuildInfrastructure(ctx, agentOpts)
	if err != nil {
		return err
	}
	defer infra.Close()
	// MCP OAuth sign-ins complete through a loopback listener; the URL is
	// printed on stderr and the browser opened when possible.
	defer cli.InstallOAuth(infra.MCPPool, os.Stderr)()
	// Skills over MCP: one user, the "" owner (set in BuildInfrastructure).
	// Started once the instance is built (its servers are in the pool then);
	// closed before InstallOAuth's uninstall.
	defer infra.MCPSkills.Close()
	checkPermissionModeFlag(opts, infra.PermModes)
	installGeneralMCPBindings()
	if agentOpts.Repo == "" {
		agentOpts.Repo = infra.Repo
	}
	if agentOpts.AppName == "" {
		agentOpts.AppName = infra.AppName
	}
	inst, err := agent.BuildInstance(ctx, infra, agentOpts, 1)
	if err != nil {
		return err
	}
	manager := agent.NewManager(infra, inst)
	defer manager.Close()
	infra.MCPSkills.Start(ctx)
	defer infra.MCPSkills.Close() // also before manager.Close releases the pool (idempotent)

	r, err := runner.New(inst.RunnerConfig)
	if err != nil {
		return fmt.Errorf("cli runner: %w", err)
	}

	prompt := strings.TrimSpace(strings.Join(promptArgs, " "))

	if infra.Bus != nil {
		infra.Bus.Emit(events.EventSessionStart, map[string]any{})
		defer infra.Bus.Emit(events.EventSessionEnd, map[string]any{})
	}

	// New CLI sessions start on the start squad (agents.json start_squad), else
	// the Omnis router squad when routing is enabled;
	// otherwise the default squad.
	squad := agent.DefaultSquadName
	if rs := manager.StartSquad(); rs != "" {
		squad = rs
	}

	return cli.Run(ctx, cli.Config{
		Runner:          r,
		Manager:         manager,
		Squad:           squad,
		Bus:             infra.Bus,
		AskUserRegistry: infra.AskUserRegistry,
		BgQueues:        infra.BgQueues,
		SteerStore:      infra.SteerStore,
		PermModes:       infra.PermModes,
		PermissionMode:  opts.permissionMode,
		Budget:          infra.Budget,
		TimeLimit:       inst.Settings.TurnBudget.MaxDuration,
		Scheduler:       infra.Scheduler,
		GoalStore:       infra.GoalStore,
		AppName:         inst.RunnerConfig.AppName,
		Prompt:          prompt,
	})
}

// runTUI launches the tview chat UI in multi-session mode, mirroring
// the web UI's session-sidebar + squad-aware chat behaviour. It builds
// the same Infrastructure+Manager combo the HTTP server uses so the
// TUI and server share session storage and skills.
func runTUI(ctx context.Context, opts options) error {
	agentOpts := agent.Options{
		AppName:          opts.appName,
		ConfigPath:       opts.configPath,
		ConfigPathStrict: opts.configPath != "",
		DebugLogging:     opts.debug,
	}
	infra, err := agent.BuildInfrastructure(ctx, agentOpts)
	if err != nil {
		return err
	}
	defer infra.Close()
	// MCP OAuth sign-ins: the browser is opened and the URL is shown in the
	// chat pane (tview owns the terminal, so nothing goes to stderr).
	oauthSink := &tui.LineSink{}
	defer cli.InstallOAuth(infra.MCPPool, oauthSink)()
	// Skills over MCP: one user, the "" owner (set in BuildInfrastructure).
	// Started once the instance is built (its servers are in the pool then);
	// closed before InstallOAuth's uninstall.
	defer infra.MCPSkills.Close()
	checkPermissionModeFlag(opts, infra.PermModes)
	installGeneralMCPBindings()
	if agentOpts.Repo == "" {
		agentOpts.Repo = infra.Repo
	}
	if agentOpts.AppName == "" {
		agentOpts.AppName = infra.AppName
	}
	inst, err := agent.BuildInstance(ctx, infra, agentOpts, 1)
	if err != nil {
		return err
	}
	manager := agent.NewManager(infra, inst)
	defer manager.Close()
	infra.MCPSkills.Start(ctx)
	defer infra.MCPSkills.Close() // also before manager.Close releases the pool (idempotent)

	registry := sessions.NewRegistry()

	subAgentNames := make([]string, 0, len(inst.SubAgents))
	for name := range inst.SubAgents {
		subAgentNames = append(subAgentNames, name)
	}
	sort.Strings(subAgentNames)

	if infra.Bus != nil {
		infra.Bus.Emit(events.EventSessionStart, map[string]any{})
		defer infra.Bus.Emit(events.EventSessionEnd, map[string]any{})
	}

	leaderCfg := inst.LeaderCfg
	return tui.Run(ctx, tui.Config{
		OAuthSink:                         oauthSink,
		Manager:                           manager,
		Sessions:                          registry,
		Bus:                               infra.Bus,
		AskUserRegistry:                   infra.AskUserRegistry,
		AppName:                           inst.RunnerConfig.AppName,
		SubAgentNames:                     subAgentNames,
		RegisterSession:                   infra.RegisterSession,
		UnregisterSession:                 infra.UnregisterSession,
		WatchMailbox:                      infra.WatchMailbox,
		BgQueues:                          infra.BgQueues,
		SteerStore:                        infra.SteerStore,
		PermModes:                         infra.PermModes,
		PermissionMode:                    opts.permissionMode,
		Budget:                            infra.Budget,
		TimeLimit:                         inst.Settings.TurnBudget.MaxDuration,
		Scheduler:                         infra.Scheduler,
		GoalStore:                         infra.GoalStore,
		AgentOptions:                      agentOpts,
		InputTokenPricePerMillion:         leaderCfg.InputTokenPricePerMillion,
		OutputTokenPricePerMillion:        leaderCfg.OutputTokenPricePerMillion,
		CachedInputTokenPricePerMillion:   leaderCfg.CachedInputTokenPricePerMillion,
		CacheCreationTokenPricePerMillion: leaderCfg.CacheCreationTokenPricePerMillion,
	})
}

// buildAgent assembles the lead agent from the user-supplied options.
// Shared between the CLI and TUI subcommands.
func buildAgent(ctx context.Context, opts options) (*agent.AgentResult, error) {
	return agent.NewAgent(ctx, agent.Options{
		AppName:          opts.appName,
		ConfigPath:       opts.configPath,
		ConfigPathStrict: opts.configPath != "",
		DebugLogging:     opts.debug,
	})
}

// runImportAgent parses a Claude Code sub-agent file (markdown or JSON) and
// installs it into the local agents registry. Pass "-" to read from stdin.
//
// Usage: omnis import-agent [--enable] <file.md|file.json|->
func runImportAgent(args []string) error {
	fs := flag.NewFlagSet("import-agent", flag.ContinueOnError)
	enable := fs.Bool("enable", false, "Add the imported agent(s) to config/agents.json so they load on next run")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: omnis import-agent [--enable] <file.md|file.json|->\n\nReads a Claude Code sub-agent definition and installs it into the local\nagents registry ($OMNIS_HOME/registry/agents/<name>/).\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		fs.Usage()
		return fmt.Errorf("file argument is required (use - for stdin)")
	}

	var content []byte
	src := fs.Arg(0)
	if src == "-" {
		var err error
		content, err = io.ReadAll(os.Stdin)
		if err != nil {
			return fmt.Errorf("read stdin: %w", err)
		}
	} else {
		var err error
		content, err = os.ReadFile(src)
		if err != nil {
			return fmt.Errorf("read %s: %w", src, err)
		}
	}

	defs, err := claudeformat.Parse(content)
	if err != nil {
		return fmt.Errorf("parse: %w", err)
	}

	agentsRegistryDir := paths.AgentsRegistryWriteDir()
	for _, def := range defs {
		if !registries.SkillNameRe.MatchString(def.Name) {
			return fmt.Errorf("agent name %q is not valid (must be lowercase kebab-case)", def.Name)
		}
		if err := claudeformat.InstallAgent(def, agentsRegistryDir); err != nil {
			return fmt.Errorf("install %s: %w", def.Name, err)
		}
		fmt.Printf("installed agent %q → %s/%s/\n", def.Name, agentsRegistryDir, def.Name)

		if *enable {
			configRead := paths.FindConfig("agents.json")
			configWrite := filepath.Join(paths.ConfigWriteDir(), "agents.json")
			if err := appendAgentNameToConfig(configRead, configWrite, def.Name); err != nil {
				fmt.Fprintf(os.Stderr, "warning: could not enable %q in agents.json: %v\n", def.Name, err)
			} else {
				fmt.Printf("enabled agent %q in %s\n", def.Name, configWrite)
			}
		}
	}
	return nil
}

// appendAgentNameToConfig appends name to the agents list in the JSON config
// at readPath and writes the result to writePath.
func appendAgentNameToConfig(readPath, writePath, name string) error {
	data, err := os.ReadFile(readPath)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	var cfg map[string]any
	if len(data) > 0 {
		if err := json.Unmarshal(data, &cfg); err != nil {
			return err
		}
	}
	if cfg == nil {
		cfg = map[string]any{}
	}
	rawAgents, _ := cfg["agents"].([]any)
	for _, item := range rawAgents {
		if s, ok := item.(string); ok && strings.EqualFold(strings.TrimSpace(s), name) {
			return nil // already present
		}
	}
	cfg["agents"] = append(rawAgents, name)
	out, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')
	if err := os.MkdirAll(filepath.Dir(writePath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(writePath, out, 0o644)
}

// checkPermissionModeFlag rejects an invalid --permission-mode (or
// bypassPermissions while bypass is disabled) before any session starts.
func checkPermissionModeFlag(opts options, store *permissions.ModeStore) {
	if opts.permissionMode == "" {
		return
	}
	if _, err := cli.ValidatePermissionModeFlag(opts.permissionMode, store.BypassDisabled()); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(2)
	}
}

// installGeneralMCPBindings makes CLI/TUI sessions (all in General) use
// General's MCP environment bindings from the shared collections.json.
func installGeneralMCPBindings() {
	agent.SetMCPBindingResolver(func(string) map[string]string {
		return sessions.CollectionsIn(paths.ConfigWriteDir()).MCPEnvironments("")
	})
	agent.SetCollectionServersResolver(func(string) []string {
		return sessions.CollectionsIn(paths.ConfigWriteDir()).MCPServers("")
	})
}
