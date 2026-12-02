# `omnis mcp` CLI Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `omnis mcp add|remove|list|get` edits `mcp_config.json` from the terminal and makes every running `omnis-server` of the same `$OMNIS_HOME` reload.

**Architecture:** A small `configedit` addition writes a section delta to an explicit layer. `internal/mcpcli` holds the add/remove/list/get logic (no flag parsing). `internal/runreg` is the run-file registry + SIGHUP sender shared by the server and the CLI. `mcp_cmd.go` at the repo root parses flags, like `permissions_cmd.go`.

**Tech Stack:** Go (stdlib `flag`, `syscall`), existing `internal/configedit`, `internal/paths`, `internal/mcp`.

**Spec:** `docs/superpowers/specs/2026-12-02-omnis-mcp-cli-design.md`

## Global Constraints

- Scopes: `user` (default) = `$OMNIS_HOME` (`paths` layer `"user"`); `project` = `./.agents/` (`paths` layer `"local"`). Never write `/etc/omnis`.
- Writes are deltas against the layers below (`configedit.OverlayBytes`) and go through `configedit.AtomicWriteFile` (journaled for `/rollback`).
- Server name: `^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`.
- `--transport sse` is stored as `"type": "http"`. Default transport: `http` when a URL is given, `stdio` after `--`.
- Run files: `$OMNIS_HOME/run/omnis-server-<pid>.json` = `{"pid","addr","base_path","started"}`; removed on clean exit.
- Reload signal: `SIGHUP`, Unix only. Windows: no run file, no signal; CLI prints `no running server reloaded (not supported on this platform): run Reload in Settings`.
- CLI messages (exact): `reloaded N running server(s)`; `no running server: changes apply at next start`.
- Secrets redacted in `get`/`list` output as `***` (header values, env values, `oauth.client_secret`).
- English only for messages and docs.

## Review Focus

1. Re-adding a name after `remove` left a `servers_removed` tombstone in the same layer → the server is visible again (tombstone cleared). Test in Task 2.
2. `remove` of a server that exists only in the system layer → tombstone in the user layer, `List` no longer shows it. Test in Task 2.
3. A stale run file whose pid is dead → deleted, not signalled, not counted. Test in Task 3.
4. `--scope project` when `./.agents/` does not exist → directory created, file written there, nothing written to `$OMNIS_HOME`. Test in Task 2.
5. Flags given after the positionals (`omnis mcp add name url --auth oauth`) and a header without `:` (`-H foo`) → flags honoured; header rejected with an error naming it. Test in Task 4.

---

### Task 1: Write a section to an explicit layer

**Files:**
- Modify: `internal/configedit/configedit.go` (add after `WriteSection`)
- Test: `internal/configedit/write_layer_test.go`

**Interfaces:**
- Produces: `func WriteSectionToLayer(name string, data map[string]any, layer string) (writePath string, err error)` — `layer` is `"user"` or `"local"`; any other value is an error. Target file = `filepath.Join(paths.WriteDirForLayer(layer), filename)`; parent dir created; body = `OverlayBytes(filename, data, target)`; written with `AtomicWriteFile`.

- [ ] **Step 1: Write the failing tests** (temp `OMNIS_HOME`, `OMNIS_SYSTEM_CONFIG_DIR`, and `t.Chdir` to a temp cwd)

`TestWriteSectionToLayerUserDelta`: system `mcp_config.json` has server `a`; call with merged `{servers:{a:…, b:{type:"http",url:"https://x"}}}`, layer `"user"` → file `$OMNIS_HOME/mcp_config.json` contains `b` and not `a`.
`TestWriteSectionToLayerLocalCreatesDir`: layer `"local"` with no `.agents` → `./.agents/mcp_config.json` exists; `$OMNIS_HOME/mcp_config.json` does not.
`TestWriteSectionToLayerRejectsSystem`: layer `"system"` → error.

