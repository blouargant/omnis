# Settings redesign (Claude Desktop style) — design

Date: 2026-12-02. Status: draft for approval.

## Intent

The Settings dialog of the web UI is hard to read. Its menu follows omnis's
config files (Agents, Skills, Commands, Automation, Models, MCP, A2A,
Registries, Permissions, Hooks, Appearance, Documentation), every section is an
editor of one JSON file with a Form / Raw JSON toggle, one Save / Discard bar
and a "Reload" banner, and remote content is scattered over per-kind
Local / Remotes tabs plus a Registries section.

We want what Claude Desktop's settings feel like (its Plugins page is the
reference): **things you have, shown as simple rows** — name, one line of
description, a status badge, a ⋯ menu — with what needs action surfaced on
top, and changes that take effect without a separate save-then-reload ritual.

Readers are both **administrators** (who configure the fleet: models, agents,
permissions, hooks) and **users** (who want to connect a service, pick a theme,
manage their automations). Both see the same menu (see Non-goals).

## Goals

1. A menu organised by **what you configure**, not by file.
2. An **Overview** page that opens first: what needs action, then one status
   tile per domain.
3. Every section is a **list of items** with the same anatomy (filter, type
   tabs, "Needs attention / Active / Inactive" groups, ⋯ menu per row).
4. Clicking a row opens the item's **detail page in place of the list**, with a
   breadcrumb back (and Escape).
5. **Simple controls apply immediately** (toggle, select, checkbox): config
   written, hot-reloaded, a toast offers "Undo". **Text fields** keep a Save
   button in their detail page. Sensitive changes (permissions, hooks, provider
   credentials) ask for confirmation.
6. A **global search** over settings (sections, item names, field labels).
7. `web/settings.js` (~11 300 lines) is **rewritten into modules**.

## Non-goals

- Hiding sections by role (admin vs user). Shared cookie mode still edits a
  global config; role gating stays a later, separate piece of work.
