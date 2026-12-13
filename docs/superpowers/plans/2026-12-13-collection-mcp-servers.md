# MCP servers added to a collection — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A collection lists MCP servers; every accepting agent of a conversation filed under it gets their tools at the next model call.

**Architecture:** One more toolset per accepting agent (`collectionToolset`) whose `Tools(ctx)` resolves session → collection → server list through a resolver the server installs, and returns those servers' tools from the pool handles the squad already holds. The agent's own MCP mounts are wrapped in a filter that hides a tool name the collection provides. Same per-call mechanism as the environment toolset (`agent/mcp_environments.go`).

**Tech Stack:** Go (ADK v2.8), gin, vanilla JS web UI, node tests (`make web-test`).

**Spec:** `docs/superpowers/specs/2026-12-13-collection-mcp-servers-design.md` (read its "Settled calls"; Ruling R1 below amends call 4).

## Global Constraints

- No-op contract: no collection with `mcp_servers` ⇒ prompts, tool lists, toolsets declared, pool keys byte-identical to before (the collection toolset returns nil and declares nothing; no plugin text).
- The router squad's root never gets the collection toolset.
- A read-only agent gets only `read_only` servers.
- Opt-out key `collection_connectors` (`*bool`, absent ⇒ true); only `false` is ever written.
- Unknown server name in a list ⇒ skipped, logged once per (session, server); never another server.
- Archived collection ⇒ its archived list; unreadable collections files ⇒ no servers.
- Tool-name conflicts: a collection tool replaces the agent's own tool of the same name; between collection servers the first in the list wins.
- Permissions unchanged (`mcp__<server>__<tool>`); no new gate.
- i18n: every new UI string in en/fr/es/de, `make i18n`, bump `?v=` of changed scripts in `web/index.html`.
- Docs: CLAUDE.md section "Per-collection MCP servers" next to "Per-collection MCP environments"; FEATURES.md bullet under the in-development section; `web/docs/12-mcp.md`, `web/docs/03-sessions.md`.

**Ruling R1 (amends spec call 4):** collection servers are deferred only on an agent that already carries `tool_search` (static `deferred_tools` or an MCP deferral group that may defer). Otherwise they are always declared. Reason: adding `tool_search` to every agent would change every agent's tool list and break the no-op contract. Cost if wrong: a large collection server costs prompt tokens on agents without `tool_search`.

## Review Focus

1. A session whose collection lists a server that was deleted from `mcp_config.json` → no tools from it, no error, one log line (Task 3 test).
2. A collection lists a connector parent with environments → tools of the environment the collection binds (or default/none), never the parent's own when another env is bound (Task 3 test).
3. Agent mounts `iaparc-lab`, collection lists `iaparc-test` exposing the same tool names → only `iaparc-test` tools reach the model, and `tool_search` never returns the hidden ones (Task 4 test).
4. Two concurrent sessions in different collections on the same agent → each gets its own servers' tools (Task 3 test, parallel `Tools` calls).
5. A sub-agent with `collection_connectors: false` in a collection with servers → no collection tools; its leader still gets them (Task 3/5 test).

---

### Task 1: Collection storage of `mcp_servers`

**Files:**
- Modify: `internal/sessions/collections.go` (profile, General top-level field, accessors, rename/drop/prune), `internal/sessions/archive_collections.go` (keep on archive, restore, `ArchivedMCPServers`)
- Test: `internal/sessions/collection_mcp_servers_test.go`

**Interfaces:**
- Produces:
  - profile field `MCPServers []string \`json:"mcp_servers,omitempty"\``; top-level `GeneralMCPServers []string \`json:"general_mcp_servers,omitempty"\``; `CollectionProfileData.MCPServers []string`; profile "empty" check includes it.
  - `func (c *Collections) MCPServers(collection string) []string` — copy; `""` = General.
  - `func (c *Collections) SetMCPServers(collection string, servers []string) error` — lower-cases, trims, drops empties and duplicates (first kept), empty list removes the key; unknown collection ⇒ error.
  - `func (c *Collections) ArchivedMCPServers(name string) ([]string, error)`.
  - `func (c *Collections) ServersListedBy(server string) []string` — names of active collections (and `General`) listing server (case-insensitive).
  - Restore keeps the stored list as is: a name whose server is gone is skipped at read time (Task 3 logs it), never deleted from storage.

