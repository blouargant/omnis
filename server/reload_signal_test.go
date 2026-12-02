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

func TestWatchReloadSignalCallsReload(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var calls atomic.Int32
	ready := make(chan struct{})
	go watchReloadSignal(ctx, func(context.Context) error {
		if calls.Add(1) == 1 {
			return errors.New("first reload fails")
		}
		return nil
	}, ready)
	<-ready
	waitCalls := func(want int32) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for calls.Load() < want {
			if time.Now().After(deadline) {
				t.Fatalf("reload calls = %d, want %d", calls.Load(), want)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	if err := syscall.Kill(syscall.Getpid(), syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	waitCalls(1)
	// A failed reload must not stop the watcher.
	if err := syscall.Kill(syscall.Getpid(), syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	waitCalls(2)
}
