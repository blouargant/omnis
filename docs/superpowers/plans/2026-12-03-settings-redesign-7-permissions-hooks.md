# Settings redesign — Plan 7: Permissions + Hooks

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace the bridged Permissions and Hooks editors with two rewritten sections:
- **Permissions:** the default mode, then the rules as lists grouped Deny / Ask / Allow. A page per rule, and a page to add one. Read-only rules contributed by skills.
- **Hooks:** the hook entries as lists grouped by event. A page per entry (matcher + commands), and a page to add one.

Along the way, fix two server defects these pages would otherwise expose.

**Why server work is needed (found while writing this plan):**
1. **The runtime ignores removals.** A save that drops a rule or hook declared in a lower layer writes a tombstone (`allow_removed`, `ask_removed`, `deny_removed`, `hooks_removed`) into the user file. `configedit` honours it, so Settings stops showing the entry. But the runtime mergers, `core/permissions.Merge` and `internal/hooks.Merge`, never read tombstones. So the removed rule or hook **keeps applying**: Settings lies.
2. **A shipped hook cannot be edited or removed one by one.** Hooks merge per event as a union of matcher entries, and the only tombstone removes a whole event. Editing the shipped Kubernetes hook therefore adds a second entry, and the hook runs twice (the GOTCHA in CLAUDE.md "Lifecycle hooks").
3. **A malformed rule fails silently.** `Config.compile` drops a rule whose pattern does not compile. A typo in a deny rule therefore protects nothing, and nobody is told.

**Architecture:**
- **Server (Go).**
  - Runtime tombstones for permissions and hooks, with the same order as `configedit`.
  - A new per-matcher hook tombstone, `hook_matchers_removed`, in both `configedit` and the runtime.
  - On the parsed GET of `permissions` and `hooks`: an `origins` sidecar (which layer declares each entry).
  - On the parsed PUT of those two sections: a 422 for an entry that does not compile.
- **Client.** New plain-script modules in the plan-1–6 pattern:
  - `permissions-model.js` and `hooks-model.js` (pure, node-tested);
  - `permissions.js` and `hooks.js` (the sections).

  Both sections write through `OS.store.default.section("permissions" | "hooks")`: ETag, Undo, conflicts. **Every write confirms first**, since the spec makes any permissions or hooks change sensitive.
- The legacy renderers stay in `settings.js`, unreachable, until plan 9.

**Tech Stack:** Go 1.26 (`go test`), vanilla JS (ES2020, no bundler), CSS in `web/css/settings/shell.css`, node `--test`, i18n JSON + `make i18n`.

**Spec:** `docs/superpowers/specs/2026-12-02-settings-redesign-design.md`. Relevant parts:
- Anti-goals: losing config on save, silently overwriting;
- "List page anatomy": Permissions = rules grouped Deny / Ask / Allow; Hooks = rows grouped by event;
- "Saving": sensitive = any permissions or hooks change ⇒ confirmation;
- "Calls made by the designer".

**Builds on plans 1–6** (done on `feat/settings-redesign`):
- `OS.ui`: `renderListPage` (`groups`, `extraGroups`, `sectionMenu`, `footerLink`), `rowEl`, `detailPage`, `editBlock` (kinds text/textarea/list/map/select/toggle; `onSave` may resolve `{ok:false, reason:"invalid", message}`), `selectField`, `toast`, `pageDirty`, `confirmLeave`.
- The store's section handle: `load({force})`, `doc()`, `etag()`, `change(mutate, {confirm, message})`, `save(mutate, {confirm, message})`, `onChange(cb)`. `confirm` is the object handed to `uiConfirm`.
- The shell: `registerSection(id, {render, search, title})`, `go(route)`.
- The JSON page pattern of `web/settings/models.js` (`paintJson`/`jsonChanged`: stale-text notice, replace confirm).
- Globals: `apiFetch`, `uiConfirm`, `tr`, `trN`.

## Global Constraints

- **Plan-1–6 constraints hold.**
  - No build step. Scripts load with `defer` in `web/index.html` with `?v=`: new scripts `?v=1`, before `assets/settings.js`. Bump the `?v=` of every changed script and of `i18n/locales.js`.
  - Every string goes through `tr()`, in `web/i18n/{en,fr,es,de}.json`, then `make i18n`.
  - Left untranslated: rule patterns, tool names, mode ids (`default`, `acceptEdits`, `plan`, `auto`, `dontAsk`, `bypassPermissions`), event names (`PreToolUse`…), commands, regexes.
  - Tooltips use `data-tip`, never `title`. CSS uses tokens only, readable in `terracotta` and `terracotta-dark`. Phone width (< 820px) is full-screen.
