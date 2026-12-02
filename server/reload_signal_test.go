//go:build unix

package main

import (
	"context"
	"errors"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func waitCalls(t *testing.T, calls *atomic.Int32, want int32) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for calls.Load() < want {
		if time.Now().After(deadline) {
			t.Fatalf("reload calls = %d, want %d", calls.Load(), want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestWatchReloadSignalCallsReload(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var calls atomic.Int32
	ch := catchReloadSignal()
	go serveReloadSignal(ctx, ch, func(context.Context) error {
		if calls.Add(1) == 1 {
			return errors.New("first reload fails")
		}
		return nil
	})
	if err := syscall.Kill(syscall.Getpid(), syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	waitCalls(t, &calls, 1)
	// A failed reload must not stop the watcher.
	if err := syscall.Kill(syscall.Getpid(), syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	waitCalls(t, &calls, 2)
}

// A SIGHUP that arrives while the server is still booting (a restart keeps
// its pid and its run file) must not terminate it: it is caught at once and
// served as a reload once the server can reload.
func TestReloadSignalDuringBootIsHeld(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := catchReloadSignal()
	if err := syscall.Kill(syscall.Getpid(), syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond) // still "booting": no reload yet
	var calls atomic.Int32
	go serveReloadSignal(ctx, ch, func(context.Context) error { calls.Add(1); return nil })
	waitCalls(t, &calls, 1)
}
