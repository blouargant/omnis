# Archive Collections Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Archive a whole collection (context kept), restore it with its N most recent sessions, and find/filter/restore archived sessions by origin collection and its status.

**Architecture:** Archived state is physically separate. Conversation files move between `logs/` and `logs/archive/` under the session's conversation lock; `sessions.ConversationPath` resolves whichever exists. Archived collections move out of `collections.json` into `<root>/archive/archive.json`, their directory from `<root>/collections/<name>/` to `<root>/archive/collections/<name>/` (so `collectionctx.In(root+"/archive")` / `collmem.In(root+"/archive")` read them unchanged). A boot repair finishes any half-done move. New server routes drive it; the web Archive dialog gets two tabs.

**Tech Stack:** Go (gin), vanilla JS web UI, node tests (`make web-test`).

**Spec:** `docs/superpowers/specs/2026-12-12-archive-collections-design.md`

## Global Constraints

- Owner root = `userRoot(login)` (`$OMNIS_HOME`, or `$OMNIS_HOME/users/<login>/` in cookie mode); conversations stay in the shared `paths.LogsDir()`.
- `collections.json` lists active collections only; an archived name may not be created or renamed to (case-insensitive).
- Boot repair never deletes anything.
- Busy = turn in flight (`RunGuard.busy`), pending ask-user question (`AskUserRegistry.Pending(id)` non-empty), or a background task with status `"running"`. Any busy session ⇒ collection archive refused with 409, nothing moved.
- Restore offers only sessions with `archived_with_collection`; default N = min(10, count), clamped to [0, count].
- Every new UI string in en/fr/es/de; run `make i18n`; bump `?v=` of changed scripts in `web/index.html`.
- General cannot be archived.
- **Deviation from spec, flagged to the user:** the `sessions` index in `archive.json` is dropped — archived sessions stay in the in-memory registry with their collection and marker, so the index would have no reader. `archive.json` holds archived collections only.

## Review Focus

1. A turn finishing after its session was archived on its own (the single-session archive route is not busy-checked): its write must land in `logs/archive/`, never recreate `logs/conversation_<id>.json` → test in Task 1.
2. Collection names differing only in case (`projet x` vs `Projet X`): status, filter, refusal to recreate all case-insensitive → tests in Tasks 2 and 4.
3. `sessions` in restore body negative, absent, or above the marked count → clamped → test in Task 4.
4. Cookie mode: user A cannot list, restore or delete user B's archived collections, and archiving touches only A's sessions → test in Task 4.
5. Crash between archive steps (name in both files; directory with no entry) → repair test in Task 2.

---

### Task 1: Conversation files move to `logs/archive/`

**Files:**
- Modify: `internal/paths/paths.go` (add `ArchiveLogsDir`)
- Create: `internal/sessions/archive_conv.go`
- Modify: `internal/sessions/history.go` (`ConversationPath`, `SaveConversationFile`, `LoadPersistedSessions`, `ConversationFile`)
- Modify: `internal/sessions/sessions.go` (`SessionMeta`, `Registry.SetArchived`, new `Registry.ArchiveWithCollection`)
- Modify: `internal/sessindex/corpus.go` (`convPath`, `listSessionIDs`)
- Test: `internal/sessions/archive_conv_test.go`, `internal/sessindex/corpus_archive_test.go`

**Interfaces:**
- Produces:
  - `paths.ArchiveLogsDir() string` = `LogsDir()/archive`
  - `sessions.ConversationPath(id string) string` — active path if it exists, else archive path if it exists, else active path.
  - `sessions.ArchiveConversation(id string, withCollection bool) error` — under `convLock(id)`: set `Archived=true`, `ArchivedWithCollection=withCollection`, write, rename into `ArchiveLogsDir()`. Idempotent.
  - `sessions.UnarchiveConversation(id string) error` — inverse; clears both flags.
  - `sessions.RepairConversationLocations() (fixed int)` — a file whose `archived` flag disagrees with its directory gets its flag fixed (location wins); a file present in both dirs keeps the newer mtime, the other renamed `.dup-<ts>` (not deleted).
  - `ConversationFile.ArchivedWithCollection bool` (`json:"archived_with_collection,omitempty"`), same field on `SessionMeta`, mapped by `LoadPersistedSessions` (which now scans both dirs).
  - `Registry.SetArchived(id string, v bool) bool` — now persists **synchronously** via `ArchiveConversation(id,false)` / `UnarchiveConversation(id)`; logs on error.
  - `Registry.ArchiveWithCollection(id string) bool` — same with marker true.

