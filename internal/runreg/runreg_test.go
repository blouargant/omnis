//go:build unix

package runreg

import (
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestRegisterAndUnregister(t *testing.T) {
	home := t.TempDir()
	unregister, err := Register(home, Info{PID: os.Getpid(), Exe: self(t), Addr: ":8080", Started: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(home, "run", "omnis-server-"+itoa(os.Getpid())+".json")
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("run file missing: %v", err)
	}
	live, err := Live(home)
	if err != nil || len(live) != 1 || live[0].Addr != ":8080" {
		t.Fatalf("Live = %v, %v", live, err)
	}
	unregister()
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatalf("run file still there: %v", err)
	}
}

func TestLivePrunesDeadPID(t *testing.T) {
	home := t.TempDir()
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	dead := cmd.Process.Pid
	if _, err := Register(home, Info{PID: dead}); err != nil {
		t.Fatal(err)
	}
	live, err := Live(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(live) != 0 {
		t.Fatalf("dead pid listed: %v", live)
	}
	if _, err := os.Stat(filepath.Join(home, "run", "omnis-server-"+itoa(dead)+".json")); !os.IsNotExist(err) {
		t.Fatal("stale run file not removed")
	}
	n, err := SignalReload(home)
	if err != nil || n != 0 {
		t.Fatalf("SignalReload = %d, %v", n, err)
	}
}

func TestSignalReloadSignalsLive(t *testing.T) {
	home := t.TempDir()
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGHUP)
	defer signal.Stop(ch)
	if _, err := Register(home, Info{PID: os.Getpid(), Exe: self(t)}); err != nil {
		t.Fatal(err)
	}
	n, err := SignalReload(home)
	if err != nil || n != 1 {
		t.Fatalf("SignalReload = %d, %v", n, err)
	}
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("no SIGHUP received")
	}
}

// A pid reused by another program must never be signalled: SIGHUP's default
// action terminates the process.
func TestLiveIgnoresReusedPID(t *testing.T) {
	home := t.TempDir()
	if _, err := Register(home, Info{PID: os.Getpid(), Exe: "/nonexistent/other-program"}); err != nil {
		t.Fatal(err)
	}
	live, err := Live(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(live) != 0 {
		t.Fatalf("process of another program listed: %v", live)
	}
}

func self(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exe
}

// M1: a run file whose name and content disagree on the pid is never trusted.
func TestLiveIgnoresPIDMismatch(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	body := `{"pid":` + itoa(os.Getpid()) + `,"exe":"` + self(t) + `"}`
	p := filepath.Join(home, "run", "omnis-server-1"+itoa(os.Getpid())+".json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	live, err := Live(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(live) != 0 {
		t.Fatalf("mismatched run file trusted: %v", live)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatal("mismatched run file not removed")
	}
}

// M4: a change to one project's .agents reloads only the servers started in
// that directory.
func TestSignalReloadIfFiltersByCwd(t *testing.T) {
	home := t.TempDir()
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGHUP)
	defer signal.Stop(ch)
	if _, err := Register(home, Info{PID: os.Getpid(), Exe: self(t), Cwd: "/elsewhere"}); err != nil {
		t.Fatal(err)
	}
	n, err := SignalReloadIf(home, func(i Info) bool { return i.Cwd == "/this/project" })
	if err != nil || n != 0 {
		t.Fatalf("SignalReloadIf = %d, %v", n, err)
	}
	select {
	case <-ch:
		t.Fatal("a server of another directory was signalled")
	case <-time.After(200 * time.Millisecond):
	}
	n, err = SignalReloadIf(home, func(i Info) bool { return i.Cwd == "/elsewhere" })
	if err != nil || n != 1 {
		t.Fatalf("SignalReloadIf = %d, %v", n, err)
	}
	<-ch
}
