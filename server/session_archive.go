package main

import (
	"log"
	"os"
	"path/filepath"
	"sync"

	"github.com/blouargant/omnis/internal/sessions"
)

// archiveSessionCore archives a session and detaches it from its agent
// generation: the push watcher stops, the generation pin is released, its
// loops and event subscriptions go, its transient stores are dropped, and it
// is indexed at once. withCollection marks it as archived together with its
// whole collection. False when the session does not exist or its file could
// not be moved (it then stays active).
func archiveSessionCore(d serverDeps, id string, withCollection bool) bool {
	var ok bool
	if withCollection {
		ok = d.Registry.ArchiveWithCollection(id)
	} else {
		ok = d.Registry.SetArchived(id, true)
	}
	if !ok {
		log.Printf("sessions: could not archive session %s", id)
		return false
	}
	if d.Scheduler != nil {
		d.Scheduler.RemoveLoopsForSession(id)
	}
	if d.Events != nil {
		d.Events.RemoveForSession(ownerOfSession(d, id), id)
	}
	if d.PushMgr != nil {
		d.PushMgr.Stop(id)
	}
	if d.Manager != nil {
		d.Manager.Release(id)
	}
	// Archiving detaches the session from its generation; drop its transient
	// per-session stores too so an archived session leaves nothing stranded.
	forgetSessionState(d, id)
	if d.PushEvents != nil {
		d.PushEvents.notify(id)
	}
	// Archiving is a natural session-end signal: index the session now rather
	// than waiting for the idle indexer's staleness threshold.
	if meta, ok := d.Registry.Get(id); ok && meta != nil && d.EventBus != nil {
		indexSession(d.Registry, d.EventBus, meta.UserID, id)
	}
	return true
}

// unarchiveSessionCore restores an archived session to active: it is pinned
// to the current generation again and its push watcher restarts so background
// mailbox turns are delivered. False when the session does not exist.
func unarchiveSessionCore(d serverDeps, id string) bool {
	if !d.Registry.SetArchived(id, false) {
		log.Printf("sessions: could not unarchive session %s", id)
		return false
	}
	userID := sessions.UserID()
	if meta, ok := d.Registry.Get(id); ok && meta.UserID != "" {
		userID = meta.UserID
	}
	if d.Manager != nil {
		d.Manager.Pin(id)
	}
	if d.PushMgr != nil {
		d.PushMgr.Watch(d.rootCtx, d, id, userID)
	}
	if d.PushEvents != nil {
		d.PushEvents.notify(id)
	}
	return true
}

// sessionBusyReason says why a session cannot be archived right now: "turn"
// (a turn is running), "question" (an unanswered question is pending), "task"
// (a background task is running), or "" when it is idle.
func sessionBusyReason(d serverDeps, id string) string {
	if d.RunGuard != nil && d.RunGuard.busy(id) {
		return "turn"
	}
	if d.AskUserRegistry != nil && len(d.AskUserRegistry.Pending(id)) > 0 {
		return "question"
	}
	if meta, ok := d.Registry.Get(id); ok {
		if q := sessionBgQueue(d, meta.UserID, id); q != nil {
			for _, t := range q.ListTasks() {
				if t.Status == "running" {
					return "task"
				}
			}
		}
	}
	return ""
}

// collectionResolver maps a session id to the collection whose context and
// memory its turns use: its normalised collection name when that collection is
// active for the session's owner, else "" (General). A name that is archived
// (a scheduled run filed into it) or deleted resolves to General, so memory
// writes never recreate a directory beside the archived copy.
// rootFor maps a session owner to the state root holding its collections.
var collectionStatusErrOnce sync.Once

func collectionResolver(reg *sessions.Registry, rootFor func(owner string) string) func(string) string {
	return func(sessionID string) string {
		m, ok := reg.Get(sessionID)
		if !ok {
			return ""
		}
		name := sessions.NormalizeCollectionName(m.Collection)
		if name == "" {
			return ""
		}
		st, err := sessions.CollectionsIn(rootFor(m.UserID)).CollectionStatusErr(name)
		if err != nil {
			// Unreliable status: keep the chat in its collection rather than
			// silently filing its memory under General.
			collectionStatusErrOnce.Do(func() {
				log.Printf("sessions: cannot read the collections files, treating %q as active: %v", name, err)
			})
			return name
		}
		if st != "active" {
			return ""
		}
		return name
	}
}

// repairArchives settles what an interrupted archive left behind, before the
// registry loads the conversation files: files in the wrong directory, and
// half-moved collection directories on the shared root and, in cookie mode,
// on every per-user root.
func repairArchives(cookieMode bool) {
	fixed := sessions.RepairConversationLocations()
	roots := []string{userRoot("")}
	if cookieMode {
		if es, err := os.ReadDir(filepath.Join(userRoot(""), "users")); err == nil {
			for _, e := range es {
				if e.IsDir() {
					roots = append(roots, filepath.Join(userRoot(""), "users", e.Name()))
				}
			}
		}
	}
	colls := 0
	for _, r := range roots {
		n, err := sessions.CollectionsIn(r).RepairArchive()
		if err != nil {
			log.Printf("server: archive repair of %s: %v", r, err)
		}
		colls += n
	}
	if fixed > 0 || colls > 0 {
		log.Printf("server: archive repair fixed %d conversation file(s) and %d collection(s)", fixed, colls)
	}
}
