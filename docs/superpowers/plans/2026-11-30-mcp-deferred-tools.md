# Deferred MCP Tools Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** MCP tools of an agent stay callable but are declared only once loaded through `tool_search`, automatically when the agent's MCP declarations exceed a global token budget, with a per-server `deferred` override.

**Architecture:** The pool wraps each server's ADK `mcptoolset` in a caching toolset (cache, `list_changed` invalidation, failure backoff, never fails a request). Per agent, each mounted MCP toolset is wrapped in a `deferredMCPToolset` belonging to one `mcpDeferral` group, which decides once per generation which servers to defer under the budget and wraps their tools in the existing `deferredTool`. `applyDeferredTools` binds those toolsets to the agent's `deferredSet`, so one `tool_search` covers static deferred tools and MCP tools.

**Tech Stack:** Go 1.26.10, google.golang.org/adk/v2 v2.8.0 (`tool.Toolset`, `mcptoolset.Config.Client`), github.com/modelcontextprotocol/go-sdk v1.9.0 (`mcp.ClientOptions.ToolListChangedHandler`), vanilla JS web UI.

**Spec:** [docs/superpowers/specs/2026-11-30-mcp-deferred-tools-design.md](../specs/2026-11-30-mcp-deferred-tools-design.md)

## Global Constraints

- An agent that mounts no MCP server, or whose servers are all `deferred: false`, gets a byte-identical tool list and no new `tool_search` (no-op contract).
- MCP tool names are unchanged (no prefix): permissions, hooks, audit and UI see the same names.
- A listing error never reaches ADK: `Tools()` of the wrappers never returns an error.
- Budget default **10 000** tokens; `agents.json` `mcp_deferred_budget`; env `OMNIS_MCP_DEFERRED_BUDGET` overrides; `0` disables automatic deferral.
- Size estimate per tool: `len(json.Marshal(Declaration()))/4`.
- Cache TTL **5 minutes**; failure backoff **5 s doubling, capped at 5 minutes**.
- The deferral decision is taken once per agent and generation and never changes until a reload.
- `tool_search` loads at most `toolSearchMaxResults` (12) tools per call; a query term equal to a server name scores **+2** for that server's tools.
- i18n: en/fr/es/de for every new web string; run `make i18n`; bump `?v=` of `settings.js` and `i18n` scripts in `web/index.html`.
- English only in FEATURES.md and web/docs.

## Review Focus

1. **A server unreachable at the agent's first model call** — the turn runs with the other tools; the decision treats that server as size 0 (declared, i.e. no tools) and later listings succeed without re-deciding. Test in Task 3 (`TestDecisionWithFailingServer`).
2. **A `deferred: true` server nobody searches** — it is never connected (inner `Tools` never called) for the whole session. Test in Task 3 (`TestForcedDeferredServerStaysUnconnected`).
3. **Two sessions on the same agent** — loading a tool in session A does not declare it in session B. Test in Task 4 (`TestMCPActivationIsPerSession`).
4. **An MCP tool list that grows after the decision** — the new tool appears deferred (if the server is deferred) or declared (if not), and the decision is not recomputed. Test in Task 3 (`TestDecisionFixedWhenListGrows`).
5. **A deferred tool called by name without `tool_search`** (model guessed it from the description of a previous search) — it runs and becomes declared for that session. Test in Task 4 (`TestDeferredMCPToolCallableByName`).

---

### Task 1: Configuration: `deferred` per server and the budget

**Files:**
- Modify: `internal/mcp/mcp.go` (`Server`), `internal/mcp/pool.go` (`Handle`, `configKey`, `Acquire`)
- Modify: `agent/runtime_config.go` (agents.json struct, `RuntimeSettings`, defaults, env)
- Test: `internal/mcp/mcp_test.go`, `agent/runtime_config_test.go` (new test funcs)

