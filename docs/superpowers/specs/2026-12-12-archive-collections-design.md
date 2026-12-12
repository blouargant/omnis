# Archiving collections, and finding what is archived

Date: 2026-12-12. Status: draft, awaiting approval.

Decisions in conversation: separate archive store, files moved (B); single
session restore offers to restore its archived collection (A); restore offers
only sessions archived with the collection; busy sessions refuse the archive.

## Intent

A collection is a workstream: its sessions, its instructions, its memory, its
colour, icon and default squad/folder. When a workstream is finished (or set
aside), the user wants to put the **whole collection** away — not just its
sessions — and later bring it back exactly as it was. Archived things must be
easy to find again: for any archived session, the user must see which collection
it belonged to and whether that collection is still active, archived, or
deleted, and filter archived sessions by collection.

The user also wants archived material **physically separated** on disk:
`collections.json` and `logs/` hold only what is active; archived sessions and
collections live elsewhere.

## Goals

1. Archive a collection from the GUI: the collection and all its sessions go to
   the archive; its context (instructions, memory, colour, icon, default squad,
   default folder) is kept untouched.
2. Restore an archived collection: it comes back with all its context; the user
   picks how many of its sessions to restore — the **N most recent** (0 to all);
   the rest stay archived, still attached to it.
3. An archived session always shows its origin collection and that collection's
   status: **active**, **archived**, or **deleted**.
4. Filter archived sessions by collection, including archived and deleted ones.
5. Restoring one session whose collection is **archived** offers to restore the
   collection too; refusing restores the session into General ("Divers").
   If the collection was **deleted**, the session goes to General and the UI says so.
6. On disk, `collections.json` lists active collections only, and active
   conversation files stay in `logs/`; archived ones are moved out.

## Non-goals

- No stable collection id. Identity stays the name (see "Known limit").
- No change to how a single session is archived from its own menu, except that
  its file now moves (see Storage).
- No archive for General (it cannot be archived, like it cannot be deleted).
- CLI/TUI get no new commands.

## Anti-goals (failure even if it "works")

- An archived collection's memory or instructions lost, or silently merged
  into another collection.
- A session silently changing collection on restore without the user being told.
- A crash mid-move leaving a session or collection that no surface can see.
- An archived collection reappearing in the tree, the draft picker, the router
  context, or the memory tools.

## Approaches considered

Where the "archived" state lives:

1. **A second list in `collections.json`** — names move between lists, profiles
   stay keyed by name. Simple, but the user wants `collections.json` to hold
   only active collections.
2. **An `archived` flag on the collection profile** — every reader of the list
   must filter it; one miss and an archived collection resurfaces. Rejected.
3. **A separate archive store** — **chosen by the user.** Active state and
   archived state live in different files and directories.

For sessions, two readings of "move to the archive":

- A. Keep conversation files in place, keep an index in the archive file.
- B. **Move the conversation files themselves** — **chosen by the user**, and
  the collection's directory too.

## Decided design

### Storage

Under each owner root (`$OMNIS_HOME`, or `$OMNIS_HOME/users/<login>/` in cookie
mode — the same root `collections.json` already uses):

```
<root>/archive/
├── archive.json                    # archived collections + archived-session index
└── collections/<name>/             # moved from <root>/collections/<name>/
    ├── instructions.md
    └── memory/*.md
```

Archived conversation files move from `$OMNIS_HOME/logs/conversation_<id>.json`
to `$OMNIS_HOME/logs/archive/conversation_<id>.json` (conversations are not
per-owner today; they stay shared, like `logs/`).

`archive.json`:

```json
{
  "collections": [
    {"name": "Projet X", "archived_at": "2026-12-12T10:00:00Z",
     "color": "blue", "icon": "rocket",
     "profile": {"squad": "coding", "cwd": "/home/u/projX"}}
  ],
  "sessions": [
    {"id": "teaching-kite", "title": "…", "collection": "Projet X",
     "archived_at": "…", "last_used": "…"}
  ]
}
```

- **Archiving a collection** removes its name, colour, icon and profile from
  `collections.json`, writes them to `archive.json`, moves its directory, then
  archives every active session of it (pinned ones included), marking each
  `archived_with_collection` (in the conversation file and the index).
  Sessions the user had already archived one by one keep no marker.
