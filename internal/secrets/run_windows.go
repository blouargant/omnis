//go:build windows

package secrets

import (
	"context"
	"errors"
	"time"
)

// replaceable is conservative: file permissions are not checked on Windows.
func replaceable(string) bool { return true }

// Run is not available: there is no terminal to answer a prompt on.
func Run(context.Context, Spec, string, time.Duration, []string) (Result, error) {
	return Result{}, errors.New("sending a password to a command is not supported on Windows")
}
