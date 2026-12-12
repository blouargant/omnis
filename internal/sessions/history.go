package sessions

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/blouargant/omnis/agent"
	"github.com/blouargant/omnis/core/toolmedia"
	"github.com/blouargant/omnis/internal/paths"
)

// logsDir returns the per-user logs directory ($OMNIS_HOME/logs). Resolved
// at each call so tests can redirect via t.Setenv("OMNIS_HOME", ...).
func logsDir() string { return paths.LogsDir() }

// convLocks serialises read-modify-write access to each session's conversation
// file. Every mutator below loads the file, edits it, and writes it back;
// without a per-session lock two goroutines (a user turn, a background mailbox
// push, the idle indexer, async title generation) can interleave their
// load/save — losing each other's updates or, worse, reading a half-written
// file and treating it as corrupt. Keyed by sessionID so unrelated sessions
// never contend.
var convLocks sync.Map // sessionID -> *sync.Mutex

func convLock(sessionID string) *sync.Mutex {
	m, _ := convLocks.LoadOrStore(sessionID, &sync.Mutex{})
	return m.(*sync.Mutex)
}

// ConversationTurn is one user→assistant exchange persisted to disk.
// TokenUsage records the token counts one agent contributed to a turn, plus the
// per-million prices in effect for that agent's model at the time the turn ran.
// Freezing the prices here is what keeps a past turn's budget stable: changing an
// agent's model (or editing a model's price) in models.json must not retroactively
// rewrite the cost of turns that were already billed at the old rate.
//
// Prompt is the TOTAL prompt size and already includes CacheRead + CacheCreate
// (adapters normalise it that way). The billed cost therefore splits the prompt
// into three rates:
//
//	fresh = Prompt - CacheRead - CacheCreate  (billed at InPricePerM)
//	cost  = fresh*InPricePerM + CacheRead*CacheReadPricePerM
//	         + CacheCreate*CacheCreatePricePerM + Output*OutPricePerM   (/1e6)
//
// A cache price of 0 means "no distinct cache rate" and falls back to InPricePerM;
// the input/output prices are omitted (zero) for legacy turns and fall back to a
// default rate. Cache-read is typically ~0.1× input, cache-creation ~1.25×.
type TokenUsage struct {
	Prompt int64 `json:"prompt"`
	Output int64 `json:"output"`
	// CacheRead / CacheCreate are the prompt-cache token counts (a subset of
	// Prompt): tokens served from cache, and tokens written to cache.
	CacheRead   int64 `json:"cache_read,omitempty"`
	CacheCreate int64 `json:"cache_create,omitempty"`
	// InPricePerM / OutPricePerM are the input/output price per million tokens
	// for this agent's model, captured at turn time (omitted when unknown).
	InPricePerM  float64 `json:"in_price_per_m,omitempty"`
	OutPricePerM float64 `json:"out_price_per_m,omitempty"`
	// CacheReadPricePerM / CacheCreatePricePerM are the prompt-cache read/write
	// prices per million tokens, frozen at turn time (0 ⇒ fall back to input).
	CacheReadPricePerM   float64 `json:"cache_read_price_per_m,omitempty"`
	CacheCreatePricePerM float64 `json:"cache_create_price_per_m,omitempty"`
}

// CostUSD prices one agent's usage in dollars. The input/output prices fall back
// to defInPerM/defOutPerM when this turn carries no frozen rate (legacy turns);
// the cache prices fall back to the (resolved) input rate. Prompt is the total
// prompt and includes the cache tokens, so the fresh (full-rate) input tokens are
// Prompt − CacheRead − CacheCreate. Mirrors the web UI's usageCostUSD and the
// TUI's totalCostDollars. This is the single source of truth for budget math.
func (u TokenUsage) CostUSD(defInPerM, defOutPerM float64) float64 {
	inP, outP := u.InPricePerM, u.OutPricePerM
	if inP <= 0 {
		inP = defInPerM
	}
	if outP <= 0 {
		outP = defOutPerM
	}
	cacheReadP, cacheCreateP := u.CacheReadPricePerM, u.CacheCreatePricePerM
	if cacheReadP <= 0 {
		cacheReadP = inP
	}
	if cacheCreateP <= 0 {
		cacheCreateP = inP
	}
	fresh := u.Prompt - u.CacheRead - u.CacheCreate
	if fresh < 0 {
		fresh = 0
	}
	return (float64(fresh)*inP +
		float64(u.CacheRead)*cacheReadP +
		float64(u.CacheCreate)*cacheCreateP +
		float64(u.Output)*outP) / 1_000_000
}

