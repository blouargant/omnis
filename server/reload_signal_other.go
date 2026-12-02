//go:build !unix

package main

import "context"

// watchReloadSignal is a no-op where there is no SIGHUP.
func watchReloadSignal(_ context.Context, _ func(context.Context) error, ready chan<- struct{}) {
	if ready != nil {
		close(ready)
	}
}
