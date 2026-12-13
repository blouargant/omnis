# MCP connector default permissions — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** MCP tools run without a confirmation card by default, except tools their server marks destructive; a per-connector **Permissions** setting changes that default.

**Architecture:** A server key `permissions` in `mcp_config.json`; each MCP tool exposes its server's setting through a method (forwarded by wrappers); the permission gate clears a no-rule ask when the connector default allows the tool (also in `dontAsk` and on the MCP Apps path).

**Tech Stack:** Go, vanilla JS web UI, node tests.

**Spec:** `docs/superpowers/specs/2026-12-14-mcp-connector-default-permissions-design.md` (read the Settled calls).

## Global Constraints

- Values: `""`/absent = automatic, `"allow"`, `"read_only"`, `"ask"`; any other value ⇒ treated as `"ask"`, logged once and reported in `ConfigWarnings`.
- Decision: automatic ⇒ allow unless `destructiveHint`; allow ⇒ always; read_only ⇒ only `readOnlyHint` true; ask/invalid ⇒ never. No annotations ⇒ not destructive, not read-only.
- Applies only when no rule matched. `deny`/`ask` rules (incl. through the bare name), hooks, `plan` mode always win. Session grants, hook clearances, approval cache unchanged.
- Connector-level: `NormalizeEnvironments` copies the parent's `permissions` onto each environment.
- MCP Apps: a `destructiveHint` tool always asks (denied in `dontAsk`), even under `"allow"`.
- Every wrapper around an MCP tool forwards the new method (like `MCPAnnotations()`).
- UI: select on the connector page, part of its page form; only non-automatic values written; en/fr/es/de; `make i18n`; `?v=` bumps.
- Docs: CLAUDE.md, FEATURES.md (upgrade effect: existing servers become automatic), `web/docs/12-mcp.md`.

## Review Focus

1. A `deny` rule `mcp__srv__tool` (or `Bash(rm *)` reaching a tool named `Bash` by bare name) still denies a tool its connector allows (Task 2 test).
2. `plan` mode: an allowed-by-connector tool still does not run (Task 2 test).
3. A deferred MCP tool (wrapped `deferredTool`) gets the same default as a declared one (Task 1 test).
4. An environment of a connector whose parent says `"ask"` asks, even if the environment's own entry says nothing (Task 1 test).
5. Auto mode: a connector-allowed tool never reaches the judge; a destructive one under automatic shows the card / is denied unattended (Task 2 test).

---

### Task 1: Config, decision rule, tool method

**Files:** `internal/mcp/mcp.go` (Server field), `internal/mcp/environments.go` (copy in NormalizeEnvironments), `internal/mcp/toolset.go` (mcpTool field + method, set where `mt.server` is set ~line 99), `core/permissions/annotations.go` (pure rule + helper), `agent/deferred_tools.go` (forward), `agent/runtime_config.go` (warning), tests beside each.

**Interfaces — produces:**
- `Server.Permissions string \`json:"permissions,omitempty"\``; `func NormalizePermissions(v string) (string, bool)` (valid flag) in internal/mcp.
- `func ConnectorDefaultAllows(permissions string, ann *mcp.ToolAnnotations) bool` in core/permissions (table above; invalid ⇒ false).
- Tool method `MCPConnectorPermissions() string` on `*mcpTool` and forwarded by `*deferredTool`; helper `func ConnectorAllows(t tool.Tool) bool` in core/permissions (type-asserts the method and `AnnotationsOf(t)`; a tool without the method ⇒ false).

- [ ] Tests: the decision table (all 4 values × destructive/read-only/none annotations, invalid value); `NormalizeEnvironments` copies parent `permissions` (parent "ask", env entry empty ⇒ env "ask"); an mcpTool built for a server with `permissions:"read_only"` reports it; a deferredTool wrapping it reports the same; invalid value ⇒ ConfigWarnings entry. RED → implement → GREEN (`go test ./internal/mcp ./core/permissions ./agent`).
- [ ] Commit `feat(mcp): per-connector permissions setting and default rule`.

### Task 2: Gate

**Files:** `core/permissions/permissions.go` (NewGate default-ask step + dontAsk), `core/permissions/external.go` (CheckExternal), `agent/mcp_apps.go` (pass the server's setting), tests in core/permissions and agent.

**Interfaces — consumes:** Task 1 `ConnectorAllows(t)`, `ConnectorDefaultAllows`.
- At `decision == DecisionAsk && v.DefaultAsk`: also clear when `ConnectorAllows(t)` (log `connector ALLOW sid=… tool=…`). Runs before the auto judge.
- `dontAsk`: an `Unmatched` deny is turned into allow when `ConnectorAllows(t)`.
- `CheckExternal` gains the server's permissions value (signature change; `agent/mcp_apps.go` reads it from the pooled server config); when no rule matched (DefaultAsk, or the dontAsk unmatched deny) and not `forceAsk`, `ConnectorDefaultAllows(perm, ann)` allows. `forceAsk` (destructive) keeps today's behaviour.

- [ ] Tests (gate, with a fake MCP tool exposing the method + annotations): default mode allowed / destructive asks / "ask" asks / "read_only" only read-only passes; explicit deny rule wins; explicit ask rule wins; plan mode does not run it; dontAsk allows the allowed one and denies the rest; auto mode allowed tool never calls the judge (judge stub fails the test if called); destructive under auto unattended ⇒ denied; CheckExternal same table and destructive still asks under "allow". RED → implement → GREEN (`go test ./core/permissions ./agent`).
- [ ] Commit `feat(permissions): connector default at the no-rule step`.

### Task 3: UI, i18n, docs

**Files:** `web/settings/connectors-model.js` (page edit: write/delete `permissions`; add `"permissions"` to `ENV_COPY_KEYS`), `web/settings/connectors.js` (select in the General block of the MCP page form), `web/tests/` (model test), `web/i18n/*.json`, `web/index.html` (`?v=`), CLAUDE.md, `internal/features/FEATURES.md`, `web/docs/12-mcp.md`; check `server/config.go`'s mcp save keeps the key (round-trip test if a whitelist exists).

- [ ] Tests: model writes `permissions` only when not automatic, deletes it when set back to automatic; round trip keeps it. RED → implement → GREEN (`make web-test`, `go test ./server`), `make i18n`, `make test`.
- [ ] Commit `feat(web): Permissions select on MCP connector pages`.
