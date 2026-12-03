# Settings Panel

Open Settings from the **account button** at the bottom of the sidebar
(**Settings**, or press `Ctrl+,` / `⌘,`). Settings open in a **dialog over the
chat**, which stays as it was behind it. Close the dialog with **✕** or
**Escape**; edits you haven't saved are kept until you save or discard them.
The account menu's **Preferences**, **Language** and **Documentation** entries
open the dialog directly on those sections. **Escape** closes the dialog (after
closing an open assistant drawer or clearing the search).

## Sections

The dialog opens on **Overview**. The left column lists the sections, grouped
(Overview; Preferences; Connectors, Agents & squads, Skills & commands,
Automations; Models, Permissions, Hooks, Registries; Documentation), with a
**search box** at the top.

### Search

Type in the search box and the menu is replaced by ranked results: section names
and the individual settings they contain (a theme, the language,
notifications…). Matching ignores case and accents. Pick a result to jump to it;
the setting is briefly highlighted. **Escape** clears the search.

### Overview

The landing page shows what needs your attention — an MCP server you must sign
in to, a model provider that is unreachable, an available update, a pending
restart, a failing event subscription, a skills sync error or a configuration
warning — each with a button to fix it or go to the right section. Below, one
tile per area (Connectors, Agents, Models, Security…) summarises its state in a
line and opens it.

### Preferences

Personal settings: **Theme** (see [Appearance & Themes](05-themes.md)),
**Language**, **Prompt suggestions** and **Desktop notifications**. They apply
immediately — there is no Save button. The account menu's **Preferences** and
**Language** entries open this section.

### Other sections

The remaining sections still use their original editors, shown inside the new
dialog; more will move to the new layout in upcoming releases. **Connectors**
switches between **MCP** and **A2A**, and **Skills & commands** between
**Skills** and **Commands**. Each maps either to a JSON config file on disk or to
a client-only view:

| Section        | Backing file                  | Purpose |
|---|---|---|
| **Skills**     | `registry/skills/`             | Manage authored playbooks the agent can load on demand. |
| **Agents & squads** | `agents.json` + `registry/agents/` | Roles, model profiles, tool wiring, global env. Per-agent details live in `registry/agents/<name>/`. |
| **Permissions**| `permissions.json`     | What the agent may run without asking. |
| **Hooks**      | `hooks.json`           | Shell commands fired at lifecycle moments (before/after a tool, on prompt/session/compaction). |
| **Connectors** | `mcp_config.json`, `a2a_config.json` | External tool servers (MCP) and remote A2A agents, in one list. |
| **Commands**   | (client only)                 | Custom slash command templates that expand to a prompt. |
| **Documentation** | (client only)              | This page. |

Sections that have not been redesigned yet show a **Form / Raw JSON** toggle
above their content; Raw JSON switches it to a text editor.

## Save flow

In the redesigned sections (**Connectors**, Preferences) there is no global Save
button. Choices (selects, toggles) are saved **immediately**; text fields have
their own **Save** / **Cancel** buttons. After each save the agent reloads on its
own and a toast appears with an **Undo** button that restores the previous
value. If you try to leave a page with unsaved text, you are asked first. If the
file was changed elsewhere (another tab, a hand edit), the page shows **Changed
elsewhere · Reload** instead of overwriting it.

The other sections:

JSON sections show **Discard** and **Save** at the top right. Saving runs a
server-side validation pass; on success a non-intrusive banner offers to
**Reload** the agent (no downtime) or **Restart server** (for env/binary
changes).

If you save the same file twice from different tabs, the second save will
fail with a stale-mtime error — reload the panel and retry.

## Editing Agents

The Agents section has five sub-tabs: **Agents**, **Squads**, **Remotes**,
**Models**, and **Global configuration**. See the dedicated
[Agents Settings](19-agents.md) page for full field-by-field reference.

Key points:

- **Agents** — fleet list split into **Built-in Agents** (`leader`,
  `skill_editor`, `helper`, `summariser`, …) and **Custom Agents**. Each
  agent's detail panel exposes its tool set, skill/MCP/A2A wiring, system instruction, and model
  reference.
- **Squads** — named groups `{ leader, members[] }` (see below).
- **Remotes** — browse and install agent definitions from remote Git
  repositories. Switch between Agents and Squads registry views.
- **Models** — model profiles (provider, model ID, base URL, API key,
  context length, pricing) referenced by each agent's `model_ref`.
- **Global configuration** — fleet-wide settings, in order: the web-search API
  keys (`serper_key`, `serpapi_key`, each with a **Test** button), then
  `bash_timeout_seconds`, and path overrides.

The defaults are baked into the binary; the form highlights any field that
diverges from the built-in baseline.

### Squads sub-tab

A **squad** is a named group `{ leader, members[] }` that a chat session
picks at creation time. Each squad is wired as its own leader +
sub-agent tree; selecting a different squad in the New Chat picker
gives the user a different set of delegable sub-agents while reusing
the same shared agent definitions.

The sub-tab shows a list of squads on the left and a structured detail
panel on the right:

- **Name** — case-insensitive, unique within the file. The `default`
  squad is always present and its name is read-only.
