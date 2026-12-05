# CLAUDE.md — web/css

Guidance for AI sessions (and humans) working on the omnis web UI stylesheets.
This directory holds **all** the CSS for the web UI. It is organised as two
**barrels** of feature **partials** plus a folder of **theme** palettes.

## Layout

```
web/css/
├── styles.css        ← barrel: @imports features/*.css (chat surface)
├── settings.css      ← barrel: @imports settings/*.css (Settings panel)
├── features/         ← chat-surface partials (one feature per file)
├── settings/         ← Settings-panel partials (one panel/feature per file)
└── themes/           ← per-theme palette overrides (one file per theme)
```

- **`styles.css` and `settings.css` are barrels** — they contain only a header
  comment and a list of `@import "<dir>/<file>.css";` lines. **Do not put rules
  in them.** Add/edit rules in the partial that owns the feature.
- **Import order = cascade order.** The `@import` order inside each barrel is
  the order the browser applies the rules. `features/common.css` must stay
  **first** in `styles.css` (it defines the design tokens everything else
  consumes). When two partials could style the same element, the later import
  wins on equal specificity — preserve order when moving things.
- Both barrels are linked from [`../index.html`](../index.html) with a
  cache-busting `?v=N` query. **Bump that `?v=` when you change the import list**
  (so the new barrel is refetched). The partials themselves revalidate via
  `Last-Modified` and don't carry a version.
- Themes load **after** both barrels in `index.html`; each `themes/*.css`
  overrides the `:root` / `[data-theme="…"]` tokens defined in
  `features/common.css`.

## Design tokens (the shared "common" file)

The single source of shared data is **`features/common.css`**: the CSS reset,
the `:root` colour/size **design tokens** (`--bg`, `--bg-panel`, `--border`,
`--text`, `--accent`, `--danger-fg`, `--scroll-thumb`, the `--collection-*`
collection palette, …), the `html`/`body` base, and the global scrollbar. The
`--collection-*` tokens are the ~10 theme-independent hues a user assigns to a
session Collection (kept in sync with `COLLECTION_COLORS` in `web/app.js`); a row
/tab wears one via a per-element `--col-accent` inline property. **Both** barrels rely on it — `styles.css`
imports it first, and `settings.css`'s partials use the same `var(--…)` tokens
(it loads after `styles.css` in `index.html`, so the tokens are already defined).

The **Claude-style layout tokens** (`--chat-max-w`, `--radius-sm`/`-md`/
`-composer`, `--font-ui`, `--answer-font-size`/`-line-height`,
`--user-bubble-bg`/`-fg`) all have `:root` defaults so every theme renders the
new layout without edits; `web/tests/tokens.test.mjs` (`make web-test`) guards
that, and that `messages.css` / `composer.css` only reference defined tokens.

The **spacing tokens** (`--space-1..6` on a 4/8 grid, `--control-h` 32 px,
`--control-h-sm`, `--row-h`, `--hit`, `--fs-xs` 12 / `--fs-sm` 13 / `--fs-md` 14,
`--dialog-pad`, `--field-gap`, `--control-pad-x`) drive the airy base.
`web/tests/spacing.test.mjs` checks every partial listed in its `MIGRATED`:
no UI text under 13 px (12 px `var(--fs-xs)` only on badge/count/date/time/kbd
selectors) and control heights on the tokens. A justified exception carries a
`/* fs-exempt: reason */` or `/* h-exempt: reason */` comment on the same line.

**If a value needs to be shared across features, add it as a token in
`features/common.css`** and reference it with `var(--…)` — do not hard-code the
same colour/size in multiple partials.

## How to find the right CSS

1. **Know the class/id?** Grep for it — that's the fastest route:
   `grep -rn "\.my-class" web/css/`. Selectors are not duplicated across
   partials, so the one hit is the file to edit.
2. **Know the feature but not the selector?** Use the maps below.
3. **Adding something brand new?** Put it in the partial for the closest
   existing feature; only create a new partial for a genuinely new feature
   area (see "Adding a new partial").

### `features/` — chat surface (barrel: `styles.css`)

