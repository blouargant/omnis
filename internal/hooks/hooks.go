// Package hooks implements Claude Code-style lifecycle hooks: user-configured
// shell commands that fire at well-defined moments in the agent loop (before /
// after a tool runs, when a prompt is submitted, when the agent stops, on
// session start / end, before compaction, on notifications).
//
// The on-disk format is hooks.json, whose top-level "hooks" object matches
// Claude Code's hooks block verbatim so an existing Claude Code configuration is
// portable into omnis. The engine (run.go) speaks Claude Code's hook input
// (stdin JSON) and output (exit code + optional stdout JSON) protocol.
//
// The package is intentionally self-contained and surface-agnostic: it is wired
// once as a runner-level plugin + bus subscriptions in agent/hooks_plugin.go, so
// the CLI, TUI, and server all get hooks with no per-surface code — the same
// shape as core/permissions.
package hooks

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
)

// Validate checks a hooks.json body the way the engine will use it: every
// matcher pattern compiles and every command entry has a non-empty command.
// The error names the event and the matcher. Used by the Settings editor to
// refuse a save the engine would otherwise degrade (an uncompilable matcher
// falls back to exact string equality).
func Validate(data []byte) error {
	c, err := Parse(data)
	if err != nil {
		return err
	}
	for ev, ms := range c.events {
		for _, m := range ms {
			if m.Matcher != "" && m.Matcher != "*" {
				if _, err := regexp.Compile(m.Matcher); err != nil {
					return fmt.Errorf("%s matcher %q: %v", ev, m.Matcher, err)
				}
			}
			for _, h := range m.Hooks {
				if strings.TrimSpace(h.Command) == "" {
					return fmt.Errorf("%s matcher %q: a command entry has no command", ev, m.Matcher)
				}
			}
		}
	}
	return nil
}

// Hook event names. They match Claude Code's event names exactly so a hooks
// block copied from Claude Code works unchanged.
const (
	PreToolUse       = "PreToolUse"
	PostToolUse      = "PostToolUse"
	UserPromptSubmit = "UserPromptSubmit"
	Stop             = "Stop"
	SubagentStop     = "SubagentStop"
	SessionStart     = "SessionStart"
	SessionEnd       = "SessionEnd"
	PreCompact       = "PreCompact"
	Notification     = "Notification"
)

// AllEvents is the canonical ordered list of supported hook events, used by the
// web UI editor and validation.
var AllEvents = []string{
	PreToolUse, PostToolUse, UserPromptSubmit, Stop, SubagentStop,
	SessionStart, SessionEnd, PreCompact, Notification,
}

// Command is one hook command entry. Only `type: "command"` is supported (the
// sole kind Claude Code defines).
type Command struct {
	Type    string `json:"type,omitempty"`
	Command string `json:"command"`
	Timeout int    `json:"timeout,omitempty"` // seconds; 0 = engine default
	// FailClosed makes a command whose execution yields no usable verdict —
	// a timeout, a non-zero non-2 exit (a crashed or MISSING script: the shell
	// returns 127), or a safety-floor refusal — block the action instead of
	// proceeding. Claude Code has no such flag and its default (proceed) is
	// kept, so this is opt-in: a guard hook sets it, an advisory hook does not.
	// Without it a validation hook that fails to run stops validating silently,
	// which is the one failure mode a guard must not have.
	FailClosed bool `json:"fail_closed,omitempty"`
}

// Matcher groups hook commands under a tool-name (or sub-event) regexp. An empty
// or "*" matcher matches everything; for events without a subject (Stop,
// SessionStart, …) the matcher is ignored.
type Matcher struct {
	Matcher string    `json:"matcher,omitempty"`
	Hooks   []Command `json:"hooks"`
	// Plugin tags a matcher that came from a Claude Code plugin's hooks.json
	// (never read from disk): its commands run with ${CLAUDE_PLUGIN_ROOT} and
	// see Claude-shaped tool names and inputs (see plugin.go).
	Plugin *PluginRef `json:"-"`
	// key is the entry's identity for hook_matchers_removed: the canonical
	// JSON of the decoded entry it was read from (see identity).
	key string
}

// UnmarshalJSON decodes a matcher entry and records its identity.
func (m *Matcher) UnmarshalJSON(data []byte) error {
	type plain Matcher
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	*m = Matcher(p)
	m.key = canonicalJSON(data)
	return nil
}

// identity returns the entry's tombstone key: the key it was read with, else
// the canonical JSON of its marshalled form (a Matcher built in Go).
func (m Matcher) identity() string {
	if m.key != "" {
		return m.key
	}
	type plain Matcher
	b, err := json.Marshal(plain(m))
	if err != nil {
		return ""
	}
	return canonicalJSON(b)
}

// canonicalJSON re-encodes JSON bytes from their decoded value, so two entries
// that decode to deep-equal values give the same string (map keys sorted).
func canonicalJSON(data []byte) string {
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		return string(data)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return string(data)
	}
	return string(b)
}

