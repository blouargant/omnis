//go:build !unix

package runreg

const supported = false

func alive(int) bool { return false }

func runsExe(int, string) bool { return false }

func sendReload(int) error { return ErrUnsupported }
