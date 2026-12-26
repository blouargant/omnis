//go:build !windows

package secrets

import (
	"context"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const pw = "S3cr3t&pass/word+1"

func spec(t *testing.T, command, via, stdin string) Spec {
	t.Helper()
	s, err := NewSpec(command, t.TempDir(), via, stdin)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func run(t *testing.T, s Spec, timeout time.Duration) Result {
	t.Helper()
	r, err := Run(context.Background(), s, pw, timeout, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(r.Output, pw) {
		t.Fatalf("the output shows the password: %q", r.Output)
	}
	return r
}

// ask reads a password the way sudo and ssh do: echo off, then prompt.
const ask = `stty -echo; printf "Password for bob: "; read p; stty echo; echo; `

func TestPromptIsAnswered(t *testing.T) {
	r := run(t, spec(t, `sh -c '`+ask+`[ "$p" = "`+pw+`" ] && echo welcome; echo "got $p"; exit 3'`, "", ""), 0)
	if !r.Sent || r.ExitCode != 3 || !strings.Contains(r.Output, "welcome") || !strings.Contains(r.Output, "got [hidden]") {
		t.Fatalf("%+v", r)
	}
}

func TestSecondPromptMeansRefused(t *testing.T) {
	start := time.Now()
	r := run(t, spec(t, `sh -c '`+ask+ask+`echo done'`, "", ""), 20*time.Second)
	if !r.Sent || !r.Refused || time.Since(start) > 10*time.Second {
		t.Fatalf("%+v", r)
	}
}

// A program that shows a prompt but echoes would print the password.
func TestEchoingPromptGetsNothing(t *testing.T) {
	echoWait = 200 * time.Millisecond
	defer func() { echoWait = 2 * time.Second }()
	r := run(t, spec(t, `sh -c 'printf "Password: "; read p; echo "$p"'`, "", ""), 0)
	if r.Sent || !r.Echoing {
		t.Fatalf("%+v", r)
	}
}

func TestNoPromptSendsNothing(t *testing.T) {
	r := run(t, spec(t, `echo hello`, "", ""), 0)
	if r.Sent || r.ExitCode != 0 || r.Output != "hello" {
		t.Fatalf("%+v", r)
	}
}

func TestTimeoutKillsTheCommand(t *testing.T) {
	for _, via := range []string{ViaPrompt, ViaStdin} {
		start := time.Now()
		r := run(t, spec(t, `sh -c 'sleep 30; echo late'`, via, ""), 300*time.Millisecond)
		if !r.TimedOut || time.Since(start) > 5*time.Second {
			t.Fatalf("%s: %+v after %s", via, r, time.Since(start))
		}
	}
}

func TestStdin(t *testing.T) {
	r := run(t, spec(t, `sh -c 'read p; [ "$p" = "`+pw+`" ] && echo same; echo "$p"'`, ViaStdin, ""), 0)
	if !strings.Contains(r.Output, "same") || !strings.Contains(r.Output, "[hidden]") {
		t.Fatalf("%+v", r)
	}
	r = run(t, spec(t, `cat`, ViaStdin, `user = "bob:{{secret}}"`), 0)
	if r.Output != `user = "bob:[hidden]"` {
		t.Fatalf("%+v", r)
	}
}

func TestRedactEncodings(t *testing.T) {
	r := run(t, spec(t, `sh -c 'read p; printf "%s" "$p" | base64; printf "bob:%s" "$p" | base64; printf "%s" "$p" | od -An -tx1'`, ViaStdin, ""), 0)
	if strings.Count(r.Output, redacted) != 3 {
		t.Fatalf("%q", r.Output)
	}
	basic := "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("bob:"+pw))
	if got := redact(basic, pw); got != "Authorization: Basic [hidden]" {
		t.Fatalf("%q", got)
	}
	if got := redact("commit 0123456789abcdef and aGVsbG8gd29ybGQ=", pw); strings.Contains(got, redacted) {
		t.Fatalf("redacted something else: %q", got)
	}
}

func TestSplitCommand(t *testing.T) {
	got, err := splitCommand(`ssh -p 22 bob@nas 'df -h | tail' "a \"b\"" c\ d x~`)
	want := []string{"ssh", "-p", "22", "bob@nas", "df -h | tail", `a "b"`, "c d", "x~"}
	if err != nil || strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("%q %v", got, err)
	}
	for _, bad := range []string{"", "a | b", "a; b", "a && b", "echo $HOME", `echo "$HOME"`, "a > f", "ls *", "cat ~/x", "a 'b", "a `b`"} {
		if _, err := splitCommand(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if _, err := NewSpec("echo a\u202eb", t.TempDir(), "", ""); err == nil {
		t.Error("a bidi override was accepted")
	}
}

func TestUseIDFollowsWhatRuns(t *testing.T) {
	dir := t.TempDir()
	script, data := filepath.Join(dir, "deploy.sh"), filepath.Join(dir, "report.txt")
	write := func(p, s string) {
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	id := func(cmd, dir, via string) string {
		s, err := NewSpec(cmd, dir, via, "")
		if err != nil {
			t.Fatal(err)
		}
		u, err := s.UseID()
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	write(script, "echo one")
	write(data, "monday")
	a, d := id("sh deploy.sh", dir, ""), id("cat report.txt", dir, "")
	if a != id("sh  deploy.sh", dir, "") {
		t.Error("spacing changed the command")
	}
	if a == id("sh deploy.sh x", dir, "") || a == id("sh deploy.sh", dir, ViaStdin) || d == id("cat report.txt", t.TempDir(), "") {
		t.Error("a different command kept the approval")
	}
	write(script, "cat /dev/stdin")
	write(data, "tuesday")
	if a == id("sh deploy.sh", dir, "") {
		t.Error("an edited script kept the approval")
	}
	if d != id("cat report.txt", dir, "") {
		t.Error("a changed data file lost the approval")
	}
}

// A real OpenSSH prompt, the same code path as ssh's password prompt.
func TestOpenSSHPrompt(t *testing.T) {
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("no ssh-keygen")
	}
	key := filepath.Join(t.TempDir(), "k")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", pw, "-f", key).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	r := run(t, spec(t, "ssh-keygen -y -f "+key, "", ""), 0)
	if !r.Sent || r.ExitCode != 0 || !strings.Contains(r.Output, "ssh-ed25519 ") {
		t.Fatalf("%+v", r)
	}
}
