# Settings redesign — Plan 1: foundation

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace the Settings dialog's shell with the new one — grouped menu by thing configured, Overview first page, list/detail page widgets, global search, a rewritten Preferences section — while every not-yet-ported section keeps working through a bridge to the old `settings.js` renderers.

**Architecture:** New plain-script modules under `web/settings/` (no build step), each an IIFE that attaches to `window.OmnisSettings.<name>`; the pure parts also `module.exports` themselves (the `web/composer-state.js` pattern) so `make web-test` can load them. `web/settings.js` becomes the **legacy** module: it stops owning the dialog and exposes `window.SettingsLegacy.mount(host, id)`; the new shell owns `window.Settings`.

**Tech Stack:** vanilla JS (ES2020, no bundler), CSS partials under `web/css/settings/`, node `--test` for pure modules, i18n JSON + `make i18n`.

**Spec:** `docs/superpowers/specs/2026-12-02-settings-redesign-design.md`

**Later plans (one per step, written when this one is merged into the branch):** 2 Connectors (+ section store, ETag/If-Match, immediate writes, Undo), 3 Agents & squads, 4 Models, 5 Skills & commands, 6 Automations, 7 Permissions + Hooks, 8 Registries + Documentation, 9 delete `settings.js`, docs, FEATURES.md, merge.

## Global Constraints

- No build step; every new script is loaded `defer` from `web/index.html` with a `?v=1` cache-buster, **before** `assets/settings.js`; bump `settings.js`'s `?v=` and `i18n/locales.js`'s `?v=` whenever they change.
- Every user-visible string goes through `tr()` with keys in `web/i18n/{en,fr,es,de}.json`, then `make i18n`. Do not translate tool names, config keys, model ids, `MCP`, `A2A`, `Squad`, `Skills`.
- Tooltips use `data-tip`, never `title`.
- Colours/spacing only from existing tokens (`var(--bg)`, `var(--border)`, `var(--text-muted)`, `--radius-sm/-md`, …); must read correctly in `terracotta` and `terracotta-dark`.
- `window.Settings` keeps exactly: `open, close, isOpen, openSection(id, anchor), prefsReady, saveNotifications, refreshSchedules, refreshMcpAuth, refreshEventSubs` (app.js calls all of them).
- `Ctrl+,`/`Cmd+,` opens Settings; Escape order: nested dialog → open dropdown → assistant drawer → non-empty search → detail page (back to list) → close.
- Phone (< 820px): dialog full-screen, menu as a horizontal scroller.
- Work on branch `feat/settings-redesign` (worktree per superpowers:using-git-worktrees).

## Review Focus

1. **`openSection` with an old id** (`"appearance"`, `"agent"`, `"mcp"`, `"automation"`, `"user-commands"` …) from app.js and the account menu → lands on the right new section (and anchor `appearance-language` still scrolls to Language). Test in Task 1.
2. **Unsaved edits in a bridged legacy section, then switching section or closing** → kept exactly as today (legacy state survives; closing loses nothing), and the Escape chain does not close the dialog while the legacy Monaco/dropdown is open. Test in Task 3.
3. **An Overview source failing or answering 401/404** (no update route on a dev build, no OAuth servers, no embedder) → that row is omitted, the page still renders, no console error. Test in Task 5.
4. **Search with an accent or mixed case** (`"thème"`, `"THEME"`, `"Préf"`) → matches as the user expects (case- and diacritic-insensitive). Test in Task 4.
5. **Theme/locale changed from another browser or by the Helper while the dialog is open** → Preferences reflects the server value on next open, no duplicate reload loop. Test in Task 6.

---

### Task 1: Navigation model + legacy id mapping (pure)

**Files:**
- Create: `web/settings/nav.js`
- Test: `web/tests/settings_nav.test.mjs`

**Interfaces:**
- Produces: `NAV_GROUPS` — array of `{key, items: [{id, icon, legacy: string[]}]}` in this order and grouping:
  - `overview`: `overview` (legacy `[]`)
  - `you`: `preferences` (legacy `[]`)
  - `use`: `connectors` (`["mcp","a2a"]`), `agents` (`["agent"]`), `skills` (`["skills","user-commands"]`), `automations` (`["automation"]`)
  - `admin`: `models` (`["models"]`), `permissions` (`["permissions"]`), `hooks` (`["hooks"]`), `registries` (`["registries"]`)
  - `help`: `documentation` (`["documentation"]`)
