# MCP Servers

The **Model Context Protocol** (MCP) is an open standard for exposing tools
to LLM agents over a subprocess or remote transport. Omnis can mount any MCP
server alongside its built-in tools — the agent treats them as ordinary
function calls.

## Configuring servers

Servers are defined in `mcp_config.json` as a map keyed by server name:

```json
{
  "servers": {
    "github": {
      "command": "npx",
      "args": ["-y", "@modelcontextprotocol/server-github"],
      "env": { "GITHUB_TOKEN": "GITHUB_TOKEN" }
    }
  }
}
```

Each `env` value is **resolved as an environment-variable name first**: if the
named env var exists and is non-empty, its value is used; otherwise the literal
string is passed through. This lets you keep secrets out of the config file.

## Inputs and `ASK_USER`

For interactive secrets — values you would rather type once per session than
export globally — declare an **input** in the MCP config and reference it with
the literal sentinel `ASK_USER` in an `env` slot. At call time the agent emits
an `ask_user` event; the Web UI surfaces a prompt in the chat, caches the
answer for the rest of the session, and coalesces concurrent requests for the
same input. The answer is never persisted to disk.

## Server dependencies (auto-install)

A stdio server depends on its `command` being installed (often a runner such as
`npx` or `uvx`). Declare those as **dependencies** so omnis installs them — with
your approval — instead of the server silently failing to start. Add a
`requires` array to the server entry:

```json
{
  "servers": {
    "fetch": {
      "command": "uvx",
      "args": ["mcp-server-fetch"],
      "requires": [
        { "command": "uvx", "label": "uv", "install": "pip install uv" }
      ]
    }
  }
}
```

The check fires at the server's **first use** (the first time the agent calls
one of its tools) — the same lazy point as `ASK_USER` inputs, so there is a
session to show the install prompt in. If you decline, or the install fails, the
server reports as unavailable (its tools error and the agent can fall back)
rather than the host hanging at startup. `install` accepts a single command or a
per-OS object (`{ "linux": …, "darwin": … }`), exactly like the skill
[`requires.json`](11-skills.md).

## Subprocess pool

MCP servers are deduplicated by `(command, args, env)` hash in
`internal/mcp/pool.go`. Two agent generations that mount the same server
share one child process. A configuration reload that only changes one server
restarts just that server.

The pool exposes a generation refcount so the server-status UI can report
which servers are draining on the previous generation.

## Tools loaded on demand

Every tool an MCP server exposes is declared to the model on every call, which
can cost thousands of tokens. omnis therefore loads some servers' tools **on
demand**: the agent gets `tool_search`. A keyword (or an exact tool name) loads
the matching tools, which stay available for the rest of the chat. A server
name on its own loads nothing: it lists that server's tools so the agent can
pick the ones it needs. When more than 12 tools match, the agent is told which
ones were not loaded.

- **Automatic.** Per agent, when its MCP tools together exceed
  `mcp_deferred_budget` (in `agents.json`, default 10000 tokens), the largest
  servers are deferred until the rest fits. `0` turns automatic deferral off.
  The `OMNIS_MCP_DEFERRED_BUDGET` environment variable overrides the setting.
- **Per server.** In **Settings → MCP**, each server has a **Load tools**
  choice: **Auto** (the budget decides), **Always on demand** (`"deferred": true`
  in `mcp_config.json`; the server is not started until a `tool_search` names
  it) or **Always declared** (`"deferred": false`).

Tool listings are cached for a few minutes and refreshed when a server reports a
change; a server that fails to list its tools never breaks a model request.

## Importing from other tools

The MCP panel accepts JSON snippets from other MCP catalogues (Claude Desktop,
Cursor, etc.). When you paste:

- Duplicates are detected by `name`.
- For each duplicate you choose **Merge** (keep both), **Replace**, or **Skip**.
- Inputs defined in the snippet are imported into the **Inputs** section, with
  the same conflict resolution.

## Tool naming

The agent sees MCP tools under their server-qualified name (e.g.
`mcp__github__list_repos`). The **Permissions** panel uses the same naming, so
you can scope rules per-server (`mcp__github`), per-tool
(`mcp__github__list_repos`), or across a server's traffic (`mcp__github__*`) in
any of the `allow` / `ask` / `deny` tiers.
