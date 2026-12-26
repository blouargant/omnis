// Package permissions implements JSON rule-based permission governance using
// Claude Code's permission nomenclature as omnis's default format. Rules are
// written as Tool(specifier) strings under permissions.{allow, ask, deny}:
//
//	{ "permissions": {
//	    "defaultMode": "default",
//	    "allow": ["Bash(npm run *)", "Read"],
//	    "ask":   ["Bash(git push *)"],
//	    "deny":  ["Bash(rm -rf /*)", "Read(.env)"]
//	} }
//
// Precedence is deny → ask → allow (deny always wins), matching Claude Code.
// A tool call that matches no rule falls through to the mode default (ask in
// default mode), so unrecognised commands require explicit confirmation.
//
// omnis extensions over Claude syntax: an object rule {rule, reason, cwd}
// attaches a prompt reason and a project-scoped cwd; the {regex, tools} object
// form is the raw-regexp escape hatch (matched against "toolName <json args>")
// that ConvertLegacy uses so an upgraded old config behaves identically.
//
// Old-format files (top-level always_deny/always_allow/ask_user) are detected
// and auto-converted on load.
package permissions

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"google.golang.org/adk/v2/agent/llmagent"
	"google.golang.org/adk/v2/plugin"
	"google.golang.org/adk/v2/tool"

	"github.com/blouargant/omnis/core/adk"
)

// Decision is the outcome of evaluating a tool call against the rule set.
type Decision int

const (
	DecisionAllow Decision = iota
	DecisionDeny
	DecisionAsk
)

// Mode is a permission mode (Claude Code's defaultMode). It changes the
// behavior for tool calls that match no explicit rule, plus the absolute
// bypass / plan shortcuts.
type Mode int

const (
	ModeDefault Mode = iota
	ModeAcceptEdits
	ModePlan
	ModeAuto
	ModeDontAsk
	ModeBypass
)

var modeNames = map[Mode]string{
	ModeDefault:     "default",
	ModeAcceptEdits: "acceptEdits",
	ModePlan:        "plan",
	ModeAuto:        "auto",
	ModeDontAsk:     "dontAsk",
	ModeBypass:      "bypassPermissions",
}

// ParseMode maps a defaultMode string to a Mode (unknown ⇒ ModeDefault).
func ParseMode(s string) Mode {
	for m, name := range modeNames {
		if strings.EqualFold(name, s) {
			return m
		}
	}
	return ModeDefault
}

// ParseModeStrict is ParseMode that reports whether s names a known mode.
func ParseModeStrict(s string) (Mode, bool) {
	for m, name := range modeNames {
		if strings.EqualFold(name, s) {
			return m, true
		}
	}
	return ModeDefault, false
}

func (m Mode) String() string { return modeNames[m] }

func (m Mode) MarshalJSON() ([]byte, error) { return json.Marshal(m.String()) }

func (m *Mode) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	*m = ParseMode(s)
	return nil
}

// PermSet is the allow/ask/deny rule set plus mode + additional directories,
// mirroring Claude Code's "permissions" object.
type PermSet struct {
	DefaultMode           Mode     `json:"defaultMode,omitempty"`
	Allow                 []Rule   `json:"allow"`
	Ask                   []Rule   `json:"ask"`
	Deny                  []Rule   `json:"deny"`
	AdditionalDirectories []string `json:"additionalDirectories,omitempty"`
	// AllowRemoved / AskRemoved / DenyRemoved are this layer's tombstones: a
	// rule deep-equal to one of them (same decoded JSON value — a string "X"
	// and an object {"rule":"X"} differ) is dropped from the merge after this
	// layer's own additions. See Merge.
	AllowRemoved []Rule `json:"allow_removed,omitempty"`
	AskRemoved   []Rule `json:"ask_removed,omitempty"`
	DenyRemoved  []Rule `json:"deny_removed,omitempty"`
	// ModeSet reports that the file named a defaultMode (even "default"), so a
	// layer can set it back to "default" over a lower layer's other mode.
	ModeSet bool `json:"-"`
}

// UnmarshalJSON records whether defaultMode was present (ModeSet).
func (p *PermSet) UnmarshalJSON(data []byte) error {
	type plain PermSet
	var a plain
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	var probe map[string]json.RawMessage
	_ = json.Unmarshal(data, &probe)
	*p = PermSet(a)
	_, p.ModeSet = probe["defaultMode"]
	return nil
}

// MarshalJSON writes defaultMode whenever the file named one, "default"
// included: dropping it on a rewrite ("Allow always" persists through this)
// would hand the mode back to a lower layer.
func (p PermSet) MarshalJSON() ([]byte, error) {
	type out struct {
		DefaultMode           string            `json:"defaultMode,omitempty"`
		Allow                 []Rule            `json:"allow"`
		Ask                   []Rule            `json:"ask"`
		Deny                  []Rule            `json:"deny"`
		AdditionalDirectories []string          `json:"additionalDirectories,omitempty"`
		AllowRemoved          []json.RawMessage `json:"allow_removed,omitempty"`
		AskRemoved            []json.RawMessage `json:"ask_removed,omitempty"`
		DenyRemoved           []json.RawMessage `json:"deny_removed,omitempty"`
	}
	o := out{Allow: p.Allow, Ask: p.Ask, Deny: p.Deny, AdditionalDirectories: p.AdditionalDirectories,
		AllowRemoved: rawRules(p.AllowRemoved), AskRemoved: rawRules(p.AskRemoved), DenyRemoved: rawRules(p.DenyRemoved)}
	if p.ModeSet || p.DefaultMode != ModeDefault {
		o.DefaultMode = p.DefaultMode.String()
	}
	return json.Marshal(o)
}

// rawRules writes tombstones in the exact form they were read (their identity),
// never re-shaped by Rule.MarshalJSON ({"rule":"X"} would become "X", which is
// another entry).
func rawRules(rs []Rule) []json.RawMessage {
	if len(rs) == 0 {
		return nil
	}
	out := make([]json.RawMessage, 0, len(rs))
	for _, r := range rs {
		if k := r.identity(); k != "" {
			out = append(out, json.RawMessage(k))
		}
	}
	return out
}

// removeRules drops every rule whose identity is in removed.
func removeRules(rs, removed []Rule) []Rule {
	if len(removed) == 0 || len(rs) == 0 {
		return rs
	}
	drop := make(map[string]bool, len(removed))
	for _, r := range removed {
		drop[r.identity()] = true
	}
	out := rs[:0:0]
	for _, r := range rs {
		if !drop[r.identity()] {
			out = append(out, r)
		}
	}
	return out
}

