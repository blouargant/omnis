# Settings Panel

Open Settings from the **account button** at the bottom of the sidebar
(**Settings**, or press `Ctrl+,` / `⌘,`). Settings open in a **dialog over the
chat**, which stays as it was behind it. The account menu's **Preferences**,
**Language** and **Documentation** entries open the dialog directly on those
sections.

Close the dialog with **✕** or **Escape**. **Escape** first closes what is on
top: the assistant drawer, then the search, then a detail page (back to its
list), and only then the dialog. If a text field holds changes you have not
saved, leaving the page or closing the dialog asks **Keep editing** or
**Discard**; reloading or closing the browser tab asks too.

## Sections

The dialog opens on **Overview**. The left column lists the sections, grouped
(Overview; Preferences; Connectors, Agents & squads, Skills & commands,
Automations; Models, Permissions, Hooks, Registries; Documentation), with a
**search box** at the top.

| Section | What it edits |
|---|---|
| **Preferences** | Your theme, language, prompt suggestions and desktop notifications (`preferences.json`). |
| **Connectors** | MCP servers and remote A2A agents, in one list (`mcp_config.json`, `a2a_config.json`). |
| **Agents & squads** | Agents, squads, Claude Code plugins and fleet-wide settings (`agents.json` + `registry/agents/`). |
| **Skills & commands** | Skill playbooks and your own slash commands (`registry/skills/`, `user_commands.json`). |
| **Automations** | Schedules, loops and event subscriptions. |
| **Models** | Providers, model profiles, the single-model override, the embedding and `/goal` evaluator models (`models.json`). |
| **Permissions** | The default permission mode and the deny / ask / allow rules (`permissions.json`). |
| **Hooks** | Shell commands fired at lifecycle moments (`hooks.json`). |
| **Registries** | Git repositories to browse and install items from (`remote_registries.json`). |
| **Documentation** | These pages. |

### Search

Type in the search box and the menu is replaced by ranked results: section names
and the things they contain (a theme, the language, an MCP server, an agent, a
model, a skill, a rule, a hook, a registry, a documentation page…). Matching
ignores case and accents. Pick a result to jump to it; the setting is briefly
highlighted. **Escape** clears the search.

### Overview

The landing page shows what needs your attention — an MCP server you must sign
in to, a model provider that is unreachable, an available update, a pending
restart, a failing event subscription, a skills sync error or a configuration
warning — each with a button to fix it or go to the right section. Below, one
tile per area (Agents & squads, Connectors, Models, Security) summarises its
state in a line and opens it.

### Lists and pages

Most sections open on a **list**: tabs when the section holds several kinds of
things (Connectors: All / MCP / A2A; Agents & squads: Agents / Squads / Plugins;
Skills & commands: Skills / Commands…), a filter box, and rows grouped as
**Needs attention**, **Active** and **Inactive**. A row's **⋯** menu holds its
actions. The add buttons sit next to the filter and follow the tab (**Add MCP
server…** on MCP, **New command…** on Commands…); an empty list explains what it
holds and shows the same buttons. The **⋯** menu next to them keeps the less
frequent actions (**Edit as JSON**, inputs, **Reindex**…).

Opening a row shows its **page**, made of blocks. The path above the title
(e.g. *Agents & squads › coder*) leads back to the list; so does **Escape**.
**Edit as JSON** opens the raw text of a whole file or of one item, for anything
the page does not cover.

## Saving

There is no global Save button.

- **Choices** (selects, toggles, chips) are saved **at once**; a few quick
  clicks in a row are saved together.
- **Text fields** sit in a block with its own **Save** and **Cancel**.
- After each save the agent configuration reloads on its own — no Reload click
  — and a toast says **Saved** with an **Undo** button that puts the previous
  version back. If the reload fails, the toast says the change was saved but not
  applied.