- [ ] Write tests: set/get round-trip incl. General; dedupe + lower-case; rename collection keeps list; remove collection drops it; archive then `ArchivedMCPServers` returns it; restore brings it back; `ServersListedBy("iaparc-test")` returns `["IAParc Test"]` style canonical names and `General` when listed there; file without the keys parses unchanged and saves without them (no-op).
- [ ] Run `go test ./internal/sessions -run MCPServers` → FAIL.
- [ ] Implement, following `MCPEnvironments`/`SetMCPEnvironment`/`ArchivedMCPEnvironments`/`BindingsTo` exactly.
- [ ] Run `go test ./internal/sessions` → PASS.
- [ ] Commit `feat(sessions): mcp_servers per collection`.

### Task 2: Agent opt-out `collection_connectors`

**Files:**
- Modify: `agent/runtime_config.go` (AgentEntry `CollectionConnectors *bool \`json:"collection_connectors,omitempty"\``, RuntimeAgentConfig `CollectionConnectors bool`, `func collectionConnectorsEnabled(p *bool) bool`, copy in the clone at the `ResumableSessions` sites), `server/config.go` (cleanAgent allowlist + GET emits it when false or declared, like `lessons`), `internal/settings/tools.go` (`set_agent` key, delete when true), `web/settings/agents-model.js` (`applyAgentEdit`: default true deletes key, false sent; sent `true` explicitly only when entry had `false`), `web/settings/agents.js` (Behaviour toggle "Receives the collection's connectors"), i18n `set.agent.collectionConnectors` + tip.
- Test: `agent/runtime_config_test.go` (resolve), `server/config_agent_collection_connectors_test.go` (GET→PUT round trip keeps `false`, untouched save writes nothing), `web/tests/agents_model.test.mjs` (toggle cases).

**Interfaces:** Produces `RuntimeAgentConfig.CollectionConnectors` (true unless `false`).

- [ ] Write the three tests; run → FAIL.
- [ ] Implement.
- [ ] `go test ./agent ./server ./internal/settings && make web-test` → PASS; `make i18n`.
- [ ] Commit `feat: collection_connectors agent opt-out`.

### Task 3: `collectionToolset` and the resolver

**Files:**
- Create: `agent/collection_mcp.go`, `agent/collection_mcp_test.go`
- Modify: `agent/agent.go` (`toolsForAgentConfig`: append the toolset when `cfg.CollectionConnectors`), `agent/squad.go` (router root: call with a cfg copy whose `CollectionConnectors=false`)

**Interfaces:**
- Consumes: `mcpcfg.Handle` (Name, Toolset, Cached, ReadOnly, Deferred, Environment), `mcpcfg.ConnectorsOf`, `newEnvironmentMount`, `resolveEnvironment`, `envSessionID`.
- Produces:
  - `func SetCollectionServersResolver(f func(sessionID string) []string)` — nil clears; returns the session's collection server list (lower-cased, ordered).
  - `type collectionToolset struct` with `func newCollectionToolset(agent string, handles []*mcpcfg.Handle, readOnly bool) *collectionToolset`, `Name() string` (`"collection"`), `Tools(ctx adk.ReadonlyContext) ([]tool.Tool, error)`, `func (t *collectionToolset) Servers(sessionID string) []string` (resolved, mounted server names in list order — used by Tasks 4, 6, 7, 8), `func (t *collectionToolset) ToolNames(ctx adk.ReadonlyContext) map[string]string` (tool name → server; computed once per (session, invocation id), cached in a bounded map).
  - Resolution: list from resolver → each name matched to a handle (case-insensitive); connector parent (≥2 environments among handles) → its environment by `resolveEnvironment` (none ⇒ nothing); read-only agent skips non-`read_only` with one log per (agent, server); unknown ⇒ log once per (session, server); tool-name dedupe across collection servers, first in list wins.
