# Agents Settings

The **Settings → Agents** panel is the central place for managing the agent
fleet. Changes are saved to `agents.json` (global list, models, squads,
globals) and to individual files under `registry/agents/<name>/` (per-agent
definitions and instructions).

The section opens on a list with three tabs — **Agents**, **Squads** and
**Plugins** — grouped as Needs attention / Active / Inactive, with search. Click
a row to open its page; the **⋯** menu of a row and the section menu hold the
other actions (add, duplicate, delete, **Fleet settings**, **Edit as JSON**).
Selects, toggles and chips save at once and offer **Undo**; text fields have
their own Save / Cancel. Remote registries are browsed from **Settings →
Registries**; models have their own section.

---

## Agents

The list on the Agents tab; click an agent to open its page (General, Instruction, Tools, Sub-agents, Skills, Connectors, Behaviour, Lessons, Advanced).

### Fleet list

Agents are grouped into two sections:

- **BUILT-IN AGENTS** — shipped with omnis: `omnis`, `leader`,
  `skill_editor`, `helper`, `summariser`, and more. Fields
  are read-only where the binary bakes in defaults. The **`omnis`** agent is
  the **router** that runs at the start of every new chat and hands the
  conversation to the best squad (see [Architecture →
  Omnis router](10-architecture.md#omnis-router-default-chat-routing)); it
  is auto-injected when your config doesn't declare it. The **`helper`**
  answers questions about omnis from its bundled documentation (quoting the
  source via `search_docs`) and browses/installs remote registry items.
- **CUSTOM AGENTS** — user-added. All fields are editable; the agent can be
  removed or reordered.

Each row shows a status dot (active / disabled), the agent name, and its
current model reference.

**Adding an agent** — click **+** above the fleet list to create a blank
custom agent.

**Importing a Claude Code agent** — click the **↓** button to paste or
load a `.md` (YAML frontmatter) or `.json` agent definition. The dialog
offers an "Enable in agents.json" checkbox so the imported agent
is wired in immediately on the next hot-reload.

### Agent detail panel

Selecting an agent opens its detail panel. The top bar shows:

- **Agent Display Name** — the name used to reference this agent everywhere.
  Locked to `leader` for the leader agent.
- **Active State** toggle — disabled agents are excluded from squads and
  not offered as delegable tools. The leader cannot be disabled.
- **REMOVE** link — removes the agent from the runtime config (custom agents
  only). The agent's files under `registry/agents/<name>/` are not deleted.

The detail panel is organised into sections:

#### General Settings

| Field | Description |
|---|---|
| **Agent Display Name** | Unique name identifying this agent in config and tool calls. |
| **Model Reference** | Which model profile from the Models sub-tab this agent uses. Dropdown over the profiles declared in the same `agents.json`. |

#### Available Tools

Toggle grid of all tool groups. Active tools appear first. Toggling a tool
adds or removes it from the agent's `tools` list in `agent.json`.

| Tool | Description |
|---|---|
| `Bash` | Run shell commands in the working directory. |
| `Read` | File read. |
| `Write` | File write. |
| `Edit` | Inline file edit (replaces specific strings). |
| `Grep` | Grep across files. |
| `Glob` | List files matching a glob pattern. |
| `revert` | Revert a file to its last committed state. |
| `mime` | Detect MIME type of a file. |
| `mcp` | Mount configured MCP servers as tools. |
| `Skill` | Load authored skill playbooks (`load_skill`, `list_skills`). |
| `calc` | Math / expression evaluator. |
| `ddg` | Web search via DuckDuckGo (no API key). Mutually exclusive with `serper` and `serpapi`. |
| `serper` | Web search via Serper.dev (Google) — the recommended, cheaper provider (requires `serper_key` in Global Environment). Mutually exclusive with `ddg` and `serpapi`. |
| `serpapi` | Web search via SerpAPI (requires `serpapi_key` in Global Environment). Mutually exclusive with `ddg` and `serper`. |
| `web` | Browser tool (fetch and parse web pages). |
| `registries` | Browse and install skills and agents from remote registries. |
| `code_search` | Semantic code search (`search_code`, `reindex_code`). Mounted only when an embedding model is configured; otherwise falls back to grep/read. |

Two feature toggles also appear in the grid:

| Toggle | Description |
|---|---|
| `leader` | Marks this agent as eligible to lead a squad. The canonical `leader` agent has this locked on. |
| `files` | Allow file attachments from the Web UI composer for this agent. |

#### Skills

Visible and editable only when the `Skill` tool is active. Lists all skills
the agent has access to. Toggle individual skills on/off; click
**Manage in Skills →** to jump to the Skills panel.

#### MCP Servers

Visible and editable only when the `mcp` tool is active. Checkbox grid of
configured MCP servers. Click **Manage in MCP →** to jump to the MCP panel.

#### A2A Agents

Checkbox grid of configured A2A peers. Only peers enabled here appear as
`a2a_<name>` tools on this agent. Click **Manage in A2A →** to jump to
the A2A panel.

#### Instruction Set

| Field | Description |
|---|---|
| **Public Description** | One-sentence description surfaced in the tool catalogue that the leader sees when deciding whether to delegate. Read-only for built-in agents. |
| **System Instructions** | Full system prompt for this agent. Stored in `registry/agents/<name>/instruction.md`. A token-usage estimate is shown in real time. Read-only for built-in agents (the binary's baked-in instruction is displayed). |

#### Advanced path overrides

Collapsible section. Override per-agent paths that otherwise fall back to
the global values:

| Field | Description |
|---|---|
| `mcp_config_path` | Path to a custom `mcp_config.json` for this agent. |
| `permissions_config_path` | Path to a custom `permissions.json` for this agent. |

#### Move / Delete

Lists are sorted by name, so agents cannot be reordered. Custom agents are
removed from the row's **⋯** menu; deleting one also clears every squad,
team and setting that named it.

---

## Squads

A **squad** is a named group `{ leader, members[] }` that a chat session
runs on. Each squad is wired as its own leader + sub-agent tree.

Each squad has its own page:

| Field | Description |
|---|---|
| **Name** | Case-insensitive, unique. The `default` squad name is read-only. |
| **Description** | Shown as the tooltip in the New Chat squad picker. |
| **Leader** | Dropdown over enabled agents, plus a **`(none — run single agent directly)`** option. Picking `(none)` makes the squad **leaderless**: it must have **exactly one member**, which runs directly with no coordinator. |
| **Members** | Checkbox grid of enabled agents. The current leader is disabled in the grid. Leaderless squads switch this to single-select. |

The `default` squad is always present; the editor shows it as resolved and
does not write it to disk unless you change it. A leaderless squad is
read-only except its **Hidden** switch. Squad names keep the capitalisation
they were written with; comparisons ignore case.

Delete a non-default squad from the row's **⋯** menu.

### Graph view (removed)

The previous editor had a **Graph** view that visualised the
selected squad's structure as a left-to-right delegation tree — the leader (or,
for a leaderless squad, its single agent) on the left, its members in a column to
the right, and each member's own nested sub-agents further right. For the **Omnis
router** squad the graph instead shows Omnis and every squad it can route to (each
with its member count and leader). Hover a node for its model tier and
description; click an agent node to open a read-only info panel for that agent (or
jump from there to its full configuration), or a routable-squad node (in the Omnis
graph) to drill into that squad's graph.

### The Omnis router squad

By default every new chat starts on the **Omnis router** — a leaderless
squad (single member: the `omnis` agent) that routes each request to the
best-suited squad and hands over control (see [Architecture →
Omnis router](10-architecture.md#omnis-router-default-chat-routing)). It is
**not** offered in the New Chat squad picker (it is the entry point, not a
destination) and is injected automatically when your config doesn't declare
it. To which squad new chats route is decided by the model at runtime; to
**disable** routing entirely, set the top-level `router_squad` to `"none"`
in `agents.json` (or `OMNIS_ROUTER_SQUAD=none`) — new chats then start on the
`default` squad.

---

## Remotes

Browse and install agent definitions and squad templates from remote Git
repositories (GitHub, GitLab, Gitea). The left sidebar switches between
**Agents** and **Squads** registry views.

Remote agent repositories follow this layout:

```
repo/path/
├── leader/
│   ├── agent.json
│   └── instruction.md   (optional)
└── investigator/
    └── agent.json
```

Installing an agent downloads all files in the matched directory to
`$OMNIS_HOME/registry/agents/<name>/`. The install dialog offers
**Enable in agents.json** to wire the agent in on the next
hot-reload.

Browse and install them from **Settings → Registries**.

---

## Models settings (top-level section)

Models and the providers they connect through have their own settings
section — **Settings → Models**, listed right after **Agents**. The data
lives in `models.json` (separate from `agents.json`) and is picked up by
the same `POST /api/config/reload` flow.

### Providers sub-tab

A **provider** groups credentials and an endpoint so multiple models can
share them. Each provider card has:

| Field | Description |
|---|---|
| **Kind** | One of `anthropic`, `openai`, `gemini`, `openai_compat`. Picks the upstream API shape. |
| **Base URL** | API endpoint. Resolved as an env-var name first (the literal `OPENAI_BASE_URL` becomes the value of the `OPENAI_BASE_URL` env var when one is set). |
| **API Key** | Credential. Shown masked; eye button to reveal. Resolved as an env-var name first. |

A **⟳ Test** button on each card calls
`GET /api/providers/models?provider=<kind>&…` to confirm the credentials
reach the upstream API.

### Models sub-tab

Each model is a card that references a provider via `provider_ref`. Adding
a model requires at least one provider to exist.

| Field | Description |
|---|---|
| **Provider** | Dropdown sourced from the Providers sub-tab. Inherits `kind` (as `provider`), `base_url`, `api_key`. |
| **Model** | Provider-specific model ID. The ⟳ button calls `/api/providers/models?provider_ref=<name>` — credentials never cross the wire — and lists the available models. Picking one prefills any `context_length` / pricing the provider returns. |
| **Context Length** | Maximum context window for this model (tokens). |
| **Input / Cached Input / Output token price per million** | Cost-tracking fields. Optional. |

Profile names are case-insensitive keys; agents reference them via
`model_ref` in their General Settings.

---

## Fleet settings

Shared settings that apply across the entire agent fleet. Stored at the
top level of `agents.json`.

### OPTIMIZATION

| Toggle | Description |
|---|---|

### EXTERNAL API KEYS

Each key has a **Test** button that verifies access against the provider with one
minimal search (the key is checked on the server, never in the browser), reporting
"Access OK" or the provider's error.

| Field | Description |
|---|---|
| `serper_key` | API key for [Serper.dev](https://serper.dev/) web search — the recommended, cheaper provider. Required when any agent uses the `serper` tool. Resolved as an environment-variable name first (falls back to the literal value). Shown masked. |
| `serpapi_key` | API key for SerpAPI web search. Required when any agent uses the `serpapi` tool. Resolved as an environment-variable name first. Shown masked. |

### RUNTIME CONFIG

| Field | Description |
|---|---|
| `bash_timeout_seconds` | Maximum time in seconds a bash command may run before it is killed. |
| `mcp_config_path` | Override the default `mcp_config.json` path for all agents. |
| `permissions_config_path` | Override the default `permissions.json` path for all agents. |