| File | Owns |
|---|---|
| `common.css` | **Shared:** reset, theme-palette tokens (`:root` vars), `html`/`body` base, global scrollbar |
| `controls.css` | **Opt-in control base** on the spacing tokens: `.btn` (+ `-primary`/`-ghost`/`-danger`/`-sm`), `.btn-icon` (24 px visible, 32 px hit area via `::before`), `.input`/`.select`/`.textarea`, focus rings. Classes only — never bare elements. Imported right after `common.css` |
| `collections.css` | Sidebar **primary actions** (Search / Import / Collections, `.sidebar-action`) and the **collection tree**: one `li.collection-group` per collection — header `.collection-row` (chevron, glyph/star, name, active count swapped for the hover `.group-actions` ＋/⋯), its rows `ul.collection-sessions`, `.group-empty`, `.group-more`, the revealed-row style, the Pinned section (`#pinned-section`, `#pinned-list`), drag-over state, the collapsed-rail colour pastille (`.collection-badge`), the bulk-select checkboxes (`#sidebar.selecting`) and the colour-picker swatch grid (`.collection-swatch*`) |
| `sidebar.css` | Left sidebar (app chrome + tree + footer), hover tooltip (`#tip-layer`), collapsed icon rail, New-Chat split-button, single-line **session rows**, the **account button + menu** (`#account-btn`, `#account-menu`), sidebar resize handle |
| `folders.css` | Folders browser (now hosted in the environment panel's Fichiers card) + its right-click context menu |
| `env-panel.css` | **Environment panel**: the right-hand column of cards (`#env-panel`, `.env-card*`, `.env-row*`, the Question card `.env-question*` pinned at the bottom in `.env-dock`, the Background tasks card `.env-task*`) docked under the rightmost pane's tab bar (`.chat-pane.env-host`, `--env-panel-w`), the hosted file browser overrides, and the small-screen right drawer (`body.env-drawer-open`, `#env-scrim`) |
| `panes.css` | Chat-pane layout, pane dividers, per-pane tab bar / tabs, empty-pane picker |
| `editor.css` | Monaco file-editor tabs (`.pane-editor`, `.monaco-*`) |
| `terminal.css` | **Terminal dock**: the session's xterm.js terminals in the chat's right column (`#term-dock`, `.term-dock-*`, `--term-dock-w`), replacing the environment panel while shown (`body.term-shown`); full-screen sheet below 820px |
| `file-preview.css` | **File preview dock**: a produced file shown in the chat's right column (`#file-dock`, `.file-dock-*`, `--file-dock-w` capped at 60% of the pane by `--file-dock-col`), replacing the environment panel and the terminal while shown (`body.file-shown`); the clickable produced-file paths in replies (`.dl-path-preview`); full-screen sheet below 820px |
| `messages.css` | User bubble, transcript (no visible scrollbar), message rows, assistant markdown, copy buttons (whole-message split-button `.copy-msg-*`, per-code-block `.code-block` / `.code-copy-btn`), in-reply jump button (`.reply-nav-btn`), error, inline images, `@file` ref links |
| `tools.css` | Tool-call blocks, todo plan widget, bash `!`-escape block, badge colour variants |
| `composer.css` | Composer input, attach button, attachment chips, attach popup menu, slash-command menu |
| `context.css` | Context ring, context popup, context browser modal |
| `dialogs.css` | User-command modal, push-notification banner, ask-user wizard card, Archived sessions dialog (`.archived-modal*`), collection context + memory list (`.cc-mem-*`), memory view (`.memory-modal-*`), the Manage collections dialog (`.collections-manage-*`) and memory review (`.memory-review-modal`, `.mr-*`) |
| `notifications.css` | Background-task / monitor toast notifications (`#task-toast-layer`, `.task-toast`) |
| `responsive.css` | **Small-screen (≤820px) layout**: lifts `#sidebar` out of the flow into a full-height off-canvas drawer (`body.nav-open`, `#nav-scrim`), gives `#chat-area` the full viewport, forces a single pane, `100dvh` + safe-area. Imported **last** so its media-query rules win. Also the `(pointer: coarse)` **touch block**: reveals every hover-only control (session-row actions, collection-header ＋/⋯, turn/copy buttons, tab ×) and enlarges the chrome buttons to tappable sizes |

### `settings/` — Settings panel (barrel: `settings.css`)

| File | Owns |
|---|---|
| `core.css` | **Settings shell:** `#settings-panel`, header, breadcrumb, hint, tabs, view-toggle, body, footer, raw editor, forms, sub-tabs, combobox |
| `permissions.css` | Permission-rule editor + skill-contributed (read-only) permissions |
| `hooks.css` | Lifecycle hooks editor (Settings → Hooks): matcher cards + command rows |
| `status.css` | Restart-required banner, reload spinner, generation pill, full-page restart overlay |
| `sidebar.css` | Settings **sidebar chrome**: section labels, the hidden in-panel category tabs, and the client-only (no Save/Discard, no Form/Raw toolbar) rules |
| `modal.css` | The **settings dialog**: `#settings-modal` backdrop (z-index 150, below the confirm/prompt dialogs), the dialog frame + header, and the grouped, searchable section nav (`.settings-nav-*`); full-screen below 820px |
| `shell.css` | Shared **page widgets** of the redesigned Settings (built by `web/settings/ui.js`): grouped list (`.sx-list`, `.sx-row`, `.sx-badge--*`), detail page (`.sx-detail`, `.sx-crumbs`), the ⋯ menu (`.sx-menu`, items reuse `.folder-ctx-item`), the toast (`.sx-toast`), edit blocks (`.sx-edit-*`), the Connectors pages (`.sx-conn-*`, `.sx-json-input`) and the Automations pages (`.sx-auto-*`) |
| `theme.css` | Theme picker cards + the Preferences page (`.sx-prefs`, built by `web/settings/preferences.js`) |
| `skills.css` | Skills panel |
| `registries.css` | Remote registries split-panel list + browse view + cards |
| `environment.css` | Global configuration panel (token opt · external API keys + Test button · directories · runtime config) |
| `models.css` | Models panel, model cards, add-model dialog, embedding-model selector |
| `mcp.css` | MCP server cards + the key/value list editor (`.kv-list`) |
| `agents.css` | Agents panel (master-detail split: fleet list + detail) |
| `docs.css` | Documentation viewer |
| `squads.css` | Squads sub-tab (Agent → Squads) |
| `squad-graph.css` | Squad **graph view** (Agent → Squads right panel): Config/Graph toggle, node cards, SVG connector edges, **and** the read-only agent-info modal (`.agent-info-*`) opened by clicking an agent node |
| `commands.css` | User Commands settings |
| `automation.css` | Automation panel (Settings → Automation): loops & schedules list + add-routine form |
| `assistant.css` | Settings assistant: the bottom-right floating action button + the floating right-side chat drawer (`.settings-assistant-fab`, `.settings-assistant-panel`, `.sa-composer`, `.sa-msg`, `.sa-ask`) |

> **Two `sidebar.css` files:** `features/sidebar.css` is the **main app**
> sidebar (collection tree, account button). `settings/sidebar.css` is the
> **Settings**-specific sidebar chrome. Don't confuse them.

## Adding a new partial

1. Create `features/<name>.css` (or `settings/<name>.css`) with a one-line
   header comment describing what it owns.
2. Add an `@import "<dir>/<name>.css";` line to the barrel (`styles.css` /
   `settings.css`) **in the correct cascade position** (group it with related
   imports; keep `common.css` first in `styles.css` and `core.css` first in
   `settings.css`).
3. Bump the barrel's `?v=N` in [`../index.html`](../index.html).
4. Add a row to the matching table in this file (see self-maintenance below).

A partial must be **self-contained and brace-balanced** — never split a single
rule block across two files.

## Self-maintenance rule

**Keep this file in sync with the directory. After any structural change, update
it in the same change** — specifically when you:

- **add, remove, or rename a partial** → update the matching file-map table and,
  if relevant, the `Layout` tree;
- **move a feature's rules between partials** → fix the "Owns" description so the
  grep-or-map lookup still points to the right file;
- **change the import/cascade order** in a barrel in a way worth knowing (e.g. a
  new override dependency) → note it;
- **add a new shared design token** to `features/common.css` → mention it in the
  "Design tokens" section if it's broadly used;
- **add a new barrel or a new top-level folder** under `web/css/` → add it to
  the `Layout` tree and explain its role.

If you change the structure and *don't* see how to describe it here, that's a
sign the split is unclear — prefer a layout that's easy to document. This file
is the single source of truth for where web-UI CSS lives.
