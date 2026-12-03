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

Some sections still use their original editors, shown inside the new dialog; more
will move to the new layout in upcoming releases. Each maps either to a file on
disk or to a client-only view:

| Section        | Backing file                  | Purpose |
|---|---|---|
| **Skills & commands** | `registry/skills/`, `user_commands.json` | Playbooks the agent can load on demand, and your own slash commands (see [Skills](11-skills.md) and [Commands](18-commands.md)). |
| **Agents & squads** | `agents.json` + `registry/agents/` | Roles, model profiles, tool wiring, global env. Per-agent details live in `registry/agents/<name>/`. |
| **Hooks**      | `hooks.json`           | Shell commands fired at lifecycle moments (before/after a tool, on prompt/session/compaction). |
| **Connectors** | `mcp_config.json`, `a2a_config.json` | External tool servers (MCP) and remote A2A agents, in one list. |
| **Documentation** | (client only)              | This page. |

Sections that have not been redesigned yet show a **Form / Raw JSON** toggle
above their content; Raw JSON switches it to a text editor.

## Save flow

In the redesigned sections (**Connectors**, **Agents & squads**, **Models**,
Preferences) there is no global Save button. Choices (selects, toggles) are saved **immediately**; text fields have
their own **Save** / **Cancel** buttons. After each save the agent reloads on its
own and a toast appears with an **Undo** button that restores the previous
value. If you try to leave a page with unsaved text, you are asked first. If the
file was changed elsewhere (another tab, a hand edit), the page shows **Changed
elsewhere · Reload** instead of overwriting it.

**Skills & commands** is redesigned too, but it saves differently: each skill
and command page has its own **Save**, and Delete asks first. Every write is
deliberate, so there is no Undo. Unsaved text still asks before you leave, and a
skill changed elsewhere is never overwritten.

The other sections:

JSON sections show **Discard** and **Save** at the top right. Saving runs a
server-side validation pass; on success a non-intrusive banner offers to
**Reload** the agent (no downtime) or **Restart server** (for env/binary
changes).

If you save the same file twice from different tabs, the second save will
fail with a stale-mtime error — reload the panel and retry.

## Editing Agents

The Agents & squads section lists **Agents**, **Squads** and **Plugins** as
tabs; each row opens its own page, and the section menu holds **Fleet
settings** and **Edit as JSON**. See the dedicated
[Agents Settings](19-agents.md) page for full field-by-field reference.

Key points:

- **Agents** — fleet list split into **Built-in Agents** (`leader`,
  `skill_editor`, `helper`, `summariser`, …) and **Custom Agents**. Each
  agent's detail panel exposes its tool set, skill/MCP/A2A wiring, system instruction, and model
  reference.