- **No write on a visit.** Opening a list or a page, then going back, sends only GETs.
- **Every permissions or hooks write asks first** (`uiConfirm`), including the mode select and a delete. Undo does not ask.
- **Round trip.** A rule edit keeps the keys the page does not show. A string rule stays a string when it gains no reason, cwd or tools. An object rule stays an object. A hook command keeps unknown keys. `fail_closed` is deleted, never written `false`.
- **Tombstone semantics (identical in `configedit` and the runtime).** For each layer, low → high:
  1. add the layer's entries (union, deep-equal dedup);
  2. then apply the layer's own tombstones.

  Equality is deep-equal of the decoded JSON value. A string rule `"X"` and an object `{"rule":"X"}` are different entries. Plugin hook layers are never affected by tombstones.
- **Item routes:**
  - Permissions: `rule:<tier>:<canonical JSON>`, `new:rule:<tier>`, `json:permissions`.
  - Hooks: `hook:<event>:<canonical JSON>`, `new:hook`, `json:hooks`.

  Canonical JSON = `JSON.stringify` with object keys sorted.
- Work on `feat/settings-redesign` in its worktree.

## Review Focus

1. **Deleting a shipped rule or hook really stops it.**
   - After a save drops a system-layer `allow` rule, `permissions.Reloader` no longer allows that call.
   - After a save drops the shipped hook, the hooks reloader no longer runs it.

   Tests: Task 1.
2. **Editing the shipped Kubernetes hook replaces it.** Turning its `fail_closed` off leaves exactly one PreToolUse/Bash entry, in both the merged view and the runtime config. Test: Task 1.
3. **"Allow always" after a removal.** The runtime rewrites the user's `permissions.json` to persist a grant. That rewrite keeps `allow_removed` / `ask_removed` / `deny_removed`. Test: Task 1.
4. **A typo in a rule or matcher.**
   - `/(unclosed/`, `Bash(` (bad spec) or a hook matcher `(` is refused with 422 and a message naming the entry. Nothing is written.
   - The page shows the message inline.

   Tests: Task 2. Browser check: Tasks 4 and 6.
5. **177 shipped rules stay usable and untouched.**
   - The list filters on pattern, reason and tools.
   - Editing only the pattern of `{regex, reason, tools}` keeps `reason` and `tools`.
   - Opening and leaving any rule page writes nothing.

   Tests: Task 3 (`applyRuleEdit`). Browser check: Task 4.

---

### Task 1: Runtime and configedit honour removals (Go)

**Files:**
- Modify: `core/permissions/spec.go` (Rule identity), `core/permissions/permissions.go` (`PermSet`, `MarshalJSON`, `Merge`)
- Modify: `internal/hooks/hooks.go` (parse tombstones, matcher identity), `internal/hooks/reloader.go` (`Merge`)
- Modify: `internal/configedit/merge.go` (`mergeHooks`, strip the new key), `internal/configedit/diff.go` (`diffHooks`)
- Test: `core/permissions/tombstone_test.go`, `internal/hooks/tombstone_test.go`, `internal/configedit/hooks_tombstone_test.go`
- Docs: CLAUDE.md. In "Layered deep-merge", the merge rules and the tombstone list gain `hook_matchers_removed` and "honoured by the runtime too". In "Lifecycle hooks", the GOTCHA paragraph about editing a shipped hook is replaced by the new behaviour.

**Interfaces:**
- Produces:
  - `PermSet.AllowRemoved`, `AskRemoved`, `DenyRemoved []Rule` (JSON `allow_removed`, `ask_removed`, `deny_removed`, omitempty).
  - Hooks file key `hook_matchers_removed`: `{"<Event>": [<matcher entry>…]}`.
  - Unexported `Rule.key string`: canonical JSON of the decoded raw value, set by `UnmarshalJSON`. A Rule built in Go gets its key from `json.Marshal(r)`.

