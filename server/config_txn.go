package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"

	"github.com/blouargant/omnis/internal/configedit"
)

// configTxn stages the files one config PUT writes or removes so the whole
// write can be undone when the result is refused (the agent section's
// resolve check). Every file is snapshotted before its first change and
// written with configedit.WriteFileNoHistory; commit journals the files that
// really changed as one undoable change, rollback puts every file back as it
// was (no journal entry at all: a refused write is not something to undo).
type configTxn struct {
	saved   []configedit.FileChange
	seen    map[string]bool
	newDirs []string // directories this write created (removed again on rollback)
}

func newConfigTxn() *configTxn { return &configTxn{seen: map[string]bool{}} }

func (t *configTxn) snapshot(path string) {
	if t.seen[path] {
		return
	}
	t.seen[path] = true
	b, err := os.ReadFile(path)
	t.saved = append(t.saved, configedit.FileChange{Path: path, Existed: err == nil, Before: b})
}

// mkdirAll creates dir, remembering it when it did not exist yet.
func (t *configTxn) mkdirAll(dir string) error {
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		t.newDirs = append(t.newDirs, dir)
	}
	return os.MkdirAll(dir, 0o755)
}

func (t *configTxn) write(path string, data []byte) error {
	if sameFileContent(path, data) {
		return nil // an unchanged save writes nothing (no mtime, journal or etag churn)
	}
	t.snapshot(path)
	return configedit.WriteFileNoHistory(path, data)
}

func (t *configTxn) remove(path string) {
	t.snapshot(path)
	_ = os.Remove(path)
}

func (t *configTxn) commit() { configedit.RecordChanges(t.saved) }

func (t *configTxn) rollback() {
	for i := len(t.saved) - 1; i >= 0; i-- {
		s := t.saved[i]
		if !s.Existed {
			_ = os.Remove(s.Path)
			continue
		}
		_ = os.MkdirAll(filepath.Dir(s.Path), 0o755)
		_ = configedit.WriteFileNoHistory(s.Path, s.Before)
	}
	for i := len(t.newDirs) - 1; i >= 0; i-- {
		_ = os.Remove(t.newDirs[i]) // only when empty again
	}
}

// sameFileContent reports whether path already holds data: identical bytes, or
// (for a JSON file) the same JSON value, whatever its formatting.
func sameFileContent(path string, data []byte) bool {
	old, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	if bytes.Equal(old, data) {
		return true
	}
	if filepath.Ext(path) != ".json" {
		return false
	}
	var a, b any
	if json.Unmarshal(old, &a) != nil || json.Unmarshal(data, &b) != nil {
		return false
	}
	return reflect.DeepEqual(a, b)
}
