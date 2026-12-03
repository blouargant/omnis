# Settings redesign — Plan 3: Agents & squads

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace the bridged Agents editor (Fleet / Squads / Globals / Remotes sub-tabs) with a rewritten **Agents & squads** section: one list of agents, squads and Claude Code plugins, a detail page per item, writes through the plan-2 store. First, fix the `agent` section's ETag so that unrelated config changes no longer cause false conflicts.

**Architecture:**
- **Server.** Two fixes to `parsedView`'s `agent` branch:
  - the ETag is computed over the **authored** files: merged `agents.json`, plus each agent's merged `agent.json` and `instruction.md`;
  - the GET returns each agent's **own** `model_ref`, never the one forced by the single-model override.
- **Client.** New plain-script modules in the plan-1/2 pattern:
  - `agents-model.js` (pure: items, edits, rename, team cycle check);
  - `agents.js` (the section: list, agent / squad / plugin / fleet-settings pages);
  - `agent-assistant.js` (the instruction drafting assistant, moved out of `settings.js`).
- The legacy agent renderers stay in `settings.js`, unreachable, until plan 9 deletes the file.

**Tech Stack:** Go (gin); vanilla JS (ES2020, no bundler); CSS in `web/css/settings/shell.css`; node `--test`; i18n JSON + `make i18n`.

**Spec:** `docs/superpowers/specs/2026-12-02-settings-redesign-design.md` (Anti-goals, "List page anatomy", "Detail page", "Saving", "Server").

**Builds on plans 1–2** (done on `feat/settings-redesign`). Available pieces:
- `OS.ui`:
  - list and row helpers: `renderListPage`, `rowEl`, `detailPage`, `groupItems`, `filterItems`;
  - `toast`;
  - field widgets: `selectField`, `toggleField`, `editBlock` (kinds `text`/`textarea`/`list`/`map`/`select`/`toggle`, `showIf`);
  - `cleanList`, `cleanMap`, `pageDirty`, `confirmLeave`.
- `OS.store.default`:
  - `.section(name)` → `load({force})`, `doc()`, `change(mutate, {confirm, message})`, `save(...)`, `onChange`, `etag()`;
  - `diffDoc`.
- `OS.shell`: `registerSection`, `go`, `requestClose`.
- `OS.search`.
- `OS.connectorsModel`.
- The Connectors section, as the model to copy: per-visit forced load, kind-prefixed item routes, the JSON page with its stale notice.
- Globals from app.js: `apiFetch`, `uiConfirm`, `uiPrompt`, `renderMarkdown`, `parseSSE`.

## Global Constraints

- **Plan-1/2 constraints hold:**
  - no build step; scripts `defer` in `web/index.html` with `?v=` (new scripts `?v=1`, placed before `assets/settings.js`; bump the `?v=` of every changed script and of `i18n/locales.js`);
  - every string through `tr()` in `web/i18n/{en,fr,es,de}.json`, then `make i18n`;
  - left untranslated: `Squad`, `MCP`, `A2A`, tool names, config keys, agent and squad names;
  - tooltips use `data-tip`, never `title`;
  - CSS tokens only, readable in `terracotta` and `terracotta-dark`;
  - phone width (< 820px) is full-screen.
- **Round trip (spec anti-goals, CLAUDE.md).** A write sends the `agent` document as loaded, with only the touched keys changed.
  - Never add `skills: []`, `subagents: []`, `mcp_servers: []`, `a2a_agents: []`, `tools: []` to an agent that had none.
  - Never send derived keys as edits: `model`, `source`, `recommended_model`, `plugin`, `builtin`. The server's `cleanAgent` allowlist drops them; the client must not set them either.
  - `hidden` on a squad, and `deferred_tools`, `turn_reminder`, `max_tool_calls`, `max_tool_calls_per_call`, `read_only`, `lessons`, `resumable_sessions`, `max_instances`, `subagents` on an agent, survive any edit of another field.
  - A visit that changes nothing writes nothing.
- **Saving rules (as plan 2).**
  - Selects, toggles and chip sets go through `store.change`, grouped within **600 ms**.
  - Text, list and map fields use `editBlock` + `store.save`.
  - Delete, Add, Import and Rename are deliberate actions: `store.save`, and Delete asks first.
  - Undo comes from the store's toast; never use `/api/settings/rollback`.
  - After each write, the store calls `SettingsLegacy.invalidate("agent")`.