- `toolsForAgentConfig` always appends the toolset when `cfg.CollectionConnectors` (it declares nothing for a session without servers); handles = `leaderMCPHandles` (the squad's global handles, spec call 2).

- [ ] Write tests with fake handles (static toolsets returning named tools): no resolver ⇒ nil; list `[a]` ⇒ a's tools; unknown name ⇒ skipped; read-only agent; connector parent bound to lab ⇒ lab's tools; two servers with tool `x` ⇒ first wins; two sessions in parallel get their own lists (`go test -race`); router root has no collection toolset (squad build test); `collection_connectors:false` sub-agent has none.
- [ ] Run → FAIL. Implement. Run `go test -race ./agent -run Collection` → PASS.
- [ ] Commit `feat(agent): collection MCP toolset`.

### Task 4: Hide the agent's own tools a collection replaces

**Files:**
- Modify: `agent/collection_mcp.go` (filter type), `agent/agent.go` (wrap the `mountConnectors` mounts before `mcpMountToolsets` when the agent has a collection toolset)
- Test: `agent/collection_mcp_filter_test.go`

**Interfaces:**
- Produces `type collectionFilteredListing struct { inner mcpListing; inner toolset; coll *collectionToolset }` implementing `mcpListing` (`Tools` drops names in `coll.ToolNames(ctx)`; `Listed`/`EstimatedTokens` delegate) and `func filterMountsForCollection(mounts []mcpMount, coll *collectionToolset) []mcpMount` replacing both `Listing` (when non-nil) and `Toolset`.
- Because deferral reads `Listing`, `deferredTools`/`tool_search` see the filtered list: a hidden name is never offered.

- [ ] Tests: agent mounts `lab` (tool `run`), collection lists `test` (tool `run`) ⇒ declared tools contain one `run`, from `test` (call it, check which fake was hit); with the agent's MCP deferred (budget tiny) `tool_search` query `run` loads `test`'s only; no collection ⇒ own tools unchanged (identity).
- [ ] FAIL → implement → PASS (`go test ./agent`).
- [ ] Commit `feat(agent): collection tools replace duplicates`.

### Task 5: Per-session deferral of collection servers (Ruling R1)

**Files:**
- Modify: `agent/collection_mcp.go`, `agent/deferred_tools.go` (`applyDeferredTools`: find a `*collectionToolset` among toolsets and give it the agent's `*deferredSet` and budget when a `tool_search` is mounted; `deferredCandidates` and the `tool_search` description also include `coll.deferredTools(ctx)`), `agent/build_subagents.go`/`agent/squad.go` only if they call `applyDeferredTools` with toolsets that omit the collection toolset.
- Test: `agent/collection_mcp_defer_test.go`

**Interfaces:**
- Produces `func (t *collectionToolset) attachDeferral(set *deferredSet, budget, ownDeclared func() int)` and `func (t *collectionToolset) deferredTools(ctx adk.ReadonlyContext) []*deferredTool`.
- Decision per (session, list signature), taken at the first `Tools` call for it and kept until the list changes: `chooseDeferredServers(sizes from Handle.Cached (Listed ⇒ EstimatedTokens, else 0), forced = Handle.Deferred, budget - ownDeclared())`. Deferred server ⇒ its tools returned wrapped `&deferredTool{inner, set, server}` (declared once activated). No `attachDeferral` ⇒ everything declared.

- [ ] Tests: agent with `tool_search`, budget 100, collection server sized 500 ⇒ tools wrapped, not declared until `tool_search` loads them; agent without `tool_search` ⇒ declared; `deferred:false` server ⇒ declared; list change ⇒ new decision.
- [ ] FAIL → implement → PASS.
- [ ] Commit `feat(agent): defer large collection servers`.

### Task 6: Tell the agent; skills; events

**Files:**
- Modify: `agent/mcp_env_plugin.go` (mount when the root has a collection toolset too; text adds one line `Collection connectors: a, b.` plus `(a replaces your c tools)` when a hide happened, and a one-time `Collection connectors changed: added X, removed Y.`), `agent/build_plugins.go` (pass the collection toolset), `agent/mcp_skills.go` (`agentSkillOptions`: when `Skill` group and a collection toolset exist, `ExtraDirsFor` adds `mcpskills.ServerDir(s)` for `coll.Servers(sid)`; the `mcp`-group requirement is waived for those), `agent/events_tools.go` (an agent holding the `events` group resolves a name among `coll.Servers(sid)` too).
- Test: `agent/mcp_env_plugin_test.go`, `agent/mcp_skills_test.go`, `agent/events_tools_test.go` (add cases).

**Interfaces:** Consumes `collectionToolset.Servers`, `ToolNames`. The line text is stable between calls for one list (prompt cache).

- [ ] Tests: line present only with servers; change note once; skill dirs follow the session; events tool accepts the collection server name.
- [ ] FAIL → implement → PASS. Commit `feat(agent): collection connectors in prompt, skills, events`.

### Task 7: Server wiring and routes

**Files:**
- Create: `server/collection_mcp_servers.go`, `server/collection_mcp_servers_test.go`
- Modify: `server/main.go` (install `agent.SetCollectionServersResolver` — same session → collection → owner-root logic as `mcpBindingResolver`, archived ⇒ `ArchivedMCPServers`, unreadable ⇒ nil), `main.go` (CLI/TUI: General's list), `server/collections.go` (PATCH `mcp_servers` incl. General; GET rows `mcp_servers`), `server/mcp_environments.go` (config-save guard: removing a server listed by an active collection ⇒ 409 with blockers, using `ServersListedBy`; archived lists do not block), `server/mcp_status.go` (`GET /api/sessions/:id/mcp`: collection servers with `from:"collection"`), `server/server.go` (route).
- Route `POST /api/collections/:name/mcp-check {servers:[...]}` → `{conflicts:[{server, with, kind:"url"|"tools", tools:[...], unchecked:bool}]}`: compares each requested server with servers mounted by accepting agents of the current generation (`Manager` → squads → agents' `MCPServers`) and with the other requested ones; URL normalised (scheme+host lower-case, trailing `/` dropped); tools from `Handle.Cached` only when `Listed()` (never connects), else `unchecked:true`.

**Interfaces:** Consumes Task 1 accessors, `agent.SetCollectionServersResolver`. Produces the routes the web uses.

- [ ] Tests (real router): PATCH sets/reads list, unknown server 400, General works; GET rows carry it; guard 409 when deleting a listed server, OK when only archived lists it; mcp-check reports url and tool conflicts and `unchecked`; ownerGuard covers the new route (cookie mode, another user's collection ⇒ 404); resolver returns archived list for an archived collection.
- [ ] FAIL → implement → PASS (`go test ./server`).
- [ ] Commit `feat(server): collection MCP servers routes`.

### Task 8: Web UI, i18n, docs

**Files:**
- Create: `web/collection-servers.js` (pure: `serverRows(servers, selected)`, `conflictText(conflicts, tr)`), `web/tests/collection_servers.test.mjs`
- Modify: `web/app.js` (collection editor: "Connectors" section always shown — checkboxes of declared servers from `GET /api/mcp/status`, the environment selects below as today; no server ⇒ one line + link opening Settings → Connectors; Save calls `mcp-check` when the selection changed and shows `uiConfirm` with `conflictText` — Validate saves, Refuse keeps the editor open; env panel Connectors card shows `from:"collection"` rows with a badge), `web/index.html` (script + `?v=`), `web/i18n/*.json` (`collections.servers.*`), `web/docs/12-mcp.md`, `web/docs/03-sessions.md`, `CLAUDE.md`, `internal/features/FEATURES.md`.

- [ ] Tests for the pure module; FAIL → implement → `make web-test` PASS; `make i18n`; `make test`.
- [ ] Commit `feat(web): pick MCP servers in the collection editor`.

### Task 9: Live check

- [ ] Fake stdio/http MCP servers (two with the same tool name) + fake model as in the environments check; collection "Test" lists server A while the leader mounts B ⇒ request log shows A's tool only, the collection line, and a change note after editing the collection. Browser: tick a server, see the conflict popup, Validate, see the env panel badge. Report results; no commit unless a fix is needed.
