package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/blouargant/omnis/agent"
	"github.com/blouargant/omnis/internal/configedit"
	"github.com/blouargant/omnis/internal/sessions"

	mcpcfg "github.com/blouargant/omnis/internal/mcp"
)

// MCP servers added to a collection, server side: the list resolver agents
// read, the validation of a collection PATCH, the duplicate check route and
// the guard of an MCP config save. See
// docs/superpowers/specs/2026-12-13-collection-mcp-servers-design.md.

// collectionServerList is the MCP server list of the session's collection as
// the agents see it: the collection the session is filed under (an unknown one
// is General), read from the owner's collections store (rootFor). A session
// filed under an ARCHIVED collection keeps the list archive.json stores; when
// that, or the collections files, cannot be read, there are no servers.
func collectionServerList(reg *sessions.Registry, rootFor func(owner string) string, sessionID string) []string {
	m, ok := reg.Snapshot(sessionID)
	if !ok {
		return nil
	}
	cols := sessions.CollectionsIn(rootFor(m.UserID))
	if name := sessions.NormalizeCollectionName(m.Collection); name != "" {
		st, err := cols.CollectionStatusErr(name)
		switch {
		case st == "archived":
			l, err := cols.ArchivedMCPServers(name)
			if err != nil {
				log.Printf("collection mcp servers: list of archived collection %q unreadable, no servers: %v", name, err)
				return nil
			}
			return l
		case err != nil && st != "active":
			log.Printf("collection mcp servers: collection %q unreadable, no servers: %v", name, err)
			return nil
		}
		// An unknown collection (not active, not archived) folds into General.
		if st == "active" {
			return cols.MCPServers(name)
		}
	}
	return cols.MCPServers("")
}

// collectionServersResolver maps a session to its collection's server list.
func collectionServersResolver(reg *sessions.Registry, rootFor func(owner string) string) func(string) []string {
	return func(sessionID string) []string { return collectionServerList(reg, rootFor, sessionID) }
}

// validateCollectionServers checks a PATCH's mcp_servers against the merged
// config: every name must be a configured server (case-insensitive). The
// result is lower-cased, de-duplicated, in order.
func validateCollectionServers(in []string) ([]string, error) {
	if len(in) == 0 {
		return []string{}, nil
	}
	cfg, err := mcpcfg.LoadMerged()
	if err != nil {
		return nil, fmt.Errorf("cannot read the MCP server configuration")
	}
	known := map[string]bool{}
	for n := range cfg.Servers {
		known[strings.ToLower(n)] = true
	}
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, n := range in {
		k := strings.ToLower(strings.TrimSpace(n))
		if k == "" || seen[k] {
			continue
		}
		if !known[k] {
			return nil, fmt.Errorf("%q is not an MCP server", n)
		}
		seen[k] = true
		out = append(out, k)
	}
	return out, nil
}

// mcpListedBlockers refuses an MCP config save that removes a server some
// active collection lists (every collections root is scanned; another user's
// collections are counted, not named). Archived lists do not block: on restore
// the unknown server is skipped.
func mcpListedBlockers(data any, login string) []mcpEnvBlocker {
	beforeRaw, err := configedit.MergedBytes("mcp_config.json")
	if err != nil || beforeRaw == nil {
		return nil
	}
	afterRaw, err := json.Marshal(data)
	if err != nil {
		return nil
	}
	before, after := parseEnvDoc(beforeRaw), parseEnvDoc(afterRaw)
	var removed []string
	for n := range before.Servers {
		if _, ok := after.Servers[n]; !ok {
			removed = append(removed, n)
		}
	}
	sort.Strings(removed)
	own := userRoot(login)
	var out []mcpEnvBlocker
	for _, srv := range removed {
		var named []string
		others := 0
		for _, root := range collectionRoots(login != "") {
			got := sessions.CollectionsIn(root).ServersListedBy(srv)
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
		out = append(out, mcpEnvBlocker{Server: srv, Reason: fmt.Sprintf("%s is listed by %s", srv, strings.Join(parts, " and ")), Collections: named})
	}
	return out
}

// mcpConflict is one overlap reported by mcp-check.
type mcpConflict struct {
	Server    string   `json:"server"`
	With      string   `json:"with"`
	Kind      string   `json:"kind"` // "url" or "tools"
	Tools     []string `json:"tools,omitempty"`
	Unchecked bool     `json:"unchecked,omitempty"`
}

// normalizeMCPURL lower-cases scheme and host and drops a trailing "/".
func normalizeMCPURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return strings.TrimRight(strings.ToLower(raw), "/")
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	return strings.TrimRight(u.String(), "/")
}