- Some changes ask first: a change to a credential (an API key, a base URL, an
  MCP server's environment or headers), every change in **Permissions** and
  **Hooks**, deleting anything.
- **A connector's page** (an MCP server or an A2A peer) is one form: nothing
  is saved until you click **Apply** at the bottom of the page; **Reset** puts
  the saved values back. Both stay greyed while nothing has changed.
- **Skills & commands**, **Automations** (except Pause / Resume),
  **Registries** and the plugin switch save only when you act (Save, Run,
  Install, Delete) and have no Undo.

### When the file changed elsewhere

Every save checks that the file is still the version the page loaded. If it was
changed meanwhile (another tab, the Helper, a hand edit), nothing is written and
the toast says **Changed elsewhere** with a **Reload** button: reload the
section, then make your change again. An **Undo** that comes after another
change to the same section is refused the same way. A JSON page warns you when
the file changed since you started typing.

### Restart required

Most changes apply as soon as they are saved. Changing the **embedding model**
(in Models) needs a server restart: a **Restart required** banner appears, at
the top of the Settings page while the dialog is open and above the chat
otherwise. It stays across reloads until you click **Restart server**; **×**
hides it until the next such change.

## Settings assistant

The button at the bottom right of every page opens a drawer with the **Helper**:
ask it about the settings of the page you are on, or ask it to change one. When
it changes something the page refreshes, unless you have unsaved text, in which
case it tells you to save or discard first.

## Preferences

**Theme** (see [Appearance & Themes](05-themes.md)), **Language**, **Prompt
suggestions** and **Desktop notifications**. They apply immediately.

## Editing Agents

The Agents & squads section lists **Agents**, **Squads** and **Plugins** as
tabs; each row opens its own page. **Add agent…** / **Import agent…** (Agents
tab) and **Add squad…** (Squads tab) sit next to the filter; the **⋯** menu holds
**Fleet settings** and **Edit as JSON**. See the dedicated
[Agents Settings](19-agents.md) page for full field-by-field reference.

- **Agents** — an agent's page has General, Instruction, Tools, Sub-agents,
  Skills, Connectors, Behaviour, Lessons and Advanced blocks. A built-in agent
  is read-only except **Enabled** (the `leader` agent always runs). A custom
  agent can be duplicated; only agents you created can be renamed or deleted. A custom agent's Instruction
  block has an **✦ Assistant** that drafts the instruction and description
  with you; nothing is saved until you click the block's **Save**.
- **Plugins** — Claude Code plugins installed on this machine, each with an
  **Enable** / **Disable** button and a page listing its agents and squad.
- **Fleet settings** — the web-search API keys (`serper_key`, `serpapi_key`,
  each with a **Test** button), `bash_timeout_seconds`, and path overrides.
- **Registries** — install agent definitions from remote Git repositories
  (see [Registries](#registries)).

### Squads

A **squad** is a named group `{ leader, members[] }` that a chat session
picks at creation time. Each squad is wired as its own leader +
sub-agent tree; selecting a different squad in the New Chat picker
gives the user a different set of delegable sub-agents while reusing
the same shared agent definitions.

Each squad has its own page:

- **Name** and **Description** — the description is the picker tooltip. The
  name is unique (ignoring case); the `system` squad's name cannot change.
- **Hidden** — keeps the squad out of the New Chat picker and out of routing.
- **Leader** — a select over the leader agents, plus **None**, which makes the
  squad **leaderless** after a confirmation: it then has exactly one member,
  which runs directly with no coordinator (the shape used by `helper` and the
  Omnis router). A leaderless squad is read-only except **Hidden**.
- **Members** — chips over the enabled agents (never the squad's own leader).
- **Delete** — in the page's **⋯** menu; the `system` squad and the router squad
  cannot be deleted.

**Omnis router.** New chats start on the **Omnis router** squad rather than
the `system` squad — it routes each request to the best squad and hands over (see
[Architecture](10-architecture.md#omnis-router-default-chat-routing)). The
router squad (`omnis` by default) is auto-injected when absent and is **not**
listed in the New Chat picker. Choose the router squad — or disable routing —
with the top-level `router_squad` key in `agents.json` (`"none"` disables;
absent ⇒ `omnis`), also overridable via `OMNIS_ROUTER_SQUAD`.

## Models

Two tabs, **Providers** and **Models**, and a **General** page (section menu)
for the single-model override, the `/goal` evaluator, the embedding model and
the Claude model map. A provider page has **Test connection** (with the values
you typed); a model page has **List models** (prefills empty fields from the
provider) and **Detect** for an embedding model's dimension. A model an agent
uses, or a provider a model uses, cannot be deleted. See
[Providers & Models](15-providers.md).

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
  **Add rule** button next to the filter adds a rule to a group (Deny / Ask /
  Allow); the **⋯** menu opens the whole file as JSON.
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
omnis) and its timeout. **Add hook** sits next to the filter; the **⋯** menu has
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

The add buttons next to the filter follow the tab: **Add** (a menu: MCP server,
A2A peer, Import MCP JSON) on All, **Add MCP server…** and **Import MCP JSON…**
(paste a snippet from another tool; Undo is kept) on MCP, **Add A2A peer…** on
A2A. The **⋯** menu holds **Inputs** and **Edit as JSON**.

Opening a row shows its page. Its settings form one whole: change what you
need, then click **Apply** in the bar at the bottom of the page (or **Reset**
to drop the changes). Apply and Reset stay greyed until something changes, and
leaving the page with changes not applied asks first. Actions — **Connect**,
**Sync**, the environment buttons, Duplicate, Delete — take effect at once.

- **Sign-in needed** — when an OAuth server is not signed in for your account,
  a banner at the top of the page says so, with a **Connect** button.
- **General** — **Type** (stdio or http), **Load tools** (automatic, always on
  demand, always declared) and **Apps** (automatic or off). Read-only lines
  show when the server is marked read-only or requires a program; change those
  in the JSON.
- **Connection** — name, command, args, env (or URL and headers). You can
  rename a connector; the page warns when agents still use the old name.
- **Authentication** — for HTTP servers, static headers or OAuth (client id,
  scopes). Choosing OAuth says a sign-in will be needed after Apply; once
  applied, **Connect** / **Sign out** act for your own account.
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
- **New schedule…** (button of the Schedules tab) asks for **When**, **Prompt**, a squad and an
  optional maximum number of runs. Loops are created with `/loop` in the chat they
  belong to. A schedule's target and squad cannot be changed afterwards: create
  another one. "Runs" counts scheduled runs; **Run now** does not count towards
  the maximum.
- An event subscription's page shows its status (with **Retry**, or **Connect**
  when a sign-in is needed), its arguments and filter, and, for one you made
  (**standing**), its instructions, squad and collection to edit. A subscription
  made by an agent (**chat**) shows the chat it is bound to and can be paused or
  deleted. **New event subscription…** (button of the Events tab) builds one from a server and an event.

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

- **Add registry** (the button next to the filter, or of an empty list): name, URL,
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
- **Reindex** (⋯ menu) rebuilds the semantic index of every registry; it
  is offered only when an embedding model is configured.

Nothing is written when you only look: opening a list, a registry, a tab or an
item only reads.
