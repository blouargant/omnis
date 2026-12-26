# Omnis — What's New

<!--
  MAINTAINED FILE — see "What's-new tracking (FEATURES.md)" in CLAUDE.md.

  This is the source for the web UI's "What's new" modal. Rules:
    * One `## A.B — <one-line summary>` section per MINOR version, newest first.
    * The summary after the em dash is shown on its own when a section is
      compacted (old versions in a long span); keep it to a single line.
    * Under each section, `- **Title** — description.` bullets, one per
      user-facing feature. User-facing only — no refactors/internal plumbing.
    * The patch digit C in A.B.C is bug-fixes only; NEVER add a `## A.B.C`
      section. Fold nothing patch-level here.
    * Features still in development go under a `## A.B (in development)`
      section whose version is ABOVE the latest release; the modal filters it
      out until that minor is actually tagged, so it never shows unreleased work.
    * English only (release notes follow the same policy as the docs).
-->

## 2.5 (in development) — Passwords the agent never sees

- **Passwords the agent never sees** — when a command needs a password (sudo, ssh, a database…), omnis asks you for it in a masked field and gives it to the command itself; the agent only gets the command's output, with the password hidden.
- **Password vault for scheduled tasks** — save a password for one exact command, encrypted under your passphrase, and a scheduled task can use it on its own; when the vault is locked, omnis asks for the passphrase over the chat and the task waits. Manage it in **Settings → Passwords**.

## 2.4 — Airier interface

- **One confirmation per action** — when an agent asks you to confirm an action and you say yes, that answer now authorizes the tool call itself: no second permission card for the same thing.
- **MCP connector permissions** — MCP tools no longer ask for confirmation unless the server marks them destructive; a new **Permissions** choice on each connector (Automatic, Allow all, Read only, Always ask) changes that. Existing servers become automatic, so their non-destructive tools stop asking; your own permission rules still win.
- **Open a connector from the chat** — click a server in the environment panel's Connectors card to open its page in Settings → Connectors.
- **Apply and Reset on connector pages** — a connector's settings are saved only when you click Apply (Reset drops the changes), and an OAuth server that still needs your sign-in says so at the top of its page.
- **Clearer add buttons in Settings** — every list shows its add action next to the filter, and an empty list says what it holds and how to add one.
- **Airier interface** — larger buttons, menus and rows, readable text everywhere, and roomier dialogs (collection context, settings).
- **Collections menu** — the sidebar's Collections header gave way to a **Collections** entry under Search and Import: new collection, a dialog to manage every collection (context, rename, colour, delete) and the session sort.
- **Collection icons** — give each collection its own icon from about 2,500 (Lucide), with a search and a few icons the AI suggests from the collection's name, instructions and chats.
- **General is now Miscellaneous** — the collection for chats filed nowhere else is called Miscellaneous (Divers in French) and shows a double chat bubble.
- **Full 1M window on Premium, cheaper long chats** — Premium (Claude Sonnet 5.5) now uses its 1M-token window, and long chats are summarised near 370k tokens to keep each call affordable; set `auto_compact_window` on a model in models.json to use more of it.
- **Permission mode icon** — the composer shows the chat's permission mode as an icon; its menu lists the modes by name ("Bypass permissions", "Plan mode"…), with a tooltip describing each.
- **Archive collections** — archive a whole collection with its chats, instructions and memory, then restore it (or only its latest chats) from the new Archive dialog, which also lists archived chats with their collection.
- **MCP environments per collection** — add environments (test, lab, preprod…) to an MCP connector in Settings → Connectors, then choose in each collection which one its chats use; the agent only sees that environment's tools.
- **MCP servers per collection** — tick MCP servers in a collection's Edit dialog and every chat filed under it gets their tools, with a warning when two selected servers overlap (same URL or same tool names).
- **Edit a collection in one place** — the collection menu's **Edit** opens one dialog for its name, colour, icon, default squad and folder, instructions and memory.

## 2.3 — Agents learn from their tool errors

