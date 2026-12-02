//go:build !unix

package main

import (
	"context"
	"os"
)

// catchReloadSignal returns nil where there is no SIGHUP.
func catchReloadSignal() <-chan os.Signal { return nil }

// serveReloadSignal is a no-op where there is no SIGHUP.
func serveReloadSignal(context.Context, <-chan os.Signal, func(context.Context) error) {}
