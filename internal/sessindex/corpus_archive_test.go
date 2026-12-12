package sessindex

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/blouargant/omnis/internal/paths"
)

func TestListSessionIDsIncludesArchive(t *testing.T) {
	t.Setenv("OMNIS_HOME", t.TempDir())
	for _, d := range []string{paths.LogsDir(), paths.ArchiveLogsDir()} {
		_ = os.MkdirAll(d, 0755)
	}
	body := `{"turns":[{"user_text":"a","assistant_text":"b"}]}`
	_ = os.WriteFile(filepath.Join(paths.LogsDir(), "conversation_x.json"), []byte(body), 0644)
	_ = os.WriteFile(filepath.Join(paths.ArchiveLogsDir(), "conversation_y.json"), []byte(body), 0644)
	ids := listSessionIDs()
	if len(ids) != 2 || ids[0] != "x" || ids[1] != "y" {
		t.Fatalf("ids = %v", ids)
	}
	if convPath("y") != filepath.Join(paths.ArchiveLogsDir(), "conversation_y.json") {
		t.Fatalf("convPath = %s", convPath("y"))
	}
}
