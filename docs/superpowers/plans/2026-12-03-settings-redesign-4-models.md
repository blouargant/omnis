# Settings redesign — Plan 4: Models

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace the bridged Models editor (Providers / Models sub-tabs, General card) with a rewritten **Models** section: one list of providers and models, a detail page per item, a "General" page for the fleet-wide model roles, all writes through the plan-2 store. Two pieces of groundwork come first:
- the server must keep an explicit empty string where a lower layer sets a value (left open by plan 3);
- the store must say when a write needs a server restart (the embedder).

**Architecture:**
- **Server.** One small change: the agent fan-out and the section delta writer keep `""` over a non-empty lower-layer value instead of dropping it.
- **Client.** New plain-script modules in the plan-1/2/3 pattern:
  - `models-model.js`: pure. Builds the items, applies edits, computes the embedder fingerprint, finds referencers, and holds the prompt-cache default;
  - `models.js`: the section. List, provider page, model page, General page, JSON page.
  - The store gains an after-write hook, and the shell gains a persistent "Restart required" banner.
- The legacy Models renderers stay in `settings.js`, unreachable, until plan 9 deletes the file.

**Tech Stack:** Go (gin); vanilla JS (ES2020, no bundler); CSS in `web/css/settings/shell.css`; node `--test`; i18n JSON + `make i18n`.

**Spec:** `docs/superpowers/specs/2026-12-02-settings-redesign-design.md` — see Anti-goals, "List page anatomy" (Models: Providers / Models tabs; attention = provider unreachable; active = referenced by an agent or a selector), "Saving" (provider `api_key` / `base_url` are sensitive; restart-only changes keep a persistent "Restart required" banner) and "Detail page".

**Builds on plans 1–3** (done on `feat/settings-redesign`):
- **`OS.ui`.**
  - Page building blocks: `renderListPage`, `rowEl`, `detailPage`, `groupItems`, `filterItems`, `toast`.
  - Field widgets: `selectField`, `toggleField`, `editBlock`.
  - Value cleaners: `cleanList`, `cleanMap`.
  - Leave guard: `pageDirty`, `confirmLeave`.
- **`OS.store.default.section(name)`.** `load({force})`, `doc()`, `change(mutate, {confirm, message})`, `save(...)`, `onChange`, `etag()`. Errors surface through `notify({type:"error"})`.
- **The Connectors and Agents sections as models to copy.** They show:
  - the per-visit forced load;
  - kind-prefixed item routes;
  - the JSON page with its stale notice;
  - the "had a value → send it explicitly" rule of `agents-model.js` (`applyAgentEdit`), which makes a cleared or defaulted field on a shipped item stick;
  - `paintKeeping` (repaint that keeps dirty blocks and scroll).
- **Globals from app.js:** `apiFetch`, `uiConfirm`, `uiPrompt`, `tr`, `trN`. Legacy: `window.SettingsLegacy.{invalidate, restart}`.

## Global Constraints

- **Plan-1/2/3 constraints hold.**
  - No build step: scripts `defer` in `web/index.html` with `?v=`. New scripts get `?v=1` and go before `assets/settings.js`. Bump the `?v=` of every changed script and of `i18n/locales.js`.
  - Every string goes through `tr()` in `web/i18n/{en,fr,es,de}.json`, then `make i18n`.
  - Left untranslated: provider kinds (`anthropic`, `openai`, `openai_compat`, `gemini`), config keys (`context_length`, `max_output_tokens`, the price keys, `dim`), model ids and catalogue names.
  - `data-tip`, never `title`.
  - CSS tokens only, readable in `terracotta` and `terracotta-dark`.
  - Phone width < 820px: full-screen.
- **Round trip.** A write sends the `models` document as loaded, with only the touched keys changed.
  - Never add `{}` or `[]` to an item that had none.
  - Unknown keys survive any edit of another field. This includes `claude_model_map`, `override_model_ref` while the override is disabled, and a model's inline `provider`/`base_url`/`api_key` overrides.
  - A visit that changes nothing writes nothing.
  - When an item **had** a value and the user clears it, or sets it back to its default, send the value explicitly: `""`, `0`, `false`, or the toggle's boolean. Otherwise the lower layer's value comes back (plan-3 rule).
