# Connector pages: Apply / Reset Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** On a connector's settings page, every setting change goes through one Apply (Reset drops it), and a server that needs an OAuth sign-in says so at the top of its page.

**Architecture:** A new page-level form widget (`OS.ui.pageForm`) in `web/settings/ui.js` builds the field controls and a sticky Apply/Reset bar. The connector page (`web/settings/connectors.js`) places the form's fields in its sections and, on Apply, writes one store save built by pure functions in `web/settings/connectors-model.js`.

**Tech Stack:** plain browser JS (no build), node:test for `make web-test`.

**Spec:** docs/superpowers/specs/2026-12-13-connector-apply-reset-design.md

## Global Constraints

- No build step; changed scripts/CSS get their `?v=` bumped in `web/index.html`.
- Every new UI string is an i18n key in `web/i18n/{en,fr,es,de}.json`, then `make i18n`; `web/tests/i18n_keys.test.mjs` must pass.
- Tooltips use `data-tip`, never `title`.
- Spacing tokens (`--control-h`, `--space-*`, `--fs-*`) per `web/tests/spacing.test.mjs`.
- Actions stay immediate: Connect / Sign out, Skills Sync, environment actions, Duplicate, Delete, Edit as JSON.

## Review Focus

- A repaint (another write, a sign-in finishing) while the form is dirty keeps the draft and the dirty state.
- Apply with a validation error (empty URL on http, empty command on stdio, bad or taken name) writes nothing and shows the error in the bar.
- A rename through Apply routes to the new name without a leave prompt.
- Switching Type in the draft without Apply writes nothing; Reset restores the saved Type and its Connection fields.
- Leaving the page / closing Settings with a dirty form asks first (the dirty set).

---

### Task 1: Pure page edits and sign-in banner rule

**Files:**
- Modify: `web/settings/connectors-model.js`
- Test: `web/tests/settings_connectors_model.test.mjs`

**Interfaces:**
- Produces:
  - `mcpPageValues(server: object, name: string) -> values` — the form's initial values: `{name, type: "http"|"stdio", deferred: "auto"|"on"|"off", apps: "auto"|"off", url, headers: [[k,v]], command, args: string[], env: [[k,v]], auth: "none"|"oauth", client_id, scopes: string[], skills: "auto"|"off"}`.
  - `mcpPageEdit(server, init, values) -> object` — a new server entry: only the keys whose value differs between init and values are written; unknown keys kept.
  - `mcpPageError(values) -> "" | "url" | "command"`.
  - `a2aPageValues(peer, name) -> {name, url, description, squad, session_name, headers, create: boolean}`, `a2aPageEdit(peer, init, values) -> object`.
  - `signInNeeded(server, oauthRows, name) -> boolean`.

- [ ] **Step 1: Write the failing tests** in `settings_connectors_model.test.mjs`:
  - `mcpPageValues` of `{type:"http", url:"u", auth:"oauth", oauth:{client_id:"c", scopes:["a"]}, skills:false, deferred:true}` → `type:"http", auth:"oauth", client_id:"c", scopes:["a"], skills:"off", deferred:"on", apps:"auto"`; of `{command:"x", args:["1"]}` → `type:"stdio"`.
  - `mcpPageEdit` unchanged values → deep-equal copy of the server (unknown key `foo` kept).
  - `deferred` auto→off writes `deferred:false`; on→auto deletes it; `apps` off writes `false`; `skills` off writes `false`.
  - `auth` none→oauth writes `auth:"oauth"`; oauth→none deletes `auth` (keeps `oauth` sub-object).
  - client_id "" → "c" writes `oauth.client_id`; scopes `[" a ",""]` writes `["a"]`; clearing both deletes `oauth`; `oauth.client_secret` kept.
  - headers `[["A","1"],["",""]]` writes `{A:"1"}`; env emptied deletes `env`.
  - type stdio→http writes `type:"http"`; http→stdio deletes `type`, and writes `type:"stdio"` when the entry has a url and no command.
  - `mcpPageError({type:"http", url:" "})` = "url"; `({type:"stdio", command:""})` = "command"; valid → "".
  - `a2aPageEdit` create false→true writes `create:true`, true→false deletes it; description "" deletes it.
  - `signInNeeded({auth:"oauth"}, [{name:"s", state:"needs_auth"}], "s")` true; state "connected" false; no row false; no auth false.

- [ ] **Step 2: Run** `node --test web/tests/settings_connectors_model.test.mjs` — Expected: FAIL (functions not defined).
- [ ] **Step 3: Implement** the six functions in `connectors-model.js` (use the existing `applyEdit`; trim/clean lists and maps like `ui.cleanList`/`cleanMap`; compare init and values with a JSON compare); export them on `api`.
- [ ] **Step 4: Run** the test file — Expected: PASS.
- [ ] **Step 5: Commit** `feat(web): pure connector page edits`.

### Task 2: Page form widget

**Files:**
- Modify: `web/settings/ui.js`, `web/css/settings/shell.css`, `web/i18n/*.json`, `web/i18n/locales.js`, `web/index.html`

