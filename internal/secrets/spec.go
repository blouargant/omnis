package secrets

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode"
)

// How the password reaches the command.
const (
	// ViaPrompt answers the program's own password prompt on a terminal (sudo,
	// ssh, psql…), and only once the program has stopped echoing.
	ViaPrompt = "prompt"
	// ViaStdin writes it to the program's standard input.
	ViaStdin = "stdin"
)

// Placeholder stands for the password in a stdin text.
const Placeholder = "{{secret}}"

// Spec is one command that needs a password. There is deliberately no way to
// pass it as an argument or an environment variable: any process of the same
// Unix account could read both.
type Spec struct {
	Command string
	Argv    []string
	Dir     string
	Via     string
	// Stdin is the text written for ViaStdin, holding Placeholder; empty means
	// the password alone on a line.
	Stdin string
}

// NewSpec parses and checks a command line.
func NewSpec(command, dir, via, stdin string) (Spec, error) {
	command = strings.TrimSpace(command)
	for _, text := range []string{command, stdin, dir} {
		for _, r := range text {
			// The user approves what the card shows, so nothing invisible or
			// reordering may be in it.
			if r != '\n' && r != '\t' && !unicode.IsPrint(r) {
				return Spec{}, fmt.Errorf("the command holds an invisible character (%U)", r)
			}
		}
	}
	argv, err := splitCommand(command)
	if err != nil {
		return Spec{}, err
	}
	switch via {
	case "":
		via = ViaPrompt
	case ViaPrompt, ViaStdin:
	default:
		return Spec{}, fmt.Errorf("via must be %q or %q", ViaPrompt, ViaStdin)
	}
	if stdin != "" {
		if via != ViaStdin {
			return Spec{}, errors.New(`stdin needs via "stdin"`)
		}
		if !strings.Contains(stdin, Placeholder) {
			return Spec{}, fmt.Errorf("stdin must hold %s where the password goes", Placeholder)
		}
	}
	if dir, err = filepath.Abs(dir); err != nil {
		return Spec{}, err
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return Spec{}, fmt.Errorf("no such directory: %s", dir)
	}
	return Spec{Command: command, Argv: argv, Dir: dir, Via: via, Stdin: stdin}, nil
}

// splitCommand cuts a command line into words with the shell's quoting. The
// command is not run by a shell, so an unquoted operator or expansion is an
// error rather than a literal the caller did not mean.
func splitCommand(s string) ([]string, error) {
	var words []string
	var cur strings.Builder
	inWord := false
	unsupported := func(r rune) error {
		return fmt.Errorf("the command is not run by a shell, so %q is not supported: quote it, or run sh -c '…'", string(r))
	}
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch r {
		case ' ', '\t', '\n':
			if inWord {
				words = append(words, cur.String())
				cur.Reset()
				inWord = false
			}
		case '\'':
			inWord = true
			for i++; i < len(rs) && rs[i] != '\''; i++ {
				cur.WriteRune(rs[i])
			}
			if i >= len(rs) {
				return nil, errors.New("unclosed quote in the command")
			}
		case '"':
			inWord = true
			for i++; i < len(rs) && rs[i] != '"'; i++ {
				switch {
				case rs[i] == '$' || rs[i] == '`':
					return nil, unsupported(rs[i])
				case rs[i] == '\\' && i+1 < len(rs) && strings.ContainsRune("\"\\$`", rs[i+1]):
					i++
				}
				cur.WriteRune(rs[i])
			}
			if i >= len(rs) {
				return nil, errors.New("unclosed quote in the command")
			}
		case '\\':
			if i+1 >= len(rs) {
				return nil, errors.New("the command ends with a backslash")
			}
			i++
			inWord = true
			cur.WriteRune(rs[i])
		case '|', '&', ';', '<', '>', '(', ')', '$', '`', '*', '?', '[':
			return nil, unsupported(r)
		case '~', '#':
			if !inWord {
				return nil, unsupported(r)
			}
			cur.WriteRune(r)
		default:
			inWord = true
			cur.WriteRune(r)
		}
	}
	if inWord {
		words = append(words, cur.String())
	}
	if len(words) == 0 {
		return nil, errors.New("the command is empty")
	}
	return words, nil
}

// interpreters run a file named in their arguments whatever its mode.
var interpreters = map[string]bool{
	"sh": true, "bash": true, "dash": true, "zsh": true, "ksh": true, "fish": true,
	"python": true, "perl": true, "ruby": true, "node": true, "php": true, "lua": true,
	"Rscript": true, "expect": true, "make": true, "ansible-playbook": true, "source": true,
}

// UseID identifies the command for approval: its words, directory, way of
// sending the password, the program it resolves to, and the content of every
// program or script it names that this account could rewrite. An agent editing
// an approved script therefore loses the approval.
func (s Spec) UseID() (string, error) {
	prog, err := s.program()
	if err != nil {
		return "", err
	}
	interp := false
	for _, w := range s.Argv {
		if interpreters[strings.TrimRight(filepath.Base(w), "0123456789.")] {
			interp = true
		}
	}
	files := map[string]string{}
	for i, w := range s.Argv {
		path := prog
		if i > 0 {
			if path = s.fileNamed(w); path == "" {
				continue
			}
		}
		if !replaceable(path) {
			continue
		}
		run := i == 0 || interp || executable(path)
		if !run {
			continue // a data file: its content may change between runs
		}
		sum, err := hashFile(path)
		if err != nil {
			return "", err
		}
		files[path] = sum
	}
	data, err := json.Marshal(struct {
		Argv          []string
		Dir, Via, Std string
		Prog          string
		Files         map[string]string
	}{s.Argv, s.Dir, s.Via, s.Stdin, prog, files})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// Use is the approval record of the command.
func (s Spec) Use() (Use, error) {
	id, err := s.UseID()
	if err != nil {
		return Use{}, err
	}
	return Use{ID: id, Command: s.Command, Dir: s.Dir}, nil
}

func (s Spec) program() (string, error) {
	w := s.Argv[0]
	if strings.ContainsRune(w, filepath.Separator) {
		if !filepath.IsAbs(w) {
			w = filepath.Join(s.Dir, w)
		}
	}
	p, err := exec.LookPath(w)
	if err != nil {
		return "", fmt.Errorf("%s: command not found", s.Argv[0])
	}
	return filepath.Abs(p)
}

// fileNamed resolves an argument naming a file: a path, or a command name (as
// in `sudo deploy`).
func (s Spec) fileNamed(w string) string {
	p := w
	if !filepath.IsAbs(p) {
		p = filepath.Join(s.Dir, p)
	}
	if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
		return p
	}
	if !strings.ContainsRune(w, filepath.Separator) && !strings.HasPrefix(w, "-") {
		if p, err := exec.LookPath(w); err == nil && filepath.IsAbs(p) {
			return p
		}
	}
	return ""
}

func executable(path string) bool {
	if st, err := os.Stat(path); err == nil && st.Mode()&0o111 != 0 {
		return true
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var b [2]byte
	n, _ := io.ReadFull(f, b[:])
	return n == 2 && string(b[:]) == "#!"
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