- [ ] **Step 1: Write the failing tests**
  - `TestMergeAppliesRemovedRules`. Base allows `"Bash(ls *)"` and `{"regex":"x","tools":["Bash"]}`. The overlay has `allow_removed: ["Bash(ls *)"]` and allows `"Read"`. The merged Allow holds exactly the regex rule and `Read`. `CheckArgs("Bash", {"command":"ls a"})` no longer returns allow from that rule.
  - `TestRemovedIsDeepEqualOnly`. Overlay `allow_removed: [{"rule":"Bash(ls *)"}]` does NOT remove base `"Bash(ls *)"`.
  - `TestLayerTombstoneAppliesAfterItsAdditions`. A layer that both adds and removes `"Read"` ends without it.
  - `TestPersistKeepsRemovedLists`. A user file with `deny_removed: ["X"]` goes through the "Allow always" persist path (`persist.go`'s writer). The file still holds `deny_removed: ["X"]` and the new allow rule.
  - Hooks, `TestHooksMergeHonoursTombstones`:
    - base PreToolUse holds entries A and B;
    - overlay `hook_matchers_removed: {"PreToolUse":[A]}` ⇒ PreToolUse = [B];
    - overlay `hooks_removed: ["PreToolUse"]` ⇒ no PreToolUse;
    - a plugin layer adding A after the config layers keeps A.
  - configedit, `TestHooksDiffWritesMatcherTombstone`. Base PreToolUse = [K (the shipped k8s entry)]; desired = [K' (K without `fail_closed`)]. `DiffSection` yields `hooks.PreToolUse = [K']` and `hook_matchers_removed.PreToolUse = [K]`. `MergeSection(base, overlay)` equals desired: one entry.

- [ ] **Step 2: Run them; they fail** (`go test ./core/permissions ./internal/hooks ./internal/configedit -run 'Removed|Tombstone'`).

- [ ] **Step 3: Implement.**
  - **Permissions `Merge`.** For each overlay: append its rules, then filter each merged tier by the overlay's `*Removed` keys.
  - **Hooks `Merge`.** Same order per overlay. Hook layers loaded from config files apply `hooks_removed` (delete the event) and `hook_matchers_removed` (drop deep-equal entries). Plugin layers are merged after every config layer, so no tombstone sees them; keep it that way.
  - **`configedit`.**
    - `mergeHooks`: apply `hook_matchers_removed` after the union and after `hooks_removed`; strip the key from the effective object.
    - `diffHooks`: for an event present in both base and desired, base entries missing from desired go to `hook_matchers_removed[event]`. An event absent from desired still goes to `hooks_removed`.
  - **Skill overlays.** Their tombstone lists are ignored (drop them where the reloader already strips `defaultMode`).

- [ ] **Step 4: Run the package tests and `make test`; all pass.**

- [ ] **Step 5: Update CLAUDE.md as listed under Files; commit** (`fix(config): runtime honours permission and hook removals`).

---

### Task 2: `origins` sidecar, PUT validation, store `meta()` (Go + JS)

**Files:**
- Modify: `server/config.go` (parsed GET/PUT for `permissions` and `hooks`)
- Create: `server/config_origins.go` (`sectionOrigins(filename string) (map[string][]string, error)`)
- Modify: `core/permissions/spec.go`: export `func (r Rule) Validate() error`, wrapping `compile`.
- Modify: `internal/hooks/hooks.go`: export `func Validate(data []byte) error` (each matcher compiles; each command has a non-empty `command`).
- Modify: `web/settings/store.js`: keep the GET body's `origins`; expose `meta()`.
- Test: `server/config_origins_test.go`, `server/config_perm_validate_test.go`, `web/tests/settings_store.test.mjs`

**Interfaces:**
- **GET `/api/config/parsed/permissions`** adds `origins`: `{"permissions.allow": [...], "permissions.ask": [...], "permissions.deny": [...]}`.
  - Each array is aligned with the merged list.
  - Each value is the **lowest** layer whose own file lists the entry: `"system"` | `"user"` | `"local"`, from `paths.Layer`.
- **GET `/api/config/parsed/hooks`** adds `origins`: `{"hooks.<Event>": [...]}`, aligned the same way.
- **ETag.** Unchanged: it covers `data` only.
- **PUT of these two sections, before the write:**
  - every rule of the desired doc passes `Rule.Validate`;
  - `defaultMode`, when set, is one of the six modes;
  - `hooks.Validate` passes.
  - Otherwise: **422** `{error:"<tier> rule \"<pattern>\": <cause>"}` (hooks: `"<Event> matcher \"<m>\": <cause>"`), and nothing is written.
- **Store.** `section.meta()` returns a clone of `{origins}` from the last GET, or `{}`.

- [ ] **Step 1: Write the failing tests.**
  - `TestPermissionsOriginsMarkLowestLayer`: with a system file and a user file sharing one rule, that rule reads `"system"` and the user-only rule reads `"user"`.
  - `TestHooksOriginsAligned`.
  - `TestPermissionsPutRejectsBadRule`: `/(unclosed/` ⇒ 422, file unchanged; same for `"Bash("`.
  - `TestHooksPutRejectsBadMatcher`: `(` ⇒ 422.
  - `TestPermissionsPutRejectsUnknownMode`.
  - node: `meta()` returns the origins of the last load and `{}` before one.
- [ ] **Step 2: Run; they fail.**
- [ ] **Step 3: Implement.** Origins: read each layer file of `paths.ConfigLayers(filename)` low → high; an entry's origin is the first layer whose own list contains it (deep-equal).
- [ ] **Step 4: Run `go test ./server ./core/permissions ./internal/hooks` and `make web-test`; all pass.**
- [ ] **Step 5: Commit** (`feat(settings): origins and validation for permissions and hooks`).

---

### Task 3: Permissions model (pure)

**Files:**
- Create: `web/settings/permissions-model.js` (exports on `window.OmnisSettings.permissionsModel` and `module.exports`)
- Test: `web/tests/settings_permissions_model.test.mjs`

**Interfaces (Produces):**
- `TIERS = ["deny","ask","allow"]`, `MODES = ["default","acceptEdits","plan","auto","dontAsk","bypassPermissions"]`
- `canonical(v) -> string`: sorted-key JSON.
- `ruleText(rule) -> string`: a string verbatim, `{rule}` → rule, `{regex}` → `/regex/`.
- `ruleItems(doc, origins, {t}) -> {deny:[Item], ask:[Item], allow:[Item]}`.
  - Item = `{tier, key, rule, text, reason, tools, cwd, origin, shipped}`.
  - `key` = `canonical(rule)`; `shipped` = (origin === "system").
- `findRule(doc, tier, key) -> rule | null`
- `applyRuleEdit(rule, {pattern, reason, tools, cwd}) -> rule`.
  - A `/…/` pattern goes to `regex` (and drops `rule`), any other to `rule` (and drops `regex`).
  - Empty reason/cwd/tools delete their key; every other key is kept.
  - The result is a bare string only when the input was a string and no reason, cwd or tools remain.
- `setRules(doc, tier, list) -> doc`, `removeRule(doc, tier, key) -> doc`, `moveRule(doc, from, key, to) -> doc`, `addRule(doc, tier, rule) -> doc`.
  - None of them mutates its input.
  - Adding a rule already in the tier is a no-op.
- `permissionsSearchEntries(doc, {t}) -> [{label, path, keywords, route}]`: one per rule, plus "Default mode".

- [ ] **Step 1: Write the failing tests.**
  - `applyRuleEdit({regex:"a", reason:"r", tools:["Bash"], cwd:"/p"}, {pattern:"/b/", reason:"r", tools:["Bash"], cwd:"/p"})` deep-equals `{regex:"b", reason:"r", tools:["Bash"], cwd:"/p"}`.
  - `applyRuleEdit("Read", {pattern:"Edit", reason:"", tools:[], cwd:""})` === `"Edit"`.
  - `applyRuleEdit("Read", {pattern:"Edit", reason:"why", tools:[], cwd:""})` deep-equals `{rule:"Edit", reason:"why"}`.
  - `applyRuleEdit({rule:"Read"}, {pattern:"Read", reason:"", tools:[], cwd:""})` deep-equals `{rule:"Read"}` (an object stays an object).
  - `moveRule` keeps the rule's shape and removes it from its old tier.
  - `addRule` twice adds once.
  - `ruleItems` aligns origins by index and handles missing `origins`.
  - `canonical({b:1, a:2})` === `'{"a":2,"b":1}'`.
- [ ] **Step 2: Run `make web-test`; they fail.**
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run `make web-test`; pass.**
- [ ] **Step 5: Commit** (`feat(settings): permissions model`).

---

### Task 4: Permissions section

**Files:**
- Create: `web/settings/permissions.js`
- Modify:
  - `web/settings/nav.js`: `permissions` → `legacy: []`, as models.
  - `web/index.html`: scripts.
  - `web/css/settings/shell.css`: `sx-perm-*`.
  - `web/i18n/*.json` (`set.perms.*`) + `make i18n`.
  - `web/tests/settings_nav.test.mjs`, if it pins the legacy id.
  - `web/docs/04-settings-panel.md`: the Permissions part.
  - CLAUDE.md "Settings dialog": the module table row, plus a Permissions bullet. Remove Permissions from "Not done yet".

**Interfaces:**
- Consumes: Task 3's model, `store.section("permissions")` with `meta().origins`, `GET /api/config/skill-permissions`, `GET /api/permission-mode` (`bypass_disabled`).
- Produces: `OS.shell.registerSection("permissions", {render, search, title})`.

The list page, top to bottom:
1. **A "Default mode" block.** A `selectField` of `MODES`.
   - `bypassPermissions` is disabled, with a tip, when `bypass_disabled` is set.
   - A hint says a chat can override it (reuse `set.perm.sessionHint`).
   - A change calls `store.change` with a `confirm`.
2. **The groups.** `renderListPage` with `extraGroups` Deny / Ask / Allow (no state groups), then "From skills" (read-only rows, not clickable).
3. **Rows.**
   - Name: `ruleText`.
   - Badges: `Regex`, `Shipped`, `Project` (when `cwd` is set).
   - Meta: the reason, then `tools`.
   - ⋯ menu: Edit, Move to <other tiers> (one entry each), Delete.
4. **Section menu:** Add rule (deny/ask/allow), Edit as JSON.
5. **Footer link:** Browse registries → `go({section:"registries"})`.

The rule page (`rule:<tier>:<key>`):
- `detailPage` with title = `ruleText`, badges, and ⋯: Move to…, Delete.
- An `editBlock` with:
  - Pattern (text, required);
  - Reason;
  - Tools (list; hint: limits a regex rule to these tools);
  - Project folder (`cwd`; hint: applies only inside this folder).
- **Save:** `store.save` (`applyRuleEdit` + replace at the same index) with a confirm. A server 422 shows inline through `{ok:false, reason:"invalid"}`.
- **A rule that no longer exists** after a reload (`findRule` null): go back to the list with a toast.

The other pages:
- `new:rule:<tier>`: the same block with a Tier select and empty values.
- `json:permissions`: the models JSON-page pattern, with the confirm on save.

Confirm texts:
- Generic: "Change permissions?" + the effect in one line.
- Deleting or moving a **Shipped deny** rule: "This rule is shipped with omnis to block a dangerous action. Remove it anyway?"

- [ ] **Step 1: Implement the section; register it; wire nav, index.html, CSS, i18n.**
- [ ] **Step 2: Run `make web-test`; pass.**
- [ ] **Step 3: Browser check** (`OMNIS_WEB_DIR` = the worktree's absolute `web/`, temporary `OMNIS_HOME` holding a copy of `config/`). Check each item:
  - the list shows the rule counts of the shipped file;
  - filtering `kubectl` narrows it;
  - opening a rule and going back sends only GETs (network log);
  - editing a regex rule's pattern keeps its reason and tools in the saved user file;
  - a bad regex shows the 422 inline;
  - deleting a shipped allow rule asks, writes `allow_removed`, and Undo restores it;
  - the mode select asks first;
  - dark theme and phone width are readable.
- [ ] **Step 4: Update the docs listed under Files; commit** (`feat(settings): Permissions section`).

---

### Task 5: Hooks model (pure) + a custom field kind

**Files:**
- Create: `web/settings/hooks-model.js`
- Modify: `web/settings/ui.js`: `editBlock` accepts `kind: "custom"` with `f.control()` returning `{node, get(), set(v), onInput(cb)}`.
- Test: `web/tests/settings_hooks_model.test.mjs`, `web/tests/settings_ui.test.mjs` (custom kind)

**Interfaces (Produces):**
- `EVENTS = ["PreToolUse","PostToolUse","UserPromptSubmit","Stop","SubagentStop","SessionStart","SessionEnd","PreCompact","Notification"]`
- `matcherMeaning(event) -> "tool" | "trigger" | "agent" | null`:
  - PreToolUse/PostToolUse → `tool`;
  - PreCompact → `trigger`;
  - SubagentStop → `agent`;
  - others → `null`, and the page hides the matcher.
- `hookItems(doc, origins, {t}) -> {<Event>: [Item]}`.
  - Item = `{event, key, entry, matcher, commands, failClosed, origin, shipped}`.
  - `key` = `canonical(entry)`, using `permissionsModel.canonical`.
- `findHook(doc, event, key)`
- `applyHookEdit(entry, {matcher, commands:[{command, timeout, fail_closed}]}) -> entry`.
  - Keeps unknown keys of the entry and of each command matched by position.
  - Sets `type:"command"`.
  - Deletes `timeout` when not a positive integer.
  - Deletes `fail_closed` when false.
  - Drops an empty matcher key.
- `replaceHook(doc, event, key, entry)`, `removeHook(doc, event, key)`, `addHook(doc, event, entry)`.
  - Removing an event's last entry deletes the event key.
  - None of them mutates its input.
- `hooksSearchEntries(doc, {t})`

- [ ] **Step 1: Write the failing tests.**
  - Unchecking `fail_closed` on the shipped k8s entry deletes the key and keeps `timeout: 60`.
  - An unknown key `x` on a command survives `applyHookEdit`.
  - `removeHook` on the only entry deletes `hooks.PreToolUse`.
  - `matcherMeaning("Stop") === null`.
  - The custom kind round-trips `get`/`set` and marks the block dirty on input.
- [ ] **Step 2: Run; they fail.**
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run `make web-test`; pass.**
- [ ] **Step 5: Commit** (`feat(settings): hooks model`).

---

### Task 6: Hooks section

**Files:**
- Create: `web/settings/hooks.js`
- Modify:
  - `web/settings/nav.js`: `hooks` → `legacy: []`.
  - `web/index.html`, `web/css/settings/shell.css` (`sx-hook-*`).
  - `web/i18n/*.json` (`set.hooks.*`; the existing `hook.hint.*` texts are reused for the event hints) + `make i18n`.
  - `web/docs/04-settings-panel.md`: the Hooks part.
  - CLAUDE.md "Settings dialog" and "Lifecycle hooks" ("Web UI" bullet: the Settings → Hooks section replaces the form). Remove Hooks from "Not done yet".

**Interfaces:**
- Consumes: Task 5's model and custom kind, `store.section("hooks")` with `meta().origins`.
- Produces: `registerSection("hooks", …)`.

The list page:
- An intro line (reuse `set.hook.intro`).
- `extraGroups`: one group per event that has entries, titled with the event name and its `hook.hint.*` text.
- Rows:
  - Name: the matcher, or "All" when empty or when `matcherMeaning` is null.
  - Meta: the first command, then "+N" for more.
  - Badges: `Blocks on failure` (fail_closed), `Shipped`, `timeout Ns`.
  - ⋯ menu: Edit, Delete.
- Section menu: Add hook, Edit as JSON.
- Empty state: "No hooks", with an Add hook button.

The hook page (`hook:<event>:<key>`):
- `detailPage` titled `<Event> · <matcher>`.
- An `editBlock` with:
  - Matcher (hidden when `matcherMeaning` is null; the hint follows the meaning);
  - Commands: the custom kind, with one row per command (Command, Timeout s, Blocks on failure), Add command, and remove per row.
- **Save:** confirm, then `store.save(replaceHook…)`. A 422 shows inline.
- **Shipped `fail_closed` hook:** the confirm when unticking "Blocks on failure" or deleting it names it a safety guard. The confirm when editing it says the edit replaces the shipped hook for this user.

The other pages:
- `new:hook`: an Event select (`EVENTS`) plus the same fields.
- `json:hooks`: the JSON-page pattern, with the confirm on save.

- [ ] **Step 1: Implement; register; wire nav, index.html, CSS, i18n.**
- [ ] **Step 2: Run `make web-test` and `make test`; pass.**
- [ ] **Step 3: Browser check** (same setup as Task 4). Check each item:
  - the shipped PreToolUse/Bash hook shows `Shipped` and `Blocks on failure`;
  - unticking `fail_closed` asks, then the merged GET shows ONE PreToolUse entry without the key;
  - Undo restores the shipped entry;
  - adding a Stop hook hides the matcher;
  - a matcher `(` shows the 422 inline;
  - visits send only GETs;
  - dark theme and phone width are readable.
- [ ] **Step 4: Update the docs listed under Files; commit** (`feat(settings): Hooks section`).
