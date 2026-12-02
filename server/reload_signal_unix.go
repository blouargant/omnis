//go:build unix

package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"
)

// catchReloadSignal starts catching SIGHUP and queues it (at most one
// pending). Call it first thing at boot: SIGHUP's default action terminates
// the process, and `omnis mcp add/remove` (internal/runreg) may signal a
// server that is still booting — a restart re-execs with the same pid while
// its run file is still in place.
func catchReloadSignal() <-chan os.Signal {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGHUP)
	return ch
}

// serveReloadSignal reloads the config for every SIGHUP received on ch until
// ctx ends. A failed reload is logged and the loop keeps going.
func serveReloadSignal(ctx context.Context, ch <-chan os.Signal, reload func(context.Context) error) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-ch:
			if err := reload(ctx); err != nil {
				log.Printf("server: SIGHUP reload failed: %v", err)
			}
		}
	}
}
