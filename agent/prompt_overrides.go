package agent

import (
	"fmt"
	"log"
	"sort"
	"strings"

	"github.com/blouargant/omnis/internal/configedit"
)

// promptOverridesFile replaces omnis's shared prompt texts by stable id. It is
// merged across config layers like any other file ({"prompts": {...}}, keyed by
// id, tombstone "prompts_removed"). With no file in any layer every request is
// byte-identical to a build without overrides (testdata/prompts_golden).
const promptOverridesFile = "prompt_overrides.json"

// PromptIDs are the fixed overridable texts (v1). Each covers only fixed
// wording: a block's header, generated list and conditional sentence stay in
// code, and a conditional sentence has its own id, so an override can neither
// drop a generated part nor make a sentence appear where its condition is off.
var PromptIDs = []string{
	"contract.root",
	"contract.subagent",
	"block.subagents",
	"block.handoff",
	"block.language",
	"block.language.delegates",
	"block.language.evidence",
	"block.choice",
	"block.choice.handoff",
	"block.steering",
	"skills.rules",
	"memory.rules",
	"memory.reminder",
}

// OverridableTools are the tools whose description `tool.<Name>` may replace
// (v1: omnis's own tools; MCP, A2A and sub-agent tools are not included).
// WebSearch is left out: its description depends on the search provider
// (Serper, SerpAPI, DuckDuckGo), so one override would give every provider the
// same text.
var OverridableTools = []string{
	"Read", "Write", "Edit", "MultiEdit", "Grep", "Glob", "Bash",
	"AskUserQuestion", "WebFetch",
	"teammate_ask", "teammate_tell", "teammate_check", "teammate_list",
	"bash_background", "monitor", "bg_list", "bg_cancel", "bg_output",
	"todo_write", "todo_update", "todo_read",
}

// optionalPromptIDs are the texts an override may set to "" to drop the whole
// scaffold (header, bullet or line) instead of replacing it.
var optionalPromptIDs = []string{
	"memory.reminder",
	"block.steering",
	"block.choice.handoff",
	"block.language.delegates",
	"block.language.evidence",
}

func optionalPromptID(id string) bool {
	for _, p := range optionalPromptIDs {
		if p == id {
			return true
		}
	}
	return false
}

func knownPromptID(id string) bool {
	for _, p := range PromptIDs {
		if p == id {
			return true
		}
	}
	if name, ok := strings.CutPrefix(id, "tool."); ok {
		for _, n := range OverridableTools {
			if n == name {
				return true
			}
		}
	}
	return false
}

// turnReminderPrefix names an agent's turn_reminder inside a profile
// ("turn_reminder.<agent>"); it is valid nowhere else.
const turnReminderPrefix = "turn_reminder."

// resolvePromptOverrides reads the merged prompt_overrides.json. An unknown id
// or an empty text is left out and reported as a warning; it never fails.
func resolvePromptOverrides() (map[string]string, []string) {
	global, _, warns := resolvePromptFile()
	return global, warns
}

