//go:build !windows

package secrets

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

// replaceable reports whether this account could change what is at path.
func replaceable(path string) bool {
	if real, err := filepath.EvalSymlinks(path); err == nil && real != path && replaceable(real) {
		return true
	}
	return unix.Access(path, unix.W_OK) == nil || unix.Access(filepath.Dir(path), unix.W_OK) == nil
}

// Run runs the command and gives it the password.
func Run(ctx context.Context, s Spec, secret string, timeout time.Duration, env []string) (Result, error) {
	prog, err := s.program()
	if err != nil {
		return Result{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, clampTimeout(timeout))
	defer cancel()
	cmd := exec.Command(prog, s.Argv[1:]...)
	cmd.Args[0] = s.Argv[0]
	cmd.Dir = s.Dir
	cmd.Env = append(os.Environ(), env...)

	var res Result
	if s.Via == ViaStdin {
		res, err = runStdin(ctx, cmd, s, secret)
	} else {
		res, err = runPrompt(ctx, cmd, secret)
	}
	if err != nil {
		return Result{}, err
	}
	if err := ctx.Err(); err != nil {
		if !errors.Is(err, context.DeadlineExceeded) {
			return Result{}, err
		}
		res.TimedOut = true
	}
	return res, nil
}

// stop kills the command's whole process group (it leads its own session).
func stop(cmd *exec.Cmd) { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }

func runStdin(ctx context.Context, cmd *exec.Cmd, s Spec, secret string) (Result, error) {
	text := secret + "\n"
	if s.Stdin != "" {
		text = strings.ReplaceAll(s.Stdin, Placeholder, secret)
	}
	var out capture
	cmd.Stdin = strings.NewReader(text)
	cmd.Stdout, cmd.Stderr = &out, &out
	// A new session: no terminal to prompt on, so the program cannot block on
	// one, and a group of its own to kill.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.WaitDelay = 3 * time.Second
	if err := cmd.Start(); err != nil {
		return Result{}, err
	}
	waited := make(chan struct{})
	go func() {
		_ = cmd.Wait() // the exit status is read below
		close(waited)
	}()
	select {
	case <-waited:
	case <-ctx.Done():
		stop(cmd)
	}
	code := reap(cmd, waited)
	return Result{Output: clean(out.bytes(), secret), ExitCode: code, Sent: true}, nil
}

// reap waits for a finished or killed command and returns its exit code. A
// command running as another user (sudo) cannot be killed from here, so the
// wait is bounded: -1 then means it may still be running.
func reap(cmd *exec.Cmd, waited <-chan struct{}) int {
	select {
	case <-waited:
		return cmd.ProcessState.ExitCode()
	case <-time.After(5 * time.Second):
		return -1
	}
}

// capture keeps the end of what is written to it. Locked, since a command that
// could not be killed may still be writing when the output is read.
type capture struct {
	mu  sync.Mutex
	buf []byte
}

func (c *capture) bytes() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]byte(nil), c.buf...)
}

func (c *capture) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.buf = append(c.buf, p...)
	if len(c.buf) > 2*maxCapture {
		c.buf = append([]byte(nil), c.buf[len(c.buf)-maxCapture:]...)
	}
	return len(p), nil
}

func runPrompt(ctx context.Context, cmd *exec.Cmd, secret string) (Result, error) {
	master, tty, err := pty.Open()
	if err != nil {
		return Result{}, err
	}
	defer master.Close()
	defer tty.Close()
	_ = pty.Setsize(master, &pty.Winsize{Cols: 200, Rows: 50})
	cmd.Stdin, cmd.Stdout, cmd.Stderr = tty, tty, tty
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		return Result{}, err
	}

	data := make(chan []byte)
	quit := make(chan struct{})
	defer close(quit)
	go func() {
		defer close(data)
		for {
			b := make([]byte, 4096)
			n, err := master.Read(b)
			if n > 0 {
				select {
				case data <- b[:n]:
				case <-quit:
					return
				}
			}
			if err != nil && !errors.Is(err, io.ErrNoProgress) {
				return
			}
		}
	}()
	waited := make(chan struct{})
	go func() {
		_ = cmd.Wait() // the exit status is read below
		close(waited)
	}()
	// Set to nil below once handled, so the goroutines keep their own names.
	chunks, exited := data, waited

	var (
		out  capture
		res  Result
		from int // where the output after the password starts
	)
	// tick re-checks a prompt whose program had not stopped echoing yet.
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	var promptSince time.Time
	check := func() (stopNow bool) {
		tail := out.buf[min(from, len(out.buf)):]
		if !atPrompt(tail) {
			promptSince = time.Time{}
			return false
		}
		if res.Sent {
			res.Refused = true
			return true
		}
		// Only a terminal that hides typing gets the password: a program that
		// echoes would print it.
		if echoOff(tty) {
			if _, err := io.WriteString(master, secret+"\n"); err != nil {
				return true
			}
			res.Sent = true
			from = len(out.buf)
			return false
		}
		if promptSince.IsZero() {
			promptSince = time.Now()
		}
		if time.Since(promptSince) > echoWait {
			res.Echoing = true
			return true
		}
		return false
	}

	// The master never reports the end while tty is open here, so the end is
	// the program's exit (or its kill) followed by a short drain: until 100 ms
	// without output, one second at most (a child may keep writing).
	var drain <-chan time.Time
	var drainEnd time.Time
	finish := func() {
		if drain == nil {
			drain, drainEnd = time.After(100*time.Millisecond), time.Now().Add(time.Second)
		}
	}
	timeUp := ctx.Done()
	for chunks != nil {
		select {
		case b, ok := <-chunks:
			if !ok {
				chunks = nil
				continue
			}
			if len(out.buf)+len(b) > 2*maxCapture {
				from = 0
			}
			_, _ = out.Write(b)
			if drain != nil {
				if time.Now().After(drainEnd) {
					chunks = nil
				}
				drain = time.After(100 * time.Millisecond)
			} else if check() {
				stop(cmd)
				finish()
			}
		case <-tick.C:
			if drain == nil && check() {
				stop(cmd)
				finish()
			}
		case <-timeUp:
			timeUp = nil
			stop(cmd)
			finish()
		case <-exited:
			exited = nil
			finish()
		case <-drain:
			chunks = nil
		}
	}
	// Closing the terminal hangs up a command that could not be killed.
	master.Close()
	tty.Close()
	res.ExitCode = reap(cmd, waited)
	res.Output = clean(bytes.TrimSpace(out.buf), secret)
	return res, nil
}

func echoOff(tty *os.File) bool {
	t, err := unix.IoctlGetTermios(int(tty.Fd()), ioctlGetTermios)
	return err == nil && t.Lflag&unix.ECHO == 0
}
