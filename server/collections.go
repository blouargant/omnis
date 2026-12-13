package main

import (
	"errors"
	"net/http"
	"os"
	"strings"

	"github.com/blouargant/omnis/internal/collicons"
	"github.com/blouargant/omnis/internal/collmem"
	"github.com/blouargant/omnis/internal/sessions"
	"github.com/gin-gonic/gin"
)

// collectionInfo is one row in the GET /api/collections response: the display
// name plus the number of (non-hidden) sessions filed under it.
type collectionInfo struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
	// Active counts only the non-archived sessions — what the sidebar tree lists
	// under the collection (Count also includes archived ones).
	Active int `json:"active"`
	// Color is the palette token chosen for this collection (empty for General
	// and for uncoloured collections). The client resolves it to a theme colour.
	Color string `json:"color,omitempty"`
	// Icon is the collection's Lucide icon name, sent only when the vendored
	// catalogue still knows it (a name a later Lucide version dropped reads as
	// no icon; the stored value is kept).
	Icon string `json:"icon,omitempty"`
	// General is true only for the synthetic default bucket, so the client can
	// pin it on top and hide its rename/delete affordances.
	General bool `json:"general,omitempty"`
	// Squad / Cwd are the collection's per-session defaults seeded onto new chats
	// (empty when unset). HasContext reports whether the collection has
	// instructions, so the UI can badge configured collections without shipping
	// the full text.
	Squad      string `json:"squad,omitempty"`
	Cwd        string `json:"cwd,omitempty"`
	HasContext bool   `json:"has_context,omitempty"`
	// MCPEnvironments binds an MCP connector (lower-cased) to the environment
	// (real server name, or "none") the collection's chats use; General too.
	MCPEnvironments map[string]string `json:"mcp_environments,omitempty"`
	// MCPServers lists the MCP servers added to the collection (General too).
	MCPServers []string `json:"mcp_servers,omitempty"`
	// Memories is the number of memories saved for the collection (General
	// included), from internal/collmem.
	Memories int `json:"memories"`
}

// collectionCounts tallies non-hidden sessions by their effective collection.
// A session whose Collection field is blank — or names a collection no longer in
// the stored list — folds into General, so the totals always reconcile with the
// session list the sidebar shows. `all` includes archived sessions; `active`
// excludes them.
func collectionCounts(d serverDeps, login string, known []string) (all, active map[string]int) {
	knownByFold := make(map[string]string, len(known))
	for _, n := range known {
		knownByFold[strings.ToLower(n)] = n
	}
	all = map[string]int{sessions.GeneralCollection: 0}
	active = map[string]int{sessions.GeneralCollection: 0}
	for _, n := range known {
		all[n] = 0
		active[n] = 0
	}
	// Counts only the caller's sessions in cookie mode (login "" ⇒ all).
	for _, m := range d.Registry.ListFor(login) {
		if m.Hidden {
			continue
		}
		target := sessions.GeneralCollection
		if name := sessions.NormalizeCollectionName(m.Collection); name != "" {
			// A session referencing a deleted/unknown collection stays in General.
			if canon, ok := knownByFold[strings.ToLower(name)]; ok {
				target = canon
			}
		}
		all[target]++
		// A pinned session is listed in the sidebar's Pinned section, not in its
		// collection's group, so it is not counted in the group header either.
		if !m.Archived && !m.Pinned {
			active[target]++
		}
	}
	return all, active
}

// handleListCollections returns the ordered collection list (General first, then
// user-created collections in their stored order), each with a live session count.
func handleListCollections(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		cols := collectionsFor(c)
		store := ctxStoreFor(requestLogin(c))
		mems := collmem.In(userRoot(requestLogin(c)))
		known, err := cols.ListCollections()
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		colors, err := cols.CollectionColors()
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		icons, err := cols.CollectionIcons()
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		counts, active := collectionCounts(d, requestLogin(c), known)
		out := make([]collectionInfo, 0, len(known)+1)
		out = append(out, collectionInfo{
			Name:            sessions.GeneralCollection,
			Count:           counts[sessions.GeneralCollection],
			Active:          active[sessions.GeneralCollection],
			General:         true,
			Memories:        len(mems.List("")),
			MCPEnvironments: cols.MCPEnvironments(""),
			MCPServers:      cols.MCPServers(""),
		})
		for _, n := range known {
			squad, cwd := cols.CollectionProfile(n)
			// Import a legacy memory.md before counting, so the count matches
			// what the memories route will list.
			mems.EnsureMigrated(n)
			out = append(out, collectionInfo{
				Name:       n,
				Count:      counts[n],
				Active:     active[n],
				Color:      colors[n],
				Icon:       knownIcon(icons[n]),
				Squad:      squad,
				Cwd:        cwd,
				HasContext: store.HasContext(n),
				Memories:   len(mems.List(n)),
				// Per-call read: collections.json is small and the list is too.
				MCPEnvironments: cols.MCPEnvironments(n),
				MCPServers:      cols.MCPServers(n),
			})
		}
		c.JSON(http.StatusOK, gin.H{"collections": out})
	}
}

