# MCP servers added to a collection — design

Date: 2026-12-13. Status: draft for approval.

## Intent

A user wants a collection's conversations to use an MCP server without
touching any agent or squad. Driving case: the IA Parc MCP targets one tenant;
the collection "IAParc Test" should use the server `iaparc-test`, a collection
"IAParc Lab" the server `iaparc-lab`. Today the only per-collection MCP choice
is the environment of a connector the agents already mount
(`2026-12-13-collection-mcp-environments-design.md`); a server no agent lists
cannot be reached from a collection, and the collection editor shows nothing
for it. That was found confusing in practice.

## Goals

- In the collection editor, pick MCP servers (from those declared in
  `mcp_config.json`) for the collection. Every conversation filed under it
  gets their tools, from the next model call.
- By default every agent of the conversation gets them: the squad root and
  every sub-agent (nested ones included). An agent can opt out with one
  setting, "Does not receive the collection's connectors".
- Adding a server that duplicates one the agents already have asks the user
  to confirm or refuse, in a popup that names the servers and tools involved.
- General (the virtual collection) can have servers too.

## Non-goals

- No change to the environments feature: connectors with environments and
  their per-collection binding stay as they are.
- No per-agent selection inside a collection (a server is for every accepting
  agent of the conversation).
- No new server declaration flow: servers are still declared in
  Settings → Connectors (or `omnis mcp add`).

## Anti-goals

- A conversation must never call a server its collection did not choose
  because of this feature (no fallback to another collection, to General, or
  to a "similar" server).
- An agent must never end up with two tools of the same name: a build failure
  or a call landing on the wrong platform is the failure this design exists
  to prevent.

## Constraints

- Tool lists change per conversation without rebuilding agents (ADK
  re-evaluates `Toolset.Tools(ctx)` at every model call).
- The router (`omnis`) never receives collection servers: it only routes.
- A read-only agent (`read_only: true`) receives only servers declared
  `read_only` — the existing rule for its own servers.
- Permissions are unchanged: a collection server's tools are evaluated as
  `mcp__<server>__<tool>` like any MCP tool.
- Cookie mode: collections are per user, servers are shared; a user's choice
  affects only that user's collections.
- No-op contract: no collection with servers ⇒ prompts, tool lists and pool
  keys byte-identical to before.

## Approaches

1. **A per-conversation toolset on each accepting agent** (chosen). Each
   agent that accepts collection connectors gets one more toolset whose
   `Tools(ctx)` resolves the conversation's collection and returns the tools
   of its servers; the agent's own MCP toolsets are filtered at the same time
   so a duplicate the user validated is replaced, not added. Same mechanism
   as the environment toolset. Cost: changing a collection's servers mid-
   conversation changes the tool list, one prompt-cache miss.
2. A copy of the squads per collection, rebuilt at reload. Rejected: memory
   and load time multiplied by the number of collections, and every change to
   a collection needs a full reload.
3. Tools on the squad root only, passed down to sub-agents. Rejected: omnis
   sub-agents do not receive tools from their caller; it would change
   delegation itself.

## Design

### Storage

- `collections.json` profile gains `mcp_servers` (ordered list of real server
  names, lower-cased). General's list is a top-level `general_mcp_servers`.
- Renamed, dropped and archived with the collection, like `mcp_environments`
  (`archive.json` keeps it; a restored collection gets it back).
- Accessors in `internal/sessions`: `MCPServers(collection)`,
  `SetMCPServers(collection, []string)`, `ArchivedMCPServers`, and the
  existing "who references server X" helper extended (`BindingsTo` or a
  sibling) so deleting a server a collection lists is guarded like an
  environment binding (409, collections named).

### Agent opt-out

- `agent.json` key `collection_connectors` (`*bool`; absent ⇒ true, only an
  explicit `false` opts out). Round-trips through the Settings GET/PUT
  whitelist and `set_agent`. Settings → Agents & squads → an agent →
  Behaviour: toggle "Receives the collection's connectors" (on by default,
  not written when on).

### Resolution (per model call)

- Session id: the same resolution as the environment toolset (steer tag →
  root session → ctx session).
- Collection: the session's collection as agents see it (archived
  collection ⇒ its archived list; unreadable files ⇒ no servers).
- Servers: the collection's list, keeping only names that exist in the
  current generation's pool. A server that is a connector parent mounts
  through its environment rule (the collection's binding, else default,
  else none). A server that is itself an environment of a connector mounts
  as a plain server.
- Read-only agent ⇒ only `read_only` servers.
- Unknown name (server deleted meanwhile) ⇒ skipped, logged once per
  session + server.

### Duplicates at run time

Duplicates are decided by tool name, over the tools the agent would get:

1. its own MCP servers (including connectors),
2. the collection's servers, in list order.

A collection tool whose name equals one of the agent's own tools replaces
it: the agent's own tool is hidden for this conversation. Between two
collection servers, the first in the list wins. Implementation: the agent's
own MCP toolsets are wrapped in a filter whose `Tools(ctx)` drops names the
collection toolset provides for that session (same per-call resolution,
computed once per call and shared between the wrappers through the call
context or a short-lived per-session cache).

