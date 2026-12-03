package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/blouargant/omnis/internal/configedit"
	"github.com/blouargant/omnis/internal/paths"
)

// Skill ↔ agent links go through the layered agent writer: the agent's entry
// is read merged across every registry layer (on top of the plugin base), and
// only the delta against the layers below the target layer is written — the
// same contract as the agent PUT fan-out. Paths are resolved on each call, so
// a user dir created after boot is seen.
//
// internal/registries/link.go (AddSkillToAgent / RemoveSkillFromAgent) stays
// for the Helper's link_skill_to_agent tool; the server routes no longer use it.

// errSkillsWouldBeEmpty: an empty or absent skills list means EVERY installed
// skill at runtime, so removing the last skill of an explicit list would grant
// all skills instead of none.
var errSkillsWouldBeEmpty = errors.New("its skills list would become empty, which means all skills; edit the agent instead")

// mergedAgentEntry returns the agent's authored entry, merged across the
// registry layers on top of the plugin base (when the agent is a plugin's).
func mergedAgentEntry(name string) (map[string]any, error) {
	var layers []map[string]any
	if base, err := configedit.AgentEntryBaseBelow(name, "system", nil); err == nil && len(base) > 0 {
		layers = append(layers, base)
	}
	entry, _, _, err := configedit.ReadAgentEntry(name)
	switch {
	case err == nil:
		layers = append(layers, entry)
	case !errors.Is(err, os.ErrNotExist):
		return nil, err
	}
	if len(layers) == 0 {
		return nil, fmt.Errorf("agent %q has no definition", name)
	}
	return configedit.MergeGeneric(layers), nil
}

// writeAgentSkills persists skills as the agent's list, as a delta overlay in
// the agent's target layer. An empty delta removes the overlay. Only
// agent.json is touched (never instruction.md).
func writeAgentSkills(name string, entry map[string]any, skills []string) error {
	desired := make(map[string]any, len(entry)+1)
	for k, v := range entry {
		desired[k] = v
	}
	list := make([]any, len(skills))
	for i, s := range skills {
		list[i] = s
	}
	desired["skills"] = list
	layer := configedit.AgentTargetLayer(name, skills)
	out, err := configedit.AgentEntryOverlayBytes(name, layer, desired, paths.AgentsRegistrySearchDirs())
	if err != nil {
		return fmt.Errorf("agent %q: %w", name, err)
	}
	dir := filepath.Join(paths.AgentsRegistryWriteDirForLayer(layer), name)
	path := filepath.Join(dir, "agent.json")
	if strings.TrimSpace(string(out)) == "{}" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("agent %q: %w", name, err)
		}
		_ = os.Remove(dir) // only when empty
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("agent %q: %w", name, err)
	}
	if err := configedit.AtomicWriteFile(path, out); err != nil {
		return fmt.Errorf("agent %q: %w", name, err)
	}
	return nil
}

// linkSkills adds skills to the agent's list (in order, skipping those it
// already lists). An agent with no explicit list (every skill) gets a list
// holding only the new skills, as before. Reports the skills added.
func linkSkills(agentName string, skills ...string) ([]string, error) {
	entry, err := mergedAgentEntry(agentName)
	if err != nil {
		return nil, err
	}
	list := configedit.AgentSkills(entry)
	var added []string
	for _, s := range skills {
		if !slices.Contains(list, s) {
			list = append(list, s)
			added = append(added, s)
		}
	}
	if len(added) == 0 {
		return nil, nil
	}
	return added, writeAgentSkills(agentName, entry, list)
}

// unlinkPlan is one agent's list once a skill is removed.
type unlinkPlan struct {
	agent  string
	entry  map[string]any
	skills []string
}

// planUnlink computes the agent's list without skill. ok is false when the
// agent does not list it; err is errSkillsWouldBeEmpty when it is its last.
func planUnlink(agentName, skill string) (p unlinkPlan, ok bool, err error) {
	entry, err := mergedAgentEntry(agentName)
	if err != nil {
		return p, false, err
	}
	skills := configedit.AgentSkills(entry)
	i := slices.Index(skills, skill)
	if i < 0 {
		return p, false, nil
	}
	rest := slices.Delete(slices.Clone(skills), i, i+1)
	if len(rest) == 0 {
		return p, false, errSkillsWouldBeEmpty
	}
	return unlinkPlan{agent: agentName, entry: entry, skills: rest}, true, nil
}

func (p unlinkPlan) apply() error { return writeAgentSkills(p.agent, p.entry, p.skills) }
