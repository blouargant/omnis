# Skills over MCP — design

Date: 2026-12-01. Step 5 of the MCP 2027 roadmap (after deferred tools, the
client layer, per-user OAuth and Events, all merged).

## Intent

Agents that work with an MCP server get that server's skills, served by the
server itself (SEP-2640, extension `io.modelcontextprotocol/skills`). First
target: the IA Parc MCP service, which serves the `iapcli` skills that today
come from the Claude Code plugin installed under `/etc/agentskills`.

The plugin stays: it also brings the `iapcli` squad, its agents and its guard
hook, which skills over MCP do not carry.

## Facts about the target (IA Parc MCP, from the user, 2026-12-01)

Source: `core/iapcli/cmd/mcp/skills.go`, branch `feat/mcp-skills` of the IA
Parc repo (not merged, not deployed).

- `skills/list` (cursor-paginated, everything fits one page) and `skills/get`
  (unknown URI ⇒ -32602) are implemented; both answers are publicly cacheable
  for one hour.
- `resources/directory/read` is **not** implemented (`directoryRead: false`):
  each list entry already carries the full manifest (URI, `sha256:` digest and
  size of every file). Every file is also a resource (`resources/list`,
  `resources/read`, `skill://<skill>/<path>`).
- Stateless HTTP, protocol 2026-07-28 with `server/discover`; handlers ignore
  the session — same request shape as the Events client.
- A valid token is required on all of `/mcp` (`sk-u-`/`sk-t-` or an exchanged
  OAuth token); no scope is checked for `skills/*`. The content is identical
  for every user.
