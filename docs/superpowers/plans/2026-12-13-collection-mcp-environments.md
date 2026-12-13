# Per-collection MCP environments Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A collection picks which environment (a real MCP server) a connector uses; agents mount the connector and, per session, see and call only that environment's tools.

**Architecture:** Each environment is an ordinary `mcp_config.json` server entry linked to its connector by an `environment` key. Agents that mount a connector with ≥ 2 environments get one *environment toolset* that, on every `Tools(ctx)` call (ADK re-evaluates toolsets before each model call), resolves session → collection binding → environment and returns that environment's own toolset listing. The collection stores its bindings in `collections.json`; the server installs the binding resolver.

**Tech Stack:** Go (ADK v2.8), gin, plain JS web UI (no build), node tests.

**Spec:** `docs/superpowers/specs/2026-12-13-collection-mcp-environments-design.md`

## Global Constraints

- Environments are **http servers only**; an `environment` key on a stdio server is ignored with a config warning.
- A binding value is a real server name, or the literal `"none"` (the user chose no environment: no tools even when the connector has a default). No binding key = use the default.
- Resolution order: collection binding → connector default → **none** (no tools). A binding to a missing environment resolves to none (logged), never to another environment.
- The connector's original entry (no `environment.of`) is its first environment.
- Generated real name for an added environment: `<connector>-<label slug>` (slug: lower case, `[a-z0-9-]`, runs collapsed), `-2`, `-3`… on collision.
- `read_only` is a connector setting: the parent's value applies to every environment (normalised at load; the env entry's own value is ignored).
- Deferral sizing: largest **cached** listing among the connector's environments; never connect to an environment the session did not resolve.
- No credential shared: `${input:id}` references copied into a new environment are rewritten to new input ids, input definitions copied with them.
- Cookie mode: environments are shared; bindings are per user; a Settings save that changes any `environment.default` is refused (409) in cookie mode.
- Deleting a connector's parent while it has environments, or an environment a collection binds, is refused (409, naming the blockers).
- No-op contract: a connector with a single environment (or a config with no `environment` key) behaves byte-identically to today.
- UI words: "connector" and "environment" only. New i18n keys in en/fr/es/de (`make i18n`, `make web-test`). English docs.

## Review Focus

1. **A session whose collection changes mid-conversation** (chat moved, binding edited): the next model call must list the new environment's tools and the agent must be told it changed — test in Task 4.
2. **A sub-agent call in an injected turn** (mailbox, schedule): the binding must resolve from the root session, not agenttool's ephemeral one — test in Task 3.
3. **An environment deleted by hand-editing `mcp_config.json` while a collection binds it**: resolution must give "none", not fall back to the default — test in Task 3.
4. **A Settings save round-trip of a connector page that does not show `environment`**: the key must survive the PUT whitelist — test in Task 6.
5. **An archived then restored collection**: its binding must come back — test in Task 2.

---

### Task 1: Config model for environments (`internal/mcp`)

**Files:**
- Modify: `internal/mcp/mcp.go` (Server struct)
- Create: `internal/mcp/environments.go`
- Test: `internal/mcp/environments_test.go`

**Interfaces:**
- Produces:
  - `type Environment struct { Of string \`json:"of,omitempty"\`; Label string \`json:"label,omitempty"\`; Default bool \`json:"default,omitempty"\` }` and `Server.Environment *Environment \`json:"environment,omitempty"\``.
  - `type Connector struct { Name string; Envs []Server }` — Envs ordered parent first, then by name; `Default() (Server, bool)`; `Has(server string) bool`.
  - `func Connectors(c *Config) map[string]Connector` — keyed by lower-cased parent name; only connectors with ≥ 2 environments.
  - `func ConnectorOf(c *Config, server string) string` — "" when the server is not part of a multi-environment connector.
  - `func NormalizeEnvironments(c *Config) []string` — returns warnings; applies the parent's `read_only` to its environments; drops (with a warning) `environment` on stdio servers, an `of` naming a missing server, an `of` naming a server that itself has `of`, and every `default` but the first (by name) of a connector.
  - `func EnvironmentName(c *Config, connector, label string) string` — the generated real name (slug + collision suffix).
