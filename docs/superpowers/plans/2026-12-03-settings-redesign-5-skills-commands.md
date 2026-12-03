# Settings redesign — Plan 5: Skills & commands

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace the two bridged editors behind the "Skills & commands" menu entry with one rewritten section. The legacy Skills editor has Installed / Remotes sub-tabs and a SKILL.md page; the legacy Commands editor has User / Remotes sub-tabs. The new section has:
- one list with Skills / Commands tabs;
- a skill page;
- a command page.

Before that, fix three server defects of the skill registry routes, found while planning:
- editing a shipped skill forks only `SKILL.md`, and its other files disappear;
- deleting a shipped skill answers 204 and removes nothing;
- the routes do not say which layer a skill comes from or whether its `requires` are met.

**Architecture:**
- **Server.** Changes are confined to `server/skills.go`. Fork-on-first-edit copies the whole skill directory. The list and detail responses gain `layer` and `requires`. A DELETE that would remove nothing answers 409.
- **Client.** New plain-script modules in the plan-1–4 pattern:
  - `skills-model.js`: pure. Turns skills and commands into list items.
  - `skills.js`: the section. List, skill page, command page.
- **Skills and commands are not `/api/config/parsed` sections.** They have their own routes:
  - skills: `/api/skills/registry*`, with an `mtime` conflict check;
  - commands: `/api/user-commands*`.

  So these pages do not use the store. Every write is a deliberate Save or Delete, with a toast. There is no Undo; Delete asks first.
- The legacy renderers stay in `settings.js`, unreachable, until plan 9.

**Tech Stack:** Go (gin); vanilla JS (ES2020, no bundler); CSS in `web/css/settings/shell.css`; node `--test`; i18n JSON + `make i18n`.

**Spec:** `docs/superpowers/specs/2026-12-02-settings-redesign-design.md`. Relevant sections:
- Anti-goals;
- "List page anatomy":
  - Skills: attention = unmet `requires`; active = used by ≥1 agent, explicitly or via "all"; inactive = installed, used by none;
  - Commands: all active;
  - "Browse registries" replaces the Remotes tabs;
- "Detail page";
- "Saving": text fields keep Save / Cancel.

**Builds on plans 1–4** (done on `feat/settings-redesign`):
- `OS.ui`:
  - list and page helpers: `renderListPage`, `rowEl`, `detailPage`, `groupItems`, `filterItems`;
  - `toast`;
  - field widgets: `editBlock`, `selectField`, `toggleField`;
  - unsaved-edits guard: `pageDirty`, `confirmLeave`.
- `OS.store.default.section("agent")`, used **read-only** here, for "used by".
- The Agents and Models sections as models to copy:
  - forced load on each visit, with a `renderSeq` guard;
  - `subscribe()` on every render path;
  - kind-prefixed item routes;
  - `paintKeeping`;
  - local `formDialog`;
  - disabled menu items with a `tip`.
- Globals from app.js: `apiFetch`, `uiConfirm`, `uiPrompt`, `renderMarkdown`, `tr`, `trN`, `window.UserCommands`:
  - `list()`, `refresh()`, `onChanged(fn)`, `remove(name)`;
  - `builtins()`, which returns the built-in slash commands with `{name, kind, description}`.

## Global Constraints

- **Plan 1–4 constraints still hold:**
  - no build step;
  - scripts `defer` in `web/index.html` with `?v=` (new ones `?v=1`, before `assets/settings.js`); bump the `?v=` of every changed script and of `i18n/locales.js`;
  - every string through `tr()` in `web/i18n/{en,fr,es,de}.json` + `make i18n`;
  - left untranslated: skill names, command names, `SKILL.md`, `requires`, file paths;
  - `data-tip`, never `title`;
  - CSS tokens only, readable in `terracotta` and `terracotta-dark`;
  - phone < 820px full-screen.
- **A write is always a deliberate action.**
  - Skill writes: Save on the SKILL.md editor, New, Upload, Delete or revert.
  - Command writes: Save, Add, Delete.
  - Opening a page and leaving it sends nothing.
  - Unsaved text in an editor goes through the `editBlock` leave guard (Keep editing / Discard).
- **Conflicts.**
  - A skill Save sends the `mtime` it loaded. A 409 shows "Changed elsewhere" with **Reload**, and nothing is written.
  - A command Save that targets a name taken in the meantime shows the server's error.
