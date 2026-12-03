# Settings redesign — Plan 9: Cleanup and merge

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Finish the Settings redesign and make the branch ready to merge into `develop`:
- bring `develop`'s three new commits into the branch, and keep one way of linking a skill to an agent;
- move the restart banner and the "sessions draining" pill out of the legacy file into the new shell;
- delete `web/settings.js` and the bridge code that mounted its editors;
- remove the CSS and the i18n keys nothing uses any more, with a test that keeps the i18n catalogue honest;
- prove, for every config section, that opening Settings and saving without a change writes nothing;
- fix the three known defects worth fixing before merge;
- bring CLAUDE.md, the user docs and FEATURES.md up to date.

The merge into `develop` itself is **not** a task. It is offered to the user at the end through superpowers:finishing-a-development-branch, as for every branch.

**Architecture:** No new feature.
- **Banner.** The new module `web/settings/restart.js` owns the restart banner, the restart overlay and the draining-generation pill.
  - Every write of a rewritten section reloads the configuration by itself, so the legacy banner's "Reload" mode is gone. Only the "Restart required" mode remains, armed by an embedder change.
  - `web/settings/shell.js` loses its bridge to `window.SettingsLegacy`; `nav.js` keeps resolving every old id.
- **Skill links.** The two writers become one: the web route in `server/skills_links.go` (this branch) calls `configedit.LinkAgentSkill` / `UnlinkAgentSkill` (from `develop`) inside its existing lock and transaction.

**Tech Stack:** Go 1.26 (`go test`), vanilla JS (ES2020, no bundler), node `--test`, i18n JSON + `make i18n`.

**Spec:** `docs/superpowers/specs/2026-12-02-settings-redesign-design.md`. Relevant parts:
- "Delivery": merge when every section is ported and `settings.js` is gone; update `web/docs/04-settings-panel.md`, CLAUDE.md and FEATURES.md;
- "Anti-goals": losing config on save, a no-op that writes;
- "Architecture (client)": the round-trip test per section.

**State at the start** (branch `feat/settings-redesign`, tip `e589210`):
- Every section is rewritten. `web/settings.js` (10 351 lines) is unreachable except through:
  - `window.SettingsLegacy`, used by `shell.js` (`mount`, `hasUnsaved`, `invalidate`, `onDialogToggle`, `refreshSchedules`/`refreshMcpAuth`/`refreshEventSubs` fallbacks, `requireRestart` → `showRestartBanner`);
  - `overview.js` (`restart`);
  - `store.js` (`invalidate`);
  - its `DOMContentLoaded` hook, which shows a pending banner and the generation pill.
- `develop` (tip `8283ce3`) has three commits the branch lacks. Merge base: `888efc1`.
  - `c756269`: a one-line move inside `web/settings.js`. The file is deleted here, so the deletion wins.
  - `c59008b`: `configedit.LinkAgentSkill` / `UnlinkAgentSkill` for the Helper's `link_skill_to_agent` tool, and a CLAUDE.md section.
  - `8283ce3`: the merge commit.

## Global Constraints

- **Plan-1–8 constraints hold.**
  - No build step; scripts `defer` with `?v=`. Bump the `?v=` of every changed script and stylesheet, and of `i18n/locales.js`.
  - Every visible string goes through `tr()`; `make i18n` after JSON edits.
  - Tooltips use `data-tip`; CSS uses tokens only.
- **No user-visible behaviour change** apart from:
  - Task 2's banner: Restart mode only, same texts;
  - Task 6's three fixes.

  Every old `openSection` id (`agent`, `squads`, `plugins`, `mcp`, `a2a`, `models`, `skills`, `user-commands`, `automation`, `permissions`, `hooks`, `registries`, `documentation`, `appearance`, `preferences`) still lands where it lands today.
- **A no-op writes nothing.** For every section, GET then PUT of the same data leaves every config file byte-identical and creates none.
- **Never `--force`, never rewrite history, never push.** Merging `develop` into the branch is a normal merge commit in this worktree.
- Work on `feat/settings-redesign` in its worktree.