- **Description** — surfaced as the picker tooltip.
- **Leader** — dropdown over the enabled agents, plus a **`(none — run single agent directly)`** option that
  makes the squad **leaderless**: it then needs exactly one member, which
  runs directly with no coordinator (the shape used by `helper` and the
  Omnis router).
- **Members** — checkbox grid over the enabled agents. The squad's
  current leader is disabled in the grid (a squad can never list its
  own leader as a member). A leaderless squad switches this to single-select.
- **Delete squad** — bottom-right; the `default` squad cannot be
  deleted.

The editor always shows a `default` squad. If your `agent.json` doesn't
declare one, the editor synthesises one from the enabled agents the
first time you open the sub-tab — saving writes it to disk so the
agent.json round-trips cleanly. Saving any change triggers the standard
**Reload** banner.

**Omnis router.** New chats start on the **Omnis router** squad rather than
`default` — it routes each request to the best squad and hands over (see
[Architecture](10-architecture.md#omnis-router-default-chat-routing)). The
router squad (`omnis` by default) is auto-injected when absent and is **not**
listed in the New Chat picker. Choose the router squad — or disable routing —
with the top-level `router_squad` key in `agents.json` (`"none"` disables;
absent ⇒ `omnis`), also overridable via `OMNIS_ROUTER_SQUAD`.

## Editing Permissions

omnis uses **Claude Code's permission nomenclature**. The panel shows a
`defaultMode` selector and three rule tiers, evaluated **deny → ask → allow**
(first match wins):

1. **deny** — the action is rejected without prompting.
2. **ask** — a confirmation prompt appears in the chat.
3. **allow** — the action runs silently.

Each rule is a `Tool(specifier)` string — e.g. `Bash(npm run *)`, `Read(.env)`,
`mcp__github__*`, `Agent(Explore)` — or a `/regex/` escape hatch; an object rule
adds an optional reason and a project-scoping `cwd`. See the **Permissions**
concept page for the full syntax and modes. Skill-contributed permissions appear
in a read-only block — they are owned by the skill file and cannot be edited from
this panel.

## Editing Hooks

**Settings → Hooks** edits `hooks.json` — shell commands that fire at lifecycle
moments. The panel lists every event (PreToolUse, PostToolUse, UserPromptSubmit,
Stop, SubagentStop, SessionStart, SessionEnd, PreCompact, Notification); under
each you add **matcher cards** with a tool-name regexp (or blank for "all") and a
list of `command` + `timeout` rows. Edits hot-reload within a few seconds.

Hooks run **outside the permission layer** (you authored them) but still hit the
hard safety floor, and they receive the event as JSON on stdin — a `PreToolUse`
hook can block a tool by exiting `2`. See the **[Lifecycle Hooks](22-hooks.md)**
concept page for the input/output protocol and examples.

## Connectors

**Settings → Connectors** lists every external server (MCP) and remote agent
(A2A) in one place. Tabs **All / MCP / A2A** filter it; rows are grouped as
**Needs attention** (signed out, unreachable), **Active** and **Inactive**, and
each row says which agents use it ("Used by …"). **Browse registries** opens the
Registries section to install more.

The section menu offers **Add MCP server**, **Add A2A peer**, **Import MCP JSON**
(paste a snippet from another tool; Undo is kept), **Inputs** and **Edit as JSON**.

Opening a row shows its page:

- **General** — **Type** (stdio or http), **Load tools** (automatic, always on
  demand, always declared) and **Apps** (automatic or off): choices saved at
  once. Read-only lines show when the server is marked read-only or requires a
  program; change those in the JSON.
- **Connection** — command, args, env (or URL and headers) with **Save** /
  **Cancel**. You can rename a connector; the page warns when agents still use
  the old name.
- **Authentication** — for HTTP servers, static headers or OAuth (client id,
  scopes); for OAuth servers, **Connect** / **Sign out** for your own account.
- **Skills** (HTTP servers) — whether to sync the skills the server publishes
  (automatic or off), the skills it has, the last sync, and **Sync**.
- **A2A peers** — URL, description, default squad, session name, "create session
  if missing", and headers (values support `${input:id}`).

**Inputs** (MCP and A2A each have a page) declare named secrets: the agent asks
you the first time they are needed and the answer is cached for the session.
Reference them as `${input:id}`. **Edit as JSON** (whole file, or one connector)
opens the raw text for anything the form does not cover.

The MCP subprocess pool deduplicates by `(command, args, env)` hash: two agent
generations that mount the same server share a single child process.

After adding a peer here, open the **Agents** section and enable the peer
under the target agent's **A2A Agents** block so the leader can delegate to it.

## Editing Commands

The Commands section is client-only (no backing config file is loaded from
the server-side config chain). It shows:

- **Built-in commands** — read-only table of commands shipped with the Web UI
  (`/help`, `/compress`, `/create-skill`, `/update-skill`, `/status`, …).
  These names are reserved and cannot be reused.
- **User commands** — CRUD table of custom slash commands. Each command
  has a name, optional description, optional args hint, and a prompt
  template body. Template placeholders: `$1`, `$2`, … for positional
  arguments; `$*` for all arguments joined together.

User commands are persisted to `$OMNIS_HOME/user_commands.json` and
take effect immediately — no reload required.