- [ ] **Step 1: Write failing tests** in `archive_conv_test.go` (temp `OMNIS_HOME`):
  - `TestArchiveConversationMovesFile`: save conv `a`, `ArchiveConversation("a", true)` ⇒ `logs/conversation_a.json` absent, `logs/archive/conversation_a.json` present, `ConversationPath("a")` = archive path, loaded `Archived && ArchivedWithCollection`.
  - `TestUnarchiveConversationMovesBack`: then `UnarchiveConversation` ⇒ back in `logs/`, both flags false.
  - `TestLateWriteAfterArchiveStaysArchived` (Review Focus 1): archive, then `AppendConversationTurn("a", …)` ⇒ only the archive file exists and has the new turn.
  - `TestLoadPersistedSessionsReadsArchive`: one active, one archived ⇒ both returned, archived one with `Archived=true`.
  - `TestRepairConversationLocations`: file in `logs/archive/` with `archived:false` ⇒ flag set true, `fixed==1`; file in both dirs ⇒ newer kept, older renamed `.dup-*`, none removed.
- [ ] **Step 2:** `go test ./internal/sessions -run 'Archive|LateWrite|LoadPersisted|RepairConversation'` — FAIL (undefined).
- [ ] **Step 3:** Implement the interfaces above. `SaveConversationFile` creates its temp file in `filepath.Dir(ConversationPath(id))` (rename stays same-directory). `listSessionIDs`/`convPath` in `sessindex` scan/resolve both dirs (use `paths.ArchiveLogsDir()`; `sessindex` must not import `sessions`).
- [ ] **Step 4:** Add `TestListSessionIDsIncludesArchive` in `internal/sessindex/corpus_archive_test.go`; run `go test ./internal/sessions ./internal/sessindex` — PASS.
- [ ] **Step 5:** `go test ./server/...` still PASS (archive route now moves files). Commit `feat(sessions): archived conversation files live in logs/archive`.

### Task 2: Archived collection store

**Files:**
- Create: `internal/sessions/archive_collections.go`
- Modify: `internal/sessions/collections.go` (`AddCollection`, `RenameCollection` refuse archived names)
- Test: `internal/sessions/archive_collections_test.go`

**Interfaces:**
- Produces:
  - `type ArchivedCollection struct { Name string; ArchivedAt time.Time; Color, Icon, Squad, Cwd string }` (JSON snake_case).
  - `var ErrArchivedName = errors.New("an archived collection has that name: restore it")`
  - `(c *Collections) ArchivePath() string` = `<root>/archive/archive.json`
  - `(c *Collections) ArchiveCollection(name string) (ArchivedCollection, error)` — order: write entry (with colour/icon/profile) to `archive.json`; rename dir `collections/<n>` → `archive/collections/<n>` (missing dir is fine); remove from `collections.json` (list, colour, icon, profile). Not-found ⇒ `os.ErrNotExist`; General ⇒ error.
  - `(c *Collections) RestoreCollection(name string) error` — order: rename dir back; add to `collections.json` with colour/icon/profile; remove archive entry. Errors if an active collection has that name.
  - `(c *Collections) DeleteArchivedCollection(name string) error` — remove entry, then `os.RemoveAll` the archived dir.
  - `(c *Collections) ListArchivedCollections() ([]ArchivedCollection, error)` (archived_at desc).
  - `(c *Collections) CollectionStatus(name string) string` — `"general"` for blank/General, `"active"`, `"archived"`, else `"deleted"`; case-insensitive.
  - `(c *Collections) RepairArchive() (fixed int, err error)` — name in both files ⇒ removed from `collections.json` (its colour/icon/profile copied into the entry if the entry lacks them), dir moved to the archive; archived entry whose dir sits under `collections/` ⇒ moved; dir under `archive/collections/` or `collections/` named in neither file ⇒ new archived entry (`ArchivedAt` = now), logged. Never deletes.
  - All take `collectionsMu`; writes atomic (reuse the existing temp+rename helper).
