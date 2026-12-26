//go:build linux

package secrets

import "golang.org/x/sys/unix"

const ioctlGetTermios = unix.TCGETS
