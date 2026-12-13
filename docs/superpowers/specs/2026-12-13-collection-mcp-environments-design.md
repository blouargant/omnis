# Per-collection MCP environments — design

Date: 2026-12-13. Status: draft for approval (questions answered).

## Intent

The same MCP connector exists in several environments: the IA Parc MCP server
targets one tenant, and a user works with several clusters (test, lab,
preprod). Each environment deploys its own set of tools, possibly in different
versions. The user wants a **collection** to decide which environment the
conversation uses: a "Lab" collection talks to the lab, a "Preprod" collection
to preprod — same agents, same squads.

Putting every environment on the agent is wrong (identical tool names, the
model has to pick the right one each time), and one squad per environment
multiplies squads for no reason. The collection is the natural place: it
already carries a workstream's context, memory, default squad and folder.

**Configuration must be simple for an ordinary user.** The user, not an
administrator, adds an environment, and never edits JSON or an agent.

## Goals

- A user can add environments to an existing MCP connector from Settings →
  Connectors ("Add environment": a name and a URL).
- A user picks, per collection, which environment a connector uses, from the
  collection editor.
- In a session, the agents see **the tools of the chosen environment** (its
  own list and versions) and every call goes to that environment — root agent
  and sub-agents alike.
- The user and the agent can see which environment is in use.
- Nothing changes for a connector with a single environment.

## Non-goals

- Several environments of one connector active at once in one collection.
- Environments for stdio servers (only http servers; stdio can come later).
- Choosing an environment per agent or per squad.
- Per-user environments in cookie mode (one server, many users): a separate
  project if needed (it needs a per-user MCP config layer and pool).

## Anti-goals (a failure even if it "works")

- An action reaching an environment nobody chose (e.g. preprod by accident).
- The user having to learn a new concept ("logical server", "slot") or edit
  JSON to use the feature.
- Breaking existing chats or collections when a second environment is added.

## Approaches considered

- **A — one real server per environment, the collection binds the connector
  to one of them (chosen).** Each environment is an ordinary server entry in
  `mcp_config.json`. Everything already keyed by server name keeps working
  unchanged: OAuth tokens, skills cache (skills may differ by version),
  Events, Apps, status, and permission rules (`mcp__<server>__<tool>`, so a
  user can be strict on preprod and lenient on lab). The only new runtime piece
  is a toolset that picks, per session, which environment's toolset to expose.
- **B — one server with an `environments` map.** More compact config, but
  OAuth, skills, Events, Apps, permissions and status are all keyed by server
  name; each would need an environment dimension. Much larger surface, and one
  permission rule would cover every environment.
- **C — `${input:}`-templated URL with a per-collection value.** Rejected: the
  pool resolves inputs once per server, and a single server identity has B's
  cache and permission problems.

## How it works

### Model the user sees

A **connector** (an MCP server they already have, e.g. `iaparc`) can have
**environments**. The connector's own entry is its first environment. Adding
a second environment turns on the per-collection choice for that connector.
The words in the UI are "connector" and "environment" only.

### Configuration storage (`mcp_config.json`)

Each environment is a full server entry. Proposed shape:

```json
{
  "servers": {
    "iaparc":         { "type": "http", "url": "https://test.example/mcp", "auth": "oauth",
                        "environment": { "label": "test", "default": true } },
    "iaparc-lab":     { "type": "http", "url": "https://lab.example/mcp", "auth": "oauth",
                        "environment": { "of": "iaparc", "label": "lab" } },
    "iaparc-preprod": { "type": "http", "url": "https://preprod.example/mcp", "auth": "oauth",
                        "environment": { "of": "iaparc", "label": "preprod" } }
  }
}
```

- `environment.of` names the connector (the parent entry); the parent has no
  `of`. A connector = the parent + every entry whose `of` names it.
- `environment.label` is the name shown to the user.
- `environment.default` (at most one per connector) is the environment used
  by a collection that made no choice. Absent everywhere ⇒ no default (see
  below).
- "Add environment" copies the parent's settings (type, auth, oauth, headers,
  `skills`, `apps`, `read_only`, `deferred`), sets the URL and label, and
  generates the real name `<connector>-<label slug>` (suffix on collision).
- Agents and `plugin_mcp_servers` keep naming the **connector** (`iaparc`).
  Naming an environment entry directly (`iaparc-lab`) is still allowed and
  mounts that one environment everywhere, as today.
- Layering, delta writes and tombstones are the existing `servers` map rules;
  `environment` is one more key that must round-trip through the Settings MCP
  save whitelist.

### Collection binding (`collections.json`)

The collection profile gains `mcp_environments: {"iaparc": "iaparc-lab"}`
(connector → real server name). General can have bindings too (covers CLI and
TUI, where sessions are in General). Stored like `squad`/`cwd`, migrated by
rename and dropped by delete like the other profile keys. Per owner in cookie
mode, like the rest of `collections.json`.

Resolution for a session: the collection's binding, else the connector's
default environment, else **none**. A binding naming an environment that no
longer exists resolves to none (logged), never silently to another one.

### Runtime: the environment toolset

When an agent mounts a connector that has ≥ 2 environments, `toolsForAgentConfig`
mounts one **environment toolset** instead of the server's toolset. It holds
the per-server toolsets of every environment (built as today by the pool —
`CachedToolset` or the OAuth per-owner toolset) and, in `Tools(ctx)`:

