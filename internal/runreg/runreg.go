// Package runreg records the omnis-server processes running on a given
// $OMNIS_HOME and asks them to reload their config.
//
// Each server writes $OMNIS_HOME/run/omnis-server-<pid>.json at boot and
// removes it on a clean exit; it reloads its config on SIGHUP. A command
// that changed the config (`omnis mcp add`) calls SignalReload, which
// signals every live server and prunes run files left by dead ones. No
// network and no token are needed: only the account owning the processes
// can signal them. Unix only — elsewhere Register is a no-op and
// SignalReload returns ErrUnsupported.
package runreg

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Info is the content of one run file.
type Info struct {
	PID      int       `json:"pid"`
	Exe      string    `json:"exe"` // the server's executable; a pid now running another program is not signalled
	Cwd      string    `json:"cwd"` // the server's working directory: it reads that directory's .agents
	Addr     string    `json:"addr"`
	BasePath string    `json:"base_path"`
	Started  time.Time `json:"started"`
}

// ErrUnsupported is returned by SignalReload where signals are unavailable.
var ErrUnsupported = errors.New("reload signal not supported on this platform")

const prefix = "omnis-server-"

func runDir(home string) string { return filepath.Join(home, "run") }

func itoa(n int) string { return strconv.Itoa(n) }

func runFile(home string, pid int) string {
	return filepath.Join(runDir(home), prefix+itoa(pid)+".json")
}

// Register writes the run file of info.PID and returns a function that
// removes it. On platforms without signals it does nothing.
func Register(home string, info Info) (func(), error) {
	if !supported {
		return func() {}, nil
	}
	if err := os.MkdirAll(runDir(home), 0o700); err != nil {
		return func() {}, err
	}
	b, err := json.Marshal(info)
	if err != nil {
		return func() {}, err
	}
	p := runFile(home, info.PID)
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return func() {}, err
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return func() {}, err
	}
	return func() { _ = os.Remove(p) }, nil
}

// Live returns the servers whose process is alive and still runs the
// recorded executable, removing the other run files (process gone, pid
// reused by another program, a file name that disagrees with its pid,
// unreadable content).
func Live(home string) ([]Info, error) {
	entries, err := os.ReadDir(runDir(home))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Info
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".json") {
			continue
		}
		p := filepath.Join(runDir(home), name)
		b, err := os.ReadFile(p)
		var info Info
		if err != nil || json.Unmarshal(b, &info) != nil || info.PID <= 0 || name != prefix+itoa(info.PID)+".json" || !alive(info.PID) || !runsExe(info.PID, info.Exe) {
			_ = os.Remove(p)
			continue
		}
		out = append(out, info)
	}
	return out, nil
}

// SignalReload sends the reload signal to every live server and returns how
// many were signalled.
func SignalReload(home string) (int, error) {
	return SignalReloadIf(home, nil)
}

// SignalReloadIf is SignalReload limited to the live servers keep accepts
// (all of them when keep is nil).
func SignalReloadIf(home string, keep func(Info) bool) (int, error) {
	if !supported {
		return 0, ErrUnsupported
	}
	live, err := Live(home)
	if err != nil {
		return 0, err
	}
	n := 0
	var firstErr error
	for _, info := range live {
		if keep != nil && !keep(info) {
			continue
		}
		if err := sendReload(info.PID); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		n++
	}
	return n, firstErr
}
