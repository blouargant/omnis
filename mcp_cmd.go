package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/blouargant/omnis/internal/mcpcli"
	"github.com/blouargant/omnis/internal/paths"
	"github.com/blouargant/omnis/internal/runreg"
)

// runMCP implements `omnis mcp <add|remove|list|get>`: edit mcp_config.json
// from the terminal (Claude Code's `claude mcp` syntax) and make every
// running omnis-server of this $OMNIS_HOME reload.
func runMCP(args []string) error {
	if len(args) == 0 {
		printMCPUsage()
		return errors.New("a subcommand is required (add, remove, list or get)")
	}
	switch args[0] {
	case "add":
		o, err := parseAddArgs(args[1:])
		if err != nil {
			return err
		}
		res, err := mcpcli.Add(o)
		if err != nil {
			return err
		}
		reportWrite(os.Stdout, res)
		return nil
	case "remove", "rm":
		name, scope, err := parseRemoveArgs(args[1:])
		if err != nil {
			return err
		}
		res, err := mcpcli.Remove(name, scope)
		if err != nil {
			return err
		}
		reportWrite(os.Stdout, res)
		return nil
	case "list", "ls":
		if len(args) > 1 {
			return errors.New("usage: omnis mcp list")
		}
		entries, err := mcpcli.List()
		if err != nil {
			return err
		}
		if len(entries) == 0 {
			fmt.Println("no MCP server configured")
			return nil
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "NAME\tTRANSPORT\tTARGET\tLAYER")
		for _, e := range entries {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", e.Name, e.Transport, e.Target, e.Layer)
		}
		return w.Flush()
	case "get":
		if len(args) != 2 {
			return errors.New("usage: omnis mcp get <name>")
		}
		srv, layer, err := mcpcli.Get(args[1])
		if err != nil {
			return err
		}
		b, _ := json.MarshalIndent(srv, "", "  ")
		fmt.Printf("%s\nlayer: %s\n", b, layer)
		return nil
	case "help", "-h", "--help":
		printMCPUsage()
		return nil
	default:
		printMCPUsage()
		return fmt.Errorf("unknown subcommand %q", args[0])
	}
}

// reportWrite prints where the change landed, then reloads the running
// servers and says how many were reached.
func reportWrite(w io.Writer, res mcpcli.Result) {
	layer := res.Layer
	if layer == "local" {
		layer = "project"
	}
	fmt.Fprintf(w, "wrote %s (%s layer)\n", res.Path, layer)
	if res.Warning != "" {
		fmt.Fprintf(w, "warning: %s\n", res.Warning)
	}
	where := ""
	cwd, _ := os.Getwd()
	if res.Layer == "local" {
		where = " started in this directory"
	}
	n, err := runreg.SignalReloadIf(paths.Home(), reloadFilter(res.Layer, cwd))
	switch {
	case errors.Is(err, runreg.ErrUnsupported):
		fmt.Fprintln(w, "no running server reloaded (not supported on this platform): run Reload in Settings")
	case err != nil:
		fmt.Fprintf(w, "reloaded %d running server(s)%s; some could not be signalled: %v\n", n, where, err)
	case n == 0:
		fmt.Fprintf(w, "no running server%s: changes apply at next start\n", where)
	default:
		fmt.Fprintf(w, "reloaded %d running server(s)%s\n", n, where)
	}
}

// reloadFilter picks the servers a change reaches: all of them for the user
// layer, only those started in cwd for the project layer (a server reads the
// .agents of its own working directory).
func reloadFilter(layer, cwd string) func(runreg.Info) bool {
	if layer != "local" {
		return nil
	}
	want := samePathKey(cwd)
	return func(i runreg.Info) bool { return i.Cwd != "" && samePathKey(i.Cwd) == want }
}

