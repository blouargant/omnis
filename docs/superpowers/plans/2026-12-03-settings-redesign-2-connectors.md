# Settings redesign — Plan 2: Connectors (+ section store, ETag, immediate writes, Undo)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace the bridged MCP and A2A editors with a rewritten **Connectors** section (one list of MCP servers + A2A peers, a detail page per item), and build the saving machinery every later section reuses: a per-section store with ETag conflict detection, immediate writes grouped in bursts, hot-reload and Undo.

**Architecture:** Two small server additions (an `ETag` on the parsed-config GET honoured by `If-Match` on the PUT; a process-wide `GET /api/mcp/status`). On the client, new plain-script modules under `web/settings/` in the plan-1 pattern (IIFE on `window.OmnisSettings.<name>`, pure parts also `module.exports`ed): `store.js` (load / write queue / bursts / conflict / Undo), field widgets and a leave guard added to `ui.js`, `connectors-model.js` (pure: items, grouping, import merge, rename) and `connectors.js` (the section). The legacy MCP/A2A renderers stay in `settings.js` unused until plan 9 deletes the file.

**Tech Stack:** Go (gin) for the two routes; vanilla JS (ES2020, no bundler); CSS in `web/css/settings/shell.css`; node `--test`; i18n JSON + `make i18n`.

**Spec:** `docs/superpowers/specs/2026-12-02-settings-redesign-design.md` (sections "Saving", "Server", "List page anatomy", "Detail page").

**Builds on plan 1** (`docs/superpowers/plans/2026-12-02-settings-redesign-1-foundation.md`, done on `feat/settings-redesign`): `OS.nav`, `OS.ui` (`groupItems`, `filterItems`, `renderListPage`, `rowEl`, `detailPage`, `toast`, ⋯ menus), `OS.shell` (`registerSection(id, {render(host, route), title(), search?()})`, `go(route, anchor)` → seq, routes `{section, item?, legacy?}`), `OS.search`, `OS.overview`, the assistant. Globals from app.js: `apiFetch(path, opts)`, `uiConfirm({title, message, confirmText, cancelText, danger})`, `uiPrompt({title, label, value, placeholder, confirmText})`, `window.mcpOAuthConnect(server)`, `window.mcpOAuthSignOut(server)`, `window.skillsStatusLine(row, {tr, locale})`. Legacy: `window.SettingsLegacy.invalidate(id)`.

## Global Constraints

- All plan-1 constraints hold: no build step, scripts `defer` in `web/index.html` with `?v=` (new ones `?v=1`, placed before `assets/settings.js`; bump any changed script's and `i18n/locales.js`'s `?v=`); every string via `tr()` in `web/i18n/{en,fr,es,de}.json` + `make i18n`; untranslated: `MCP`, `A2A`, `OAuth`, `stdio`, `http`, config keys, server names; `data-tip`, never `title`; CSS tokens only, readable in `terracotta` and `terracotta-dark`; phone < 820px full-screen.
- **Round trip:** a write sends the section document as loaded with only the touched keys changed. Never add a key the user did not set: no `args: []`, `env: {}`, `headers: {}`, `inputs: []`, `oauth: {}`. Unknown keys and `deferred`, `read_only`, `requires`, `skills`, `apps`, `auth`, `oauth`, `type` survive untouched. A visit with no change writes nothing.
- **Saving rules (spec "Saving"):** selects/toggles write immediately; changes to the same section within **600 ms** are one write, one `POST /api/config/reload`, one toast "Saved · Undo". Text, list and key/value fields keep a Save / Cancel pair. One write in flight per store; the next waits. Undo re-sends the document as it was before the change with `If-Match` = the ETag of the write it undoes; it never calls `/api/settings/rollback`.
- **Conflicts:** every PUT carries `If-Match: <etag of the loaded version>`; a 409 writes nothing and shows "Changed elsewhere" with a **Reload section** action.
- After every successful write of `mcp` or `a2a`, call `window.SettingsLegacy.invalidate("mcp"|"a2a")` (the bridged Agents editor reads them).
- Item routes are kind-prefixed: `mcp:<name>`, `a2a:<name>`, `inputs:mcp`, `inputs:a2a`.
- Work on `feat/settings-redesign` in its worktree.

