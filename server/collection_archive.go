package main

import (
	"errors"
	"net/http"
	"os"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/blouargant/omnis/internal/sessions"
)

// inCollection reports whether m's own collection name (normalised, so blank
// and "General" are both "") equals name, ignoring case.
func inCollection(m *sessions.SessionMeta, name string) bool {
	return strings.EqualFold(sessions.NormalizeCollectionName(m.Collection), name)
}

// handleArchiveCollection backs POST /api/collections/:name/archive: the
// collection leaves the active list and every one of the caller's sessions
// filed in it is archived with it. Nothing is touched when a session is busy.
func handleArchiveCollection(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		name := strings.TrimSpace(c.Param("name"))
		if sessions.NormalizeCollectionName(name) == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "the General collection cannot be archived"})
			return
		}
		cols := collectionsFor(c)
		login := requestLogin(c)
		var members []*sessions.SessionMeta
		busy := []gin.H{}
		for _, m := range d.Registry.ListFor(login) {
			if m.Archived || !inCollection(m, name) {
				continue
			}
			members = append(members, m)
			if reason := sessionBusyReason(d, m.ID); reason != "" {
				busy = append(busy, gin.H{"id": m.ID, "title": sessionDisplayName(m), "reason": reason})
			}
		}
		if len(busy) > 0 {
			c.JSON(http.StatusConflict, gin.H{"error": "some sessions of this collection are busy", "busy": busy})
			return
		}
		if _, err := cols.ArchiveCollection(name); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				c.JSON(http.StatusNotFound, gin.H{"error": "collection not found"})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		ids := []string{}
		for _, m := range members {
			if archiveSessionCore(d, m.ID, true) {
				ids = append(ids, m.ID)
			}
		}
		if d.PushEvents != nil {
			d.PushEvents.broadcastOwned("collections_changed", "", login)
		}
		// session_ids lets the web UI close the archived chats' open tabs.
		c.JSON(http.StatusOK, gin.H{"archived_sessions": len(ids), "session_ids": ids})
	}
}

// handleListArchivedCollections backs GET /api/archive/collections.
func handleListArchivedCollections(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		list, err := collectionsFor(c).ListArchivedCollections()
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		restorable := map[string]int{}
		archived := map[string]int{}
		for _, m := range d.Registry.ListFor(requestLogin(c)) {
			if m.Hidden || !m.Archived {
				continue
			}
			k := strings.ToLower(sessions.NormalizeCollectionName(m.Collection))
			archived[k]++
			if m.ArchivedWithCollection {
				restorable[k]++
			}
		}
		out := make([]gin.H, 0, len(list))
		for _, e := range list {
			k := strings.ToLower(e.Name)
			out = append(out, gin.H{
				"name": e.Name, "archived_at": e.ArchivedAt, "color": e.Color, "icon": e.Icon,
				"squad": e.Squad, "cwd": e.Cwd, "mcp_environments": e.MCPEnvironments,
				"restorable": restorable[k], "archived_sessions": archived[k],
			})
		}
		c.JSON(http.StatusOK, gin.H{"collections": out})
	}
}

// handleRestoreArchivedCollection backs POST /api/archive/collections/:name/restore.
func handleRestoreArchivedCollection(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		name := strings.TrimSpace(c.Param("name"))
		var body struct {
			Sessions int `json:"sessions"`
		}
		_ = c.ShouldBindJSON(&body)
		var marked []*sessions.SessionMeta
		for _, m := range d.Registry.ListFor(requestLogin(c)) {
			if !m.Hidden && m.Archived && m.ArchivedWithCollection && inCollection(m, name) {
				marked = append(marked, m)
			}
		}
		sort.SliceStable(marked, func(i, j int) bool { return marked[i].LastUsedAt.After(marked[j].LastUsedAt) })
		n := body.Sessions
		if n < 0 {
			n = 0
		}
		if n > len(marked) {
			n = len(marked)
		}
		if err := collectionsFor(c).RestoreCollection(name); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				c.JSON(http.StatusNotFound, gin.H{"error": "archived collection not found"})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		ids := []string{}
		for _, m := range marked[:n] {
			if unarchiveSessionCore(d, m.ID) {
				ids = append(ids, m.ID)
			}
		}
		if d.PushEvents != nil {
			d.PushEvents.broadcastOwned("collections_changed", "", requestLogin(c))
		}
		// session_ids lets the web UI make the restored chats' open tabs live again.
		c.JSON(http.StatusOK, gin.H{"restored": len(ids), "session_ids": ids})
	}
}

