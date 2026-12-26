package permissions

import (
	"strings"
	"testing"
)

// run_with_secret asks for itself, so ask rules raise no second card; what
// refuses a shell command still refuses it.
func TestSecretCommandGate(t *testing.T) {
	const rules = `"ask":["Bash(ssh *)"],"deny":["Bash(shutdown *)",{"regex":"\\bmkfs\\b","tools":["Bash"]}]`
	for _, c := range []struct {
		mode, command string
		deny          bool
	}{
		{"acceptEdits", "ssh nas uptime", false},
		{"default", "psql -W", false},
		{"auto", "psql -W", false},
		{"bypassPermissions", "ssh nas uptime", false},
		{"bypassPermissions", "shutdown now", true},
		{"default", "sudo mkfs /dev/x", true},
		{"plan", "ssh nas uptime", true},
		{"dontAsk", "psql -W", true},
	} {
		doc := `{"permissions":{` + rules + `,"defaultMode":"` + c.mode + `"}}`
		out, asks := runGate(t, doc, SecretCommandTool, false, map[string]any{"command": c.command, "secret": "nas"})
		if asks != 0 {
			t.Errorf("%s %q: %d cards", c.mode, c.command, asks)
		}
		denied := out != nil && strings.HasPrefix(out["output"].(string), DeniedPrefix)
		if denied != c.deny {
			t.Errorf("%s %q: out=%v, want deny=%v", c.mode, c.command, out, c.deny)
		}
	}
}