**Interfaces:**
- Produces: `mcp.Server.Deferred *bool` (`json:"deferred,omitempty"`); `mcp.Handle.Deferred *bool` (copied from the server; `deferred` is part of `configKey`, like `read_only`); `RuntimeSettings.MCPDeferredBudget int`; const `agent.defaultMCPDeferredBudget = 10000`.

- [ ] **Step 1: Write failing tests**
  - `TestServerDeferredParses`: `{"servers":{"a":{"command":"x","deferred":true},"b":{"command":"x","deferred":false},"c":{"command":"x"}}}` → `*a.Deferred==true`, `*b.Deferred==false`, `c.Deferred==nil`.
  - `TestConfigKeyIncludesDeferred`: two servers equal except `Deferred` (nil vs true) have different `configKey`; nil vs nil equal.
  - `TestMCPDeferredBudget`: no key → `10000`; `"mcp_deferred_budget": 0` → `0`; `"mcp_deferred_budget": 3000` → `3000`; env `OMNIS_MCP_DEFERRED_BUDGET=7000` with file `3000` → `7000`; unparseable env → file value kept and a log line.
- [ ] **Step 2: Run** `go test ./internal/mcp/ ./agent/ -run 'Deferred|Budget'` — Expected: FAIL (unknown fields).
- [ ] **Step 3: Implement** the fields; `mcp_deferred_budget *int` in the agents.json struct next to `turn_budget`; resolution next to the `TurnBudget` block (`ResolveRuntimeSettings`), env read like `OMNIS_TURN_MAX_TOOL_CALLS`. Negative values clamp to 0.
- [ ] **Step 4: Run** the same command — Expected: PASS; then `go test ./internal/mcp/ ./agent/` — PASS.
- [ ] **Step 5: Commit** `feat(mcp): deferred flag per server and the MCP deferral budget`

### Task 2: Caching toolset in the pool

**Files:**
- Create: `internal/mcp/cached_toolset.go`, `internal/mcp/cached_toolset_test.go`
- Modify: `internal/mcp/pool.go` (`Acquire` builds `mcptoolset` with its own client and wraps it)

**Interfaces:**
- Produces:
  - `type CachedToolset struct` implementing `tool.Toolset` (`Name()` = server name) and `io.Closer` (delegates to the inner toolset when it implements it).
  - `func newCachedToolset(name string, inner tool.Toolset) *CachedToolset`
  - `func (c *CachedToolset) Tools(ctx agent.ReadonlyContext) ([]tool.Tool, error)` — cached list; never returns an error.
  - `func (c *CachedToolset) Invalidate()` — next `Tools` re-lists.
  - `func (c *CachedToolset) Listed() bool` — at least one listing succeeded.
  - `func (c *CachedToolset) EstimatedTokens() int` — sum of `len(json(decl))/4` over the cached list (tools that are not `interface{ Declaration() *genai.FunctionDeclaration }` count 0).
  - `Handle.Toolset` is now the `*CachedToolset` (type stays `tool.Toolset`); add `Handle.Cached *CachedToolset`.
- Values: TTL 5 min; backoff 5 s doubling capped at 5 min, reset by a success; log on failure at most once per minute per server (`mcp: server %q: listing tools failed: %v`).

- [ ] **Step 1: Write failing tests** with a fake inner toolset counting calls and a settable clock (`c.now func() time.Time`):
  - `TestCachedToolsetListsOnce`: two `Tools` calls within TTL → inner called once, same list.
  - `TestCachedToolsetTTL`: clock + 5m1s → inner called again.
  - `TestCachedToolsetInvalidate`: `Invalidate()` → next call re-lists.
  - `TestCachedToolsetErrorKeepsLastGood`: success then error → last good list, nil error.
  - `TestCachedToolsetErrorNoListYet`: error first → empty list, nil error, `Listed()==false`.
  - `TestCachedToolsetBackoff`: error at t0 → calls at t0+1s and t0+4s do not call inner; t0+5s does; second error → next retry at +10s; cap: after enough errors the gap is 5 min.
  - `TestCachedToolsetEstimatedTokens`: two fake tools with known declarations → expected sum.
