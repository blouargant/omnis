# Settings add buttons — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Every Settings list shows its add action as a visible button beside the filter (per tab) and an empty state with explanation + buttons; the ⋯ menu keeps only secondary actions.

**Architecture:** `renderListPage` ([web/settings/ui.js:141](../../../web/settings/ui.js)) gains two options, `primaryActions` and `emptyState`, plus a pure helper `emptyMode` deciding between "empty state", "no match" and nothing. Each section module passes them per tab and trims its `sectionMenu()`.

**Tech Stack:** plain browser JS (no build), node:test (`make web-test`), CSS partials, i18n JSON catalogues + `make i18n`.

**Spec:** [docs/superpowers/specs/2026-12-13-settings-add-buttons-design.md](../specs/2026-12-13-settings-add-buttons-design.md)

## Global Constraints

- Add flows are unchanged: buttons call the same handlers the ⋯ entries call today.
- Reuse the existing label keys (`set.conn.addMcp`, `set.skills.newSkill`, …); new keys only for empty-state texts, `set.list.add` ("Add") and `set.list.noMatch` ("No match").
- Every new key in `web/i18n/en.json` + fr/es/de, then `make i18n` (regenerates `web/i18n/locales.js`).
- Buttons use `.btn` (+ `.btn-primary` on the first action), height `var(--control-h)`; `web/tests/spacing.test.mjs` must stay green.
- Bump the `?v=` of every changed script/CSS tag in `web/index.html`.

## Review Focus

1. A list emptied **by the filter** shows "No match", never the empty state with add buttons.
2. A tab with no items but a non-empty other tab shows that tab's empty state (e.g. Connectors → A2A with only MCP servers).
3. An action with `items` (Connectors "All", Permissions) opens a menu; clicking an item runs it and closes the menu.
4. Automations Events tab when `src.watcher` is false: tab hidden; no "New subscription" button anywhere.
5. Narrow dialog (<820px): buttons wrap under the filter, nothing overflows horizontally.

---

### Task 1: `renderListPage` primary actions + empty state

**Files:**
- Modify: `web/settings/ui.js` (renderListPage, export `emptyMode`)
- Modify: `web/css/settings/shell.css` (`.sx-bar` wrap, `.sx-actions`, `.sx-empty-state`)
- Modify: `web/i18n/{en,fr,es,de}.json` (`set.list.add`, `set.list.noMatch`), `web/index.html` (?v)
- Test: `web/tests/settings_ui.test.mjs`

**Interfaces:**
- Produces: `renderListPage(host, o)` new options
  - `o.primaryActions: Array<{label: string, onClick?: () => void, items?: Array<{label, onClick}>}>` — rendered in a `div.sx-actions` between the filter and ⋯; first gets `btn-primary`; an action with `items` opens `showMenu(button, items)` (the existing ⋯ popover).
  - `o.emptyState: {text: string, actions?: same shape}` — `actions` defaults to `o.primaryActions`. Rendered as `div.sx-empty-state` (text `p` + a `div.sx-actions`).
- Produces: `emptyMode(total: number, shown: number, hasEmptyState: boolean) -> "none" | "empty" | "nomatch"`.

- [ ] **Step 1: Write failing tests** in `settings_ui.test.mjs`:

```js
const { emptyMode } = require("../settings/ui.js");
test("emptyMode: items shown → none", () => assert.equal(emptyMode(3, 2, true), "none"));
test("emptyMode: no items + empty state → empty", () => assert.equal(emptyMode(0, 0, true), "empty"));
test("emptyMode: no items, no empty state → nomatch", () => assert.equal(emptyMode(0, 0, false), "nomatch"));
test("emptyMode: filter hides everything → nomatch", () => assert.equal(emptyMode(4, 0, true), "nomatch"));
```

- [ ] **Step 2:** `node --test web/tests/settings_ui.test.mjs` → FAIL (`emptyMode` not a function).
- [ ] **Step 3: Implement.** `emptyMode` pure, exported on `ui`. In `apply()`, compute `total` (rows) and `shown`; the existing `.sx-empty` note shows only for `"nomatch"` with text `set.list.noMatch` when `total > 0`, else the old `set.list.empty`; `.sx-empty-state` shows only for `"empty"`. When the empty state shows, hide the top `.sx-actions` (avoid duplicate buttons). CSS: `.sx-bar { flex-wrap: wrap }`, `.sx-filter { flex: 1 1 240px }`, `.sx-actions { display: flex; gap: var(--space-2); flex-wrap: wrap }`, `.sx-empty-state { padding: 40px 0; text-align: center; color: var(--text-muted); font-size: var(--fs-sm) }` with its actions centred. Add i18n keys; `make i18n`; bump `ui.js` and `settings.css` `?v=`.
- [ ] **Step 4:** `make web-test` → PASS (i18n_keys + spacing included).
- [ ] **Step 5: Commit** `feat(web): list pages can show add buttons and an empty state`.

