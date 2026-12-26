package hooks

import "testing"

func TestBashHooksCoverSecretCommands(t *testing.T) {
	for matcher, want := range map[string]int{"Bash": 1, "^Bash$": 1, "run_with_secret": 1, "Write|Edit": 0} {
		c, err := Parse([]byte(`{"hooks":{"PreToolUse":[{"matcher":"` + matcher + `","hooks":[{"type":"command","command":"true"}]}]}}`))
		if err != nil {
			t.Fatal(err)
		}
		if got := len(c.Match(PreToolUse, secretCommandTool)); got != want {
			t.Errorf("%q matched %d hooks, want %d", matcher, got, want)
		}
	}
}