// handleCreateCollection adds a new collection, optionally with a colour.
func handleCreateCollection(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		var body struct {
			Name  string `json:"name"`
			Color string `json:"color"`
			Icon  string `json:"icon"`
		}
		_ = c.ShouldBindJSON(&body)
		name := strings.TrimSpace(body.Name)
		icon := strings.TrimSpace(body.Icon)
		if icon != "" && !collicons.Valid(icon) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "unknown icon"})
			return
		}
		if !sessions.ValidCollectionName(name) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid collection name"})
			return
		}
		color := strings.TrimSpace(body.Color)
		if !sessions.ValidCollectionColor(color) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid collection colour"})
			return
		}
		cols := collectionsFor(c)
		if _, _, err := cols.AddCollection(name); err != nil {
			if errors.Is(err, sessions.ErrArchivedName) {
				c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
				return
			}
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if color != "" {
			if err := cols.SetCollectionColor(name, color); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
		}
		if icon != "" {
			if err := cols.SetCollectionIcon(name, icon); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
		}
		if d.PushEvents != nil {
			d.PushEvents.broadcastOwned("collections_changed", "", requestLogin(c))
		}
		c.JSON(http.StatusCreated, gin.H{"name": name, "color": color, "icon": icon})
	}
}

// handleUpdateCollection renames a collection and/or changes its colour. A
// rename cascades onto every session filed under the old name, so no session is
// orphaned. Both fields are optional: send `name` to rename, `color` to recolour
// (empty string clears the colour), or both.
func handleUpdateCollection(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		old := strings.TrimSpace(c.Param("name"))
		// Unknown keys (memory_size / auto_update from an older client) are
		// ignored by the JSON binding.
		var body struct {
			Name  string  `json:"name"`
			Color *string `json:"color"`
			Icon  *string `json:"icon"`
			Squad *string `json:"squad"`
			Cwd   *string `json:"cwd"`
			// MCPEnvironments binds connectors to environments: a real
			// environment server, "none", or "" (remove the binding).
			MCPEnvironments map[string]string `json:"mcp_environments"`
			// MCPServers is the collection's whole MCP server list ([] clears it).
			MCPServers *[]string `json:"mcp_servers"`
		}
		_ = c.ShouldBindJSON(&body)
		general := old == "" || strings.EqualFold(old, sessions.GeneralCollection)
		// General takes MCP environment bindings and nothing else.
		if general && (old == "" || body.Name != "" || body.Color != nil || body.Icon != nil || body.Squad != nil || body.Cwd != nil || (body.MCPEnvironments == nil && body.MCPServers == nil)) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "the General collection cannot be modified"})
			return
		}
		// Validated before anything is written, so a bad binding refuses the
		// whole PATCH.
		bindings, err := validateMCPBindings(body.MCPEnvironments)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		var servers []string
		if body.MCPServers != nil {
			if servers, err = validateCollectionServers(*body.MCPServers); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
		}
		if general {
			if err := applyMCPBindings(collectionsFor(c), "", bindings); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			if body.MCPServers != nil {
				if err := collectionsFor(c).SetMCPServers("", servers); err != nil {
					c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
					return
				}
			}
			if d.PushEvents != nil {
				d.PushEvents.broadcastOwned("collections_changed", "", requestLogin(c))
			}
			c.JSON(http.StatusOK, gin.H{"name": sessions.GeneralCollection, "mcp_environments": collectionsFor(c).MCPEnvironments(""), "mcp_servers": collectionsFor(c).MCPServers("")})
			return
		}
		if body.Icon != nil {
			if ic := strings.TrimSpace(*body.Icon); ic != "" && !collicons.Valid(ic) {
				c.JSON(http.StatusBadRequest, gin.H{"error": "unknown icon"})
				return
			}
		}
		cols := collectionsFor(c)
		// Bindings for an unknown collection: 404 before anything is written.
		if (len(bindings) > 0 || body.MCPServers != nil) && !collectionKnown(cols, old) {
			c.JSON(http.StatusNotFound, gin.H{"error": "collection not found"})
			return
		}

		// Resolve the collection's name after any rename — colour/profile edits key off it.
		current := old
		if newName := strings.TrimSpace(body.Name); newName != "" && newName != old {
			if !sessions.ValidCollectionName(newName) {
				c.JSON(http.StatusBadRequest, gin.H{"error": "invalid collection name"})
				return
			}
			_, ok, err := cols.RenameCollection(old, newName)
			if errors.Is(err, sessions.ErrArchivedName) {
				c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
				return
			}
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			if !ok {
				c.JSON(http.StatusNotFound, gin.H{"error": "collection not found"})
				return
			}
			// Cascade onto the caller's member sessions (in-memory + persisted).
			// Cookie mode: only the acting user's sessions — another user's
			// same-named collection is a different collection.
			for _, m := range d.Registry.ListFor(requestLogin(c)) {
				if strings.EqualFold(sessions.NormalizeCollectionName(m.Collection), old) {
					d.Registry.SetCollection(m.ID, newName)
				}
			}
			current = newName
		}

		if body.Color != nil {
			if err := cols.SetCollectionColor(current, strings.TrimSpace(*body.Color)); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
		}

		if body.Icon != nil {
			if err := cols.SetCollectionIcon(current, strings.TrimSpace(*body.Icon)); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
		}

		// Per-collection scalars (squad / cwd). Validate the incoming values, then
		// apply them atomically via UpdateCollectionProfile (single locked
		// read-modify-write). Only fields present in the body change; an empty
		// string clears that field.
		if body.Squad != nil || body.Cwd != nil {
			cur := cols.CollectionProfileFull(current)
			sq, cw := cur.Squad, cur.Cwd
			if body.Squad != nil {
				sq = strings.TrimSpace(*body.Squad)
			}
			if body.Cwd != nil {
				cw = strings.TrimSpace(*body.Cwd)
			}
			if sq != "" && d.Manager != nil && !d.Manager.HasSquad(strings.ToLower(sq)) {
				c.JSON(http.StatusBadRequest, gin.H{"error": "unknown squad " + sq})
				return
			}
			if cw != "" {
				if info, err := os.Stat(cw); err != nil || !info.IsDir() {
					c.JSON(http.StatusBadRequest, gin.H{"error": "default folder is not a directory"})
					return
				}
			}
			if err := cols.UpdateCollectionProfile(current, func(p *sessions.CollectionProfileData) {
				if body.Squad != nil {
					p.Squad = sq
				}
				if body.Cwd != nil {
					p.Cwd = cw
				}
			}); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
		}

		if len(bindings) > 0 {
			if err := applyMCPBindings(cols, current, bindings); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
		}

		if body.MCPServers != nil {
			if err := cols.SetMCPServers(current, servers); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
		}

		if d.PushEvents != nil {
			d.PushEvents.broadcastOwned("collections_changed", "", requestLogin(c))
		}
		out := gin.H{"name": current}
		if body.MCPServers != nil {
			out["mcp_servers"] = cols.MCPServers(current)
		}
		if body.MCPEnvironments != nil {
			out["mcp_environments"] = cols.MCPEnvironments(current)
		}
		if body.Color != nil {
			out["color"] = strings.TrimSpace(*body.Color)
		}
		if body.Icon != nil {
			out["icon"] = strings.TrimSpace(*body.Icon)
		}
		c.JSON(http.StatusOK, out)
	}
}