- **Layers.**
  - A skill from a lower layer (system `/etc/omnis`, `/etc/agentskills`, a Claude Code plugin) is editable: the first Save forks the **whole skill directory** into the user layer (Task 1).
  - It cannot be deleted. When a user-layer copy shadows it, the action offered is **Revert to the shipped version**, which deletes the user copy.
- **Skills of MCP servers** (the cache under `$OMNIS_HOME/cache/mcp-skills/`) are not listed here; the Connectors page shows them per server.
- **Item routes:** `skill:<name>`, `command:<name>`, `builtin:<name>`. The old ids `skills` and `user-commands` resolve to this section, `user-commands` opening the Commands tab. The section's segmented switch (plan 1) is removed.
- Work on `feat/settings-redesign` in its worktree.

## Review Focus

1. **Editing a shipped skill with files beside `SKILL.md`.** Take a shipped skill with `references/` or root-level `.md` files, edit its description and Save:
   - the user-layer copy holds every file;
   - `load_skill_resource` still finds them;
   - the next GET shows the user layer.

   Test in Task 1.
2. **Deleting a skill that exists only in a lower layer.** The route answers 409 with nothing removed, and the UI never offers Delete for it. Deleting a user-layer skill still works. Reverting a forked shipped skill removes the user copy, and the shipped one shows again. Tests in Task 1, browser check in Task 4.
3. **A visit that changes nothing writes nothing.** Opening the list, a skill and a command, then going back, sends no PUT, POST or DELETE. Browser checks in Tasks 3–5.
4. **"Used by" counts the agents that see all skills.** An enabled agent with the `Skill` tool and no `skills` list uses every installed skill. A skill used only that way is **active**, not inactive. Test in Task 2.
5. **Unmet `requires`.** A skill whose required binary is not on PATH is under Needs attention, with the missing command and its install line. Test in Task 2, field in Task 1.

---

### Task 1: Server — whole-directory fork, honest delete, layer and requires

**Files:**
- Modify: `server/skills.go`
- Test: `server/skills_layers_test.go` (create). Use a temp system skills dir and a temp user registry dir, set the way `resolveSkillsDeps` reads them; see how existing `server/skills*_test.go` build `skillsDeps`.

**Interfaces:**
- **Fork.** `PUT /api/skills/registry/:name`, when the skill's directory (from `findSkillDir`) is not under `deps.RegistryWriteDir`:
  - first copy the whole directory recursively into `deps.RegistryWriteDir/<name>/`, keeping regular files and their modes (skip symlinks pointing outside the directory);
  - then write `SKILL.md` there;
  - the `mtime` check still runs against the source `SKILL.md` first.
- **Layer.** `GET /api/skills/registry` items and `GET /api/skills/registry/:name` gain `layer`: `"user"` | `"local"` | `"system"` | `"agentskills"` | `"plugin"`. The value comes from which `RegistryAllDirs` entry holds the skill; use `paths` helpers where they exist. Detail also gains `shadows: true` when a lower layer has a skill of the same name.
- **Requires.** Items and detail gain `requires: [{command, label, install, present}]`, read with `skills.RequiresFor` (the `requires.json` sidecar) and `deps.Present`. `install` is the string for the current OS. Absent sidecar ⇒ `requires` omitted.
- **Delete.** `DELETE /api/skills/registry/:name` when `deps.RegistryWriteDir/<name>` does not exist answers `409 {code: "NOT_IN_USER_LAYER", message}` and removes nothing. Check this before the `force` agent-unlinking, so a refused delete never edits agents. When it exists, behaviour is unchanged: delete the user copy, and with `force` unlink it from agents.
- **Agents unlinked by a revert.** Reverting a forked shipped skill must **not** remove it from agents' `skills` lists, because the shipped skill still exists. So when a lower layer also holds the skill, `force` unlinking is skipped and the 409-on-linked check does not apply.