- **Built-in agents** (`builtin: true`) are read-only, as today: the detail page shows every block disabled, except the **Enabled** toggle. They cannot be deleted or renamed.
- **Plugin agents** (`plugin` set):
  - editable like a custom agent (the write is an overlay in the user layer);
  - not deletable and not renamable;
  - grouped under their plugin.
- Item routes: `agent:<name>`, `squad:<name>`, `plugin:<name>`, `fleet`, `json:agent`.
- Work on `feat/settings-redesign` in its worktree.

## Review Focus

1. **A visit that changes nothing.** Open the list, open an agent with no skills, team or MCP servers, open every block, go back: no PUT. Editing that agent's description writes a document whose only difference is `description`. Tests in Task 2 (`applyAgentEdit`) and the Task 4 browser check.
2. **Single-model override on.** `override_model_enabled: true` in `models.json`, then edit one agent's description: no agent's `agent.json` gains a `model_ref`. Test in Task 1.
3. **Another section changed between load and write.** `models.json` or `mcp_config.json` changed after the Agents page loaded: the next agent write is accepted. A change to `agents.json` or to any agent's `agent.json` / `instruction.md` still answers 409. Tests in Task 1.
4. **Renaming an agent another item names.** A squad member, a squad leader or another agent's `subagents` names it: the rename updates every reference in one write, and the old name appears nowhere. Test in Task 2.
5. **A team that would make a cycle.** In the Team picker, an agent that (transitively) has this agent in its own team is not offered. Test in Task 2 (`teamCandidates`).

---

### Task 1: Server — authored ETag and the agent's own `model_ref`

**Files:**
- Modify: `server/config.go` (`parsedView`, GET/PUT `/config/parsed/:name`), `server/config_etag.go`, `agent/runtime_config.go`
- Test: `server/config_etag_test.go` (extend), `agent/runtime_config_test.go` (extend)

**Interfaces:**
- Produces: `RuntimeAgentConfig.ConfiguredModelRef string`. It holds the agent's model_ref as the agent itself declares it (lower-cased, trimmed). It is set where `ModelRef` is first set (both constructors in `runtime_config.go`, ~lines 823 and 930) and never changed by `applyModelOverride`.
- `parsedView`'s agent map: `"model_ref"` = `a.ConfiguredModelRef`. `"model"` keeps the resolved model (display only).
- Produces: `etagSource(name string, data any) (any, error)` in `config_etag.go`.
  - For `name == "agent"` it returns `{"section": <configedit.LoadMergedSection("agents.json")>, "agents": {<name>: {"entry": <configedit.ReadAgentEntry(name) entry>, "instruction": <agent.ReadAgentInstruction(name)>}}}`. The `agents` key covers every name in the resolved list of `data`.
  - For any other section it returns `data`.
  - GET and the If-Match check both use `sectionETag(etagSource(name, data))`; the PUT response's new etag uses it too.

- [ ] **Step 1: Write the failing tests.** Use the plan-2 harness (`seedConfigFile`, `newTestEngine`, `editorFiles`, `do`).
  - `TestAgentETagIgnoresModelsChange`: seed `agents.json` + one agent + `models.json`. GET agent and note the etag. Change a model's price in `models.json`. GET again: same etag. PUT with the old etag: 200.
  - `TestAgentETagSeesAgentFileChange`: GET agent. Rewrite that agent's `instruction.md` on disk. PUT with the old etag: 409.
  - `TestAgentGetReturnsOwnModelRefUnderOverride`: two agents, `a` with `model_ref: "x"` and `b` without; `models.json` has `override_model_enabled: true`, `override_model_ref: "y"`. GET: `a.model_ref == "x"`, `b` has none or `""`. PUT the data verbatim: neither agent's `agent.json` gains or changes `model_ref`.
  - In `agent/`: `TestConfiguredModelRefSurvivesOverride`: after `ResolveRuntimeSettings` with the override on, `ModelRef == "y"` and `ConfiguredModelRef` is the agent's own.