type ConversationTurn struct {
	UserText      string    `json:"user_text"`
	AssistantText string    `json:"assistant_text"`
	At            time.Time `json:"at"`
	// DurationMs is the wall-clock time (milliseconds) the turn took to produce
	// its reply. Persisting it lets the web UI show the reply time next to the
	// copy button after a reload. Omitted (0) for legacy turns.
	DurationMs int64 `json:"duration_ms,omitempty"`
	// Usage is the per-agent token breakdown for this turn (agent name →
	// counts), captured from the same data that drives the live `turn_usage`
	// SSE events. Persisting it lets the web UI's per-agent cost breakdown
	// survive a server restart / page reload. Omitted (nil) for legacy turns
	// and turns where no usage was captured.
	Usage map[string]TokenUsage `json:"usage,omitempty"`
	// Tools are the turn's tool calls, in order, so the web UI can re-render
	// its tool-run summary lines between the same paragraphs after a reload.
	// Omitted for legacy turns and turns that called no tool.
	Tools []ToolCallRecord `json:"tools,omitempty"`
}

// ToolCallRecord is one persisted tool call of a turn. Offset is the length,
// in UTF-16 code units (what a JS String slices by), of the reply text that
// was visible before the call — calls sharing an offset form one tool run.
// Args/Result are JSON (capped by the recorder); Children are a delegated
// sub-agent's own calls.
type ToolCallRecord struct {
	CallID     string           `json:"call_id,omitempty"`
	Name       string           `json:"name"`
	Agent      string           `json:"agent,omitempty"`
	Args       json.RawMessage  `json:"args,omitempty"`
	Result     json.RawMessage  `json:"result,omitempty"`
	Error      string           `json:"error,omitempty"`
	DurationMs int64            `json:"duration_ms,omitempty"`
	Offset     int              `json:"offset"`
	Children   []ToolCallRecord `json:"children,omitempty"`
	// Media are the images/audio the call returned (an MCP tool's "media"
	// refs), kept apart from Result so the result cap never drops them.
	Media []toolmedia.MediaRef `json:"media,omitempty"`
	// UI is the MCP Apps view reference the call returned (the result's "ui"
	// value: server, resource_uri, tool, call_id, file), kept apart from
	// Result for the same reason, so the view re-renders after a reload.
	UI json.RawMessage `json:"ui,omitempty"`
}

// ConversationFile is the on-disk format for a session's history.
// Legacy files used a plain JSON array; those are read transparently.
type ConversationFile struct {
	Title string `json:"title,omitempty"`
	// UserID is the login this session is attributed to (sessions.UserID()).
	// Stamped by SaveConversationFile when empty, so every write path (turns,
	// forks, imports) records the owner. Absent in files written before
	// multi-user support; LoadPersistedSessions attributes those to the
	// process's configured user (one container, one user). Never overwritten
	// once set — a file that names another login keeps it.
	UserID   string `json:"user_id,omitempty"`
	Squad    string `json:"squad,omitempty"`
	Archived bool   `json:"archived,omitempty"`
	// ArchivedWithCollection marks a session archived as part of archiving its
	// whole collection (as opposed to individually).
	ArchivedWithCollection bool `json:"archived_with_collection,omitempty"`
	// Hidden marks a utility session kept out of the sidebar list (see
	// SessionMeta.Hidden). Persisted so the flag survives a server restart.
	Hidden bool `json:"hidden,omitempty"`
	// Pinned marks a session pinned in the sidebar (see SessionMeta.Pinned).
	// Not inherited by forks, not exported.
	Pinned bool `json:"pinned,omitempty"`
	// PermissionMode is the session's permission-mode override ("plan",
	// "auto", ...); empty means the configured default. Inherited by forks,
	// dropped on import.
	PermissionMode string `json:"permission_mode,omitempty"`
	// Goal is the session's active /goal completion condition, persisted so an
	// in-progress goal is restored on a server restart (resume semantics: the
	// condition carries over, the timer/turn count reset). Empty when no goal is
	// active or it was achieved/cleared.
	Goal string `json:"goal,omitempty"`
	// Cwd is the session's working directory (the dir its agent tools, "!cd"
	// shell-escape, and Folders panel operate in). Persisted so the session —
	// and any fork of it — resumes in the same environment after a server
	// restart instead of falling back to the process root. Empty means "never
	// navigated" (resolves to the process root).
	Cwd string `json:"cwd,omitempty"`
	// Collection is the thematic folder ("Collection") the session is filed
	// under. Empty means the virtual "General" collection. Persisted so the
	// filing survives a server restart (see SessionMeta.Collection).
	Collection string `json:"collection,omitempty"`
	// ParentID is the session this one was forked from (empty for an original
	// conversation). The web UI nests a fork under its parent in the sidebar.
	ParentID string `json:"parent_id,omitempty"`
	// PendingQuestions are durable AskUserQuestion prompts still waiting for an
	// answer (see pending_questions.go). Never exported, forked or imported.
	PendingQuestions []PendingQuestion `json:"pending_questions,omitempty"`
	// Skills are the skills / soft-skills loaded during the session (see
	// loaded_skills.go), shown in the web UI's composer skills area.
	Skills []LoadedSkill `json:"skills,omitempty"`
	// Produced are the files agents created in this session (Résultats card).
	Produced []ProducedFile     `json:"produced,omitempty"`
	Turns    []ConversationTurn `json:"turns"`
}

