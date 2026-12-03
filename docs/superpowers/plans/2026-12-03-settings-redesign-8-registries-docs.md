# Settings redesign — Plan 8: Registries + Documentation

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace the last two bridged sections with rewritten ones.
- **Registries:** one list of every remote registry, with its content kinds.
  - A registry page: settings, plus one tab per kind listing what the registry offers, with an Install button.
  - An item page: the item's content and Install.
  - A view filtered to one kind, which the "Browse registries" links of the other sections open.
- **Documentation:** the doc pages as a list, and a page per document. Links between documents open in place.

After this plan no section is bridged. Deleting `settings.js` and the bridge is plan 9.

**Why a small server change:** the registry routes are mounted once per kind (`/api/skills/remotes`, `/api/agents/remotes`, `/api/squads-registry/remotes`, `/api/mcp/remotes`, `/api/a2a/remotes`, `/api/commands/remotes`, `/api/permissions-registry/remotes`), and each only lists, edits and deletes **within its kind**.
- **Listing** every registry would take seven GETs.
- **Deleting** a registry that serves three kinds would take three DELETEs, and a failure between them leaves it half-removed.

An unscoped `/api/registries` CRUD over the same file fixes both. Browse, detail and install keep their per-kind routes unchanged.

**Architecture:**
- **Server (Go).** `registerRemoteRegistryCRUD` gains an unscoped mode: kind `""` means every registry. It is mounted at `/api/registries`.
- **Client.** New plain-script modules, in the plan-1–7 pattern:
  - `registries-model.js` (pure, node-tested): the per-kind route and response table, list items, install-result text;
  - `registries.js` (the section);
  - `docs-model.js` (pure, node-tested): the page table, moved out of `settings.js`, and link resolution;
  - `docs.js` (the section).
- **Registries writes do not use the section store.** Its routes have no ETag, as with Skills and Automations, so the last write wins. Every write is a deliberate action (Save, Add, Delete, Install) with a toast; there is no Undo.
- **After an install that changed the configuration** (anything but a skill), the client calls `POST /api/config/reload`, then force-loads the store sections it may have touched (`agent`, `mcp`, `a2a`, `permissions`), so an open section shows the new item.
- The legacy renderers stay in `settings.js`, unreachable, until plan 9.

**Tech Stack:** Go 1.26 (`go test`), vanilla JS (ES2020, no bundler), CSS in `web/css/settings/shell.css`, node `--test`, i18n JSON + `make i18n`.

**Spec:** `docs/superpowers/specs/2026-12-02-settings-redesign-design.md`. Relevant parts:
- Anti-goals: losing a capability;
- "List page anatomy": Registries = configured registries with their kinds; a "Browse registries" link replaces the Local / Remotes tabs and "opens the Registries browse flow filtered to that kind";
- "Left to the builder": how Registries' browse flow is re-skinned.

**Builds on plans 1–7** (done on `feat/settings-redesign`):
- `OS.ui`: `renderListPage` (`tabs`, `groups`, `extraGroups`, `sectionMenu`, `footerLink`), `rowEl`, `detailPage`, `editBlock` (kinds text/list/select/toggle/custom; `onSave` may resolve `{ok:false, reason:"invalid", message}`), `toast`, `pageDirty`, `confirmLeave`.
- The shell: `registerSection(id, {render, search, title, refresh?})`, `go(route)`.
- `OS.store.default.section(name).load({force:true})`.
- `OS.skillsModel.renderSafeMarkdown(marked, md)`: raw HTML escaped, safe URLs only.
- The pattern of a section with its own routes: `web/settings/skills.js` and `automations.js` (forced load per visit, `renderSeq` guard, `paintKeeping`).
- Globals: `apiFetch`, `uiConfirm` (with optional `checkbox` → `{ok, checked}`), `tr`, `trN`, `marked`.

## Global Constraints

- **Plan-1–7 constraints hold.**
  - No build step. Scripts load with `defer` in `web/index.html` with `?v=`: new scripts `?v=1`, before `assets/settings.js`. Bump the `?v=` of every changed script and of `i18n/locales.js`.
  - Every string goes through `tr()`, in `web/i18n/{en,fr,es,de}.json`, then `make i18n`.
  - Left untranslated: registry names, URLs, item names, paths, provider names (`github`, `gitlab`, `gitea`), kind ids in data.
  - Tooltips use `data-tip`, never `title`. CSS uses tokens only, readable in `terracotta` and `terracotta-dark`. Phone width (< 820px) is full-screen.