1. resolves the user-facing session id from the context (same resolution as
   the gate: `realSessionID` / `events.RootSessionFromContext`, so sub-agents
   and injected turns key correctly);
2. resolves session → collection → environment through a resolver the server
   installs (like `SetCollectionResolver`);
3. returns that environment's toolset's `Tools(ctx)`.

ADK re-evaluates `Toolset.Tools` before **every** model call
(`internal/llminternal/tools_processor.go`), and the tools returned by an
environment's toolset already call their own server, so routing the listing
is enough to route the calls. A different tool set per environment, and a
different version, comes for free.

With no environment resolved, the toolset returns no tools.

Read-only agents: an environment toolset is mounted only for environments
declared `read_only`; others are treated as "none" for that agent.

### Telling the agent

On a root that mounts a connector with environments, a short line is
appended to the instruction per model call (same placement rules as the other
per-call blocks): "MCP connector `iaparc`: environment `lab`." or "MCP
connector `iaparc` has no environment selected in this collection; its tools
are unavailable — ask the user to pick one in the collection settings." The
line is stable within a session, so the prompt cache only misses when the
environment changes.

When the environment of a session changes between two turns (the chat was
moved, or the collection's binding edited), the next request carries a note
that the environment changed, so the agent does not reuse results from the
previous one as if current.

### Deferred MCP tools

The deferral decision is per agent and per generation, from listing sizes. For
a connector with environments, the size used is the **largest** environment's
listing — stable and conservative. A deferred connector's `tool_search` covers
the resolved environment's tools. (Builder: verify `deferredMCPToolset`
composes with the environment toolset; wrapping order is the builder's call.)

### Surfaces

- **Settings → Connectors**: on an http connector's page, an "Environments"
  block: list (label, URL, sign-in state, default marker), "Add environment"
  (label + URL, then Connect if OAuth), rename label, set default / no
  default, delete (refused while a collection binds it — show which). An
  environment entry is not listed as a separate connector in the main list; it
  appears under its connector.
- **Collection editor**: a "Connectors" section with one select per connector
  that has ≥ 2 environments: `Default (<label>)` / each label / `None`.
  Hidden when no connector has environments.
- **Environment panel**: the Environment card shows `IA Parc: lab`.
- **Settings assistant / Helper**: `update_config` already reaches the keys;
  no new tool required in v1.

### Unchanged by construction

OAuth sign-in (per environment = per server), skills over MCP (each
environment's skills are cached under its own server, visible only when that
environment is resolved — builder: the skills mount must follow the same
resolution, see open points), Events and Apps (keyed by the real server),
permission rules (real server name), status.

## Decisions taken in the conversation

- Approach A.
- Environments differ in their tool sets and versions, not just URL.
- The user adds environments themselves; configuration must not require JSON.

## Calls made by the designer (to check)

- The connector's original entry is its first environment and the default, so
  adding a second environment does not change existing collections.
- A connector with no default and no binding exposes no tools (no silent
  fallback).
- Environments are http-only in v1.
- Deferral budget uses the largest environment.
- Real names generated as `<connector>-<label slug>`.

## Calls made after the builder check

- **Every place an agent names a server resolves a connector name to the
  session's environment**, not only the toolset: the `events` tools
  (`watch_event`, `list_events`, `event_cursor`), `tool_search` server-name
  queries, the loader note. A chat event subscription stores the **real**
  server it was created on, so it keeps polling that environment. A standing
  subscription created in Settings → Automations picks a real environment
  explicitly (the form lists environments under their connector).
- **"Add environment" never shares a credential.** `${input:id}` references in
  the copied headers are rewritten to new per-environment input ids (the input
  definitions are copied with them), so each environment asks for its own
  value.
- **Deferral never connects to an unchosen environment.** The size of a
  connector is the largest **cached** listing among its environments; an
  environment never listed counts as 0. Listing happens only for the
  environment a session resolves.
- **Archive keeps bindings**: `mcp_environments` is stored in `archive.json`
  with the other profile keys and restored with the collection.
- **`read_only` is a connector setting**: set on the parent, applied to every
  environment, not editable per environment (so all agents of a collection
  see the same environment).
- **Deleting the parent of a connector that still has environments is
  refused** with a message listing them; deleting an environment a collection
  binds is refused listing the collections.

## Left to the builder

- Exact JSON field names and the Settings page layout within the existing
  section patterns.
- Where the environment-change note is emitted (the collection plugin is a
  natural host).
- How skills-over-MCP visibility (`mountedSkillServers`) follows the resolved
  environment — skill dirs are per generation today, so they may need the
  same per-session resolution or a per-session hide.
- Tests: resolution order, a binding to a deleted environment, sub-agent
  routing, read-only filtering, the Settings save round-trip of
  `environment`, collection rename/delete cascade.

## Cookie mode (decided)

`mcp_config.json` and the MCP pool are shared by every user of one
omnis-server, so **environments are common to all users** in cookie mode. The
**binding is per user** (it lives in the user's own `collections.json`), so
each user picks the environment of their own collections. In cookie mode an
ordinary user cannot change a connector's **default** environment (it would
switch every other user's unbound collections); adding environments stays
allowed.