- [ ] **Step 2:** `go test ./internal/configedit -run WriteSectionToLayer` → FAIL (undefined).
- [ ] **Step 3:** Implement `WriteSectionToLayer`.
- [ ] **Step 4:** Same command → PASS; `go test ./internal/configedit` → PASS.
- [ ] **Step 5:** Commit `feat(configedit): write a section delta to an explicit layer`.

### Task 2: `internal/mcpcli` — add, remove, list, get

**Files:**
- Create: `internal/mcpcli/mcpcli.go`
- Test: `internal/mcpcli/mcpcli_test.go`

**Interfaces:**
- Consumes: `configedit.WriteSectionToLayer`, `configedit.LoadMergedSection`, `paths.ConfigLayers`, `paths.Layer`.
- Produces:
  ```go
  type AddOptions struct {
      Name, Scope, Transport string // Scope "user"|"project"; Transport "stdio"|"http"|"sse"|""
      URL     string
      Command string
      Args    []string
      Env, Headers map[string]string
      Auth, ClientID, ClientSecret string
      OAuthScopes []string
      ReadOnly bool
      Deferred *bool
      Force    bool
  }
  type Result struct{ Path, Layer string } // Layer: "user"|"local"
  type Entry  struct{ Name, Transport, Target, Layer string } // Target = URL or "cmd args…"; Layer = highest defining layer
  func Add(o AddOptions) (Result, error)
  func Remove(name, scope string) (Result, error) // scope "" | "user" | "project"
  func List() ([]Entry, error)                    // sorted by name
  func Get(name string) (server map[string]any, layer string, err error) // redacted
  ```
- Server JSON written by `Add` uses the `mcp.Server` keys: `type` (`"http"`/`"stdio"`), `url`, `command`, `args`, `env`, `headers`, `auth`, `oauth{client_id,client_secret,scopes}`, `read_only`, `deferred`. Omit empty fields.
- `Add` errors: invalid name; http without URL or URL not `http://`/`https://`; stdio without command; both URL and command; `--auth` other than `oauth`; OAuth flags without `--auth oauth`; name already defined in the target layer without `Force`.
- Writing: merged = `LoadMergedSection("mcp_config.json")`; set or delete `servers[name]`; write with `WriteSectionToLayer`. (The merged view has no tombstone keys, and the delta is computed against the layers *below* the target, so re-adding a name clears a tombstone the target layer held — Review Focus 1 checks it.)
- `Remove` scope `""`: highest of `local`/`user` whose file defines the server; if only system/Agent-Skills layers define it, `user` (tombstone produced by the delta). Unknown name ⇒ error `no MCP server named "<name>"`.

- [ ] **Step 1: Write the failing tests** (same env setup as Task 1):
  - `TestAddHTTPOAuth`: `Add{Name:"aiforge-test-oauth", Transport:"http", URL:"https://test.iaparc.atoutlinux.net/mcp", Auth:"oauth"}` → user file has `{"type":"http","url":…,"auth":"oauth"}`; `Result.Layer=="user"`.
  - `TestAddStdioEnv`: command `npx`, args `["-y","pkg"]`, env `{"K":"v"}` → `type:"stdio"`.
  - `TestAddSSEStoredAsHTTP`.
  - `TestAddRejects`: table of the errors above, each `err != nil`.
  - `TestAddExistingNeedsForce`.
  - `TestAddProjectScopeCreatesAgentsDir` (Review Focus 4).
  - `TestRemoveSystemOnlyWritesTombstone` (Review Focus 2): `List()` no longer contains it.
  - `TestReAddClearsTombstone` (Review Focus 1): remove system server `a`, then `Add` `a` → `List()` contains `a`.
  - `TestRemoveUnknown`.
  - `TestGetRedacts`: header `Authorization: Bearer x` and `oauth.client_secret` → `***`; layer returned.
- [ ] **Step 2:** `go test ./internal/mcpcli` → FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `go test ./internal/mcpcli` → PASS.
- [ ] **Step 5:** Commit `feat(mcpcli): add, remove, list and get MCP servers`.

