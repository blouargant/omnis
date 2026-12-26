package secrets

import (
	"regexp"
	"strings"
	"time"
)

// Result is how a command ended. Output never holds the password.
type Result struct {
	Output   string
	ExitCode int
	// Sent: the password was given to the command.
	Sent bool
	// Refused: the command asked for a password again after it was sent.
	Refused bool
	// Echoing: the command showed a password prompt but would have displayed
	// what is typed, so nothing was sent.
	Echoing  bool
	TimedOut bool
}

const (
	defaultTimeout = 120 * time.Second
	maxTimeout     = 600 * time.Second
	maxOutput      = 30000
	// maxCapture bounds what is kept while the command runs.
	maxCapture = 1 << 20
)

// echoWait is how long a program may take to stop echoing after its prompt.
var echoWait = 2 * time.Second

// promptRE matches a password prompt at the very end of the output.
var promptRE = regexp.MustCompile(`(?i)(password|passphrase|passcode|mot de passe|passwort|contraseña|\bpin\b)[^\r\n]*[:：]\s*$`)

func atPrompt(out []byte) bool {
	if len(out) > 512 {
		out = out[len(out)-512:]
	}
	return promptRE.Match(ansiRE.ReplaceAll(out, nil))
}

// clean redacts the whole output, then keeps its end: cutting first could leave
// half a password the redaction would not recognise.
func clean(raw []byte, secret string) string {
	s := strings.ReplaceAll(string(raw), "\r\n", "\n")
	s = strings.TrimSpace(redact(s, secret))
	if len(s) > maxOutput {
		s = s[len(s)-maxOutput:]
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			s = s[i+1:]
		}
		s = "[Output truncated: end only]\n" + strings.ToValidUTF8(s, "")
	}
	return s
}

func clampTimeout(d time.Duration) time.Duration {
	if d <= 0 {
		return defaultTimeout
	}
	return min(d, maxTimeout)
}