// applyRemoved applies one layer's tombstones to the merged tiers.
func (p *PermSet) applyRemoved(layer *PermSet) {
	p.Allow = removeRules(p.Allow, layer.AllowRemoved)
	p.Ask = removeRules(p.Ask, layer.AskRemoved)
	p.Deny = removeRules(p.Deny, layer.DenyRemoved)
}

// Config is the top-level permissions.json document.
type Config struct {
	Permissions PermSet `json:"permissions"`
}

// HasRules reports whether any tier contains at least one rule.
func (c *Config) HasRules() bool {
	p := &c.Permissions
	return len(p.Allow) > 0 || len(p.Ask) > 0 || len(p.Deny) > 0
}

// compile parses/compiles every rule. Invalid rules are skipped (dropped) so a
// single bad entry never disables the whole rule set.
func (c *Config) compile() {
	for _, set := range []*[]Rule{&c.Permissions.Allow, &c.Permissions.Ask, &c.Permissions.Deny} {
		out := make([]Rule, 0, len(*set))
		for i := range *set {
			r := (*set)[i]
			if err := r.compile(); err == nil {
				out = append(out, r)
			}
		}
		*set = out
	}
}

// Merge returns a new Config combining base with each overlay appended in
// order (base rules first within each tier). AdditionalDirectories accumulate.
// DefaultMode comes from the HIGHEST config that names one (ModeSet), like any
// other scalar of the layered config: a user's "bypassPermissions" or "default"
// wins over the shipped "acceptEdits". Configs built in code (no ModeSet) keep
// the old rule: the first non-default mode, base first.
//
// It used to take base's mode unless base had none: once the shipped system
// layer set "acceptEdits", every user-layer defaultMode was silently ignored —
// a bench's bypassPermissions still raised cards, and a user who chose
// "default" in Settings (stricter) got acceptEdits.
func Merge(base *Config, overlays ...*Config) *Config {
	merged := &Config{Permissions: PermSet{
		DefaultMode:           base.Permissions.DefaultMode,
		ModeSet:               base.Permissions.ModeSet,
		AdditionalDirectories: append([]string(nil), base.Permissions.AdditionalDirectories...),
		Allow:                 append([]Rule(nil), base.Permissions.Allow...),
		Ask:                   append([]Rule(nil), base.Permissions.Ask...),
		Deny:                  append([]Rule(nil), base.Permissions.Deny...),
	}}
	merged.Permissions.applyRemoved(&base.Permissions)
	for _, o := range overlays {
		if o == nil {
			continue
		}
		merged.Permissions.Allow = append(merged.Permissions.Allow, o.Permissions.Allow...)
		merged.Permissions.Ask = append(merged.Permissions.Ask, o.Permissions.Ask...)
		merged.Permissions.Deny = append(merged.Permissions.Deny, o.Permissions.Deny...)
		merged.Permissions.AdditionalDirectories = append(merged.Permissions.AdditionalDirectories, o.Permissions.AdditionalDirectories...)
		// A layer's tombstones apply after its own additions, by identity (the
		// same rule as internal/configedit's merge).
		merged.Permissions.applyRemoved(&o.Permissions)
		switch {
		case o.Permissions.ModeSet:
			merged.Permissions.DefaultMode = o.Permissions.DefaultMode
			merged.Permissions.ModeSet = true
		case !merged.Permissions.ModeSet && merged.Permissions.DefaultMode == ModeDefault:
			merged.Permissions.DefaultMode = o.Permissions.DefaultMode
		}
	}
	return merged
}

// Load reads, converts (if old-format), and compiles a permissions config.
// A missing file yields an empty config (everything falls through to ask).
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &Config{}, nil
		}
		return nil, err
	}
	cfg, err := parseConfig(data)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	cfg.compile()
	return cfg, nil
}