- [ ] **Step 2: Run** `go test ./internal/mcp/ -run CachedToolset` — Expected: FAIL (undefined).
- [ ] **Step 3: Implement** `CachedToolset` (mutex; a refresh in progress is single-flighted; refresh is synchronous). In `Pool.Acquire`, create `mcp.NewClient(&mcp.Implementation{Name: "omnis", Version: <build version or "dev">}, &mcp.ClientOptions{ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest){ cached.Invalidate() }})`, pass it as `mcptoolset.Config.Client`, wrap the result. The handler is created before the cached toolset exists: capture a pointer filled after construction.
- [ ] **Step 4: Run** `go test ./internal/mcp/` — Expected: PASS (existing pool tests included).
- [ ] **Step 5: Commit** `feat(mcp): cache tool listings per server, never fail a request on a listing error`

### Task 3: Per-agent deferral group and the budget decision

**Files:**
- Create: `agent/deferred_mcp.go`, `agent/deferred_mcp_test.go`
- Modify: `agent/agent.go` (`toolsForAgentConfig`, `case "mcp"`)

**Interfaces:**
- Consumes: `mcp.Handle{Name, Deferred, Cached}`, `CachedToolset.Tools/Listed/EstimatedTokens` (Task 2), `RuntimeSettings.MCPDeferredBudget` (Task 1), `deferredTool`/`deferredSet` (agent/deferred_tools.go).
- Produces:
  - `func chooseDeferredServers(sizes map[string]int, forced map[string]*bool, budget int) map[string]bool` — pure; returns server → deferred. Rule: forced true → deferred; forced false → never; automatic → while `sum(sizes of servers not deferred) > budget` (budget > 0), defer the largest automatic server still declared (ties by name ascending), recompute. Budget 0 → no automatic server deferred.
  - `type mcpDeferral struct` (one per agent per build): servers in mount order, budget, `sync.Once` decision, `set *deferredSet` bound later (Task 4), `woken map[string]bool` for forced-true servers.
  - `type deferredMCPToolset struct` implementing `tool.Toolset`: `Name()` = server name; `Tools(ctx)`:
    - forced true and not woken → `nil, nil` without calling the inner toolset;
    - else run the group decision once (lists every automatic server of the group, concurrently, via their cached toolsets), then return the inner tools, each wrapped as `&deferredTool{inner, set}` when this server is deferred (tools not implementing `runnableTool` are returned unwrapped).
  - `func (g *mcpDeferral) wake(ctx agent.ReadonlyContext, server string) []*deferredTool` — marks a forced-true server woken, lists it, returns its wrapped tools (used by `tool_search`).
  - `func (g *mcpDeferral) deferredTools(ctx agent.ReadonlyContext) []*deferredTool` — current wrapped tools of every deferred, already listed/woken server (for search).
  - `func (g *mcpDeferral) servers() []string` and `func (g *mcpDeferral) mayDefer() bool` (any server not forced false).
  - Size for the decision: `EstimatedTokens()`; a server that has not `Listed()` after its first attempt counts 0.
  - Deviation from the spec: a forced-true server's tools cannot be called by name before it is woken (nothing lists them, so their names are unknown to the model and to the dispatch map); only `tool_search` wakes it.