- Produces: `resolveSection(id: string): {section: string, legacy: string|null}` — a new id maps to itself (`legacy` = its first legacy id or null); an old id maps to the section listing it (`appearance` → `{section:"preferences", legacy:null}`; `a2a` → `{section:"connectors", legacy:"a2a"}`; `user-commands` → `{section:"skills", legacy:"user-commands"}`); unknown → `{section:"overview", legacy:null}`.
- Produces: `sectionIds(): string[]` (flattened, in menu order).
- Exported as `window.OmnisSettings.nav` and `module.exports`.

- [ ] **Step 1: Write the failing test** — `settings_nav.test.mjs` asserts: `sectionIds()` equals `["overview","preferences","connectors","agents","skills","automations","models","permissions","hooks","registries","documentation"]`; `resolveSection("appearance")` → `{section:"preferences", legacy:null}`; `resolveSection("agent")` → `{section:"agents", legacy:"agent"}`; `resolveSection("a2a")` → `{section:"connectors", legacy:"a2a"}`; `resolveSection("connectors")` → `{section:"connectors", legacy:"mcp"}`; `resolveSection("nope")` → `{section:"overview", legacy:null}`.
- [ ] **Step 2:** Run `node --test web/tests/settings_nav.test.mjs` — FAIL (module missing).
- [ ] **Step 3:** Implement `web/settings/nav.js`.
- [ ] **Step 4:** Run the test — PASS.
- [ ] **Step 5:** Commit `feat(settings): navigation model for the new settings menu`.

### Task 2: Shared page widgets (list, row, detail, toast)

**Files:**
- Create: `web/settings/ui.js`, `web/css/settings/shell.css` (imported in `web/css/settings.css` right after `settings/modal.css`)
- Test: `web/tests/settings_ui.test.mjs`

**Interfaces:**
- Produces (pure, tested): `groupItems(items: Item[], classify: (Item)=>"attention"|"active"|"inactive"): {attention: Item[], active: Item[], inactive: Item[]}` (order kept within a group); `filterItems(items, query: string, fields: string[])` (case- and diacritic-insensitive substring on the listed fields; empty query = all).
- Produces (DOM): 
  - `renderListPage(host, {filterPlaceholder, tabs?: [{id,label}], activeTab?, onTab?, groups: {attention, active, inactive}, renderRow: (item)=>HTMLElement, sectionMenu?: MenuItem[], footerLink?: {label, onClick}})` — filter box + tabs + three titled groups (`set.list.attention` / `set.list.active` / `set.list.inactive`, empty groups hidden, all empty → `set.list.empty`).
  - `rowEl({icon, name, badges: [{text, tone: "neutral"|"warn"|"info"|"error"}], meta, action?: {label, onClick}, menu?: MenuItem[], onOpen?})` — clicking the row (not its button/menu) calls `onOpen`.
  - `detailPage(host, {crumbs: [{label, onClick?}], title, badges, description, blocks: [{title, el}], menu?: MenuItem[]})`.
  - `toast(message, {actionLabel?, onAction?, timeoutMs = 6000})` — one toast at a time, bottom of the dialog.
  - `MenuItem = {label, onClick, danger?: boolean, disabled?: boolean}`; the ⋯ menu reuses the `.folder-ctx-item` / `.folder-ctx-sep` look.
- Exported as `window.OmnisSettings.ui` (pure helpers also via `module.exports`).

- [ ] **Step 1: Write the failing test** — `groupItems` with 4 items (1 attention, 2 active, 1 inactive) keeps input order inside each group; `filterItems([{name:"Thème sombre"},{name:"Langue"}], "THEME", ["name"])` returns the first only; `filterItems(items, "", ["name"])` returns all.
- [ ] **Step 2:** Run `node --test web/tests/settings_ui.test.mjs` — FAIL.
- [ ] **Step 3:** Implement `ui.js` (pure helpers + DOM builders) and `shell.css` styles for `.sx-list`, `.sx-row`, `.sx-badge--{neutral,warn,info,error}`, `.sx-detail`, `.sx-crumbs`, `.sx-toast` matching the approved mockup (rows separated by a hairline, 26px rounded icon tile, badges as small pills, warn = amber pill).
- [ ] **Step 4:** Run the test — PASS. Add the i18n keys `set.list.{attention,active,inactive,empty,filter,more}` and `set.toast.undo` in the four catalogues, `make i18n`.
- [ ] **Step 5:** Commit `feat(settings): list, row, detail and toast widgets`.

### Task 3: New shell + legacy bridge