// ConversationPath returns the on-disk path for a session's conversation file:
// the active path if it exists, else the archive path if it exists, else the
// active path (where a new file would be created).
func ConversationPath(sessionID string) string {
	name := fmt.Sprintf("conversation_%s.json", sessionID)
	active := filepath.Join(logsDir(), name)
	if _, err := os.Stat(active); err == nil {
		return active
	}
	arch := filepath.Join(paths.ArchiveLogsDir(), name)
	if _, err := os.Stat(arch); err == nil {
		return arch
	}
	return active
}

// LoadConversationFile reads a session's conversation file, transparently
// migrating legacy plain-array files into the current envelope shape.
// A missing file is not an error and returns an empty ConversationFile.
func LoadConversationFile(sessionID string) (*ConversationFile, error) {
	data, err := os.ReadFile(ConversationPath(sessionID))
	if err != nil {
		if os.IsNotExist(err) {
			return &ConversationFile{}, nil
		}
		return nil, err
	}
	// An empty (0-byte) file is a fresh/never-written session, not corruption —
	// treat it as empty rather than letting json.Unmarshal fail on it.
	if len(data) == 0 {
		return &ConversationFile{}, nil
	}
	// Transparently migrate legacy plain-array format.
	if len(data) > 0 && data[0] == '[' {
		var turns []ConversationTurn
		if err := json.Unmarshal(data, &turns); err != nil {
			return nil, err
		}
		return &ConversationFile{Turns: turns}, nil
	}
	var f ConversationFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, err
	}
	return &f, nil
}

// SaveConversationFile writes f to disk under the session's conversation path.
// The write is atomic: it lands in a temp file in the same directory which is
// fsync'd and then renamed over the target. os.Rename is atomic on POSIX, so a
// concurrent reader — or a server killed mid-write (e.g. a restart) — never
// observes a truncated/partial conversation file. That partial-file state is
// what used to make the next load fail and silently reset the whole history to
// a single turn.
func SaveConversationFile(sessionID string, f *ConversationFile) error {
	if f.UserID == "" {
		f.UserID = UserID()
	}
	target := ConversationPath(sessionID)
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "conversation_*.json.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = tmp.Close(); _ = os.Remove(tmpName) }
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Chmod(tmpName, 0644); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, target); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