- [ ] **Step 1: Failing tests.**
  - `TestSkillForkCopiesWholeDirectory`: a system skill `s` with `SKILL.md`, `references/a.md` and `b.md`. PUT new content with the loaded `mtime`. The user copy holds all three files, and `SKILL.md` has the new content.
  - `TestSkillDeleteShippedOnlyRefused`: DELETE of `s` with no user copy answers 409 with code `NOT_IN_USER_LAYER`, and the system dir is untouched.
  - `TestSkillRevertKeepsAgentLinks`: fork `s`, link it to an agent, then DELETE without `force`. Answer 204, the user copy is gone, the agent still lists `s`, and GET shows `layer: "system"`.
  - `TestSkillUserOnlyDeleteUnchanged`: a user-only skill linked to an agent. DELETE without `force` answers 409 `LINKED_IN_AGENTS` as today; with `force` it answers 204 and the agent no longer lists it.
  - `TestSkillListLayerAndRequires`: a system skill with a `requires.json` naming a command that is not on PATH. The list item has `layer: "system"` and `requires[0].present == false` with its install string.
- [ ] **Step 2:** Run `go test ./server -run 'TestSkill'`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run `go test ./server ./internal/skills`. Expected: PASS.
- [ ] **Step 5:** Commit `fix(server): skill fork copies the directory, delete is honest, layer and requires in the API`.

### Task 2: Skills & commands model (pure)

**Files:**
- Create: `web/settings/skills-model.js`
- Test: `web/tests/settings_skills_model.test.mjs`

**Interfaces:**
- Consumes: `OS.ui.groupItems` (view only).
- Produces `skillUsers(skillName, agents)` → string[]:
  - enabled agents whose `skills` list names the skill (case-insensitive);
  - plus enabled agents whose `tools` include `"Skill"` and whose `skills` is absent or empty (agents seeing every skill).

  `agents` is the `agents` array of the `agent` section.
- Produces `skillItems({skills, agents})` → `Item[]`.
  - `Item = {id: "skill:<name>", kind: "skill", name, meta, layer, state, reason?, missing?: string[], usedBy: string[]}`.
  - State:
    - `attention` with reason `requires` when any `requires[].present === false`; `missing` holds those commands;
    - otherwise `active` when `usedBy` is non-empty;
    - else `inactive`.
  - `meta` is the description's first line, cut to 120 characters.
- Produces `commandItems({commands, builtins})` → `Item[]`.
  - User commands: `{id: "command:<name>", kind: "command", name, meta: description, state: "active", args}`.
  - Built-ins: `{id: "builtin:<name>", kind: "builtin", name, meta: description, state: "active", section: <kind>}`.
  - Sorted by name, user commands first.
- Produces `skillActions(item, detail)` → `{canDelete, canRevert}`:
  - `canDelete` when the skill is in the user layer and does not shadow a lower one;
  - `canRevert` when it is in the user layer and shadows a lower one;
  - both false otherwise.
- Produces `skillsSearchEntries(items)` → `[{label, path, keywords, route}]`.
- Exported as `window.OmnisSettings.skillsModel` and `module.exports`.

- [ ] **Step 1: Failing tests.**
  - An agent with `tools: ["Skill"]` and no `skills` makes every skill active, and `usedBy` names it.
  - A disabled agent does not count.
  - An agent with `skills: ["Other"]` and a skill `other` match case-insensitively.
  - A skill with a missing required command is attention with `missing: ["lit"]`.
  - A skill used by none is inactive.
  - Built-ins come after user commands.
  - `skillActions`:
    - user-only → `{canDelete: true, canRevert: false}`;
    - user copy shadowing a system skill → `{canDelete: false, canRevert: true}`;
    - system only → both false.
- [ ] **Step 2:** Run `node --test web/tests/settings_skills_model.test.mjs`. Expected: FAIL.
- [ ] **Step 3:** Implement and add the `<script>` tag.
- [ ] **Step 4:** Run the test file and `make web-test`. Expected: PASS.
- [ ] **Step 5:** Commit `feat(settings): skills and commands model`.

### Task 3: Skills & commands list page

**Files:**
- Create: `web/settings/skills.js`
- Modify:
  - `web/settings/nav.js`: `skills` is no longer bridged; `user-commands` resolves to it with the Commands tab;
  - `web/settings/shell.js`: remove the Skills | Commands segmented switch for this section, if it is defined there;
  - `web/index.html`, `web/i18n/*.json`, `web/css/settings/shell.css`.