- **Saving rules.**
  - Selects, toggles and chips use `store.change` (600 ms bursts).
  - Text and number fields use `editBlock` + `store.save`.
  - Add, Delete and Duplicate use `store.save`; Delete asks first.
  - **Sensitive:** any write that changes a provider's `api_key` or `base_url`, or a model's own `api_key` / `base_url`, passes `{confirm: {title, message}}`.
  - Undo comes from the store's toast. Never use `/api/settings/rollback`.
- **Secrets.**
  - `api_key` inputs are password inputs with show/hide.
  - A Test or List call sends the key in a POST body only, never in a URL.
  - The list page never prints a key; it shows "key set" / "no key".
- **Restart.** A write (or an Undo) that changes the embedder fingerprint does two things:
  - sets `localStorage["agent_toolkit_restart_required"] = "1"`, the flag the Overview and the legacy banner already read;
  - shows the shell's "Restart required" banner, which offers **Restart now** (`SettingsLegacy.restart()`).
- **Item routes:** `provider:<name>`, `model:<name>`, `general`, `json:models`. The old id `models` resolves to this section. The Overview's unreachable-provider rows route to `provider:<ref>`.
- Work on `feat/settings-redesign` in its worktree.

## Review Focus

1. **A visit that changes nothing writes nothing.** Open the list, a provider, a model and General, then go back: no PUT. Editing one price of a shipped model writes only that key in the user layer's `models.json`. Tests: Task 2 (`applyModelEdit`), plus the browser checks of Tasks 4 and 5.
2. **Clearing a field that a lower layer sets.** Empty a shipped model's `max_output_tokens`, untick `vision` on `premium`, or clear a provider's `base_url`: the change persists and the shipped value does not come back. Tests: Task 1 (server keeps `""` / `0` / `false`) and Task 2 (client sends them).
3. **An embedder change, and its Undo.** Changing `embed_model_ref`, or the `dim` / `model` / provider connection of the embedding model, sets the restart flag and shows the banner. Changing a price does not. Tests: Task 2 (`embedderFingerprint`) and Task 3.
4. **Deleting a model or provider something still uses.**
   - A model named by an agent's `model_ref` cannot be deleted. The client refuses and names the agents. A raw `models` PUT that would leave a dangling `model_ref` answers 422 and writes nothing.
   - A model named only by `eval_model_ref` / `embed_model_ref` / `override_model_ref` / `claude_model_map`, or a provider named by a model's `provider_ref`, can be deleted after a confirm that names every referencer.
   - Nothing is rewritten in the `agent` section.
   - Tests: Task 1 (422) and Task 2 (`referencers`, `agentReferencers`).
5. **An unreachable provider.** It is grouped under Needs attention with its error, and the Overview row opens its page. Test: Task 2 (`providerItems`).

---

### Task 1: Server — an explicit empty value over a lower layer is kept

**Files:**
- Modify: `server/config.go` (`cleanAgent` loop and `isEmptyOverlayValue` use; the generic section path if it drops `""`), `internal/configedit/` (only if `DiffSection` / `DiffGeneric` drop `""` against a non-empty base)
- Test: `server/config_empty_override_test.go` (create). Use the shipped repo `config/` + `registry/` as the system layer, as `server/config_agent_shipped_noop_test.go` does.

**Interfaces:**
- Produces: in the `agent` PUT fan-out, a key whose value is `""` is **kept** in `cleanAgent` when a lower layer's merged entry for that agent declares a non-empty value for it. Otherwise `""` is still dropped, so a no-op save stays empty. Use the declared-keys data the GET already computes (`declaredAgentKeys`).
- Produces: for generic sections (`agents.json` top level, `models.json`), a `""` set over a non-empty lower-layer value persists as an override. Verify the current behaviour first. Change code only if the test fails.
- Produces: the plan-3 pre-write resolve check (`configTxn` stage → `ResolveRuntimeSettings` → roll back on failure, enforced only when the config resolved before the save) also runs for the `models` section PUT. When the configuration would no longer resolve, the PUT answers `422 {"error": <resolver message>}` and writes nothing.
- Test (add to Step 1): `TestModelsPutRefusesDanglingModelRef`. With the shipped layer, a PUT of `models` without `premium` (which shipped agents name) → 422, `models.json` unchanged in the user layer, no journal entry. A valid models PUT → 200.

