package sessions

import (
	"os"
	"path/filepath"
	"testing"
)

func iconStore(t *testing.T) *Collections {
	t.Helper()
	c := CollectionsIn(t.TempDir())
	if _, _, err := c.AddCollection("Veille"); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestSetCollectionIcon(t *testing.T) {
	c := iconStore(t)
	if err := c.SetCollectionIcon("veille", "leaf"); err != nil {
		t.Fatal(err)
	}
	icons, _ := c.CollectionIcons()
	if icons["Veille"] != "leaf" {
		t.Fatalf("icons = %v", icons)
	}
	if err := c.SetCollectionIcon("Veille", ""); err != nil {
		t.Fatal(err)
	}
	icons, _ = c.CollectionIcons()
	if _, ok := icons["Veille"]; ok {
		t.Fatalf("icon not cleared: %v", icons)
	}
}

func TestCollectionIconRejectsBadShape(t *testing.T) {
	c := iconStore(t)
	for _, bad := range []string{"../x", "Leaf", "a b", "-x"} {
		if err := c.SetCollectionIcon("Veille", bad); err == nil {
			t.Errorf("SetCollectionIcon(%q) accepted", bad)
		}
	}
}

func TestCollectionIconUnknownCollection(t *testing.T) {
	c := iconStore(t)
	if err := c.SetCollectionIcon("Ghost", "leaf"); err == nil {
		t.Fatal("unknown collection accepted")
	}
}

func TestRenameKeepsIcon(t *testing.T) {
	c := iconStore(t)
	_ = c.SetCollectionIcon("Veille", "leaf")
	if _, _, err := c.RenameCollection("Veille", "Watch"); err != nil {
		t.Fatal(err)
	}
	icons, _ := c.CollectionIcons()
	if icons["Watch"] != "leaf" || icons["Veille"] != "" {
		t.Fatalf("icons after rename = %v", icons)
	}
}

func TestRemoveDropsIcon(t *testing.T) {
	c := iconStore(t)
	_ = c.SetCollectionIcon("Veille", "leaf")
	if _, _, err := c.RemoveCollection("Veille"); err != nil {
		t.Fatal(err)
	}
	icons, _ := c.CollectionIcons()
	if len(icons) != 0 {
		t.Fatalf("icons after remove = %v", icons)
	}
}

func TestPruneDropsOrphanIcon(t *testing.T) {
	dir := t.TempDir()
	raw := `{"collections":["Veille"],"icons":{"Ghost":"leaf","Veille":"car"}}`
	if err := os.WriteFile(filepath.Join(dir, "collections.json"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	c := CollectionsIn(dir)
	if err := c.SetCollectionColor("Veille", "blue"); err != nil {
		t.Fatal(err)
	}
	icons, _ := c.CollectionIcons()
	if _, ok := icons["Ghost"]; ok || icons["Veille"] != "car" {
		t.Fatalf("icons after prune = %v", icons)
	}
}

func TestCaseOnlyRenameKeepsIcon(t *testing.T) {
	c := CollectionsIn(t.TempDir())
	_, _, _ = c.AddCollection("work")
	_ = c.SetCollectionIcon("work", "leaf")
	_ = c.SetCollectionColor("work", "blue")
	if _, _, err := c.RenameCollection("work", "Work"); err != nil {
		t.Fatal(err)
	}
	icons, _ := c.CollectionIcons()
	colors, _ := c.CollectionColors()
	if icons["Work"] != "leaf" || len(icons) != 1 || colors["Work"] != "blue" || len(colors) != 1 {
		t.Fatalf("icons %v colors %v", icons, colors)
	}
}
