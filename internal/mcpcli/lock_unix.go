//go:build unix

package mcpcli

import (
	"os"
	"path/filepath"
	"syscall"

	"github.com/blouargant/omnis/internal/paths"
)

// lockConfig serialises the read-modify-write of mcp_config.json across
// processes (two `omnis mcp` commands at once) with an flock on
// $OMNIS_HOME/mcp_config.json.lock, whatever layer is written.
func lockConfig() (func(), error) {
	home := paths.Home()
	if err := os.MkdirAll(home, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(home, filename+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}
