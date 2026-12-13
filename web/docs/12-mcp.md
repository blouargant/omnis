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

## From the terminal (`omnis mcp`)

`omnis mcp` adds and removes servers with Claude Code's `claude mcp` syntax:

```bash
omnis mcp add --transport http --auth oauth iaparc https://test.iaparc.atoutlinux.net/mcp
omnis mcp add -e API_KEY=MY_KEY_VAR files -- npx -y @modelcontextprotocol/server-filesystem /data
omnis mcp list
omnis mcp get iaparc
omnis mcp remove iaparc
```

| Flag of `add` | Meaning |
|---|---|
| `--scope user\|project` | `user` (default) writes `~/.omnis/mcp_config.json`; `project` writes `./.agents/mcp_config.json` |
| `--transport stdio\|http\|sse` | `sse` is stored as `http`. Default: `http` with a URL, `stdio` with a command after `--` |
| `-e, --env KEY=value` | environment of a stdio server (repeatable) |
| `-H, --header "Name: value"` | header of an http server (repeatable) |
| `--auth oauth` | per-user OAuth sign-in (with `--client-id`, `--client-secret`, `--oauth-scope`) |
| `--read-only` | the server's tools change nothing (it may be mounted on read-only agents) |
| `--deferred true\|false` | load its tools on demand, or always declare them |
| `--force` | replace a server of the same name in that scope |

Flags may come before or after the name. Only the difference from the shipped
config is written, and the change can be undone with `/rollback`. `remove`
without `--scope` removes the server where it is defined; a server shipped in
`/etc/omnis` is hidden by a `servers_removed` entry in `~/.omnis`.

Every `omnis-server` running on the same `~/.omnis` reloads its config at once
(the command says how many); a `--scope project` change reloads only the
servers started in that directory, the ones that read its `.agents`. On
Windows, use **Reload** in Settings. `list` and `get` hide header and
environment values, URL passwords and query values, and the value of an
argument such as `--api-key`.

When you add, under your own scope, a server the system config already ships,
`~/.omnis/mcp_config.json` keeps only the fields you changed: the others still
come from the shipped definition (`omnis mcp get` shows the result).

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

## Signing in with OAuth (per user)

A remote (HTTP) MCP server that supports OAuth can be used with **your own
account**. Declare it with `"auth": "oauth"`:

```json
{
  "servers": {
    "github": {
      "url": "https://api.githubcopilot.com/mcp/",
      "auth": "oauth",
      "oauth": {
        "client_id": "Iv1.abc123",
        "client_secret": "GITHUB_OAUTH_SECRET",
        "scopes": ["repo", "read:org"]
      }
    }
  }
}
```

`oauth` is optional: leave it out for servers that register clients
automatically. `client_secret` is read like other secrets (an environment
variable name first). `scopes` narrows what the server advertises (if none of them
is advertised, they are requested as written). A provider that cannot register
omnis by itself (GitHub, for example) needs `client_id`. In
**Settings -> MCP**, pick **Authentication: OAuth** on the server.

**How you sign in.** Nothing is asked up front. When an agent first needs the
server, a **Connect to <server>** card appears in the chat and the turn waits;
open the sign-in page, approve, and the turn resumes by itself. You can also
sign in ahead of time from the **Connectors** card of the environment panel or
from Settings -> MCP, and **Sign out** there. A sign-in card is only shown in a turn
someone can answer. A scheduled routine, a `/loop` run, a message from another
session, a background-task notification, a spawned session's result and an
inbound A2A call never show one: the tool call fails with "Sign in to
<server> first", so sign in once (from the Connectors card) and those runs then
use your token. The card waits as long as you like; once you
open the sign-in page you have 10 minutes to finish it. If you click **Connect**
and never open the page, nothing is blocked: clicking **Connect** again, or an
agent needing the server, starts a fresh sign-in.

**Each user has their own connection.** In a shared deployment one user's token
is never used for another user's call. Tokens are refreshed automatically and
kept across restarts; signing out removes only your own.

**Where tokens live.** In `mcp-oauth.json` under your omnis home (mode 0600),
and the OAuth clients omnis registered with each provider in
`mcp-oauth-clients.json`. They are **not encrypted**: omnis runs as one Unix
account, so a key held by the process would not protect them from that account.
Treat the omnis home like your SSH keys.

### Web server: public URL

The provider sends you back to omnis at
`<public base>/api/mcp/oauth/callback`. omnis learns its public base from, in
order, `public_url` in `server.yaml` (or `OMNIS_PUBLIC_URL`), else the address
your browser used. **Set `public_url` when omnis sits behind a proxy that
rewrites the `Host` header** (or you reach it by an address the provider cannot
return to). With an `https` `public_url` omnis also publishes its client
identity document, so providers that support it need no registration at all
(without `public_url`, omnis registers itself with the provider instead).