- [ ] **Step 1: Write failing tests**: `TestArchiveRestoreRoundTrip` (colour, icon, squad, cwd, `instructions.md` and a memory file survive archive → restore; `collections.json` lacks the name while archived); `TestArchivedNameCannotBeReused` (AddCollection("projet x") after archiving "Projet X" ⇒ `ErrArchivedName`; RenameCollection to it ⇒ same); `TestCollectionStatus` (active/archived/deleted/general, mixed case); `TestDeleteArchivedCollection`; `TestRepairArchive` (name in both ⇒ archived only, dir in archive; orphan dir ⇒ entry rebuilt, files intact).
- [ ] **Step 2:** `go test ./internal/sessions -run 'ArchiveRestore|ArchivedName|CollectionStatus|DeleteArchived|RepairArchive'` — FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Same command — PASS; `go test ./internal/...` PASS.
- [ ] **Step 5:** Commit `feat(sessions): archived collection store`.

### Task 3: Shared archive/unarchive helpers, delete keeps archived names, boot repair

**Files:**
- Create: `server/session_archive.go`
- Modify: `server/server.go` (archive/unarchive routes call the helpers), `server/scheduler.go` (`archiveScheduledSession` calls the helper), `server/collections.go` (`handleDeleteCollection`), `server/main.go` (repair at boot)
- Test: `server/session_archive_test.go`

**Interfaces:**
- Consumes: Task 1, Task 2.
- Produces:
  - `archiveSessionCore(d serverDeps, id string, withCollection bool) bool` — the current archive route body (loops, event subs, push stop, release, forget state, notify, index), persisting via `Registry.SetArchived` or `Registry.ArchiveWithCollection`.
  - `unarchiveSessionCore(d serverDeps, id string) bool` — current unarchive body.
  - `sessionBusyReason(d serverDeps, id string) string` — `""`, `"turn"`, `"question"` or `"task"`.
  - The collection resolver in `server/main.go` (`agent.SetCollectionResolver`) returns `""` (General) when the session's collection is not `"active"` for its owner (`CollectionsIn(userRoot(owner)).CollectionStatus`). Without it, a session still carrying an archived name (e.g. a scheduled run filed into it) would make `memory_save` recreate `collections/<name>/memory/` beside the archived copy. This is the spec's "left to the builder" call for schedules/subscriptions: they file into General until the collection is restored.
  - `repairArchives()` in `main.go` before `NewRegistry`: `sessions.RepairConversationLocations()`, then `RepairArchive()` on the shared root and on every `$OMNIS_HOME/users/*` root when cookie mode is on; logs counts.
- [ ] **Step 1: Write failing tests**: `TestDeleteCollectionKeepsArchivedSessionsName` (active session → General, archived session keeps `Collection == "Projet X"`, persisted); `TestSessionBusyReason` (held run guard ⇒ `"turn"`; pending question ⇒ `"question"`; idle ⇒ `""`); `TestCollectionResolverIgnoresArchived` (session with collection "Projet X" archived ⇒ resolver returns `""`; active ⇒ the name).
- [ ] **Step 2:** `go test ./server -run 'DeleteCollectionKeeps|SessionBusyReason|CollectionResolverIgnores'` — FAIL.
- [ ] **Step 3:** Implement; in `handleDeleteCollection` skip `m.Archived` sessions.
- [ ] **Step 4:** `go test ./server/...` — PASS.
- [ ] **Step 5:** Commit `refactor(server): shared session archive helpers; archived sessions keep a deleted collection's name`.

### Task 4: Collection archive routes + archived-session listing