## Review Focus

1. **A user opens a section from the account menu or a deep link.** Every `openSection` call site in `web/app.js` (`preferences`, `preferences` + `appearance-language`, `documentation`, `automation`) and every old id lands on the right page after the bridge is gone, with no console error. Tests: Task 3 (`resolveSection` for every old id). Browser check: Task 3.
2. **An embedder change, then the dialog is closed and the page reloaded.** The "Restart required" banner is still there. Restart clears it; × hides it until the next embedder change. A stale "reload" flag left by an older build shows nothing. Tests: Task 2. Browser check: Task 2.
3. **Linking a skill from Settings and from the Helper gives the same file.**
   - Linking to an agent with no `skills` list (it already sees every skill) is refused the same way on both paths.
   - Unlinking a skill that would empty a list is refused.

   Tests: Task 1.
4. **A no-op save in any section.** Opening every page of every section and saving nothing writes no file. Tests: Task 5.
5. **A key used through a computed name** (e.g. `tr("set.perms.tier." + tier)`) is never removed as unused. Test: Task 4 (the i18n guard knows the dynamic prefixes).

---

### Task 1: Merge `develop` and keep one skill-link writer

**Files:**
- Merge: `develop` into `feat/settings-redesign`.
  - On `web/settings.js`, take develop's version for now: Task 3 deletes the file.
  - On CLAUDE.md, keep both texts, then fix them in Step 4.
- Modify: `server/skills_links.go`. Its link, unlink and force-delete unlink paths call `configedit.LinkAgentSkill` / `UnlinkAgentSkill`, keeping its `sectionLock("agent")`, its `configTxn` and its HTTP contract.
- Modify: `internal/configedit/agent_skills.go`, only if the two semantics differ (see Step 2).
- Test: the existing tests of both sides (`server/skills_links*_test.go`, `internal/configedit/agent_skills_test.go`), plus `TestSettingsAndHelperLinkWriteSameOverlay` in `server/skills_links_test.go`.

**Interfaces:**
- Consumes: develop's `configedit.LinkAgentSkill(name, skill string) (...)` and `UnlinkAgentSkill(...)`. Read their exact signatures and errors after the merge.
- Produces: one writer of skill links. The web route's error codes are unchanged: `SKILLS_WOULD_BE_EMPTY` stays 409. Linking to an agent with no `skills` list maps to a 409 with a code naming the case (`ALL_SKILLS`). Both surfaces refuse that case: develop already refuses it, and the branch adopts it.

- [ ] **Step 1: Merge.** Run `git merge develop` in the worktree and resolve as above. Then run `make test` and `make web-test`; both pass before any other change.
- [ ] **Step 2: Compare the two semantics** (link to an all-skills agent, unlink to empty, layer targeted, plugin base, `instruction.md` never written). Write down every difference in the report, with the ruling: develop's rule wins unless the branch's rule is the one a test of plan 5 pins.
- [ ] **Step 3: Write `TestSettingsAndHelperLinkWriteSameOverlay`.** Link the same skill to the same shipped agent once through the web route and once through `configedit.LinkAgentSkill` (fresh temp homes); the user-layer `agent.json` bytes are identical. Run it; it fails while the route has its own writer. Then route the web paths through configedit and run it again; it passes.
- [ ] **Step 4: CLAUDE.md.** The "Skills & commands server side" bullet ("Known gap: the Helper's `link_skill_to_agent` still uses `internal/registries/link.go`") and develop's new section now describe one writer; remove the stale sentence.
- [ ] **Step 5: Run `make test` and `make web-test`; commit** (`refactor(skills): one writer for skill links`).

---

### Task 2: Restart banner and generation pill in the shell

**Files:**
- Create: `web/settings/restart.js` (exports on `window.OmnisSettings.restart` and `module.exports`).
- Modify:
  - `web/settings/shell.js`: `requireRestart` and `placeBanner` call it; the dialog's open and close move the banner.
  - `web/settings/overview.js`: the restart action calls `OS.restart.restartServer()`.
  - `web/settings/store.js`: its `afterWrite` keeps calling `OS.shell.requireRestart()`.
  - `web/index.html`: the script tag; the CSS moves with Task 4.
