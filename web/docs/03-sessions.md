# Sessions & Sidebar

Sessions are the unit of conversation isolation. Every mutable artifact the
agent produces is scoped by `(userID, buildTimestamp, sessionID)`.

## What lives in a session

- Transcript (`conversation_<id>.json` on disk).
- Task graph (`agent_tasks_*.json`).
- Todo list (`agent_todo_*.json`).
- Compressed memory (`agent_memory_*.md`).
- State log kept by context compression (`agent_statelog_*.json`).
- Mailbox namespace for inter-agent messages.
- Uploaded files under `logs/uploads/<session>/`.

Two concurrent sessions never share any of this. Deleting a session removes
the file group above (subject to garbage collection).

## Collections (thematic folders)

The web UI is a **two-column layout**: a sidebar, and the conversation panes.

The **sidebar** holds, top to bottom:

- **New Chat** (with its squad chooser), then **Search** and **Import a
  conversation**.
- Your **Collections** — each one a **foldable group** listing its own chats
  directly under it, like the project groups in Claude Desktop. Click a
  collection's header to fold or unfold it; Omnis remembers your choice in this
  browser. A long collection shows its 10 most recent chats, then **Show more**.
- Your **account button** at the very bottom, showing your name — its menu
  opens your **Archive**, **Settings** (`Ctrl+,`), **Preferences**,
  **Language** and **Documentation**.

The **Collections** entry under **Search** and **Import** opens a menu with
**New collection**, **Manage collections…** (a dialog listing every collection
with its chat count, where you edit its context, rename, recolour or delete it)
and **Sort by** (recent activity / date created / A–Z, applied inside every
collection). Hovering a
collection's header replaces its chat count with **+** (start a chat in that
collection) and **⋯** (its menu). **Search** turns into a field that shows the
matching chats of every collection under their group; press Escape to close
it.

A collection can have its own **icon** instead of the folder. In **New
collection** or **Change icon and color** (from a collection's **⋯** menu or the
**Manage collections** dialog), click the **Icon** button: a few icons the AI
picks from the collection's name, instructions and recent chats appear on top,
above the whole catalogue (Lucide, about 2,500 icons). Search the catalogue by
its English names; when a search finds little, press Enter to ask the AI, which
also understands other languages. The icon takes the collection's colour.
**Miscellaneous** (the collection for chats filed nowhere else) keeps its
double chat bubble.

To act on several chats at once, choose
**Select** in a collection's **⋯** menu: tick chats (or **Select all**), then
**Actions** → **Move to** a collection, **Archive** or **Delete**.

A session lives in **exactly one** collection. **Miscellaneous** (called General in the API and on disk) is the always-present
default: it holds any session you haven't filed elsewhere, and can't be renamed
or deleted.

- **Start a chat in a collection** with the **+** on its header. The sidebar's
  **New Chat** button (and a pane's **+** tab, and Files → **Open Chat here**)
  opens a draft instead, where you choose the **Collection** — and the squad —
  before sending; the draft starts on the collection you chose last time.
- **Create** a collection from the sidebar's **Collections** menu → **New collection**.
- **Move** a session by dragging its row onto a collection, or via the session's
  **⋯ → Move to** menu.
- **Rename / Delete** a collection from its **⋯** (or right-click) menu, or from
  **Collections → Manage collections…**.
  Deleting a collection moves its sessions back to **Miscellaneous** (nothing is lost).
- Opening a chat unfolds its collection and highlights its row, so the sidebar
  always shows where you are. Hover a row to see its turn count, last activity
  and squad.

Collections and each session's filing are persisted (`collections.json` +
`conversation_<id>.json`) and survive a server restart. Changes sync live across
open browsers.

### Pinned sessions

Right-click a chat (or open its **⋮** menu) and choose **Pin** to keep it at
hand: a **Pinned** section appears at the top of the sidebar, above the
collections, and lists every pinned chat. A pinned chat leaves its
collection's group (and its count) while it is pinned, but stays filed in that
collection — its context and memory still apply. **Unpin** from the same menu
puts it back in its group; the section disappears when nothing is pinned. You
can also drag a chat onto the Pinned section to pin it. Each pinned chat shows
its collection's icon, in the collection's colour, before its title. Click the section's
header to fold or unfold it; this browser remembers the choice. Searching shows pinned
chats under their collection like any other. An archived chat keeps its pin and
reappears in Pinned once restored. The pin is saved with the conversation and
syncs live across open browsers.

### Archive

**Archive** a chat from its **⋯** menu (or several at once with **Select** →
**Actions** → **Archive**): it leaves the sidebar and becomes read-only. Open the
**account menu → Archive** to find it. The **Conversations** tab lets you search,
filter by archived collection, read a chat (read-only), **Restore** it so you can
continue it, or export or delete it. If its collection was archived meanwhile, you
choose to restore the collection or file the chat under Miscellaneous.

You can also archive a whole collection (its **⋯** menu, or **Manage collections** →
**Archive…**). Its chats, instructions and memory are archived with it; the action is
refused while one of its chats is running, waiting for an answer or has a background
task. The **Collections** tab lists archived collections: **Restore** brings back the
number of most recent chats you choose, **Show conversations** lists them, **Delete**
removes the collection for good. A deleted collection's name stays on its archived chats.