- Call `NormalizeEnvironments` where `LoadMerged`/`Load` return the config (warnings logged once).

- [ ] **Step 1: Write failing tests** — `TestConnectorsGroupsParentAndEnvironments` (parent `iaparc` + `iaparc-lab{of:iaparc,label:lab}` → one connector, Envs[0].Name=="iaparc"); `TestSingleEnvironmentIsNotAConnector`; `TestNormalizeAppliesParentReadOnly`; `TestNormalizeDropsBadEnvironments` (stdio, missing parent, nested `of`, two defaults → one kept, 4 warnings); `TestEnvironmentNameSlugAndCollision` (`"Pré Prod"` → `iaparc-pr-prod`, existing name → `-2`); `TestEnvironmentRoundTripsJSON`.
- [ ] **Step 2:** `go test ./internal/mcp -run 'Environment|Connector|Normalize'` → FAIL (undefined).
- [ ] **Step 3:** Implement the types and functions above.
- [ ] **Step 4:** Same command → PASS; `go test ./internal/mcp` all green.
- [ ] **Step 5:** Commit `feat(mcp): environments of a connector in mcp_config.json`.

### Task 2: Collection bindings (`internal/sessions`)

**Files:**
- Modify: `internal/sessions/collections.go`, `internal/sessions/archive_collections.go`
- Test: `internal/sessions/collection_mcp_env_test.go`

**Interfaces:**
- Produces:
  - `collectionProfile` gains `MCPEnvironments map[string]string \`json:"mcp_environments,omitempty"\`` (connector lower-cased → real server name). The struct is no longer comparable: replace `p == (collectionProfile{})` with an `isZero()` method.
  - `CollectionProfileData.MCPEnvironments map[string]string` (copied in and out, never aliased).
  - General's bindings: top-level `collectionsFile.GeneralMCPEnvironments map[string]string \`json:"general_mcp_environments,omitempty"\``; `func (c *Collections) MCPEnvironments(collection string) map[string]string` (`""`/`General` → General's) and `func (c *Collections) SetMCPEnvironment(collection, connector, server string) error` (`server == ""` deletes the key).
  - `func (c *Collections) BindingsTo(server string) []string` — collection names (General as "General") whose binding names `server`.
  - `ArchivedCollection.MCPEnvironments map[string]string \`json:"mcp_environments,omitempty"\``, saved on archive, restored on restore.
- Rename cascade already moves the profile by key; delete already drops it.

- [ ] **Step 1: Write failing tests** — `TestSetAndReadMCPEnvironment` (collection + General); `TestEmptyServerDeletesBinding`; `TestProfileWithOnlyBindingsIsKept` (squad/cwd empty, binding set → entry kept); `TestRenameKeepsBindings`; `TestNoneBindingIsStored` (`"none"` kept, distinct from absent); `TestArchiveRestoreKeepsBindings` (Review Focus 5); `TestBindingsTo`.
- [ ] **Step 2:** `go test ./internal/sessions -run 'MCPEnvironment|Binding'` → FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** PASS; `go test ./internal/sessions` green.
- [ ] **Step 5:** Commit `feat(sessions): per-collection MCP environment bindings`.

### Task 3: Environment toolset and mounting (`agent`)

**Files:**
- Create: `agent/mcp_environments.go`
- Modify: `agent/agent.go` (`case "mcp"` of `toolsForAgentConfig`), `agent/build_toolsets.go`, `agent/deferred_mcp.go`
- Test: `agent/mcp_environments_test.go`