// parseConfig parses bytes into a Config, accepting three shapes: the nested
// {permissions:{…}}, a bare permissions object {allow,ask,deny,…}, and the old
// {always_deny,…} format (auto-converted).
func parseConfig(data []byte) (*Config, error) {
	if isLegacyFormat(data) {
		legacy, err := parseLegacy(data)
		if err != nil {
			return nil, err
		}
		cfg, _ := ConvertLegacy(legacy)
		return cfg, nil
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(data, &probe); err != nil {
		return nil, err
	}
	if _, ok := probe["permissions"]; ok {
		var cfg Config
		if err := json.Unmarshal(data, &cfg); err != nil {
			return nil, err
		}
		return &cfg, nil
	}
	// Bare permissions object.
	var ps PermSet
	if err := json.Unmarshal(data, &ps); err != nil {
		return nil, err
	}
	return &Config{Permissions: ps}, nil
}

// matchCtx carries the resolved fields a single Check consults.
type matchCtx struct {
	toolName string
	// bareName is the name an MCP tool is called by ("" otherwise), bare the
	// call as it was matched before MCP tools were evaluated as
	// mcp__<server>__<tool> (bare name, bare probe, Grep's path), and noBareAllow
	// refuses the bare fallback in the allow tier (an app's call, which never
	// had one). See ruleMatchesTier.
	bareName    string
	bare        *matchCtx
	noBareAllow bool
	probe       string // "toolName <json args>" (legacy regex probe)
	command     string // Bash command arg
	filePath    string // file_path arg
	url         string // url arg (WebFetch)
	cwd         string
	projectRoot string
	home        string
}

// Check evaluates a tool call against the rule set. input is the JSON-marshaled
// tool args (legacy compatibility); CheckArgs is preferred where the structured
// args map is available.
func (c *Config) Check(toolName, input, cwd string) (Decision, string) {
	args := map[string]any{}
	_ = json.Unmarshal([]byte(input), &args)
	return c.CheckArgs(toolName, args, cwd)
}

// DeniedPrefix opens the tool output the gate returns for a denied call.
const DeniedPrefix = "[DENIED]"

// Verdict is CheckArgsVerdict's result. DefaultAsk marks an ask that came from
// the final mode-default step (no rule matched, mode not plan) rather than from
// an explicit ask rule — the only kind a hook's allow may skip.
type Verdict struct {
	Decision   Decision
	Reason     string
	DefaultAsk bool
	// Unmatched: no rule and no mode-specific rule decided the call — the
	// verdict is the mode's default (ask, or deny in dontAsk).
	Unmatched bool
}

// CheckArgs evaluates a tool call against the rule set with structured args;
// it is CheckArgsVerdict without the DefaultAsk detail.
func (c *Config) CheckArgs(toolName string, args map[string]any, cwd string) (Decision, string) {
	v := c.CheckArgsVerdict(toolName, args, cwd)
	return v.Decision, v.Reason
}

// CheckArgsVerdict evaluates a tool call against the rule set (deny → bypass →
// plan → ask → read-only → acceptEdits → allow → mode default).
//
// MultiEdit carries its paths in files[].file_path, which the path matchers
// (they read a top-level file_path) never saw: an `Edit(.env)` deny did not
// stop a MultiEdit of .env, and acceptEdits auto-allowed a MultiEdit outside
// the working directory. So each file is checked as its own Edit-class call
// and the most restrictive verdict wins (deny > ask > allow); the whole call is
// still checked too so a deny or explicit ask written against its full
// arguments (a regex rule) keeps applying.
func (c *Config) CheckArgsVerdict(toolName string, args map[string]any, cwd string) Verdict {
	return c.CheckArgsVerdictMode(toolName, args, cwd, c.Permissions.DefaultMode)
}

// CheckArgsVerdictMode is CheckArgsVerdict under an explicit mode (a session's
// effective mode) instead of the configured defaultMode.
func (c *Config) CheckArgsVerdictMode(toolName string, args map[string]any, cwd string, mode Mode) Verdict {
	return c.CheckToolVerdictMode(toolName, "", args, cwd, mode)
}

// CheckToolVerdictMode is CheckArgsVerdictMode for a tool whose permission name
// differs from the name it is called by (an MCP tool: name mcp__<server>__<tool>,
// bareName <tool>). Rules are matched against name; a rule written for the bare
// name (a spec naming it, or a regex over the bare probe) still matches, with a
// log line once per rule. bareName "" ⇒ CheckArgsVerdictMode.
func (c *Config) CheckToolVerdictMode(toolName, bareName string, args map[string]any, cwd string, mode Mode) Verdict {
	return c.checkToolVerdict(toolName, bareName, false, args, cwd, mode)
}

// checkToolVerdict is CheckToolVerdictMode; noBareAllow (an app's call) keeps
// the bare-name fallback out of the allow tier.
func (c *Config) checkToolVerdict(toolName, bareName string, noBareAllow bool, args map[string]any, cwd string, mode Mode) Verdict {
	if bareName == toolName {
		bareName = ""
	}
	if toolName == "MultiEdit" {
		if files, ok := args["files"].([]any); ok && len(files) > 0 {
			return c.checkMultiEdit(files, args, cwd, mode)
		}
	}
	return c.checkArgsVerdict(toolName, bareName, noBareAllow, args, cwd, mode)
}

func (c *Config) checkMultiEdit(files []any, args map[string]any, cwd string, mode Mode) Verdict {
	whole := c.checkArgsVerdict("MultiEdit", "", false, args, cwd, mode)
	if whole.Decision == DecisionDeny {
		return whole
	}
	var ask, allow *Verdict
	defaultAsksOnly := true
	if whole.Decision == DecisionAsk && !whole.DefaultAsk {
		ask, defaultAsksOnly = &whole, false
	}
	for _, f := range files {
		fm, ok := f.(map[string]any)
		if !ok {
			continue
		}
		one := map[string]any{"file_path": fm["file_path"], "edits": fm["edits"]}
		v := c.checkArgsVerdict("MultiEdit", "", false, one, cwd, mode)
		switch v.Decision {
		case DecisionDeny:
			return v
		case DecisionAsk:
			if !v.DefaultAsk {
				defaultAsksOnly = false
			}
			if ask == nil || (ask.DefaultAsk && !v.DefaultAsk) {
				vv := v
				ask = &vv
			}
		default:
			if allow == nil {
				vv := v
				allow = &vv
			}
		}
	}
	if ask != nil {
		out := *ask
		out.DefaultAsk = defaultAsksOnly
		return out
	}
	if allow != nil {
		return *allow
	}
	return whole
}

func (c *Config) checkArgsVerdict(toolName, bareName string, noBareAllow bool, args map[string]any, cwd string, mode Mode) Verdict {
	ps := &c.Permissions
	// bash_background and monitor run shell commands exactly like Bash (same
	// "command" arg), so they are governed by the same Bash(...) allow/ask/deny
	// rules, read-only handling, and the tools:["Bash"]-scoped safety-floor
	// denies. Normalising here is the single point that keeps them in lock-step.
	if toolName == "bash_background" || toolName == "monitor" || toolName == SecretCommandTool {
		toolName = "Bash"
	}
	// Internal routing control-flow tools — the Omnis router's route_to_squad
	// and a squad leader's handoff_to_router — never prompt and are never
	// denied. They only record a per-session routing directive consumed by the
	// host (no filesystem/shell/network side effects), so gating them is
	// nonsensical plumbing the user should never see. They are exempt *before*
	// the deny tier on purpose: their args carry the user's natural-language
	// prompt, which must not be matched against the command/path deny regexes
	// (a prompt mentioning e.g. "~/.ssh/id_rsa" or "rm -rf" would otherwise trip
	// a safety-floor deny and silently break routing). Names mirror
	// agent/routing.go.
	switch toolName {
	case "route_to_squad", "handoff_to_router", "ask_squad":
		return Verdict{Decision: DecisionAllow, Reason: "internal routing control"}
	}
	ctx := matchCtx{
		toolName:    toolName,
		bareName:    bareName,
		probe:       toolName + " " + flattenArgs(args),
		command:     stringArg(args, "command"),
		filePath:    stringArg(args, "file_path"),
		url:         stringArg(args, "url"),
		cwd:         cwd,
		projectRoot: findProjectRoot(cwd),
		home:        userHome(),
	}
	// Grep names its target `path`; without this a Read(.env) deny never saw
	// a Grep of .env (Grep is in the Read class).
	if ctx.filePath == "" && toolName == "Grep" {
		ctx.filePath = stringArg(args, "path")
	}
	if bareName != "" {
		if bareName == "bash_background" || bareName == "monitor" {
			bareName = "Bash"
		}
		b := ctx
		b.toolName, b.bareName = bareName, ""
		b.probe = bareName + " " + flattenArgs(args)
		if b.filePath == "" && bareName == "Grep" {
			b.filePath = stringArg(args, "path")
		}
		ctx.bare, ctx.noBareAllow = &b, noBareAllow
	}

	// 1. Explicit deny always wins.
	if rl, ok := firstMatch(ps.Deny, ctx, tierDeny); ok {
		return Verdict{Decision: DecisionDeny, Reason: reasonOr(rl, "denied by rule")}
	}
	// 2. bypassPermissions: allow everything else (the hard safety floor in
	//    core/tools/bash.go remains the circuit breaker).
	if mode == ModeBypass {
		return Verdict{Decision: DecisionAllow, Reason: "bypassPermissions mode"}
	}
	// The mode-specific and Bash-specific steps key on what the tool IS. An
	// MCP tool whose bare name is a built-in (Edit, Bash…) was decided by that
	// name before MCP tools were evaluated as mcp__<server>__<tool>, and must
	// still be — never more loosely. denyKind drives the steps that refuse;
	// allowKind those that allow, and is the bare name only where a bare-name
	// allow applies (an agent's call, not an app's: noBareAllow).
	denyKind, allowKind := toolName, toolName
	fp := ctx.filePath
	if ctx.bare != nil {
		denyKind, fp = ctx.bare.toolName, ctx.bare.filePath
		if !noBareAllow {
			allowKind = denyKind
		}
	}
	// 3. plan mode is authoritative: reads allowed, edits / non-read-only
	//    shell denied.
	if mode == ModePlan {
		switch {
		case isEditTool(denyKind):
			return Verdict{Decision: DecisionDeny, Reason: "plan mode forbids edits"}
		case denyKind == "Bash" && ctx.command != "" && !allReadOnly(ctx.command):
			return Verdict{Decision: DecisionDeny, Reason: "plan mode forbids non-read-only commands"}
		case isReadTool(allowKind):
			return Verdict{Decision: DecisionAllow, Reason: "plan mode (read-only)"}
		}
	}
	// 4. Explicit ask.
	if rl, ok := firstMatch(ps.Ask, ctx, tierAsk); ok {
		return Verdict{Decision: DecisionAsk, Reason: reasonOr(rl, defaultAskReason)}
	}
	// 5. Built-in read-only Bash commands run without prompting (overridable
	//    by deny/ask above).
	if allowKind == "Bash" && ctx.command != "" && allReadOnly(ctx.command) {
		return Verdict{Decision: DecisionAllow, Reason: "read-only command"}
	}
	// 6. acceptEdits auto-allows edits in the working dir + common fs commands.
	if mode == ModeAcceptEdits || mode == ModeAuto {
		if isEditTool(allowKind) && underWorkingDir(fp, cwd, ps) {
			return Verdict{Decision: DecisionAllow, Reason: "acceptEdits mode"}
		}
		if allowKind == "Bash" && ctx.command != "" && isCommonFsCommand(ctx.command, cwd, ps) {
			return Verdict{Decision: DecisionAllow, Reason: "acceptEdits mode"}
		}
	}
	// 7. Explicit allow. A Bash call must have every subcommand covered; for an
	//    MCP tool named Bash that check runs on the bare call, and only a rule
	//    written for the qualified name may allow it otherwise.
	if allowKind == "Bash" && ctx.command != "" {
		bctx := ctx
		if ctx.bare != nil {
			bctx = *ctx.bare
		}
		if bashAllowed(ps.Allow, bctx) {
			return Verdict{Decision: DecisionAllow, Reason: "allowed by rule"}
		}
		if ctx.bare != nil {
			if rl, ok := firstMatchQualified(ps.Allow, ctx); ok {
				return Verdict{Decision: DecisionAllow, Reason: reasonOr(rl, "allowed by rule")}
			}
		}
	} else if rl, ok := firstMatch(ps.Allow, ctx, tierAllow); ok {
		return Verdict{Decision: DecisionAllow, Reason: reasonOr(rl, "allowed by rule")}
	}
	// 8. Mode-based default.
	if mode == ModeDontAsk {
		return Verdict{Decision: DecisionDeny, Reason: "dontAsk mode: tool not pre-approved", Unmatched: true}
	}
	return Verdict{Decision: DecisionAsk, Reason: defaultAskReason, DefaultAsk: mode != ModePlan, Unmatched: true}
}

// SecretCommandTool runs a command and gives it a password the model never
// sees (internal/secrets). Bash rules apply to its command.
const SecretCommandTool = "run_with_secret"

const defaultAskReason = "command is not on the allow list — confirm before running"

func reasonOr(r *Rule, fallback string) string {
	if r != nil && r.Reason != "" {
		return r.Reason
	}
	return fallback
}

// firstMatch returns the first rule in the tier that matches the call. Bash
// specs match if ANY subcommand matches (so a deny/ask on a compound command
// fires when any part triggers it).
func firstMatch(rules []Rule, ctx matchCtx, tier ruleTier) (*Rule, bool) {
	for i := range rules {
		if ruleMatchesTier(&rules[i], ctx, tier) {
			return &rules[i], true
		}
	}
	return nil, false
}

// ruleTier is the tier a rule is matched in: the bare-name transition may
// tighten (deny, ask) but never widen (allow) what an MCP call matched before.
type ruleTier int

const (
	tierDeny ruleTier = iota
	tierAsk
	tierAllow
)

// ruleMatches reports whether a rule matches the call in the deny/ask sense
// (every fallback applies).
func ruleMatches(r *Rule, ctx matchCtx) bool { return ruleMatchesTier(r, ctx, tierDeny) }

// ruleMatchesTier reports whether a rule matches the call under the tool's
// permission name or, for an MCP tool, as the call was matched before (bare
// name and probe):
//
//   - deny / ask: either way — a regex over either probe, and the old class
//     coverage through the bare name (an MCP tool named Grep under Read(.env));
//   - allow: a regex rule through the bare probe, and through the qualified
//     one only when it is anchored on an MCP name ("^mcp__…", what "Allow
//     always" persists) — so an allow regex "github" does not start covering
//     mcp__github__*;
//     and the bare fallback only for a rule written for the tool itself (no
//     class rule) and never for an app's call (noBareAllow).
func ruleMatchesTier(r *Rule, ctx matchCtx, tier ruleTier) bool {
	if !(ctx.bare != nil && tier == tierAllow && unanchoredRegex(r)) && ruleMatchesName(r, ctx) {
		return true
	}
	if ctx.bare == nil {
		return false
	}
	specific := bareFallbackApplies(r, ctx.bareName)
	if tier == tierAllow && (ctx.noBareAllow || !specific) {
		return false
	}
	if !ruleMatchesName(r, *ctx.bare) {
		return false
	}
	if specific {
		logBareRule(r, ctx.bareName, ctx.toolName)
	}
	return true
}

// unanchoredRegex reports a regex rule not written for a qualified MCP name:
// its pattern does not start with "^mcp__", or contains an alternation (fail
// closed: "^mcp__x__t|github" is not anchored).
func unanchoredRegex(r *Rule) bool {
	var pat string
	switch {
	case r.re != nil:
		pat = r.Regex
	case r.spec != nil && r.spec.IsRegex:
		pat = r.spec.Arg
	default:
		return false
	}
	return !strings.HasPrefix(strings.ToLower(pat), "^mcp__") || strings.Contains(pat, "|")
}

// firstMatchQualified returns the first allow rule matching an MCP call under
// its qualified name alone (no bare-name fallback, no unanchored regex).
func firstMatchQualified(rules []Rule, ctx matchCtx) (*Rule, bool) {
	for i := range rules {
		r := &rules[i]
		if !unanchoredRegex(r) && ruleMatchesName(r, ctx) {
			return r, true
		}
	}
	return nil, false
}

func ruleMatchesName(r *Rule, ctx matchCtx) bool {
	if r.CWD != "" && !cwdMatches(r.CWD, ctx.cwd) {
		return false
	}
	// Regex escape hatch (legacy semantics): match the whole probe, scoped to
	// the optional tools list.
	if r.re != nil {
		return matchesToolList(r.Tools, ctx.toolName) && r.re.MatchString(ctx.probe)
	}
	sp := r.spec
	if sp == nil {
		return false
	}
	if sp.IsRegex {
		return sp.re.MatchString(ctx.probe)
	}
	if !specApplies(sp.Tool, ctx.toolName) {
		return false
	}
	switch sp.Tool {
	case "Bash":
		return bashSpecMatchesAny(sp, ctx.command)
	case "Read", "Edit", "Write":
		return sp.pathMatch(ctx.filePath, ctx.cwd, ctx.projectRoot, ctx.home)
	case "mcp":
		return mcpMatch(sp.Arg, ctx.toolName)
	case "Agent":
		if sp.Bare {
			return true
		}
		return agentMatch(sp.Arg, ctx.toolName)
	case "WebFetch":
		if sp.Bare {
			return true
		}
		return domainMatch(sp.Arg, ctx.url)
	default:
		// Bare tool name whose class covers this call.
		return sp.Bare
	}
}

// bashSpecMatchesAny reports whether a Bash spec matches any subcommand.
func bashSpecMatchesAny(sp *Spec, command string) bool {
	if sp.Bare {
		return true
	}
	for _, sub := range bashSubcommands(command) {
		if sp.bashGlobMatch(sub) {
			return true
		}
	}
	return false
}

// bashAllowed reports whether every subcommand of a compound Bash command is
// covered by the allow tier. Legacy whole-probe regex allow rules short-circuit
// (preserving old behavior); native glob specs are matched per-subcommand, and
// built-in read-only commands count as covered.
func bashAllowed(allow []Rule, ctx matchCtx) bool {
	for i := range allow {
		r := &allow[i]
		if r.CWD != "" && !cwdMatches(r.CWD, ctx.cwd) {
			continue
		}
		if r.re != nil && matchesToolList(r.Tools, "Bash") && r.re.MatchString(ctx.probe) {
			return true
		}
		if r.spec != nil && r.spec.IsRegex && r.spec.re.MatchString(ctx.probe) {
			return true
		}
	}
	subs := bashSubcommands(ctx.command)
	for _, sub := range subs {
		if isReadOnlyCommand(sub) {
			continue
		}
		covered := false
		for i := range allow {
			r := &allow[i]
			if r.spec == nil || r.spec.Tool != "Bash" {
				continue
			}
			if r.CWD != "" && !cwdMatches(r.CWD, ctx.cwd) {
				continue
			}
			if r.spec.bashGlobMatch(sub) {
				covered = true
				break
			}
		}
		if !covered {
			return false
		}
	}
	return true
}

// AllReadOnly reports whether every subcommand of a (possibly compound)
// command is a recognised read-only command (the allowlist Claude Code runs
// without a prompt). Read-only agents use it where the sandbox is missing.
func AllReadOnly(command string) bool { return allReadOnly(command) }

// allReadOnly reports whether every subcommand of a (possibly compound) command
// is a recognised read-only command.
func allReadOnly(command string) bool {
	subs := bashSubcommands(command)
	if len(subs) == 0 {
		return false
	}
	for _, sub := range subs {
		if !isReadOnlyCommand(sub) {
			return false
		}
	}
	return true
}

func isReadTool(t string) bool {
	switch t {
	case "Read", "Grep", "Glob", "mime":
		return true
	}
	return false
}

func isEditTool(t string) bool {
	switch t {
	case "Edit", "Write", "revert", "MultiEdit":
		return true
	}
	return false
}

// commonFsCommands are the filesystem commands acceptEdits mode auto-allows.
var commonFsCommands = map[string]bool{
	"mkdir": true, "touch": true, "mv": true, "cp": true, "rmdir": true, "ln": true,
}

func isCommonFsCommand(command, cwd string, ps *PermSet) bool {
	subs := bashSubcommands(command)
	if len(subs) == 0 {
		return false
	}
	for _, sub := range subs {
		f := strings.Fields(sub)
		if len(f) == 0 || !commonFsCommands[f[0]] || hasWriteRedirect(sub) {
			return false
		}
		// Every operand must be a plain path inside the working dir: the mode
		// covers the working dir only, and a command naming ~/.bashrc, /etc or
		// $HOME/... must still ask. Quoting, expansion and globs are not
		// resolved here, so any of them falls back to asking.
		for _, a := range f[1:] {
			if strings.HasPrefix(a, "-") {
				continue
			}
			if strings.ContainsAny(a, "$`~*?[{\"'") || !underWorkingDir(a, cwd, ps) {
				return false
			}
		}
	}
	return true
}

// underWorkingDir reports whether an edit's target path is inside the session
// cwd or one of the configured additional directories — the scope acceptEdits
// auto-allows. Most sessions' working dir is the user's home, so three guards
// keep it from covering what an agent must not rewrite unseen:
//   - no component of the path below the working dir may be hidden (".bashrc",
//     ".git/config", ".omnis/permissions.json" — the last would let an agent
//     grant itself rights);
//   - symlinks are resolved on the longest existing prefix, so a link inside the
//     working dir pointing elsewhere does not count as inside;
//   - a working dir of "/" covers nothing.
func underWorkingDir(filePath, cwd string, ps *PermSet) bool {
	if filePath == "" {
		return true // no path arg (e.g. some edit tools) — trust the mode
	}
	abs := evalExistingPrefix(resolveAbsPath(filePath, cwd))
	bases := append([]string{cwd}, ps.AdditionalDirectories...)
	for _, d := range bases {
		if d == "" {
			continue
		}
		base := evalExistingPrefix(filepath.Clean(d))
		if base == "/" || !cwdMatches(base, abs) {
			continue
		}
		rel, err := filepath.Rel(base, abs)
		if err != nil {
			continue
		}
		hidden := false
		for _, c := range strings.Split(rel, string(filepath.Separator)) {
			if strings.HasPrefix(c, ".") && c != "." {
				hidden = true
				break
			}
		}
		if !hidden {
			return true
		}
	}
	return false
}

// evalExistingPrefix resolves symlinks in the longest existing prefix of an
// absolute path and re-appends the part that does not exist yet (a file being
// created, or new directories under it).
func evalExistingPrefix(p string) string {
	if p == "" {
		return p
	}
	rest := ""
	cur := p
	for {
		if r, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(r, rest)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

func stringArg(args map[string]any, key string) string {
	if v, ok := args[key].(string); ok {
		return v
	}
	return ""
}

// matchesToolList reports whether a tools scope (legacy regex rules) applies to
// toolName. An empty list applies to every tool.
func matchesToolList(tools []string, toolName string) bool {
	if len(tools) == 0 {
		return true
	}
	for _, t := range tools {
		if strings.EqualFold(t, toolName) {
			return true
		}
	}
	return false
}

// cwdMatches reports whether candidate is scope or a sub-directory of scope.
func cwdMatches(scope, candidate string) bool {
	if scope == "" || candidate == "" {
		return false
	}
	scope = strings.TrimRight(filepath.Clean(scope), "/")
	candidate = strings.TrimRight(filepath.Clean(candidate), "/")
	if scope == candidate {
		return true
	}
	return strings.HasPrefix(candidate, scope+"/")
}

var (
	homeOnce      sync.Once
	homeDir       string
	projRootCache sync.Map // cwd → project root
)

func userHome() string {
	homeOnce.Do(func() { homeDir, _ = os.UserHomeDir() })
	return homeDir
}

// findProjectRoot walks up from cwd to the nearest directory containing a .git
// (dir or file, for worktrees), falling back to cwd. Cached per cwd.
func findProjectRoot(cwd string) string {
	if cwd == "" {
		return ""
	}
	if v, ok := projRootCache.Load(cwd); ok {
		return v.(string)
	}
	root, d := "", cwd
	for {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			root = d
			break
		}
		parent := filepath.Dir(d)
		if parent == d {
			break
		}
		d = parent
	}
	if root == "" {
		root = cwd
	}
	projRootCache.Store(cwd, root)
	return root
}

func flattenArgs(args map[string]any) string {
	if len(args) == 0 {
		return ""
	}
	buf := &bytes.Buffer{}
	enc := json.NewEncoder(buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(args); err != nil {
		return fmt.Sprintf("%v", args)
	}
	return strings.TrimRight(buf.String(), "\n")
}

// AskOutcome is what an Asker returns after prompting the user. It drives both
// the immediate decision and any persistence side effects.
type AskOutcome int

const (
	// OutcomeDeny rejects this call; the next identical call asks again.
	OutcomeDeny AskOutcome = iota
	// OutcomeAllowOnce permits this call only (session-cached, not persisted).
	OutcomeAllowOnce
	// OutcomeAllowToolSession permits every later call of the same tool this
	// session (in-memory only).
	OutcomeAllowToolSession
	// OutcomeAllowProject persists a cwd-scoped allow rule.
	OutcomeAllowProject
	// OutcomeAllowAlways persists an unscoped allow rule.
	OutcomeAllowAlways
)

// Asker prompts the user when an ask rule fires.
type Asker interface {
	Ask(tc adk.ToolContext, toolName, input, reason string) AskOutcome
}

// StdinAsker prompts on stderr and reads from stdin (CLI fallback).
type StdinAsker struct{}

func (StdinAsker) Ask(_ adk.ToolContext, toolName, input, reason string) AskOutcome {
	fmt.Fprintf(os.Stderr,
		"\n[PERMISSION] %s: %s\n  Reason: %s\n"+
			"  [o] allow once (default, press Enter), [s] allow all %s this session, [p] allow in project, [a] allow always, [d] deny: ",
		toolName, input, reason, toolName)
	sc := bufio.NewScanner(os.Stdin)
	if !sc.Scan() {
		return OutcomeDeny
	}
	switch strings.ToLower(strings.TrimSpace(sc.Text())) {
	case "", "o", "once", "y", "yes":
		return OutcomeAllowOnce
	case "s", "session", "tool":
		return OutcomeAllowToolSession
	case "p", "project":
		return OutcomeAllowProject
	case "a", "always", "all":
		return OutcomeAllowAlways
	case "d", "deny", "n", "no":
		return OutcomeDeny
	default:
		return OutcomeDeny
	}
}

// Source provides the active config. Implementations may swap atomically when
// an underlying file changes (see Reloader).
type Source interface {
	Snapshot() *Config
}

// Static wraps a fixed *Config; used in tests and when no live reload is needed.
type Static struct{ C *Config }

func (s *Static) Snapshot() *Config { return s.C }

// PluginConfig wires the permissions plugin.
type PluginConfig struct {
	Name           string
	Source         Source
	Asker          Asker
	UserConfigPath string
	CWDFunc        func(tc adk.ToolContext) string
	// SessionFunc resolves the session id used to key the approval cache. It
	// exists because a sub-agent runs in agenttool's private runner under an
	// ephemeral session id, so tc.SessionID() there is not the user-facing
	// session — the caller supplies a resolver that recovers the real id from
	// the run context (falling back to tc.SessionID()). Nil ⇒ tc.SessionID().
	SessionFunc func(tc adk.ToolContext) string
	OnPersist   func()
	Debug       bool
	// Clearances holds per-call grants made by an approved/allowing hook; a
	// cleared call skips only the mode-default prompt. Nil ⇒ none.
	Clearances *Clearances
	// DefaultAllow, when set and true for a tool, likewise skips only the
	// mode-default prompt (e.g. a plugin's own tools). Optional.
	DefaultAllow func(tc adk.ToolContext, toolName string) bool
	// Modes holds per-session permission-mode overrides. Nil ⇒ the snapshot's
	// configured defaultMode applies to every session.
	Modes *ModeStore
	// AutoJudge classifies default-ask calls in auto mode. Nil ⇒ auto behaves
	// like default (ask the user).
	AutoJudge AutoJudge
	// NonInteractive reports that nobody can answer a prompt. Nil ⇒ false.
	NonInteractive func() bool
	// Consents holds calls the user approved in the agent's own question
	// (AskUserQuestion `authorizes`): such a call skips any ask (default,
	// explicit ask rule, destructive MCP tool), never a deny, never in plan
	// mode. Nil ⇒ none.
	Consents *Consents
}

// gateCleaner forgets a session's cached approvals and its consents.
type gateCleaner struct {
	cache    *sessionApprovalCache
	consents *Consents
}

func (g gateCleaner) Forget(sessionID string) {
	g.cache.Forget(sessionID)
	g.consents.Forget(sessionID)
}

// SessionCleaner exposes the internal session-approval cache so the caller can
// wipe a session's cached approvals on session end.
type SessionCleaner interface {
	Forget(sessionID string)
}

// NewPlugin returns an ADK plugin enforcing the rules in configPath (missing
// file ⇒ no-op).
func NewPlugin(name, configPath string, asker Asker) (*plugin.Plugin, error) {
	cfg, err := Load(configPath)
	if err != nil {
		return nil, err
	}
	return NewPluginFromRules(name, cfg, asker)
}

// NewPluginFromRules returns an ADK plugin from a fixed Config (no session
// cache, no persistence). For the full feature set use NewPluginFromConfig.
func NewPluginFromRules(name string, cfg *Config, asker Asker) (*plugin.Plugin, error) {
	p, _, err := NewPluginFromConfig(PluginConfig{
		Name:   name,
		Source: &Static{C: cfg},
		Asker:  asker,
	})
	return p, err
}

// Gate bundles permission enforcement in the two forms omnis needs: a runner
// Plugin (mounted on a squad root's runner) and the raw BeforeToolCallback (to
// attach directly to sub-agents, which run in agenttool's plugin-less runner
// and so never see the runner Plugin). Both are backed by the SAME approval
// cache / asker / rule source, so a session grant on the leader also covers its
// sub-agents and a single Forget clears both.
type Gate struct {
	Plugin   *plugin.Plugin
	Callback llmagent.BeforeToolCallback
	Cleaner  SessionCleaner
	// Source is the gate's live rule source (cfg.Source).
	Source Source

	// cfg and cache back CheckExternal: the same rules, mode store and
	// approval cache as the callback, for a call made with no tool context.
	cfg   PluginConfig
	cache *sessionApprovalCache
}

// NewPluginFromConfig wires the permissions plugin with live-reloadable rules,
// a session-scoped approval cache, and the AllowProject/AllowAlways persistence
// path. It is the runner-plugin view of NewGate.
func NewPluginFromConfig(cfg PluginConfig) (*plugin.Plugin, SessionCleaner, error) {
	g, err := NewGate(cfg)
	if err != nil {
		return nil, nil, err
	}
	return g.Plugin, g.Cleaner, nil
}

// NewGate builds the shared permission gate — see Gate. The enforcement closure
// is identical to the runner plugin's BeforeToolCallback; NewGate simply also
// hands it back raw so it can be attached to sub-agents.
func NewGate(cfg PluginConfig) (*Gate, error) {
	if cfg.Source == nil {
		return nil, fmt.Errorf("permissions: PluginConfig.Source is required")
	}
	if cfg.Asker == nil {
		cfg.Asker = StdinAsker{}
	}
	if cfg.CWDFunc == nil {
		cfg.CWDFunc = func(adk.ToolContext) string {
			d, _ := os.Getwd()
			return d
		}
	}
	if cfg.SessionFunc == nil {
		cfg.SessionFunc = func(tc adk.ToolContext) string { return tc.SessionID() }
	}
	if cfg.NonInteractive == nil {
		cfg.NonInteractive = func() bool { return false }
	}
	cache := newSessionApprovalCache()
	logf := func(format string, a ...any) {
		if cfg.Debug {
			fmt.Fprintf(os.Stderr, "[perms] "+format+"\n", a...)
		}
	}

	cb := func(tc adk.ToolContext, t tool.Tool, args map[string]any) (map[string]any, error) {
		// name is the tool's permission name (mcp__<server>__<tool> for an MCP
		// tool, which the model calls by its bare name): rules, the approval
		// cache, the card, persisted rules and clearances all use it.
		name := PermissionName(t)
		bare := ""
		if n := t.Name(); n != name {
			bare = n
		}
		input := flattenArgs(args)
		cwd := cfg.CWDFunc(tc)
		probeKey := name + "\x00" + input
		sid := cfg.SessionFunc(tc)
		cleared := cfg.Clearances.Take(sid, tc.InvocationID(), tc.FunctionCallID(), name)

		snap := cfg.Source.Snapshot()
		mode := snap.Permissions.DefaultMode
		if cfg.Modes != nil {
			mode = cfg.Modes.EffectiveWith(sid, mode)
		}
		var v Verdict
		haveVerdict := false
		if mode == ModePlan {
			// Plan mode beats cached grants: a grant made earlier must not
			// let an edit through once the session switched to plan.
			v = snap.CheckToolVerdictMode(name, bare, args, cwd, mode)
			haveVerdict = true
			if v.Decision == DecisionDeny {
				logf("DENY sid=%q tool=%s reason=%q", sid, name, v.Reason)
				return map[string]any{
					"output": fmt.Sprintf(DeniedPrefix+" %s: %s", name, v.Reason),
				}, nil
			}
		}

		if cache.hasTool(sid, name) {
			logf("tool-grant hit sid=%q tool=%s", sid, name)
			return nil, nil
		}
		if cache.has(sid, probeKey) {
			logf("cache hit sid=%q tool=%s", sid, name)
			return nil, nil
		}

		if !haveVerdict {
			v = snap.CheckToolVerdictMode(name, bare, args, cwd, mode)
		}
		// omnis's MCP sign-in placeholder only opens a sign-in card: allowed
		// in every mode unless a rule names it.
		if v.Unmatched && IsSignInPlaceholder(t) {
			logf("sign-in placeholder ALLOW sid=%q tool=%s", sid, name)
			return nil, nil
		}
		// run_with_secret asks the user itself: a card showing the exact
		// command, or an approval of that command given with the vault
		// passphrase. A second card would repeat it, and would stop a scheduled
		// task whose command was approved. Deny rules, plan and dontAsk hold.
		if name == SecretCommandTool && v.Decision == DecisionAsk {
			logf("own approval sid=%q tool=%s", sid, name)
			return nil, nil
		}
		decision, reason := v.Decision, v.Reason
		if decision == DecisionAsk && v.DefaultAsk &&
			(cleared || (cfg.DefaultAllow != nil && cfg.DefaultAllow(tc, t.Name()))) {
			logf("default-ask cleared sid=%q tool=%s", sid, name)
			return nil, nil
		}
		// The MCP connector default: an MCP tool no rule matched runs when its
		// server's `permissions` setting allows it. Only a mode-default ask
		// (never in plan mode) or dontAsk's unmatched deny qualify, so a
		// written deny/ask rule always wins; it runs before the auto judge.
		if v.Unmatched && (decision == DecisionAsk && v.DefaultAsk ||
			decision == DecisionDeny && mode == ModeDontAsk) && ConnectorAllows(t) {
			logf("connector ALLOW sid=%q tool=%s", sid, name)
			return nil, nil
		}
		// The user already approved this exact call in the agent's question:
		// their yes is the confirmation the mode-default ask (destructive MCP
		// tools included) would request. Never an explicit ask rule: the
		// operator wrote it to show the exact call, which the user never saw.
		if decision == DecisionAsk && v.DefaultAsk && mode != ModePlan &&
			cfg.Consents.Take(sid, []string{t.Name(), name}, args) {
			logf("consent ALLOW sid=%q tool=%s", sid, name)
			return nil, nil
		}
		switch decision {
		case DecisionDeny:
			logf("DENY sid=%q tool=%s reason=%q", sid, name, reason)
			return map[string]any{
				"output": fmt.Sprintf(DeniedPrefix+" %s: %s", name, reason),
			}, nil
		case DecisionAllow:
			logf("rule ALLOW sid=%q tool=%s reason=%q", sid, name, reason)
			return nil, nil
		case DecisionAsk:
			if v.DefaultAsk && mode == ModeAuto && cfg.AutoJudge != nil {
				nonInt := cfg.NonInteractive()
				ann := AnnotationsOf(t)
				// A tool its server declares destructive is never left to the
				// judge: the user confirms it (annotations only tighten).
				if IsDestructive(ann) {
					if nonInt {
						logf("auto DENY destructive sid=%q tool=%s", sid, name)
						return map[string]any{"output": DestructiveDeniedMessage(name)}, nil
					}
				} else if nonInt || !cfg.Modes.AutoEscalated(sid) {
					av, jerr := cfg.AutoJudge(tc, name, args, cwd, reason, ann)
					switch {
					case jerr != nil:
						logf("auto judge error sid=%q tool=%s: %v", sid, name, jerr)
						if nonInt {
							return map[string]any{
								"output": fmt.Sprintf(DeniedPrefix+" %s: auto mode could not judge this call", name),
							}, nil
						}
					case av.Allow:
						cfg.Modes.AutoAllowed(sid)
						logf("auto ALLOW sid=%q tool=%s", sid, name)
						return nil, nil
					default:
						cfg.Modes.AutoBlocked(sid)
						logf("auto BLOCK sid=%q tool=%s reason=%q", sid, name, av.Reason)
						return map[string]any{"output": AutoBlockMessage(name, av.Reason)}, nil
					}
				}
			}
			logf("ASK sid=%q tool=%s reason=%q", sid, name, reason)
			outcome := cfg.Asker.Ask(tc, name, input, reason)
			cfg.Modes.ResetAuto(sid)
			switch outcome {
			case OutcomeDeny:
				// A Deny on the card cancels any earlier yes to this tool.
				cfg.Consents.DropTool(sid, []string{t.Name(), name})
				logf("user DENY sid=%q tool=%s", sid, name)
				return map[string]any{
					"output": fmt.Sprintf("[REJECTED BY USER] %s", name),
				}, nil
			case OutcomeAllowOnce:
				cache.add(sid, probeKey)
				logf("user ALLOW-ONCE sid=%q tool=%s", sid, name)
				return nil, nil
			case OutcomeAllowToolSession:
				cache.addTool(sid, name)
				logf("user ALLOW-TOOL-SESSION sid=%q tool=%s", sid, name)
				return nil, nil
			case OutcomeAllowProject:
				if err := persistApproval(cfg.UserConfigPath, name, input, cwd); err != nil {
					fmt.Fprintf(os.Stderr, "permissions: persist project rule: %v\n", err)
				} else if cfg.OnPersist != nil {
					cfg.OnPersist()
				}
				cache.add(sid, probeKey)
				logf("user ALLOW-PROJECT sid=%q tool=%s cwd=%s", sid, name, cwd)
				return nil, nil
			case OutcomeAllowAlways:
				if err := persistApproval(cfg.UserConfigPath, name, input, ""); err != nil {
					fmt.Fprintf(os.Stderr, "permissions: persist global rule: %v\n", err)
				} else if cfg.OnPersist != nil {
					cfg.OnPersist()
				}
				cache.add(sid, probeKey)
				logf("user ALLOW-ALWAYS sid=%q tool=%s", sid, name)
				return nil, nil
			}
		}
		return nil, nil
	}
	callback := llmagent.BeforeToolCallback(cb)
	p, err := plugin.New(plugin.Config{
		Name:               cfg.Name,
		BeforeToolCallback: callback,
	})
	if err != nil {
		return nil, err
	}
	return &Gate{Plugin: p, Callback: callback, Cleaner: gateCleaner{cache: cache, consents: cfg.Consents}, Source: cfg.Source, cfg: cfg, cache: cache}, nil
}

// ReadBypassDisabled reports whether the permissions file at path sets
// permissions.disableBypassPermissionsMode to "disable". Missing or
// unparseable files report false.
func ReadBypassDisabled(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var raw struct {
		Permissions struct {
			Disable string `json:"disableBypassPermissionsMode"`
		} `json:"permissions"`
	}
	if json.Unmarshal(data, &raw) != nil {
		return false
	}
	return raw.Permissions.Disable == "disable"
}