- **No write on a visit.** Opening a list, a registry page, a kind tab, an item page or a document sends only GETs.
- **Remote content is untrusted.** SKILL.md, README, command and agent markdown fetched from a registry render only through `renderSafeMarkdown`; JSON renders as text. Never `innerHTML` of fetched content otherwise.
- **The token is write-only.**
  - It is never shown.
  - `has_token` shows as a badge.
  - An empty token field on Save keeps the stored one.
- **Every install asks first** (`uiConfirm`), naming the item, the registry and what may come with it:
  - an agent's skills, MCP servers and sub-agents;
  - a squad's agents;
  - a skill's commands and permission rule-sets.

  Installing a permission rule-set is a permissions change: the confirm says the rules are merged into `permissions.json`. An agent install offers "Enable it now" as the confirm's checkbox (the `enable` body flag).
- **Install warnings are shown,** not only logged: the toast says "installed with N warnings", and the warnings stay listed on the item page.
- **Item routes:**
  - `registry:<id>`, `registry:<id>:<kind>` (a kind tab);
  - `item:<id>:<kind>:<dir_path>`;
  - `new:registry`;
  - `kind:<kind>`;
  - `doc:<page id>`.
- **Old ids** `registries` and `documentation` resolve to these sections (`legacy: []` in `nav.js`).
- Work on `feat/settings-redesign` in its worktree.

## Review Focus

1. **A README with `<script>` or `<img onerror>`** from a registry renders as text. Test: Task 2 (the content renderer goes through `renderSafeMarkdown`). Browser check: Task 3.
2. **Deleting a registry that serves several kinds removes the whole entry in one write;** the confirm names its kinds. Unticking one kind on its page and saving keeps the others. Tests: Task 1. Browser check: Task 3.
3. **An unreachable or private registry** (502 `REMOTE_ERROR`, 404) shows the server's message inside that kind's tab. The rest of the page (settings, other tabs) still works. Browser check: Task 3.
4. **Installing an agent that declares skills and sub-agents:**
   - its warnings are shown;
   - the configuration is reloaded;
   - the Agents section lists the new agent without a page reload.

   Test: Task 2 (`installResult`). Browser check: Task 3.
5. **A link from one document to another** (`[Hooks](22-hooks.md)`, `./22-hooks.md#matchers`) opens that document in place, while an external link opens a new tab. An unknown `doc:` id falls back to the first page. Tests: Task 4.

---

### Task 1: Unscoped registries CRUD (Go)

**Files:**
- Modify: `server/remote_registry.go` (`registerRemoteRegistryCRUD`: kind `""` = unscoped)
- Modify: `server/server.go`: mount it at `auth.Group("/registries")`, next to the existing `/registries/reindex` routes. Same read/write paths as the skills mount.
- Test: `server/remote_registry_unscoped_test.go`
- Docs: CLAUDE.md "Remote registries": one sentence naming `/api/registries` as the all-kinds CRUD used by Settings.

**Interfaces (Produces):**
- `GET /api/registries` → `{remotes: [publicRemote…]}`: every registry, in file order.
- `POST /api/registries` `{url, name?, provider?, kinds, token?}` → 201 `publicRemote`.
  - `kinds` is required and must be non-empty after `normalizeKinds`; otherwise 400 `BAD_REQUEST`.
  - The existing-URL behaviour is kept: union the kinds, or 409 `DUPLICATE`.
- `PUT /api/registries/:id` `{name?, url?, provider?, kinds?, token?}` → 204.
  - Same field rules as the scoped PUT; an empty `kinds` keeps the current kinds.
  - Unknown id ⇒ 404.
- `DELETE /api/registries/:id` → 204. It removes the **whole entry**, whatever its kinds. Unknown id ⇒ 404.
- **The scoped routes are unchanged** (per-kind list filter, kind demotion on delete).