- In `toolsForAgentConfig`, `case "mcp"`: after the read-only filter, append `deferredMCPToolset`s (one group for the agent) instead of `h.Toolset`. Server name = `h.Name` (the agent mounts by handle name, so this is the name its config uses; deviation from the spec's "agent's own name", which only differs for two entries with identical configs, a case where mounting already uses the handle name).

- [ ] **Step 1: Write failing tests** (fake handles with fake cached toolsets):
  - `TestChooseDeferredServers` table: `{a:2000,b:3000}` budget 10000 → none; `{gh:20000,small:1500}` → `gh`; `{a:6000,b:5000,c:4000}` budget 10000 → `a` only (5000+4000 ≤ 10000); forced false `{big:30000(false), x:2000}` → `x` deferred, `big` not; forced true `{t:100(true)}` → `t`; budget 0 `{gh:20000}` → none; ties `{a:6000,b:6000}` budget 10000 → `a`.
  - `TestDecisionTakenOnce`: two `Tools` calls → decision function's listing done once per server.
  - `TestDecisionWithFailingServer` (Review Focus 1).
  - `TestDecisionFixedWhenListGrows` (Review Focus 4): after decision, the deferred server's list gains a tool → returned wrapped; non-deferred server gains one → returned plain; no re-decision.
  - `TestForcedDeferredServerStaysUnconnected` (Review Focus 2): inner `Tools` call count stays 0 across 10 `Tools` calls until `wake`.
  - `TestNoMCPDeferralIsNoOp`: all servers forced false → `Tools` returns the inner tools unchanged (same pointers).
- [ ] **Step 2: Run** `go test ./agent/ -run 'ChooseDeferred|Decision|ForcedDeferred|NoMCPDeferral'` — Expected: FAIL.
- [ ] **Step 3: Implement** as described.
- [ ] **Step 4: Run** the same, then `go test ./agent/` — Expected: PASS.
- [ ] **Step 5: Commit** `feat(agent): defer MCP servers under a per-agent token budget`

### Task 4: One `tool_search` for static and MCP deferred tools

**Files:**
- Modify: `agent/deferred_tools.go`, `agent/squad.go:408`, `agent/build_subagents.go:160`
- Test: `agent/deferred_tools_test.go` (or `agent/deferred_mcp_test.go`)

**Interfaces:**
- Consumes: `mcpDeferral` (Task 3).
- Produces: `func applyDeferredTools(patterns []string, tools []tool.Tool, toolsets []tool.Toolset) []tool.Tool` — both call sites pass their toolsets. It finds the `*deferredMCPToolset`s in `toolsets` (one group per agent), binds the group to the agent's `deferredSet`, and adds `tool_search` when there are static deferred tools **or** `group.mayDefer()`. With neither, returns `tools` unchanged.
- `tool_search` description: today's text, the static names line only when there are static tools, then one line per server that may be deferred: `<server>: MCP tools, search by keyword or by server name.`
- Search: candidates = static deferred tools + `group.deferredTools(ctx)`; a term equal (case-insensitive) to a server name adds +2 to each of that server's tools and, for a forced-true server, calls `group.wake` first; when no candidate scores and some forced-true servers are not woken, wake all of them and search once more. Each `deferredTool` from MCP records its server name (new field `server string`, empty for static).

- [ ] **Step 1: Write failing tests**
  - `TestToolSearchFindsMCPTool`: deferred server with `create_issue`, `list_repos`; `tool_search("issue")` → loads `create_issue`; next request declares it, not `list_repos`.
  - `TestToolSearchServerNameBonus`: query `"github list"` ranks `github`'s `list_repos` above another server's `list_files`.
  - `TestToolSearchWakesForcedServer`: forced-true server, query naming it → inner listed, tools loaded.
  - `TestMCPActivationIsPerSession` (Review Focus 3).
  - `TestDeferredMCPToolCallableByName` (Review Focus 5): request processing registers the tool in `req.Tools` without declaring it; calling it runs the inner tool and declares it on the next request of that session.
  - `TestApplyDeferredToolsNoMCPNoOp`: no patterns and only forced-false/no MCP toolsets → returned slice equal to input and no `tool_search`.
  - `TestToolSearchDescriptionListsServers`.
- [ ] **Step 2: Run** `go test ./agent/ -run 'ToolSearch|MCPActivation|DeferredMCP|ApplyDeferredToolsNoMCP'` — Expected: FAIL.
- [ ] **Step 3: Implement**; update both call sites.
- [ ] **Step 4: Run** `go test ./agent/ && go test ./...` — Expected: PASS; `TestPromptGoldenDefaults` unchanged (no MCP in the golden config).
- [ ] **Step 5: Commit** `feat(agent): tool_search loads deferred MCP tools`

### Task 5: Loader note, Settings control, docs

**Files:**
- Modify: `internal/mcp/protocol.go` (+ test), `agent/agent.go` (append the note), `web/settings.js` (`renderMCPList` server card), `web/i18n/{en,fr,es,de}.json`, `web/i18n/locales.js` (generated), `web/index.html` (`?v=`), `web/docs/12-mcp.md`, `internal/features/FEATURES.md`, `CLAUDE.md`
- Test: `internal/mcp/mcp_test.go`, `server/config_mcp_test.go` (new)

**Interfaces:**
- Produces: `func mcp.DeferredLoaderNote(servers []string) string` → `""` for none, else one line: `Tools of these MCP servers are loaded on demand: <a, b>. Call tool_search with a keyword or the server name before using them.` Appended by `toolsForAgentConfig` after `BuildLoaderProtocol` when the group `mayDefer()`.
- Settings: in each server card a select "Load tools" with options Auto (key removed) / Always on demand (`deferred: true`) / Always declared (`deferred: false`); mutates the server object in place like the other fields. i18n keys `set.mcp.deferred`, `set.mcp.deferredAuto`, `set.mcp.deferredOn`, `set.mcp.deferredOff`, `set.mcp.deferredHint`.

- [ ] **Step 1: Write failing tests**
  - `TestDeferredLoaderNote`: none → `""`; `["github"]` → contains `github` and `tool_search`.
  - `TestMCPConfigRoundTripKeepsDeferred`: GET → PUT of `/api/config/parsed/mcp` with a server carrying `"deferred": true` keeps it (drive the real router, like `config_hooks_test.go`).
- [ ] **Step 2: Run** `go test ./internal/mcp/ ./server/ -run 'DeferredLoaderNote|RoundTripKeepsDeferred'` — Expected: FAIL on the note (the round trip may already pass: keep the test).
- [ ] **Step 3: Implement** the note, the select, i18n (then `make i18n`), `?v=` bumps.
- [ ] **Step 4: Docs**: `web/docs/12-mcp.md` section "Tools loaded on demand" (automatic budget, `deferred`, `mcp_deferred_budget`, `OMNIS_MCP_DEFERRED_BUDGET`); FEATURES.md bullet under a new `## 2.4 (in development)` section above 2.3 (check the latest release tag first: the section must be above it); CLAUDE.md: "Deferred tools" subsection on MCP, `Server.deferred` in the `mcp_config.json` row, the env var in the table, `agents.json` row, `internal/mcp` row (caching toolset).
- [ ] **Step 5: Run** `make test && make web-test` — Expected: PASS. Check the web form in the browser (`OMNIS_WEB_DIR=$(pwd)/web`): the select shows, saving keeps the value.
- [ ] **Step 6: Commit** `feat(web): MCP deferred setting; docs for on-demand MCP tools`

### Task 6: Measurement

**Files:**
- In `../omnis-benches`: `prompt-size/` (a fake MCP server option) and `squad-bench/tasks-mcp-deferred.json` + README note. Not in omnis.

- [ ] **Step 1:** Add to `omnis-benches/prompt-size` a fake stdio MCP server of 90 tools with realistic schemas (the go-sdk test server pattern used for the ADK v2.8 smoke), mounted on the System leader; run `run.sh` on `develop` before this branch and on the branch. Expected: leader first-request tool tokens drop by roughly the server's size (~20k) with the default budget.
- [ ] **Step 2:** squad-bench task needing exactly one tool of that server (answer only that tool knows), 5 runs each on `balanced` and `premium`. Expected: the tool is found through `tool_search` and called in every run; report wrong/absent calls.
- [ ] **Step 3:** Adjust the 10k default only if Step 2 shows misses that a higher budget avoids; record the numbers in an `omnis-benches/reports/` file.
- [ ] **Step 4:** Commit in omnis-benches.
