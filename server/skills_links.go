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

// agentFileWrite stages one agent.json write in txn. A variable so tests can
// inject a failure.
var agentFileWrite = func(txn *configTxn, path string, data []byte) error { return txn.write(path, data) }

// writeAgentSkills stages skills as the agent's list in txn, as a delta
// overlay in the agent's target layer. An empty delta removes the overlay.
// Only agent.json is touched (never instruction.md).
func writeAgentSkills(txn *configTxn, name string, entry map[string]any, skills []string) error {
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
		if _, err := os.Stat(path); err == nil {
			// The dir stays (as in the agent PUT): the journal's undo
			// writes the file back without recreating its dir.
			txn.remove(path)
		}
		return nil
	}
	if err := txn.mkdirAll(dir); err != nil {
		return fmt.Errorf("agent %q: %w", name, err)
	}
	if err := agentFileWrite(txn, path, out); err != nil {
		return fmt.Errorf("agent %q: %w", name, err)
	}
	return nil
}

// linkSkills adds skills to the agent's list (in order, skipping those it
// already lists). An agent with no explicit list (every skill) gets a list
// holding only the new skills, as before. Holds the agent section lock across
// the read and the write, so a concurrent agent PUT is neither reverted nor
// reverts the link. Reports the skills added.
func linkSkills(agentName string, skills ...string) ([]string, error) {
	mu := sectionLock("agent")
	mu.Lock()
	defer mu.Unlock()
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
	txn := newConfigTxn()
	if err := writeAgentSkills(txn, agentName, entry, list); err != nil {
		txn.rollback()
		return nil, err
	}
	txn.commit()
	return added, nil
}

// unlinkSkill removes skill from every agent of agents that lists it, as one
// transaction under the agent section lock. Nothing is written when any of
// them would be left with an empty list (emptied names them, err is
// errSkillsWouldBeEmpty). then, when not nil, runs after the writes and
// before the commit (the force-delete removes the skill dir there); when a
// write or then fails, every write is rolled back. changed lists the agents
// whose list was changed.
func unlinkSkill(skill string, agents []string, then func() error) (changed, emptied []string, err error) {
	mu := sectionLock("agent")
	mu.Lock()
	defer mu.Unlock()
	type plan struct {
		agent  string
		entry  map[string]any
		skills []string
	}
	var plans []plan
	for _, a := range agents {
		entry, err := mergedAgentEntry(a)
		if err != nil {
			return nil, nil, fmt.Errorf("agent %q: %w", a, err)
		}
		list := configedit.AgentSkills(entry)
		i := slices.Index(list, skill)
		if i < 0 {
			continue
		}
		rest := slices.Delete(slices.Clone(list), i, i+1)
		if len(rest) == 0 {
			emptied = append(emptied, a)
			continue
		}
		plans = append(plans, plan{agent: a, entry: entry, skills: rest})
	}
	if len(emptied) > 0 {
		return nil, emptied, errSkillsWouldBeEmpty
	}
	txn := newConfigTxn()
	for _, p := range plans {
		if err := writeAgentSkills(txn, p.agent, p.entry, p.skills); err != nil {
			txn.rollback()
			return nil, nil, err
		}
		changed = append(changed, p.agent)
	}
	if then != nil {
		if err := then(); err != nil {
			txn.rollback()
			return nil, nil, err
		}
	}
	txn.commit()
	return changed, nil, nil
}