- [ ] **Step 1: Write the failing tests.**
  - `TestShippedAgentTurnReminderCanBeCleared`: GET agent; set `leader`'s `turn_reminder` to `""`; PUT with If-Match → 200. GET again: `leader` has no reminder (resolved `turn_reminder` empty). The user layer's `leader/agent.json` holds `"turn_reminder": ""`.
  - `TestShippedAgentDescriptionCanBeCleared`: the same for a shipped agent whose `description` comes from its `agent.json` (not from frontmatter).
  - `TestNoOpStillWritesNothing`: re-run the existing `TestShippedAgentSectionNoOpWritesNothing` unchanged; it must still pass.
  - `TestModelsFieldCanBeClearedOverSystem`: seed a system `models.json` with a model `{"max_output_tokens": 4096, "vision": true, "provider_ref": "p"}` and a provider `p` with `base_url: "https://x"`.
    - PUT the model with `max_output_tokens: 0` and `vision: false`, and the provider with `base_url: ""` → GET: the model shows `0` and `false`, the provider shows `""`.
    - Model resolution (`agent.ResolveRuntimeSettings`) still succeeds.
  - `TestFleetKeyCanBeCleared`: system `agents.json` with `serper_key: "SERPER_KEY"`; PUT the agent section with `serper_key: ""` → GET shows `""`.
- [ ] **Step 2:** Run `go test ./server -run 'CanBeCleared|NoOpStill'`. Expected: FAIL on the cases the code drops today. Record which ones in the report.
- [ ] **Step 3:** Implement the minimal change.
- [ ] **Step 4:** Run `go test ./server ./agent ./internal/configedit`. Expected: PASS.
- [ ] **Step 5:** Commit `fix(server): keep explicit empty overrides; resolve check on the models PUT`.

### Task 2: Models model (pure)

**Files:**
- Create: `web/settings/models-model.js`
- Test: `web/tests/settings_models_model.test.mjs`

**Interfaces:**
- Consumes: `OS.ui.groupItems` (view only).
- Produces `providerItems({doc, health})` → `Item[]`.
  - `Item = {id: "provider:<name>", kind: "provider", name, meta, state, reason?, error?}`.
  - `state` is `attention` when `health.providers` has `ok === false` for that ref; the reason is `unreachable` and `error` is its message. Otherwise `active` when a model's `provider_ref` names it (case-insensitive), else `inactive`.
  - `meta` = `<kind> · <host of base_url or "default endpoint"> · <"key set" | "no key">`. The key value never appears.
- Produces `modelItems({doc, agents, health})` → `Item[]`. `agents` is the `agents` array of the `agent` section.
  - `Item = {id: "model:<name>", kind: "model", name, meta, embedding, state, usedBy: string[]}`.
  - `usedBy` lists the agents whose `model_ref` names it, plus `/goal evaluator` for `eval_model_ref`, `embedder` for `embed_model_ref`, `override` when `override_model_enabled` and `override_model_ref` names it, and `Claude <alias>` for each `claude_model_map` entry naming it.
  - `state` is `attention` when its provider is unreachable, else `active` when `usedBy` is non-empty, else `inactive`.
  - `meta` = `<provider_ref> · <model id>` plus `· <context_length/1000>k` when set, plus `· embedding · dim <dim>` for an embedding model.
- Produces `applyProviderEdit(provider, values)` and `applyModelEdit(model, values)`, using the plan-3 rule.
  - Each value in `values` is set.
  - An empty value (`""`, `undefined`, `null`, empty list or map) deletes the key **unless the item had a non-empty value for it**. In that case `""` / `0` / `false` / `[]` is sent explicitly, typed like the old value.
  - A key absent from `values` is never added.
  - Model toggles:
    - `disable_streaming`: Streaming on → delete when it was absent; `false` when it was `true`.
    - `prompt_cache`: send it when it differs from `promptCacheDefault(kind)`; otherwise delete it, or send the default explicitly when the item had a value.
    - `vision`: always the explicit boolean.
- Produces `promptCacheDefault(kind)` → `kind === "openai_compat"`.
- Produces `embedderFingerprint(doc)` → string. It ports the legacy `web/settings.js` `embedderFingerprint` (~line 10190) unchanged:
  - `""` when there is no `embed_model_ref`;
  - otherwise `ref|kind|base_url|api_key|model|dim`, resolved through the provider.
- Produces `referencers(doc, agents, name, kind)` → string[].
  - For a model: the `usedBy` list above.
  - For a provider: the models whose `provider_ref` names it.