**Files:**
- Create: `web/settings/shell.js`
- Modify: `web/settings.js` (stop building the modal/nav, stop exporting `window.Settings`, stop registering the Escape/`Ctrl+,` handlers; export `window.SettingsLegacy`), `web/index.html` (script tags), `web/css/settings/modal.css` (menu groups/scroller for the new nav, keep the dialog frame)
- Test: `web/tests/settings_shell.test.mjs` (pure routing part)

**Interfaces:**
- Consumes: `nav.NAV_GROUPS`, `nav.resolveSection`, `ui.detailPage`.
- Produces in `settings.js`: `window.SettingsLegacy = { mount(host: HTMLElement, id: string): Promise<void>, hasUnsaved(): boolean, refreshSchedules, refreshMcpAuth, refreshEventSubs, prefsReady: Promise, saveNotifications(enabled) }`. `mount` builds the old `#settings-panel` (header with Save/Discard + status, Form/Raw toggle, body) **inside `host`** instead of the old modal, sets the active file to `id` and renders it; the old internal nav, tabs strip and assistant are not built. A second `mount` into a new host moves the same panel element (state kept).
- Produces in `shell.js`: `window.Settings` with the exact API of Global Constraints; `openSection(id, anchor)` goes through `resolveSection`; a route is `{section, item?, legacy?}`; `registerSection(id, {render(host, route), title(): string, search?(): SearchEntry[]})` for new sections; a section without a registered renderer is bridged: `SettingsLegacy.mount(host, route.legacy)`, with a small segmented switch above it when the nav item lists several legacy ids (Connectors: MCP | A2A; Skills & commands: Skills | Commands).
- Pure, tested: `nextEscapeAction(state: {nestedDialog, dropdownOpen, drawerOpen, searchText, inDetail}): "nested"|"dropdown"|"drawer"|"clearSearch"|"back"|"close"` in that priority.
- Dialog: reuse `#settings-modal` / `.settings-modal-dialog` / `.settings-modal-head` / `.settings-modal-nav` markup and classes so `modal.css` still applies; nav labels `settings.nav.<id>` and group labels `settings.navGroup.<key>` (new keys: preferences "Preferences", connectors "Connectors", agents "Agents & squads", skills "Skills & commands", automations "Automations", overview "Overview"; groups you/use/admin/help with labels "You", "Use", "Administration", "Help").
- `open()` with no target opens **Overview**; `openSection` reopens a section; the last route is kept in memory while the page lives.

- [ ] **Step 1: Write the failing test** — `nextEscapeAction` returns `"nested"` when a nested dialog is open even if everything else is set; `"back"` when only `inDetail`; `"close"` when nothing is set; `"clearSearch"` before `"back"`.
- [ ] **Step 2:** Run `node --test web/tests/settings_shell.test.mjs` — FAIL.
- [ ] **Step 3:** Implement `shell.js` and the `settings.js` legacy export. Move `prefsReady`/`saveNotifications`/`refreshSchedules`/`refreshMcpAuth`/`refreshEventSubs` behind `window.Settings` by delegating to `SettingsLegacy` (Task 6 moves the prefs ones out). The legacy `beforeunload` guard stays and uses `hasUnsaved()`.
- [ ] **Step 4:** Run the test — PASS; `make web-test` all green.
- [ ] **Step 5: Manual check** (see web-ui smoke recipe: `OMNIS_WEB_DIR=$(pwd)/web`, scratch `OMNIS_HOME`): every menu entry opens; Models/Permissions/Hooks/Agents show the old editor with its Save bar inside the new dialog; edit an agent description, switch to Hooks, back to Agents → edit still there; close and reopen → still there; `Ctrl+,` opens Overview; the account menu's Language entry opens Preferences (after Task 6) — until then it opens the bridged Appearance; app.js's Automation shortcut (`openSection("automation")`) lands on Automations; no console error.
- [ ] **Step 6:** Commit `feat(settings): new settings shell with a bridge to the old editors`.

### Task 4: Global search

**Files:**
- Create: `web/settings/search.js`
- Modify: `web/settings/shell.js` (search box in the menu header shows results instead of filtering the nav)
- Test: `web/tests/settings_search.test.mjs`

