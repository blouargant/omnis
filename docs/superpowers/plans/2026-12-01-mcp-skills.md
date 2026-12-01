# Skills over MCP Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Agents that mount an HTTP MCP server advertising SEP-2640 skills see that server's skills, served from a verified local copy, without ever shadowing local skills or widening permissions.

**Architecture:** `internal/mcp` gains `skills/list` + `resources/read` on the stateless client built for Events; a new `internal/mcpskills` package verifies and stores each server's skills in `$OMNIS_HOME/cache/mcp-skills/<server>/` under prefixed names and runs the sync schedule; `internal/skills.ToolsetWith` takes per-agent extra directories and hidden names; `agents.json` `plugin_mcp_servers` mounts servers on a plugin's agents; Settings shows the skills and a Sync button.

**Tech Stack:** Go 1.26.10, ADK v2.8.0 (skill toolset), go-sdk v1.9.0 (types only), gin, vanilla JS.

**Spec:** `docs/superpowers/specs/2026-12-01-mcp-skills-design.md`

## Global Constraints

- Extension `io.modelcontextprotocol/skills`; methods `skills/list` (follow `nextCursor`) and `resources/read`; `skills/get` only if needed; never `resources/directory/read`.
- Requests reuse the Events client's stateless call (`eventsCall`: headers, `_meta`, `mcpOwner`, 30 s timeout); file reads allow up to 16 MiB per response.
- Error mapping: -32601 ⇒ `ErrSkillsUnsupported`; 401 / -32024 ⇒ `ErrNeedsSignIn`; missing `${input:}` ⇒ `ErrNeedsInput`.
- A `resources: "dynamic"` skill is skipped (logged), never cached.
- Verify every file: `digest` = `sha256:` + 64 lowercase hex over raw bytes, and `size` in bytes; ≤ 512 files and ≤ 16 MiB (16,777,216 bytes) per skill; file paths stay inside the skill root (no `..`, no absolute, no backslash).
- Local name: `<server>-<name>`, lowercased, any char outside `[a-z0-9-]` ⇒ `-`, runs of `-` collapsed, ends trimmed; if > 64 chars, cut to 57 and append `-` + first 6 hex of SHA-256 of the full (uncut) name. Nested skill path ⇒ `<name>` = last path segment.
- Stored `SKILL.md`: frontmatter `name` = local name; `description` = original description (cut so the whole is ≤ 1024 chars) + ` (from MCP server <server>)`; keep only `name`, `description`, `license`, `compatibility`, `metadata`; body byte-for-byte.
- Never write `permissions.json` or `requires.json` from a server skill. Sidecar `.mcp-skill.json` = {server, uri, original name, manifest}.
- Cache root `$OMNIS_HOME/cache/mcp-skills/<server>/<local-name>/`; per-skill atomic swap (temp dir then rename); failed verification keeps the previous copy; skills no longer listed are removed after a successful sync.
- Sync: every HTTP server in the configuration whose `skills` key is not `false` (new `mcp_config.json` per-server key, `*bool`, absent = auto); at startup, then at most hourly per server, on demand, and on `mcp_auth_changed` connected; -32601 remembered as "no skills" until config reload; unchanged manifest downloads nothing.
- Owner: any owner with a usable credential (try candidates in order; `ErrNeedsSignIn`/`ErrNeedsInput` ⇒ next); none ⇒ no sync yet.
- Visibility: only agents mounting the server (its `mcp_servers`, read-only filtering as for tools) see its skills; cache dirs never join `paths.SkillsAllSearchDirs`; an explicit `skills` list still shows all mounted servers' skills; agents without the `Skill` group get none; a local skill whose name equals a server skill's local name wins (server one skipped); for an agent mounting the server, a local skill whose name equals a server skill's ORIGINAL name is hidden; the `requires` gate never applies to server skills.
- Every configured server's cache dir is created (empty) before agents are built.
- `agents.json` `plugin_mcp_servers`: map plugin → server names, appended to every agent of that plugin at conversion; unknown server dropped with a log line; default empty ⇒ byte-identical. Plugin translation note gains: "When the iapcli_* tools are available, prefer them to running iapcli in a shell." — generalised as "When MCP tools for this service are available, prefer them to running its command line in a shell."
- Web strings i18n en/fr/es/de + `make i18n`; `?v=` bumps; FEATURES.md bullet under `## 2.3 (in development)`.

## Review Focus

