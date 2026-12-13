package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/blouargant/omnis/agent"
	"github.com/blouargant/omnis/internal/configedit"
	mcpcfg "github.com/blouargant/omnis/internal/mcp"
	"github.com/blouargant/omnis/internal/sessions"
)

// Per-collection MCP environments, server side: the binding resolver the
// agents read, the environments listing, the binding validation of a
// collection PATCH, and the guards of an MCP config save. See
// docs/superpowers/specs/2026-12-13-collection-mcp-environments-design.md.

// mcpBindingResolver maps a session to its collection's MCP environment
// bindings: the session's collection as the agents see it (an unknown
// collection is General), read from the owner's collections store (rootFor).
// A session filed under an ARCHIVED collection keeps that collection's
// bindings as archive.json stores them — never General's, which would switch
// it to an environment nobody chose for it; when they cannot be read, every
// connector resolves to none (likewise when the collections files cannot
// be read). An unknown session has no bindings (connector
// defaults apply).
func mcpBindingResolver(reg *sessions.Registry, rootFor func(owner string) string) func(string) map[string]string {
	colOf := collectionResolver(reg, rootFor)
	return func(sessionID string) map[string]string {
		m, ok := reg.Snapshot(sessionID)
		if !ok {
			return nil
		}
		cols := sessions.CollectionsIn(rootFor(m.UserID))
		if name := sessions.NormalizeCollectionName(m.Collection); name != "" {
			st, err := cols.CollectionStatusErr(name)
			switch {
			case st == "archived":
				b, err := cols.ArchivedMCPEnvironments(name)
				if err != nil {
					log.Printf("mcp environments: bindings of archived collection %q unreadable, no environment: %v", name, err)
					return allConnectorsNone()
				}
				return b
			case err != nil && st != "active":
				// The collections files cannot say where the session is filed.
				log.Printf("mcp environments: collection %q unreadable, no environment: %v", name, err)
				return allConnectorsNone()
			}
		}
		return cols.MCPEnvironments(colOf(sessionID))
	}
}

// allConnectorsNone binds every connector of the merged config to "none".
func allConnectorsNone() map[string]string {
	out := map[string]string{}
	cfg, err := mcpcfg.LoadMerged()
	if err != nil {
		return out
	}
	for k := range mcpcfg.Connectors(cfg) {
		out[k] = "none"
	}
	return out
}

type mcpEnvironmentView struct {
	Server  string `json:"server"`
	Label   string `json:"label"`
	URL     string `json:"url"`
	Default bool   `json:"default"`
}

type mcpConnectorView struct {
	Name         string               `json:"name"`
	Environments []mcpEnvironmentView `json:"environments"`
}

// sortedConnectors returns cfg's connectors sorted by name.
func sortedConnectors(cfg *mcpcfg.Config) []mcpcfg.Connector {
	cons := mcpcfg.Connectors(cfg)
	out := make([]mcpcfg.Connector, 0, len(cons))
	for _, c := range cons {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

// handleMCPEnvironments serves GET /api/mcp/environments — every connector
// with ≥ 2 environments of the merged mcp_config.json (shared by every user),
// and default_locked: true in cookie mode, where a user may not change a
// connector's default environment.
func handleMCPEnvironments(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		cfg, err := mcpcfg.LoadMerged()
		if err != nil {
			log.Printf("mcp environments: load mcp_config.json: %v", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "cannot read the MCP server configuration"})
			return
		}
		out := []mcpConnectorView{}
		for _, con := range sortedConnectors(cfg) {
			v := mcpConnectorView{Name: con.Name, Environments: []mcpEnvironmentView{}}
			for _, s := range con.Envs {
				e := mcpEnvironmentView{Server: s.Name, URL: s.URL}
				if s.Environment != nil {
					e.Label, e.Default = s.Environment.Label, s.Environment.Default
				}
				v.Environments = append(v.Environments, e)
			}
			out = append(out, v)
		}
		c.JSON(http.StatusOK, gin.H{"connectors": out, "default_locked": d.Cookie != nil})
	}
}

// validateMCPBindings checks a PATCH's mcp_environments against the merged
// config: each key must name a connector, each value one of its environments
// (case-insensitive, returned with the configured case), "none", or "" (remove
// the binding). The returned map is keyed by lower-cased connector.
func validateMCPBindings(in map[string]string) (map[string]string, error) {
	if len(in) == 0 {
		return nil, nil
	}
	cfg, err := mcpcfg.LoadMerged()
	if err != nil {
		return nil, fmt.Errorf("cannot read the MCP server configuration")
	}
	cons := mcpcfg.Connectors(cfg)
	out := make(map[string]string, len(in))
	for k, v := range in {
		key := strings.ToLower(strings.TrimSpace(k))
		con, ok := cons[key]
		if !ok {
			return nil, fmt.Errorf("%q is not an MCP connector with environments", k)
		}
		v = strings.TrimSpace(v)
		switch {
		case v == "":
			out[key] = ""
		case strings.EqualFold(v, "none"):
			out[key] = "none"
		default:
			found := ""
			for _, s := range con.Envs {
				if strings.EqualFold(s.Name, v) {
					found = s.Name
				}
			}
			if found == "" {
				return nil, fmt.Errorf("%q is not an environment of %s", v, con.Name)
			}
			out[key] = found
		}
	}
	return out, nil
}