- **Squads** — named groups `{ leader, members[] }` (see below).
- **Registries** — browse and install agent definitions from remote Git
  repositories under Settings → Registries (see [Registries](#registries)).
- **Models** — providers and model profiles (provider, model ID, context
  length, pricing, streaming/cache/vision), the single-model override and the
  embedding and `/goal` evaluator models. See [Providers & Models](15-providers.md).
- **Fleet settings** — fleet-wide settings, in order: the web-search API
  keys (`serper_key`, `serpapi_key`, each with a **Test** button), then
  `bash_timeout_seconds`, and path overrides.

The defaults are baked into the binary; the form highlights any field that
diverges from the built-in baseline.

### Squads

A **squad** is a named group `{ leader, members[] }` that a chat session
picks at creation time. Each squad is wired as its own leader +
sub-agent tree; selecting a different squad in the New Chat picker
gives the user a different set of delegable sub-agents while reusing
the same shared agent definitions.

Each squad has its own page:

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

The editor always shows a `default` squad; if none is declared it shows the
resolved one and writes nothing until you change it. Saving any change
triggers the standard **Reload** banner.

**Omnis router.** New chats start on the **Omnis router** squad rather than
`default` — it routes each request to the best squad and hands over (see
[Architecture](10-architecture.md#omnis-router-default-chat-routing)). The
router squad (`omnis` by default) is auto-injected when absent and is **not**
listed in the New Chat picker. Choose the router squad — or disable routing —
with the top-level `router_squad` key in `agents.json` (`"none"` disables;
absent ⇒ `omnis`), also overridable via `OMNIS_ROUTER_SQUAD`.

## Editing Permissions

omnis uses **Claude Code's permission nomenclature**. The **Permissions** page
starts with the **Default mode** (what happens to a tool call no rule matches;
each chat can override it), then lists the rules in three groups, evaluated
**deny → ask → allow** (first match wins):

1. **Deny** — the action is rejected without prompting.
2. **Ask** — a confirmation prompt appears in the chat.
3. **Allow** — the action runs silently.

Each rule is a `Tool(specifier)` string — e.g. `Bash(npm run *)`, `Read(.env)`,
`mcp__github__*`, `Agent(Explore)` — or a `/regex/` escape hatch. A row shows the
rule, badges (**Regex**, **Shipped** for a rule that comes with omnis, **Project**
when it applies only inside one folder) and its reason and tools. The filter box
searches the rule, its reason and its tools.

- **Open a rule** to edit its pattern, reason, tools (they limit a regex rule to
  those tools) and project folder. Fields you do not change are kept as they were.
- The row's **⋯** menu moves a rule to another group or deletes it. The page's
  **⋯** menu adds a rule to a group or opens the whole file as JSON.
- **Every change asks first**, the mode included, and the toast that follows
  offers **Undo**. Deleting a shipped rule really stops it: your layer records
  the removal, so a later package update does not bring it back.
- A rule that does not compile (a bad `/regex/`, an unclosed `Bash(`) is refused
  and the message shows under the field; nothing is written.

See the **Permissions** concept page for the full syntax and modes. Rules that
skills contribute appear under **From skills**, read only — they are owned by the
skill file and cannot be edited from this panel. **Browse registries** at the
bottom installs rule sets from a registry.

## Editing Hooks

**Settings → Hooks** edits `hooks.json` — shell commands that fire at lifecycle
moments. The list groups hooks by event (PreToolUse, PostToolUse,
UserPromptSubmit, Stop, SubagentStop, SessionStart, SessionEnd, PreCompact,
Notification), each with a one-line explanation. A row shows the hook's
**matcher** (or **All**), its first command, and badges: **Blocks on failure**
(the hook refuses the action when it cannot run), **Shipped** (it comes with
omnis) and its timeout. The **⋯** menu above the list has **Add hook** and
**Edit as JSON**.

Opening a hook shows its matcher (a tool-name regexp for PreToolUse/PostToolUse,
the trigger for PreCompact, the sub-agent name for SubagentStop; the other
events have none) and its commands, each with a timeout and a **Blocks on
failure** box. Every save and delete asks first; the **Undo** in the "Saved"
message takes it back. A matcher that is not a valid regexp is refused and the
reason shows under the form.

Editing a shipped hook stores your version in your own configuration and it
**replaces** the shipped one for you (it does not run twice). The shipped
Kubernetes hook is a safety guard: turning off **Blocks on failure** or deleting
it asks you to confirm that first.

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

## Automations

**Settings → Automations** lists what runs on its own, in tabs: **Schedules**
(durable routines), **Loops** (recurring prompts bound to a chat) and **Events**
(subscriptions to an MCP server's events; the tab only shows when the server can
run them). Rows are grouped as **Needs attention** (a schedule or loop whose last
run failed; an event subscription that needs a sign-in or input, is in error, or has expired),
**Active** and **Inactive**. See [Commands](18-commands.md) for `/loop`,
`/schedule` and `/watch`.

- A schedule or loop row has **Run now**; its ⋯ menu offers **Pause** / **Resume**
  (with an **Undo** toast) and **Delete**. Deleting a schedule that makes a fresh
  session per run offers **Also delete the result sessions**.
- Opening a schedule or loop shows its **Definition** (**When** and **Prompt**,
  with Save / Cancel; a spec the server refuses is reported on the spot), an
  **About** block (next and last run, runs done, maximum, squad, target session,
  and the on/off switch) and its **Runs**, newest first: open the session a run
  produced, delete one run, or **Clear runs**. For a schedule that creates a
  fresh session per run, deleting a run also deletes that session; a schedule
  aimed at a fixed chat, and a loop, never delete the chat.
- **New schedule** (section menu) asks for **When**, **Prompt**, a squad and an
  optional maximum number of runs. Loops are created with `/loop` in the chat they
  belong to. A schedule's target and squad cannot be changed afterwards: create
  another one. "Runs" counts scheduled runs; **Run now** does not count towards
  the maximum.
- An event subscription's page shows its status (with **Retry**, or **Connect**
  when a sign-in is needed), its arguments and filter, and, for one you made
  (**standing**), its instructions, squad and collection to edit. A subscription
  made by an agent (**chat**) shows the chat it is bound to and can be paused or
  deleted. **New event subscription** builds one from a server and an event.

These changes are saved when you act (Save, Run, Delete); there is no Undo except
for Pause / Resume. If another browser changes the same item, the last save wins.
The page follows runs and deliveries as they happen.

## Skills & commands

One list with **Skills** and **Commands** tabs; each row opens its own page. See
[Skills](11-skills.md) and [Commands](18-commands.md) for the details. Unlike the
settings above, these pages have no Undo: every Save and Delete is a deliberate
action, and Delete asks first.

## Registries

A registry is a GitHub, GitLab or Gitea repository (or one folder of it) that
serves skills, agents, squads, MCP servers, A2A peers, commands or permission
rule-sets. The Registries page lists every registry with its kinds and a
**Token** badge when an access token is stored. The **Browse registries** link
at the bottom of Connectors, Agents & squads, Skills & commands and Permissions
opens the same list filtered to that kind.

- **Add registry** (section menu, or the button of an empty list): name, URL,
  provider (auto-detected from the URL, or GitHub / GitLab / Gitea), the kinds
  it serves (at least one) and an optional access token. A URL omnis cannot
  read is refused under the form.
- **A registry's page**: the same settings, then one tab per kind it serves.
  A tab lists the remote items, grouped by folder, with an **Installed** badge
  and an **Install** (or **Reinstall**) button. A registry that cannot be read
  (private, removed, bad token) shows the error inside the tab; its settings
  stay editable.
- **The token is never shown.** Leave the field empty to keep the stored one;
  type a new one to replace it.
- **An item's page** shows its facts (path, tools, skills, members…) and its
  content. Markdown from a registry is rendered without its HTML or script
  links; JSON is shown as text.
- **Every install asks first**, naming the item and the registry, and what may
  come with it: an agent's skills, MCP servers and sub-agents (and an **Enable
  it now** box), a squad's agents, a skill's commands and permission rule-sets.
  Installing a permission rule-set merges its rules into `permissions.json`.
  Installing anything but a skill reloads the configuration, so the new item
  shows in its section at once. Warnings (a dependency not found) are listed on
  the item's page.
- **Delete** removes the registry for every kind it serves; items already
  installed from it stay installed.
- **Reindex** (section menu) rebuilds the semantic index of every registry; it
  is offered only when an embedding model is configured.

Nothing is written when you only look: opening a list, a registry, a tab or an
item only reads.