- **Busy sessions block the archive.** If any active session of the
  collection has a turn in flight, an unanswered durable question, or a
  running background task, the archive is refused (409) and nothing moves;
  the error lists those sessions so the user can stop them or wait, then retry.
  (A session merely open in a tab is not busy: it becomes read-only.)
- **The conversation file's location is authoritative** for whether a session is
  archived; the `archived` flag inside it is kept in step. `archive.json`'s
  session index is a derived cache: at boot it is rebuilt from
  `logs/archive/` when missing or inconsistent.
- **Crash safety:** each step is a rename or an atomic write, and boot repairs a
  half-done operation (a name present in both files is treated as archived and
  the move is finished; a directory in the wrong place is moved; a conversation
  file whose flag disagrees with its location is fixed). A collection directory
  found in `archive/collections/` or `collections/` whose name is in neither
  file gets a rebuilt archived entry (instructions and memory kept; colour,
  icon and profile lost) and a log line *(builder's call, approved)*. Nothing
  is deleted during repair; write orders are chosen so this last case is rare.
- `sessions.ConversationPath(id)` becomes location-aware (active, else archive),
  and every reader that walks `logs/` for `conversation_*.json` also walks
  `logs/archive/`: boot loading, session search corpus + scan, reindex, reseed.
  The GC never deletes a file in `logs/archive/` whose session is registered.

Archived sessions stay in the in-memory registry (as today), so search, export,
read-only viewing and counts keep working.

### Rules

- A collection name that is archived cannot be created again: "an archived
  collection has that name — restore it". An archived collection cannot be
  renamed.
- Deleting an **active** collection: its active sessions fall back to General
  (as today); its archived sessions **keep the collection name** (today they are
  cleared), so they can show "deleted".
- Deleting an **archived** collection (from the Archive dialog, with a confirm):
  removes its entry and its directory (memory and instructions included); its
  sessions stay archived with the name, shown as "deleted".
- A session's collection status is computed: name in `collections.json` →
  active; in `archive.json` → archived; neither (and not General) → deleted.

### Restore

- **Collection:** a dialog asks how many of its sessions to restore, as a number
  from 0 to the count of its sessions marked `archived_with_collection`,
  defaulting to 10 (or all if fewer), most recent first by `last_used`. Only
  those marked sessions are offered; sessions archived individually before
  stay archived. Restored sessions lose the marker. The collection's entry, colour, icon, profile and
  directory return to the active side; the chosen sessions are unarchived; the
  rest stay archived, attached to it.
- **Single session, collection archived:** confirm "Restore the collection
  «X» too?" — yes restores the collection (with 0 extra sessions) then the
  session; no restores the session into General.
- **Single session, collection deleted:** restored into General, with a toast
  saying its collection no longer exists.

### GUI

The account menu's "Archived sessions" becomes **"Archive"**, a dialog with two
tabs:

- **Conversations** — as today (search, Restore / Export / Delete per row), plus
  a **collection filter** (all; each active, archived and deleted collection
  that has archived sessions; General) and, on each row, the origin collection
  with its glyph and a status badge (archived / deleted).
- **Collections** — the archived collections: glyph, name, archived date, number
  of archived sessions; actions Restore (opens the N dialog), Show
  conversations (switches tab with the filter set), Delete.

A collection's ⋯ menu (tree and Manage collections) gains **Archive…** with a
confirm naming how many sessions will be archived.

### Server routes (shape left to the builder)

Archive / restore / delete-archived for a collection; the archived-session list
gains a `collection` filter and per-row `collection_status`; `GET` of archived
collections. Events: reuse `collections_changed` and the existing
session-archive events so other browsers stay in sync.

## Constraints

- Owner-scoped in cookie mode, like every collection route.
- i18n: every new string in en/fr/es/de.
- The memory plugin, the collection-context plugin and the draft picker must
  never see an archived collection (they read `collections.json`, which no
  longer lists it).
- User docs (`web/docs`), `FEATURES.md` and `CLAUDE.md` updated.

## Known limit

Identity is the name. If "Projet X" is deleted and a new "Projet X" created,
the old one's archived sessions show the new one as their (active) collection.
Accepted.

## Left to the builder

- Exact route paths and payloads.
- Whether standing event subscriptions or schedules that target an archived
  collection are paused or file new sessions into General (pick one, document it).
- Whether a session's `logs/uploads/<id>/` directory moves too (default: it
  stays; only the conversation file moves).