1. A server serving a file whose bytes don't match its digest — the previous copy stays, the bad file never reaches disk under the skill dir (Task 2 `TestSyncKeepsPreviousOnDigestMismatch`).
2. A server skill path `skill://evil/../../x/SKILL.md` or a resource `skill://evil/../../.ssh/k` — refused, nothing written outside the cache (Task 2 `TestSyncRefusesTraversal`).
3. A server shipping `permissions.json` inside a skill — never written, and the permission overlay scan never sees the cache (Task 2 `TestSyncDropsPermissionFiles`, Task 4 `TestPermissionScanIgnoresMCPSkillCache`).
4. An agent that does not mount the server — sees neither the server skills nor loses its local `iaparc` (Task 4 `TestUnmountedAgentKeepsLocalSkill`).
5. The server down at startup with a previous cache — agents still list and load the cached skills (Task 3 `TestSyncFailureKeepsCache`).

---

### Task 1: Skills client and config key

**Files:**
- Create: `internal/mcp/skills.go`, `internal/mcp/skills_test.go`
- Modify: `internal/mcp/mcp.go` (`Server.Skills *bool` `json:"skills,omitempty"`), `internal/mcp/events.go` (per-call response cap parameter or a variant of `eventsCall`), `web/settings.js` (MCP save keeps `skills`)

**Interfaces:**
- Produces:
  - `type SkillFile struct { URI, Digest string; Size int64 }`
  - `type ServerSkill struct { URI string; Frontmatter map[string]any; Resources []SkillFile; Dynamic bool }`
  - `var ErrSkillsUnsupported error`
  - `func (p *Pool) ListSkills(ctx context.Context, server, owner string) ([]ServerSkill, error)`
  - `func (p *Pool) ReadSkillFile(ctx context.Context, server, owner, uri string) ([]byte, error)` — `resources/read`, first content block: `text` (UTF-8 bytes) or `blob` (base64-decoded).
  - `func ConfiguredHTTPServers(c *Config) []Server` — HTTP servers of a config with `Skills` not explicitly false, sorted by name (`c` from `LoadMerged()`).