- [ ] **Step 2:** Run `go test ./server -run 'TestAgentETag|TestAgentGetReturnsOwn' && go test ./agent -run TestConfiguredModelRef`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run `go test ./server ./agent`. Expected: PASS, including every existing config round-trip test.
- [ ] **Step 5:** Commit `fix(server): agent section ETag over the authored files, own model_ref under override`.

### Task 2: Agents model (pure)

**Files:**
- Create: `web/settings/agents-model.js`
- Test: `web/tests/settings_agents_model.test.mjs`

**Interfaces:**
- Consumes: `OS.ui.groupItems`.
- Produces: `agentItems({doc, warnings})`, which returns `Item[]`.
  - `Item = {id: "agent:<name>", kind: "agent", name, meta, plugin?, builtin, state: "attention"|"active"|"inactive", reason?}`.
  - `attention` when a warning string names the agent (whole word).
  - Otherwise `active` when `enabled !== false`, else `inactive`.
  - `meta` = `<model_ref or "inherits">` · `<n> tools`, plus `· leader` when `leader`.
- Produces: `squadItems({doc, warnings})`, which returns `Item[]` with `id: "squad:<name>"` and `kind: "squad"`.
  - `attention` when a warning names it, `inactive` when `hidden`, else `active`.
  - `meta` = `leader <name>` or `leaderless`, plus `· <n> members`.
- Produces: `pluginItems(plugins)` from `GET /api/plugins` `plugins`, which returns `Item[]`.
  - `id: "plugin:<name>"`, `kind: "plugin"`; `active` / `inactive` by `enabled`.
  - `meta` = version · `<n> agents`.
- Produces: `applyAgentEdit(agent, values) → agent` and `applySquadEdit(squad, values) → squad`.
  - Each value in `values` is set.
  - `""`, `undefined`, an empty list or an empty map **deletes** the key.
  - A key absent from `values` is never added.
  - Exceptions:
    - `enabled: true` is kept;
    - `lessons: true`, `resumable_sessions: true` and `max_instances: 1` delete their key (the defaults);
    - `max_tool_calls` / `max_tool_calls_per_call` `0` delete their key.
- Produces: `renameAgent(doc, from, to) → doc`.
  - Renames the agent and every reference to it: squad `leader`, squad `members`, other agents' `subagents`.
  - Never mutates `doc`.
  - Throws on an existing `to` or an invalid name (`^[a-z0-9][a-z0-9_-]{0,63}$`, case-insensitive).
- Produces: `renameSquad(doc, from, to) → doc`, with the same rules for squads.
- Produces: `newAgent(name)` → `{name, enabled: true}`.
- Produces: `newSquad(name, leader)` → `{name, leader}`. `leader` may be `"none"`.
- Produces: `teamCandidates(doc, name) → string[]`. It returns the enabled agents, other than `name`, that do not have `name` in their transitive `subagents` closure.
- Produces: `referencers(doc, name) → string[]`. It returns the squads and agents naming `name` (squads as `squad <s>`).
- Produces: `agentsSearchEntries(items) → [{label, path, keywords, route}]`.
- Export as `window.OmnisSettings.agentsModel` and `module.exports`.

- [ ] **Step 1: Write the failing tests** (fixtures inline):
  - `applyAgentEdit({name:"a"}, {skills: []})` deep-equals `{name:"a"}`.
  - `applyAgentEdit({name:"a", subagents:["w"], turn_reminder:"r", x:1}, {description:"d"})` keeps `subagents`, `turn_reminder` and `x`.
  - `applyAgentEdit({name:"a", lessons:false}, {lessons: true})` gives `{name:"a"}`.
  - `applySquadEdit({name:"s", leader:"l", hidden:true}, {description:"d"})` keeps `hidden`.
  - `renameAgent`: an agent that is a squad leader, a member of another squad and in another agent's `subagents`; afterwards the old name occurs nowhere in `JSON.stringify(result)`, and the input doc is unchanged.
  - `renameAgent` to an existing name throws.
  - `teamCandidates` with `b.subagents = ["a"]` excludes `b` for `a`.
  - `agentItems` with warning `squad "x" leader "ghost" is not an enabled agent` marks `ghost` as attention.
  - A disabled agent is `inactive`.
  - `squadItems`: a hidden squad is `inactive`.