- [ ] **Step 1: Write the failing tests.**
  - `TestRegistriesUnscopedListsAll`: a file with a skills-only, an agents-only and a `["skills","mcp","agents"]` registry ⇒ three entries, with `kinds`, `has_token` and never `token`.
  - `TestRegistriesUnscopedDeleteRemovesWholeEntry`: deleting the three-kind entry leaves the other two. Then `GET /api/mcp/remotes` no longer lists it.
  - `TestRegistriesUnscopedPutKeepsTokenWhenEmpty`: a PUT with `token:""` keeps the stored token. A PUT with `kinds:["skills"]` sets exactly that.
  - `TestRegistriesUnscopedPostNeedsKinds`: POST without `kinds` ⇒ 400.
  - `TestScopedDeleteStillDemotes`: the existing scoped behaviour (delete from `/api/skills/remotes` on a two-kind entry keeps the other kind) still holds.
- [ ] **Step 2: Run; they fail.**
- [ ] **Step 3: Implement.** Keep one function. The kind filter, the POST default and the delete-demotion branch key on `defaultKind != ""`.
- [ ] **Step 4: Run `go test ./server` and `make test`; all pass.**
- [ ] **Step 5: Commit** (`feat(registries): unscoped registries CRUD for Settings`).

---

### Task 2: Registries model (pure)

**Files:**
- Create: `web/settings/registries-model.js` (exports on `window.OmnisSettings.registriesModel` and `module.exports`)
- Test: `web/tests/settings_registries_model.test.mjs`

**Interfaces (Produces):**
- `KINDS`: an ordered array of `{id, labelKey, base, listKey, detail, content}`. The values are verbatim from the server:

  | `id` | `base` | `listKey` | `detail` | `content` |
  |---|---|---|---|---|
  | `skills` | `/api/skills/remotes` | `skills` | `skill` | `markdown` |
  | `agents` | `/api/agents/remotes` | `agents` | `agent` | `agent` |
  | `squads` | `/api/squads-registry/remotes` | `squads` | `squad` | `json` |
  | `mcp` | `/api/mcp/remotes` | `tools` | `tool` (README: `readme`, when `has_readme`) | `mcp` |
  | `a2a` | `/api/a2a/remotes` | `agents` | `agent` | `json` |
  | `commands` | `/api/commands/remotes` | `commands` | `command` | `markdown` |
  | `permissions` | `/api/permissions-registry/remotes` | `permissions` | `permission` | `json` |

  - `agent` content means JSON, or markdown when the item's `format === "claude"`.
  - `mcp` content means the README as markdown when `has_readme`, else the tool definition as JSON.
- `kindOf(id)`
- Route builders (the dir path keeps its `/` separators; each segment is URL-encoded):
  - `browseUrl(kind, regId)` → `<base>/<id>/browse`
  - `detailUrl(kind, regId, item)`
  - `installUrl(kind, regId, dirPath)` → `<base>/<id>/install/<dir_path>`
- `registryItems(remotes, {t}) -> [Item]`: Item = `{id, name, url, provider, kinds, hasToken, meta}`, with meta = "Skills · Agents · MCP" from the label keys. All are listed under Active, since there is no state.
- `browseItems(kind, body) -> {groups: [{label, items}], count}`.
  - It takes `body[listKey]` and groups by `group` (ungrouped first).
  - Item = `{name, dirPath, description, installed, extra}`, where `extra` holds the kind's hints: agent tools/model/skills, squad leader/members, MCP type, command argument hint, permission rules count.
- `renderContent(kind, item, body, markedLib) -> {html?: string, text?: string}`. Markdown goes **only** through `skillsModel.renderSafeMarkdown`; JSON is pretty-printed into `text`.
- `installBody(kind, {enable}) -> object | undefined`: `{enable}` for agents only.
- `installResult(kind, res) -> {name, added, warnings: [], deps: [], message}`.
  - `message` is a `t` key: installed / installed with warnings / already present.
  - `res` is the 201/200 body. An agents 200 with `enable_error` gives a warning "installed but not enabled: …".
- `needsReload(kind) -> boolean`: false for `skills`, true otherwise.
- `registriesSearchEntries(remotes, {t})`: one per registry, routed `registry:<id>`.