**Interfaces:**
- Consumes:
  - Task 2;
  - `GET /api/skills/registry`;
  - `window.UserCommands.refresh()` / `.list()` / `.builtins()` / `.onChanged()`;
  - `OS.store.default.section("agent").load()` (read-only).
- Produces `registerSection("skills", {title, render(host, route), search})`. A route with an item goes to Task 4 / Task 5's renderers in the same file, behind tiny placeholders until then.
- **Loading.** Every visit force-loads the skills list, the commands, and the agent doc, in parallel.
- **List.** `renderListPage` with tabs Skills / Commands, remembered for the session.
  - Skills tab, grouped Needs attention / Active / Inactive:
    - row badges: layer (`system`, `plugin`, `agentskills`, `local`; nothing for `user`), `Missing <command>` (warn);
    - meta line + `Used by …` / `Not used by any agent`.
  - Commands tab:
    - user commands as rows;
    - then a **Built-in** group, read-only rows opening `builtin:<name>`.
  - ⋯ menu per skill row: Open, plus **Delete** or **Revert to the shipped version** per `skillActions`, each behind a confirm. Delete of a skill used by agents: the server's 409 `LINKED_IN_AGENTS` → a second confirm naming the agents, then `?force=1`.
  - ⋯ menu per command row: Open, Duplicate (`<name>-copy`), Delete (confirm).