- Test: `web/tests/settings_restart.test.mjs`

**Interfaces (Produces):**
- Storage keys, kept verbatim so a pending restart survives the upgrade:
  - `RESTART_REQUIRED_FLAG = "agent_toolkit_restart_required"`
  - `DISMISS_FLAG = "agent_toolkit_restart_dismissed"`
  - The legacy `"agent_toolkit_needs_restart"` (reload mode) is removed from storage at boot and never read.
- `bannerState(storage) -> {show: boolean}`: show when the required flag is `"1"` and the dismiss flag is not.
- `requireRestart(storage)`: sets the required flag, clears the dismiss flag, shows the banner.
- `dismiss(storage)`
- `restartServer()`, in the browser only:
  1. confirm (reuse `set.restart.confirm`);
  2. overlay;
  3. `POST /api/server/restart`;
  4. clear both flags;
  5. poll `/api/health` every 750 ms for at most 30 s, then reload the page; on failure, hide the overlay and toast the error.
- `refreshGenerationPill()`: same behaviour as the legacy one (`/api/config/status`, `set.pill.gen`, 5 s polling while any session drains).
- Banner placement: the top of `.settings-modal-page` while the dialog is open, else the top of `#chat-area`, as the legacy `placeBanner`. Texts reuse `set.banner.restartText`, `set.banner.restartBtn`, `set.banner.dismiss`.
- On `DOMContentLoaded`: show a pending banner and refresh the pill.

- [ ] **Step 1: Write the failing tests** of `bannerState` / `requireRestart` / `dismiss` on a fake storage:
  - arm ⇒ show;
  - dismiss ⇒ hidden;
  - arm again ⇒ shown;
  - the legacy reload key alone ⇒ hidden, and the boot cleanup removes it.
- [ ] **Step 2: Run; they fail.**
- [ ] **Step 3: Implement; rewire `shell.js`, `overview.js` and `store.js`.**
- [ ] **Step 4: Run `make web-test`; pass. Browser check** on a throwaway server (setup as in plans 7–8): change the embedder model in Models ⇒ the banner shows; close the dialog ⇒ it moves above the chat; reload ⇒ still there; × ⇒ gone; Restart ⇒ the overlay, then the page comes back without the banner.
- [ ] **Step 5: Commit** (`feat(settings): restart banner lives in the shell`).

---

### Task 3: Remove the bridge and `web/settings.js`

**Files:**
- Delete: `web/settings.js`.
- Modify:
  - `web/settings/shell.js`: drop everything that only serves a bridged section:
    - `L()`;
    - the `legacy` route field and `lastLegacy`;
    - the editor switch (`.settings-page-switch`, now always empty);
    - `is-bridged`;
    - the `onDialogToggle` and `hasUnsaved` calls;
    - the `refresh*` fallbacks.
  - `web/settings/nav.js`: replace each item's `legacy` array by a flat alias table, so `resolveSection(id)` returns `{section, tab?}` for every old id (the result's `legacy` field goes away).
  - `web/settings/store.js`: drop the `invalidate` call.
  - `web/index.html`: drop the `settings.js` script tag.
  - `web/tests/settings_nav.test.mjs`, `web/tests/settings_shell.test.mjs`: follow the new shapes.
- Test: `web/tests/settings_nav.test.mjs` gains one assertion per old id from the Global Constraints.

**Interfaces:**
- `resolveSection(id) -> {section, tab?}`. Unknown id ⇒ `{section: "overview"}`.
- `window.Settings` keeps exactly `open`, `close`, `isOpen`, `openSection`, `prefsReady`, `saveNotifications`, `refreshSchedules`, `refreshMcpAuth`, `refreshEventSubs`. The last three call the section's refresh when it is on screen, and do nothing otherwise.