// loadForWrite loads a session's conversation file for a read-modify-write
// mutation. Unlike LoadConversationFile it never lets a bad file destroy data:
//
//   - a missing or empty file yields a fresh ConversationFile (normal new session);
//   - an unreadable file (genuine I/O error) returns the error so the caller
//     aborts the write and the existing bytes are left untouched;
//   - a syntactically corrupt file (only reachable for files written by an old
//     non-atomic build, since writes are now atomic) is quarantined to
//     conversation_<id>.json.corrupt-<ts> so its bytes are preserved for manual
//     recovery, and a fresh file is started — the session keeps working instead
//     of every future write re-failing on the same bad file.
//
// This replaces the previous "any load error → start from an empty file"
// behaviour, which silently discarded the entire history on a single transient
// or partial read.
func loadForWrite(sessionID string) (*ConversationFile, error) {
	path := ConversationPath(sessionID)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &ConversationFile{}, nil
		}
		return nil, err
	}
	if len(data) == 0 {
		return &ConversationFile{}, nil
	}
	var jerr error
	if data[0] == '[' {
		var turns []ConversationTurn
		if jerr = json.Unmarshal(data, &turns); jerr == nil {
			return &ConversationFile{Turns: turns}, nil
		}
	} else {
		var f ConversationFile
		if jerr = json.Unmarshal(data, &f); jerr == nil {
			return &f, nil
		}
	}
	// Corrupt JSON. Preserve the original bytes before starting fresh so a
	// single bad file neither destroys the history nor permanently bricks the
	// session.
	quarantine := fmt.Sprintf("%s.corrupt-%d", path, time.Now().UnixNano())
	if rerr := os.Rename(path, quarantine); rerr != nil {
		return nil, fmt.Errorf("conversation %s is corrupt (%v) and could not be quarantined: %w", sessionID, jerr, rerr)
	}
	log.Printf("history: conversation %s was corrupt (%v); preserved original at %s and started fresh", sessionID, jerr, quarantine)
	return &ConversationFile{}, nil
}

// mutateConversation serialises a load-modify-save against a session's
// conversation file under its per-session lock, writing the result atomically.
// On a load error it returns without writing, so a transient failure never
// clobbers existing turns.
func mutateConversation(sessionID string, fn func(*ConversationFile)) error {
	mu := convLock(sessionID)
	mu.Lock()
	defer mu.Unlock()

	f, err := loadForWrite(sessionID)
	if err != nil {
		return err
	}
	fn(f)
	return SaveConversationFile(sessionID, f)
}

// LoadConversationTurns returns just the turn list for a session.
func LoadConversationTurns(sessionID string) ([]ConversationTurn, error) {
	f, err := LoadConversationFile(sessionID)
	if err != nil {
		return nil, err
	}
	return f.Turns, nil
}

// AppendConversationTurn appends one user→assistant exchange.
func AppendConversationTurn(sessionID, userText, assistantText string) error {
	return AppendConversationTurnWithUsage(sessionID, userText, assistantText, nil)
}

// AppendConversationTurnWithUsage is AppendConversationTurn plus the per-agent
// token usage captured during the turn (agent name → counts). A nil/empty map
// behaves exactly like AppendConversationTurn.
func AppendConversationTurnWithUsage(sessionID, userText, assistantText string, usage map[string]TokenUsage) error {
	return AppendConversationTurnFull(sessionID, userText, assistantText, usage, 0)
}

// AppendConversationTurnFull is AppendConversationTurnWithUsage plus the
// wall-clock time (milliseconds) the turn took to produce its reply. A zero
// duration is omitted on disk; a nil/empty usage map behaves like
// AppendConversationTurn.
func AppendConversationTurnFull(sessionID, userText, assistantText string, usage map[string]TokenUsage, durationMs int64) error {
	return AppendConversationTurnRecord(sessionID, userText, assistantText, usage, durationMs, nil)
}

// AppendConversationTurnRecord is AppendConversationTurnFull plus the turn's
// tool calls (nil/empty ⇒ the field is omitted on disk).
func AppendConversationTurnRecord(sessionID, userText, assistantText string, usage map[string]TokenUsage, durationMs int64, tools []ToolCallRecord) error {
	if len(tools) == 0 {
		tools = nil
	}
	if len(usage) == 0 {
		usage = nil // keep the on-disk field omitted when there's nothing to store
	}
	return mutateConversation(sessionID, func(f *ConversationFile) {
		f.Turns = append(f.Turns, ConversationTurn{
			UserText:      userText,
			AssistantText: assistantText,
			At:            time.Now(),
			DurationMs:    durationMs,
			Usage:         usage,
			Tools:         tools,
		})
	})
}

