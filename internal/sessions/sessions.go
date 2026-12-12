// Package sessions owns the multi-session metadata registry and the
// per-session conversation files on disk. Both the HTTP server and the
// embedded TUI consume the same types here so chat history and squad
// routing stay consistent across surfaces.
package sessions

import (
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	petname "github.com/dustinkirkland/golang-petname"
)

// DefaultUserID is the user ID every session is attributed to when no owner
// is configured (a single-user install: web UI, TUI, A2A). The value is part
// of the on-disk session naming scheme (agent.SessionSuffix), so do not change
// it without a migration. A multi-user deployment runs one omnis-server per
// user and configures the real login with SetUserID (OMNIS_USER_ID) — see
// docs/multi-user-containers.md.
const DefaultUserID = "web-user"

var (
	userIDMu sync.RWMutex
	userID   = DefaultUserID
)

// UserID returns the login every session created by this process is
// attributed to: the value given to SetUserID, or DefaultUserID when none was.
func UserID() string {
	userIDMu.RLock()
	defer userIDMu.RUnlock()
	return userID
}

// SetUserID configures the process-wide session owner. The server calls it
// once at boot, before the registry is built, from OMNIS_USER_ID. Whitespace
// is trimmed; an empty id restores DefaultUserID.
func SetUserID(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		id = DefaultUserID
	}
	userIDMu.Lock()
	userID = id
	userIDMu.Unlock()
}

// SessionMeta is what we know about a chat session at the
// orchestrator layer. The actual conversation history lives in the
// per-session ConversationFile; this struct only tracks lifecycle
// metadata for listing in the UI.
type SessionMeta struct {
	ID         string    `json:"id"`
	Title      string    `json:"title,omitempty"`
	UserID     string    `json:"user_id"`
	CreatedAt  time.Time `json:"created_at"`
	LastUsedAt time.Time `json:"last_used_at"`
	Turns      int       `json:"turns"`
	// Squad is the agent squad this session uses. Chosen at session
	// creation and persisted in the conversation file. Empty means the
	// default squad (back-compat for pre-squad conversation files).
	Squad string `json:"squad,omitempty"`
	// Collection is the thematic folder ("Collection") this session is filed
	// under, mirrored from the conversation file. Empty means the virtual
	// "General" collection (see collections.go GeneralCollection): a session is
	// in exactly one collection, and moving it back to General clears the field.
	// The set of user-created collections is persisted separately in
	// collections.json; this only records which one a session belongs to.
	Collection string `json:"collection,omitempty"`
	// ParentID is the session this one was forked from, mirrored from the
	// conversation file (empty for an original conversation).
	ParentID string `json:"parent_id,omitempty"`
	// Archived marks a session as set-aside-but-kept: not active, but still
	// present and viewable (read-only). Archived sessions stay in the registry
	// (so the GC retains their files and they keep feeding semantic-recall
	// indexes) and are surfaced in a separate panel by the UI surfaces. The flag
	// is persisted in the conversation file so it survives server restarts.
	Archived bool `json:"archived,omitempty"`
	// ArchivedWithCollection is set when the session was archived as part of
	// archiving its whole collection.
	ArchivedWithCollection bool `json:"archived_with_collection,omitempty"`
	// Hidden marks a utility session that should not appear in the sidebar
	// session list (e.g. the in-Settings "Settings assistant" Helper session).
	// Hidden sessions are otherwise fully functional and persisted — they stay
	// in the registry (pinned, watched, retained, ask-user delivered); only the
	// HTTP session-list handler filters them out. Persisted in the conversation
	// file so the flag survives server restarts.
	Hidden bool `json:"hidden,omitempty"`
	// Pinned marks a session the user pinned: the web UI lists it in a
	// "Pinned" section above the collections (and not in its collection's
	// group). Persisted in the conversation file.
	Pinned bool `json:"pinned,omitempty"`
	// PermissionMode mirrors the conversation file's permission-mode override
	// ("" = configured default).
	PermissionMode string `json:"permission_mode,omitempty"`
	// Goal is the session's active /goal completion condition, mirrored from the
	// conversation file so the server can restore an in-progress goal on restart.
	// Empty when no goal is active. The live goal state lives in the process-wide
	// goal store; this is only the durable condition for resume.
	Goal string `json:"goal,omitempty"`
	// Cwd is the session's working directory, mirrored from the conversation file
	// so the server can seed the in-memory cwd store on restart and a session
	// (plus any fork) resumes in the same environment. Empty means "never
	// navigated" (resolves to the process root). The live cwd lives in the
	// process-wide bashCwd store; this is only the durable value for resume.
	Cwd string `json:"cwd,omitempty"`
	// Indexed is set by the idle indexer (and on archive) once the session has
	// been handed to the session-search index (EventSessionIndexNow). It is
	// in-memory only and cleared by Touch on new activity so a session that
	// keeps evolving gets re-indexed; it is deliberately not persisted, so a
	// server restart re-indexes idle sessions once (an idempotent upsert).
	Indexed bool `json:"-"`
	// PendingQuestions are durable questions loaded from disk at boot, restored
	// into the ask-user registry by the server. Not part of the session list.
	PendingQuestions []PendingQuestion `json:"-"`
}

