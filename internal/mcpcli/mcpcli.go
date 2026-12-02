// Package mcpcli adds, removes, lists and shows MCP servers in
// mcp_config.json for the `omnis mcp` command. It holds no flag parsing:
// the command at the repo root turns arguments into AddOptions.
//
// Writes go through configedit (delta against the layers below, journaled
// for /rollback). The system layer is never written: a server it ships is
// removed with a servers_removed tombstone in the user layer.
package mcpcli

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"

	"github.com/blouargant/omnis/internal/configedit"
	"github.com/blouargant/omnis/internal/paths"
)

const (
	section  = "mcp"
	filename = "mcp_config.json"
	redacted = "***"
)

var nameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// AddOptions describes one server to add. Scope is "user" (default) or
// "project"; Transport is "stdio", "http", "sse" (stored as http) or ""
// (http when URL is set, stdio when Command is set).
type AddOptions struct {
	Name, Scope, Transport       string
	URL                          string
	Command                      string
	Args                         []string
	Env, Headers                 map[string]string
	Auth, ClientID, ClientSecret string
	OAuthScopes                  []string
	ReadOnly                     bool
	Deferred                     *bool
	Force                        bool
}

// Result says where a change was written. Layer is "user" or "local".
// Warning, when set, explains why the change does not show in the merged
// view (a higher layer defines the same server).
type Result struct{ Path, Layer, Warning string }

// Entry is one row of List. Target is the URL, or the command and its
// arguments; Layer is the highest layer that defines the server.
type Entry struct{ Name, Transport, Target, Layer string }

// scopeLayer maps a CLI scope to a configedit layer.
func scopeLayer(scope string) (string, error) {
	switch scope {
	case "", "user":
		return "user", nil
	case "project", "local":
		return "local", nil
	}
	return "", fmt.Errorf("invalid scope %q (use user or project)", scope)
}

// Add writes a new server, or replaces one with Force.
func Add(o AddOptions) (Result, error) {
	unlock, err := lockConfig()
	if err != nil {
		return Result{}, err
	}
	defer unlock()
	layer, err := scopeLayer(o.Scope)
	if err != nil {
		return Result{}, err
	}
	srv, err := buildServer(o)
	if err != nil {
		return Result{}, err
	}
	defined, err := definingLayers(o.Name)
	if err != nil {
		return Result{}, err
	}
	if defined[layer] && !o.Force {
		return Result{}, fmt.Errorf("MCP server %q already exists in the %s scope (use --force to replace it)", o.Name, scopeName(layer))
	}
	var warning string
	if layer == "user" {
		removed, err := removedInLayer("local", o.Name)
		if err != nil {
			return Result{}, err
		}
		if removed {
			return Result{}, fmt.Errorf("MCP server %q is removed by this project's .agents/mcp_config.json (servers_removed): add it with --scope project", o.Name)
		}
		if defined["local"] {
			warning = fmt.Sprintf("this project's .agents/mcp_config.json also defines %q and takes precedence here", o.Name)
		}
	}
	view, err := configedit.LoadSectionUpToLayer(filename, layer)
	if err != nil {
		return Result{}, err
	}
	serversOf(view)[o.Name] = srv
	p, err := configedit.WriteSectionToLayer(section, view, layer)
	if err != nil {
		return Result{}, err
	}
	return Result{Path: p, Layer: layer, Warning: warning}, nil
}