// handleDeleteCollection removes a collection; its member sessions fall back to
// the General bucket (their Collection field is cleared).
func handleDeleteCollection(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		name := strings.TrimSpace(c.Param("name"))
		if name == "" || strings.EqualFold(name, sessions.GeneralCollection) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "the General collection cannot be deleted"})
			return
		}
		_, ok, err := collectionsFor(c).RemoveCollection(name)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		if !ok {
			c.JSON(http.StatusNotFound, gin.H{"error": "collection not found"})
			return
		}
		// Only the acting user's sessions fall back (all sessions outside cookie mode).
		for _, m := range d.Registry.ListFor(requestLogin(c)) {
			// An archived session keeps the name: the collection may be
			// restored from the archive, or the session found by it.
			if m.Archived {
				continue
			}
			if strings.EqualFold(sessions.NormalizeCollectionName(m.Collection), name) {
				d.Registry.SetCollection(m.ID, "") // → General
			}
		}
		if d.PushEvents != nil {
			d.PushEvents.broadcastOwned("collections_changed", "", requestLogin(c))
		}
		c.JSON(http.StatusOK, gin.H{"ok": true})
	}
}

// resolveKnownCollection returns the canonical stored name for a collection path
// param, or "" (with a written 4xx response) when it is General or unknown. The
// context routes only operate on real, existing user collections.
func resolveKnownCollection(c *gin.Context) (string, bool) {
	name := strings.TrimSpace(c.Param("name"))
	if name == "" || strings.EqualFold(name, sessions.GeneralCollection) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "the General collection has no context"})
		return "", false
	}
	known, err := collectionsFor(c).ListCollections()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return "", false
	}
	for _, n := range known {
		if strings.EqualFold(n, name) {
			return n, true
		}
	}
	c.JSON(http.StatusNotFound, gin.H{"error": "collection not found"})
	return "", false
}