### Task 3: `internal/runreg` — run files and reload signal

**Files:**
- Create: `internal/runreg/runreg.go`, `internal/runreg/signal_unix.go` (`//go:build unix`), `internal/runreg/signal_other.go` (`//go:build !unix`)
- Test: `internal/runreg/runreg_test.go` (`//go:build unix`)

**Interfaces:**
- Produces:
  ```go
  type Info struct { PID int `json:"pid"`; Addr string `json:"addr"`; BasePath string `json:"base_path"`; Started time.Time `json:"started"` }
  var ErrUnsupported = errors.New("reload signal not supported on this platform")
  func Register(home string, info Info) (unregister func(), err error) // writes home/run/omnis-server-<pid>.json; !unix: no-op, nil error
  func Live(home string) ([]Info, error)        // reads run/*.json, deletes files whose pid is dead or unparsable
  func SignalReload(home string) (int, error)  // SIGHUP to each Live pid; returns count signalled; !unix: 0, ErrUnsupported
  func alive(pid int) bool                      // unix: syscall.Kill(pid, 0) == nil || errors.Is(err, syscall.EPERM)
  ```
- [ ] **Step 1: Write the failing tests:**
  - `TestRegisterAndUnregister`: file exists after `Register` with own pid, gone after `unregister()`.
  - `TestLivePrunesDeadPID` (Review Focus 3): write a file for a pid of a started-then-waited `exec.Command("true")` → `Live` returns none and the file is gone.
  - `TestSignalReloadSignalsLive`: `signal.Notify(ch, syscall.SIGHUP)` in the test, `Register` own pid, `SignalReload` → returns 1 and `ch` receives within 2 s.
- [ ] **Step 2:** `go test ./internal/runreg` → FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `go test ./internal/runreg` and `GOOS=windows go build ./internal/runreg` → PASS.
- [ ] **Step 5:** Commit `feat(runreg): record running servers and signal them to reload`.

### Task 4: `omnis mcp` command

**Files:**
- Create: `mcp_cmd.go`, `mcp_cmd_test.go`
- Modify: `main.go` (`run` switch: `case "mcp": return runMCP(args[1:])`; `printUsage` lists `omnis mcp add|remove|list|get`)

**Interfaces:**
- Consumes: `mcpcli.*` (Task 2), `runreg.SignalReload` (Task 3), `paths.Home()`.
- Produces: `func runMCP(args []string) error`, `func parseAddArgs(args []string) (mcpcli.AddOptions, error)`.
- `parseAddArgs`: everything after a literal `--` is `Command`+`Args`. Before it, flags and positionals may interleave: loop `fs.Parse`, take `fs.Arg(0)` as the next positional, continue on the rest. Positionals: `<name> [url]`. Repeatable `-e/--env KEY=val` and `-H/--header "Name: value"` via `flag.Value` (split header on the first `:`, trim; no `:` or empty name ⇒ error `invalid header "<h>"`; env without `=` ⇒ error). Flags: `--scope`, `--transport`, `--auth`, `--client-id`, `--client-secret`, `--oauth-scope` (repeatable), `--read-only`, `--deferred` (`true|false`, parsed to `*bool`), `--force`.
- After a successful `add`/`remove`: print `wrote <path> (<layer> layer)`, then `runreg.SignalReload(paths.Home())` → print the exact messages from Global Constraints (`ErrUnsupported` → the Windows message). `list` prints a tab-aligned table `NAME  TRANSPORT  TARGET  LAYER` (`text/tabwriter`); `get` prints indented JSON then `layer: <layer>`. Unknown subcommand / no args ⇒ usage error.
- [ ] **Step 1: Write the failing tests** (`parseAddArgs` only — no filesystem):
  - Claude example: `["--transport","http","aiforge-test-oauth","https://test.iaparc.atoutlinux.net/mcp"]` → Name, URL, Transport set.
  - Flags after positionals (Review Focus 5): `["n","https://x","--auth","oauth","-H","A: b"]` → Auth `oauth`, Headers `{"A":"b"}`.
  - Stdio: `["-e","K=v","n","--","npx","-y","pkg"]` → Command `npx`, Args `["-y","pkg"]`, Env.
  - `["-H","foo","n","https://x"]` → error containing `invalid header "foo"` (Review Focus 5).
  - `["--deferred","false","n","https://x"]` → `*Deferred == false`.
