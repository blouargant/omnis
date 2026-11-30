# Deferred MCP tools — design

Date: 2026-11-30. Status: approved 2026-11-30 (approach 1, global budget).

## Intent

Every tool declared to the model is re-sent on every model call. An agent that
mounts an MCP server pays for all of that server's tool schemas on every step,
whether it uses them or not: a GitHub-style server with ~90 tools costs ~20k
tokens per call. Claude Code, Codex and Pi already load MCP tools on demand
(tool search). omnis has the mechanism for its own tools (`deferred_tools`,
`tool_search`, see CLAUDE.md "Deferred tools") but not for MCP tools.

Goal: MCP tools of a large server stay callable but are declared only once the
session loads them, **automatically** — nothing to configure for the common
case — with a per-server override.

This is the first item of the MCP evolution list drawn from philschmid.de/mcp-2027
(the ADK v2.8 upgrade, merged 2026-11-30, was the prerequisite).

## Goals

- When the MCP declarations of an agent exceed a global token budget, its largest servers are deferred automatically until the rest fits.
- `mcp_config.json` per-server `"deferred": true | false` forces it either way;
  absent = automatic.
- One `tool_search` per agent covers both its `deferred_tools` and its deferred
  MCP tools.
- A deferred MCP tool keeps its name: permission rules, `PreToolUse` hooks, the
  audit log, the per-turn budget and the web UI see the same calls as today.
- Side fixes that come with the wrapper:
  - the MCP tool list is cached instead of re-listed before every model call;
  - a server that fails to list makes its own tools disappear, not the whole
    model request.

## Non-goals

- Code Mode (`mcp_call(server, tool, args)` or a sandbox with typed stubs).
- Prefixing MCP tool names per server.
- The other MCP items (images, annotations, OAuth per user, Events, Skills, Apps).

## Anti-goals (a failure even if it technically works)

- The model cannot find a tool it needs and gives up or improvises with `Bash`.
- Deferring changes which tools a session has from one call to the next in a way
  that breaks the prompt cache more than once per load.
- An unreachable MCP server blocks a turn that does not need it.
- Behaviour changes for an agent that mounts no MCP server (byte-identical).

## How it works today (facts the design rests on)

- `internal/mcp.Pool.Acquire` builds one `mcptoolset` per distinct server config,
  shared by every agent and generation that mounts it (`Handle.Toolset`).
- `toolsForAgentConfig` (agent/agent.go, `case "mcp"`) appends the handles'
  toolsets for the servers named in the agent's `mcp_servers`.
- ADK calls `Toolset.Tools(ctx)` before **every** model call
  (`internal/llminternal/tools_processor.go`); `mcptoolset.set.Tools` does a full
  `tools/list` each time, with no cache. A listing error fails the request
  ("failed to extract tools from the tool set").
- The server is connected at the **first model call** of any agent mounting it
  (not at first tool use): `${input:id}` and `requires` are resolved at first
  connect, and ADK lists the toolset before every call. A connect error is sticky
  for the pool entry (`lazyTransport` uses a `sync.Once`), so a declined input
  prompt is permanent until the next reload.
- Read-only filtering of MCP servers happens in `toolsForAgentConfig`'s
  `case "mcp"`, not in `applyReadOnly` (which ignores toolsets).
- `applyDeferredTools` (agent/deferred_tools.go) wraps plain runnable tools only;
  `deferredTool.ProcessRequest` registers the tool for dispatch but declares it
  only when the session has activated it; `tool_search`'s description lists the
  deferred names, fixed at build time.

## Approaches considered

1. **Wrap each MCP toolset, defer tool by tool** — chosen.
2. **Load a whole server at once** (`tool_search("github")` declares all its
   tools): simpler, but loses most of the saving as soon as the server is used.
3. **Never declare MCP tools** (`mcp_search` + `mcp_call`): largest saving, but
   every call has the same name, so permission rules, hooks, audit and UI stop
   telling MCP tools apart, and the model writes arguments without the schema.

Approach 1 is the only one that keeps tool names while loading only what is used,
and the wrapper brings the cache and failure isolation for free.

## Design

### 1. Cached listing (internal/mcp, per pool entry)

The pool wraps each server's toolset in a caching toolset shared by all its
users:

- First `Tools(ctx)` lists the server and keeps the result.
- The cache is invalidated when the server sends `notifications/tools/list_changed`
  (the pool passes its own `mcp.Client` to `mcptoolset.Config.Client` with a
  `ToolListChangedHandler`), and otherwise refreshed after a TTL. **Builder's call:**
  TTL value (proposal: 5 minutes) and whether a refresh is synchronous or
  stale-while-revalidate.
- A listing error: return the last good list if there is one, else an empty list,
  and log once per server per minute. Never return the error to ADK.
- *(Designer's call)* Retries after a failure use exponential backoff (5 s,
  doubling, capped at 5 minutes); between retries `Tools` returns the cached or
  empty list at once, so an unreachable server never costs its connect timeout on
  every step. A sticky connect error (declined input, refused install) stays as
  today: no retry until the next reload.
- `Handle` exposes the server name and the cached declarations' estimated size
  (sum over tools of `len(json(declaration))/4`, the same chars/4 estimate as
  `omnis-benches/prompt-size`).

### 2. Deferral decision (agent, per agent × server)

`mcp_config.json` `Server` gains `Deferred *bool` (`json:"deferred,omitempty"`):