- Produces `agentReferencers(agents, name)` → string[]: the agents whose `model_ref` names the model (case-insensitive). The UI refuses Delete while it is non-empty.
- Produces `newProvider(kind)` → `{kind}` and `newModel(providerRef, modelId)` → `{provider_ref, model}`.
- Produces `modelsSearchEntries(items)` → `[{label, path, keywords, route}]`.
- Exported as `window.OmnisSettings.modelsModel` and `module.exports`.

- [ ] **Step 1: Write the failing tests:**
  - `applyModelEdit({model:"m"}, {context_length: undefined})` deep-equals `{model:"m"}`.
  - `applyModelEdit({max_output_tokens: 4096}, {max_output_tokens: undefined})` deep-equals `{max_output_tokens: 0}`.
  - `applyModelEdit({vision: true}, {vision: false})` gives `{vision: false}`.
  - `applyModelEdit({x_unknown: 1, model: "a"}, {model: "b"})` keeps `x_unknown`.
  - `applyProviderEdit({kind:"openai", base_url:"u"}, {base_url: ""})` gives `{kind:"openai", base_url:""}`.
  - `promptCacheDefault("openai_compat")` is true and `("openai")` is false. A toggle equal to the default deletes the key when it was absent.
  - `embedderFingerprint`:
    - a price change → same string;
    - `dim`, `model`, `embed_model_ref` or the provider's `base_url` changed → different string;
    - no `embed_model_ref` → `""`.
  - `modelItems`:
    - an agent's `model_ref` `"Premium"` marks `premium` active (case-insensitive);
    - `claude_model_map: {sonnet: "high"}` gives `high` the usedBy `Claude sonnet`;
    - an unreachable provider marks its models attention.
  - `providerItems` never contains the key value in `meta`. Test with `api_key: "sk-secret"`.
  - `referencers` for a provider lists its models.
- [ ] **Step 2:** Run `node --test web/tests/settings_models_model.test.mjs`. Expected: FAIL.
- [ ] **Step 3:** Implement. Add the `<script>` tag.
- [ ] **Step 4:** Run the test file and `make web-test`. Expected: PASS.
- [ ] **Step 5:** Commit `feat(settings): models model`.

### Task 3: Restart-required writes (store hook + shell banner)

**Files:**
- Modify: `web/settings/store.js`, `web/settings/shell.js`, `web/css/settings/shell.css`, `web/i18n/*.json`
- Test: `web/tests/settings_store.test.mjs`, `web/tests/settings_shell.test.mjs` (extend)

**Interfaces:**
- Produces: `createStore(deps)` accepts `deps.afterWrite(section, beforeDoc, afterDoc)`. It is called after every successful write and every successful Undo with deep copies of the two docs, and is never called after a refused or failed write. The default instance wires it to a function that does two things, only for `section === "models"`:
  - calls `OS.modelsModel.embedderFingerprint` on both docs;
  - on a difference, calls `OS.shell.requireRestart()`.
- Produces `OS.shell.requireRestart()`. It:
  - sets `localStorage["agent_toolkit_restart_required"] = "1"`;
  - shows a persistent banner at the top of `.settings-modal-page`: `set.restart.message` + a **Restart now** button (`SettingsLegacy.restart()`) + a dismiss ✕ that hides it for this dialog visit only;
  - shows the banner on every page while the flag is set.
- The banner is the same mechanism the legacy editor uses (`placeBanner` / `showBanner` in `settings.js`). If the legacy banner can be shown from the shell by calling an exposed legacy function, reuse it rather than building a second banner; say which in the report.

- [ ] **Step 1: Write the failing tests:**
  - store: `afterWrite` is called once with the pre-group and post-group docs after a grouped write, once after an Undo (with the docs swapped), and not after a 409 or an error.
  - shell: `requireRestart()` sets the flag (stub `localStorage`).
- [ ] **Step 2:** Run the two test files. Expected: FAIL.
- [ ] **Step 3:** Implement. Add i18n keys `set.restart.{message,now,dismiss}` (en/fr/es/de), then `make i18n`.
- [ ] **Step 4:** Run the tests and `make web-test`. Expected: PASS.
- [ ] **Step 5:** Commit `feat(settings): restart-required writes`.

### Task 4: Models list page, provider page, General page

**Files:**
- Create: `web/settings/models.js`
- Modify:
  - `web/settings/nav.js`: `models` is no longer bridged;
  - `web/settings/overview.js`: unreachable providers route to `provider:<ref>`;
  - `web/index.html`;
  - `web/i18n/*.json`;
  - `web/css/settings/shell.css`.

