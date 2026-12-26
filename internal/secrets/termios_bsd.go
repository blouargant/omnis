//go:build !linux && !windows

package secrets

import "golang.org/x/sys/unix"

const ioctlGetTermios = unix.TIOCGETA