func buildServer(o AddOptions) (map[string]any, error) {
	if !nameRE.MatchString(o.Name) {
		return nil, fmt.Errorf("invalid server name %q (letters, digits, _ and -, up to 64)", o.Name)
	}
	if o.URL != "" && o.Command != "" {
		return nil, errors.New("give either a URL or a command after --, not both")
	}
	transport := o.Transport
	switch transport {
	case "":
		switch {
		case o.URL != "":
			transport = "http"
		case o.Command != "":
			transport = "stdio"
		default:
			return nil, errors.New("missing URL (http) or command after -- (stdio)")
		}
	case "sse":
		transport = "http"
	case "http", "stdio":
	default:
		return nil, fmt.Errorf("invalid transport %q (use stdio, http or sse)", o.Transport)
	}
	srv := map[string]any{"type": transport}
	if transport == "http" {
		if o.URL == "" {
			return nil, errors.New("an http server needs a URL")
		}
		if !strings.HasPrefix(o.URL, "http://") && !strings.HasPrefix(o.URL, "https://") {
			return nil, fmt.Errorf("invalid URL %q (must start with http:// or https://)", o.URL)
		}
		srv["url"] = o.URL
		if len(o.Headers) > 0 {
			srv["headers"] = stringMap(o.Headers)
		}
	} else {
		if o.Command == "" {
			return nil, errors.New("a stdio server needs a command after --")
		}
		srv["command"] = o.Command
		if len(o.Args) > 0 {
			args := make([]any, len(o.Args))
			for i, a := range o.Args {
				args[i] = a
			}
			srv["args"] = args
		}
		if len(o.Headers) > 0 {
			return nil, errors.New("headers apply to http servers only")
		}
	}
	if len(o.Env) > 0 {
		srv["env"] = stringMap(o.Env)
	}
	oauthFlags := o.ClientID != "" || o.ClientSecret != "" || len(o.OAuthScopes) > 0
	switch o.Auth {
	case "":
		if oauthFlags {
			return nil, errors.New("--client-id, --client-secret and --oauth-scope need --auth oauth")
		}
	case "oauth":
		if transport != "http" {
			return nil, errors.New("--auth oauth applies to http servers only")
		}
		srv["auth"] = "oauth"
		if oauthFlags {
			oa := map[string]any{}
			if o.ClientID != "" {
				oa["client_id"] = o.ClientID
			}
			if o.ClientSecret != "" {
				oa["client_secret"] = o.ClientSecret
			}
			if len(o.OAuthScopes) > 0 {
				sc := make([]any, len(o.OAuthScopes))
				for i, s := range o.OAuthScopes {
					sc[i] = s
				}
				oa["scopes"] = sc
			}
			srv["oauth"] = oa
		}
	default:
		return nil, fmt.Errorf("invalid auth %q (only oauth is supported)", o.Auth)
	}
	if o.ReadOnly {
		srv["read_only"] = true
	}
	if o.Deferred != nil {
		srv["deferred"] = *o.Deferred
	}
	return srv, nil
}

// Remove deletes a server. With no scope it targets the highest of the
// project and user layers that defines it, or the user layer (tombstone)
// when only a lower layer does.
func Remove(name, scope string) (Result, error) {
	unlock, err := lockConfig()
	if err != nil {
		return Result{}, err
	}
	defer unlock()
	merged, err := loadMerged()
	if err != nil {
		return Result{}, err
	}
	srvs := serversOf(merged)
	if _, ok := srvs[name]; !ok {
		return Result{}, fmt.Errorf("no MCP server named %q", name)
	}
	var layer string
	if scope != "" {
		if layer, err = scopeLayer(scope); err != nil {
			return Result{}, err
		}
	} else {
		defined, err := definingLayers(name)
		if err != nil {
			return Result{}, err
		}
		layer = "user"
		if defined["local"] {
			layer = "local"
		}
	}
	// Write from the view of the target layer only: the full merge would copy
	// the layers above it into the file.
	view, err := configedit.LoadSectionUpToLayer(filename, layer)
	if err != nil {
		return Result{}, err
	}
	vs := serversOf(view)
	if _, ok := vs[name]; !ok {
		return Result{}, fmt.Errorf("MCP server %q is not defined in the %s scope (it comes from the %s scope)", name, scopeName(layer), highestOf(name))
	}
	delete(vs, name)
	p, err := configedit.WriteSectionToLayer(section, view, layer)
	if err != nil {
		return Result{}, err
	}
	return Result{Path: p, Layer: layer}, nil
}