// Registry is the in-memory session index. It is safe for concurrent
// use and is the single source of truth for "which sessions exist
// right now".
type Registry struct {
	mu    sync.RWMutex
	items map[string]*SessionMeta
}

// NewRegistry returns a Registry seeded from the on-disk conversation
// files so the sidebar repopulates after a process restart.
func NewRegistry() *Registry {
	r := &Registry{items: make(map[string]*SessionMeta)}
	for _, m := range LoadPersistedSessions() {
		r.items[m.ID] = m
	}
	return r
}

// NewEmptyRegistry returns a Registry with no entries and skips the
// disk scan. Intended for tests that want to seed the registry
// directly via Add.
func NewEmptyRegistry() *Registry {
	return &Registry{items: make(map[string]*SessionMeta)}
}

// Add inserts m into the registry, overwriting any existing entry
// with the same ID. Intended for tests and for restoring sessions
// during startup outside of NewRegistry.
func (r *Registry) Add(m *SessionMeta) {
	if m == nil || m.ID == "" {
		return
	}
	r.mu.Lock()
	r.items[m.ID] = m
	r.mu.Unlock()
}

// NewWithName creates a session with a caller-supplied name (rather than the
// auto-generated petname). Returns nil + false when the name collides with
// an existing session or fails sanitisation. Used by the A2A handler when
// `metadata.create:true` requests an explicitly-named session.
func (r *Registry) NewWithName(name, squad string) (*SessionMeta, bool) {
	if !ValidName(name) {
		return nil, false
	}
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.items[name]; exists {
		return nil, false
	}
	m := &SessionMeta{
		ID:         name,
		UserID:     UserID(),
		CreatedAt:  now,
		LastUsedAt: now,
		Squad:      squad,
	}
	r.items[m.ID] = m
	return m, true
}

// ValidName accepts the character set the petname generator uses
// (kebab-case lowercase). Constraining the surface here so a remote
// caller can't accidentally inject path separators or shell-special
// bytes into a filename downstream (session ID is used as the
// conversation file name).
func ValidName(name string) bool {
	if name == "" || len(name) > 80 {
		return false
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= '0' && r <= '9':
		case r == '-':
		default:
			return false
		}
	}
	return true
}

// New creates a session with an auto-generated petname ID, owned by UserID().
func (r *Registry) New(squad string) *SessionMeta { return r.NewFor("", squad) }

// NewFor creates a session with an auto-generated petname ID, owned by owner
// ("" ⇒ UserID()). In the default single-user mode every caller passes ""
// (or UserID() directly), so behaviour is unchanged.
func (r *Registry) NewFor(owner, squad string) *SessionMeta {
	if owner == "" {
		owner = UserID()
	}
	now := time.Now()
	r.mu.Lock()
	m := &SessionMeta{
		ID:         r.uniqueName(),
		UserID:     owner,
		CreatedAt:  now,
		LastUsedAt: now,
		Squad:      squad,
	}
	r.items[m.ID] = m
	r.mu.Unlock()
	return m
}

// uniqueName generates a human-readable adjective-noun name that does not
// collide with any session already in the registry. Must be called with r.mu held.
func (r *Registry) uniqueName() string {
	for {
		name := petname.Generate(2, "-")
		if _, exists := r.items[name]; !exists {
			return name
		}
	}
}

// Get returns the metadata for sessionID, if present.
func (r *Registry) Get(id string) (*SessionMeta, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	m, ok := r.items[id]
	return m, ok
}