**Interfaces:**
- Consumes: `mcpcfg.Connectors`, `mcpcfg.Handle` (Task 1).
- Produces:
  - `func SetMCPBindingResolver(f func(sessionID string) map[string]string)` — process-wide, like `SetCollectionResolver`; nil = no bindings (CLI/TUI install their own in Task 6).
  - `func resolveEnvironment(sessionID, connector string, envs []envMember) (envMember, bool)` — binding → default → none; a binding naming a server not in `envs` → none + one log line per (session, connector).
  - `type envMember struct { Server string; Label string; Default bool; Handle *mcpcfg.Handle }`.
  - `type environmentToolset struct` implementing `tool.Toolset` (`Name()` = connector) and the `mcpListing` interface: `Tools(ctx)` resolves the user-facing session id (`steerSessionID`, then `events.RootSessionFromContext`, then `ctx.SessionID()`) and delegates to the resolved member's `Handle.Toolset.Tools(ctx)`; none → `nil, nil`. `Listed()` = any member's `Cached.Listed()`; `EstimatedTokens()` = max over members' `Cached.EstimatedTokens()` (cache only — never lists).
  - `func (t *environmentToolset) Resolved(sessionID string) (server, label string, ok bool)` — used by Tasks 4 and 6.
  - `filterMCPHandles` keeps exact-name matching; a new `mountConnectors(handles []*mcpcfg.Handle, mc *mcpcfg.Config, allow []string, readOnly bool) []mcpMount` returns, for each allowed name, either the plain handle or one environment toolset. A read-only agent keeps only `read_only` members (connector-level, so all or none).
  - `mcpToolsets` / `mcpMayDeferNames` take `[]mcpMount` (`type mcpMount struct { Name string; Deferred *bool; Listing mcpListing; Toolset tool.Toolset }`) instead of handles; a deferred connector keeps the connector name as its server name in `tool_search`.

- [ ] **Step 1: Write failing tests** (fake handles with stub toolsets returning named tools):
  - `TestEnvironmentToolsetListsBoundEnvironment` — binding lab → lab's tools only.
  - `TestEnvironmentToolsetFallsBackToDefault`, `TestEnvironmentToolsetNoneWithoutDefault` (nil tools), `TestBindingNoneMeansNoTools` (binding `"none"` + a default → nil tools).
  - `TestBindingToMissingEnvironmentIsNone` (Review Focus 3).
  - `TestEnvironmentToolsetUsesRootSessionInSubAgent` — ctx with `events.WithRootSession(ctx,"s1")` and a different ctx session id resolves s1's binding (Review Focus 2).
  - `TestEstimatedTokensNeverLists` — members' stub `Tools` must not be called.
  - `TestAgentMountingConnectorGetsOneToolset` — agent with `mcp_servers:["iaparc"]` gets one toolset named `iaparc`; a single-environment server mounts as before.
  - `TestReadOnlyAgentAndNonReadOnlyConnector`.
- [ ] **Step 2:** `go test ./agent -run 'Environment|Connector'` → FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** PASS; `go test ./agent` green (deferral tests must still pass unchanged).
- [ ] **Step 5:** Commit `feat(agent): per-session MCP environment toolset`.

### Task 4: Tell the agent, and resolve connector names elsewhere

**Files:**
- Create: `agent/mcp_env_plugin.go`
- Modify: `agent/build_plugins.go`, `agent/events_tools.go`, `agent/build_subagents.go` (pass resolution to the events tools)
- Test: `agent/mcp_env_plugin_test.go`, `agent/events_tools_test.go`

**Interfaces:**
- Consumes: `environmentToolset.Resolved` (Task 3).
- Produces:
  - Runner plugin `mcp_env` (non-router roots that mount ≥ 1 connector with environments), a BeforeModel callback appending to the system instruction, per connector: `MCP connector "iaparc": environment "lab".` or `MCP connector "iaparc" has no environment selected in this collection; its tools are unavailable. Ask the user to choose one in the collection settings.`
  - Per (session, connector) last-seen environment (bounded map, 256 sessions); when it differs from the previous call, append once: `The environment of MCP connector "iaparc" changed from "test" to "lab": results obtained before this point came from "test".`
  - `eventsTools.server(ctx, name)` maps a connector name to the session's resolved real server; none → error `MCP connector "iaparc" has no environment selected in this collection`. A chat subscription stores the real server.

- [ ] **Step 1: Write failing tests** — `TestEnvLineNamesResolvedEnvironment`; `TestEnvLineNoneTellsAgent`; `TestEnvChangeNoteOnceAfterSwitch` (Review Focus 1: two calls with binding test→lab, note on the second only, not on a third); `TestWatchEventResolvesConnectorToEnvironment`; `TestWatchEventConnectorWithoutEnvironmentErrors`.
- [ ] **Step 2:** `go test ./agent -run 'EnvLine|EnvChange|WatchEvent'` → FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** PASS; `go test ./agent -run TestPromptGoldenDefaults` unchanged (no connector ⇒ no line).
- [ ] **Step 5:** Commit `feat(agent): agents told their MCP environment`.