- [ ] **Step 1: Write the nav assertions** for every old id. Run them on the current code to record today's targets; the new shape must give the same section and tab.
- [ ] **Step 2: Delete and rewire.** `grep -rn "SettingsLegacy\|settings\.js\|legacy" web/` must find no live reference. Comments and the plan docs may still say "legacy".
- [ ] **Step 3: Run `make web-test`; pass.**
- [ ] **Step 4: Browser check.**
  - Open every section and one detail page of each, plus the account-menu entries (Settings, Preferences, Language, Documentation) and the `/schedule` deep link (`openSection("automation")`).
  - The console shows no error.
  - The Overview loads, and Ctrl+, opens Settings.
- [ ] **Step 5: Commit** (`refactor(settings): remove the legacy editors`).

---

### Task 4: Dead CSS and i18n keys, with a lasting guard

**Files:**
- Modify:
  - `web/css/settings.css`: drop the `@import` of every partial whose rules nothing uses any more.
  - Partials still imported: drop their dead rules.
  - Move the banner, overlay and pill rules that Task 2 uses into `web/css/settings/shell.css` if they lived in a dropped partial.
  - `web/i18n/{en,fr,es,de}.json`: remove unused keys, then `make i18n`.
- Delete: each partial left with no live rule.
- Create: `web/tests/i18n_keys.test.mjs`.

**Interfaces (Produces):** `i18n_keys.test.mjs` scans the web sources: `web/*.js`, `web/settings/*.js`, `web/index.html`, excluding `web/i18n/locales.js` and the vendored libraries.
- **Static keys.** It collects the literal arguments of `tr(`, `trN(`, `T(`, `TN(` and of `data-i18n*` attributes.
- **Dynamic keys.** `DYNAMIC_PREFIXES` is an explicit array, one entry per computed key family found in the sources (e.g. `set.perms.tier.`, `set.reg.kind.`, `set.docs.page.`, `hook.hint.`, `tool.desc.`, `settings.menu.`, `settings.nav.`). Each entry has a comment naming the file that builds it.
- **Assertions:**
  - every static key used exists in `en.json`;
  - every `en.json` key is used, statically or under a dynamic prefix;
  - `fr`, `es` and `de` have exactly the keys of `en`.
- `.one` / `.other` plural suffixes count as their base key.

- [ ] **Step 1: Write the test; run it; record the unused keys and missing keys it finds.**
- [ ] **Step 2: Remove the unused keys** in the four locales; fix any missing key by adding it (real translations), never by an allowlist. `make i18n`.
- [ ] **Step 3: Audit CSS.** For each partial imported by `settings.css`, list its class and id selectors and grep them in `web/*.js`, `web/settings/*.js`, `web/index.html`. A selector found nowhere is dead. List per partial what was kept and why.
- [ ] **Step 4: Run `make web-test`; pass. Browser check:** every section and the chat UI look unchanged in `terracotta` and `terracotta-dark` (screenshots before and after of Overview, Agents, Models, Permissions, Registries, Documentation).
- [ ] **Step 5: Commit** (`chore(settings): drop unused CSS and i18n keys; guard the catalogue`).

---

### Task 5: No-op round trip for every section (Go)

**Files:**
- Test: `server/config_noop_roundtrip_test.go`

**Interfaces:**
- Consumes: the parsed GET/PUT routes. The sections are `agent`, `models`, `mcp`, `a2a`, `permissions`, `hooks`, plus `remote_registries.json` through `/api/registries`.

- [ ] **Step 1: Write `TestEverySectionNoOpRoundTripWritesNothing`.**
  - **Setup:** the shipped `config/` + `registry/` as the system layer, an empty user home.
  - **For each section:** GET `/api/config/parsed/<name>`, then PUT its `data` back with the returned `If-Match`.
  - **Assert:** every file under the user home is unchanged, with no new file; the user home walk is byte-compared before and after.
  - **Registries:** list `/api/registries`, then PUT one registry with its own fields and no token. The file bytes are unchanged.
  - Then repeat the agent case with a user layer holding one agent overlay: still no write.