- [ ] **Step 1: Write the failing tests.**
  - The URL builders for `mcp` with `dir_path` `"tools/a b/x"` (encoding).
  - `browseItems("skills", {skills: […]})` groups.
  - `renderContent("skills", …, "<script>x</script><img src=x onerror=y>")` contains neither `<script` nor `onerror=` as live markup. Use the same marked stub as the skills-model tests.
  - `installResult("agents", {name:"a", enabled:false, enable_error:"boom"})` has one warning.
  - `installResult("squads", {name:"s", added:false})` message is the already-present key.
  - `needsReload("skills") === false`.
- [ ] **Step 2: Run `make web-test`; they fail.**
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run `make web-test`; pass.**
- [ ] **Step 5: Commit** (`feat(settings): registries model`).

---

### Task 3: Registries section

**Files:**
- Create: `web/settings/registries.js`
- Modify:
  - `web/settings/nav.js`: `registries` → `legacy: []`.
  - The footer links of `connectors.js`, `agents.js`, `skills.js`, `permissions.js` go to `kind:<kind>`: Connectors → `kind:mcp`, Agents → `kind:agents`, Skills & commands → `kind:skills` (Commands tab → `kind:commands`), Permissions → `kind:permissions`.
  - `web/index.html`, `web/css/settings/shell.css` (`sx-reg-*`), `web/i18n/*.json` (`set.regs.*`) + `make i18n`, `web/tests/settings_nav.test.mjs` if it pins the id.
  - `web/docs/04-settings-panel.md`: the Registries part. CLAUDE.md "Settings dialog": module rows, a Registries bullet, the "Remote registries" mention of the Settings hub.

**Interfaces:**
- Consumes: Task 1's `/api/registries`, Task 2's model, the per-kind browse/detail/install routes, `GET/POST /api/registries/reindex`.
- Produces: `registerSection("registries", {render, search, title})`.

**Pages:**
- **List.**
  - One row per registry: name, URL as meta, kind badges, a `Token` badge when `has_token`.
  - ⋯ menu: Open, Delete.
  - Section menu: Add registry; Reindex (only when `GET /api/registries/reindex` says `available`).
  - Empty state: an Add registry button.
- **`kind:<kind>`.**
  - The same list, filtered to registries serving that kind; a row opens `registry:<id>:<kind>`.
  - Title: "Registries · <kind label>". An "All registries" link goes back.
- **`registry:<id>[:<kind>]`.**
  - An edit block: Name, URL, Provider (select: auto / github / gitlab / gitea), Content kinds (checkboxes, at least one), Token (password field, empty = keep, hint says so).
  - Then one tab per served kind. A tab GETs `browseUrl`, shows a loading line, then rows grouped by `group`: name, description, an `Installed` badge, an Install button (or Reinstall). A row opens the item page.
  - A failed browse shows the message in the tab.
  - ⋯ menu: Delete. The confirm names the kinds and says installed items stay installed.
- **`item:<id>:<kind>:<dir_path>`.**
  - Title and badges.
  - The kind's hints (`extra`).
  - The content from `detailUrl` through `renderContent`.
  - Install / Reinstall, with the warnings of the last install listed below.
- **`new:registry`.** The same edit block with empty values. The kinds are preset to the kind when opened from `kind:<kind>`.

**Install flow:**
1. `uiConfirm`, as in the Global Constraints.
2. `POST installUrl` with `installBody`.
3. A toast from `installResult`.
4. When `needsReload`: `POST /api/config/reload`, then `load({force:true})` on the store sections `agent`, `mcp`, `a2a`, `permissions`.
5. Re-browse the tab so `installed` updates.

**Save:** the edit block's onSave PUTs `/api/registries/:id`. A server 400 (`BAD_URL`, empty kinds) shows inline (`reason:"invalid"`).