func samePathKey(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

func printMCPUsage() {
	fmt.Fprint(os.Stderr, `Usage:
  omnis mcp add [flags] <name> <url>             add an http server
  omnis mcp add [flags] <name> -- <cmd> [args]   add a stdio server
  omnis mcp remove [--scope user|project] <name> remove a server
  omnis mcp list                                 list the configured servers
  omnis mcp get <name>                           show one server (secrets hidden)

Flags of add (before or after the name):
  --scope user|project     where to write: ~/.omnis (default) or ./.agents
  --transport stdio|http|sse
  -e, --env KEY=value      environment of a stdio server (repeatable)
  -H, --header "Name: value"  header of an http server (repeatable)
  --auth oauth             per-user OAuth sign-in
  --client-id, --client-secret, --oauth-scope (repeatable)
  --read-only              the server's tools change nothing
  --deferred true|false    load its tools on demand, or always declare them
  --force                  replace a server of the same name in that scope

Running omnis-server processes of this ~/.omnis are reloaded.
`)
}

// kvFlag collects repeatable KEY=value / "Name: value" flags.
type kvFlag struct {
	m   map[string]string
	sep string
	bad string // error format for one malformed value
}

func (f *kvFlag) String() string { return "" }

func (f *kvFlag) Set(v string) error {
	k, val, ok := strings.Cut(v, f.sep)
	k = strings.TrimSpace(k)
	if !ok || k == "" {
		return fmt.Errorf(f.bad, v)
	}
	if f.sep == ":" {
		val = strings.TrimSpace(val)
	}
	f.m[k] = val
	return nil
}

type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

// parseInterleaved parses fs over args, allowing flags before and after the
// positionals, and returns the positionals.
func parseInterleaved(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return pos, nil
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func newMCPFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet("omnis mcp "+name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

// parseAddArgs turns `omnis mcp add` arguments into AddOptions. Everything
// after a literal "--" is the stdio command and its arguments.
func parseAddArgs(args []string) (mcpcli.AddOptions, error) {
	var o mcpcli.AddOptions
	var cmd []string
	for i, a := range args {
		if a == "--" {
			cmd = args[i+1:]
			args = args[:i]
			break
		}
	}
	env := &kvFlag{m: map[string]string{}, sep: "=", bad: "invalid env %q (want KEY=value)"}
	hdr := &kvFlag{m: map[string]string{}, sep: ":", bad: "invalid header %q (want \"Name: value\")"}
	var scopes listFlag
	var deferred string
	fs := newMCPFlagSet("add")
	fs.StringVar(&o.Scope, "scope", "", "")
	fs.StringVar(&o.Transport, "transport", "", "")
	fs.Var(env, "e", "")
	fs.Var(env, "env", "")
	fs.Var(hdr, "H", "")
	fs.Var(hdr, "header", "")
	fs.StringVar(&o.Auth, "auth", "", "")
	fs.StringVar(&o.ClientID, "client-id", "", "")
	fs.StringVar(&o.ClientSecret, "client-secret", "", "")
	fs.Var(&scopes, "oauth-scope", "")
	fs.BoolVar(&o.ReadOnly, "read-only", false, "")
	fs.StringVar(&deferred, "deferred", "", "")
	fs.BoolVar(&o.Force, "force", false, "")
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return o, err
	}
	switch {
	case len(pos) == 0:
		return o, errors.New("missing server name")
	case len(pos) > 2:
		return o, fmt.Errorf("unexpected argument %q (a stdio command goes after --)", pos[2])
	}
	o.Name = pos[0]
	if len(pos) == 2 {
		o.URL = pos[1]
	}
	if len(cmd) > 0 {
		o.Command, o.Args = cmd[0], cmd[1:]
	}
	if len(env.m) > 0 {
		o.Env = env.m
	}
	if len(hdr.m) > 0 {
		o.Headers = hdr.m
	}
	o.OAuthScopes = scopes
	if deferred != "" {
		b, err := strconv.ParseBool(deferred)
		if err != nil {
			return o, fmt.Errorf("invalid --deferred %q (want true or false)", deferred)
		}
		o.Deferred = &b
	}
	return o, nil
}

func parseRemoveArgs(args []string) (name, scope string, err error) {
	fs := newMCPFlagSet("remove")
	fs.StringVar(&scope, "scope", "", "")
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return "", "", err
	}
	if len(pos) != 1 {
		return "", "", errors.New("usage: omnis mcp remove [--scope user|project] <name>")
	}
	return pos[0], scope, nil
}