### CLI and TUI

There is no web callback in the terminal: omnis listens briefly on
`127.0.0.1` on a random port, prints the sign-in URL (CLI) and opens your
browser when it can. Sign-in is available during a turn; the TUI shows the URL in the chat
pane.

### Provider notes

- **IA Parc**: write the server `url` exactly `https://<fqdn>/mcp` (no trailing
  slash). The web callback needs an **https** public base (the loopback of the
  CLI/TUI works as is). Client registration is automatic; no `oauth` block is
  needed.
- **GitHub**: it does not register clients automatically. Create an OAuth app,
  put its id in `oauth.client_id` (and the secret in `oauth.client_secret`), and
  add omnis's callback URL (`<public base>/api/mcp/oauth/callback`) to the app's
  settings. If your public base changes, update it there too.

## Environments (one connector, several deployments)

The same MCP connector often exists in several places: a test, a lab and a
preprod deployment of one service, each with its own tools (sometimes in
different versions). Omnis lets a **collection** decide which one a chat uses,
so the same agents and squads talk to the lab in a "Lab" collection and to
preprod in a "Preprod" one.

**Add an environment.** Settings → Connectors → open an HTTP connector →
**Environments** → **Add environment**: give it a label (and a URL). The first
time, you also name the connector's own deployment (its first environment).
The new environment copies the connector's settings (sign-in, headers…) but
never shares a credential: sign in to each environment on its own. Each
environment can be renamed, opened (it is an ordinary server entry), deleted,
and one can be marked **Default**. Environments appear under their connector,
not as separate connectors. Only HTTP servers can have environments.

**Pick one per collection.** Collection **⋯** → **Edit** → **Connectors**: one
select per connector that has two or more environments — **Default (label)**,
each environment, or **None**. Miscellaneous (General) has the same section
from its **Memory…** dialog, and it is what the CLI and TUI use.

**What a chat sees.** Only the tools of the chosen environment, and every call
goes to that environment — for the agent and its sub-agents alike. The
Environment card of the side panel shows `Connector: label`, and the agent is
told which environment is active. If you move a chat to another collection (or
change the binding), the agent is told the environment changed so it does not
reuse the old results as current.

**Resolution.** The collection's choice, else the connector's default
environment, else **none**: with no default and no choice the connector's
tools are unavailable and the agent is told to ask you to pick one. A choice
naming an environment that has since been deleted also resolves to none, never
to another environment. A connector with a single environment is unchanged.

**Safety rules.** Deleting an environment that a collection explicitly
chose, or the connector's own server while it still has environments, is
refused (the message names what uses it); a collection that only follows the
default does not block a delete. Deleting the **last** other environment turns
the connector back into a plain server, so its tools reach every collection:
this is refused unless the connector's own server was the default and no
collection chose **None**. Chats of an archived collection keep that
collection's choice. Skills a server publishes, event subscriptions made by the agent and
permission rules follow the real environment (`mcp__<server>__<tool>`), so you
can be stricter on preprod than on the lab.

**Shared server (cookie mode).** Environments are shared by every user, but
each user's **choice** is their own, stored with their collections. Ordinary
users cannot change a connector's **default** environment (it would switch
everyone's unbound collections); adding environments is allowed, as long as
the connector's own server stays the default.

## Servers per collection

A collection can add MCP servers of its own: open the collection's **⋯** menu →
**Edit**, and in **Connectors** tick the servers it should use (Miscellaneous
has the same section). Every chat filed under that collection then gets those
servers' tools, on top of the tools its agents already have; the router squad's
routing step never does. Servers must already be declared in Settings →
Connectors; with none declared the section says so and links there.

- **Order matters.** If two selected servers expose a tool with the same name,
  the first one in alphabetical order wins; a collection tool also replaces an
  agent's own MCP tool of the same name. An agent's built-in tools (`Read`,
  `Bash`, its sub-agents, …) always win: a collection tool with one of their
  names is not offered.
- **Overlap warning.** When you save a changed selection, Omnis checks whether
  servers share a URL or tool names. You are asked to **Validate** or **Refuse**
  only when there is an overlap, or when a server you just added could not be
  checked; removing a server never asks.
- **Read-only agents** only get servers declared `read_only`. An agent can opt
  out with `"collection_connectors": false` in its `agent.json`.
- **Large servers** are loaded on demand with `tool_search` on agents that
  already use it, like other deferred MCP servers.