// handleDeleteArchivedCollection backs DELETE /api/archive/collections/:name.
func handleDeleteArchivedCollection(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		if err := collectionsFor(c).DeleteArchivedCollection(strings.TrimSpace(c.Param("name"))); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				c.JSON(http.StatusNotFound, gin.H{"error": "archived collection not found"})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		if d.PushEvents != nil {
			d.PushEvents.broadcastOwned("collections_changed", "", requestLogin(c))
		}
		c.JSON(http.StatusOK, gin.H{"ok": true})
	}
}

// handleArchivedSessionCollections backs GET /api/archive/session-collections:
// the distinct collections the caller's archived sessions came from.
func handleArchivedSessionCollections(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		cols := collectionsFor(c)
		counts := map[string]int{}
		for _, m := range d.Registry.ListFor(requestLogin(c)) {
			if m.Hidden || !m.Archived {
				continue
			}
			n := sessions.NormalizeCollectionName(m.Collection)
			if n == "" {
				n = sessions.GeneralCollection
			}
			counts[n]++
		}
		names := make([]string, 0, len(counts))
		for n := range counts {
			names = append(names, n)
		}
		sort.Strings(names)
		out := make([]gin.H, 0, len(names))
		for _, n := range names {
			out = append(out, gin.H{"name": n, "status": cols.CollectionStatus(n), "count": counts[n]})
		}
		c.JSON(http.StatusOK, gin.H{"collections": out})
	}
}

// handleUnarchiveSession backs POST /api/sessions/:id/unarchive. A session
// whose collection is archived needs a collection_action ("restore" the
// collection or file the session in "general"); one whose collection no longer
// exists is moved to General.
func handleUnarchiveSession(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.Param("id")
		var body struct {
			CollectionAction string `json:"collection_action"`
		}
		_ = c.ShouldBindJSON(&body)
		meta, ok := d.Registry.Snapshot(id)
		if !ok {
			c.JSON(http.StatusNotFound, gin.H{"error": "session not found"})
			return
		}
		movedToGeneral := false
		if coll := sessions.NormalizeCollectionName(meta.Collection); coll != "" && meta.Archived {
			cols := collectionsFor(c)
			status := cols.CollectionStatus(coll)
			if status == "deleted" {
				// "deleted" also answers a failed config load: only treat the
				// name as gone when both lists load and neither holds it.
				active, err1 := cols.ListCollections()
				arch, err2 := cols.ListArchivedCollections()
				if err1 != nil || err2 != nil {
					c.JSON(http.StatusInternalServerError, gin.H{"error": "cannot read the collections"})
					return
				}
				for _, n := range active {
					if strings.EqualFold(n, coll) {
						status = "active"
					}
				}
				for _, e := range arch {
					if strings.EqualFold(e.Name, coll) {
						status = "archived"
					}
				}
			}
			switch status {
			case "archived":
				switch body.CollectionAction {
				case "restore":
					if err := cols.RestoreCollection(coll); err != nil {
						c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
						return
					}
					if d.PushEvents != nil {
						d.PushEvents.broadcastOwned("collections_changed", "", requestLogin(c))
					}
				case "general":
					d.Registry.SetCollection(id, "")
				default:
					c.JSON(http.StatusConflict, gin.H{
						"error": "the collection of this session is archived", "collection": coll,
						"collection_status": "archived",
					})
					return
				}
			case "deleted":
				d.Registry.SetCollection(id, "")
				movedToGeneral = true
			}
		}
		if !unarchiveSessionCore(d, id) {
			if _, exists := d.Registry.Get(id); exists {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "could not restore the session"})
				return
			}
			c.JSON(http.StatusNotFound, gin.H{"error": "session not found"})
			return
		}
		m, _ := d.Registry.Snapshot(id)
		c.JSON(http.StatusOK, struct {
			*sessions.SessionMeta
			MovedToGeneral bool `json:"moved_to_general,omitempty"`
		}{&m, movedToGeneral})
	}
}
