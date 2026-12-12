package sessions

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/blouargant/omnis/internal/collectionctx"
)

func mustWrite(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func seedCollection(t *testing.T, c *Collections, name string) {
	t.Helper()
	if _, _, err := c.AddCollection(name); err != nil {
		t.Fatal(err)
	}
	if err := c.SetCollectionColor(name, "blue"); err != nil {
		t.Fatal(err)
	}
	if err := c.SetCollectionIcon(name, "folder"); err != nil {
		t.Fatal(err)
	}
	if err := c.SetCollectionProfile(name, "coding", "/tmp/x"); err != nil {
		t.Fatal(err)
	}
	dir := collectionctx.In(c.root).Dir(name)
	mustWrite(t, filepath.Join(dir, "instructions.md"), "hello")
	mustWrite(t, filepath.Join(dir, "memory", "m.md"), "mem")
}

func TestArchiveRestoreRoundTrip(t *testing.T) {
	c := CollectionsIn(t.TempDir())
	seedCollection(t, c, "Projet X")
	e, err := c.ArchiveCollection("projet x")
	if err != nil {
		t.Fatal(err)
	}
	if e.Name != "Projet X" || e.Color != "blue" || e.Icon != "folder" || e.Squad != "coding" || e.Cwd != "/tmp/x" || e.ArchivedAt.IsZero() {
		t.Fatalf("entry %+v", e)
	}
	names, _ := c.ListCollections()
	if len(names) != 0 {
		t.Fatalf("still active: %v", names)
	}
	if _, err := os.Stat(filepath.Join(c.root, "archive", "collections", "Projet X", "memory", "m.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(collectionctx.In(c.root).Dir("Projet X")); !os.IsNotExist(err) {
		t.Fatalf("active dir remains: %v", err)
	}
	if err := c.RestoreCollection("PROJET X"); err != nil {
		t.Fatal(err)
	}
	names, _ = c.ListCollections()
	if len(names) != 1 || names[0] != "Projet X" {
		t.Fatalf("names %v", names)
	}
	cols, _ := c.CollectionColors()
	icons, _ := c.CollectionIcons()
	sq, cwd := c.CollectionProfile("Projet X")
	if cols["Projet X"] != "blue" || icons["Projet X"] != "folder" || sq != "coding" || cwd != "/tmp/x" {
		t.Fatal("props lost")
	}
	dir := collectionctx.In(c.root).Dir("Projet X")
	if b, _ := os.ReadFile(filepath.Join(dir, "instructions.md")); string(b) != "hello" {
		t.Fatal("instructions lost")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "memory", "m.md")); string(b) != "mem" {
		t.Fatal("memory lost")
	}
	if l, _ := c.ListArchivedCollections(); len(l) != 0 {
		t.Fatalf("archive not empty: %v", l)
	}
}

func TestArchiveErrors(t *testing.T) {
	c := CollectionsIn(t.TempDir())
	if _, err := c.ArchiveCollection("nope"); !os.IsNotExist(err) {
		t.Fatalf("want ErrNotExist, got %v", err)
	}
	if _, err := c.ArchiveCollection("general"); err == nil {
		t.Fatal("General must fail")
	}
}

func TestArchivedNameCannotBeReused(t *testing.T) {
	c := CollectionsIn(t.TempDir())
	seedCollection(t, c, "Projet X")
	if _, err := c.ArchiveCollection("Projet X"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.AddCollection("projet x"); err != ErrArchivedName {
		t.Fatalf("add: %v", err)
	}
	if _, _, err := c.AddCollection("Other"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.RenameCollection("Other", "PROJET x"); err != ErrArchivedName {
		t.Fatalf("rename: %v", err)
	}
}

func TestCollectionStatus(t *testing.T) {
	c := CollectionsIn(t.TempDir())
	seedCollection(t, c, "Alpha")
	seedCollection(t, c, "Beta")
	if _, err := c.ArchiveCollection("Beta"); err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{"": "general", "GENERAL": "general", "alpha": "active", "BETA": "archived", "zzz": "deleted"} {
		if got := c.CollectionStatus(in); got != want {
			t.Errorf("%q: got %s want %s", in, got, want)
		}
	}
}

func TestDeleteArchivedCollection(t *testing.T) {
	c := CollectionsIn(t.TempDir())
	seedCollection(t, c, "Alpha")
	if _, err := c.ArchiveCollection("Alpha"); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteArchivedCollection("alpha"); err != nil {
		t.Fatal(err)
	}
	if l, _ := c.ListArchivedCollections(); len(l) != 0 {
		t.Fatal("entry remains")
	}
	if _, err := os.Stat(filepath.Join(c.root, "archive", "collections", "Alpha")); !os.IsNotExist(err) {
		t.Fatalf("dir remains: %v", err)
	}
	if c.CollectionStatus("Alpha") != "deleted" {
		t.Fatal("status")
	}
}

func TestRepairArchive(t *testing.T) {
	c := CollectionsIn(t.TempDir())
	seedCollection(t, c, "Both")
	// Simulate a crash after the archive entry was written: entry exists, name
	// still active, dir still active.
	collectionsMu.Lock()
	af, _ := c.loadArchiveLocked()
	af.Collections = append(af.Collections, ArchivedCollection{Name: "Both"})
	if err := c.saveArchiveLocked(af); err != nil {
		t.Fatal(err)
	}
	collectionsMu.Unlock()
	// Orphan dir in the archive tree, named in neither file.
	mustWrite(t, filepath.Join(c.root, "archive", "collections", "Orphan", "instructions.md"), "o")

	n, err := c.RepairArchive()
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("fixed %d", n)
	}
	if names, _ := c.ListCollections(); len(names) != 0 {
		t.Fatalf("still active: %v", names)
	}
	l, _ := c.ListArchivedCollections()
	got := map[string]ArchivedCollection{}
	for _, e := range l {
		got[e.Name] = e
	}
	if e := got["Both"]; e.Color != "blue" || e.Icon != "folder" || e.Squad != "coding" || e.Cwd != "/tmp/x" {
		t.Fatalf("props not copied: %+v", e)
	}
	if _, ok := got["Orphan"]; !ok {
		t.Fatal("orphan entry missing")
	}
	if _, err := os.Stat(filepath.Join(c.root, "archive", "collections", "Both", "memory", "m.md")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(c.root, "archive", "collections", "Orphan", "instructions.md")); string(b) != "o" {
		t.Fatal("orphan files lost")
	}
	if n, _ := c.RepairArchive(); n != 0 {
		t.Fatalf("not idempotent: %d", n)
	}
}

func TestArchiveCollectionRefusesExistingArchiveDir(t *testing.T) {
	c := CollectionsIn(t.TempDir())
	seedCollection(t, c, "Alpha")
	pre := filepath.Join(c.root, "archive", "collections", "Alpha")
	mustWrite(t, filepath.Join(pre, "memory", "old.md"), "old")
	before, _ := os.ReadFile(c.ArchivePath())
	if _, err := c.ArchiveCollection("Alpha"); err == nil {
		t.Fatal("want error")
	}
	after, _ := os.ReadFile(c.ArchivePath())
	if string(before) != string(after) {
		t.Fatalf("archive.json changed: %q -> %q", before, after)
	}
	if l, _ := c.ListCollections(); len(l) != 1 || l[0] != "Alpha" {
		t.Fatalf("active list %v", l)
	}
	if !exists(filepath.Join(collectionctx.In(c.root).Dir("Alpha"), "instructions.md")) {
		t.Fatal("active dir damaged")
	}
	if !exists(filepath.Join(pre, "memory", "old.md")) {
		t.Fatal("pre-existing archive dir damaged")
	}
}

func TestArchiveCollectionRestoresArchiveFileWhenMoveFails(t *testing.T) {
	c := CollectionsIn(t.TempDir())
	seedCollection(t, c, "Alpha")
	// A file where the archive's collections parent must be makes moveDir fail.
	mustWrite(t, filepath.Join(c.root, "archive", "collections"), "not a dir")
	if _, err := c.ArchiveCollection("Alpha"); err == nil {
		t.Fatal("want error")
	}
	if l, _ := c.ListArchivedCollections(); len(l) != 0 {
		t.Fatalf("archive entry left behind: %v", l)
	}
	if l, _ := c.ListCollections(); len(l) != 1 {
		t.Fatalf("active list %v", l)
	}
}

func TestCollectionStatusErrOnCorruptFile(t *testing.T) {
	c := CollectionsIn(t.TempDir())
	seedCollection(t, c, "Alpha")
	mustWrite(t, c.CollectionsPath(), "{not json")
	if _, err := c.CollectionStatusErr("Alpha"); err == nil {
		t.Fatal("want error")
	}
	if c.CollectionStatus("Alpha") != "deleted" {
		t.Fatal("legacy CollectionStatus keeps its answer")
	}
}