- Eleven skills: `iaparc` and `iaparc-docs` (byte-identical to the plugin's
  except a preamble in `SKILL.md` saying commands go through the
  `iapcli_read`/`iapcli_write`/`iapcli_destructive` MCP tools, not a shell),
  `iaparc-guide` (the user guide), and eight `iapcli-<name>` skills (the
  specialists' MCP prompts; agents in the plugin).
- Markdown only (61 `.md` files; code blocks are examples). The server refuses
  to serve a skill whose frontmatter carries `allowed-tools`, `hooks`,
  `disable-model-invocation` or `model`.
- Sizes: `iaparc` 1.7 MB, `iaparc-guide` 529 KB.

## Goals

- An agent that mounts an MCP server advertising skills sees that server's
  skills in its `<available_skills>` and loads them with `load_skill` /
  reads their files with `load_skill_resource`, like local skills.
- A server skill never shadows a local skill: names are prefixed with the
  server (`<server>-<name>`), and only agents mounting that server see them.
  So the plugin's Bash-based agents keep the plugin's `iaparc`; an agent that
  works through the `iapcli_*` MCP tools sees `aiforge-iaparc`.
- Integrity: every file verified against its manifest digest and size before
  use; limits 512 files and 16 MiB per skill.
- Freshness: refreshed when the manifest changes, at most once per hour per
  server (the server's cache hint), and on demand.
- Works on every surface (server, CLI, TUI).

## Non-goals

- Executing anything a skill ships (none exists for IA Parc; omnis never
  executes skill files itself — `load_skill_resource` only reads).
- Honouring skill frontmatter that changes behaviour or rights
  (`allowed-tools`, `hooks`, `model`, `requires`, a bundled `permissions.json`):
  ignored for server skills.
- `resources/directory/read` (not needed: the manifest lists every file).
- Replacing the plugin's squad, agents or guard hook.

## Anti-goals

- A server skill changing an agent's permissions or tools.
- A server skill silently replacing a local skill of the same name.
- A tampered or truncated file being served to the model.
- Agent turns failing because the server is down: the last verified copy is
  used.

## Approaches considered

1. **Verified local copy — chosen.** omnis lists the skills, downloads their
   files with `resources/read`, verifies each digest, and stores them in a
   cache directory added to the agent's skill sources. `load_skill` and
   resource reads work unchanged and survive a server outage.
2. Read on demand through a new skill source: always fresh, but every load
   depends on the network and the token, resource reads need rewriting, and a
   1.7 MB skill is re-read each time.
3. A generic "read MCP resource" tool: simplest, but the skills would not be
   listed, which defeats the extension.

## Design

### Client (`internal/mcp/skills.go`)

- `func (p *Pool) ListSkills(ctx, server, owner string) ([]ServerSkill, error)`
  and `func (p *Pool) ReadSkillFile(ctx, server, owner, uri string) ([]byte,
  error)` (the latter = `resources/read`, text or base64 blob), built on the
  Events client's stateless JSON-RPC call (`eventsCall`: same headers,
  `_meta`, owner token via `mcpOwner`, 30 s timeout, response size cap raised
  for file reads to 16 MiB) with `Mcp-Method` set per method; `skills/list`
  follows `nextCursor`.
- `ServerSkill{URI string; Frontmatter map[string]any; Resources []SkillFile
  (or Dynamic bool when the server answers "dynamic")}`, `SkillFile{URI,
  Digest string; Size int64}`.
- -32601 ⇒ `ErrSkillsUnsupported`; 401 / -32024 ⇒ `ErrNeedsSignIn`; missing
  `${input:}` ⇒ `ErrNeedsInput` (same mapping as Events).
- A "dynamic" manifest is not cached in v1 (the skill is skipped with a log
  line): it cannot be verified.

### Cache (`internal/mcpskills/`)

- Location: `$OMNIS_HOME/cache/mcp-skills/<server>/<server>-<name>/…`
  (process-wide; content is the same for every user).
- **Naming** *(builder-check ruling, my call)*: ADK skill names allow only
  `[a-z0-9-]`, ≤ 64 characters, no leading/trailing/doubled hyphen. The local
  name is `<server>-<name>` with the server name lowercased, every other
  character mapped to `-`, runs of `-` collapsed and ends trimmed; over 64
  characters it is cut to 57 and suffixed with `-` + the first 6 hex of the
  SHA-256 of the full name. A skill whose local name equals a local
  (non-server) skill's name is skipped with a log line: local always wins.
  The directory is named like the skill. A nested skill path
  (`skill://acme/billing/refunds/SKILL.md`) uses its last segment as `<name>`.
- Each skill directory holds the files at their paths relative to the skill
  root (from the `skill://<skill-path>/` prefix), plus `.mcp-skill.json`: the
  server, the original URI, the original name, and the manifest (uri → digest,
  size) as received.
- `SKILL.md` is stored with its frontmatter `name` replaced by the local name
  and its `description` suffixed with ` (from MCP server <server>)` (the
  original description cut first so the whole stays ≤ 1024 characters), so ADK's name/directory rule holds and the origin is visible in
  the listing; the original bytes' digest is what was verified, and the
  transformation is the only change.
- Frontmatter keys other than `name`, `description`, `license`,
  `compatibility`, `metadata` are dropped from the stored `SKILL.md`; a
  `permissions.json` or `requires.json` file inside a server skill is not
  written.
- Sync is atomic per skill: files are downloaded into a temp directory,
  verified (digest and size of each; file count ≤ 512; total ≤ 16 MiB; paths
  stay inside the skill root — no `..`, no absolute), then the skill directory
  is swapped in with a rename. A failed verification keeps the previous copy
  and logs the reason.
- A skill no longer listed is removed from the cache at the next successful
  sync.
- `type Syncer` with `Sync(ctx, server, owner string) (Result, error)`:
  unchanged manifests (same digests) download nothing.

### When syncing happens

- At startup (every surface) and then at most once per hour per server, in the
  background, for every HTTP MCP server **in the configuration** (not only the
  pooled ones: a deferred server, never connected yet, still gets its skills)
  whose config does not set `"skills": false` (new per-server key in
  `mcp_config.json`; absent = auto). *(Builder-check ruling, my call.)*
- Skill descriptions do not count against `mcp_deferred_budget` (they are the
  skill catalogue, not tool declarations). A skill that refers to a deferred
  server's tools still works: the agent loads them with `tool_search`.
  A server answering -32601 is remembered as "no skills" until the next
  config reload.
- Owner for the request: the single-user owner; in cookie mode any owner
  with a usable credential for that server — a stored OAuth token, or every
  `${input:}` of its headers answered in that owner's cache — since the
  content is the same for all. None ⇒ no sync yet: retried at the hourly tick
  and on `mcp_auth_changed` connected. *(Builder-check ruling, my call.)*
- The cache directory of every configured server is created (empty) before
  the agents are built, so a skill synced after boot appears at the next
  model request without a reload (ADK lists skills on every request).
  *(Builder-check ruling, my call.)*
- `POST /api/mcp/:server/skills/sync` (owner-scoped, uses the caller's token)
  forces a sync and returns the skill names; Settings → MCP shows the server's
  skills (names, last sync, last error) with a Sync button.

### Visibility to agents

- `skills.ToolsetWith` gains the agent's extra skill directories: the cache
  directories of the HTTP MCP servers the agent mounts (its `mcp_servers`,
  read-only filtering as for tools). They are **not** added to
  `paths.SkillsAllSearchDirs`, so the permission-overlay scan, the registry
  views and every other agent never see them.
- An agent with an explicit `skills` list sees its listed skills plus all the
  skills of its mounted servers (a server's skills are part of using that
  server); an agent with no `Skill` group gets none.
- The dependency gate (`requires`) never applies to server skills.
- **Same skill locally and from a mounted server** *(builder-check ruling, my
  call)*: for an agent that mounts the server, a local skill whose name equals
  a server skill's **original** name (the plugin's `iaparc`, `iaparc-docs`) is
  hidden, so the agent sees one copy — the server's, written for the MCP tools
  it uses. Agents that do not mount the server keep the local skill. This adds
  an exclusion to the agent's skill filter.

### Who mounts the IA Parc server (decided by the user: the `iapcli` squad)

No agent mounts the IA Parc MCP server today, and Claude Code plugin agents
get no `mcp_servers` (plugin MCP declarations are ignored). The user chose the
plugin's `iapcli` squad as the users of the server and its skills.

- New `agents.json` key **`plugin_mcp_servers`**: a map plugin name → list of
  MCP server names (from `mcp_config.json`), e.g. `{"iapcli": ["aiforge"]}`.
  At plugin conversion (`convertPlugin`), every agent of that plugin gets those
  servers appended to its `mcp_servers`. Default empty ⇒ byte-identical. It
  merges across layers like other maps (a deployment sets it in `/etc/omnis`
  or the user layer); a per-agent overlay in Settings still wins field by
  field. An unknown server name is dropped with a log line (never a failed
  config). *(My call on the mechanism.)*
- Effect for the `iapcli` agents: they get the `iapcli_*` MCP tools and the
  `aiforge-*` skills; the plugin's local `iaparc` / `iaparc-docs` are hidden
  for them (rule above), so their skills consistently say "use the MCP tools".
  They keep Bash (their Claude tool set), and the guard hook still applies to
  Bash. The plugin translation note gains one sentence: "When the iapcli_*
  tools are available, prefer them to running iapcli in a shell."
- Settings → Agents → Plugins shows, per plugin, the MCP servers it mounts
  (read-only list from `plugin_mcp_servers`); editing it is a later step.

## What is left to the builder

- Exact struct names and file split; Settings layout; i18n keys.
- Whether the stored `SKILL.md` keeps the original body byte-for-byte after
  the frontmatter rewrite (it should).

## Testing

- Client against a fake HTTP server implementing `skills/list` (with a
  cursor), `skills/get`, `resources/read` (text and blob), -32601 and 401.
- Cache: digest/size mismatch keeps the old copy; path traversal refused;
  limits; unchanged manifest downloads nothing; removed skill pruned;
  frontmatter rewrite and key stripping; no `permissions.json` written.
- Agent: a root mounting the server lists `<server>-<name>` and loads it; a
  root not mounting it does not; a local skill of the original name is
  unaffected; the permission overlay scan ignores the cache.
- Live: the IA Parc test tenant once `feat/mcp-skills` is deployed.