// TruncateConversationTurns rewinds a session's history to its first `keep`
// turns, dropping everything after. `keep` is clamped to [0, len(turns)], so a
// keep ≥ len is a no-op and a negative keep empties the history. Returns the
// kept turns. The write is atomic (see SaveConversationFile).
func TruncateConversationTurns(sessionID string, keep int) ([]ConversationTurn, error) {
	var kept []ConversationTurn
	err := mutateConversation(sessionID, func(f *ConversationFile) {
		if keep < 0 {
			keep = 0
		}
		if keep > len(f.Turns) {
			keep = len(f.Turns)
		}
		f.Turns = f.Turns[:keep]
		f.Skills = skillsBefore(f.Skills, keep)
		f.Produced = producedBefore(f.Produced, keep)
		// Copy out so the caller never aliases the slice we just wrote.
		kept = append([]ConversationTurn(nil), f.Turns...)
	})
	if err != nil {
		return nil, err
	}
	return kept, nil
}

// ForkConversation writes a new conversation file for dstID seeded with the
// first `keep` turns of srcID's history (a branch point). The fork inherits the
// source's squad so it runs on the same agents; title is set on the new file.
// `keep` is clamped to [0, len(src.Turns)]. Returns the kept turns copied into
// the fork. The destination is written atomically; the source is left untouched.
func ForkConversation(srcID, dstID, title string, keep int) ([]ConversationTurn, error) {
	src, err := LoadConversationFile(srcID)
	if err != nil {
		return nil, err
	}
	if keep < 0 {
		keep = 0
	}
	if keep > len(src.Turns) {
		keep = len(src.Turns)
	}
	kept := append([]ConversationTurn(nil), src.Turns[:keep]...)
	dst := &ConversationFile{
		Title:          title,
		Squad:          src.Squad,
		Collection:     src.Collection, // fork stays in the source's collection
		PermissionMode: src.PermissionMode,
		ParentID:       srcID,
		Skills:         skillsBefore(src.Skills, keep),
		Produced:       producedBefore(src.Produced, keep),
		Turns:          kept,
	}
	if err := SaveConversationFile(dstID, dst); err != nil {
		return nil, err
	}
	return kept, nil
}

// SetConversationArchived persists the Archived flag to disk without touching
// the conversation turns. Called when a session is archived or unarchived.
func SetConversationArchived(sessionID string, v bool) error {
	return mutateConversation(sessionID, func(f *ConversationFile) { f.Archived = v })
}

// SetConversationPinned persists the Pinned flag to disk without touching the
// turns.
func SetConversationPinned(sessionID string, v bool) error {
	return mutateConversation(sessionID, func(f *ConversationFile) { f.Pinned = v })
}

// SetConversationPermissionMode persists (or clears, when mode is empty) the
// session's permission-mode override without touching turns.
func SetConversationPermissionMode(sessionID, mode string) error {
	return mutateConversation(sessionID, func(f *ConversationFile) { f.PermissionMode = mode })
}

// SetConversationHidden persists the Hidden flag to disk without touching the
// conversation turns. Called when a hidden utility session is created.
func SetConversationHidden(sessionID string, v bool) error {
	return mutateConversation(sessionID, func(f *ConversationFile) { f.Hidden = v })
}

// SetConversationSquad persists the squad name to disk without touching the
// conversation turns. Called when a new session is first created so the
// choice survives a server restart.
func SetConversationSquad(sessionID, squad string) error {
	return mutateConversation(sessionID, func(f *ConversationFile) { f.Squad = squad })
}

// SetConversationOwner force-sets the session's owning login. Unlike the
// stamp in SaveConversationFile (only when empty), this overwrites — the
// shared server calls it right after creating a session for a request user.
func SetConversationOwner(sessionID, owner string) error {
	return mutateConversation(sessionID, func(f *ConversationFile) { f.UserID = owner })
}

// SetConversationTitle persists the session title without touching turns.
func SetConversationTitle(sessionID, title string) error {
	return mutateConversation(sessionID, func(f *ConversationFile) { f.Title = title })
}

// SetConversationCollection persists the session's collection (thematic folder)
// without touching turns. An empty value files the session under General.
func SetConversationCollection(sessionID, collection string) error {
	return mutateConversation(sessionID, func(f *ConversationFile) { f.Collection = collection })
}

// SetConversationGoal persists (or clears, when condition is empty) the active
// /goal completion condition without touching turns. The persisted value lets a
// server restart restore an in-progress goal.
func SetConversationGoal(sessionID, condition string) error {
	return mutateConversation(sessionID, func(f *ConversationFile) { f.Goal = condition })
}