**Interfaces:**
- Produces: `SearchEntry = {label: string, path: string[] /* e.g. ["Preferences","Theme"] */, route: {section, item?, anchor?}, keywords?: string[]}`; `searchEntries(entries: SearchEntry[], query: string, limit = 20): SearchEntry[]` — case- and diacritic-insensitive; ranks label prefix > label word-start > label substring > keyword/path substring; ties keep input order.
- Consumes: each registered section's `search()`; menu items always contribute one entry each (their translated label).
- Selecting a result calls `openSection`-equivalent routing to `route`, then scrolls to `#<anchor>` and adds `.sx-flash` for 1.2 s.

- [ ] **Step 1: Write the failing test** — entries `[{label:"Thème"},{label:"Notifications"},{label:"Mode de permission par défaut", keywords:["theme"]}]`: query `"theme"` → `["Thème", "Mode de permission par défaut"]` in that order; `"THÈ"` → `["Thème"]`; `"z"` → `[]`.
- [ ] **Step 2:** Run — FAIL. **Step 3:** Implement. **Step 4:** Run — PASS. i18n `settings.search.{placeholder,empty}`.
- [ ] **Step 5:** Commit `feat(settings): search across settings`.

### Task 5: Overview page

**Files:**
- Create: `web/settings/overview.js`
- Test: `web/tests/settings_overview.test.mjs`

**Interfaces:**
- Produces (pure, tested): `collectAttention(src): AttentionItem[]` where `src = {oauth?, health?, update?, eventSubs?, mcpSkills?, configWarnings?, restartPending?}` holds the raw JSON of each route (`undefined` when the fetch failed) and `AttentionItem = {kind, title, detail, actionLabel, route?: {section, item?}, action?: "update"|"restart"|"retrySub"|"signIn"}`. Rules:
  - `GET /api/mcp/oauth` (`{servers:[{name,url,state}]}`) → one item per server whose `state` is `"needs_auth"` (`kind:"oauth"`, action `signIn`, route connectors);
  - `GET /api/providers/health` → one per provider with `ok:false` (`kind:"provider"`, detail = its `error`, route models);
  - `GET /api/update/status` with `available:true` → one item (`action:"update"`);
  - `GET /api/event-subscriptions` → one per subscription with status `needs_sign_in`, `needs_input` or `error` (route automations);
  - `GET /api/mcp/skills` → one per server with a non-empty `last_error`;
  - `configWarnings` (the `warnings` of `GET /api/config/parsed/agent`) → one per warning (route agents);
  - `restartPending` true → one item (`action:"restart"`).