- [ ] **Step 1: Implement; register; wire nav, index.html, footer links, CSS, i18n.**
- [ ] **Step 2: Run `make web-test`; pass.**
- [ ] **Step 3: Browser check.**
  - **Setup:** a throwaway server as in plan 7 (temp `OMNIS_HOME`; `OMNIS_SYSTEM_CONFIG_DIR` = a copy of `config/` plus a symlink to `registry/`; absolute `OMNIS_WEB_DIR`; no token; `env -u OMNIS_CONFIG_PATH`; a free port).
  - **Registry:** a local fake registry, if a real public one is not reachable. The provider adapters need GitHub/GitLab/Gitea APIs; if none can be faked cheaply, use `https://github.com/blouargant/omnis` with a `tree/<branch>/registry/skills` path, or report what could not be checked.
  - **Check:**
    - the list;
    - `kind:skills` from the Skills footer link;
    - a tab browse;
    - an item page rendering a README safely;
    - an install of a skill (no reload) and of a permission rule-set (confirm, reload, Permissions section shows the new rules);
    - Delete of a multi-kind registry;
    - a bad URL shows inline;
    - visits send only GETs;
    - dark theme and phone width are readable.
- [ ] **Step 4: Update the docs listed under Files; commit** (`feat(settings): Registries section`).

---

### Task 4: Documentation section

**Files:**
- Create: `web/settings/docs-model.js`, `web/settings/docs.js`
- Modify:
  - `web/settings/nav.js`: `documentation` → `legacy: []`.
  - `web/index.html`, `web/css/settings/shell.css` (`sx-doc-*`; reuse the legacy article typography of `web/css/settings/docs.css` by its classes, or move the rules, so the rendered page looks the same), `web/i18n/*.json` (`set.docs.*` and `set.docs.page.<id>` labels) + `make i18n`.
  - CLAUDE.md "Settings dialog": module rows and a Documentation bullet. Remove "Registries, Documentation" from "Not done yet"; the paragraph now says every section is rewritten and plan 9 removes the bridge.
- Test: `web/tests/settings_docs_model.test.mjs`

**Interfaces (Produces, `docs-model.js` on `window.OmnisSettings.docsModel`):**
- `PAGES`: the `DOC_PAGES` list of `web/settings.js`, same ids, files and groups, moved here. Each `label` becomes a `labelKey`, `set.docs.page.<id>`. Page titles were English-only in the legacy TOC; they are now translated keys, while the document text stays English.
- `pageById(id) -> page`: the first page when unknown.
- `groups({t}) -> [{label, pages}]`
- `linkTarget(href) -> {page, anchor} | null`.
  - It matches a relative href whose file name (after an optional `./`, before an optional `#anchor`) is a `PAGES[].file`.
  - Anything with a scheme, `//`, or an unknown file ⇒ null.
- `docsSearchEntries({t})`: one per page, routed `doc:<id>`.

**`docs.js`:**
- **List page.** The groups as `extraGroups`; a row opens `doc:<id>`.
- **Document page `doc:<id>`.**
  - Crumbs: Documentation › title.
  - The markdown fetched from `/assets/docs/<file>` (cached per id), with `{{OMNIS_VERSION}}` replaced from `GET /api/update/status`, as the legacy viewer does.
  - Rendered with `marked.parse(text, {breaks:false, gfm:true})`. These files are first-party assets.
  - Previous / Next buttons in page order.
- **Links.**
  - `linkTarget` ⇒ `go({section:"documentation", item:"doc:<id>"})`, then scroll to the anchor when given.
  - Other links get `target="_blank" rel="noopener noreferrer"`.

- [ ] **Step 1: Write the failing model tests.**
  - `linkTarget("22-hooks.md")` → `{page:"hooks-concept", anchor:""}`; `linkTarget("./22-hooks.md#matchers")` → `{page:"hooks-concept", anchor:"matchers"}`.
  - `linkTarget("https://x/22-hooks.md") === null`.
  - `linkTarget("missing.md") === null`.
  - `pageById("nope").id === PAGES[0].id`.
  - Every `PAGES[].file` exists in `web/docs/`: the test reads the directory.
- [ ] **Step 2: Run; they fail.**
- [ ] **Step 3: Implement both files; register; wire nav, index.html, CSS, i18n.**
- [ ] **Step 4: Run `make web-test`; pass. Browser check:**
  - the list;
  - About shows the version;
  - a cross-document link opens in place;
  - an external link opens a new tab;
  - search "hooks" finds the page;
  - dark theme and phone width are readable.
- [ ] **Step 5: Update the docs listed under Files; commit** (`feat(settings): Documentation section`).