## Review Focus

1. **A visit that changes nothing** (open the list, open an MCP server with no `args`/`env`/`headers`, open its blocks, go back) → no PUT is sent; editing one field of that server writes a document whose only difference is that field. Tests in Task 3 (`diffDoc`), Task 7 (`applyMcpEdit`) and Task 7's browser check.
2. **Two selects changed within 600 ms** (Load tools then Apps) → one PUT, one reload, one toast; Undo restores both. Test in Task 3.
3. **The section changed elsewhere** (`omnis mcp add`, the Helper's `update_config`) between load and write → 409, file unchanged, "Changed elsewhere · Reload section". Same for an Undo after such a change. Tests in Tasks 1 and 3.
4. **Leaving a detail page with unsaved text** (Escape, breadcrumb, another menu item, closing the dialog) → asks Keep editing / Discard; Keep editing stays on the page with the text. Test in Task 4.
5. **An MCP server and an A2A peer with the same name** → two rows, two distinct detail routes, the right one opens. Test in Task 5.

---

### Task 1: ETag on the parsed-config routes

**Files:**
- Create: `server/config_etag.go`, `server/config_etag_test.go`
- Modify: `server/config.go` (GET/PUT `/config/parsed/:name`)

**Interfaces:**
- Produces: `parsedView(files *configFiles, name string) (data any, warnings []string, status int, err error)` — the body of today's GET handler (merged authored section; the `agent` branch with its runtime enrichment and its 400 on a resolve failure), moved out unchanged. `status` is 0 on success.
- Produces: `sectionETag(data any) string` — `"` + first 32 hex chars of sha256(`json.Marshal(data)`) + `"` (map keys are sorted by `encoding/json`, so it is deterministic).
- Produces: `ifMatchMatches(header, etag string) bool` — strips `W/` and surrounding quotes on both sides; an empty header means "no check" (returns true).
- GET: sets the `ETag` response header and adds `"etag"` to the JSON body.
- PUT: when `If-Match` is present, recompute `parsedView` + `sectionETag` **before writing anything** (before the agent fan-out); mismatch → `409 {"error":"changed elsewhere","etag":<current>}` with nothing written. After a successful write, respond with the new `"etag"` (recomputed) in the body and header. The existing `mtime` check stays.

- [ ] **Step 1: Write the failing tests** in `config_etag_test.go`, with the `seedConfigFile` / `newTestEngine` / `editorFiles` / `do` harness of `server/config_hooks_test.go`:
  - `TestParsedGetHasETag`: seed `mcp_config.json` `{"servers":{"a":{"command":"x"}}}`; GET `/api/config/parsed/mcp` → header `ETag` non-empty, equals body `etag`.
  - `TestParsedPutIfMatch`: GET, PUT the same data with `If-Match` = that ETag → 200 with an `etag`; PUT again with the **old** ETag after changing `command` to `y` → 409, and a GET shows `command` still as written by the first PUT.
  - `TestParsedPutWithoutIfMatch`: PUT with no header → 200 (today's behaviour).
  - `TestParsedETagStableAcrossNoOp`: two GETs with no write in between → equal ETags.
  - `TestConnectorsRoundTripKeepsKeys`: seed an MCP server carrying `type`, `url`, `headers`, `deferred:false`, `read_only:true`, `requires:[{"command":"uvx","install":"pipx install uv"}]`, `skills:false`, `apps:false`, `auth:"oauth"`, `oauth:{"client_id":"c","scopes":["s"]}`, `x_unknown:1`, plus `inputs:[{"id":"tok","type":"promptString","password":true}]`; GET then PUT `data` verbatim with `If-Match` → GET again: `data` deep-equals the first GET's. Same for `a2a_config.json` with `url`, `description`, `headers`, `squad`, `session_name`, `create:true`.
- [ ] **Step 2:** `go test ./server -run 'TestParsed|TestConnectorsRoundTrip'` — FAIL.
- [ ] **Step 3:** Implement: extract `parsedView`, add `config_etag.go`, wire GET and PUT.
- [ ] **Step 4:** `go test ./server` — PASS (all existing config tests too).
- [ ] **Step 5:** Commit `feat(server): ETag and If-Match on the parsed config routes`.

### Task 2: `GET /api/mcp/status` (every configured server)

**Files:**
- Modify: `server/mcp_status.go`, `server/server.go` (register in the `auth` group beside `/sessions/:id/mcp`)
- Test: `server/mcp_status_test.go` (create or extend)

**Interfaces:**
- Produces: `handleMCPStatus(d serverDeps) gin.HandlerFunc` → `200 {"servers": [mcpServerView]}` for **every server of the merged `mcp_config.json`** (sorted by name), joined with `pool.Status()` and `pool.OAuthState(name, requestLogin(c))` through the existing `mcpStatusView`. Never connects. No manager/pool ⇒ every server `idle`. Route: `GET /api/mcp/status` (static segment beside `/mcp/:server/…`, like `/mcp/oauth`).

- [ ] **Step 1: Failing test** `TestMCPStatusListsConfiguredServers`: seed two servers `b`, `a`; GET `/api/mcp/status` → names `["a","b"]`, both `state:"idle"`.
- [ ] **Step 2:** Run — FAIL (404).
- [ ] **Step 3:** Implement and register.
- [ ] **Step 4:** `go test ./server` — PASS.
- [ ] **Step 5:** Commit `feat(server): process-wide MCP server status route`.

### Task 3: Section store (load, bursts, write queue, conflict, Undo)

**Files:**
- Create: `web/settings/store.js`
- Test: `web/tests/settings_store.test.mjs`

**Interfaces:**
- Produces: `createStore(deps)` where `deps = {fetchJSON(path, opts) → Promise<{status, body, headers}>, reload() → Promise, confirm(opts) → Promise<boolean>, notify(event), setTimeout, clearTimeout, burstMs = 600}`; `notify` receives `{type: "saved"|"conflict"|"error"|"undone", section, message?, undo?: () => Promise}`.
- Produces (pure): `diffDoc(a, b) → boolean` — deep inequality where a key holding `undefined` counts as absent (the store's no-op check; `ui.js` reuses it).
- Produces: `store.section(name)` → handle (one per name, cached):
  - `load({force}?) → Promise<doc>` — `GET /api/config/parsed/<name>`; keeps `doc` (the `data`), `etag`, `warnings`. Cached unless `force`.
  - `doc()` — a deep copy of the loaded document (renders mutate copies, never the store's).
  - `change(mutate: (draft) => void, {confirm?: {title, message}}?) → Promise<Result>` — applies `mutate` to the pending draft; starts/extends the burst timer; resolves when the grouped write finishes. `confirm` (sensitive change) asks before the group is written; a refusal drops the whole group.
  - `save(mutate, {confirm?}?) → Promise<Result>` — same, written at once (no burst wait); used by Save buttons.
  - `onChange(cb)` — called with the new doc after a write, an Undo, or a forced reload.
  - `Result = {ok: true} | {ok: false, reason: "conflict"|"error"|"cancelled", message?}`.
- Write: `PUT /api/config/parsed/<name>` with body `{data}` and header `If-Match: <etag>`; on 200 take the new `etag`, set `doc`, call `deps.reload()`, `notify({type:"saved", undo})`. `undo()` PUTs the pre-group document with `If-Match` = the etag returned by that write, reloads, `notify({type:"undone"})`; a 409 there is a conflict like any other. On 409 → `notify({type:"conflict"})`, pending draft dropped, `doc` unchanged. Other errors → `notify({type:"error", message})`.
- Writes of one store are serialised: a group whose timer fires while a write is in flight waits for it, then is written against the newer etag.
- A group whose result deep-equals the loaded doc sends nothing and resolves `{ok: true}`.
- Exported as `window.OmnisSettings.store` (`createStore`) plus a default instance `OS.store.default` wired to `apiFetch`, `POST /api/config/reload`, `uiConfirm`, and a notifier that shows `OS.ui.toast` (`set.store.saved` + `set.toast.undo`; `set.store.conflict` + action `set.store.reloadSection` → `handle.load({force:true})`; `set.store.error`) and calls `SettingsLegacy.invalidate(name)` after `saved`/`undone`.

- [ ] **Step 1: Failing tests** with a fake `fetchJSON` (records calls, scripted responses), fake timers and a stub `reload`:
  - two `change()` calls 100 ms apart → one PUT whose body has both changes, one reload, one `saved`.
  - `undo()` of that write → PUT of the original doc with `If-Match` = the second etag.
  - PUT answered 409 → `conflict` notified, `doc()` still the loaded doc, no reload.
  - `change()` that leaves the doc equal → no PUT.
  - `change(m, {confirm})` with `confirm` resolving false → no PUT, `{ok:false, reason:"cancelled"}`.
  - a second group while the first PUT is pending → second PUT starts only after the first resolves and carries its etag.
  - `doc()` mutated by the caller does not change the store's copy.
  - `diffDoc({a:[1]},{a:[1]})` false, `diffDoc({a:1},{a:1,b:undefined})` false, `diffDoc({a:1},{a:2})` true.
- [ ] **Step 2:** `node --test web/tests/settings_store.test.mjs` — FAIL.
- [ ] **Step 3:** Implement `store.js`; add the `<script>` tag; add i18n keys `set.store.{saved,conflict,reloadSection,error,undone}`; `make i18n`.
- [ ] **Step 4:** Test — PASS; `make web-test` — PASS.
- [ ] **Step 5:** Commit `feat(settings): section store with grouped writes, conflicts and Undo`.

### Task 4: Field widgets and the leave guard

**Files:**
- Modify: `web/settings/ui.js`, `web/settings/shell.js`, `web/css/settings/shell.css`
- Consumes: `OS.store.diffDoc` (Task 3) for the edit blocks' dirty state.
- Test: `web/tests/settings_ui.test.mjs` (extend), `web/tests/settings_shell.test.mjs` (extend)

**Interfaces:**
- Produces (pure, tested):
  - `cleanList(arr: string[]) → string[]|undefined` — trims, drops empty entries; `undefined` when nothing is left (caller deletes the key).
  - `cleanMap(pairs: [k, v][]) → object|undefined` — drops pairs with an empty key; `undefined` when empty.
- Produces (DOM):
  - `selectField({label, value, options: [{value, label}], hint?, onChange(value)})` — applies at once (callers pass a `store.change`).
  - `toggleField({label, checked, hint?, onChange(checked)})`.
  - `editBlock({title, fields: Field[], onSave(values) → Promise<Result>})` — a block whose fields are `{key, label, kind: "text"|"textarea"|"list"|"map", value, placeholder?, hint?}`; shows Save / Cancel (`common.save` / `common.cancel`) only while a value differs from its initial one; Save calls `onSave` with all current values (lists as `string[]`, maps as `[k, v][]`), then resets the initial values on `ok`; Cancel restores them. Each instance registers itself in a page-level dirty set.
  - `pageDirty() → boolean`, `confirmLeave() → Promise<boolean>` — when any `editBlock` is dirty, `uiConfirm({message: tr("set.leave.message"), confirmText: tr("set.leave.discard"), cancelText: tr("set.leave.keep")})`; true = leave (dirty set cleared).
- Shell: `go()` (when the route changes) first `await OS.ui.confirmLeave()`; false ⇒ stay (the nav highlight returns to the current section). The Escape "back" path uses `go`, so it is covered. User closes (✕ button, Escape "close") go through a new `requestClose()` that asks the same way; `close()` itself stays synchronous for app.js's code-driven closes (`selectSession`, `newChat`) and simply drops unsaved text.

- [ ] **Step 1: Failing tests:** `cleanList([" a ", "", "b"])` → `["a","b"]`, `cleanList(["", " "])` → `undefined`; `cleanMap([["K","v"],["",""]])` → `{K:"v"}`, `cleanMap([])` → `undefined`; shell: a fake section whose page is dirty and `confirmLeave` resolving false → `go({section:"overview"})` leaves the route unchanged.
- [ ] **Step 2:** Run the two test files — FAIL.
- [ ] **Step 3:** Implement; styles `.sx-field`, `.sx-field-label`, `.sx-field-hint`, `.sx-edit-actions`, `.sx-kv-row`, `.sx-list-row` (inputs use the composer's field look: `--bg-raised`, `--border`, `--radius-sm`). i18n `set.leave.{message,discard,keep}`, `set.field.{add,remove,key,value}`; `make i18n`.
- [ ] **Step 4:** Tests — PASS; `make web-test` — PASS.
- [ ] **Step 5:** Commit `feat(settings): field widgets, edit blocks and a leave guard`.

### Task 5: Connectors model (pure)

**Files:**
- Create: `web/settings/connectors-model.js`
- Test: `web/tests/settings_connectors_model.test.mjs`

**Interfaces:**
- Consumes: `OS.ui.groupItems`.
- Produces:
  - `connectorItems({mcp, a2a, agents, status, oauth}) → Item[]` where `mcp`/`a2a` are the parsed docs, `agents` the `agents` array of `GET /api/config/parsed/agent` (`{name, enabled, tools, mcp_servers, a2a_agents}`), `status` the `servers` of `/api/mcp/status`, `oauth` the `servers` of `/api/mcp/oauth`. `Item = {id: "mcp:<name>"|"a2a:<name>", kind: "mcp"|"a2a", name, meta, usedBy: string[], state: "attention"|"active"|"inactive", reason?: "needs_auth"|"error", error?}`, sorted by name then kind.
  - Rules: MCP `usedBy` = enabled agents whose `tools` include `"mcp"` and whose `mcp_servers` name it (case-insensitive); A2A `usedBy` = enabled agents whose `a2a_agents` name it. `attention` when OAuth state is `needs_auth` (reason `needs_auth`) or pool state `error` (reason `error`, `error` = its message); else `active` when `usedBy` is non-empty, else `inactive`. MCP `meta`: `stdio · <command>` or `http · <host of url>` (+ ` · OAuth` when `auth === "oauth"`); A2A `meta`: `A2A · <host of url>`.
  - `newMcpServer({type, command, url}) → object` — only the keys set (`{command}` for stdio; `{type:"http", url}` for http).
  - `renameKey(obj, from, to) → object` — same key order with `from` replaced; throws on an existing `to`.
  - `mergeImport(doc, text) → {doc, added: string[], renamed: [from, to][], inputs: string[]}` — accepts `servers` and `mcpServers` (`servers` wins on a duplicate), plus `inputs`; a name or input id already present gets `-2`, `-3`…; never mutates `doc`; throws `Error` with a message on invalid JSON or no servers/inputs.
  - `connectorSearchEntries(items) → [{label, path, keywords, route}]` for `OS.search`.
- Exported as `window.OmnisSettings.connectorsModel` and `module.exports`.

- [ ] **Step 1: Failing tests** (fixtures inline): a server mounted by an enabled agent → `active`; mounted only by a disabled agent → `inactive`; agent naming `GitHub` with server `github` → `active`; OAuth `needs_auth` → `attention`; pool `error` → `attention` with its message; an MCP server and an A2A peer both named `peer` → two items with ids `mcp:peer` and `a2a:peer`; `newMcpServer({type:"stdio", command:"uvx"})` deep-equals `{command:"uvx"}`; `renameKey({a:1,b:2,c:3},"b","x")` keys `["a","x","c"]`; `mergeImport` with a duplicate name → `-2` suffix and the input doc untouched; invalid JSON throws.
- [ ] **Step 2:** Run — FAIL.
- [ ] **Step 3:** Implement; add the `<script>` tag.
- [ ] **Step 4:** Run — PASS.
- [ ] **Step 5:** Commit `feat(settings): connectors model`.

### Task 6: Connectors section — list page and section actions

**Files:**
- Create: `web/settings/connectors.js`
- Modify: `web/index.html`, `web/settings/overview.js` (connector routes become `item: "mcp:" + name`), `web/i18n/*.json`

**Interfaces:**
- Consumes: Tasks 3–5, `OS.ui`, `OS.shell.registerSection`.
- Produces: `registerSection("connectors", {title, render(host, route), search})`. `render` with no `route.item` draws the list; with an item it hands over to the detail renderers of Task 7 (`renderDetail(host, route)`, same file).
- List: loads in parallel `store.section("mcp")`, `store.section("a2a")`, `GET /api/config/parsed/agent` (agents only, read-only — not through the store), `/api/mcp/status`, `/api/mcp/oauth`; a failed source drops out (no status ⇒ no `error` attention; no agents ⇒ every connector `inactive`). `renderListPage` with tabs All / MCP / A2A (remembered for the session), rows: icon (MCP plug / A2A arrows), name, badges (`MCP`/`A2A` neutral; `set.conn.badge.signIn` warn; `set.conn.badge.error` error; `set.conn.badge.oauth` info for an OAuth server that is connected), meta line + `set.conn.usedBy` ("Used by coder, leader" / "Not used by any agent"), primary action **Connect** on `needs_auth` (`window.mcpOAuthConnect`, then refresh), ⋯ = Open, Duplicate, Delete (`uiConfirm` danger, then `store.change` deleting the key).
- Section ⋯: **Add MCP server…** (dialog: name, type stdio/http, command or URL; name must be new; writes `newMcpServer` with `store.save`, then opens `mcp:<name>`), **Add A2A peer…** (name, URL → `{url}`), **Import MCP JSON…** (textarea dialog → `mergeImport` → `store.save` → toast listing added/renamed), **MCP inputs**, **A2A inputs** (routes `inputs:mcp`/`inputs:a2a`), **Edit MCP as JSON**, **Edit A2A as JSON** (Task 7's JSON page on route `json:mcp`/`json:a2a`).
- Footer link **Browse registries** → `openSection("registries")`.
- The MCP Apps mode line (`GET /api/mcp/apps`, as `paintMCPAppsMode` in settings.js) shows under the list as a hint.
- Live: `refreshMcpAuth` (already called by app.js on `mcp_auth_changed`) re-renders the list when the Connectors section is on screen (extend `window.Settings.refreshMcpAuth` in `shell.js`).

- [ ] **Step 1:** Implement `connectors.js` list + section actions; add the script tag; i18n keys under `set.conn.*` (en/fr/es/de); `make i18n`.
- [ ] **Step 2:** Verify in the browser (worktree server, `OMNIS_WEB_DIR=$(pwd)/web`, no token, a temp `OMNIS_HOME` seeded with one stdio server, one http OAuth server and one A2A peer): Settings → Connectors shows the three rows in the right groups; filter and tabs work; Add MCP server writes exactly `{command}` (check the user-layer `mcp_config.json`); Delete asks and removes; Undo in the toast restores; the menu no longer shows the MCP | A2A switch.
- [ ] **Step 3:** `make web-test` — PASS.
- [ ] **Step 4:** Commit `feat(settings): Connectors list page`.

### Task 7: Connectors section — detail pages, inputs, JSON

**Files:**
- Modify: `web/settings/connectors.js`, `web/css/settings/shell.css`, `web/i18n/*.json`
- Test: `web/tests/settings_connectors_model.test.mjs` (extend with `applyMcpEdit` / `applyA2AEdit`)

**Interfaces:**
- Produces (pure, in `connectors-model.js`, tested): `applyMcpEdit(server, values) → server` and `applyA2AEdit(peer, values) → peer` — set each value; a value that is `""`, `undefined`, or an empty list/map **deletes** its key; never adds a key absent from `values`.
- MCP detail (`mcp:<name>`), crumbs Connectors › name, badges as on the row, ⋯ Duplicate / Delete / Edit as JSON. Blocks:
  - **General** — immediate selects: Type (`stdio`/`http`; stdio removes `type`), Load tools (Auto / Always on demand / Always declared → `deferred` absent/true/false), Apps (Auto / Off → `apps` absent/false); read-only line "Read-only tools" when `read_only`, "Requires …" when `requires` (edited through JSON).
  - **Connection** — `editBlock`: stdio: Command (text), Arguments (list), Environment (map); http: URL (text), Headers (map); plus Name (text: rename via `renameKey`, then toast `set.conn.renamedUsedBy` naming the agents that still use the old name, and route to the new id).
  - **Authentication** (http only) — immediate select Static headers / OAuth (`auth` absent/`"oauth"`); when OAuth: `editBlock` Client ID (text), Scopes (list) into `oauth` (`oauth` deleted when both empty), and the caller's state with Connect / Sign out (`mcpOAuthConnect` / `mcpOAuthSignOut`, then refresh).
  - **Skills** (http only) — immediate select Auto / Off (`skills` absent/false); status line from `GET /api/mcp/skills` through `window.skillsStatusLine`; **Sync** button (`POST /api/mcp/<name>/skills/sync`, errors shown as the server's text).
- A2A detail (`a2a:<name>`) — `editBlock` Name, URL, Description, Squad, Session name, Headers (map); immediate toggle **Create the session when missing** (`create` true/absent).
- Inputs pages (`inputs:mcp`, `inputs:a2a`): one row per input (id, type, description); a row opens an `editBlock` (id, type select promptString/pickString, description, password toggle, options list, default); Add / Delete. Writes `inputs` (deleted when empty).
- JSON pages (`json:mcp`, `json:a2a`, and `json:mcp:<name>` / `json:a2a:<name>` for one entry): a monospace textarea of `JSON.stringify(value, null, 2)` in an `editBlock`-style Save / Cancel; invalid JSON shows the parse error and does not write.
- Every write goes through `store.section("mcp"|"a2a").change` (selects, toggles) or `.save` (edit blocks, dialogs).

- [ ] **Step 1: Failing tests:** `applyMcpEdit({command:"x"}, {args: []})` deep-equals `{command:"x"}`; `applyMcpEdit({command:"x", args:["a"]}, {args: undefined})` → `{command:"x"}`; `applyMcpEdit({command:"x", deferred:false, x_unknown:1}, {command:"y"})` → `{command:"y", deferred:false, x_unknown:1}`; `applyA2AEdit({url:"u", create:true}, {description:""})` → `{url:"u", create:true}`.
- [ ] **Step 2:** Run — FAIL.
- [ ] **Step 3:** Implement the pure edits and the detail, inputs and JSON pages; i18n keys `set.conn.*` (reuse the existing `set.mcp.*` strings' wording); `make i18n`.
- [ ] **Step 4:** Tests — PASS; `make web-test` — PASS.
- [ ] **Step 5: Browser check** (same setup as Task 6): open the stdio server and go back → no PUT in the network log; Load tools then Apps within a second → one PUT, one toast, Undo restores both; edit Arguments then press Escape → Keep editing / Discard; in another terminal `omnis mcp add --transport http z https://example.com/mcp` then change a select → "Changed elsewhere · Reload section"; rename a server used by an agent → toast names the agent; same-name MCP and A2A open the right pages; phone width (390px) readable.
- [ ] **Step 6:** Commit `feat(settings): Connectors detail, inputs and JSON pages`.

### Task 8: Docs

**Files:**
- Modify: `CLAUDE.md` ("Settings dialog": Connectors rewritten, the store and its saving rules, ETag/`If-Match`, `GET /api/mcp/status`, item routes), `web/docs/04-settings-panel.md` (Connectors: list, detail, saving and Undo), `web/docs/` page that documents MCP servers if it names the old MCP / Remotes tabs.

- [ ] **Step 1:** Update the three places; keep CLAUDE.md's table of modules in "Settings dialog" current (`store.js`, `connectors-model.js`, `connectors.js`).
- [ ] **Step 2:** `make web-test` and `go test ./server` — PASS.
- [ ] **Step 3:** Commit `docs(settings): Connectors section and the section store`.

---

## Left for later plans

- Deleting the legacy MCP/A2A renderers: they stay in `settings.js` (unreachable) until plan 9 removes the file.
- A "missing `${input:}` value" attention state: answers are cached per owner in process memory with no route exposing them; not detectable without new server work, so not shown.
- Restart-only writes (embedder): the store's `saved` path needs a restart flag for Models (plan 4).