- **Redesigned Settings** — one page per thing you configure, an Overview of what needs attention, search, changes applied at once with Undo.
- **Removed rules and hooks really stop** — a permission rule or hook removed in Settings no longer keeps applying; a removal made with an older version takes effect after the upgrade.
- **Shipped hooks can be edited** — editing a shipped hook replaces it instead of running it twice.
- **`omnis mcp` command** — add, remove, list and show MCP servers from the terminal with Claude Code's syntax (`omnis mcp add --transport http --auth oauth <name> <url>`); running servers reload at once.
- **Simpler New Chat screen** — a new chat tab now shows a small card with the squad, collection and permissions on the chat's own background, with the message box ready below; type your first message to start. The environment panel stays hidden until the chat exists.
- **Apps from MCP servers** — a tool that comes with an app shows the server's web page in the chat as a card; the page can call its server's tools (through your permission rules), give the agent context, or send a message once you allow it. Runs in a sandboxed frame by default, or on a separate origin with `apps_origin` in `server.yaml`; turn it off per server with **Apps** in Settings → MCP.
- **Shell-written files** — files an agent writes with a shell command appear in Results and refresh the open editor.
- **Agents learn from their tool errors (opt-in)** — off by default; enable with `lessons: {"enabled": true}` in `agents.json` or `OMNIS_LESSONS=true`. When a tool call fails and then works, the agent keeps a one-line lesson; the next time the same error appears the lesson is added to the error, and lessons that keep coming back are placed in the agent's prompt. See and delete them in Settings → Agents → an agent → Lessons; leave one agent out with **Learn from errors**.
- **Skills from MCP servers** — an HTTP MCP server's skills are offered, as `<server>-<name>`, to the agents that use the server, after every file is checked; see them and sync them in Settings → MCP → a server → Skills, or turn them off there. `plugin_mcp_servers` in `agents.json` gives a Claude Code plugin's agents MCP servers.
- **Event subscriptions** — an MCP server that publishes events can wake an agent or start a session: agents watch a job they submitted and are woken in the same chat when it ends; `/watch <server> <event> [json]: <instructions>` or Settings → Automation → Event subscriptions runs your instructions in a new session for each batch of events, with your own sign-in.
- **MCP tools on demand** — an agent whose MCP servers declare too many tools (over `mcp_deferred_budget`, default 10000 tokens) loads the largest ones only when needed through `tool_search`; force it per server with **Load tools** in Settings → MCP.
- **Images and audio from MCP tools** — images a tool returns show as thumbnails in the chat and are sent to vision models (turn on **Vision** in Settings → Models); audio plays in the chat. They survive a reload.
- **Per-user OAuth for MCP servers** — set **Authentication: OAuth** on an HTTP MCP server in Settings → MCP; each user signs in once from a card in the chat (or Connect in the Connectors panel) and Sign out revokes only their own connection. The CLI and TUI sign in through a browser on 127.0.0.1.
- **MCP permission rules use mcp__server__tool for agents too** — an agent's call of an MCP tool is checked, hooked and saved as `mcp__<server>__<tool>` (Claude Code's naming), like an app's call, so one rule covers both; rules written with the bare tool name keep working.
- **Destructive MCP tools ask you in auto mode** — a tool a server marks destructive always shows a permission card instead of being judged by the auto classifier.

## 2.2 — Collection memory

- **Permission mode per chat** — pick `default`, `acceptEdits`, `plan`, `auto`, `dontAsk` or `bypassPermissions` for each chat from the composer pastille, Shift+Tab or `/mode` (or `--permission-mode` in the terminal); `auto` lets a small model approve or block calls instead of asking, and hooks now see the mode.
- **Collection memory** — Omnis remembers your corrections and preferences per collection and applies them in every later chat there.
- **Memory ignores instructions hidden in files** — Omnis only remembers what you said or approved: a note planted in a file or a web page the agent reads is no longer saved as your preference.
- **Dated memories** — each memory shows when it was saved, last changed and how many times you restated it; the most recent wins when two disagree, and an **Oldest first** sort marks project facts untouched for 90 days so you can clean up.
- **Memory review** — `/memory review` (or **Review** in the memory list) proposes merging duplicates, rewriting or deleting contradicted memories and checking old facts; you approve each change before anything is written.
- **Memory catches feedback on drafts** — remarks like "too long, titles are always under 6 words" are now saved as rules, and answers follow what Omnis knows about you.
- **Writes in the working folder no longer ask** — permissions now default to `acceptEdits`: agents create and edit files in the session's working folder without a card; hidden files (`.bashrc`, `.git`, `.omnis`), paths outside the folder and a working folder of `/` still ask.
- **Summarise past chats into a file** — ask for a summary of named conversations and the System squad finds them, reads them and writes the document; finding a chat from another chat now returns the sessions found instead of nothing.
- **File preview** — click a file the conversation produced (a path in a reply, the Results card, an `@file` reference) to show it in a column next to the chat: Markdown rendered, images, PDF, HTML, code.
- **Pinned chats** — pin a chat from its menu (or drag it) and it shows in a Pinned section at the top of the sidebar, above the collections.
- **Soft-skills retired** — soft-skills, the post-session curator and the `/learn` / `/learn-now` commands are removed; collection memory replaces them, and old configurations and conversations keep loading.