- [ ] **Step 2:** Run `node --test web/tests/settings_agents_model.test.mjs`. Expected: FAIL.
- [ ] **Step 3:** Implement and add the `<script>` tag.
- [ ] **Step 4:** Run the test file, then `make web-test`. Expected: PASS.
- [ ] **Step 5:** Commit `feat(settings): agents model`.

### Task 3: Agents & squads list page, plugins, section actions

**Files:**
- Create: `web/settings/agents.js`
- Modify: `web/settings/nav.js` (`agents` is no longer bridged; the old ids `agent`, `squads`, `plugins` resolve to it), `web/settings/overview.js` (agent / squad attention items route to `agent:<name>` / `squad:<name>`), `web/index.html`, `web/i18n/*.json`

**Interfaces:**
- Consumes: Task 2, `OS.store.default.section("agent")`, `OS.ui`, `OS.shell.registerSection`.
- Produces: `registerSection("agents", {title, render(host, route), search})`. A route with an item is handed to Task 4/5's renderers in the same file.
- **Loading on each visit (forced, as Connectors).** Load these in parallel:
  - `store.section("agent").load({force:true})` (doc + `warnings`);
  - `GET /api/plugins`;
  - `GET /api/agent/builtin-defaults` (names).

  A failed plugins load drops the Plugins tab.
- **List.** `renderListPage` with tabs Agents / Squads / Plugins (remembered for the session), grouped Needs attention / Active / Inactive.
  - Agent rows: badges `Built-in` (neutral), `<plugin>` (info), `Leader` (neutral), `Disabled`; meta from Task 2.
  - Squad rows: badges `Hidden` and `Router` (the squad named by `router_squad`, default `omnis`).
  - Plugin rows: the toggle as the row's primary action (`PUT /api/plugins/:name {enabled}`, then force-reload the store's `agent` doc). The toggle asks first when `OS.ui.pageDirty()`; it gives no Undo (it is not a store write).
  - The ⋯ menu per agent: Open, Duplicate (custom agents only: `newAgent` copy with `name + "-copy"`, `store.save`), Enable / Disable (`store.change`), Delete (custom only: `uiConfirm` danger naming the `referencers`, then `store.save` removing the agent **and** its references).
  - The ⋯ menu per squad: Open, Hide / Show, Delete (non-router squads).
- **Section ⋯ menu:**
  - **Add agent…** (`uiPrompt` name → `newAgent` → `store.save` → open `agent:<name>`);
  - **Import agent…** (the existing `importAgentDialog` flow re-implemented: a textarea plus an "Enable" toggle → `POST /api/agents/import {content, enable}` → reload → open the last enabled agent);
  - **Add squad…** (name + leader select including `none`);
  - **Fleet settings** (route `fleet`);
  - **Edit as JSON** (route `json:agent`, the plan-2 JSON page with its stale notice; on save it PUTs the parsed text through `store.save`).
- Footer link **Browse registries** → `openSection("registries")`.
- Config `warnings` that name no item show as a hint block above the list (today they show on the Agents form).

- [ ] **Step 1:** Implement the list and the section actions. Add i18n keys `set.agents.*` (en/fr/es/de), reusing the wording of the existing `set.agent.*`, `set.fleet.*`, `set.squad.*` and `set.plugins.*` strings. Run `make i18n`.
- [ ] **Step 2: Browser check.** Use the worktree server with `OMNIS_WEB_DIR` set to the worktree's absolute `web/` path, no token, and a temp `OMNIS_HOME`. Verify:
  - Settings → Agents & squads shows the shipped fleet in the right groups;
  - the tabs and the filter work;
  - Add agent writes `registry/agents/<name>/agent.json` with exactly `{"name":…,"enabled":true}` (plus what the server adds);
  - Disable then Undo restores;
  - Delete of an agent named by a squad asks and names the squad;
  - the plugin tab is hidden when no plugin is installed.
- [ ] **Step 3:** Run `make web-test`. Expected: PASS.
- [ ] **Step 4:** Commit `feat(settings): Agents & squads list page`.

### Task 4: Agent detail page

