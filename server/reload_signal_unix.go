//go:build unix

package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"
)

// watchReloadSignal reloads the config on every SIGHUP until ctx ends. It is
// how `omnis mcp add/remove` reaches a running server (internal/runreg). A
// failed reload is logged and the watcher keeps going. ready (optional) is
// closed once the signal is being caught.
func watchReloadSignal(ctx context.Context, reload func(context.Context) error, ready chan<- struct{}) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGHUP)
	defer signal.Stop(ch)
	if ready != nil {
		close(ready)
	}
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