**Interfaces:**
- Consumes: Tasks 2–3, `OS.store.default.section("models")`, `("agent")` (read-only, for `agents`).
- Produces: `registerSection("models", {title, render(host, route), search})`. Item routes are handled in this file; the model page comes in Task 5, behind a tiny placeholder until then.
- **Loading on each visit (forced).** Load these in parallel:
  - the `models` doc;
  - the `agent` doc;
  - `GET /api/providers/health`.

  Health may take up to 12 s per unreachable provider. Paint without it first, then repaint when it answers, but only if the page is still on screen (as the Overview does).
- **List.** Tabs Providers / Models, remembered for the session. Groups: Needs attention, Active, Inactive.
  - Provider rows:
    - badges: kind (neutral), `Unreachable` (error);
    - primary action **Test**: `POST /api/providers/test {ref}` → toast "<n> models reachable" or the error;
    - ⋯ menu: Open, Duplicate (`<name>-copy`), Delete (confirm naming `referencers`).
  - Model rows:
    - badges: `Embedding` (info), `Vision`, `Override` (when it is the override model);
    - meta and "Used by …";
    - ⋯ menu: Open, Duplicate, Delete.
    - Delete is disabled while `agentReferencers` is non-empty; its tip names the agents.
    - Otherwise Delete asks for confirmation, naming `referencers`; references are **not** rewritten, and the confirm says so.
    - A 422 from the server shows as an error toast with its message.
- **Section ⋯ menu:**
  - **Add provider…**: name (lower-cased, new) + kind select → `newProvider` → open it;
  - **Add model…**: name, provider select, model id. Refused with a toast when there is no provider. Opens the model;
  - **General**: route `general`;
  - **Edit as JSON**: `json:models`, the JSON page pattern of plans 2–3.
- **Provider page `provider:<name>`.**
  - ⚡ Kind select.
  - ✎ Base URL and ✎ API key in one `editBlock`. Its Save passes `confirm`.
  - Help line: a value written in capitals is read as an environment variable name.
  - **Test connection** button. It POSTs the **edited, unsaved** values to `POST /api/providers/test {ref, kind, base_url, api_key}` (blank fields fall back to the saved provider, as the server already does) and shows the result inline.
  - "Used by" list of its models, linking to `model:<name>`.
  - Health error, when unreachable.
- **General page `general`.**
  - ⚡ **Use one model for all agents** toggle (`override_model_enabled`) + ⚡ override model select (`override_model_ref`; the ref is kept while disabled).
  - ⚡ /goal evaluator select (`eval_model_ref`, chat models; "Leader's model" deletes the key).
  - ⚡ Internal embedding model select (`embed_model_ref`, embedding models only; "None" deletes the key). Hint: changing it needs a restart.
  - ✎ Claude model aliases: a map `editBlock` over `claude_model_map` (alias → catalogue model), with the built-in defaults `haiku→hosted, sonnet→high, opus→premium` shown as a hint.

- [ ] **Step 1:** Implement the list, provider, General and JSON pages. Add i18n keys `set.models.*` in en/fr/es/de, reusing the wording of the `set.model.*` strings. Run `make i18n`.
- [ ] **Step 2: Browser check.** Use the worktree server with the repo `config/` + `registry/` as the system layer, a fresh temp `OMNIS_HOME`, no token and `env -u OMNIS_CONFIG_PATH`; see the plan-3 reports for the working launch command. Check:
  - the shipped providers and models appear in the right groups;
  - opening each page and going back sends no PUT;
  - changing the evaluator model and then the override toggle within a second sends one PUT, and Undo restores both;
  - editing a provider key asks first;
  - Test connection with a wrong URL reports the error;
  - choosing another embedding model shows the restart banner, sets the flag, and the Overview lists the restart;
  - Delete of `premium` is disabled and names the agents using it;
  - Delete of `hosted` (when no agent names it) asks and names the `/goal evaluator`;
  - a raw JSON save removing `premium` answers 422 and writes nothing.
- [ ] **Step 3:** Run `make web-test`. Expected: PASS.
- [ ] **Step 4:** Commit `feat(settings): Models list, provider and General pages`.

### Task 5: Model page

**Files:**
- Modify: `web/settings/models.js` (or a new `web/settings/models-pages.js` if `models.js` would pass ~1500 lines), `web/css/settings/shell.css`, `web/i18n/*.json`