// applyMCPBindings writes validated bindings to collection.
func applyMCPBindings(cols *sessions.Collections, collection string, bindings map[string]string) error {
	keys := make([]string, 0, len(bindings))
	for k := range bindings {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if err := cols.SetMCPEnvironment(collection, k, bindings[k]); err != nil {
			return err
		}
	}
	return nil
}

// sessionMCPEnvironments reports, for each connector the session's squad
// mounts (every connector when mounted is nil), the environment the session
// resolves to — {server, label} — or nil for none.
func sessionMCPEnvironments(sessionID string, mounted []string) map[string]any {
	out := map[string]any{}
	cfg, err := mcpcfg.LoadMerged()
	if err != nil {
		return out
	}
	names := map[string]bool{}
	for _, n := range mounted {
		names[strings.ToLower(n)] = true
	}
	for _, con := range sortedConnectors(cfg) {
		if mounted != nil {
			use := false
			for _, s := range con.Envs {
				if names[strings.ToLower(s.Name)] {
					use = true
				}
			}
			if !use {
				continue
			}
		}
		if srv, label, ok := agent.ResolveSessionEnvironment(sessionID, con); ok {
			out[con.Name] = gin.H{"server": srv, "label": label}
		} else {
			out[con.Name] = nil
		}
	}
	return out
}

// mcpEnvBlocker is one reason an MCP config save is refused.
type mcpEnvBlocker struct {
	Server      string   `json:"server"`
	Reason      string   `json:"reason"`
	Collections []string `json:"collections,omitempty"`
}

type envDoc struct {
	Servers map[string]struct {
		Environment *mcpcfg.Environment `json:"environment"`
	} `json:"servers"`
}

// config is d as an mcp config holding names and environments only, for
// grouping into connectors.
func (d envDoc) config() *mcpcfg.Config {
	c := &mcpcfg.Config{Servers: map[string]mcpcfg.Server{}}
	for n, s := range d.Servers {
		c.Servers[n] = mcpcfg.Server{Name: n, Environment: s.Environment}
	}
	return c
}

func parseEnvDoc(raw []byte) envDoc {
	var d envDoc
	_ = json.Unmarshal(raw, &d)
	return d
}

// collectionRoots lists every collections root: the shared one and, in cookie
// mode, each user's.
func collectionRoots(cookieMode bool) []string {
	roots := []string{userRoot("")}
	if !cookieMode {
		return roots
	}
	base := filepath.Join(userRoot(""), "users")
	es, err := os.ReadDir(base)
	if err != nil {
		return roots
	}
	for _, e := range es {
		if e.IsDir() {
			roots = append(roots, filepath.Join(base, e.Name()))
		}
	}
	return roots
}