- [ ] **Step 1: Write failing tests** against an httptest fake: `TestListSkillsFollowsCursor` (two pages ⇒ all skills; `Mcp-Method: skills/list`); `TestListSkillsDynamic` (`"resources":"dynamic"` ⇒ `Dynamic: true`, nil Resources); `TestReadSkillFileTextAndBlob`; `TestSkillsErrorMapping` (-32601 ⇒ `ErrSkillsUnsupported`, 401 and -32024 ⇒ `ErrNeedsSignIn`); `TestReadSkillFileLargeResponse` (a 12 MiB file is read, a 17 MiB one errors "response too large"); `TestConfiguredHTTPServers` (stdio excluded, `"skills": false` excluded); `TestMCPConfigRoundTripKeepsSkills` (server package, as for `deferred`).
- [ ] **Step 2: Run** `go test ./internal/mcp ./server -run 'Skill|ConfiguredHTTP|KeepsSkills'` — FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test ./internal/mcp -race` — PASS.
- [ ] **Step 5: Commit** `feat(mcp): skills/list and resources/read on the stateless client`.

### Task 2: Verified cache

**Files:**
- Create: `internal/mcpskills/name.go`, `internal/mcpskills/cache.go`, `internal/mcpskills/cache_test.go`

**Interfaces:**
- Consumes: Task 1 types.
- Produces:
  - `func LocalName(server, name string) string` (rules in Global Constraints).
  - `func CacheRoot() string` (`paths.ConfigWriteDir()/cache/mcp-skills`), `func ServerDir(server string) string` (`CacheRoot()/<sanitised server>`).
  - `type Source interface { ListSkills(ctx, server, owner string) ([]mcp.ServerSkill, error); ReadSkillFile(ctx, server, owner, uri string) ([]byte, error) }`
  - `type Result struct { Skills []string /* local names */; Downloaded, Skipped int }`
  - `func Sync(ctx context.Context, src Source, server, owner string) (Result, error)`
  - `type Entry struct { LocalName, OriginalName, URI string }` and `func Installed(server string) ([]Entry, error)` (reads the sidecars).

- [ ] **Step 1: Write failing tests** (fake Source with in-memory skills): `TestLocalName` (`("aiforge","iaparc")` ⇒ `aiforge-iaparc`; `("My_Srv","a__b")` ⇒ `my-srv-a-b`; a 100-char name ⇒ 64 chars ending `-` + 6 hex, stable); `TestSyncWritesVerifiedSkill` (files at relative paths, `SKILL.md` name rewritten, description suffixed, extra keys dropped, body identical, sidecar present); `TestSyncKeepsPreviousOnDigestMismatch`; `TestSyncSizeMismatch`; `TestSyncRefusesTraversal`; `TestSyncLimits` (513 files or 16 MiB + 1 ⇒ skill skipped, previous kept); `TestSyncDropsPermissionFiles` (`permissions.json`, `requires.json` not written); `TestSyncUnchangedDownloadsNothing` (second sync, same digests ⇒ 0 `ReadSkillFile` calls); `TestSyncPrunesRemovedSkill`; `TestSyncSkipsDynamic`; `TestDescriptionCapped` (1100-char description ⇒ stored ≤ 1024 with suffix); `TestNestedSkillPath` (`skill://acme/billing/refunds/SKILL.md` ⇒ name `refunds`).
- [ ] **Step 2: Run** `go test ./internal/mcpskills` — FAIL.
- [ ] **Step 3: Implement.** Frontmatter is the YAML block between leading `---` lines; parse with `gopkg.in/yaml.v3` (already a dependency — check `go.mod`; if absent use the YAML parser ADK's skill package uses) and re-emit only the kept keys; the body after the closing `---` is copied as bytes.
- [ ] **Step 4: Run** `go test ./internal/mcpskills -race` — PASS.
- [ ] **Step 5: Commit** `feat(mcpskills): verified per-server skill cache`.

### Task 3: Sync scheduling and wiring

**Files:**
- Create: `internal/mcpskills/scheduler.go`, `internal/mcpskills/scheduler_test.go`, `server/mcp_skills.go`, `server/mcp_skills_test.go`
- Modify: `agent/infrastructure.go` (`Infrastructure.MCPSkills *mcpskills.Scheduler`, built in `BuildInfrastructure`, closed in `Close`), `server/main.go` (owner candidates, start), `main.go` (CLI/TUI start, single-user owner), `server/mcp_oauth.go` (`notifyAuthChanged` connected ⇒ `Trigger(server)`), `server/server.go` (routes)

**Interfaces:**
- Consumes: Tasks 1–2.
- Produces:
  - `type Status struct { Server string; Skills []string; LastSync time.Time; LastError string; Unsupported bool }`
  - `func NewScheduler(src Source, servers func() []string, owners func() []string, now func() time.Time) *Scheduler`; `Start(ctx)` (sync all now, then a ticker that syncs each server whose last attempt is ≥ 1 h old); `Trigger(server string)` (async sync now); `SyncNow(ctx, server, owner string) (Result, error)` (synchronous, given owner); `Status() []Status`; `EnsureDirs()` (creates `ServerDir` for every server); `Close()`.
  - Owner loop: for each candidate from `owners()`, `Sync`; `ErrNeedsSignIn`/`ErrNeedsInput` ⇒ next; `ErrSkillsUnsupported` ⇒ mark unsupported until `Reset()`; first success or other error ends the attempt.
  - Routes (owner-scoped): `GET /api/mcp/skills` → `{servers: [Status…]}`; `POST /api/mcp/:server/skills/sync` → `{skills: [...]}` using the caller as owner (404 unknown server; 409 unsupported; 502 other errors with a fixed message, cause logged).
  - Server owner candidates: cookie mode = distinct owners of registered sessions plus logins with a stored OAuth token dir; otherwise `[sessions.UserID()]`.
  - `Reset()` called on config reload (forget unsupported marks, re-read servers).

- [ ] **Step 1: Write failing tests**: `TestSchedulerSyncsAtStartAndHourly` (fake clock/ticker); `TestSchedulerTriesNextOwner` (first owner `ErrNeedsSignIn`, second succeeds); `TestSchedulerRemembersUnsupported` (one call until `Reset`); `TestSyncFailureKeepsCache` (cache present, source errors ⇒ files still there, Status.LastError set); `TestEnsureDirs`; `TestSkillsRoutes` (GET lists status, POST sync uses the caller, unknown 404); `TestAuthConnectedTriggersSync`.
- [ ] **Step 2: Run** `go test ./internal/mcpskills ./server -run 'Scheduler|SyncFailure|EnsureDirs|SkillsRoutes|AuthConnected'` — FAIL.
- [ ] **Step 3: Implement.** `EnsureDirs` runs before the first agent build on every surface.
- [ ] **Step 4: Run** `go test ./internal/mcpskills ./server ./agent -race` — PASS.
- [ ] **Step 5: Commit** `feat(mcpskills): sync schedule, owner fallback, routes`.

### Task 4: Per-agent visibility

**Files:**
- Modify: `internal/skills/skills.go` (`ToolsetWith` options), `agent/agent.go:233`, `agent/build_toolsets.go:35` (pass the agent's server skill dirs and hidden names), `internal/skills/deps_gate.go` (skip the gate for server skills)
- Test: `internal/skills/skills_mcp_test.go`, `agent/mcp_skills_test.go`

**Interfaces:**
- Consumes: Task 2 `ServerDir`, `Installed`.
- Produces: `type ToolsetOptions struct { Instruction string; ExtraDirs []string; Hide []string }` and `func ToolsetFor(ctx context.Context, skillNames []string, o ToolsetOptions) (tool.Toolset, error)` (`ToolsetWith` becomes a wrapper with empty ExtraDirs/Hide); a skill under an ExtraDir is visible even when `skillNames` is non-empty; a local (non-extra) skill wins over an extra one of the same name (extra skipped, logged); names in `Hide` are hidden from the local dirs only.
- The agent side computes, per agent: ExtraDirs = `ServerDir(s)` for each mounted HTTP server (respecting `read_only` like tools); Hide = original names from `Installed(s)` of those servers.

- [ ] **Step 1: Write failing tests**: `TestToolsetShowsExtraDirSkills` (explicit `skills: ["x"]` + an extra dir skill ⇒ both listed); `TestLocalWinsOverExtraSameName`; `TestHideOnlyHidesLocal`; `TestRequiresGateSkipsServerSkills`; `TestMountedAgentSeesServerSkillsAndHidesPluginCopy` (agent mounting `aiforge` lists `aiforge-iaparc`, not `iaparc`); `TestUnmountedAgentKeepsLocalSkill`; `TestPermissionScanIgnoresMCPSkillCache` (a `permissions.json` placed in the cache dir by hand is not loaded as an overlay).
- [ ] **Step 2: Run** `go test ./internal/skills ./agent -run 'Extra|LocalWins|Hide|RequiresGate|MountedAgent|UnmountedAgent|PermissionScan'` — FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test ./internal/skills ./agent ./core/permissions -race` — PASS.
- [ ] **Step 5: Commit** `feat(skills): server skills visible to the agents that mount the server`.

### Task 5: `plugin_mcp_servers`

**Files:**
- Modify: `agent/runtime_config.go` (`AgentsConfig.PluginMCPServers map[string][]string` `json:"plugin_mcp_servers,omitempty"`, merged as a map across layers), `agent/claude_plugins.go` (`convertPlugin` appends; translation note sentence), `internal/configedit` merge spec if maps need registering, `server/plugins.go` (`PluginInfo.MCPServers []string`), `web/settings.js` (Plugins block shows the list read-only), i18n
- Test: `agent/plugin_mcp_test.go`, `server/plugins_test.go`

**Interfaces:**
- Produces: plugin agents' `MCPServers` include the mapped servers; `PluginInfo.MCPServers`.

- [ ] **Step 1: Write failing tests**: `TestPluginMCPServersAppended` (`{"iapcli":["aiforge"]}` ⇒ every iapcli agent mounts `aiforge`, other plugins unchanged); `TestPluginMCPServersUnknownDropped` (log, no error); `TestPluginMCPServersAbsentByteIdentical`; `TestPluginNoteMentionsMCPTools` (the sentence present only when the plugin has mapped servers); `TestPluginsRouteReportsMCPServers`; `TestAgentsConfigRoundTripKeepsPluginMCPServers`.
- [ ] **Step 2: Run** `go test ./agent ./server -run 'PluginMCP|PluginNote|PluginsRoute|KeepsPluginMCP'` — FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test ./agent ./server ./internal/configedit -race`, `make i18n && make web-test` — PASS.
- [ ] **Step 5: Commit** `feat(plugins): plugin_mcp_servers mounts MCP servers on a plugin's agents`.

### Task 6: Settings MCP skills view and docs

**Files:**
- Modify: `web/settings.js` (Settings → MCP → a server: "Skills" block with names, last sync, last error, Sync button calling `POST /api/mcp/:server/skills/sync`; a `Skills` select Auto/Off writing the `skills` key), `web/i18n/*.json`, `web/i18n/locales.js`, `web/index.html` (`?v=`), `CLAUDE.md` (subsection "Skills over MCP" next to "MCP Events (poll)", the cache in the filesystem layout, the two config keys, routes), `web/docs/12-mcp.md`, `internal/features/FEATURES.md`
- Test: `web/tests/mcp_skills.test.mjs`

**Interfaces:**
- Consumes: Task 3 routes; Task 1 `skills` key.

- [ ] **Step 1: Write failing test**: a pure helper `skillsStatusLine(status)` (new or existing web module) → one line: `"<n> skills · synced <relative time>"`, `"not supported"` when `unsupported`, `"error: <msg>"` when `last_error`.
- [ ] **Step 2: Run** `make web-test` — FAIL.
- [ ] **Step 3: Implement** the block (textContent/escHtml only; data-tip tooltips) and the docs (what was built: naming, hiding, verification, schedule, owner fallback, `plugin_mcp_servers`, limits, untested against IA Parc until its branch is deployed).
- [ ] **Step 4: Run** `make i18n && make web-test && go test ./...` — PASS.
- [ ] **Step 5: Commit** `feat(web): MCP server skills in Settings; docs`.