**Interfaces:**
- **Page `model:<name>`.** Crumbs: Models › name. ⋯ menu: Duplicate, Delete, Edit as JSON (`json:models:<name>`).
- **Connection block.**
  - ⚡ Provider select (`provider_ref`).
  - ✎ Model id (`model`), with a **List models** button. It calls `POST /api/providers/models {provider_ref}` (the key stays server-side) and shows a filterable picker. Picking an id fills the field and, from the LiteLLM metadata the response carries (`context_length`, the prices, `dim`, `embedding`), pre-fills only the fields that are empty. The user still presses Save.
- **Limits and prices block** (✎ `editBlock`, numbers): `context_length`, `max_output_tokens` (empty = none), and the four price fields. Each has the legacy tooltip (`set.model.maxOutputTip`, `cachedInputTip`, `cacheCreationTip`).
- **Behaviour block:**
  - ⚡ Streaming (`disable_streaming`);
  - ⚡ Prompt cache (tri-state through `promptCacheDefault` of the provider's kind; shows "default for <kind>");
  - ⚡ Vision.
- **Embedding block:**
  - ⚡ Embedding model toggle (`embedding`);
  - when on, ✎ `dim` with a **Detect** button (`POST /api/providers/embedding-dim {provider_ref, model}`, which fills the field).
  - Hint: embedding models are not offered to agents.
- **Used by** line from `referencers`, linking to `agent:<name>` and to `general`.
- Writes go through `applyModelEdit`. A change to `dim`, `model` or `provider_ref` of the current embedding model triggers the restart banner through Task 3's hook (nothing to do here).

- [ ] **Step 1:** Implement. Add i18n keys. Run `make i18n`.
- [ ] **Step 2: Browser check** (same setup as Task 4):
  - open a model and go back: no PUT;
  - edit one price of a shipped model: the user layer's `models.json` holds only that key;
  - clear `max_output_tokens` on a shipped model that sets it: it stays cleared after a reload;
  - Streaming then Vision within a second: one PUT, and Undo restores both;
  - List models against an unreachable provider shows the error;
  - Detect dim errors cleanly when there is no credential;
  - changing `dim` of the embedding model shows the restart banner;
  - a phone width (390px) is readable.
- [ ] **Step 3:** Run `make web-test`. Expected: PASS.
- [ ] **Step 4:** Commit `feat(settings): model page`.

### Task 6: Docs

**Files:**
- Modify:
  - `CLAUDE.md`: in "Settings dialog", the modules table gains `models-model.js` and `models.js`; Models is rewritten (store `afterWrite`, `requireRestart`); the "explicit empty value kept" rule joins the "Layered deep-merge" GOTCHA family.
  - `web/docs/04-settings-panel.md`.
  - `web/docs/15-providers.md`: Models section usage.
  - `web/docs/19-agents.md`: **remove** the Models / Providers sub-tab content it still carries, and link to `15-providers.md`.

- [ ] **Step 1:** Update the files above. Check every claim against the code.
- [ ] **Step 2:** Run `make web-test` and `go test ./server ./agent`. Expected: PASS.
- [ ] **Step 3:** Commit `docs(settings): Models section`.

---

## Rulings made while planning

- **Models are not renamable.** Duplicate + Delete instead. Agents' `model_ref` lives in the `agent` section, so a rename would be a two-section write that cannot be grouped or undone as one; the legacy editor had no rename either. Cost if wrong: one ⋯ item and a two-section write to add later.
- **Deleting a model an agent still names is refused, in the client and in the server.** A dangling `model_ref` is fatal at resolution (`agent/runtime_config.go`: "references unknown model_ref"), so a delete would brick the configuration exactly like the plan-3 C1 bug. The client does not offer Delete while an agent's `model_ref` names the model, and says which agents. Task 1 extends the plan-3 resolve check to the `models` PUT as the backstop for every writer. Other references (`eval_model_ref`, `embed_model_ref`, `override_model_ref`, `claude_model_map`, a provider's models) only degrade, and the delete confirm names them. Cost if wrong: a stricter delete than the legacy editor had.
- **Plan-3 leftovers taken here:** the "emptied `turn_reminder` / `description` reverts" gap and the fleet-key clearing gap (minor M2) are both fixed by Task 1.

## Left for later plans

- Deleting the legacy Models renderers: plan 9.
- The provider-health modal in app.js (the composer banner's popup) keeps writing `models.json` without `If-Match`; it is untouched here.
