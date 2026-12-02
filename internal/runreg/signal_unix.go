//go:build unix

package runreg

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

const supported = true

// alive reports whether a process with this pid exists (EPERM means it
// exists but belongs to another account).
func alive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// runsExe reports whether pid still runs the executable recorded in its run
// file. A pid reused by another program must not get SIGHUP, whose default
// action terminates the process.
func runsExe(pid int, exe string) bool {
	if exe == "" {
		return false
	}
	want := resolve(exe)
	if runtime.GOOS == "linux" {
		got, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe")
		if err != nil {
			return false
		}
		// A binary replaced by an upgrade shows as "<path> (deleted)".
		got = strings.TrimSuffix(got, " (deleted)")
		return got == want || resolve(got) == want
	}
	out, err := exec.Command("ps", "-o", "comm=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return false
	}
	comm := strings.TrimSpace(string(out))
	return comm == want || filepath.Base(comm) == filepath.Base(want)
}

func resolve(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

func sendReload(pid int) error { return syscall.Kill(pid, syscall.SIGHUP) }