- [ ] **Step 2: Run it.** A failure is a real defect: fix it in the handler, the smallest change, in the same task, and say so in the report.
- [ ] **Step 3: Run `make test`; pass. Commit** (`test(settings): a no-op save writes nothing, every section`).

---

### Task 6: Three fixes before merge

**Files:**
- Modify:
  - `web/settings/store.js`: `save`/`change` accept `{quietError: true}`; the store then returns the error without its own error toast.
  - Use `quietError` from every caller that already shows the error inline (`reason:"invalid"`): `permissions.js`, `hooks.js`, `models.js`, `connectors.js`, `agents.js`, `agents-pages.js`. `registries.js` and `skills.js` use their own routes and are unchanged.
  - `web/settings/connectors.js`: the JSON pages (`json:mcp`, `json:a2a`, `json:<kind>:<name>`) ask the credential confirm, as the Models JSON page does, when the save changes a server's `env` or `headers` values or an `oauth.client_secret`.
  - `web/app.js` (provider-health modal): its `models.json` save goes through `OS.store.default.section("models").save(...)`. That gives If-Match, the restart flag and Undo, instead of the raw GET/PUT without If-Match. A 409 shows the store's conflict message in the modal.
- Test: `web/tests/settings_store.test.mjs` (`quietError` suppresses the notify and still resolves `{ok:false, …}`); `web/tests/settings_connectors_model.test.mjs` (a pure `credentialsChanged(before, after)` exported from `connectors-model.js`: true for an `env`/`headers` value or `oauth.client_secret` change, false for a description change).

- [ ] **Step 1: Write the failing tests; run; they fail.**
- [ ] **Step 2: Implement.**
- [ ] **Step 3: Run `make web-test`; pass. Browser check:**
  - a bad permission rule shows its message once, inline only;
  - editing an MCP server's `env` in its JSON page asks first;
  - the provider-health modal saves a base URL, the Models section shows it, and Undo restores it.
- [ ] **Step 4: Commit** (`fix(settings): one error message, credential confirm, provider modal via the store`).

---

### Task 7: Documentation and release notes

**Files:**
- Modify:
  - **CLAUDE.md.** Sweep every mention of `web/settings.js` (24 lines today) and of `SettingsLegacy`. Each one is repointed to the module that now holds the behaviour, or dropped when the behaviour is gone.
    - Examples: `renderAgentTeamBlock`, `renderPermissionsForm`, `renderHooksForm`, `renderRegistriesHub`, `renderSkillBlockContent`, the Settings assistant's `SettingsLegacy.invalidate`.
    - The "Settings dialog" section loses the bridge paragraph and the `settings.js` module-table row, and gains `restart.js`.
    - The "GOTCHA" paragraphs about the legacy client (e.g. the `skills: []` materialisation in `web/settings.js`) keep their lesson, pointing at the server-side guard that remains.
  - **`web/docs/04-settings-panel.md`.** One pass over the whole page, so it describes the dialog as it is: sections, list pages, detail pages, saving and Undo, conflicts, Restart banner. No mention of Form/Raw toggles or Save/Discard bars.
  - **`internal/features/FEATURES.md`**, under `## 2.3 (in development)`, three bullets, user-facing and in English:
    - **Redesigned Settings** — one page per thing you configure, an Overview of what needs attention, search, changes applied at once with Undo.
    - **Removed rules and hooks really stop** — a permission rule or hook removed in Settings no longer keeps applying; a removal made with an older version takes effect after the upgrade.
    - **Shipped hooks can be edited** — editing a shipped hook replaces it instead of running it twice.
- Test: `internal/features/features_test.go` already parses the file; run it.

- [ ] **Step 1: Edit the three files.** `grep -n "settings\.js\|SettingsLegacy" CLAUDE.md` returns nothing, or only historical mentions in "measured"/report notes.
- [ ] **Step 2: Run `go test ./internal/features` and `make web-test`; pass.**
- [ ] **Step 3: Commit** (`docs: Settings redesign — CLAUDE.md, user docs, FEATURES`).
