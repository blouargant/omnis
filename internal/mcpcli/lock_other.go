//go:build !unix

package mcpcli

import "sync"

var configMu sync.Mutex

// lockConfig serialises writes within this process only (no flock here).
func lockConfig() (func(), error) {
	configMu.Lock()
	return configMu.Unlock, nil
}
