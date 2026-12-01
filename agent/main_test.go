package agent

import (
	"github.com/blouargant/omnis/internal/sandbox"
	"os"
	"testing"
)

// TestMain keeps the developer's installed Agent-Skills registry (and the
// Claude Code plugins under it) out of every test: a test that wants plugins
// points OMNIS_AGENTSKILLS_DIR at a fixture itself. OMNIS_HOME is a temp dir
// so no test writes under the developer's real ~/.omnis (a test that needs its
// own home sets it with t.Setenv).
func TestMain(m *testing.M) {
	sandbox.MaybeRunHelper()
	os.Setenv("OMNIS_AGENTSKILLS_DIR", "")
	home, err := os.MkdirTemp("", "omnis-test-home-")
	if err != nil {
		panic(err)
	}
	os.Setenv("OMNIS_HOME", home)
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}