// handleGetCollectionContext returns a full editor snapshot for one collection:
// its instructions plus its per-session defaults (squad, cwd, color). Writes are
// split — instructions via PUT …/context, scalars via PATCH — but a single GET
// hands the editor everything it needs. The collection's memories have their own
// routes (…/memories).
func handleGetCollectionContext(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		name, ok := resolveKnownCollection(c)
		if !ok {
			return
		}
		cols := collectionsFor(c)
		store := ctxStoreFor(requestLogin(c))
		squad, cwd := cols.CollectionProfile(name)
		colors, _ := cols.CollectionColors()
		icons, _ := cols.CollectionIcons()
		c.JSON(http.StatusOK, gin.H{
			"icon":         knownIcon(icons[name]),
			"name":         name,
			"instructions": store.ReadInstructions(name),
			"squad":        squad,
			"cwd":          cwd,
			"color":        colors[name],
		})
	}
}

// handleSetCollectionContext replaces a collection's instructions (an empty
// string removes the file). Unknown keys — an older client's `memory` — are
// ignored. Per-session defaults (squad/cwd) go through PATCH, not here.
func handleSetCollectionContext(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		name, ok := resolveKnownCollection(c)
		if !ok {
			return
		}
		var body struct {
			Instructions *string `json:"instructions"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body"})
			return
		}
		store := ctxStoreFor(requestLogin(c))
		if body.Instructions != nil {
			if err := store.WriteInstructions(name, *body.Instructions); err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
				return
			}
		}
		if d.PushEvents != nil {
			d.PushEvents.broadcastOwned("collections_changed", "", requestLogin(c))
		}
		c.JSON(http.StatusOK, gin.H{
			"name":         name,
			"has_context":  store.HasContext(name),
			"instructions": store.ReadInstructions(name),
		})
	}
}

// handlePinSession pins or unpins a session ({pinned: bool}). A pinned session
// is listed in the web UI's Pinned section above the collections.
func handlePinSession(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.Param("id")
		var body struct {
			Pinned bool `json:"pinned"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body"})
			return
		}
		if !d.Registry.SetPinned(id, body.Pinned) {
			c.JSON(http.StatusNotFound, gin.H{"error": "session not found"})
			return
		}
		if d.PushEvents != nil {
			d.PushEvents.broadcastData("session_pinned", id, map[string]any{"pinned": body.Pinned})
		}
		meta, _ := d.Registry.Get(id)
		c.JSON(http.StatusOK, meta)
	}
}

// handleMoveSession files a session under a collection (empty ⇒ General). The
// target must be General or an existing collection; an unknown name is rejected
// so a typo can't strand a session under a phantom collection.
func handleMoveSession(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.Param("id")
		if _, ok := d.Registry.Get(id); !ok {
			c.JSON(http.StatusNotFound, gin.H{"error": "session not found"})
			return
		}
		var body struct {
			Collection string `json:"collection"`
		}
		_ = c.ShouldBindJSON(&body)
		target := sessions.NormalizeCollectionName(body.Collection)
		if target != "" {
			known, err := collectionsFor(c).ListCollections()
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
				return
			}
			found := ""
			for _, n := range known {
				if strings.EqualFold(n, target) {
					found = n
					break
				}
			}
			if found == "" {
				c.JSON(http.StatusBadRequest, gin.H{"error": "unknown collection"})
				return
			}
			target = found // canonical stored casing
		}
		if !d.Registry.SetCollection(id, target) {
			c.JSON(http.StatusNotFound, gin.H{"error": "session not found"})
			return
		}
		if d.PushEvents != nil {
			name := target
			if name == "" {
				name = sessions.GeneralCollection
			}
			d.PushEvents.broadcastData("session_moved", id, map[string]any{"collection": name})
		}
		meta, _ := d.Registry.Get(id)
		c.JSON(http.StatusOK, meta)
	}
}

// collectionKnown reports whether name is one of cols' collections (any case).
func collectionKnown(cols *sessions.Collections, name string) bool {
	known, err := cols.ListCollections()
	if err != nil {
		return false
	}
	for _, n := range known {
		if strings.EqualFold(n, name) {
			return true
		}
	}
	return false
}
