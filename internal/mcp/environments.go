package mcp

import (
	"fmt"
	"sort"
	"strings"
)

// Environment marks an http server as one environment of a connector: several
// real MCP servers presented as one connector, one of which a collection
// chooses. The connector's original entry (no Of) is its first environment.
type Environment struct {
	// Of names the parent server (the connector). Empty on the parent itself.
	Of string `json:"of,omitempty"`
	// Label is the human name of the environment.
	Label string `json:"label,omitempty"`
	// Default marks the environment used when a collection chooses none.
	Default bool `json:"default,omitempty"`
}

// Connector is a parent server and its environments, parent first, then by name.
type Connector struct {
	Name string
	Envs []Server
}

// Default returns the environment flagged default; none flagged means no default.
func (c Connector) Default() (Server, bool) {
	for _, s := range c.Envs {
		if s.Environment != nil && s.Environment.Default {
			return s, true
		}
	}
	return Server{}, false
}

// Has reports whether server is one of the connector's environments.
func (c Connector) Has(server string) bool {
	for _, s := range c.Envs {
		if s.Name == server {
			return true
		}
	}
	return false
}

// Connectors groups servers into connectors, keyed by the lower-cased parent
// name. Only connectors with at least two environments are returned.
func Connectors(c *Config) map[string]Connector {
	if c == nil {
		return map[string]Connector{}
	}
	return groupConnectors(c.ServerList())
}

// ConnectorsOf groups pooled handles into connectors by the environment each
// carries, with the same rules as Connectors. Envs hold the handles' name,
// environment, read_only and deferred only.
func ConnectorsOf(handles []*Handle) map[string]Connector {
	list := make([]Server, 0, len(handles))
	seen := map[string]bool{}
	for _, h := range handles {
		if h == nil || seen[h.Name] {
			continue
		}
		seen[h.Name] = true
		list = append(list, Server{Name: h.Name, Environment: copyEnvironment(h.Environment), ReadOnly: h.ReadOnly, Deferred: h.Deferred})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return groupConnectors(list)
}

// groupConnectors groups list (sorted by name) into connectors: a parent and
// the servers naming it in Of, parent first.
func groupConnectors(list []Server) map[string]Connector {
	out := map[string]Connector{}
	for _, s := range list {
		if s.Environment != nil && s.Environment.Of != "" {
			continue
		}
		con := Connector{Name: s.Name, Envs: []Server{s}}
		for _, e := range list {
			if e.Environment != nil && e.Environment.Of == s.Name {
				con.Envs = append(con.Envs, e)
			}
		}
		if len(con.Envs) >= 2 {
			out[strings.ToLower(s.Name)] = con
		}
	}
	return out
}

func copyEnvironment(e *Environment) *Environment {
	if e == nil {
		return nil
	}
	c := *e
	return &c
}

// ConnectorOf returns the connector (parent) name server belongs to, or "".
func ConnectorOf(c *Config, server string) string {
	for _, con := range Connectors(c) {
		if con.Has(server) {
			return con.Name
		}
	}
	return ""
}

// NormalizeEnvironments repairs the environment keys of c in place and returns
// one warning per repair: the parent's read_only applies to its environments;
// an environment on a stdio server, naming a missing parent, or naming a
// server that is itself an environment is dropped; of the environments of one
// connector flagged default, only the first by name keeps it.
func NormalizeEnvironments(c *Config) []string {
	if c == nil {
		return nil
	}
	var warns []string
	names := make([]string, 0, len(c.Servers))
	for n := range c.Servers {
		names = append(names, n)
	}
	sort.Strings(names)
	drop := func(n string, s Server, why string) {
		s.Environment = nil
		c.Servers[n] = s
		warns = append(warns, fmt.Sprintf("server %q: environment dropped: %s", n, why))
	}
	// Nesting is judged on the config as loaded, not on what earlier drops left.
	hadOf := map[string]bool{}
	for _, n := range names {
		if e := c.Servers[n].Environment; e != nil && e.Of != "" {
			hadOf[n] = true
		}
	}
	for _, n := range names {
		s := c.Servers[n]
		if s.Environment == nil {
			continue
		}
		if s.TransportKind() != TransportHTTP {
			drop(n, s, "environments are http servers only")
			continue
		}
		if s.Environment.Of == "" {
			continue
		}
		of := s.Environment.Of
		p, ok := c.Servers[of]
		switch {
		case of == n:
			drop(n, s, "it names itself as its parent")
		case !ok:
			drop(n, s, fmt.Sprintf("parent %q does not exist", of))
		case p.TransportKind() != TransportHTTP:
			drop(n, s, fmt.Sprintf("parent %q is not an http server", of))
		case hadOf[of]:
			drop(n, s, fmt.Sprintf("parent %q is itself an environment", of))
		}
	}
	// Parent read_only applies to every environment; one default per connector.
	seenDefault := map[string]bool{}
	for _, n := range names {
		s := c.Servers[n]
		if s.Environment == nil {
			continue
		}
		parent := s.Environment.Of
		if parent == "" {
			parent = n
		} else {
			s.ReadOnly = c.Servers[parent].ReadOnly
			s.Permissions = c.Servers[parent].Permissions
		}
		if s.Environment.Default {
			if seenDefault[parent] {
				e := *s.Environment
				e.Default = false
				s.Environment = &e
				warns = append(warns, fmt.Sprintf("server %q: default dropped: connector %q already has a default environment", n, parent))
			}
			seenDefault[parent] = true
		}
		c.Servers[n] = s
	}
	return warns
}

// EnvironmentName returns the real server name for a new environment of
// connector labelled label: "<connector>-<slug>", then -2, -3… on collision.
func EnvironmentName(c *Config, connector, label string) string {
	base := connector + "-" + slug(label)
	name := base
	for i := 2; ; i++ {
		if c == nil {
			return name
		}
		if _, taken := c.Servers[name]; !taken {
			return name
		}
		name = fmt.Sprintf("%s-%d", base, i)
	}
}

func slug(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	out := strings.TrimRight(b.String(), "-")
	if out == "" {
		return "env"
	}
	return out
}