// File is the on-disk hooks.json shape: { "hooks": { "<Event>": [ Matcher ] } }.
// hooks_removed and hook_matchers_removed are the layer's tombstones (the same
// keys internal/configedit writes): a whole event, or single matcher entries
// deep-equal to the listed ones, dropped after this layer's own additions.
type File struct {
	Hooks           map[string][]Matcher         `json:"hooks"`
	HooksRemoved    []string                     `json:"hooks_removed,omitempty"`
	MatchersRemoved map[string][]json.RawMessage `json:"hook_matchers_removed,omitempty"`
}

// Config is a parsed, ready-to-query hook set. The zero value is not usable;
// build one via Load, Parse, or Empty.
type Config struct {
	events map[string][]Matcher
	// This layer's tombstones, applied by Merge after the layer's additions.
	removedEvents   []string
	removedMatchers map[string]map[string]bool // event → matcher identity

	mu  sync.Mutex
	rec map[string]*regexp.Regexp // compiled-matcher cache
}

// Empty returns a Config with no hooks.
func Empty() *Config {
	return &Config{events: map[string][]Matcher{}, rec: map[string]*regexp.Regexp{}}
}

// Load reads and parses hooks.json from path. A missing file yields an empty
// Config and no error, so hooks are purely opt-in.
func Load(path string) (*Config, error) {
	if path == "" {
		return Empty(), nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Empty(), nil
		}
		return Empty(), err
	}
	return Parse(data)
}

// Parse builds a Config from raw hooks.json bytes. Empty input is an empty
// Config. Both the wrapped ({"hooks": {…}}) and a bare ({"PreToolUse": [...]})
// shape are accepted for resilience.
func Parse(data []byte) (*Config, error) {
	c := Empty()
	if len(data) == 0 {
		return c, nil
	}
	var f File
	if err := json.Unmarshal(data, &f); err != nil {
		return c, err
	}
	c.removedEvents = f.HooksRemoved
	for ev, entries := range f.MatchersRemoved {
		for _, e := range entries {
			if c.removedMatchers == nil {
				c.removedMatchers = map[string]map[string]bool{}
			}
			if c.removedMatchers[ev] == nil {
				c.removedMatchers[ev] = map[string]bool{}
			}
			c.removedMatchers[ev][canonicalJSON(e)] = true
		}
	}
	if f.Hooks != nil {
		c.events = f.Hooks
		return c, nil
	}
	// Fall back to a bare event map (no "hooks" wrapper).
	var bare map[string][]Matcher
	if err := json.Unmarshal(data, &bare); err == nil && len(bare) > 0 {
		c.events = bare
	}
	return c, nil
}

// HasRules reports whether any event has at least one command configured.
func (c *Config) HasRules() bool {
	if c == nil {
		return false
	}
	for _, ms := range c.events {
		for _, m := range ms {
			if len(m.Hooks) > 0 {
				return true
			}
		}
	}
	return false
}

// Events returns the configured matchers for event (nil when none). Used by the
// engine and tests.
func (c *Config) Events(event string) []Matcher {
	if c == nil {
		return nil
	}
	return c.events[event]
}

// Match returns the hook commands configured for event whose matcher matches
// subject. subject is the tool name (PreToolUse / PostToolUse), the sub-trigger
// (PreCompact: "manual" / "auto"), or "" for events without a subject (in which
// case every matcher under the event applies). Commands preserve config order.
func (c *Config) Match(event, subject string) []Command {
	var out []Command
	for _, mc := range c.match(event, subject) {
		out = append(out, mc.Command)
	}
	return out
}

// matchedCommand is a matched hook command plus the plugin it came from (nil
// for a native hook).
type matchedCommand struct {
	Command
	plugin *PluginRef
}

// match is Match keeping each command's plugin origin. A plugin matcher is
// tested against the Claude name of the subject, so a plugin written for
// "Bash" also fires for omnis's background shell tools.
func (c *Config) match(event, subject string) []matchedCommand {
	if c == nil {
		return nil
	}
	var out []matchedCommand
	for _, m := range c.events[event] {
		subj := subject
		if m.Plugin != nil {
			subj = claudeToolName(subject)
		}
		if !c.matcherMatches(m.Matcher, subj) &&
			!(subject == secretCommandTool && c.matcherMatches(m.Matcher, "Bash")) {
			continue
		}
		for _, h := range m.Hooks {
			out = append(out, matchedCommand{Command: h, plugin: m.Plugin})
		}
	}
	return out
}

// matcherMatches reports whether a matcher pattern matches subject. An empty or
// "*" pattern matches all. A subject-less event (subject == "") matches every
// matcher. The pattern is treated as a Go regexp (unanchored, like Claude Code);
// a pattern that fails to compile falls back to exact string equality.
func (c *Config) matcherMatches(pattern, subject string) bool {
	if pattern == "" || pattern == "*" || subject == "" {
		return true
	}
	re := c.compile(pattern)
	if re == nil {
		return pattern == subject
	}
	return re.MatchString(subject)
}

func (c *Config) compile(pattern string) *regexp.Regexp {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rec == nil {
		c.rec = map[string]*regexp.Regexp{}
	}
	if re, ok := c.rec[pattern]; ok {
		return re
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		c.rec[pattern] = nil
		return nil
	}
	c.rec[pattern] = re
	return re
}
