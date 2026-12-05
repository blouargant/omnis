# Airy UI spacing Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Give the web UI a shared spacing/control base (4/8 grid, 32 px controls and rows, 13 px UI text floor) and apply it to the collection context dialog, the sidebar, then every other button and menu.

**Architecture:** Tokens in `web/css/features/common.css` `:root`; a new partial `web/css/features/controls.css` (imported right after `common.css`) holding the opt-in classes `.btn`, `.btn-primary`, `.btn-ghost`, `.btn-danger`, `.btn-icon`, `.input`, `.select`, `.textarea`. Each area's partial is then rewritten onto the tokens; JS that builds class-less controls gets a class. A node test (`web/tests/spacing.test.mjs`) scans migrated partials and enforces the floor and the control heights, so regressions fail `make web-test`.

**Tech Stack:** plain CSS partials (no build), vanilla JS (`web/app.js`, `web/settings/*.js`), `node --test` via `make web-test`.

**Spec:** `docs/superpowers/specs/2026-12-05-airy-ui-spacing-design.md`

## Global Constraints

- Tokens (exact): `--space-1: 4px; --space-2: 8px; --space-3: 12px; --space-4: 16px; --space-5: 20px; --space-6: 24px; --control-h: 32px; --control-h-sm: 28px; --row-h: 32px; --hit: 32px; --fs-xs: 12px; --fs-sm: 13px; --fs-md: 14px; --dialog-pad: 20px; --field-gap: 20px; --control-pad-x: 12px;` — all in `:root` of `common.css`, theme-independent.
- UI text ≥ 13 px. 12 px (`var(--fs-xs)`) only for badges, counters, timestamps/dates, keyboard-shortcut hints. Any other sub-13 size (icon glyphs, chevrons) carries a `/* fs-exempt: <reason> */` comment on the same line.
- Buttons, selects, text inputs: height `var(--control-h)` (32 px); `var(--control-h-sm)` only where a toolbar would visibly crowd. List rows `min-height: var(--row-h)`.
- Icon-only buttons keep a small visible box (22–24 px) with a 32 px clickable area (`.btn-icon`'s `::before` hit area).
- Control base is **opt-in** (classes only). Never style bare `button`, `select`, `input`, `textarea` element selectors globally (Monaco, xterm, ask-user hidden radios).
- Out of scope: colours/themes, chat reading column and answer text, composer inline controls (＋, send/steer/stop, context ring, subtle "?"), `responsive.css` touch sizes (34–36 px stay; must never go below the desktop 32 px), Monaco/xterm content, pane tab bar height (`--topbar-h`).
- Keep every class name JS queries (`.slash-menu-item`, `.folder-ctx-item`, `.folder-ctx-sep`, `.session-actions`, `.group-actions`, `.collection-row`, `.ask-user-cancel-btn`, `.sx-*`, …). Add classes; do not rename.
- Bump `assets/app.js?v=` in `web/index.html` when `app.js` changes; bump the `?v=` of any changed `web/settings/*.js`. CSS partials need no `?v=` (served no-cache); bump the `styles.css?v=` / `settings.css?v=` link when a new partial is imported.
- English for code/comments; FEATURES.md bullet in English.

## Review Focus

1. **Text clipped in fixed-height rows/buttons** — a long session title, a French label ("Annuler les modifications") or a 2-line hint inside a 32 px box must ellipsize or wrap, never overflow/clip vertically. Pin: every new fixed `height` on a text-bearing control uses `min-height` or `line-height` + `white-space: nowrap; text-overflow: ellipsis` (check in each task's screenshot step with the fr locale).
2. **Dialogs taller than the viewport** — the collection context dialog (90vh) and memory-only dialog gain padding; at 768 px viewport height the footer Save/Cancel must stay visible and the body scroll. Pin: Task 2 verification at 1280×768.
3. **Hit area stealing clicks from a neighbour** — two adjacent `.btn-icon` (row ⋮ and delete) whose 32 px `::before` areas overlap: the click must go to the button under the pointer's visible icon. Pin: Task 1 test that `.btn-icon::before` inset is `calc((var(--btn-icon-size) - var(--hit)) / 2)` and Task 3 manual check clicking each icon.
4. **Keyboard focus invisible** — `:focus-visible` must show a ring on `.btn`, `.btn-icon`, `.input`, `.select`, `.textarea` in both terracotta themes. Pin: Task 1 test asserting a `:focus-visible` rule exists for each class.
5. **Small-screen drawer regression** — at < 820 px the sidebar drawer rows and actions must keep their touch sizes (34–36 px) and not shrink to 32 px. Pin: Task 3 test asserting `responsive.css` touch rules are unchanged (snapshot of the `pointer: coarse` block's sizes) + screenshot at 390 px.

---

### Task 1: Tokens, control base, and the spacing guard test

**Files:**
- Modify: `web/css/features/common.css` (`:root` block)
- Create: `web/css/features/controls.css`
- Modify: `web/css/styles.css` (add `@import "features/controls.css";` right after `common.css`)
- Modify: `web/index.html` (bump `assets/css/styles.css?v=`; `settings.css` needs no import — it consumes the tokens and classes loaded by `styles.css`)
- Modify: `web/tests/tokens.test.mjs`
- Create: `web/tests/spacing.test.mjs`

**Interfaces:**
- Produces: the tokens in Global Constraints; classes `.btn`, `.btn-primary`, `.btn-ghost`, `.btn-danger`, `.btn-sm` (uses `--control-h-sm`), `.btn-icon` (custom property `--btn-icon-size`, default 24px), `.input`, `.select`, `.textarea`.
- Produces: in `spacing.test.mjs`, an exported-in-file list `MIGRATED` of partial paths that later tasks append to, and helpers `rules(css) -> [{selector, body, decls:[{prop, value, line}]}]`.

- [ ] **Step 1: Write the failing tests**

In `tokens.test.mjs` add `SPACING_TOKENS` = every token listed in Global Constraints and a test `spacing tokens have :root defaults` (same shape as the layout test). Also add `css/features/controls.css` to the "only reference defined tokens" file list.

`spacing.test.mjs`:
- `controls.css defines the opt-in base`: for each of `.btn`, `.btn-primary`, `.btn-ghost`, `.btn-danger`, `.btn-sm`, `.btn-icon`, `.input`, `.select`, `.textarea` a rule exists; `.btn`, `.input`, `.select` contain `height: var(--control-h)`; `.btn-sm` contains `height: var(--control-h-sm)`.
- `controls.css has focus-visible rings`: a `:focus-visible` selector mentions each of `.btn`, `.btn-icon`, `.input`, `.select`, `.textarea`.
- `btn-icon hit area`: `.btn-icon::before` rule contains `inset: calc((var(--btn-icon-size) - var(--hit)) / 2)` and `.btn-icon` has `position: relative`.
- `no global element styling`: `controls.css` has no selector that starts with a bare `button`, `select`, `input`, `textarea` (regex `/(^|,)\s*(button|select|input|textarea)\b/`).
- `migrated partials respect the floor`: for each file in `MIGRATED` (start: `["css/features/controls.css"]`), every `font-size` declaration is either `var(--fs-xs|--fs-sm|--fs-md|--answer-font-size)` / ≥ 13px literal / `inherit`, or its line has `fs-exempt`; any `var(--fs-xs)` sits in a rule whose selector matches `/badge|count|cnt|date|time|stamp|kbd|shortcut/` or has `fs-exempt`.
- `migrated controls use the control height`: in `MIGRATED`, a rule whose selector matches `/btn|button|select|input(?!-)/` and declares `height` uses `var(--control-h)`, `var(--control-h-sm)`, `var(--row-h)` or `var(--btn-icon-size)`, or the line has `fs-exempt`/`h-exempt`.

- [ ] **Step 2: Run** `make web-test` — Expected: FAIL (tokens missing, controls.css missing).

- [ ] **Step 3: Implement** the tokens in `:root`, `controls.css` (states: hover `--bg-raised-hover`, active `--bg-active`, disabled `opacity: .5; cursor: default`, primary = `--text-strong` bg as the composer Submit, danger = `--danger`; `.input/.select/.textarea` bg `--bg-input`, border `--border`, radius `--radius-sm`, `padding: 0 var(--control-pad-x)`, font-size `var(--fs-sm)`; `.textarea` padding `var(--space-2) var(--space-3)` and no fixed height; `.select` gets the chevron as a background SVG; `.btn-icon` visible `width/height: var(--btn-icon-size)` with `::before { content:""; position:absolute; inset: … }`; focus ring `outline: 2px solid var(--accent); outline-offset: 2px`), and the import line(s).

- [ ] **Step 4: Run** `make web-test` — Expected: PASS.

- [ ] **Step 5: Commit** `feat(web): spacing tokens and opt-in control base`

### Task 2: Collection context dialog and the shared modal family

**Files:**
- Modify: `web/css/features/dialogs.css` (`.ui-modal*`, `#user-cmd-modal`, `.user-cmd-modal-*`, `.user-cmd-field*`, `.collection-ctx-modal*`, `.cc-*` incl. memory list, sort, review, assistant pane `.cc-asst*`)
- Modify: `web/app.js` — `uiModalShell`/`uiPrompt`/`uiConfirm` (≈15478–15560), `collectionContextDialog` (≈9131), `buildMemoryList` (≈9255), the memory review dialog (`openMemoryReview`), and the collection-assistant builder (`wireCollectionAssistant`): add `btn`/`btn-primary`/`btn-ghost`/`btn-danger`/`btn-icon`/`input`/`select`/`textarea` classes to the controls they create.
- Modify: `web/index.html` (`app.js?v=` bump)
- Test: `web/tests/spacing.test.mjs` (append `"css/features/dialogs.css"` to `MIGRATED`)

**Interfaces:**
- Consumes: Task 1 tokens and classes.

- [ ] **Step 1:** Append `dialogs.css` to `MIGRATED`; run `make web-test` — Expected: FAIL listing the sub-13 sizes and raw heights in `dialogs.css`.
- [ ] **Step 2: Implement.** Values: modal header/body/footer padding `var(--dialog-pad)` (header `var(--space-4) var(--dialog-pad)`), body `gap: var(--field-gap)`, field label→control `gap: var(--space-2)`, field labels `var(--fs-sm)` weight 600, hints `var(--fs-sm)`, memory rows `min-height: var(--row-h)` with `padding: var(--space-2) var(--space-3)` and text `var(--fs-sm)`, memory dates `var(--fs-xs)`, `.cc-defaults-row` gap `var(--space-4)`, footer buttons through `.btn` classes (drop their own padding/size rules), `#user-cmd-modal-close` → `.btn-icon`. Keep `.collection-ctx-modal` 90vh and its flex-grow editors. All of `dialogs.css` gets migrated (other dialogs share the modal family) — provider-health, update, archived, ask-user card included; ask-user's visually-hidden radios stay untouched.
- [ ] **Step 3:** `make web-test` — Expected: PASS.
- [ ] **Step 4: Verify in the browser.** Run the branch UI (`OMNIS_WEB_DIR=$(pwd)/web`, no token — see memory "Web UI branch smoke recipe"), open a collection's ⋯ → Edit context with ≥ 3 memories, the drafting assistant open, then General → Memory…, then a `uiConfirm` (delete a memory). Screenshot each in `terracotta` and `terracotta-dark`, fr locale, at 1280×768: footer visible, body scrolls, no clipped text, Tab shows focus rings.
- [ ] **Step 5: Commit** `feat(web): airier collection context and modal dialogs`

### Task 3: Sidebar

**Files:**
- Modify: `web/css/features/sidebar.css`, `web/css/features/collections.css`
- Modify: `web/app.js` — `buildSessionRow`, the collection group header builder in `renderCollectionTree` (＋/⋯ in `.group-actions`), `openAccountMenu`, sidebar search row, bulk-select bar: add `btn-icon` / `btn` / `input` classes.
- Modify: `web/index.html` (`app.js?v=`)
- Test: `web/tests/spacing.test.mjs`

**Interfaces:**
- Consumes: Task 1 classes; `.btn-icon` with `--btn-icon-size: 24px`.

- [ ] **Step 1:** Append `sidebar.css`, `collections.css` to `MIGRATED`; add test `touch sizes unchanged`: parse the `@media (pointer: coarse)` block of `css/features/responsive.css` and assert every `width`/`height`/`min-height` px value in it is ≥ 32 (and the set of selectors/values equals a snapshot literal captured from the current file in this step). Run — Expected: FAIL on sidebar/collections sizes.
- [ ] **Step 2: Implement.** New chat, Search, Import, collection headers, session rows, pinned rows, account button: `min-height: var(--row-h)`, horizontal padding `var(--space-3)`, gap `var(--space-2)`. Session titles `var(--fs-md)`, headers `var(--fs-sm)` weight 600, counts `var(--fs-xs)`. Row actions (⋮, delete, ＋, ⋯, sort, new, search close) become `.btn-icon` (visible 24 px, 32 px hit). Account menu and pinned header use the same row height; account kbd hint `var(--fs-xs)`. Titles keep `white-space: nowrap; overflow: hidden; text-overflow: ellipsis`. Collapsed rail rules keep centring. The `.session-actions` reserve on hover equals the actions' visible width (not the hit area).
- [ ] **Step 3:** `make web-test` — Expected: PASS.
- [ ] **Step 4: Verify.** Screenshots of the expanded sidebar with ≥ 2 collections, a folded group, search active, bulk-select active, account menu open; both themes; plus 390×844 with the drawer open. Click each row icon (⋮ then delete of the same row) and confirm the right action fires.
- [ ] **Step 5: Commit** `feat(web): airier sidebar`

### Task 4: Menus and popovers

**Files:**
- Modify: `web/css/features/folders.css` (`#folder-ctx-menu`, `.folder-ctx-item`, `.folder-ctx-sep` — shared by every context menu and the account menu), `web/css/features/composer.css` (popovers only: `#slash-menu` items/sections, `#attach-menu`, the subtle-ask popover), `web/css/features/messages.css` (`.turn-menu*`), `web/css/features/panes.css` (picker dropdowns `.pane-picker-*`, squad chooser menu)
- Test: `web/tests/spacing.test.mjs`

**Interfaces:**
- Consumes: Task 1 tokens. Menu items: `min-height: var(--row-h)`, padding `0 var(--space-3)`, text `var(--fs-sm)`, section headers `var(--fs-xs)` uppercase allowed (`fs-exempt: section label`), menu panel padding `var(--space-1)`, separator margin `var(--space-1) 0`.

- [ ] **Step 1:** In `spacing.test.mjs` add a per-file selector filter `ONLY` so `composer.css` is checked only for selectors matching `/#slash-menu|attach-menu|subtle-ask-pop/`; append `folders.css`, `composer.css` (filtered), `messages.css` (filter `/turn-menu/`), `panes.css` (filter `/pane-picker|squad-menu|newchat-menu/`). Run — Expected: FAIL.
- [ ] **Step 2: Implement** the values above; picker selects use `.select`; no change to composer inline controls (`#attach-btn`, `#send`, ring, `.subtle-ask-btn`).
- [ ] **Step 3:** `make web-test` — Expected: PASS.
- [ ] **Step 4: Verify.** Screenshots: Files right-click menu, a session ⋮ menu, slash menu with sections, ＋ attach menu, turn ↺ menu, draft picker; both themes. Composer box height identical to before (compare `getBoundingClientRect().height` of `.composer-row` before/after via `javascript_tool`).
- [ ] **Step 5: Commit** `feat(web): airier menus and popovers`

### Task 5: Remaining chat-surface buttons

**Files:**
- Modify: `web/css/features/tools.css`, `env-panel.css`, `context.css`, `notifications.css`, `file-preview.css`, `terminal.css`, `mcp-apps.css`, `editor.css`, `panes.css` (pane toolbar buttons; tab bar height unchanged), `messages.css` (copy buttons, inline download buttons, chips)
- Modify: `web/app.js` where these buttons are created without a class.
- Modify: `web/index.html` (`app.js?v=`)
- Test: `web/tests/spacing.test.mjs`

- [ ] **Step 1:** Append the files to `MIGRATED` (`panes.css` and `messages.css` now unfiltered; tool-block code/log text inside `<pre>` keeps its monospace size via `fs-exempt: code`). Run — Expected: FAIL.
- [ ] **Step 2: Implement.** Text buttons → `.btn`/`.btn-sm` (pane toolbar, tool-block toggles, env-panel card actions, file dock and terminal dock headers, download cards, MCP app consent buttons); icon buttons → `.btn-icon`. Env-panel card rows `min-height: var(--row-h)`, card padding `var(--space-3) var(--space-4)`. Tool summary lines and chips `var(--fs-sm)`.
- [ ] **Step 3:** `make web-test` — Expected: PASS.
- [ ] **Step 4: Verify.** Screenshots: a turn with a tool group unfolded and a delegation, env panel with Environment/Context/Skills/Results/Tasks cards, file preview dock, terminal dock, a download card; both themes; terminal and Monaco render as before.
- [ ] **Step 5: Commit** `feat(web): airier chat-surface controls`

### Task 6: Settings dialog

**Files:**
- Modify: `web/css/settings/shell.css`, `status.css`, `sidebar.css`, `modal.css`, `assistant.css`, `theme.css`, `docs.css` (prose stays), `web/settings/ui.js` (shared field widgets: give buttons/inputs/selects the base classes alongside `sx-*`), `web/settings/*.js` only where a control is built outside `ui.js`
- Modify: `web/index.html` (`?v=` of each changed settings script)
- Test: `web/tests/spacing.test.mjs`, existing `web/tests/settings_*.test.mjs` must still pass

- [ ] **Step 1:** Append the settings partials (except `docs.css`) to `MIGRATED`. Run — Expected: FAIL.
- [ ] **Step 2: Implement.** `.sx-input` and `.sx-*` buttons align on `--control-h`; nav items and list rows `min-height: var(--row-h)`; `.sx-meta`, `.sx-field-hint` → `var(--fs-sm)`; badges `var(--fs-xs)`; page padding `var(--space-6)`; edit block gap `var(--field-gap)`.
- [ ] **Step 3:** `make web-test` — Expected: PASS.
- [ ] **Step 4: Verify.** Screenshots: Overview, Connectors list + an MCP detail page, an agent page (Tools chips, Behaviour selects), Permissions list, Models General page, assistant drawer open; both themes; full-screen at 390 px.
- [ ] **Step 5: Commit** `feat(web): airier settings dialog`

### Task 7: Docs

**Files:**
- Modify: `CLAUDE.md` ("Web UI look (Claude Desktop style)": the tokens, `controls.css`, the opt-in rule, `fs-exempt`/`h-exempt` markers, `spacing.test.mjs`)
- Modify: `internal/features/FEATURES.md` (new `## 2.4 (in development) — Airier interface` section above 2.3, bullet `- **Airier interface** — larger buttons, menus and rows, readable text everywhere, and roomier dialogs (collection context, settings).`)
- Test: `go test ./internal/features/`

- [ ] **Step 1:** Edit both files.
- [ ] **Step 2:** Run `go test ./internal/features/ && make web-test` — Expected: PASS.
- [ ] **Step 3: Commit** `docs: airy UI tokens and what's-new entry`