- `true`: the server's tools are always deferred for every agent mounting it.
- `false`: never deferred (today's behaviour).
- absent: automatic, under a **global budget per agent** (decided by the user,
  2026-11-30). The cost is the total of MCP declarations sent on every call,
  whatever the model's window, so the threshold is an absolute token count over
  all the agent's servers, not a share of the window and not per server:
  - Let the agent's *declared MCP size* = the estimated declaration size of every
    mounted server that is not deferred.
  - While it exceeds the budget (default **10 000 tokens**), defer the largest
    automatic server still declared, and recompute. Small servers, often the most
    used, stay declared.
  - Servers forced `false` count towards the total but are never deferred; if
    they alone exceed the budget, every automatic server is deferred and nothing
    more happens.
  - The budget is configurable: `mcp_deferred_budget` (tokens) in `agents.json`,
    overridable by `OMNIS_MCP_DEFERRED_BUDGET`; `0` disables automatic deferral
    (only `deferred: true` servers are deferred). *(Designer's call: names and
    the 10k default; the measurement in §6 sets the final default.)*

The automatic decision is taken **once per agent and generation**, when every
automatic server of the agent has listed once (or failed to: a server with no
list counts as 0 and is decided — declared — as is), and then kept for the
generation's life even if a tool list grows or shrinks: flipping in the middle of
a session would change the tools prefix on every call. A reload re-decides.
*(Builder's call:* how to wait for the first listings — e.g. list all the agent's
automatic servers concurrently on its first model call.)

### 3. Deferred MCP toolset (agent)

A wrapper `deferredMCPToolset` around the pool's toolset, created per agent:

- `Tools(ctx)` returns the inner tools; when the server is deferred for this
  agent, each tool is wrapped in the existing `deferredTool` (sharing the agent's
  `deferredSet`), so activation, dispatch-by-name and `ProcessRequest` behave
  exactly as for `deferred_tools`.
- Not deferred ⇒ inner tools returned unchanged.
- `read_only` filtering is unchanged: `toolsForAgentConfig` decides which servers
  are mounted before this wrapper is applied.
- *(Designer's call)* The wrapper carries the server name **from the agent's own
  config** (the `mcp_config.json` key it mounted), not `Handle.Name`: the pool
  dedups by transport config, so two entries sharing a config share a handle
  named after the first.
- *(Designer's call)* A server forced `deferred: true` is **not connected** until
  needed: its wrapper returns no tools (and does not list the server) until
  `tool_search` targets it — a query naming the server, or any query when the
  agent's search finds nothing among loaded sources — or the model calls one of
  its tools by name. So a `deferred: true` server costs no connection, no input
  prompt and no install offer in a session that never uses it. Automatic mode
  must list to measure, so it connects at the first model call as today.

`deferredTool` requires `runnableTool`; `mcptoolset`'s tool satisfies it
(`Run` + `ProcessRequest` + `Declaration`) — to be checked by the builder; if not,
the wrapper needs its own runnable adapter.

### 4. One `tool_search` per agent

`deferredSet` gains dynamic sources: the static deferred tools plus, at search
time, the current tools of each deferred MCP toolset.

- `tool_search` is added when the agent has static deferred tools **or** mounts
  at least one MCP server not forced `deferred: false` (in automatic mode the
  decision is only known after the first listing, but the tool list must be
  stable from the first call).
- Its description lists the static deferred names (as today) and, per MCP server,
  a line `<server>: MCP tools, search by keyword or by server name`. Tool counts
  are not in the description (unknown at build time, and the description must be
  stable).
- Search ranking as today, plus: a query term equal to a server name scores 2 for
  that server's tools. Still at most 12 tools loaded per call.
- `BuildLoaderProtocol` (internal/mcp/protocol.go) gains one sentence for
  deferred servers: their tools are loaded with `tool_search` first.

### 5. Settings, docs

- The Settings MCP form must round-trip `deferred` (check whether it mutates
  server objects in place or rebuilds them; add a tri-state Auto / Always /
  Never control). i18n keys en/fr/es/de.
- `internal/features/FEATURES.md` bullet under the in-development section;
  CLAUDE.md "Deferred tools" and the MCP rows; `web/docs` MCP page.

### 6. Measurement

- Unit tests: the cache (hit, list_changed invalidation, TTL, error keeps last
  good list), the threshold decision, the decision staying fixed, deferred MCP
  tool dispatch by name and through `tool_search`, the no-op contract (no MCP ⇒
  identical tool list and no `tool_search`).
- Prompt size: `omnis-benches/prompt-size` with a fake MCP server of ~90 tools,
  before/after; the same bench sets the budget default (10k is a starting point).
- Behaviour: a squad-bench task that needs one tool of a large fake MCP server,
  on `balanced` and `premium`: the model must find and call it (anti-goal 1).

## Left to the builder

- Where exactly the caching toolset lives (pool entry vs. a separate type), TTL
  and refresh strategy.
- Whether the server-name bonus in search needs the server name stored on the
  wrapped tool or on the source.
- Log wording and rate limit.

## Found while designing (not in scope)

MCP tools in omnis carry their **bare** server-given name (no prefix is set on
`mcptoolset`), while permission rules use `mcp__server__tool` and
`toolClasses` only puts names starting with `mcp__` in the `mcp` class. So
`mcp__github__*` rules appear never to match an MCP tool today. To verify and fix
separately (ADK v2.8's `ToolNamePrefix` could help, but renaming tools is a
visible change).