- A server you tick that needs an input value, an install, or is set to load on
  demand is contacted at the chat's first message, so its prompts appear then.
- A server removed from Settings → Connectors disappears from the list; the
  collection forgets it the next time you save a changed selection.
- Utility chats (the Settings assistant, drafting assistants, session search)
  never get collection servers.
- Permissions, skills and event subscriptions follow the real server
  (`mcp__<server>__<tool>`). The environment panel's Connectors card marks these
  servers with a **collection** badge.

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
- **Per server.** In **Settings → Connectors**, each server has a **Load tools**
  choice: **Auto** (the budget decides), **Always on demand** (`"deferred": true`
  in `mcp_config.json`; the server is not started until a `tool_search` names
  it) or **Always declared** (`"deferred": false`).

Tool listings are cached for a few minutes and refreshed when a server reports a
change; a server that fails to list its tools never breaks a model request.

## Skills from MCP servers

A remote (HTTP) MCP server can publish **skills** as well as tools. Omnis
downloads them, checks them, and offers them to the agents that use that
server, next to your local skills.

**Who sees them.** An agent sees a server's skills when it has both the `mcp`
and `Skill` tool groups and lists the server in its MCP servers. A read-only
agent only gets them from servers marked `read_only`. Other agents do not see
them.

**Names.** A server skill is named `<server>-<name>`, for example
`aiforge-iaparc` for the `iaparc` skill of a server called `aiforge`. Its
description ends with "(from MCP server <server>)".

- If you have a local skill with exactly that name, your local skill is used
  and the server's copy is skipped.
- If you have a local skill with the server skill's original name (`iaparc`),
  it is hidden for the agents that use the server, so they see one copy: the
  server's. Agents that do not use the server keep your local skill.

**Checks.** Every file is checked against the size and checksum the server
announces before it is used. A skill is limited to 512 files and 16 MiB, and
its files must stay inside the skill's folder. If a check fails, the previous
copy is kept and Settings shows "1 skill could not be verified; previous copy
kept" (or "N skills…") until a sync where every skill passes. Server skills cannot change an agent's permissions: a
`permissions.json` or `requires.json` in a server skill is ignored, and so are
frontmatter keys other than name, description, license, compatibility and
metadata.

**When they are refreshed.** At startup, then at most once an hour per server,
after you sign in to the server, and when you click **Sync**. Nothing is
downloaded when the server's list has not changed. A skill the server no longer
lists is removed. If the server is down, agents keep using the last copy. A
skill synced after startup shows up without a reload.