### Task 5: Skills of the resolved environment only

**Files:**
- Modify: `internal/skills/skills.go`, `internal/skills/extra_dirs.go`, `agent/mcp_skills.go`
- Test: `internal/skills/skills_env_test.go`, `agent/mcp_skills_test.go`

**Interfaces:**
- Produces: `ToolsetOptions.ExtraDirsFor func(ctx context.Context) []string` — when set, `resilientSource` serves extra-dir skills only from the returned dirs for that call (`ListFrontmatters`, `LoadFrontmatter`, `LoadInstructions`, `ListResources`, `LoadResource` all receive ctx). `agentSkillOptions` puts every environment's cache dir in `ExtraDirs` and sets `ExtraDirsFor` to the dirs of the servers the session resolves (plain servers always included).
- Hiding of local skills by original name (`HideFunc`) keeps using the union of environments.

- [ ] **Step 1: Write failing tests** — `TestExtraDirsForFiltersPerContext` (two dirs, ctx A sees only skill of dir A; load of B's skill from ctx A → not found); `TestAgentSkillsFollowEnvironment`.
- [ ] **Step 2:** `go test ./internal/skills ./agent -run 'ExtraDirsFor|SkillsFollowEnvironment'` → FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** PASS; `go test ./internal/skills ./agent` green.
- [ ] **Step 5:** Commit `feat(skills): MCP skills follow the session's environment`.

### Task 6: Server wiring, routes and guards

**Files:**
- Create: `server/mcp_environments.go`
- Modify: `server/main.go` (install resolver), `main.go` (CLI/TUI resolver = General's bindings), `server/collections.go` (PATCH + GET rows), `server/collection_archive.go`, `server/mcp_status.go` (`handleSessionMCP`), `server/config.go` (MCP PUT whitelist + guards)
- Test: `server/mcp_environments_test.go`

**Interfaces:**
- Consumes: Tasks 1–3.
- Produces:
  - Resolver: `agent.SetMCPBindingResolver(func(sid) map[string]string)` = session → collection (`NormalizeCollectionName`) → `collectionsFor(owner).MCPEnvironments(col)`.
  - `GET /api/mcp/environments` → `{connectors:[{name, environments:[{server,label,url,default}]}]}` (owner-scoped config read; empty list when none).
  - `PATCH /api/collections/:name` accepts `mcp_environments: {connector: server|"none"|""}` (`""` removes the binding); each other value must be an environment of that connector (400 otherwise); allowed on `General`. `GET /api/collections` rows carry `mcp_environments`.
  - `GET /api/sessions/:id/mcp` adds `environments: {connector: {server,label}|null}`.
  - MCP PUT (`PUT /api/config/parsed/mcp`): `environment` in the save whitelist; 409 `{error, blockers}` when the write removes a parent that still has environments, removes an environment `BindingsTo` returns (scan every collections root: shared + `users/*` in cookie mode), or — in cookie mode — changes any `environment.default`.

- [ ] **Step 1: Write failing tests** (drive the real router) — `TestMCPEnvironmentsRoute`; `TestPatchCollectionBindsEnvironment` (+ invalid → 400, General OK); `TestSessionMCPReportsEnvironment`; `TestMCPSaveKeepsEnvironmentKey` (Review Focus 4: GET → PUT unchanged → key still on disk); `TestMCPSaveRefusesDeletingBoundEnvironment`; `TestMCPSaveRefusesDeletingParentWithEnvironments`; `TestCookieModeRefusesDefaultChange`.
- [ ] **Step 2:** `go test ./server -run 'MCPEnvironment|BindsEnvironment|SessionMCPReports|MCPSave|CookieModeRefusesDefault'` → FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** PASS; `make test` green.
- [ ] **Step 5:** Commit `feat(server): collection MCP environment routes and guards`.

### Task 7: Settings → Connectors environments block

**Files:**
- Modify: `web/settings/connectors-model.js`, `web/settings/connectors.js`, `web/i18n/{en,fr,es,de}.json`, `web/i18n/locales.js` (generated), `web/index.html` (`?v=`)
- Test: `web/tests/connectors_env.test.mjs`

**Interfaces:**
- Consumes: `GET /api/mcp/environments`, the MCP store section, `/api/mcp/status`.
- Produces (pure, in `connectorsModel`): `environmentGroups(doc)` (parent → envs, using the same rules as `mcpcfg.Connectors`); `addEnvironment(doc, connector, {label, url}) → {doc, server}` (copies type, auth, oauth, headers, skills, apps, read_only, deferred; rewrites `${input:x}` to `${input:x-<slug>}` and copies the input definitions); `renameEnvironment(doc, server, label)`; `setDefaultEnvironment(doc, connector, server|null)`; `connectorItems` no longer lists entries with `environment.of` as separate rows.
- Page: on an http connector's page an "Environments" block — rows (label, URL, sign-in state from status, Default badge) with Rename / Set as default / Delete (server 409 shown inline with the blockers); "Add environment" form (label, URL) then a Connect button when the connector uses OAuth. In cookie mode (`/api/whoami` identity enforced via cookie) the default actions are hidden.

- [ ] **Step 1: Write failing tests** — `environmentGroups` grouping; `addEnvironment` copies settings and rewrites inputs (two environments never share an input id); `connectorItems` hides environment rows; `setDefaultEnvironment` leaves exactly one default.
- [ ] **Step 2:** `make web-test` → FAIL.
- [ ] **Step 3:** Implement; add i18n keys `set.conn.env.*`; `make i18n`.
- [ ] **Step 4:** `make web-test` → PASS.
- [ ] **Step 5:** Commit `feat(web): add environments to an MCP connector`.

### Task 8: Collection editor and environment panel

**Files:**
- Modify: `web/app.js` (`collectionContextDialog`, the General memory-only dialog, the Environment card in `registerEnvCards`), `web/css/features/dialogs.css`, `web/i18n/*.json`, `web/i18n/locales.js`, `web/index.html` (`?v=`)
- Test: `web/tests/collection_env.test.mjs` (pure helper `bindingOptions(connector, current)` exported from a small `web/collection-env.js`)

**Interfaces:**
- Consumes: `GET /api/mcp/environments`, `PATCH /api/collections/:name {mcp_environments}`, `GET /api/sessions/:id/mcp` `environments`.
- Produces: a "Connectors" section in the collection editor (and in General's dialog) with one select per connector: `Default (<label>)` (or `Default (none)`), each label, `None`; saved with the editor's Save as one PATCH of the changed keys only. Hidden when no connector has environments. Environment card shows `<Connector>: <label>` per connector (or "none selected").

- [ ] **Step 1: Write failing tests** — `bindingOptions` returns `[{value:"", label:"Default (test)"}, {value:"iaparc",…}, {value:"iaparc-lab",…}, {value:"none", label:"None"}]` in that order, the current value marked; a connector without default labels the first option `Default (none)`.
- [ ] **Step 2:** `make web-test` → FAIL.
- [ ] **Step 3:** Implement; i18n `collections.env.*`, `env.mcpEnv.*`; `make i18n`.
- [ ] **Step 4:** `make web-test` → PASS.
- [ ] **Step 5:** Commit `feat(web): pick a connector's environment per collection`.

### Task 9: Docs, feature note, live check

**Files:**
- Modify: `web/docs/12-mcp.md` (Environments section), `web/docs/03-sessions.md` (collection editor), `internal/features/FEATURES.md` (current in-development section), `CLAUDE.md` (new section "Per-collection MCP environments" + config table row + Key packages note)

- [ ] **Step 1:** Write the docs (English).
- [ ] **Step 2:** Live check: `make build`; run `bin/omnis-server` with `OMNIS_WEB_DIR=$(pwd)/web` and a temp `.agents/mcp_config.json` declaring two http test servers as one connector (use the fake MCP server of `internal/mcp` tests or two `omnis-benches/mcp-deferred` instances with different tool sets); bind collection A to env 1 and B to env 2; in each, ask the agent to list its tools → each answer names only its environment's tools; move a chat from A to B → the next answer mentions the change.
- [ ] **Step 3:** `make test && make web-test` green.
- [ ] **Step 4:** Commit `docs: per-collection MCP environments`.