The `mcp_env` plugin's per-call line is extended (or a sibling plugin added)
to tell the agent: `Collection connectors: iaparc-test (replaces your
iaparc-lab tools).` — one line, only when the collection has servers, stable
between calls (no cache churn).

### Duplicate check in the editor (popup)

- `POST /api/collections/:name/mcp-check {servers: [...]}` → `{conflicts:
  [{server, with, kind: "url"|"tools", tools: [...]}]}`. The route compares
  each requested server with: every server mounted by an agent that accepts
  collection connectors, and the other requested servers. `url`: same URL
  (normalised: scheme+host lower-case, trailing slash dropped). `tools`:
  overlapping tool names, from cached listings only — never connects; a
  server never listed yet is compared by URL only, and the popup says its
  tools could not be checked.
- Save in the collection editor calls the check first; with conflicts it
  shows a `uiConfirm` naming each server, what it collides with and the
  tools; Validate saves, Refuse returns to the editor with nothing saved.

### Everything that follows the server

- Skills published by a collection server: visible to the receiving agents
  of that conversation (`ExtraDirsFor`, as for environments).
- Deferral: collection servers count against `mcp_deferred_budget` with the
  same per-server rule, sized from cached listings only; `tool_search` finds
  them.
- OAuth: unchanged — a server without a token exposes its `connect_<server>`
  placeholder in the conversation.
- Events tools: `list_events`/`watch_event` accept a collection server's
  name.
- Apps, media, annotations: unchanged (tools come from the server's own
  toolset).

### Server routes and UI

- `PATCH /api/collections/:name` (and General) accepts `mcp_servers`
  (list; validated: each name a declared server, no duplicates; unknown ⇒
  400; whole list replaced).
- `GET /api/collections` rows carry `mcp_servers`.
- `GET /api/sessions/:id/mcp` marks collection servers (`from:
  "collection"`), so the environment panel's Connectors card shows them.
- Collection editor: a "Connectors" section always shown, with the
  declared servers as checkboxes (connectors with environments keep their
  environment select below). When no server is declared, one line links to
  Settings → Connectors → Add MCP server.
- i18n en/fr/es/de for every new string.

### Docs

CLAUDE.md section, FEATURES.md bullet, `web/docs/12-mcp.md` and
`web/docs/03-sessions.md`.

## Settled calls (from the builder check)

Each is the designer's call, open to correction.

1. **Where the toolset is attached.** On every agent that accepts collection
   connectors: squad roots except the router, and every sub-agent, nested
   ones included, even agents with no MCP server of their own (the toolset
   returns nothing when the conversation's collection has no servers, so
   nothing is declared and the no-op contract holds). Read-only agents
   included, `read_only` servers only. The leader's sub-agent catalogue stays
   static (generated from config); it gains no per-conversation text.
2. **Which pool.** Collection servers resolve against the generation's
   merged global `mcp_config.json` (the handles `BuildInstance` acquires
   for the whole config), never an agent's own `mcp_config_path`. No new
   acquisition: every declared server already has a handle.
3. **Hidden duplicates stay hidden everywhere.** The filter on the agent's
   own MCP toolsets also applies to its deferred tools: `tool_search` never
   returns or loads a hidden name. A `connect_<server>` placeholder is
   hidden only if its own name collides (it does not in practice). The
   per-call line names the replaced server; the model is not told tool by
   tool.
4. **Deferral per session.** The once-per-generation decision covers the
   agent's own servers only. Collection servers get a per-session decision,
   taken on the first model call of the session for that collection's list
   and kept until the list changes: same rule (largest first) against what
   is left of `mcp_deferred_budget` after the agent's own declared tools,
   sized from cached listings only. A server never listed counts 0, so it is
   declared. `tool_search` covers the deferred ones. Deferral applies only to
   an agent that already carries `tool_search`; on any other agent collection
   servers are always declared (adding `tool_search` everywhere would break
   the no-op contract).
5. **Changes mid-conversation** apply at the next model call, with a
   one-time note ("Collection connectors changed: added X, removed Y."),
   like the environment change note. Earlier calls to a removed server stay
   in history; a new call to it fails as an unknown tool.
6. **No guard outside the editor.** The popup is an editor convenience. The
   PATCH route validates names only; the runtime rule (collection wins, then
   list order) is the safeguard for any other writer. No Helper/CLI writer
   is added in this work.
7. **Cookie mode and archives.** `mcp_servers` and `general_mcp_servers`
   live in the owner's `collections.json` (per-user root), like
   `mcp_environments`. A server listed only by archived collections does not
   block its deletion; on restore the missing name is dropped (logged).
8. **Skills and events need their tool groups.** A receiving agent sees a
   collection server's skills only if it holds the `Skill` group (the `mcp`
   group requirement is waived for collection servers); the events tools
   offer a collection server only to agents that already hold the `events`
   group. The collection does not add tool groups.

## Left to the builder

- Exact names of the toolset/filter types and of the plugin line.
- Whether the duplicate-filter shares its per-call resolution via context or
  a cache, as long as one call resolves the collection once.
- Layout details of the editor section.