**Files:**
- Create: `server/collection_archive.go`
- Modify: `server/server.go` (register routes), `server/session_list.go` (archived filter + status), `server/collections.go` (create/rename map `ErrArchivedName` to 409)
- Test: `server/collection_archive_test.go` (drive the real router)

**Interfaces:**
- Consumes: Tasks 1–3.
- Produces (all owner-scoped via `collectionsFor(c)` / `Registry.ListFor(requestLogin(c))`; broadcast `collections_changed` owned):
  - `POST /api/collections/:name/archive` → 200 `{archived_sessions:n}`; 409 `{error, busy:[{id,title,reason}]}` (nothing moved); 400 General; 404 unknown. Archives the store, then every non-archived session whose normalized collection equals the name via `archiveSessionCore(…, true)`.
  - `GET /api/archive/collections` → `{collections:[{name, archived_at, color, icon, squad, cwd, restorable, archived_sessions}]}` — `restorable` = owner's sessions with the marker and that name; `archived_sessions` = all archived with that name.
  - `POST /api/archive/collections/:name/restore` `{sessions:N}` → `{restored:k}`; N clamped to [0, restorable] (absent ⇒ 0); unarchives the k most recent (`LastUsedAt` desc) marked sessions via `unarchiveSessionCore`.
  - `DELETE /api/archive/collections/:name` → 200; 404 unknown.
  - `GET /api/archive/session-collections` → `{collections:[{name, status, count}]}` — distinct origin collections of the owner's archived sessions (`"General"` for blank), status from `CollectionStatus`.
  - `POST /api/sessions/:id/unarchive` body optional `{collection_action: "restore"|"general"}`: collection `archived` and no action ⇒ 409 `{error, collection, collection_status:"archived"}`; `"restore"` ⇒ `RestoreCollection` then unarchive; `"general"` ⇒ collection set `""` then unarchive; collection `deleted` ⇒ set `""`, unarchive, response adds `moved_to_general:true`.
  - `GET /api/sessions?archived=true&collection=X`: matches the session's normalized raw collection (case-insensitive; `General` matches blank), not `effectiveCollection`; each row in an archived listing carries `collection_status` (wrap `SessionMeta` in a response struct; non-archived listings unchanged).
  - `POST /api/collections` and `PATCH …/:name` rename to an archived name ⇒ 409 with `ErrArchivedName`'s text.
