package usercommands

import (
	"os"
	"regexp"
	"testing"
)

// Every built-in of the web composer (BUILTIN_SLASH_COMMANDS in web/app.js)
// runs before a user command of the same name, so the server must refuse that
// name: a user command saved under it would never run.
func TestEveryBuiltinIsReserved(t *testing.T) {
	src, err := os.ReadFile("../../web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	block := regexp.MustCompile(`(?s)const BUILTIN_SLASH_COMMANDS = \[(.*?)\n\];`).FindSubmatch(src)
	if block == nil {
		t.Fatal("BUILTIN_SLASH_COMMANDS not found in web/app.js")
	}
	names := regexp.MustCompile(`cmd: "/([a-z0-9_-]+)"`).FindAllSubmatch(block[1], -1)
	if len(names) < 10 {
		t.Fatalf("only %d built-ins parsed", len(names))
	}
	for _, m := range names {
		n := string(m[1])
		if _, ok := ReservedNames[n]; !ok {
			t.Errorf("built-in /%s is not in ReservedNames", n)
		}
		c := Command{Name: n, Prompt: "x"}
		if err := Validate(&c); err == nil {
			t.Errorf("Validate accepted a user command named %q", n)
		}
	}
}