// checkMCPConflicts compares each requested server with the servers the
// accepting agents mount and with the other requested ones. A pair is reported
// once; a server is never compared with itself (same name). Tool overlap is
// read from cached listings only; a pair where either side was never listed is
// compared by URL alone, and a URL conflict then says unchecked.
func checkMCPConflicts(requested, mounted []string, urlOf func(string) string, toolsOf func(string) ([]string, bool)) ([]mcpConflict, []string) {
	out := []mcpConflict{}
	unchecked := []string{}
	uncheckedSeen := map[string]bool{}
	mark := func(n string) {
		if k := strings.ToLower(n); !uncheckedSeen[k] {
			uncheckedSeen[k] = true
			unchecked = append(unchecked, n)
		}
	}
	seen := map[string]bool{}
	compare := func(a, b string) {
		if strings.EqualFold(a, b) {
			return
		}
		pa, pb := strings.ToLower(a), strings.ToLower(b)
		if pa > pb {
			pa, pb = pb, pa
		}
		if seen[pa+"\x00"+pb] {
			return
		}
		seen[pa+"\x00"+pb] = true
		ua, ub := normalizeMCPURL(urlOf(a)), normalizeMCPURL(urlOf(b))
		ta, oka := toolsOf(a)
		tb, okb := toolsOf(b)
		if !oka {
			mark(a)
		}
		if !okb {
			mark(b)
		}
		if ua != "" && ua == ub {
			out = append(out, mcpConflict{Server: a, With: b, Kind: "url", Unchecked: !oka || !okb})
			return
		}
		if !oka || !okb {
			return
		}
		inB := map[string]bool{}
		for _, t := range tb {
			inB[t] = true
		}
		var shared []string
		for _, t := range ta {
			if inB[t] {
				shared = append(shared, t)
			}
		}
		if len(shared) > 0 {
			sort.Strings(shared)
			out = append(out, mcpConflict{Server: a, With: b, Kind: "tools", Tools: shared})
		}
	}
	for _, a := range requested {
		if _, ok := toolsOf(a); !ok {
			mark(a)
		}
	}
	for i, a := range requested {
		for _, b := range mounted {
			compare(a, b)
		}
		for _, b := range requested[i+1:] {
			compare(a, b)
		}
	}
	sort.Strings(unchecked)
	return out, unchecked
}

// handleCollectionMCPCheck serves POST /api/collections/:name/mcp-check.
func handleCollectionMCPCheck(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		name := strings.TrimSpace(c.Param("name"))
		if !strings.EqualFold(name, sessions.GeneralCollection) && !collectionKnown(collectionsFor(c), name) {
			c.JSON(http.StatusNotFound, gin.H{"error": "collection not found"})
			return
		}
		var body struct {
			Servers []string `json:"servers"`
		}
		_ = c.ShouldBindJSON(&body)
		requested, err := validateCollectionServers(body.Servers)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		cfg, err := mcpcfg.LoadMerged()
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "cannot read the MCP server configuration"})
			return
		}
		urlOf := func(n string) string {
			for k, s := range cfg.Servers {
				if strings.EqualFold(k, n) {
					return s.URL
				}
			}
			return ""
		}
		toolsOf := func(n string) ([]string, bool) {
			if d.MCPPool == nil {
				return nil, false
			}
			for k := range cfg.Servers {
				if strings.EqualFold(k, n) {
					return d.MCPPool.ListedToolNames(k)
				}
			}
			return nil, false
		}
		var mounted []string
		if d.Manager != nil {
			if inst := d.Manager.Current(); inst != nil {
				mounted = mountedForCheck(inst.Settings.Agents, cfg, requested)
			}
		}
		conflicts, unchecked := checkMCPConflicts(requested, mounted, urlOf, toolsOf)
		c.JSON(http.StatusOK, gin.H{"conflicts": conflicts, "unchecked": unchecked})
	}
}

// mountedForCheck lists the servers the accepting agents mount, for the
// duplicate check. A connector parent an agent names stands for every
// environment of that connector. A requested server an agent names under that
// exact name is that agent's own copy (the collection re-provides it), so it is
// skipped; an environment member reached only through a connector is not.
func mountedForCheck(agents []agent.RuntimeAgentConfig, cfg *mcpcfg.Config, requested []string) []string {
	reqSet := map[string]bool{}
	for _, r := range requested {
		reqSet[r] = true
	}
	connectors := mcpcfg.Connectors(cfg)
	seen := map[string]bool{}
	var out []string
	add := func(n string, direct bool) {
		k := strings.ToLower(n)
		if seen[k] || (direct && reqSet[k]) {
			return
		}
		seen[k] = true
		out = append(out, n)
	}
	for _, a := range agents {
		if !a.CollectionConnectors {
			continue
		}
		for _, s := range a.MCPServers {
			add(s, true)
			if reqSet[strings.ToLower(s)] {
				continue // the agent's own copy of a requested connector
			}
			if con, ok := connectors[strings.ToLower(s)]; ok {
				for _, e := range con.Envs {
					add(e.Name, false)
				}
			}
		}
	}
	sort.Strings(out)
	return out
}