// Snapshot returns a copy of a session's metadata taken under the registry lock,
// so callers can read several fields (Turns, Archived, Hidden, …) without racing
// the setters that write them through the shared pointer Get returns.
func (r *Registry) Snapshot(id string) (SessionMeta, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	m, ok := r.items[id]
	if !ok {
		return SessionMeta{}, false
	}
	return *m, true
}

// IsArchived reports a session's archived flag, read under the registry lock
// (SetArchived writes it under the same lock, so reading meta.Archived through
// the pointer Get returns would race). ok is false for an unknown session.
func (r *Registry) IsArchived(id string) (archived, ok bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	m, ok := r.items[id]
	if !ok {
		return false, false
	}
	return m.Archived, true
}

// Touch marks a session as used and increments the turn counter.
func (r *Registry) Touch(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if m, ok := r.items[id]; ok {
		m.LastUsedAt = time.Now()
		m.Turns++
		// New activity changes the conversation; let the idle indexer
		// re-index this session once it goes stale again.
		m.Indexed = false
	}
}

// MarkIndexed flags a session so the idle indexer skips it until new activity
// (Touch) clears the flag. In-memory only — see SessionMeta.Indexed.
func (r *Registry) MarkIndexed(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if m, ok := r.items[id]; ok {
		m.Indexed = true
	}
}

// SetArchived sets (or clears) the archived flag on a session and persists it
// synchronously by moving the conversation file between logs/ and
// logs/archive/. Returns true when a session was found. Archived sessions
// remain in the registry so the GC keeps their files (see server/gc.go
// activeFromRegistry).
func (r *Registry) SetArchived(id string, v bool) bool {
	return r.setArchived(id, v, false)
}

// ArchiveWithCollection archives a session as part of archiving its whole
// collection (the conversation file carries the marker).
func (r *Registry) ArchiveWithCollection(id string) bool {
	return r.setArchived(id, true, true)
}

func (r *Registry) setArchived(id string, v, withCollection bool) bool {
	r.mu.Lock()
	m, ok := r.items[id]
	var prevArch, prevWith bool
	if ok {
		prevArch, prevWith = m.Archived, m.ArchivedWithCollection
		m.Archived = v
		m.ArchivedWithCollection = v && withCollection
	}
	r.mu.Unlock()
	if !ok {
		return false
	}
	var err error
	if v {
		err = ArchiveConversation(id, withCollection)
	} else {
		err = UnarchiveConversation(id)
	}
	if err != nil {
		log.Printf("sessions: failed to persist archived state for session %s: %v", id, err)
		// The file did not move: keep the registry in step with the disk.
		r.mu.Lock()
		if m2, ok := r.items[id]; ok {
			m2.Archived, m2.ArchivedWithCollection = prevArch, prevWith
		}
		r.mu.Unlock()
		return false
	}
	return true
}

// SetHidden sets (or clears) the hidden flag on a session (in-memory + persisted
// to the conversation file asynchronously, mirroring SetArchived). A hidden
// session is omitted from the HTTP session-list but otherwise unchanged. Returns
// true when a session was found.
func (r *Registry) SetHidden(id string, v bool) bool {
	r.mu.Lock()
	m, ok := r.items[id]
	if ok {
		m.Hidden = v
	}
	r.mu.Unlock()
	if !ok {
		return false
	}
	go func() {
		if err := SetConversationHidden(id, v); err != nil {
			log.Printf("sessions: failed to persist hidden flag for session %s: %v", id, err)
		}
	}()
	return true
}

// SetPinned sets (or clears) the pinned flag on a session (in-memory +
// persisted asynchronously, mirroring SetArchived). Returns true when a
// session was found.
func (r *Registry) SetPinned(id string, v bool) bool {
	r.mu.Lock()
	m, ok := r.items[id]
	if ok {
		m.Pinned = v
	}
	r.mu.Unlock()
	if !ok {
		return false
	}
	go func() {
		if err := SetConversationPinned(id, v); err != nil {
			log.Printf("sessions: failed to persist pinned flag for session %s: %v", id, err)
		}
	}()
	return true
}