- [ ] **Step 2:** `go test -run ParseAddArgs .` → FAIL.
- [ ] **Step 3:** Implement `mcp_cmd.go` and the `main.go` wiring.
- [ ] **Step 4:** `go test -run ParseAddArgs .` → PASS; `go build ./...`.
- [ ] **Step 5:** Smoke with a temp home: `OMNIS_HOME=$(mktemp -d) go run . mcp add --transport http t1 https://example.com/mcp` → `wrote …/mcp_config.json (user layer)` and `no running server: changes apply at next start`; `go run . mcp list` shows `t1`; `go run . mcp remove t1`.
- [ ] **Step 6:** Commit `feat(cli): omnis mcp add/remove/list/get`.

### Task 5: Server registers itself and reloads on SIGHUP, docs

**Files:**
- Modify: `server/main.go` (after the listen address is final, before serving)
- Create: `server/reload_signal_unix.go` (`//go:build unix`), `server/reload_signal_other.go` (`//go:build !unix`)
- Test: `server/reload_signal_test.go` (`//go:build unix`)
- Docs: `web/docs/12-mcp.md` (section "From the terminal"), `internal/features/FEATURES.md` (bullet under `## 2.3 (in development)`), `CLAUDE.md` (Commands block + a short "`omnis mcp` CLI" note under MCP: run files, SIGHUP, scopes)

**Interfaces:**
- Consumes: `runreg.Register`, `paths.Home()`.
- Produces: `func watchReloadSignal(ctx context.Context, reload func(context.Context) error)` — unix: `signal.Notify` on `SIGHUP`, calls `reload(ctx)` per signal, logs `server: SIGHUP reload complete (generation=N)` or `server: SIGHUP reload failed: <err>` (never exits); stops on `ctx.Done()`. `!unix`: no-op.
- In `server/main.go`: `unregister, err := runreg.Register(paths.Home(), runreg.Info{PID: os.Getpid(), Addr: <bound addr>, BasePath: <base path>, Started: time.Now()})` (log on error, continue); `defer unregister()`; `go watchReloadSignal(rootCtx, func(ctx) error { _, err := manager.Reload(ctx, agentOpts); return err })` — same call as `POST /api/config/reload`; skip when `manager == nil`.
- [ ] **Step 1: Write the failing test** `TestWatchReloadSignalCallsReload`: start `watchReloadSignal` with a counter func, `syscall.Kill(os.Getpid(), syscall.SIGHUP)`, counter reaches 1 within 2 s; a reload func returning an error keeps the watcher alive for a second signal.
- [ ] **Step 2:** `go test ./server -run WatchReloadSignal` → FAIL.
- [ ] **Step 3:** Implement and wire.
- [ ] **Step 4:** `go test ./server -run WatchReloadSignal` → PASS; `GOOS=windows go build ./...`; `make test`.
- [ ] **Step 5:** Live check: build `omnis-server` into the scratchpad, start it with a temp `OMNIS_HOME` and `OMNIS_SERVER_ADDR=:8099`; `OMNIS_HOME=<same> go run . mcp add t1 https://example.com/mcp` → `reloaded 1 running server(s)`, server log shows the SIGHUP reload; `GET /api/config/parsed/mcp` lists `t1`; stop the server → run file gone.
- [ ] **Step 6:** Write the docs, commit `feat(server): reload on SIGHUP and record run files; docs for omnis mcp`.