- **Section ⋯ menu:**
  - **New skill…** (`uiPrompt` name → `POST /api/skills/registry {name}` → open it);
  - **Upload skill archive…** (file picker `.zip,.tar.gz,.tgz` → `POST /api/skills/registry/upload` multipart; the server's name-conflict answer → a confirm that resends with its overwrite flag; read the legacy `doSkillUpload` in `web/settings.js` for the exact contract);
  - **New command…** (open an empty command page `command:` + new);
  - **Browse registries** (`openSection("registries")`).
- **Drop zone.** Dropping an archive anywhere on the Skills tab uploads it (port `setupSkillDropZone`).
- **Live updates.** `window.UserCommands.onChanged` repaints the Commands tab when this section is on screen.

- [ ] **Step 1:** Implement. Add i18n keys `set.skills.*`, reusing the wording of `set.skill.*` and `set.cmd.*`. Run `make i18n`.
- [ ] **Step 2: Browser check.** Use the plan-4 setup: repo `config/` + `registry/` as the system layer, a fresh temp home, no token, `env -u OMNIS_CONFIG_PATH`. Check:
  - shipped skills appear with the `system` badge, in the right groups (a skill used only through "all skills" is Active);
  - tabs and filter work;
  - opening the list sends no write;
  - New skill creates `registry/skills/<name>/SKILL.md` in the temp home;
  - Upload of a small zip works;
  - Delete is not offered on a shipped skill;
  - the Commands tab lists the built-ins read-only;
  - `openSection("user-commands")` opens the Commands tab.
- [ ] **Step 3:** Run `make web-test`. Expected: PASS.
- [ ] **Step 4:** Commit `feat(settings): Skills & commands list page`.

### Task 4: Skill page

**Files:**
- Modify: `web/settings/skills.js` (or `web/settings/skills-pages.js` if `skills.js` passes ~1200 lines), `web/css/settings/shell.css`, `web/i18n/*.json`.

**Interfaces:**
- **Page `skill:<name>`.**
  - Crumbs: Skills & commands › name.
  - Badges: layer, `Missing …`.
  - ⋯ menu: Delete or Revert per `skillActions`, with the same confirms as the row.
- **About block** (read-only):
  - description, author, tags, metadata;
  - **Used by** (`skillUsers`), each agent linking to `agent:<name>`, with "all skills" agents marked;
  - for an inactive skill, a hint: "Add it to an agent from Agents & squads".
- **Requirements block**, shown only when `requires` is present: each command with present / missing and its install line.
- **Files block:** the `resources` the detail returns, as a list of relative paths, read-only.
- **SKILL.md block.**
  - A monospace textarea holding `content`, in an `editBlock`-style Save / Cancel, with a **Preview** toggle (`renderMarkdown` of the body, without the frontmatter).
  - Save sends `PUT /api/skills/registry/:name {content, mtime}`.
    - 200: take the new `mtime`, reload the detail and the list, and toast. For a skill in a lower layer the toast says it was copied to the user layer.
    - 409: show "Changed elsewhere · Reload".
  - A hint over the editor of a lower-layer skill: saving copies the skill into your user folder.
- **Leave guard:** a dirty SKILL.md editor asks Keep editing / Discard (`editBlock` gives this).

- [ ] **Step 1:** Implement. Add i18n keys. Run `make i18n`.
- [ ] **Step 2: Browser check** (same setup as Task 3):
  - open a shipped skill and go back: no write;
  - edit one line of a shipped skill that has extra files and Save: the temp home's copy holds every file, and the badge disappears (layer user);
  - the ⋯ menu now offers Revert; Revert asks, removes the copy, and the system badge returns;
  - a second browser tab saving the same skill first makes this tab's Save answer "Changed elsewhere";
  - Escape with unsaved text asks;
  - a skill with a missing requirement shows its install line;
  - a phone width (390px) is readable.
- [ ] **Step 3:** Run `make web-test`. Expected: PASS.
- [ ] **Step 4:** Commit `feat(settings): skill page`.

### Task 5: Command page

**Files:**
- Modify: `web/settings/skills.js` (or the split file), `web/i18n/*.json`.

**Interfaces:**
- **Page `command:<name>`** (and the new-command page).
  - One `editBlock` with Name, Description, Argument hint (`args`) and Prompt (textarea).
  - The prompt shows a hint about `$1..$N` and `$*` placeholders.
  - Save:
    - a new command → `POST /api/user-commands {name, description, args, prompt}`;
    - an existing one → `PUT /api/user-commands/<original name>` with the same body;
    - then `window.UserCommands.refresh()`;
    - a server validation error (reserved name such as `init`, `loop`, `memory`; empty prompt; duplicate) shows inline in the block, nothing written.
  - A renamed command routes to its new id.
  - ⋯ menu: Duplicate, Delete (confirm → `window.UserCommands.remove(name)`).
- **Page `builtin:<name>`.** Read-only: name, section, description, and a line saying built-in commands cannot be edited.
- **Agents.** Run a command in a chat by typing `/<name>`: shown as a hint on the page.

- [ ] **Step 1:** Implement. Add i18n keys. Run `make i18n`.
- [ ] **Step 2: Browser check:**
  - add a command `greet` with prompt `Say hello to $1`: it appears in the list and in the composer's `/` menu;
  - edit its description;
  - rename it to `hello`: the old name is gone;
  - a reserved name `memory` is refused inline;
  - Delete asks and removes;
  - a built-in page is read-only;
  - opening and leaving a command sends no write.
- [ ] **Step 3:** Run `make web-test`. Expected: PASS.
- [ ] **Step 4:** Commit `feat(settings): command page`.

### Task 6: Docs

**Files:**
- Modify:
  - `CLAUDE.md`:
    - "Settings dialog": the modules table gains `skills-model.js` and `skills.js`; Skills & commands is rewritten, with routes and the no-store rationale;
    - the skills paragraphs: the fork copies the whole directory, `layer` / `requires` in the API, delete only removes a user copy;
  - `web/docs/04-settings-panel.md`, `web/docs/11-skills.md`, `web/docs/18-commands.md`: remove the old Installed / Remotes / User sub-tab descriptions.

- [ ] **Step 1:** Update the files above. Check every claim against the code.
- [ ] **Step 2:** Run `make web-test` and `go test ./server`. Expected: PASS.
- [ ] **Step 3:** Commit `docs(settings): Skills & commands section`.

---

## Rulings made while planning

- **No Undo for skills and commands.** Their writes go through their own routes, not the section store, and every write is a deliberate Save or Delete (the spec's Undo is for simple controls). Delete asks first. Cost if wrong: an Undo to build on top of these routes later.
- **No "Add to agent" on the skill page.** Linking a skill to an agent edits the agent, which is the Agents section's job (its Skills chips). The skill page links to the agents instead. Cost if wrong: one action to add.
- **Skills of MCP servers stay on the Connectors page.** They are a cache, not the skill registry, and cannot be edited. Cost if wrong: one more source to list here.
- **SKILL.md is edited in a textarea with a preview, not Monaco**, as the legacy editor did.

## Left for later plans

- Deleting the legacy Skills and Commands renderers: plan 9.
- Remote skill and command browsing: plan 8 (Registries).