- [ ] **Step 1: Write failing tests**: `TestArchiveCollectionRoute` (two sessions + one already archived without marker ⇒ 200 `archived_sessions:2`; tree list no longer has it; `/api/archive/collections` shows `restorable:2, archived_sessions:3`); `TestArchiveCollectionRefusedWhenBusy` (held run guard ⇒ 409 with `busy[0].reason=="turn"`, `collections.json` unchanged); `TestRestoreCollectionClamps` (`sessions:99` ⇒ restores 2, the pre-archived one stays archived; `sessions:-1` ⇒ 0); `TestRestoreCollectionMostRecentFirst` (`sessions:1` ⇒ the newer `LastUsedAt`); `TestUnarchiveSessionCollectionActions` (409 without action; `general` ⇒ collection blank; `restore` ⇒ collection active again; deleted ⇒ `moved_to_general`); `TestArchivedListingFilterAndStatus` (`collection=projet x` matches `Projet X`, rows carry `collection_status`); `TestCreateArchivedNameConflict`; `TestArchiveRoutesOwnerScoped` (cookie mode, user B gets 404 on A's archived collection and an empty list).
- [ ] **Step 2:** `go test ./server -run 'ArchiveCollection|RestoreCollection|UnarchiveSessionCollection|ArchivedListing|CreateArchivedName|ArchiveRoutesOwner'` — FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Same command — PASS; `go test ./...` PASS; `go vet ./server`.
- [ ] **Step 5:** Commit `feat(server): archive and restore collections`.

### Task 5: Web UI

**Files:**
- Create: `web/archive-model.js` (pure, IIFE exposing `window.ArchiveModel` and `module.exports` like `web/perm-mode.js`)
- Modify: `web/app.js` (Archive dialog, collection ⋯ menu, Manage collections, `unarchiveSession`), `web/index.html` (script tag + `?v=` bumps), `web/css/features/dialogs.css`, `web/i18n/{en,fr,es,de}.json`, `web/i18n/locales.js` (via `make i18n`)
- Test: `web/tests/archive_model.test.mjs`

**Interfaces:**
- Consumes: Task 4 routes.
- Produces (`ArchiveModel`):
  - `defaultRestoreCount(restorable: number) → number` = `Math.min(10, restorable)`, `0` for non-positive/NaN.
  - `clampRestore(n, restorable) → number` (integer in [0, restorable]).
  - `filterOptions(rows: [{name,status,count}], t) → [{value,label,status}]` — first `{value:"", label:t("archive.filter.all")}`, then General, then active, archived, deleted, each group by name.
  - `statusBadgeKey(status) → "archive.status.archived" | "archive.status.deleted" | null`.
- [ ] **Step 1: Write failing node test** `archive_model.test.mjs` covering the four functions (e.g. `defaultRestoreCount(3)===3`, `defaultRestoreCount(25)===10`, `clampRestore(-1,4)===0`, `clampRestore(9,4)===4`, `clampRestore(2.7,4)===2`, ordering of `filterOptions`).
- [ ] **Step 2:** `node --test web/tests/archive_model.test.mjs` — FAIL.
- [ ] **Step 3:** Implement `archive-model.js`; then in `app.js`:
  - Account-menu item label `archive.title` ("Archive"); `openArchivedDialog` gets tabs **Conversations** / **Collections** (`.archive-tabs`).
  - Conversations tab: a `<select>` from `GET /api/archive/session-collections` via `filterOptions`, added to `sessionsQuery(true, …)` as `collection=`; `buildArchivedRow` meta uses `s.collection` (raw, `collectionLabel`) plus a badge from `statusBadgeKey(s.collection_status)`.
  - `unarchiveSession(id)`: on 409 `collection_status:"archived"`, `uiConfirm` ("Restore the collection «X» too?", confirm = restore, cancel = General) and retry with `collection_action`; on `moved_to_general` toast `archive.movedToGeneral`.
  - Collections tab: rows from `GET /api/archive/collections` (glyph via `collectionGlyph`, name, date, `trN("archive.sessions", archived_sessions)`); **Restore** opens a prompt with a number input (`min 0`, `max restorable`, value `defaultRestoreCount`) then POSTs restore; **Show conversations** switches tab with the filter set; **Delete** `uiConfirm` danger then DELETE.
  - `openCollectionCtxMenu` (non-General) and Manage collections rows: **Archive…** → `uiConfirm` naming the active session count → POST; on 409 show a toast listing busy session titles (`archive.busy`).
  - After each archive/restore/delete: `loadSessions()`, refresh the open dialog.
  - i18n keys under `archive.*` (en/fr/es/de), `make i18n`.
- [ ] **Step 4:** `make web-test` — PASS (i18n key test included).
- [ ] **Step 5: Live check** with the preview workflow (`OMNIS_WEB_DIR=$(pwd)/web`, temp `OMNIS_HOME`, no token): create collection with 2 chats → Archive → gone from tree, Archive › Collections lists it → Restore 1 → collection back, 1 chat active, 1 still archived with badge-less origin; delete another collection holding an archived chat → that chat shows "deleted". Screenshot.
- [ ] **Step 6:** Commit `feat(web): archive dialog tabs, collection archive and restore`.

### Task 6: Docs

**Files:**
- Modify: `web/docs/03-sessions.md`, `internal/features/FEATURES.md` (bullet under the in-development section), `CLAUDE.md` ("Session collections" + "Session states": archive layout, routes, repair, `archived_with_collection`, the dropped session index; filesystem layout tree gains `archive/` and `logs/archive/`)
- [ ] **Step 1:** Edit; `go test ./internal/features` — PASS.
- [ ] **Step 2:** Commit `docs: archived collections`.