// SetConversationCwd persists the session's working directory without touching
// turns. The durable value lets a server restart restore the session (and any
// fork of it) in the same environment. A no-op when the value is unchanged is
// the caller's responsibility (see bashCwdStore.set).
func SetConversationCwd(sessionID, dir string) error {
	return mutateConversation(sessionID, func(f *ConversationFile) { f.Cwd = dir })
}

// DeleteConversationFile removes the on-disk file for a session.
// A missing file is not an error. Takes the session's conversation lock (the
// same one mutateConversation/mutateExisting use) around the removal, so a
// concurrent pending-question mutation can never race between its own
// existence check and this delete — see mutateExisting in
// pending_questions.go, which is what this closes the race with.
func DeleteConversationFile(sessionID string) {
	mu := convLock(sessionID)
	mu.Lock()
	defer mu.Unlock()
	name := fmt.Sprintf("conversation_%s.json", sessionID)
	for _, dir := range []string{logsDir(), paths.ArchiveLogsDir()} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !os.IsNotExist(err) {
			log.Printf("history: failed to delete conversation %s: %v", sessionID, err)
		}
	}
}

// DeleteSessionLogs removes all per-session log files produced by the agent
// runtime: tasks, todo, memory, statelog, and mailbox JSONL files. The
// conversation file is deleted separately by DeleteConversationFile via
// Registry.Delete.
func DeleteSessionLogs(userID, sessionID string) {
	suffix := agent.SessionSuffix(userID, sessionID)
	for _, name := range []string{
		fmt.Sprintf("agent_tasks_%s.json", suffix),
		fmt.Sprintf("agent_todo_%s.json", suffix),
		fmt.Sprintf("agent_memory_%s.md", suffix),
		fmt.Sprintf("agent_statelog_%s.json", suffix),
	} {
		_ = os.Remove(filepath.Join(logsDir(), name))
	}
	// Delete per-session mailbox files: $OMNIS_HOME/mailboxes/<suffix>:*.jsonl
	matches, _ := filepath.Glob(filepath.Join(paths.MailboxesDir(), suffix+":*.jsonl"))
	for _, f := range matches {
		_ = os.Remove(f)
	}
}

// LoadPersistedSessions scans logs/ for conversation_*.json files and returns
// a SessionMeta for each, so the sidebar populates after a process restart.
func LoadPersistedSessions() []*SessionMeta {
	var out []*SessionMeta
	seen := map[string]bool{}
	for _, dir := range []string{logsDir(), paths.ArchiveLogsDir()} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			name := e.Name()
			if !strings.HasPrefix(name, "conversation_") || !strings.HasSuffix(name, ".json") {
				continue
			}
			id := strings.TrimSuffix(strings.TrimPrefix(name, "conversation_"), ".json")
			if seen[id] {
				continue
			}
			seen[id] = true
			if m := persistedMeta(id); m != nil {
				out = append(out, m)
			}
		}
	}
	return out
}

func persistedMeta(id string) *SessionMeta {
	f, err := LoadConversationFile(id)
	if err != nil || f == nil || (len(f.Turns) == 0 && len(f.PendingQuestions) == 0) {
		return nil
	}
	created, lastUsed := sessionTimes(f)
	uid := f.UserID
	if uid == "" {
		uid = UserID()
	}
	return &SessionMeta{
		ID:                     id,
		Title:                  f.Title,
		Squad:                  f.Squad,
		Archived:               f.Archived,
		ArchivedWithCollection: f.ArchivedWithCollection,
		Hidden:                 f.Hidden,
		Pinned:                 f.Pinned,
		PermissionMode:         f.PermissionMode,
		Goal:                   f.Goal,
		Cwd:                    f.Cwd,
		Collection:             f.Collection,
		ParentID:               f.ParentID,
		PendingQuestions:       f.PendingQuestions,
		UserID:                 uid,
		CreatedAt:              created,
		LastUsedAt:             lastUsed,
		Turns:                  len(f.Turns),
	}
}

// sessionTimes derives a session's created/last-used times from its turns, or
// from its oldest pending question when the first turn was interrupted.
func sessionTimes(f *ConversationFile) (created, lastUsed time.Time) {
	if len(f.Turns) > 0 {
		return f.Turns[0].At, f.Turns[len(f.Turns)-1].At
	}
	for _, p := range f.PendingQuestions {
		if created.IsZero() || p.AskedAt.Before(created) {
			created = p.AskedAt
		}
	}
	return created, created
}