### Collection context (instructions, memory, defaults)

A collection can carry **persistent context** that applies to every chat filed
under it — useful for a *thematic, cross-repo* workstream (a client, a research
topic) that a per-directory `AGENT.md` can't cover. Open a collection's
**⋯** (or right-click) menu → **Edit**. The dialog edits the whole collection:
its **name**, **colour** and **icon**, then:

- **Instructions** — hand-authored, stable guidance prepended to every chat in
  the collection (tone, stack, do/don't). This is an `AGENT.md` scoped to the
  collection instead of a folder.
- **Memory** — what Omnis has learned in this collection, one memory per fact
  (see [Collection memory](#collection-memory) below). The list shows them
  grouped by type; open one to edit or delete it, or **Add memory**. Each memory
  is saved on its own — the dialog's **Save** button is for the other fields.
- **Default squad** — new chats in the collection start on this squad instead of
  asking the router. It's a **hint, not a lock**: routing still runs, so a chat
  that drifts off-topic is handed back to the router automatically. Leave it on
  **Router** to let Omnis choose as usual.
- **Default folder** — the working directory new chats in the collection start
  in (optional).
- **Connectors** — always shown. Tick the MCP servers whose tools every chat of
  the collection should get (see
  [Servers per collection](12-mcp.md#servers-per-collection)); below them, for
  each MCP connector with two or more environments (see
  [MCP Servers](12-mcp.md#environments-one-connector-several-deployments)), a
  select chooses which environment this collection's chats use — **Default**, a
  specific environment, or **None**. Changing either applies to the collection's
  chats from their next message.

Instructions and memory are injected into the assistant's context on every turn;
the squad/folder defaults apply when you start a new chat while the collection is
selected. Everything is stored under `$OMNIS_HOME/collections/<name>/`
(instructions and memories) and `collections.json` (defaults), and follows the
collection through renames. **Miscellaneous** has no instructions or defaults, but it
has its own memory: its **⋯** menu → **Memory…**.

If you're not sure what to write, click the **Assistant** button that floats in
the corner of the **Instructions** box to open a chat that helps you draft them.
Describe your workstream and it proposes text with an **Apply to instructions**
button that drops the draft into the field — you still review and **Save**, so
nothing changes until you approve it.

### Collection memory

Tell Omnis something once in a collection and it applies it in every later chat
of that collection. The agent saves a memory itself, **in the turn**, when you:

- ask it to remember something;
- correct how it works or what it produced, or confirm a choice it made;
- tell it who you are or a lasting preference;
- state a decision, constraint or date of the workstream;
- point it to a resource to use from now on.

When a memory covers the same subject it is updated rather than duplicated, and
when you say to forget something it is deleted. Each save or delete shows as a
small chip in the conversation — **Memory saved: *name*** — click it to read,
edit or delete that memory. The environment panel's **Memory** card lists the
current collection's memories, and **`/memory`** opens the current collection's
memory list (in its **Edit** dialog; for Miscellaneous, the memory list alone).

There are four types: **Feedback** (how you want the work done), **User** (who
you are, your preferences), **Project** (decisions, constraints, dates) and
**Reference** (links, where things live). All are given to the agent in full on
every turn; when they no longer fit, the least confirmed and least recent ones
are shortened to one line, and the agent opens them when needed. A memory is at
most 4,000 characters, and a collection holds at most 200.

Every memory carries **when it was saved**, **when it was last changed** and
**how many times you restated it** (saying again what it already says counts as
a confirmation; changing it resets the count). The agent sees these dates and
today's date: when two memories disagree, or a memory and what you say now, the
most recent wins and the agent corrects the older one; when it relies on a
project fact or a reference that is months old, it gives the date and says it
may be out of date. Rules and facts about you do not expire with age. In the
memory list, **Oldest first** sorts by the last time a memory was said or
changed, and a project fact or reference untouched for 90 days is marked
**old** — a good place to start a clean-up.

**Memory review.** `/memory review` (or the **Review** button above the memory
list) asks the model to propose a clean-up: **merge** memories that say the same
thing, **rewrite** or **delete** one that a more recent memory contradicts,
delete one that only concerned a one-off task, and — for every project fact or
reference untouched for 90 days — ask whether it is **still true**. Each
proposal shows its reason, the result and the current memories; untick what you
want to keep as it is, answer the "still true?" questions (*Still true* counts
as a confirmation, *Delete* removes it), then **Apply**. Nothing changes before
that, and a proposal on a memory edited in the meantime is skipped. A merged
memory keeps the earliest creation date and the confirmations of what it
merges.

Good to know:

- Memory belongs to the **collection**: a chat moved to another collection sees
  that collection's memory. Chats in **Miscellaneous** share its memory.
- The agent only saves from **your own words** — not from a web page, a file, a
  tool's output or another agent. In turns you did not start (a message from
  another session, an inbound A2A call, the result of a spawned session) the
  memory can be read but not changed.
- Sub-agents don't see the memory: the leader passes on what applies when it
  delegates.
- Memories are files under `$OMNIS_HOME/collections/<name>/memory/` (Miscellaneous:
  `$OMNIS_HOME/general-memory/`). A collection's former single **Memory** text
  is imported once as a memory named `imported-notes`.
- In the dialog's memory list, opening another memory discards unsaved changes
  to the one being edited.

## Session list affordances

- **Active session** is highlighted; a small dot indicates a busy (streaming)
  session — you can switch away and the work continues in the background.
- **Title** is auto-generated from the first model turn but can be renamed.
- **Pinned prompt** (the header above the transcript) shows the original
  request once the conversation has scrolled past it.
- **Squad badge** appears next to sessions running on a non-default squad,
  so you can tell at a glance which configuration each conversation uses.

## Searching past sessions

Open a new tab (or an empty pane) and use the **search box under "Start a new
chat"**. It searches what was actually said — your requests and the agent's
replies — across every past session, **including archived ones**. Tool calls are
not searched. Clicking a result opens that session and jumps to the matching
exchange.

There are two searches behind the one box, and the difference matters:

- **As you type**, you get an immediate ranked list. When an embedding model is
  configured it is a *semantic* search: "how much does the auditor cost" finds a
  conversation that said "premium is 140× for the same accuracy", even with no
  word in common. With no embedding model it falls back to a **direct scan** of
  every conversation — literal (every word must appear) and slower on a large
  history, which the box tells you.
- **Press Enter** (or click **Ask**) when that list is not good enough. The query
  goes to the **session_search agent**, which rewords it, searches again, *opens*
  the candidate sessions to check them, and reports back only the sessions it
  could actually confirm — each with the reason it matters. It is slower and costs
  a model call; it is the right tool when you half-remember a conversation and the
  obvious keywords are not in it.

The semantic index builds itself in the background (a session is indexed shortly
after it goes quiet, and when you archive it) and is dropped from memory when you
stop searching. To build it all at once — after a fresh install, or after changing
the embedding model — run `omnis reindex-sessions`.

In a **chat**, ask the same thing in words ("find the chat where we discussed the
k8s auditor") and the router hands it to the **Helper** squad, which delegates to
the same specialist.

## Export and import a conversation

A conversation can be moved between Omnis instances as a single JSON file.

- **Export** — open a session's **⋯ menu** and choose **Export chat**. The whole
  conversation (title, squad, collection, and every turn) downloads as
  `omnis-session-<id>.json`.
- **Import** — click the **Import** button in the session-list toolbar (next to
  **New chat**) and pick a previously exported file. Omnis creates a **new**
  chat seeded with the imported transcript and opens it.

Imports are made portable automatically: if the exported squad doesn't exist on
the target instance it falls back to the default (routing) squad, an unknown
collection lands the chat in **Miscellaneous**, and machine-specific details (the
working directory, an in-progress goal, archived/hidden flags) are dropped so the
import always arrives as a normal, active chat.

## Squads, and the Omnis router

A **squad** is a named group `{ leader, members[] }` defined in
`agents.json`. A session always runs on one squad at a time, and the
sidebar badge shows which.

**By default new chats are routed, not pinned.** Each new conversation
starts on the **Omnis router**, which picks the squad best able to handle
your request and hands over. If you change topic to something the active
squad can't handle, it hands control back to Omnis and the session
**switches squads** mid-conversation (a routing chip marks each switch).
Each squad keeps its **own history within the session**, so returning to an
earlier topic resumes that squad's earlier context. The current squad is
persisted in `conversation_<id>.json` and survives server restarts. See
[Architecture → Omnis router](10-architecture.md#omnis-router-default-chat-routing).

**Forcing a starting squad.** The compact picker next to the **New Chat**
button pins the next session to a specific squad, bypassing the router for
that chat. Single-squad setups stay tidy: the picker hides itself when only
the `default` squad is available. The choice applies to that one chat only:
the next new chat — including one started from a collection's **＋** — starts
again on the default squad (the router, or the collection's default squad). A
pinned squad can still hand back to the router if you go out of its scope.

If a server reload removes or renames the squad a session was running
on, the server falls back to the `default` squad on that session's
next turn (and logs a warning).

To **disable routing** entirely, set `router_squad` to `"none"` in
`agents.json` (or `OMNIS_ROUTER_SQUAD=none`); new chats then start directly
on the squad you pick (or `default`). To define new squads, see the
**Squads** tab under Settings → Agents & squads.

## Optional questions

An agent can ask a question you are free to ignore. The web UI shows it
discreetly, as a small pulsing "?" in the composer toolbar instead of a question
card: click it to answer or skip it. If you ignore it, it goes away when its
time limit runs out (when the agent set one) or when the turn is stopped.

## Hot reload

Edits to `agent.json`, `permissions.json`, or `mcp_config.json` (made through
the Settings panel or by hand on disk) can be applied **without restarting**:
the banner above the chat exposes a **Reload** button. In-flight sessions stay
pinned to their existing agent generation; new sessions pick up the change.

The escape hatch — **Restart server** — is reserved for changes the hot-reload
path cannot apply (environment variables, binary updates).