// SetPermissionMode sets (or clears, with "") the session's permission-mode
// override in memory ONLY. Callers persist with SetConversationPermissionMode
// themselves (synchronously), so there is exactly one ordered disk write.
// Returns true when a session was found.
func (r *Registry) SetPermissionMode(id, mode string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	m, ok := r.items[id]
	if ok {
		m.PermissionMode = mode
	}
	return ok
}

// SetSquad updates the squad a session is bound to (in-memory + persisted to
// the conversation file asynchronously, mirroring SetArchived). Called by the
// Omnis routing dispatch loop when control moves to a different squad mid-turn
// so the session resumes on that squad on the next turn and survives a restart.
// Returns true when a session was found.
func (r *Registry) SetSquad(id, squad string) bool {
	r.mu.Lock()
	m, ok := r.items[id]
	if ok {
		m.Squad = squad
	}
	r.mu.Unlock()
	if !ok {
		return false
	}
	go func() {
		if err := SetConversationSquad(id, squad); err != nil {
			log.Printf("sessions: failed to persist squad for session %s: %v", id, err)
		}
	}()
	return true
}

// SetCollection files a session under a collection (in-memory + persisted to
// the conversation file asynchronously, mirroring SetSquad). An empty name
// (the General bucket) clears the field. Returns true when a session was found.
func (r *Registry) SetCollection(id, collection string) bool {
	r.mu.Lock()
	m, ok := r.items[id]
	if ok {
		m.Collection = collection
	}
	r.mu.Unlock()
	if !ok {
		return false
	}
	go func() {
		if err := SetConversationCollection(id, collection); err != nil {
			log.Printf("sessions: failed to persist collection for session %s: %v", id, err)
		}
	}()
	return true
}

// SetParentID records the session a fork was made from, in memory only (the
// fork's conversation file already carries it — see ForkConversation).
func (r *Registry) SetParentID(id, parent string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	m, ok := r.items[id]
	if ok {
		m.ParentID = parent
	}
	return ok
}

// Delete removes the session and its conversation file. Returns true
// when a session was found and removed.
func (r *Registry) Delete(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.items[id]; !ok {
		return false
	}
	delete(r.items, id)
	DeleteConversationFile(id)
	return true
}

// SetTurns overrides the in-memory turn counter (the sidebar count). Used after
// a rewind/fork resizes a session's history, since Touch only ever increments.
// Negative values clamp to 0. Returns true when a session was found.
func (r *Registry) SetTurns(id string, n int) bool {
	if n < 0 {
		n = 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	m, ok := r.items[id]
	if !ok {
		return false
	}
	m.Turns = n
	return true
}

// SetTitle updates the in-memory title. The caller is responsible for
// persisting the change via SetConversationTitle.
func (r *Registry) SetTitle(id, title string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	m, ok := r.items[id]
	if !ok {
		return false
	}
	m.Title = title
	return true
}

// SetTitleIf atomically updates the in-memory title only when it still equals
// want. It returns true when the swap happened. This guards the async
// auto-title refinement against clobbering a title the user manually changed
// in the meantime: the refiner sets want to the heuristic title it wrote, so a
// manual rename (any other value) makes the swap a no-op. The caller persists
// the change via SetConversationTitle only when this returns true.
func (r *Registry) SetTitleIf(id, want, title string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	m, ok := r.items[id]
	if !ok || m.Title != want {
		return false
	}
	m.Title = title
	return true
}

// List returns all sessions sorted by most recent activity, newest first.
// A freshly created session has LastUsedAt == CreatedAt == now, so new chats
// always sort to the top; sessions then re-sort up as they receive turns.
// Ties (e.g. two sessions touched in the same instant) fall back to creation
// time so the order stays deterministic.
func (r *Registry) List() []*SessionMeta {
	r.mu.RLock()
	out := make([]*SessionMeta, 0, len(r.items))
	for _, m := range r.items {
		out = append(out, m)
	}
	r.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if !out[i].LastUsedAt.Equal(out[j].LastUsedAt) {
			return out[i].LastUsedAt.After(out[j].LastUsedAt)
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out
}

// ListFor returns List() restricted to sessions owned by owner; an empty
// owner returns every session (same order as List).
func (r *Registry) ListFor(owner string) []*SessionMeta {
	all := r.List()
	if owner == "" {
		return all
	}
	out := all[:0:0]
	for _, m := range all {
		if m.UserID == owner {
			out = append(out, m)
		}
	}
	return out
}