- The "Fleet" topology tree for agents/squads (the old `redesign/fleet-settings`
  branch no longer exists; we start from the current editors' behaviour).
- New server features. Server changes are limited to what the client cannot
  compute itself (see "Server").
- Changing the config file formats or the layered write contract.

## Anti-goals (would make it a failure even if it "works")

- **Losing config on save.** Any key a GET returns must survive a PUT
  unchanged; a no-op interaction must write nothing. CLAUDE.md lists the traps
  that already bit this editor: a GET must hand back the AUTHORED config, never
  resolved values; derived keys (`model`, `source`, `recommended_model`) must
  never be persisted; rendering must never materialise an empty list
  (`skills: []`, `subagents: []`, `mcp_servers: []`) on an agent that had none;
  keys like `subagents`, `hidden`, `deferred_tools`, `turn_reminder`,
  `max_tool_calls_per_call`, `fail_closed`, MCP `deferred`/`read_only`/
  `requires`/`skills`/`apps`/`auth`/`oauth` must round-trip.
- **Losing a capability.** Everything editable today stays reachable — in a
  detail page or, at worst, through "Edit as JSON".
- **A half-written instruction going live** (why text fields keep a Save).
- **Silently overwriting** an edit made elsewhere (another browser, the Helper
  via chat, `omnis mcp add`).

## Constraints

- No build step: plain scripts / ES modules served from `web/`, loaded with
  `defer` and a `?v=` cache-buster in `web/index.html`. Pure logic must be
  testable by `make web-test` (`node --test web/tests/*.test.mjs`), following
  the dual-export pattern of `web/composer-state.js`.
- i18n: every string in `web/i18n/{en,fr,es,de}.json` + `make i18n`; no native
  `title` tooltips (`data-tip`); untranslated identifiers per the glossary.
- Theming through existing CSS tokens (terracotta light/dark and the other
  themes); Claude Desktop look already defined in `common.css`.
- The dialog shell (`#settings-modal`, `Ctrl+,`, `window.Settings` API used by
  app.js: `open`, `close`, `isOpen`, `openSection`, `prefsReady`,
  `saveNotifications`, `refreshSchedules`) keeps its contract. The account
  menu's deep links (`openSection("appearance", "appearance-language")`) keep
  working.
- Phone (< 820px): dialog full-screen, nav as a horizontal scroller (as today).
- The in-Settings assistant (FAB + drawer, hidden Helper session) and the
  agent-instruction drafting assistant stay.

## Approaches considered

1. **New shell, current editors inside the detail pages, then simplify each
   page.** Fast to ship, low risk, but some pages keep the old look for a while.
2. **Full rewrite of `settings.js` into modules** (shell, list, detail page,
   one module per section). Cleanest result; high regression risk on the known
   round-trip traps; nothing visible until a section is done.
3. **New UI beside the old one behind a flag, then cut over.** Rejected: the
   Fleet redesign went this way and was never cut over.

**Chosen: 2** (by the user). Mitigations below: the work lands section by
section on one branch, each section's round trip is tested before the old code
for it is deleted, and the old `settings.js` is removed only when every section
is ported.

## Structure

### Menu

```
[ Search settings ]
  Overview
  ─────
  Preferences         (theme, language, prompt suggestions, OS notifications)
  ─────
  Connectors          (MCP servers + A2A peers)
  Agents & squads     (agents, squads, Claude Code plugins)
  Skills & commands
  Automations         (schedules, loops, event subscriptions)
  ─────
  Models              (providers, models, general selectors)
  Permissions
  Hooks
  Registries
  ─────
  Documentation
```

### Overview (first page when Settings opens with no target)

"Needs attention" rows, each with its action button, from:
- an MCP server needing sign-in / sign-in expired (`GET /api/mcp/oauth`) →
  Connect;
- a model provider unreachable (`GET /api/providers/health`) → opens the
  provider;
- an update available (`GET /api/update/status`) → the existing update dialog;
- an event subscription in `needs_sign_in` / `needs_input` / `error`
  (`GET /api/event-subscriptions`) → Retry / opens it;
- an MCP skills sync error (`GET /api/mcp/skills`);
- config warnings from the last resolution (the `warnings` of
  `GET /api/config/parsed/agent`);
- a pending server restart (embedder change).

Then one tile per domain with a one-line status ("22 agents · 7 squads",
"5 connectors · 1 to reconnect", "Mode: acceptEdits · 1 hook"); a tile opens
its section. Nothing to report ⇒ no attention block.

### List page anatomy (every section but Preferences and Documentation)

- Filter box + type tabs where the section mixes kinds (Connectors: All / MCP /
  A2A; Agents & squads: Agents / Squads / Plugins; Skills & commands: Skills /
  Commands; Models: Providers / Models).
- Groups: **Needs attention**, **Active**, **Inactive** (empty groups hidden).
- Row: icon, name, badges (state, "New", source layer or "Plugin"), one line of
  description/meta, an optional primary action button, a ⋯ menu.
- Section-level ⋯ (top right): "Edit as JSON" (the raw file editor, Monaco or
  textarea as today), "Add …", "Browse registries".
- A "Browse registries" link at the bottom of installable sections replaces the
  Local / Remotes tabs; it opens the Registries browse flow filtered to that
  kind.

What "active / inactive / attention" means per section:

| Section | Attention | Active | Inactive |
|---|---|---|---|
| Connectors | sign-in needed/expired, missing `${input:}`, unreachable | mounted by ≥1 enabled agent | declared but mounted by no agent |
| Agents | resolution warning naming it | enabled | disabled |
| Squads | dropped by resolution (warning) | visible | hidden |
| Plugins | — | enabled | disabled (`disabled_plugins`) |
| Skills | unmet `requires` | used by ≥1 agent (explicitly or via "all") | installed, used by none |
| Commands | — | all | — |
| Automations | status not `active` | enabled schedules, live loops, active subscriptions | disabled / paused |
| Models | provider unreachable | referenced by an agent / selector | unreferenced |
| Permissions | — | rules grouped Deny / Ask / Allow (not active/inactive) | — |
| Hooks | — | rows grouped by event | — |
| Registries | — | configured registries with their kinds | — |

### Detail page

Replaces the list in the panel, with a breadcrumb ("Agents & squads › coder"),
Escape goes back. Layout: title + badges + description, then fields grouped in
titled blocks (e.g. an agent: Model, Tools, Team, Skills, Connectors, Behaviour,
Instruction, Lessons, Advanced). The item's ⋯: Duplicate, Disable/Enable,
Delete, Edit as JSON (that item's entry only, where meaningful).

### Saving

- **Simple controls** (toggle, select, checkbox, multi-select chips): on change,
  write immediately, hot-reload (`POST /api/config/reload`), show a toast
  "Saved · Undo". **Undo re-sends the document the section had before the
  change** (a normal PUT, then reload), refused like any write if the section
  changed since. It does NOT use `POST /api/settings/rollback`: that journal
  records each file as its own step (one agents PUT writes agents.json plus
  several `agent.json`), skips unchanged writes, and is process-wide — in
  shared cookie mode it could revert another user's change.
  **Bursts are grouped:** simple changes made in the same section within a
  short window (~600 ms, builder may tune) become one write, one reload and one
  Undo. Writes are serialised client-side (one in flight; the next group waits).
- **Text fields** (instructions, descriptions, rule patterns, commands, URLs):
  the field shows an unsaved state and a Save / Cancel pair in its block;
  leaving the page with unsaved text asks to keep or discard.
- **Sensitive** (any permissions or hooks change, provider `api_key` /
  `base_url`): a confirmation dialog before writing.
- **Restart-only changes** (embedder identity in models.json): the write
  happens, and a persistent "Restart required" banner stays (as today's
  restart mode).
- **Conflicts:** before each write, the client re-reads the section and refuses
  (with a message offering to reload the section) if it changed since it was
  loaded. The version covers the **whole section as the GET returns it** (the
  merged authored view, e.g. agents.json of every layer plus every agent's
  `agent.json` / `instruction.md` for the agents section), so it also sees
  edits made by the Helper (`set_agent`) or `omnis mcp`. It may refuse more
  often than a per-item version would; accepted. See Server.
- The old global Save / Discard bar, Form / Raw toggle and Reload banner are
  removed.

### Global search

Searches section names, item names (agents, squads, connectors, skills,
commands, models, providers, schedules) and field labels of the current locale;
results list "Section › item › field" and open that place (scrolling to and
flashing the field). Built from data the sections already load; no server
index.

## Architecture (client)

- `web/settings/` holds the modules; `web/settings.js` is deleted at the end.
  Proposed split (builder may refine): `shell` (dialog, menu, routing,
  breadcrumb, search), `store` (per-section load / write / serialise / undo,
  conflict check, write queue), `ui` (list page, row, detail page, field
  widgets, toast, confirm), one module per section, `assistant` (moved as is).
- **Routing:** internal route = `section[/item]` (plus anchor), kept in memory;
  `openSection(id, anchor)` maps old ids (`agent`, `mcp`, `a2a`, `models`, …)
  to the new sections.
- **Round-trip rule, enforced in `store`:** a section keeps the exact parsed
  document it loaded; edits mutate only the touched keys; serialisation never
  adds keys the user did not set (no empty lists, no derived fields).
- **Tests:** pure modules (`store` serialise/dirty/conflict, list grouping per
  section, overview aggregation, search) get node tests in `web/tests/`. Each
  ported section gets a GET→no-op→PUT test proving byte-identical output
  against fixtures taken from the shipped `config/` + `registry/`.

## Server

Only what the client cannot do itself:
- Concurrent-edit detection: an `ETag` on `GET /api/config/parsed/:name`,
  computed over the whole section as returned (see Saving), honoured by the
  PUT (`If-Match` mismatch → 409). Absent `If-Match` ⇒ today's behaviour.
- Nothing else planned; the existing routes cover lists, writes, rollback,
  health, OAuth status, MCP status, skills, schedules, subscriptions, plugins,
  lessons, registries.

## Delivery

One branch. Order: shell + store + ui + Overview + Preferences,
then Connectors, Agents & squads, Models, Skills & commands, Automations,
Permissions, Hooks, Registries, Documentation. Until a section is ported, the
new shell opens the **old renderer** for it inside the detail area (temporary
bridge, removed with `settings.js`). A bridged section keeps its own Save /
Discard (and Form / Raw toggle) inside that area, with its current dirty
tracking and reload, so the branch stays usable at every step. Merge when every section is ported and
`settings.js` is gone. Update `web/docs/04-settings-panel.md`, CLAUDE.md
("Settings dialog" and related sections) and FEATURES.md.

## Left to the builder

- Module boundaries and file names within `web/settings/`; plain scripts vs ES
  modules (must work without a build step and under `make web-test`).
- Field grouping inside each detail page, icons, exact badge wording.
- Search ranking.
- How Automations' existing list and Registries' browse flow are re-skinned.

## Calls made by the designer (check these)

- Notifications is folded into a "Preferences" section with Appearance (the
  user's choice: it holds a single toggle today).
- "Inactive" connector = declared but mounted by no enabled agent (MCP has no
  enabled flag).
- Permissions and Hooks are lists grouped by tier / event, not active/inactive.
- Undo re-sends the previous document rather than using the `/rollback`
  journal (multi-file writes, cross-user journal in cookie mode).
- Bursts of simple changes in one section are grouped into one write.
- The conflict version covers the whole section; per-item versions rejected
  as more server work for little gain.
- A temporary bridge to old renderers during the branch, despite the full
  rewrite, so the branch stays usable while sections are ported.