**Interfaces:**
- Produces: `OS.ui.pageForm({fields: [{key, label, hint?, kind?, value, options?, placeholder?, showIf?}], onApply: async (values) => res}) -> form` with
  - `form.field(key) -> HTMLElement` (the field's wrap, to place in a section),
  - `form.bar -> HTMLElement` (the Apply/Reset bar: `.sx-form-bar`, buttons `.sx-apply` primary and `.sx-reset`, note `set.form.unsaved`, error line `.sx-edit-error`),
  - `form.values()`, `form.dirty()`, `form.setDraft(values)` (sets controls, keeps initial), `form.onChange(fn)` (after every input).
  - `onApply` returning `{ok:true}` makes the sent values the new initial ones; `{ok:false, reason:"invalid", message}` shows message in the bar; any other result leaves the draft.
- Apply and Reset are disabled while clean or while an Apply is running; the bar is always visible. The form joins the page dirty set (reset = Reset) so `pageDirty`/`confirmLeave` cover it.

- [ ] **Step 1:** Implement `pageForm` reusing `textControl`/`listControl`/`mapControl`/`selectControl`/`toggleControl` and `fieldWrap` (toggle laid out as in `editBlock`). Export on `ui`.
- [ ] **Step 2:** CSS: `.sx-form-bar { position: sticky; bottom: 0; }` on the page background with a top border, flex row, gap `--space-2`, note `--fs-sm` muted; `.sx-apply` accent like `.sx-save`; disabled buttons dimmed. Add a `.sx-banner` warning style (used in Task 3): flex row, `--warn` tones as the existing badges, radius `--radius-sm`, padding `--space-3`.
- [ ] **Step 3:** i18n keys (en/fr/es/de): `set.form.apply` "Apply", `set.form.reset` "Reset", `set.form.unsaved` "Unsaved changes"; run `make i18n`.
- [ ] **Step 4:** Bump `?v=` for ui.js, settings.css, locales.js. Run `make web-test` — Expected: PASS (unused-key check may fail until Task 3 uses the keys: if so, fold Task 2's keys into Task 3's commit).
- [ ] **Step 5: Commit** `feat(web): page form with Apply and Reset`.

### Task 3: Connector pages on the form, sign-in banner

**Files:**
- Modify: `web/settings/connectors.js`, `web/i18n/*.json`, `web/i18n/locales.js`, `web/index.html`, `web/docs/04-settings-panel.md`, `internal/features/FEATURES.md`, `CLAUDE.md`

**Interfaces:**
- Consumes: Task 1's functions (as `M.*`), Task 2's `OS.ui.pageForm`.

- [ ] **Step 1: MCP page.** `paintMcp` builds one form from `M.mcpPageValues(s, name)`: General (type, deferred, apps), Connection (name; url/headers with `showIf: type==="http"`; command/args/env with `showIf: type==="stdio"`), and, for a saved http server, Sign-in (`auth`) with client_id/scopes `showIf: auth==="oauth"` plus a hint line (`set.conn.oauthAfterApply`, shown while draft auth is oauth and saved is not, updated on `form.onChange`) and Skills mode. Environments, the sign-in line, the skills status/Sync stay as they are. `form.bar` is the page's last child.
- [ ] **Step 2: Apply.** `onApply(v)`: `M.mcpPageError(v)` → `invalid(T("set.conn.err.url"|"set.conn.err.command"))`; name check with `nameError`; then one `h.save` setting `m[name] = M.mcpPageEdit(m[name], init, v)` and the rename (reuse `saveEntry`'s rename/route handling: extract its rename part so both use it). After success, when `auth` changed, `refreshDetail()`.
- [ ] **Step 3: A2A page** on the same form (`M.a2aPageValues` / `M.a2aPageEdit`, URL required), the "Create session" toggle as a form field.
- [ ] **Step 4: Repaints.** In `paintDetail`, before repainting an mcp/a2a page whose form is dirty, take `form.values()`; after building the new page call `newForm.setDraft(draft)`. Keep the current page's form in a module variable. The old keep-dirty-blocks logic stays for inputs/JSON pages.
- [ ] **Step 5: Banner.** When `M.signInNeeded(s, src.oauth, name)`, add a `.sx-banner` block first on the page: text `set.conn.signInBanner` ("Sign-in needed — this server uses OAuth.") + a Connect button (same handler as the Authentication line).
- [ ] **Step 6:** i18n `set.conn.signInBanner`, `set.conn.oauthAfterApply` ("After Apply, you will need to sign in."); `make i18n`; bump `?v=` for connectors.js, connectors-model.js, locales.js. Docs: 04-settings-panel.md (Apply/Reset on connector pages, banner); FEATURES.md bullet under the 2.4 section; CLAUDE.md connectors.js row.
- [ ] **Step 7: Verify** `make web-test` PASS; live in the browser (server with `OMNIS_WEB_DIR`): change Load tools → Apply enabled, nothing written until Apply; Reset restores; Sign-in → OAuth shows the hint, Apply shows the banner with Connect; empty URL → error in the bar, nothing written; rename via Apply routes to the new name; dirty form + Escape asks.
- [ ] **Step 8: Commit** `feat(web): Apply/Reset on connector pages, sign-in banner`.