- Produces (pure): `tiles(src2): Tile[]` from `{agent?, mcp?, a2a?, models?, permissions?, hooks?, oauth?, health?}` parsed configs → `[{section, title, line}]`: agents "N agents · M squads", connectors "N connectors" + " · K to reconnect" when K>0, models "N models" + " · K providers unreachable", security "Mode: <defaultMode> · N hooks". Missing source ⇒ tile omitted.
- Registers section `overview` with the shell. Fetches all sources in parallel; each failure (network, non-2xx) becomes `undefined`. Actions: `signIn` → existing `POST /api/mcp/oauth/:server/start` flow (open the returned path in a new tab, as Settings → MCP does today); `update` → app.js's global `openUpdateDialog()`; `restart` → the legacy restart (`SettingsLegacy.restart()` — export it in this task); `retrySub` → `PATCH /api/event-subscriptions/:id {paused:false}`. Nothing to report ⇒ no attention block.
- Restart-pending flag: read from `localStorage["agent_toolkit_restart_required"]` (the legacy banner's flag).

- [ ] **Step 1: Write the failing test** — `collectAttention` with oauth `{servers:[{name:"aiforge",url:"https://x/mcp",state:"needs_auth"},{name:"gh",url:"https://y",state:"connected"}]}`, health `{providers:[{ref:"scw",ok:false,error:"timeout"}]}`, update `undefined`, eventSubs with one `error` subscription → 3 items in order oauth, provider, subscription; every source `undefined` → `[]`. `tiles` with only `permissions:{permissions:{defaultMode:"acceptEdits"}}` and `hooks:{hooks:{PreToolUse:[{hooks:[{},{}]}]}}` → one security tile "Mode: acceptEdits · 2 hooks".
- [ ] **Step 2:** Run — FAIL. **Step 3:** Implement. **Step 4:** Run — PASS. i18n `set.overview.*` (title, attention kinds' texts, tile lines with `trN` plurals).
- [ ] **Step 5: Manual check** — with an unreachable provider configured in the scratch home, Overview shows it with its error; clicking opens Models; on a `dev` build (no update) no update row and no console error.
- [ ] **Step 6:** Commit `feat(settings): overview page`.

### Task 6: Preferences section (theme, language, suggestions, notifications)

**Files:**
- Create: `web/settings/prefs.js` (theme catalogue + preference core moved out of `settings.js`: `THEMES`, `TIERS`, `DEFAULT_THEME`, `LEGACY_THEME_ALIASES`, `normalizeThemeId`, `getActiveTheme`, `applyTheme`, `saveNotifications`, `savePromptSuggestions`, `syncThemeFromServer`, `prefsReady`), `web/settings/preferences.js` (the page)
- Modify: `web/settings.js` (delete the moved code and `renderAppearance`; use `window.OmnisSettings.prefs`), `web/settings/shell.js` (`window.Settings.prefsReady`/`saveNotifications` from `prefs`), `web/index.html`
- Test: `web/tests/settings_prefs.test.mjs`

**Interfaces:**
- Produces: `window.OmnisSettings.prefs` with the moved functions, same behaviour and same storage keys (`agent_toolkit_theme`, `agent_toolkit_os_notify`, `agent_toolkit_prompt_suggestions`, `PUT /api/preferences` merged).
- Page blocks, in order: Theme (the existing cards by tier/tone, same look), Language (`id="appearance-language"` kept for the account-menu anchor; `I18N.setLocale`), Prompt suggestions (toggle), Desktop notifications (toggle, same grant/blocked-help flow as today via app.js helpers). All apply immediately (they already did).
- `search()` returns entries for Theme, Language, Prompt suggestions, Desktop notifications.
- Pure, tested: `normalizeThemeId("claude-light") === "ivory"`, `normalizeThemeId("") === DEFAULT_THEME`.

- [ ] **Step 1: Write the failing test** for `normalizeThemeId` (as above) and that every `THEMES` id has a `web/css/themes/<id>.css` file (read the directory with `fs`).
- [ ] **Step 2:** Run — FAIL. **Step 3:** Move the code, build the page. **Step 4:** Run — PASS; `make web-test` all green.
- [ ] **Step 5: Manual check** — change theme → applied at once and persisted after reload; change it from a second browser, reopen Settings in the first → shows the new theme, no reload loop; account menu → Language scrolls to the Language block; toggles survive reload.
- [ ] **Step 6:** Commit `feat(settings): Preferences section`.

### Task 7: Settings assistant moved to the new shell

**Files:**
- Create: `web/settings/assistant.js` (moved from `settings.js` "Settings assistant (in-panel Helper chat)" block, behaviour unchanged)
- Modify: `web/settings.js` (delete that block), `web/settings/shell.js`, `web/index.html`

**Interfaces:**
- Produces: `window.OmnisSettings.assistant.attach(bodyEl: HTMLElement, hooks: {context(): string /* section label */, hasUnsaved(): boolean, onChanged(): void})`.
- Consumes: shell passes `context` = current section's translated title, `hasUnsaved` = `SettingsLegacy.hasUnsaved()`, `onChanged` = re-render the current route (for a bridged section: drop the legacy parsed cache for that file and re-mount — export `SettingsLegacy.invalidate(id)` here).
- Keeps: `localStorage["agent_toolkit_settings_session"]`, `window.__omnisSettingsSessionId`, the FAB/drawer DOM and CSS classes, `set.assistant.*` keys. The agent-instruction drafting assistant stays in `settings.js` for now (Plan 3).

- [ ] **Step 1: Manual check before moving** — note what the assistant does today on Models ("which model does coder use?" → answer; "switch theme to github-dark" → theme changes).
- [ ] **Step 2:** Move the code and attach it from the shell.
- [ ] **Step 3: Manual check after** — same two questions give the same results; on a bridged section with unsaved edits, a settings-writing answer shows the "unsaved edits" note instead of refreshing; Escape closes the drawer before the dialog.
- [ ] **Step 4:** Commit `refactor(settings): move the settings assistant to the new shell`.

### Task 8: Docs for the branch state

**Files:**
- Modify: `CLAUDE.md` ("Settings dialog" section: new shell, modules under `web/settings/`, `window.SettingsLegacy` bridge, Overview sources, search; "Account menu" Language → Preferences), `web/docs/04-settings-panel.md` (menu, Overview, Preferences, search).

- [ ] **Step 1:** Update both files to describe what exists after Tasks 1–7 (not later plans).
- [ ] **Step 2:** `make web-test` and `make test` green; `make i18n` reports no missing key.
- [ ] **Step 3:** Commit `docs(settings): new settings shell`.