## 2.1 — Collection tree and settings dialog

- **Forks show under their conversation** — a forked conversation is listed in the sidebar right below the one it was copied from, with a connector line; a chevron after the original folds its forks away. A conversation's menu has a **Duplicate** entry that makes such a copy of the whole conversation.
- **Web research no longer asks for permission** — the page fetcher reads given pages of a PDF (`pages="3-4"`) and Word, OpenDocument, EPUB and RTF documents, and when an agent still downloads a file with curl or wget it runs without a confirmation card; only uploads, writes outside /tmp and the working folder, or commands that could carry a secret still ask.
- **Sturdier file edits and command output** — parallel edits of one file no longer overwrite each other; an edit still applies when the file uses Windows line endings or typographic quotes; a long command output keeps its end (where errors are) and saves the full output to a file; a long file read says which line to continue from.
- **Sub-agents hold up on long tasks** — a sub-agent's context is now compacted like the main agent's, and a request its model refuses as too long is compacted and retried instead of failing.
- **Unattended runs finish what they start** — with `OMNIS_NON_INTERACTIVE`, a one-shot run whose reply was cut at the output limit, or that wrote a summary instead of its next step, is automatically continued (up to twice).
- **A reply cut in the middle of a file write no longer stops the turn** — when the model hits its output limit while writing a tool call, the request is sent again once, asking for smaller steps, on every surface.
- **Faster, tidier search** — the Grep tool skips files ignored by `.gitignore` and binary files, stops at 100 matches (adjustable), cuts very long lines, and accepts `glob`, `ignore_case`, `literal` and `context` options.
- **Lighter prompts** — the fixed part of every agent's prompt (instructions and tool descriptions) is about a quarter smaller, so each model call costs less.
- **Cheaper research and Kubernetes audits** — the Knowledge squad's leader now searches and reads the web itself instead of delegating to a research agent and a reviewer (about a third of the cost on our research questions, same quality), and Kubernetes compliance audits run one pass instead of two (same results, about a third of the cost).
- **Agents know how much time is left** — set `turn_budget.max_seconds` (or `OMNIS_TURN_MAX_SECONDS`) and, past half of it, every agent is told how many minutes remain, then to wrap up; useful for unattended and CI runs.
- **Sub-agent sessions resume reliably** — a sub-agent returns a short handle such as `reviewer-1`, `"last"` continues the latest one, and a mistyped handle continues your latest session instead of starting over.
- **Read-only agents are really read-only** — the reviewer, the code scout and the investigators can no longer change your project: their shell commands run in a sandbox where any write outside the temporary directories is refused (git stash included), their file writes are limited to temporary paths, and editing tools are removed. Set `read_only` on any agent to do the same.
- **Unattended runs never wait on a question** — with `OMNIS_NON_INTERACTIVE` set, an agent that asks the user something is told at once that nobody will answer and decides for itself.
- **Faster sub-agent starts** — agents no longer spend their first two calls listing skills they already see in their prompt.
- **Lighter requests for the Coding squad** — tools an agent rarely uses (language-server, structural search, worktrees for the coder) are loaded on demand instead of being sent with every request, cutting the coder's fixed prompt by about a third; set `deferred_tools` on any agent to do the same.
- **Long conversations hold up better** — automatic compaction now uses each model's real context window and leaves room for the reply; when a provider still refuses a request as too long, it is compacted and sent again instead of failing; the summary it leaves is a checkpoint (goal, progress, decisions, next steps, files) and the most recent work stays verbatim. The context ring shows the same window.
- **Agents can read PDFs on the web** — web research now reads PDF documents (manuals, datasheets) as text instead of failing, and a blocked or missing page is reported as an error rather than read as content.
- **Claude Code plugins** — omnis runs the agents, skills and guard of Claude Code plugins installed under /etc/agentskills/claude (e.g. iapcli's IA Parc squad), and lets you turn each plugin off in Settings.
- **Collection tree** — the middle column is gone: each collection is a foldable group in the sidebar listing its own chats, with ＋ to start a chat in it and its menu on hover; search, sort and bulk select live in the sidebar too.
- **Choose the collection of a new chat** — New Chat opens a draft where you pick the collection (and squad) before sending.
- **What the agent is doing, in the side panel** — the Background tasks card now also lists the delegations to sub-agents and the commands running in the current turn, with their elapsed time; a click jumps to the call in the chat.
- **Claude-style look** — a calmer cream and terracotta design (light, plus a new Terracotta Dark theme), a centred chat column with unframed answers, and a single rounded composer whose ＋ menu holds attachments, context, the Enter mode and slash commands; one round button sends, stops or steers.
- **Environment panel** — a right-hand panel under the tab bar shows the question you are reading the reply to, lists the session's squad, folder and git branch, context use, loaded skills, connectors, produced files, git changes, background tasks (with a stop button) and the file browser; tool calls shrink to one quiet line that unfolds on demand and is kept across reloads.
- **Terminal in the chat** — each conversation has its own terminals, opened in its folder in the chat's right column (several with +), in the theme's light or dark colours; the environment panel comes back when you hide them.
- **Max output tokens per model** — set a model's output ceiling in Settings → Models, so replies are no longer cut at 4096 tokens by a gateway that does not know a new Claude model; a reply that does hit its limit now ends with a visible notice instead of stopping mid-sentence.
- **Long web pages read section by section** — research agents get a long page's outline and fetch only the section they need, or search the page for a term, instead of a page cut in the middle.
- **Account menu and settings dialog** — the sidebar footer is one account button whose menu opens your archived sessions (search, read, restore), Settings (Ctrl+,), Appearance, Language and Documentation in a dialog over the chat.

## 2.0 — Durable agent questions

- **Questions survive a restart** — a question an agent asked you is kept across a server restart or crash; answering it afterwards resumes the task.
- **Reply suggestions** — after each answer the composer shows a suggested next message; press Tab to use it (never sent automatically). Toggle in Settings → Appearance.
- **Shared server with platform login** — one omnis-server can serve several users of a platform that already has a web login: each user is recognised from their session cookie, sees only their own chats, and the agent runs platform CLI commands with their identity.
- **Compact tool calls** — a run of consecutive tool calls folds into one line ("5 calls · Read ×2 · Bash ×3"); click it to see every call.
- **Loaded skills bar** — skills and soft-skills an agent loads no longer clutter the conversation: a folded "⚡ N skills" bar above the composer counts them; unfold it to see each one (and read its content). Saved with the session.
- **Discreet wrap-up question** — the optional end-of-session feedback question no longer opens a card above the composer: a small "?" pulses in the composer toolbar; click it to answer, or ignore it and it goes away after two minutes. It now says plainly what it asks (did the answer give you what you needed?) and is asked in your language.
- **Choose the squad new chats start on** — `start_squad` in `agents.json` (or `OMNIS_START_SQUAD`) makes new chats open on a given squad instead of the Omnis router; it can still hand other requests back to Omnis.

## 1.9 — Collection memory management, a Linux admin agent & Kubernetes change validation

- **Collection memory size** — choose a Small / Medium / Large memory budget per collection; a live word counter shows how close you are.
- **Automatic memory updates** — opt a collection into keeping its memory current from recent chats, with one-click revert.
- **Collection colour pastilles in the collapsed sidebar** — when the sidebar is collapsed to a rail, each collection now shows its initials in its own colour (instead of a plain folder icon), and hovering shows the full collection name.
- **Foldable question card** — a pending agent question can be collapsed to its title line so you can read the conversation behind it, then reopened to answer; a half-typed answer survives the fold.
- **Linux admin agent** — the System squad can now make careful, preview-first changes to your Linux workstation (packages, systemd services, config files, users, networking), with every change permission-gated.
- **Validated Kubernetes changes** — every cluster change is now previewed and checked before it can be applied: manifests are diffed and dry-run against the API server, deletions are checked for blast radius and ownership, and an independent reviewer agent must approve the change before it can proceed.
- **Per-user identity** — omnis-server can run as one instance per user behind your SSO gateway: it knows which user it serves, refuses requests for anyone else, and shows "Signed in as <login>" in the sidebar.

## 1.8 — Collection context & session search

- **Per-collection context** — a collection can carry persistent instructions + memory that follow a workstream across repos, plus a seeded starting squad and working directory.
- **Assisted collection memory** — generate a collection's memory from its recent chats, and a drafting assistant that helps you write the instructions.
- **Agent instruction assistant** — a drafting assistant on the agent Settings panel that helps you write an agent's system instruction and public description, grounded in the agent's own tools, skills, and model.
- **Squad graph view** — a Graph toggle in Settings → Agents → Squads visualises a squad's delegation tree (leader → members → nested sub-agents); for the Omnis router it shows the squads it can route to. Click a node to jump to that agent or squad.
- **Find a past chat** — search every past conversation (including archived) from the new-tab landing page or a chat.
- **More web-search providers** — added Serper.dev as the recommended provider, with a "Test" button for web-search API keys in Settings.

## 1.7 — Nested sub-agents, spend budgets & a responsive UI

- **Session Collections** — a three-pane, email-style layout that files chats into thematic folders, each with its own colour.
- **Nested sub-agents** — any agent can now delegate to its own cheap "gatherer" team, keeping expensive models off raw retrieval.
- **Per-turn spend budget** — a runaway turn pauses and asks you before it keeps spending, instead of burning tokens unattended.
- **Deep-research tier** — a dedicated research reviewer checks findings for accuracy before they're delivered.
- **Responsive small-screen layout** — an off-canvas navigation drawer makes Omnis usable on a phone.
- **Copy button on code blocks**, **import a chat from a file**, and replies now come back in your own language.

## 1.6 — Coding squad, session spawning & multi-kind registries

- **Coding squad with language-server (LSP) integration** — symbol lookups, diagnostics, safe renames, and quick-fix code actions for token-efficient coding.
- **Session spawning** — an agent (or you, via /spawn) can start a fresh background session and get the result delivered back.
- **Multi-kind remote registries** — one registry can serve skills, agents, MCP servers, A2A peers, squads, commands, and permission rule-sets.
- **Layered configuration** — per-user edits keep tracking package updates instead of freezing the whole config.
- **Per-session working directory** — a chat (and its forks) remembers where it works, surviving restarts.
- **New themes** — Terracotta, Ivory, and claude-light, plus a restyled composer and editor.
- **Independent Kubernetes compliance auditor** with sharper auditing skills.

## 1.5 — Automation, goals & resumable sub-agents

- **Automation** — /loop and /schedule run a prompt on a recurring timer, managed from Settings → Automation.
- **/goal** — Omnis keeps taking turns on its own until a small evaluator model judges your goal met.
- **Resumable sub-agent sessions** — the leader can continue a sub-agent's exact prior work instead of restarting it.
- **Prompt caching for Anthropic models** for faster, cheaper multi-turn chats.
- **Light-theme polish** — color-scheme support and a friendly default theme for first-time visitors.

## 1.4 — Sidebar refresh

- **Refreshed sidebar** — app logo and styling adjustments.

## 1.2 — Self-update, fork/rewind & background server

- **In-app self-update** — Omnis detects a newer release and installs it in one click for your install method.
- **Fork & rewind conversations** — branch a chat from any earlier turn, or roll it back to edit and resend.
- **Background server** — `omnis-server start / stop / status` runs the server detached so it frees your terminal.
- **Auto-generated chat titles** — a new chat gets a topic-bearing name from your first message.
- **Desktop notifications** — get pinged when a background task finishes or a reply lands while you're away.
- **Background command monitoring** — watch a long-running command and react to matching output.
- **Draft preservation across tabs** and a **shared Agent-Skills registry**.

## 1.1 — The Omnis router, resilient streaming & health checks

- **Omnis router** — every new chat is routed to the squad best able to answer it, and re-routed when the topic changes.
- **Lifecycle hooks** — run your own shell commands on tool/prompt/session events via hooks.json.
- **Provider health checks** — a warning banner and fix-it modal when a model provider is unreachable.
- **Resilient turn streaming** — a turn survives a dropped connection and reconnects mid-work.
- **Custom slash commands** — create and edit your own /commands.
- **Cross-browser session sync** and **per-agent token usage & cost breakdown**.
- **Kubernetes and Knowledge squads**, plus **pip install** (`omnis-agent`).
