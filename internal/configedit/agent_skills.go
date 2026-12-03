package configedit

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/blouargant/omnis/internal/paths"
)

// Skill ↔ agent links through the layered agent writer. The agent's entry is
// read merged across every registry layer (on top of the plugin base, when the
// agent is a converted Claude Code plugin agent), and only the delta against
// the layers below the target layer is written. instruction.md is never
// touched. An absent or empty `skills` list means EVERY installed skill at
// runtime, so:
//   - linking to such an agent is refused (it already sees the skill, and
//     writing a one-element list would silently narrow it);
//   - unlinking the last skill of an explicit list is refused (an empty list
//     would grant every skill instead of none).

// ErrAgentSeesAllSkills is returned by LinkAgentSkill when the agent has no
// explicit skills list, i.e. it already sees every installed skill.
var ErrAgentSeesAllSkills = errors.New("the agent has no skills list, so it already sees every installed skill")

// ErrSkillsWouldBeEmpty is returned by UnlinkAgentSkill when removing the
// skill would leave the agent's explicit list empty (empty = all skills).
var ErrSkillsWouldBeEmpty = errors.New("its skills list would become empty, which means all skills")

// agentSkillsMu serialises link/unlink read-modify-writes in this process.
var agentSkillsMu sync.Mutex

// MergedAgentEntry returns the agent's authored entry, merged across the
// registry layers on top of the plugin base (when the agent is a plugin's).
func MergedAgentEntry(name string) (map[string]any, error) {
	var layers []map[string]any
	if fn := agentBaseProvider; fn != nil {
		if m := fn(name); m != nil {
			layers = append(layers, m)
		}
	}
	entry, _, _, err := ReadAgentEntry(name)
	switch {
	case err == nil:
		layers = append(layers, entry)
	case !errors.Is(err, os.ErrNotExist):
		return nil, err
	}
	if len(layers) == 0 {
		return nil, fmt.Errorf("agent %q has no definition", name)
	}
	return MergeGeneric(layers), nil
}

// LinkAgentSkill adds skill to the agent's explicit skills list. added is
// false when the list already holds it. path is the agent.json written ("" when
// nothing was written). Returns ErrAgentSeesAllSkills, writing nothing, when
// the agent has no explicit list.
func LinkAgentSkill(name, skill string) (added bool, path string, err error) {
	agentSkillsMu.Lock()
	defer agentSkillsMu.Unlock()
	entry, err := MergedAgentEntry(name)
	if err != nil {
		return false, "", err
	}
	list := AgentSkills(entry)
	if len(list) == 0 {
		return false, "", ErrAgentSeesAllSkills
	}
	if slices.Contains(list, skill) {
		return false, "", nil
	}
	path, err = writeAgentSkills(name, entry, append(slices.Clone(list), skill))
	if err != nil {
		return false, "", err
	}
	return true, path, nil
}

// UnlinkAgentSkill removes skill from the agent's explicit skills list.
// removed is false when the list does not hold it. Returns
// ErrSkillsWouldBeEmpty, writing nothing, when skill is the list's last entry.
func UnlinkAgentSkill(name, skill string) (removed bool, path string, err error) {
	agentSkillsMu.Lock()
	defer agentSkillsMu.Unlock()
	entry, err := MergedAgentEntry(name)
	if err != nil {
		return false, "", err
	}
	list := AgentSkills(entry)
	i := slices.Index(list, skill)
	if i < 0 {
		return false, "", nil
	}
	rest := slices.Delete(slices.Clone(list), i, i+1)
	if len(rest) == 0 {
		return false, "", ErrSkillsWouldBeEmpty
	}
	path, err = writeAgentSkills(name, entry, rest)
	if err != nil {
		return false, "", err
	}
	return true, path, nil
}

// writeAgentSkills persists skills as the agent's list, as a delta overlay in
// the agent's target layer. An empty delta removes the overlay file. Only
// agent.json is touched.
func writeAgentSkills(name string, entry map[string]any, skills []string) (string, error) {
	desired := make(map[string]any, len(entry)+1)
	for k, v := range entry {
		desired[k] = v
	}
	list := make([]any, len(skills))
	for i, s := range skills {
		list[i] = s
	}
	desired["skills"] = list
	layer := AgentTargetLayer(name, skills)
	out, err := AgentEntryOverlayBytes(name, layer, desired, paths.AgentsRegistrySearchDirs())
	if err != nil {
		return "", fmt.Errorf("agent %q: %w", name, err)
	}
	dir := filepath.Join(paths.AgentsRegistryWriteDirForLayer(layer), name)
	path := filepath.Join(dir, "agent.json")
	if strings.TrimSpace(string(out)) == "{}" {
		if _, err := os.Stat(path); err == nil {
			if err := os.Remove(path); err != nil {
				return "", fmt.Errorf("agent %q: %w", name, err)
			}
		}
		return path, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("agent %q: %w", name, err)
	}
	if err := AtomicWriteFile(path, out); err != nil {
		return "", fmt.Errorf("agent %q: %w", name, err)
	}
	return path, nil
}
