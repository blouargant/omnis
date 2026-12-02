# `omnis mcp` — add and remove MCP servers from the terminal (short design)

## Why

Adding an MCP server today means opening Settings → MCP or editing
`mcp_config.json` by hand. The user wants one terminal line, with the syntax
people already know from Claude Code:

```bash
omnis mcp add --transport http --auth oauth aiforge-test-oauth https://test.iaparc.atoutlinux.net/mcp
```

and the running `omnis-server` must pick the change up without a manual Reload.

## Goals

- `omnis mcp add|remove|list|get` in the `omnis` binary.
- Claude-compatible flags; omnis extras for what omnis supports.
- Writes go through the same layer-aware path as Settings (delta only,
  journaled for `/rollback`).
- Every running `omnis-server` sharing this `$OMNIS_HOME` reloads its config.

Non-goals: `add-json`, `add-from-claude-desktop`, editing `/etc/omnis`,
Windows reload (Windows prints the reminder instead).

Anti-goal: a command that needs the server's token, address or cookie.

## Approaches (user picked A)

- **A. Local signal (chosen).** Each server records itself in
  `$OMNIS_HOME/run/` and reloads on `SIGHUP`; the CLI signals every live one.
  No network, no token, works in cookie mode; Unix only.
- B. HTTP `POST /api/config/reload` with a token from env/`server.yaml`: fails
  in cookie mode and when the token lives only in the server's environment.
- C. The server watches `mcp_config.json`: no CLI coupling, but every hand
  edit reloads, possibly mid-save — broader than asked.

## Design

### Commands

```
omnis mcp add [flags] <name> <url>            # http
omnis mcp add [flags] <name> -- <cmd> [args…] # stdio
omnis mcp remove [--scope user|project] <name>
omnis mcp list                                  # merged view: name, transport, target, layer
omnis mcp get <name>                            # one server, secrets redacted, its layer
```

`add` flags:

| Flag | Meaning |
|---|---|
| `--scope user\|project` | `user` (default) = `$OMNIS_HOME`; `project` = `./.agents/` |
| `--transport stdio\|http\|sse` | `sse` is accepted as `http`; default: `http` when a URL is given, `stdio` after `--` |
| `-e, --env KEY=val` | repeatable, stdio env |
| `-H, --header "Name: value"` | repeatable, http headers |
| `--auth oauth` | `auth: "oauth"` |
| `--client-id`, `--client-secret`, `--oauth-scope` (repeatable) | `oauth` block |
| `--read-only` | `read_only: true` |
| `--deferred true\|false` | `deferred` |

`add` on an existing name in the target scope is an error unless `--force`
(replaces it). Name must be a valid server name (same rule as Settings).

### Writing

- Read the merged section, set/delete `servers[name]`, write the delta to the
  **chosen layer** (a `configedit` helper that takes the target layer instead
  of `WritePath`'s own choice). Journaled like any config write.
- `remove` without `--scope`: the highest of project/user layers that defines
  the server; a server only in `/etc/omnis` (or the Agent-Skills layer) is
  removed with a `servers_removed` tombstone in the user layer. Unknown name ⇒
  error.
- Output: the file and layer written, then the reload result.

### Reload

- Server: at boot (foreground and `start`) write
  `$OMNIS_HOME/run/omnis-server-<pid>.json` `{pid, addr, base_path, started}`;
  remove it on clean exit. On `SIGHUP` run the same reload as
  `POST /api/config/reload` (`manager.Reload` on the root context) and log it.
- CLI: after a successful write, list `run/*.json`, drop files whose pid is
  dead (and delete them), send `SIGHUP` to the rest; print
  `reloaded N running server(s)` or `no running server: changes apply at next start`.
- Windows: no file written, no signal; print the reminder.

## Left to the builder

Package layout (`cmd`-style file at repo root like `permissions_cmd.go`, logic
in a testable package), exact table format of `list`, whether a SIGHUP reload
emits the existing config-reload event to open browsers, and the docs page
(`web/docs`) + CLAUDE.md + FEATURES.md bullets.