**Credentials.** The skills are the same for every user, so Omnis keeps one
copy for everyone (under `~/.omnis/cache/mcp-skills/`). It syncs with any user
who has a credential for the server. When nobody has one yet, Settings shows
"No user has a credential for this server yet". The **Sync** button uses your
own credential; if you have none, the shared status does not change and the
button says "Sign in to <server> first" (or "<server> needs an input value
first" when the server's headers ask for a value you have not given yet).
Right after startup a server may show "The server is not loaded yet": it is
synced as soon as the agents are built.

**Settings → Connectors → a server.** For an HTTP server, the **Skills** block shows
how many skills the server has, when they were last synced, the last error, and
the skill names, with a **Sync** button. The **Skills** select is **Auto** (sync
them) or **Off** (never ask this server for skills; saved as `"skills": false`).
Off creates no skills folder for the server, but a folder already synced stays
on disk, unused: no agent gets those skills.

```json
{ "servers": { "aiforge": { "type": "http", "url": "https://…/mcp", "skills": false } } }
```

**Claude Code plugins.** A plugin's agents do not mount MCP servers by
default. `plugin_mcp_servers` in `agents.json` gives them some:

```json
{ "plugin_mcp_servers": { "iapcli": ["aiforge"] } }
```

Every agent of the `iapcli` plugin then mounts `aiforge` (its tools and its
skills) and is told to prefer those tools to the command line. A server name
that is not in `mcp_config.json` is ignored (logged), and so is a plugin name
that is not installed (a typo). If you edit one of these agents in Settings and
set its tools without `mcp`, your list replaces the plugin's, so the agent no
longer mounts the servers and loses their tools and skills.

**Same folder.** Two servers whose names differ only by case or punctuation
(`AI_forge` and `ai-forge`) would share one skills folder: only the first in
alphabetical order gets skills (the other is logged).

**Limits.** Skills whose files the server builds on request ("dynamic") are not
supported. Skills over MCP have not been tested against IA Parc yet.

## Apps from MCP servers

Some MCP tools come with an **app**: a small web page the server provides
(MCP Apps). When an agent calls such a tool in the web UI, the page appears in
the chat right after the tool's run, as a card with the server and tool name.
The page can show the result, let you act on it, and talk to Omnis. The CLI
and TUI show the tool's text result, as before.

**The card.** It appears when the tool has finished (there is no placeholder
while it runs). Its header has a badge (**sandboxed** or **isolated origin**,
see below; hover it to see which web addresses the app may contact), a
fullscreen button (Escape returns to the chat) and a close button. The tool's
text result is folded below the page. A page that does not start within 10
seconds is replaced by "This app did not start" and the text result. The card
is still there after a reload; switching chats or splitting a pane restarts
the page, so whatever it held in memory is lost. Cards are shown for the
calls of chats you are working in, including a sub-agent's calls. Turns that
run on their own (scheduled routines, mailbox messages, spawned sessions,
event subscriptions, A2A calls) show the text result only.

**What an app may do, and what it may not.**

- **Call tools of its own server**, and only those the server marks for apps.
  Each call goes through your permission rules, with the chat's permission
  mode and your hooks, exactly like an agent's call. A call that needs
  confirmation shows a permission card saying it comes from the app. In
  `auto` mode the call is not judged by the classifier: you are asked. A tool
  the server marks destructive always asks, even when a rule allows it; in
  `dontAsk` mode, which never shows a card, it is refused instead (in
  `bypassPermissions` mode nothing asks). "Allow all … this
  session" on an app's card covers that app's server only, and never what an
  agent may do; an agent's session grants do not cover the app either. Rules
  saved with "in this project" or "always" apply to both.
- **Read its own server's app pages** (nothing else from the server).
- **Send a message in the chat for you.** You are asked each time, below the
  page: **Deny**, **Allow**, or **Allow for this app** (no more questions from
  this server's apps in this chat until you reload the page). The buttons work
  half a second after they appear, so a click aimed at the page cannot hit
  them by accident, and hidden characters in the text are shown as codes such
  as `\u202E`. One message at a time. The message is sent as
  `[App <server>/<tool>] …`; Omnis never treats it as your own words (it is not
  used to save a memory, and in `auto` mode the classifier does not take it as
  your request). If a turn is running, it is added to that turn.
- **Give the agent context** ("update model context"): a short text (up to
  8 KiB) the agent sees, marked as data from the app, with your next messages.
  The latest update of each app replaces the previous one. It is kept when you
  switch chats or reload, and removed when you rewind past the tool call or
  delete the chat (and when the server restarts). Expect a slightly higher
  cost per turn while an app gives context, because it changes what the model
  sees each turn.
- **Open links** in a new tab (http and https only).
- Copy to the clipboard, if it asks for it. Camera, microphone and location
  are never granted.

The page never sees your Omnis token, cookies or other pages, and can only
reach the web addresses it declared. Its tool calls and page reads are
recorded in the event log. An error from the server reaches the app as
"MCP server error" (the details stay in the server log).

**Two modes.** Settings → Connectors shows which one the server runs.

- **Sandboxed** (default, nothing to set up). The page runs in a sealed frame
  with no web origin. It works everywhere, but the app cannot use browser
  storage (local storage, cookies), and this is not what the MCP Apps
  specification asks of web hosts.
- **Isolated origin.** Set `apps_origin` in `server.yaml` (or
  `OMNIS_APPS_ORIGIN`) to a second address, for example
  `https://apps.example.com` or `http://127.0.0.1:8091`. The page then runs on
  that address, as the specification requires, and apps keep their browser
  storage. All apps share that one address (and its storage). Requirements:
  - `public_url` must be set too.
  - With a platform sign-in cookie (`identity_mode: cookie`), the address must
    be another site: the same host name, or the same domain (such as
    `apps.example.com` for omnis at `omnis.example.com`), stops the server at
    startup. With a token, another port on the same host is enough.
  - `apps_addr` (for example `127.0.0.1:8091`) adds a listener that serves only
    the app frame page; recommended. The app frame page is always at the root
    of the apps address (`/mcp-app-proxy.html`), also when Omnis runs under a
    `base_path`.
  - Behind a reverse proxy, the proxy must keep the `Host` of requests to the
    apps address, or set `X-Forwarded-Host` (or `Forwarded: host=`) to it.
  - If Omnis is on `https`, the apps address must be `https` as well (an
    `http` one gets no referrer, and the frame refuses to start).

```yaml
public_url: https://omnis.example.com
apps_origin: https://omnis-apps.example.net
apps_addr: 127.0.0.1:8091
```

**Per server.** In Settings → Connectors → a server, **Apps** is **Auto** (show its
apps) or **Off** (saved as `"apps": false`): the tools give their text result
only and the server's app-only tools cannot be called. Tools a server marks
for apps only are never offered to agents, even with apps off.

**Limits.** In sandboxed mode, a page that navigates its own frame to another
document loses the security policy Omnis added (a web platform limit): Omnis
then stops talking to it and shows the text result with a note. The per-app
`domain` a server may ask for is ignored. A forked chat shows "This app could
not be loaded" on the app cards it copied (the fork does not copy the apps'
stored data, as with tool images).
Picture-in-picture is not offered. Apps have only been tested with test pages
written for Omnis, not with a third-party app yet.

## Images and audio from tools

A tool can return images or audio. omnis stores them under the session's
media folder and shows them in the chat: images as thumbnails (click to
enlarge) and audio with a player. They are still there after a reload.

- **Vision models.** Images are sent to the model only when its entry in
  **Settings → Models** has **Vision** on (`"vision": true` in `models.json`;
  off by default). A model without it only sees a text note. Audio is never
  sent to the model. A file over 20 MiB is not kept.
- **What the model receives** is a reduced copy: at most 2000 × 2000 pixels and
  about 4.5 MB (a GIF becomes a PNG; a large PNG may become a JPEG; WebP is not
  sent). An image larger than 64 megapixels is refused.
- **Budget.** Past about 25 MiB of images in one request, the oldest are
  replaced by a short text note until about 15 MiB remain. Each image counts
  about 1 500 tokens for context compression.
- Images you attach to a message or read with `Read` are not affected.

## Tool annotations and permissions

A server may mark a tool as *destructive* (`destructiveHint`). In `auto`
permission mode such a call is never decided by the small judge model: it
always goes to you as a permission card. For the other calls, the judge is
told what the server claims about the read-only and destructive hints, as
information only; the idempotent and open-world hints are not used. A
hint never lets a call through that your rules would block. The one exception
is the connector's **Permissions** setting, which you choose: *Automatic* lets
through a tool that is not marked destructive (a tool with no annotation counts
as not destructive), and *Read only* lets through only a tool marked read-only
and not destructive. In
`bypassPermissions` mode nothing changes.

## Reconnection

If a server's connection drops (for instance a stdio server restarted), the
next call reconnects once, with a fresh process for stdio servers.

## Importing from other tools

The MCP panel accepts JSON snippets from other MCP catalogues (Claude Desktop,
Cursor, etc.). When you paste:

- Duplicates are detected by `name`.
- For each duplicate you choose **Merge** (keep both), **Replace**, or **Skip**.
- Inputs defined in the snippet are imported into the **Inputs** section, with
  the same conflict resolution.

## Tool naming

The model calls an MCP tool by its own name (e.g. `list_repos`), but
permissions and hooks see it under its server-qualified name
(`mcp__github__list_repos`), as in Claude Code. The **Permissions** panel uses
that naming, so you can scope rules per-server (`mcp__github`), per-tool
(`mcp__github__list_repos`), or across a server's traffic (`mcp__github__*`) in
any of the `allow` / `ask` / `deny` tiers. The same name is used when an app (a
page an MCP tool shows in the chat) calls the tool, so one rule covers the
agent's and the app's calls. **Allow always** / **Allow in this project** on an
MCP tool's card saves a rule for that tool with exactly those arguments, under
`mcp__<server>__<tool>`; it then covers the same call from the agent or an app.

Rules written with the bare tool name (`list_repos`) still work for the
agent's calls (the server log says once per rule that it should be written
`mcp__github__list_repos`); a bare-name **deny** or **ask** rule also applies to
an app's calls, a bare-name **allow** rule does not. An allow written as a
regular expression must name the qualified tool from its start
(`^mcp__github__…`) to cover it. Hook
matchers are regular expressions over the tool name: an unanchored
`list_repos` still matches `mcp__github__list_repos`, but an anchored
`^list_repos$` no longer does — write `mcp__github__list_repos`.

## Confirmations for MCP tools

By default a tool of an MCP server runs without a confirmation card, except
when the server marks it as destructive. In **Settings → Connectors**, each
server has a **Permissions** choice (`"permissions"` in `mcp_config.json`):

- **Automatic** (no key): every tool runs, except those the server marks
  destructive, which ask.
- **Allow all** (`"allow"`): every tool runs, destructive ones included.
- **Read only** (`"read_only"`): only tools the server marks read-only run;
  the others ask.
- **Always ask** (`"ask"`): every tool asks. Any other value is read as this.

Your own rules in **Settings → Permissions** always come first: a `deny` or
`ask` rule for a tool still applies whatever the connector says, and Plan mode
still does not run anything. An environment of a connector uses the
connector's choice.
