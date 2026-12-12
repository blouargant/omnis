package sessions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/blouargant/omnis/internal/paths"
)

func archiveTestHome(t *testing.T) {
	t.Helper()
	t.Setenv("OMNIS_HOME", t.TempDir())
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func activePath(id string) string {
	return filepath.Join(paths.LogsDir(), "conversation_"+id+".json")
}
func archivePath(id string) string {
	return filepath.Join(paths.ArchiveLogsDir(), "conversation_"+id+".json")
}

func TestArchiveConversationMovesFile(t *testing.T) {
	archiveTestHome(t)
	if err := AppendConversationTurn("a", "hi", "hello"); err != nil {
		t.Fatal(err)
	}
	if err := ArchiveConversation("a", true); err != nil {
		t.Fatal(err)
	}
	if exists(activePath("a")) || !exists(archivePath("a")) {
		t.Fatal("file not moved to archive")
	}
	if ConversationPath("a") != archivePath("a") {
		t.Fatalf("path = %s", ConversationPath("a"))
	}
	f, _ := LoadConversationFile("a")
	if !f.Archived || !f.ArchivedWithCollection {
		t.Fatalf("flags %+v", f)
	}
	if err := ArchiveConversation("a", true); err != nil {
		t.Fatalf("not idempotent: %v", err)
	}
}

func TestUnarchiveConversationMovesBack(t *testing.T) {
	archiveTestHome(t)
	_ = AppendConversationTurn("a", "hi", "hello")
	_ = ArchiveConversation("a", true)
	if err := UnarchiveConversation("a"); err != nil {
		t.Fatal(err)
	}
	if !exists(activePath("a")) || exists(archivePath("a")) {
		t.Fatal("file not moved back")
	}
	f, _ := LoadConversationFile("a")
	if f.Archived || f.ArchivedWithCollection {
		t.Fatalf("flags %+v", f)
	}
}

func TestLateWriteAfterArchiveStaysArchived(t *testing.T) {
	archiveTestHome(t)
	_ = AppendConversationTurn("a", "hi", "hello")
	_ = ArchiveConversation("a", false)
	if err := AppendConversationTurn("a", "late", "reply"); err != nil {
		t.Fatal(err)
	}
	if exists(activePath("a")) {
		t.Fatal("late write resurrected active file")
	}
	f, _ := LoadConversationFile("a")
	if len(f.Turns) != 2 || !f.Archived {
		t.Fatalf("got %d turns archived=%v", len(f.Turns), f.Archived)
	}
}

func TestLoadPersistedSessionsReadsArchive(t *testing.T) {
	archiveTestHome(t)
	_ = AppendConversationTurn("act", "hi", "hello")
	_ = AppendConversationTurn("arc", "hi", "hello")
	_ = ArchiveConversation("arc", true)
	got := map[string]*SessionMeta{}
	for _, m := range LoadPersistedSessions() {
		got[m.ID] = m
	}
	if len(got) != 2 || got["act"].Archived || !got["arc"].Archived || !got["arc"].ArchivedWithCollection {
		t.Fatalf("got %+v", got)
	}
}

func TestRepairConversationLocations(t *testing.T) {
	archiveTestHome(t)
	_ = AppendConversationTurn("a", "hi", "hello")
	_ = ArchiveConversation("a", false)
	// Flip flag off inside the archive file.
	f, _ := LoadConversationFile("a")
	f.Archived = false
	if err := SaveConversationFile("a", f); err != nil {
		t.Fatal(err)
	}
	if n := RepairConversationLocations(); n != 1 {
		t.Fatalf("fixed=%d", n)
	}
	f, _ = LoadConversationFile("a")
	if !f.Archived {
		t.Fatal("flag not repaired")
	}

	// Duplicate: same id in both dirs.
	_ = AppendConversationTurn("b", "hi", "hello")
	_ = ArchiveConversation("b", false)
	data, _ := os.ReadFile(archivePath("b"))
	if err := os.WriteFile(activePath("b"), data, 0644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(archivePath("b"), old, old)
	RepairConversationLocations()
	if !exists(activePath("b")) || exists(archivePath("b")) {
		t.Fatal("newer file should be kept")
	}
	matches, _ := filepath.Glob(filepath.Join(paths.ArchiveLogsDir(), "conversation_b.json.dup-*"))
	if len(matches) != 1 || !strings.Contains(matches[0], ".dup-") {
		t.Fatalf("dup not preserved: %v", matches)
	}
}

func TestArchiveConversationNeverOverwritesDestination(t *testing.T) {
	archiveTestHome(t)
	_ = AppendConversationTurn("a", "hi", "hello")
	if err := os.MkdirAll(paths.ArchiveLogsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(archivePath("a"), []byte("OLD"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ArchiveConversation("a", false); err != nil {
		t.Fatal(err)
	}
	var dup string
	ents, _ := os.ReadDir(paths.ArchiveLogsDir())
	for _, e := range ents {
		if strings.Contains(e.Name(), ".dup-") {
			dup = filepath.Join(paths.ArchiveLogsDir(), e.Name())
		}
	}
	if dup == "" {
		t.Fatal("existing destination was not set aside")
	}
	if b, _ := os.ReadFile(dup); string(b) != "OLD" {
		t.Fatalf("dup content %q", b)
	}
	f, err := LoadConversationFile("a")
	if err != nil || f == nil || len(f.Turns) != 1 || !f.Archived {
		t.Fatalf("moved file wrong: %+v %v", f, err)
	}
}

func TestRegistrySetArchivedRevertsOnFailure(t *testing.T) {
	archiveTestHome(t)
	r := NewRegistry()
	m := r.New("")
	_ = AppendConversationTurn(m.ID, "hi", "hello")
	// A plain file where the archive directory must be makes the move fail.
	if err := os.WriteFile(paths.ArchiveLogsDir(), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r.SetArchived(m.ID, true) {
		t.Fatal("SetArchived must report failure")
	}
	if r.ArchiveWithCollection(m.ID) {
		t.Fatal("ArchiveWithCollection must report failure")
	}
	if a, _ := r.IsArchived(m.ID); a {
		t.Fatal("in-memory flag must be reverted")
	}
	if got, _ := r.Get(m.ID); got.ArchivedWithCollection {
		t.Fatal("marker must be reverted")
	}
	if !exists(activePath(m.ID)) {
		t.Fatal("conversation file must stay active")
	}
}