### Task 2: Connectors + Skills & commands

**Files:** Modify `web/settings/connectors.js` (`sectionMenu`, `paint`), `web/settings/skills.js` (`sectionMenu`, `paint`), i18n ×4, `web/index.html`.

**Interfaces:** Consumes Task 1 options.

- [ ] **Step 1: Connectors.** `primaryActions` by tab:
  - `all`: `[{label: T("set.list.add"), items: [addMcp, addA2a, importMcp entries]}]`
  - `mcp`: `[addMcp, importMcp]`; `a2a`: `[addA2a]`
  - `emptyState.text`: `set.conn.empty` ("Connect a tool server (MCP) or another agent (A2A).") for all; `set.conn.emptyMcp`, `set.conn.emptyA2a` per tab.
  - `sectionMenu()` keeps only inputs ×2 and JSON ×2.
- [ ] **Step 2: Skills.** `skills` tab: `[newSkill, upload archive (pickArchive)]`, empty `set.skills.emptySkills`; `commands` tab: `[newCommand]`, empty `set.skills.emptyCommands`. `sectionMenu()` keeps only Browse registries.
- [ ] **Step 3:** add keys (en/fr/es/de), `make i18n`, bump `?v=`; `make web-test` → PASS.
- [ ] **Step 4: Commit** `feat(web): visible add buttons on Connectors and Skills`.

### Task 3: Agents, Automations, Models

**Files:** Modify `web/settings/agents.js`, `web/settings/automations.js`, `web/settings/models.js`, i18n ×4, `web/index.html`.

- [ ] **Step 1: Agents.** `agents`: `[addAgent, importAgent]`, empty `set.agents.emptyAgents`; `squads`: `[addSquad]`, empty `set.agents.emptySquads`; `plugins` tab: no actions (tab only exists when plugins exist). ⋯ keeps Fleet settings + JSON.
- [ ] **Step 2: Automations.** `schedules`: `[newSchedule]`, empty `set.auto.emptySchedules`; `loops`: no actions, empty `set.auto.emptyLoops` ("Start a loop from a chat with /loop."); `events`: `[newEvent]` (only reachable when `src.watcher`), empty `set.auto.emptyEvents`. Remove `sectionMenu` entirely (pass no `sectionMenu`).
- [ ] **Step 3: Models.** `providers`: `[addProvider]`, empty `set.models.emptyProviders`; `models`: `[addModel]`, empty `set.models.emptyModels`. ⋯ keeps General + JSON.
- [ ] **Step 4:** keys, `make i18n`, `?v=`; `make web-test` → PASS.
- [ ] **Step 5: Commit** `feat(web): visible add buttons on Agents, Automations, Models`.

### Task 4: Permissions, Hooks, Registries

**Files:** Modify `web/settings/permissions.js`, `web/settings/hooks.js`, `web/settings/registries.js`, i18n ×4, `web/index.html`.

- [ ] **Step 1: Permissions.** `primaryActions: [{label: T("set.perms.addRuleBtn") /* "Add rule" */, items: M.TIERS.map(tier → {label: tierLabel(tier), onClick: go new:rule:tier})}]`; `emptyState` `set.perms.empty`. ⋯ keeps JSON.
- [ ] **Step 2: Hooks.** `[{label: T("set.hooks.addHook"), onClick: go(newRoute)}]`, empty `set.hooks.empty`. ⋯ keeps JSON.
- [ ] **Step 3: Registries.** `[{label: T("set.regs.add"), onClick: go new:registry[:kind]}]`, empty `set.regs.empty`. ⋯ keeps Reindex (omit ⋯ when `!src.reindex`).
- [ ] **Step 4:** keys, `make i18n`, `?v=`; `make web-test` → PASS.
- [ ] **Step 5: Commit** `feat(web): visible add buttons on Permissions, Hooks, Registries`.

### Task 5: Docs + live check

**Files:** Modify `CLAUDE.md` ("Settings dialog": `ui.js` row mentions `primaryActions`/`emptyState`), `internal/features/FEATURES.md` (bullet under `## 2.4 (in development)`: `- **Clearer add buttons in Settings** — every list shows its add action next to the filter, and an empty list says what to add.`), `web/docs` settings page if it describes the ⋯ add flow.

- [ ] **Step 1:** edit docs.
- [ ] **Step 2: Live check** with `OMNIS_WEB_DIR=$(pwd)/web`, no token, in the browser pane: each section, each tab, empty vs filled list, filter-to-zero ("No match"), the two menu buttons, width 375 px. Screenshot Connectors (empty + filled).
- [ ] **Step 3: Commit** `docs: settings add buttons`.