// mcpEnvironmentBlockers compares an MCP config save (data, the whole
// desired document) with the current merged config and returns what makes it
// unsafe: a parent removed while an environment still names it; a removed
// server a collection binds (every collections root is scanned; another
// user's collections are counted, not named); a connector collapsing to its
// parent unless the parent was the default and no collection binds it to
// "none"; in cookie mode, a change of which environment is the default of a
// connector kept by the save, and a connector created in any other shape than
// "an existing server, default, plus new environments". login is the caller
// ("" outside cookie mode).
func mcpEnvironmentBlockers(data any, login string) []mcpEnvBlocker {
	cookieMode := login != ""
	beforeRaw, err := configedit.MergedBytes("mcp_config.json")
	if err != nil || beforeRaw == nil {
		beforeRaw = []byte("{}")
	}
	afterRaw, err := json.Marshal(data)
	if err != nil {
		return nil
	}
	before, after := parseEnvDoc(beforeRaw), parseEnvDoc(afterRaw)
	var out []mcpEnvBlocker

	removed := []string{}
	for n := range before.Servers {
		if _, ok := after.Servers[n]; !ok {
			removed = append(removed, n)
		}
	}
	sort.Strings(removed)

	// A removed parent whose environments stay.
	for _, p := range removed {
		var left []string
		for n, s := range after.Servers {
			if s.Environment != nil && s.Environment.Of == p {
				left = append(left, n)
			}
		}
		if len(left) > 0 {
			sort.Strings(left)
			out = append(out, mcpEnvBlocker{Server: p, Reason: fmt.Sprintf("%s still has environments: %s; delete them first", p, strings.Join(left, ", "))})
		}
	}

	// A removed server a collection binds.
	if len(removed) > 0 {
		own := userRoot(login)
		for _, srv := range removed {
			var named []string
			others := 0
			for _, root := range collectionRoots(cookieMode) {
				got := sessions.CollectionsIn(root).BindingsTo(srv)
				if root == own {
					named = append(named, got...)
				} else {
					others += len(got)
				}
			}
			if len(named) == 0 && others == 0 {
				continue
			}
			reason := fmt.Sprintf("%s is the environment chosen by", srv)
			parts := []string{}
			if len(named) > 0 {
				parts = append(parts, "collections "+strings.Join(named, ", "))
			}
			if others > 0 {
				parts = append(parts, fmt.Sprintf("%d collection(s) of other users", others))
			}
			out = append(out, mcpEnvBlocker{Server: srv, Reason: reason + " " + strings.Join(parts, " and "), Collections: named})
		}
	}

	bc, ac := mcpcfg.Connectors(before.config()), mcpcfg.Connectors(after.config())

	// A connector that stops being one while its parent stays (its last other
	// environment removed): the parent then mounts plainly for every
	// collection. Allowed only when that changes nothing a collection chose:
	// the parent was the default (unbound collections keep it) and no
	// collection, in any root, binds the connector to "none" (they would get
	// the parent's tools).
	collapsed := make([]string, 0)
	for k := range bc {
		if _, ok := ac[k]; ok {
			continue
		}
		if _, ok := after.Servers[bc[k].Name]; ok {
			collapsed = append(collapsed, k)
		}
	}
	sort.Strings(collapsed)
	for _, k := range collapsed {
		con := bc[k]
		def, hasDef := con.Default()
		if !hasDef || def.Name != con.Name {
			out = append(out, mcpEnvBlocker{Server: con.Name, Reason: fmt.Sprintf("removing the last environment of %s would switch collections without a choice to %s, which is not its default environment; make %s the default first, or delete the whole connector", con.Name, con.Name, con.Name)})
			continue
		}
		var named []string
		others := 0
		own := userRoot(login)
		for _, root := range collectionRoots(cookieMode) {
			got := sessions.CollectionsIn(root).NoneBindingsTo(con.Name)
			if root == own {
				named = append(named, got...)
			} else {
				others += len(got)
			}
		}
		if len(named) == 0 && others == 0 {
			continue
		}
		parts := []string{}
		if len(named) > 0 {
			parts = append(parts, "collections "+strings.Join(named, ", "))
		}
		if others > 0 {
			parts = append(parts, fmt.Sprintf("%d collection(s) of other users", others))
		}
		out = append(out, mcpEnvBlocker{Server: con.Name, Reason: fmt.Sprintf("removing the last environment of %s would give its tools to %s, which chose no environment", con.Name, strings.Join(parts, " and ")), Collections: named})
	}

	// Cookie mode: a connector's default environment is shared by every user,
	// so switching which environment is the default of a connector that exists
	// before and after the save is refused. A connector created by the save is
	// allowed only in the shape the "Add environment" flow produces: its parent
	// existed before as a plain server and is the default, no other
	// environment is (unbound collections keep using the server they used).
	// A connector removed whole by the save is not a default change.
	if cookieMode {
		created := make([]string, 0)
		for k := range ac {
			if _, ok := bc[k]; !ok {
				created = append(created, k)
			}
		}
		sort.Strings(created)
		for _, k := range created {
			con := ac[k]
			_, existed := before.Servers[con.Name]
			ok := existed
			for i, s := range con.Envs {
				isDef := s.Environment != nil && s.Environment.Default
				if (i == 0) != isDef {
					ok = false
				}
			}
			if !ok {
				out = append(out, mcpEnvBlocker{Server: con.Name, Reason: fmt.Sprintf("a new connector %s must keep its existing server %s as the default environment: the default is shared by every user", con.Name, con.Name)})
			}
		}
		keys := make([]string, 0, len(bc))
		for k := range bc {
			if _, ok := ac[k]; ok {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			defName := func(con mcpcfg.Connector) string {
				if s, ok := con.Default(); ok {
					return s.Name
				}
				return ""
			}
			if was, now := defName(bc[k]), defName(ac[k]); was != now {
				out = append(out, mcpEnvBlocker{Server: ac[k].Name, Reason: fmt.Sprintf("the default environment of %s is shared by every user and cannot be changed here", ac[k].Name)})
			}
		}
	}
	return out
}
