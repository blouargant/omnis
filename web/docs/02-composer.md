# The Composer

The composer at the bottom of the chat is the single entry point for every
message you send to the agent.

## Sending a message

- **Enter** sends. **Shift+Enter** inserts a new line.
- The **＋** button at the bottom left opens a menu with **Upload from
  computer**, **Add context**, the **Enter mode** switch and **Slash commands**.
  The Enter mode switch toggles the behavior above: when it reads "Enter adds a
  new line", Enter inserts a new line and **Cmd/Ctrl+Enter** sends. Useful when
  drafting longer prompts.
- The round button at the bottom right changes with the turn:
  - **↑ Send** when nothing is running;
  - **■ Stop** while a response streams and the composer is empty — it cancels
    the response (greyed out for a turn running in the background, which this
    browser cannot cancel);
  - **Steer** while a response streams and you have typed something — your text
    is sent to the running turn as a steering note.

## Prompt suggestions

After the agent answers, the empty composer shows a suggested next message in
grey italics with a **Tab ⇥** badge. Press **Tab** to copy it into the composer,
edit it if you like, then send it as usual — a suggestion is never sent on its
own. Start typing and it disappears; clear the field and it comes back.

Suggestions are written by the small evaluator model (the `/goal` evaluator,
`eval_model_ref` in Settings → Models), so each one costs one cheap call, made
only for a chat that is on screen. Turn them off in **Settings → Preferences →
Prompt suggestions**.

## Unsent drafts are kept per session

Text you have typed but not yet sent is remembered **per chat tab**. Switch to
another session (or start a new chat) and the composer clears for that tab;
return to the first session and your half-typed message is back, ready to keep
editing or send. Drafts are in-memory for the browser session — they are
dropped once the message is sent and cleared when the session is deleted, and a
full page reload starts fresh.

## Loaded skills

Skills an agent loads are **not** shown in the conversation
(nor are its skill-listing calls or its reads of a skill's resource files).
Once the first one is loaded, a small **⚡ N skills** bar appears just above
the editor. It is folded by default and only shows the count; it pulses briefly
when a new skill arrives. Click it to unfold the list: each entry shows its
name, how many times it was loaded (×2), the agent that loaded it, and any dependency warning. Click an entry to read the skill's
content. The list is saved with the session, so it survives a page reload.
A rewind or fork keeps only the skills loaded before the cut point. A skill
that **failed** to load still appears in the conversation as an error tool
block.

## Attachments

Click **＋** to attach files in two ways:

- **Upload from computer** — multipart-uploads files to the server; they are
  stored under `$OMNIS_HOME/logs/uploads/<session>/` and the agent receives
  paths it can read with the `read` tool.
- **Add context** — opens a file browser anchored at the server's working
  directory. The selected paths are pinned as a "context" header above the
  prompt and read by the agent on the first turn.

Uploads are session-scoped and garbage-collected when the session is deleted.

## Slash commands

Type `/` (or pick **Slash commands** in the **＋** menu) to open the slash menu. Slash commands
are short prompts the agent expands into a full instruction — for example:

- `/init` — analyze the repository and write a starter **AGENT.md** project
  memory file (see **Project Memory (AGENT.md)**).
- `/review` — review the pending changes on the current branch.
- `/security-review` — run a focused security audit.

The slash registry is populated from the agent's loaded skills; see the
**Skills** section for how to add your own.

## Shell commands (`!`)

Start a message with `!` to run the rest of the line **directly on the host**,
without involving the agent — a shell-escape, like `!` in `vim` or `psql`. For
example:

```
!ls -hal /tmp
!git status
!cd src && go build ./...
```

The command runs on the machine the server is running on, and its output is
shown in a green terminal-style block right in the chat.

- **Permissions are bypassed.** Because you typed the command yourself, it is
  *not* routed through the permission prompts (the `ask` tier). The hard **safety
  floor** still applies, so commands like `rm -rf /` are refused (see the
  **Permissions** section).
- **The working directory persists per session.** `!cd somedir` affects later
  `!` commands in the same session; the directory is shown under each block.
  (Only the directory carries over — environment variables and shell functions
  do not, because each command runs in a fresh shell.)
- **Not part of the conversation.** Shell output is a live convenience: it is
  shown in the transcript but is *not* sent to the model and does *not* survive
  a page reload.

## Project memory (`#`)

Start a one-line message with `#` to append the rest of the line as a note to
the project **AGENT.md** instead of sending it to the agent (a message of
several lines starting with a `# Title` heading is sent to the agent as usual):

```
#always run `make fmt` before committing
```

The note is saved under a `## Notes` section of the repository's `AGENT.md`
(created if missing) and is loaded into the agent's context on every later turn.
See **Project Memory (AGENT.md)** for the full picture.

### Tab completion

As you type after `!`, a completion menu appears, just like a terminal:

- The **first word** completes against executable command names on your `$PATH`.
- **Later words** (and anything containing a `/`) complete against files and
  directories, relative to the session's current directory. Directories get a
  trailing `/` so you can keep completing into them.

Use **↑/↓** to move through the suggestions, **Tab** or **Enter** to accept the
highlighted one, and **Esc** to dismiss the menu. Pressing **Enter** with
nothing highlighted runs the command.

> The same `!` shell-escape and completion are also available in the terminal
> UI (`omnis tui`), where it uses the input field's autocomplete dropdown.

## Environment panel

The panel on the right (toggle it with the panel button in the tab bar) lists
everything around the conversation: squad, working folder and git branch,
context use (with **Compress now**), loaded skills, MCP connectors, files the
agent created (with a download button), git changes, the agent's **background
tasks** (running ones with their time and a stop button, finished ones under
"Finished"; click one to see its output), and the file browser.

The files the agent created include the ones it wrote with a shell command (a
heredoc, `sed -i`, `pandoc -o`, a Python one-liner), not only those written with
its file tools; logs, temporary and build files are left out.

## File preview

A file the conversation produced can be shown in the right-hand column, next
to the chat, like an artifact in Claude Desktop. Open it by clicking:

- a file path the agent gives in its reply (underlined with dots; the small
  download button beside it still downloads) — a full path, or a short name
  such as `report.md` when it is a file the chat created; a file inside the
  chat's working folder is shown by its path relative to that folder,
- a file in the panel's **Results** card,
- an `@file` reference in a message,
- **Preview** in a file's right-click menu in the Files browser.

Markdown is shown rendered (tables, code blocks), images and SVG as images,
PDF in the browser's PDF viewer, HTML as a page (sandboxed: no scripts), and
any other text file as code with line numbers. The header has buttons to show
the source of a Markdown, HTML or SVG file, open it in the editor, copy its
content, download it and close the preview. The preview follows the file: when
the agent rewrites it, it is shown again. Each chat keeps its own preview;
opening the terminal or the environment panel takes the column back. Office
documents and archives cannot be previewed and are offered as a download.

Tool calls appear in the chat as one grey line ("Ran 1 command, used 2 tools");
click it to see each call, and click a call to see its arguments and result.

## Context ring

The small ring next to the **＋** button visualises how much of the
model's context window the current session is consuming. Click it to see:

- Tokens used vs. the model's maximum context.
- Percentage and remaining budget.
- A per-sub-agent breakdown when multiple agents have contributed.
- A **Compress Now** button — invokes the compression plugin, which
  summarises older turns into `agent_memory_*.md` and shortens the live
  history without losing decisions.

The ring fills red as you approach the budget. Compression is also triggered
automatically at high watermarks.