// List returns every server of the merged config, sorted by name.
func List() ([]Entry, error) {
	merged, err := loadMerged()
	if err != nil {
		return nil, err
	}
	layers, err := layerFiles()
	if err != nil {
		return nil, err
	}
	var out []Entry
	for name, v := range serversOf(merged) {
		s, _ := v.(map[string]any)
		out = append(out, Entry{Name: name, Transport: transportOf(s), Target: targetOf(s), Layer: highest(layers, name)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Get returns one server with its secrets redacted, and its layer.
func Get(name string) (map[string]any, string, error) {
	merged, err := loadMerged()
	if err != nil {
		return nil, "", err
	}
	s, ok := serversOf(merged)[name].(map[string]any)
	if !ok {
		return nil, "", fmt.Errorf("no MCP server named %q", name)
	}
	layers, err := layerFiles()
	if err != nil {
		return nil, "", err
	}
	return redact(s), highest(layers, name), nil
}

func redact(s map[string]any) map[string]any {
	b, _ := json.Marshal(s)
	var c map[string]any
	_ = json.Unmarshal(b, &c)
	for _, k := range []string{"headers", "env"} {
		if m, ok := c[k].(map[string]any); ok {
			for kk := range m {
				m[kk] = redacted
			}
		}
	}
	if u, ok := c["url"].(string); ok {
		c["url"] = redactURL(u)
	}
	if args, ok := c["args"].([]any); ok {
		c["args"] = redactArgs(args)
	}
	if oa, ok := c["oauth"].(map[string]any); ok {
		if _, has := oa["client_secret"]; has {
			oa["client_secret"] = redacted
		}
	}
	return c
}

func transportOf(s map[string]any) string {
	if t, _ := s["type"].(string); t != "" {
		if t == "sse" || t == "streamable-http" {
			return "http"
		}
		return t
	}
	if _, ok := s["url"]; ok {
		return "http"
	}
	return "stdio"
}

func targetOf(s map[string]any) string {
	if u, _ := s["url"].(string); u != "" {
		return redactURL(u)
	}
	parts := []string{}
	if c, _ := s["command"].(string); c != "" {
		parts = append(parts, c)
	}
	if args, ok := s["args"].([]any); ok {
		for _, a := range redactArgs(args) {
			parts = append(parts, fmt.Sprint(a))
		}
	}
	return strings.Join(parts, " ")
}

func stringMap(m map[string]string) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func scopeName(layer string) string {
	if layer == "local" {
		return "project"
	}
	return layer
}

func loadMerged() (map[string]any, error) {
	m, _, err := configedit.LoadMergedSection(filename)
	if err != nil {
		return nil, err
	}
	if m == nil {
		m = map[string]any{}
	}
	return m, nil
}

// serversOf returns the servers map of a merged section, creating it.
func serversOf(m map[string]any) map[string]any {
	s, ok := m["servers"].(map[string]any)
	if !ok {
		s = map[string]any{}
		m["servers"] = s
	}
	return s
}

type layerFile struct {
	layer   string
	servers map[string]any
	removed []any // servers_removed
}

// layerFiles parses each existing mcp_config.json of the search chain,
// low to high precedence.
func layerFiles() ([]layerFile, error) {
	var out []layerFile
	for _, p := range paths.ConfigLayers(filename) {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		var m map[string]any
		if len(strings.TrimSpace(string(b))) > 0 {
			if err := json.Unmarshal(b, &m); err != nil {
				return nil, fmt.Errorf("%s: %w", p, err)
			}
		}
		s, _ := m["servers"].(map[string]any)
		r, _ := m["servers_removed"].([]any)
		out = append(out, layerFile{layer: paths.Layer(p), servers: s, removed: r})
	}
	return out, nil
}

// definingLayers reports which layers' files define the server.
func definingLayers(name string) (map[string]bool, error) {
	files, err := layerFiles()
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, f := range files {
		if _, ok := f.servers[name]; ok {
			out[f.layer] = true
		}
	}
	return out, nil
}

// highest returns the highest-precedence layer defining the server, as a
// scope name ("project", "user" or "system").
func highest(files []layerFile, name string) string {
	l := ""
	for _, f := range files { // low → high
		if _, ok := f.servers[name]; ok {
			l = f.layer
		}
	}
	return scopeName(l)
}

// removedInLayer reports whether that layer's file tombstones the server.
func removedInLayer(layer, name string) (bool, error) {
	files, err := layerFiles()
	if err != nil {
		return false, err
	}
	for _, f := range files {
		if f.layer != layer {
			continue
		}
		for _, r := range f.removed {
			if r == name {
				return true, nil
			}
		}
	}
	return false, nil
}

// highestOf is highest() over the current files ("" when unreadable).
func highestOf(name string) string {
	files, err := layerFiles()
	if err != nil {
		return "unknown"
	}
	return highest(files, name)
}

// secretFlagRE matches an argument naming a credential (--api-key, --token,
// -password, --client-secret, …).
var secretFlagRE = regexp.MustCompile(`(?i)^-{1,2}[a-z0-9_-]*(key|token|secret|passw(or)?d|credential|auth)[a-z0-9_-]*$`)

// redactMark stands for a hidden value until the URL is re-encoded.
const redactMark = "OMNISREDACTED"

// redactURL hides a URL's password and every query value.
func redactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return redacted
	}
	if u.User != nil {
		if _, has := u.User.Password(); has {
			u.User = url.UserPassword(u.User.Username(), redactMark)
		}
	}
	if u.RawQuery != "" {
		q := u.Query()
		for k := range q {
			q[k] = []string{redactMark}
		}
		u.RawQuery = q.Encode()
	}
	return strings.ReplaceAll(u.String(), redactMark, redacted)
}

// redactArgs hides the value of a credential flag, given as the next
// argument or after "=".
func redactArgs(args []any) []any {
	out := make([]any, len(args))
	hideNext := false
	for i, a := range args {
		s := fmt.Sprint(a)
		switch {
		case hideNext:
			out[i] = redacted
			hideNext = false
		case strings.Contains(s, "="):
			flag, _, _ := strings.Cut(s, "=")
			if secretFlagRE.MatchString(flag) {
				out[i] = flag + "=" + redacted
			} else {
				out[i] = a
			}
		default:
			out[i] = a
			hideNext = secretFlagRE.MatchString(s)
		}
	}
	return out
}