// resolvePromptFile reads the merged file: the validated global prompts, the
// raw profiles (validated later, against the resolved agents and models) and
// the warnings about the global prompts.
func resolvePromptFile() (map[string]string, map[string]any, []string) {
	merged, _, err := configedit.LoadMergedSection(promptOverridesFile)
	if err != nil {
		return nil, nil, []string{fmt.Sprintf("prompt overrides: %v", err)}
	}
	raw, _ := merged["prompts"].(map[string]any)
	profiles, _ := merged["profiles"].(map[string]any)
	var out map[string]string
	var warns []string
	for _, id := range sortedKeys(raw) {
		text, _ := raw[id].(string)
		switch {
		case strings.HasPrefix(id, turnReminderPrefix):
			warns = append(warns, fmt.Sprintf("prompt override %q: only valid inside a profile", id))
		case !knownPromptID(id):
			warns = append(warns, fmt.Sprintf("prompt override %q: unknown id", id))
		case strings.TrimSpace(text) == "" && optionalPromptID(id):
			if out == nil {
				out = map[string]string{}
			}
			out[id] = ""
		case strings.TrimSpace(text) == "":
			warns = append(warns, fmt.Sprintf("prompt override %q: empty text", id))
		default:
			if out == nil {
				out = map[string]string{}
			}
			out[id] = text
		}
	}
	return out, profiles, warns
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// resolvePromptProfiles validates the raw profiles against the resolved agents
// and model catalogue. Like the global prompts, a bad entry is left out with a
// warning; nothing fails. turn_reminder.<agent> must name a known agent and
// may be empty (drop); a profile no model uses is reported.
func resolvePromptProfiles(raw map[string]any, agents []RuntimeAgentConfig, models map[string]RuntimeModelConfig) (map[string]map[string]string, []string) {
	if len(raw) == 0 {
		return nil, nil
	}
	used := map[string]bool{defaultPromptProfile: true}
	for _, m := range models {
		used[m.PromptProfile] = true
	}
	for _, a := range agents {
		used[a.PromptProfile] = true
	}
	known := map[string]bool{}
	for _, a := range agents {
		known[strings.ToLower(strings.TrimSpace(a.Name))] = true
	}
	var out map[string]map[string]string
	var warns []string
	for _, name := range sortedKeys(raw) {
		if !validProfileName(name) {
			warns = append(warns, fmt.Sprintf("prompt profile %q: not a valid name", name))
			continue
		}
		if name == defaultPromptProfile {
			warns = append(warns, fmt.Sprintf("prompt profile %q: not applied; use prompts for guided agents", name))
			continue
		}
		if !used[name] {
			warns = append(warns, fmt.Sprintf("prompt profile %q: no model uses it", name))
		}
		texts, _ := raw[name].(map[string]any)
		for _, id := range sortedKeys(texts) {
			text, _ := texts[id].(string)
			empty := strings.TrimSpace(text) == ""
			if agent, ok := strings.CutPrefix(id, turnReminderPrefix); ok {
				agent = strings.ToLower(strings.TrimSpace(agent))
				if !known[agent] {
					warns = append(warns, fmt.Sprintf("prompt profile %q, %q: unknown agent", name, id))
					continue
				}
				id = turnReminderPrefix + agent
			} else if strings.HasPrefix(id, "tool.") {
				warns = append(warns, fmt.Sprintf("prompt profile %q, %q: tool descriptions are global; use prompts", name, id))
				continue
			} else if !knownPromptID(id) {
				warns = append(warns, fmt.Sprintf("prompt profile %q, %q: unknown id", name, id))
				continue
			} else if empty && !optionalPromptID(id) {
				warns = append(warns, fmt.Sprintf("prompt profile %q, %q: empty text", name, id))
				continue
			}
			if empty {
				text = ""
			}
			if out == nil {
				out = map[string]map[string]string{}
			}
			if out[name] == nil {
				out[name] = map[string]string{}
			}
			out[name][id] = text
		}
	}
	return out, warns
}

// promptOverride returns the text replacing id for agent: its model's profile
// text when the profile lists id, else the global override.
func promptOverride(runtime RuntimeSettings, id, agent string) (string, bool) {
	if agent != "" && len(runtime.PromptProfiles) > 0 {
		if cfg, ok := runtime.AgentConfig(agent); ok {
			if t, ok := runtime.PromptProfiles[cfg.PromptProfile][id]; ok {
				return t, true
			}
		}
	}
	t, ok := runtime.PromptOverrides[id]
	return t, ok
}

// toolOverride returns the global tool.<name> description override. Tool
// descriptions are not per profile (v1).
func toolOverride(runtime RuntimeSettings, name string) (string, bool) {
	t, ok := runtime.PromptOverrides["tool."+name]
	return t, ok
}

// promptText returns the global override for id, else def.
func promptText(runtime RuntimeSettings, id, def string) string {
	return promptTextFor(runtime, id, "", def)
}

// promptTextFor returns the text of id for agent: profile, then global
// override, then def.
func promptTextFor(runtime RuntimeSettings, id, agent, def string) string {
	if t, ok := promptOverride(runtime, id, agent); ok {
		return t
	}
	return def
}

// turnReminderFor returns the root reminder of an agent: its profile's
// turn_reminder.<name> when listed ("" drops it), else agent.json's.
func turnReminderFor(runtime RuntimeSettings, cfg RuntimeAgentConfig) string {
	id := turnReminderPrefix + strings.ToLower(strings.TrimSpace(cfg.Name))
	if t, ok := runtime.PromptProfiles[cfg.PromptProfile][id]; ok {
		return strings.TrimSpace(t)
	}
	return cfg.TurnReminder
}

// shadowedOverrideWarnings reports each global prompts id that a profile in
// use (by a model or an agent) also defines: the profile text wins for the
// agents on that profile, so the operator's global override never reaches
// them. The shipped light profile (premium, every leader) makes this easy to
// miss.
func shadowedOverrideWarnings(global map[string]string, profiles map[string]map[string]string, agents []RuntimeAgentConfig, models map[string]RuntimeModelConfig) []string {
	if len(global) == 0 || len(profiles) == 0 {
		return nil
	}
	used := map[string]bool{}
	for _, m := range models {
		used[m.PromptProfile] = true
	}
	for _, a := range agents {
		used[a.PromptProfile] = true
	}
	names := make([]string, 0, len(profiles))
	for name := range profiles {
		if used[name] && name != defaultPromptProfile {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	ids := make([]string, 0, len(global))
	for id := range global {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var warns []string
	for _, id := range ids {
		for _, name := range names {
			if _, ok := profiles[name][id]; ok {
				warns = append(warns, fmt.Sprintf("prompt override %q: replaced by profile %q for agents on that profile", id, name))
			}
		}
	}
	return warns
}

// applyPromptOverrides resolves the file into out, logging each warning. It
// needs out's agents and models resolved (profiles are checked against them).
func applyPromptOverrides(out *RuntimeSettings) {
	global, rawProfiles, warns := resolvePromptFile()
	out.PromptOverrides = global
	var pw []string
	out.PromptProfiles, pw = resolvePromptProfiles(rawProfiles, out.Agents, out.Models)
	warns = append(warns, pw...)
	warns = append(warns, shadowedOverrideWarnings(global, out.PromptProfiles, out.Agents, out.Models)...)
	for _, w := range warns {
		log.Printf("config: %s", w)
	}
	out.ConfigWarnings = append(out.ConfigWarnings, warns...)
}
