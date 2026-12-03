package main

import (
	"errors"
	"fmt"
	"slices"

	"github.com/blouargant/omnis/internal/configedit"
)

// Skill ↔ agent links have one writer: configedit.LinkAgentSkillsWith /
// UnlinkAgentSkillWith, which the Helper's link_skill_to_agent tool also uses.
// It reads the agent's entry merged across every registry layer (on top of the
// plugin base) and writes only the delta against the layers below the target
// layer, never instruction.md. The routes keep their own contract around it:
// the agent section lock (so a concurrent agent PUT is neither reverted nor
// reverts the link) and a configTxn, through which configedit's file changes
// are staged (journaled as one change on commit, undone on rollback).

// errAgentSeesAllSkills: the agent has no skills list, so it already sees
// every installed skill; writing a list would narrow it.
var errAgentSeesAllSkills = configedit.ErrAgentSeesAllSkills

// errSkillsWouldBeEmpty: an empty or absent skills list means EVERY installed
// skill at runtime, so removing the last skill of an explicit list would grant
// all skills instead of none.
var errSkillsWouldBeEmpty = configedit.ErrSkillsWouldBeEmpty

// agentFileWrite stages one agent.json write in txn. A variable so tests can
// inject a failure.
var agentFileWrite = func(txn *configTxn, path string, data []byte) error { return txn.write(path, data) }

// txnAgentFileOps routes configedit's agent.json changes through a configTxn.
type txnAgentFileOps struct{ txn *configTxn }

func (o txnAgentFileOps) MkdirAll(dir string) error { return o.txn.mkdirAll(dir) }

func (o txnAgentFileOps) Write(path string, data []byte) error {
	return agentFileWrite(o.txn, path, data)
}

// Remove leaves the dir (as in the agent PUT): the journal's undo writes the
// file back without recreating its dir.
func (o txnAgentFileOps) Remove(path string) error { o.txn.remove(path); return nil }

// linkSkills adds skills to the agent's list (in order, skipping those it
// already lists), as one transaction under the agent section lock. An agent
// with no explicit list is refused with errAgentSeesAllSkills, writing
// nothing. Reports the skills added.
func linkSkills(agentName string, skills ...string) ([]string, error) {
	mu := sectionLock("agent")
	mu.Lock()
	defer mu.Unlock()
	txn := newConfigTxn()
	added, _, err := configedit.LinkAgentSkillsWith(txnAgentFileOps{txn}, agentName, skills...)
	if err != nil {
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
	// Check every agent first, so a refusal writes nothing at all.
	var targets []string
	for _, a := range agents {
		entry, err := configedit.MergedAgentEntry(a)
		if err != nil {
			return nil, nil, fmt.Errorf("agent %q: %w", a, err)
		}
		list := configedit.AgentSkills(entry)
		if !slices.Contains(list, skill) {
			continue
		}
		if len(list) == 1 {
			emptied = append(emptied, a)
			continue
		}
		targets = append(targets, a)
	}
	if len(emptied) > 0 {
		return nil, emptied, errSkillsWouldBeEmpty
	}
	txn := newConfigTxn()
	for _, a := range targets {
		removed, _, err := configedit.UnlinkAgentSkillWith(txnAgentFileOps{txn}, a, skill)
		if err != nil {
			txn.rollback()
			if errors.Is(err, errSkillsWouldBeEmpty) {
				return nil, []string{a}, err
			}
			return nil, nil, fmt.Errorf("agent %q: %w", a, err)
		}
		if removed {
			changed = append(changed, a)
		}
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