**Files:**
- Modify: `web/settings/agents.js`, `web/css/settings/shell.css`, `web/i18n/*.json`
- Create: `web/settings/agent-assistant.js` (move `openAgentInstructionAssistant`, `extractAgentInstrDrafts` and `agentCapabilitySummary` out of `settings.js` unchanged in behaviour; it exports `open(agent, {instruction, description})`, where the two arguments are the page's textareas; `settings.js` keeps a one-line delegate so the bridged code still works until plan 9)

**Interfaces:**
- Consumes: Task 2 edits, `OS.ui` widgets, `GET /api/skills/registry`, `store.section("mcp")` / `("a2a")` docs (read-only, for the connector lists), `GET /api/agents/:name/lessons`, `DELETE /api/agents/:name/lessons/:id`, `GET /api/config/parsed/models` (catalogue for the model select).
- Page `agent:<name>`: crumbs Agents & squads › name. Badges as on the row. The ⋯ menu: Duplicate, Enable/Disable, Delete (custom only), Edit as JSON (`json:agent:<name>`: that entry of `doc.agents`).
- **Blocks** (field → key; ⚡ = immediate `store.change`, ✎ = `editBlock` + `store.save`):
  - **General**:
    - ⚡ Enabled toggle (`enabled`);
    - ⚡ Model select (`model_ref`: "Inherit from leader" = delete, plus every non-embedding catalogue model; the server's `recommended_model` shows as a hint when set);
    - ⚡ Can lead squads (`leader`);
    - ⚡ File attachments (`allow_file_attachments`);
    - a read-only "Referenced by" line (`referencers`).
  - **Instruction**:
    - ✎ Name (custom only → `renameAgent`, then route to the new id);
    - ✎ Description (`description`);
    - ✎ System instruction (`instruction`, textarea, with the token estimate the old editor showed: `Math.ceil(chars / 4)`);
    - an **Assistant** button (custom agents only) → `agent-assistant.js`. Apply fills the page's textareas and marks the block dirty; it never writes.
  - **Tools**: ⚡ chips for each tool group (the `TOOL_GROUPS` list, labels and the mutually exclusive pairs `TOOL_MUTEX` carried over from `settings.js`) → `tools`. ✎ Deferred tools (list → `deferred_tools`).
  - **Team**: ⚡ chips from `teamCandidates` → `subagents` (an empty selection deletes the key).
  - **Skills**: ⚡ "All installed skills" toggle (no `skills` key) vs a chip list → `skills`. Shown only when `tools` includes `Skill`; otherwise a hint says to enable the Skill tool.
  - **Connectors**: ⚡ MCP server chips → `mcp_servers` (shown when `tools` includes `mcp`); ⚡ A2A peer chips → `a2a_agents`.
  - **Behaviour**:
    - ⚡ Max parallel instances select 1–10 (`max_instances`);
    - ⚡ Resumable sessions (`resumable_sessions`);
    - ⚡ Read-only (`read_only`);
    - ✎ Tool-call cap per turn (number → `max_tool_calls`);
    - ✎ Tool-call cap per call (`max_tool_calls_per_call`);
    - ✎ Per-message reminder (`turn_reminder`, textarea).
  - **Lessons**: ⚡ Learn from errors (`lessons`); the list of lessons with a delete button each (shown only when there is at least one).
  - **Advanced**: ✎ `mcp_config_path`, `permissions_config_path`.
- Built-in agent: every block is disabled except Enabled, with the banner `set.agent.builtinReadonly`.

- [ ] **Step 1:** Implement the page and move the assistant. Add i18n keys (reuse the `set.agent.*` wording). Run `make i18n`.
- [ ] **Step 2: Browser check** (same setup as Task 3):
  - open an agent with no skills, team or MCP servers, open every block, go back: no PUT in the network log;
  - change Model and then Resumable within a second: one PUT, one toast, and Undo restores both;
  - edit the description and press Escape: Keep editing / Discard;
  - rename an agent that a squad names: the squad shows the new name;
  - the Team picker does not offer an agent that has this one in its team;
  - a built-in agent is read-only except Enabled;
  - the assistant opens and Apply fills the textarea without writing;
  - a phone width (390px) is readable.
- [ ] **Step 3:** Run `make web-test`. Expected: PASS.
- [ ] **Step 4:** Commit `feat(settings): agent detail page`.

### Task 5: Squad, plugin and fleet-settings pages

**Files:**
- Modify: `web/settings/agents.js`, `web/i18n/*.json`

**Interfaces:**
- **Squad page `squad:<name>`.**
  - ✎ Name (`renameSquad`; refused for the squad named `system`; the router squad is leaderless, so already read-only), ✎ Description.
  - ⚡ Leader select (enabled agents with `leader: true`, plus "None — run a single agent directly" = `"none"`). Choosing `none` keeps only the first member. A leader is removed from `members`.
  - ⚡ Member chips.
  - ⚡ Hidden toggle (`hidden`).
  - **Leaderless squads are read-only except Hidden**, as in the old editor (`isSystemSquad` in `settings.js`: leader empty or `none` — Omnis, Helper, Session Search). Choosing None on an editable squad therefore makes it read-only from then on; the page warns before writing it (`uiConfirm`). The `system` squad keeps its name (rename refused) but its other fields stay editable.
- **Plugin page `plugin:<name>`.**
  - Version and description.
  - The enable toggle (same call as the row).
  - Its agents, as rows linking to `agent:<name>`.
  - Its skills and hooks counts.
  - Its MCP servers (`mcp_servers`, read-only).
- **Fleet settings page `fleet`:**
  - ✎ `serper_key`, `serpapi_key` (password inputs with show/hide and the **Test** button calling `POST /api/providers/websearch-test {provider, key}`). Saving asks for confirmation: `store.save(…, {confirm})`.
  - ✎ `bash_timeout_seconds` (number), `mcp_config_path`, `permissions_config_path`.
  - A hint: other fleet keys (`router_squad`, `start_squad`, `turn_budget`, `lessons`, `mcp_deferred_budget`, `plugin_mcp_servers`, `disabled_plugins`) are edited through **Edit as JSON**.

- [ ] **Step 1:** Implement. Add i18n keys. Run `make i18n`.
- [ ] **Step 2: Browser check:**
  - set a squad's leader to None: a confirmation first, then the page becomes read-only except Hidden, and Undo restores the leader;
  - the Helper squad page is read-only except Hidden;
  - Hidden then Undo;
  - renaming the `system` squad is refused;
  - the fleet-settings key Test reports a failure for a bad key;
  - saving a key asks first.
- [ ] **Step 3:** Run `make web-test`. Expected: PASS.
- [ ] **Step 4:** Commit `feat(settings): squad, plugin and fleet settings pages`.

### Task 6: Docs

**Files:**
- Modify:
  - `CLAUDE.md` ("Settings dialog": the modules table gains `agents-model.js`, `agents.js` and `agent-assistant.js`; Agents & squads is rewritten; the agent-ETag GOTCHA is now fixed, so replace it with the authored-view rule and `ConfiguredModelRef`; "Agent-instruction drafting assistant" points to the new module);
  - `web/docs/04-settings-panel.md`;
  - every `web/docs/*.md` page that names the old Fleet / Squads / Globals / Remotes sub-tabs (grep `Fleet`, `Globals`, `sub-tab`).

- [ ] **Step 1:** Update the files above.
- [ ] **Step 2:** Run `make web-test` and `go test ./server ./agent`. Expected: PASS.
- [ ] **Step 3:** Commit `docs(settings): Agents & squads section`.

---

## Rulings made while planning

- **The squad graph view is not ported.** It is a visualisation; every squad field stays editable on the squad page. Cost if wrong: one more view to rebuild later.
- **Agent order (Move up / Move down) is dropped.** Lists are sorted by name. The order of `agents` in `agents.json` affects nothing at resolution except which agent `synthesizeDefaultSquad` picks as leader, and that only when no squad is declared. Cost if wrong: one ⋯ item to add back.
- **No synthesised default squad in the editor.** The old editor added the `system` squad to the document when it was missing and marked the form dirty, which wrote it on the next save. The server's GET already returns the resolved squads when none is declared. Cost: none expected.
- **The Globals sub-tab becomes a "Fleet settings" page.** It is reached from the section ⋯ menu, and its search-provider keys are treated as sensitive (confirmation before save), like the provider credentials in the spec.

## Left for later plans

- Deleting the legacy agent renderers: they stay in `settings.js` (unreachable) until plan 9 removes the file.
- Remote agent / squad browsing: plan 8 (Registries).
