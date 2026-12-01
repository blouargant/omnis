package cli

import (
	"fmt"
	"io"
	"os/exec"
	"runtime"

	mcpcfg "github.com/blouargant/omnis/internal/mcp"
)

// OAuthEnv returns the OAuth environment of a single-user terminal surface
// (the CLI and the TUI) and the function that releases it. Sign-ins use a
// loopback listener on 127.0.0.1; the sign-in URL is always written to out and
// the system browser is opened when one is available.
func OAuthEnv(out io.Writer) (*mcpcfg.OAuthEnv, func()) {
	lb := mcpcfg.NewLoopback(openBrowser, out)
	return mcpcfg.LoopbackEnv(lb), lb.Close
}

// InstallOAuth installs the loopback OAuth environment on pool and returns
// the function that removes it and closes the listener.
func InstallOAuth(pool *mcpcfg.Pool, out io.Writer) func() {
	if pool == nil {
		return func() {}
	}
	env, closeFn := OAuthEnv(out)
	pool.SetOAuth(env)
	return func() {
		pool.SetOAuth(nil)
		closeFn()
	}
}

// openBrowser opens url with the platform's opener; an error only means the
// user has to follow the printed URL.
func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "linux":
		cmd = exec.Command("xdg-open", url)
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		return fmt.Errorf("no browser opener on %s", runtime.GOOS)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
