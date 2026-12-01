# MCP Apps — design

Date: 2026-12-02. Step 6 of the MCP 2027 roadmap (after deferred tools, the
client layer, per-user OAuth, Events and Skills over MCP, all merged).

## Intent

omnis's web UI becomes an MCP Apps host (extension `io.modelcontextprotocol/ui`,
SEP-1865, spec "Stable (2026-01-26)",
`ext-apps/specification/2026-01-26/apps.mdx`): when an MCP tool declares a UI,
the chat shows the server's HTML page in place, and the page can talk to the
host over the protocol's JSON-RPC messages.

Why (the user): **parity with the spec**. No particular server is targeted;
correctness is checked against self-written test apps on a local test server.

## Goals

- The full host side of the 2026-01-26 spec in the web UI: capability
  negotiation, tool `_meta.ui`, `ui://` resources, the View ↔ Host lifecycle
  and messages, app-only tools, CSP from declared domains, display modes,
  theming through `hostContext`.
- **Two isolation modes, one protocol** (decided by the user, option C):
  - **Proxy mode — strict parity.** When `apps_origin` is set in
    `server.yaml` (or `OMNIS_APPS_ORIGIN`), the View runs inside a sandbox
    proxy page served from that second origin, exactly as the spec requires
    of web hosts.
  - **Sealed mode — works everywhere.** Without `apps_origin`, the View runs
    in an iframe sandboxed without `allow-same-origin` (opaque origin),
    loaded with `srcdoc`, its CSP injected as a `<meta>` tag. This breaks
    the spec's "web hosts MUST use a sandbox proxy" rule (documented), is at
    least as tight (the View has no origin at all), and needs no deployment
    change. Apps lose browser storage and cookies in this mode.
  - Settings → MCP shows which mode is active.
- A View's actions stay inside omnis's rules: its tool calls go through the
  permission rules, its chat messages are marked as coming from the app,
  never taken for the user's words.
- Apps survive a page reload (re-rendered from the persisted turn).

## Non-goals

- CLI and TUI rendering (they do not advertise the extension; servers send
  their text fallback, which omnis shows as today).
- Per-app origins (`_meta.ui.domain`): ignored in v1; in proxy mode every
  app shares the one apps origin (documented limit: apps of different
  servers share browser storage there).
- `pip` display mode (only `inline` and `fullscreen` are offered).
- Device permissions (`camera`, `microphone`, `geolocation`) — never
  granted in v1; `clipboardWrite` only.
- Prefetching UI resources before the tool runs.
- Everything the spec lists as future or experimental (`externalUrl`,
  several UI resources per result, state persistence, view-to-view).
- Downloading the ext-apps example apps or SDK: tests use self-written
  apps (standing rule: no untrusted packages).

## Anti-goals

- A View reading omnis's token, cookies, storage or DOM.
- A View calling a tool of another server, a tool not marked `app`, or any
  tool past a `deny` rule.
- A View's message or context update counted as the user's own words (memory
  provenance, auto-mode judge).
- A View reaching a domain it did not declare.
- An app breaking the chat: a View that never initialises, floods messages
  or grows without bound must stay contained.

## Approaches considered

1. **Sealed frame only** (opaque-origin iframe in omnis's page): works on
   every deployment, breaks the web-host proxy MUST.
2. **Second origin only** (spec's proxy): strict parity, every deployment
   must publish a second address; blocks per-user containers and IA Parc.
3. **Both, chosen**: proxy mode when `apps_origin` is set, sealed mode
   otherwise; one bridge, one server path.

## Design

### Negotiation and tool metadata (`internal/mcp`)

- Process flag `mcp.EnableApps(bool)`, set only by the web server (like
  `EnableShellWriteTracking`). When on, every MCP client omnis creates
  (pool, OAuth owner connections, toolset fallback) advertises
  `capabilities.extensions["io.modelcontextprotocol/ui"] = {"mimeTypes":
  ["text/html;profile=mcp-app"]}` (go-sdk `ClientCapabilities.AddExtension`).
  Off (CLI/TUI, tests) ⇒ byte-identical.
- `mcpTool` keeps `_meta.ui.resourceUri` (must start with `ui://`, else
  ignored with a log line) and `_meta.ui.visibility` (default
  `["model","app"]`). The deprecated flat key `_meta["ui/resourceUri"]` is
  not read.
- **App-only tools** (`visibility` without `"model"`) are never declared to
  the model nor counted in the deferred-tool budget; they are kept in a
  per-server registry the bridge can call.
- A per-server `"apps": false` key in `mcp_config.json` (absent = on)
  disables UI for that server: its tools behave as without the extension,
  app-only tools are not callable. (Settings → MCP select, like `skills`.)
- Tool result: unchanged for the model (`content`); when the tool has a UI
  and the server has apps on, the result map gains a `ui` key —
  `{server, resource_uri, tool, call_id}` — stripped from what the model
  receives (like `media`). The tool's arguments and full `CallToolResult`
  (`content`, `structuredContent`, `_meta`) are stored under the session's
  media directory as `<call id>.app.json` (cap 1 MiB; larger ⇒ the app gets
  the text content only, logged) so the View gets them again after a reload,
  independently of the 8 KiB cap on persisted tool records. *(My call.)*
- **Which calls get a card** *(my call)*: root and sub-agent MCP calls of
  interactive turns (both stream tool frames; a sub-agent's card nests under
  its delegation like its other tool rows). Injected turns (scheduled,
  mailbox, spawned, A2A, events) show the text fallback only: nobody watches
  them live and they keep no tool record. The capability is still advertised
  on those paths (it is per connection, not per call); the server's text
  fallback is what the model and the transcript get.

### Server routes (`server/mcp_apps.go`, owner-scoped)

- `GET /api/sessions/:id/apps/resource?server=&uri=&call=` → `{html, csp,
  permissions, prefers_border}`: `resources/read` with the session owner's
  credential; `uri` must start with `ui://` and be the one the call
  recorded; `mimeType` must be exactly `text/html;profile=mcp-app` (else
  422); HTML ≤ 2 MiB; `_meta.ui.csp` domains validated (`https://` or
  `http://localhost|127.0.0.1` origins, optional `*.` leading wildcard;
  anything else dropped and logged). Cached per (server, uri) for 5 minutes.
- `GET /api/sessions/:id/apps/result?call=` → the stored `CallToolResult`.
- `POST /api/sessions/:id/apps/rpc` `{call, method, params}` for the View's
  server-bound requests:
  - `tools/call`: only a tool of the **same server** as the View's call,
    whose visibility includes `"app"`; otherwise -32601-style error.
    *(My call: the same rules as an agent's call, nothing looser.)* A new
    non-agent entry point runs, in order, the `PreToolUse` hooks (input
    with `agent_name` "app:<server>", no `agent_type`, `attempt` counters
    keyed on the session as usual; a hook `allow` clears only a default ask,
    as for agents), then the permission rules for tool
    `mcp__<server>__<tool>` with the session's mode (deny ⇒ refused;
    ask/default-ask ⇒ the user's permission card; `bypassPermissions` ⇒
    allowed; the auto-mode judge is not used — there is no agent turn — so
    `auto` asks; `destructiveHint` always asks), then the call, then
    `PostToolUse` hooks. The card goes through the session's ask-user
    registry, so it shows whether or not a turn is running (it reaches the
    browser over `/api/events`). Grants made on a View's card ("allow once",
    "allow all this session") are kept under a separate key (`app:<server>`)
    in the session approval cache: they never widen what an agent may do,
    and an agent's session grants do not cover a View. Persisted rules
    ("in this project", "always") are the user's rules and apply to both.
    Run with the session owner's credential. Result returned to the View;
    not shown as a chat tool block.
  - `resources/read`: same server only, ≤ 2 MiB.
  - Anything else: method not found.
  - Rate limit: 10 requests/second per (session, call id) — shared by all
    browsers showing that View —, 64 KiB request body.
  - Every call is logged (server, method, tool, outcome) on the event bus
    (`EventAppRPC`) and in the audit log — the spec's "auditable
    communication".
- View `ui/message`: every message asks the user's consent in the app's card ("This app wants
  to send a message for you: …  Allow / Allow for this app / Deny";
  "for this app" = this server in this session, kept in the browser's
  memory, lost on reload — *my call*). Allowed ⇒ the **hosting browser
  sends it through its normal send path** (`POST …/messages`, streamed,
  routed, turn budget applies — exactly like a typed turn) with text
  starting `[App <server>/<tool>] ` (added to `injectedPrefixes`, so the
  memory provenance check and the auto-mode judge treat it as not the
  user's words); if a turn is running it goes through the steer route. No
  separate message route; text ≤ 8 KiB. *(My call.)*
- `POST /api/sessions/:id/apps/context` `{call, content?, structured?}`
  (View `ui/update-model-context`): last one wins per (session, call); on
  the session's next model call a late part "Context from the <server>
  app:" with the content fenced as data (≤ 8 KiB) is added to the newest
  user message, like `turn_reminder`. Key: (session, call id) — several
  browsers showing one View share it. *(My call.)* It is **not** cleared when
  a View leaves the screen (switching chat, reload, teardown): only replaced
  by the next update, and cleared when the session rewinds past the call's
  turn or is deleted.
- Proxy mode only: `GET /mcp-app-proxy.html` (served only when the
  request's Host matches `apps_origin`; outside the token chain; static, no
  session data) — the sandbox proxy page. **On the apps Host every other
  route answers 404** (a middleware in front of everything, including
  `/api/*` and `/assets`), so a View sharing the proxy's origin can never
  reach omnis's API. *(My call.)* The proxy page's own response carries a
  strict CSP (`default-src 'none'; script-src 'self'; frame-src 'self'
  blob:`) and `frame-ancestors <omnis origin>`, so only omnis can embed it.

### Web host (`web/mcp-apps.js`)

- A tool result carrying `ui` renders an **app card** in the tool's place:
  header (server, tool, mode badge "sandboxed" / "isolated origin",
  fullscreen button, close), the frame, and the tool's text content folded
  below as fallback. During the call it shows a placeholder; `tool-input`
  is sent when the args are known, `tool-result` when the result is.
- **Sealed mode**: `<iframe sandbox="allow-scripts allow-forms"
  srcdoc=…>` with a `<meta http-equiv="Content-Security-Policy">` inserted
  first in `<head>`. **Proxy mode**: `<iframe sandbox="allow-scripts
  allow-same-origin allow-forms" src="<apps_origin>/mcp-app-proxy.html">`;
  host and proxy exchange `ui/notifications/sandbox-proxy-ready` /
  `sandbox-resource-ready` (`html`, `csp`, `permissions`); the proxy builds
  the inner iframe and forwards every other message both ways, checking
  origins.
- CSP: the spec's default when `csp` is absent; otherwise `default-src
  'none'; script-src 'unsafe-inline' <resourceDomains>; style-src
  'unsafe-inline' <resourceDomains>; img-src data: <resourceDomains>;
  font-src <resourceDomains>; media-src data: <resourceDomains>;
  connect-src <connectDomains or 'none'>; frame-src <frameDomains or
  'none'>; object-src 'none'; base-uri <baseUriDomains or 'none'>`
  — never `'self'` in `connect-src`, in either mode. The card's header tooltip lists declared
  domains (the spec's "warn the user").
- Bridge: JSON-RPC 2.0 over `postMessage`; messages accepted only from the
  card's own frame window; malformed messages rejected and logged to the
  console. Host implements: `ui/initialize` (result: `protocolVersion
  "2026-01-26"`, `hostCapabilities` {`openLinks`, `serverTools`,
  `serverResources`, `logging`, `sandbox`}, `hostInfo` {omnis, version},
  `hostContext` {`toolInfo`, `theme`, `styles.variables` mapped from
  omnis's tokens, `displayMode`, `availableDisplayModes` ["inline",
  "fullscreen"], `containerDimensions` {maxHeight 640 inline}, `locale`,
  `timeZone`, `platform` "web"}); waits for `ui/notifications/initialized`
  before sending anything; `tool-input` / `tool-result` /
  `tool-cancelled` (Stop, a failed call); `host-context-changed` on theme
  or display-mode change; `size-changed` honoured within the max height;
  `ui/open-link` (http/https only, new tab, `noopener,noreferrer`);
  `ui/request-display-mode` (inline ↔ fullscreen overlay over the chat
  pane, only modes the View declared); `ui/message`, `ui/update-model-context`,
  `tools/call`, `resources/read` → the routes above; `notifications/message`
  → console; `ping`; `ui/resource-teardown` before the card is removed
  (tab closed, session switched away, rewind), waiting ≤ 1 s.
- A View that has not sent `ui/initialize` within 10 s shows "This app did
  not start" with the text fallback.
- Reload: the persisted tool record carries `ui`; the card re-renders,
  re-sends `tool-input` (persisted args) and `tool-result` (stored result).
- Mobile (< 820px): inline cards full width; fullscreen covers the pane.

### Configuration and surfaces

- `server.yaml` `apps_origin` / `OMNIS_APPS_ORIGIN` (full origin, e.g.
  `https://apps.example.com` or `http://127.0.0.1:8091`). The same HTTP
  server answers it; an optional `apps_addr` adds a second listener for a
  port-only setup. **Cookie mode requires a different site** (cookies are
  scoped by host, not port, and a sibling subdomain may share the platform
  cookie): an `apps_origin` with the same host, or the same registrable
  domain, as omnis is a **startup error** in cookie mode. In token mode a
  different port on the same host is enough (the token lives in the
  origin's local storage, which the port separates). *(My call.)*
- `GET /api/mcp/apps` → `{mode: "proxy"|"sealed", apps_origin}` for
  Settings → MCP, which also shows the per-server Apps select.
- `mcp_config.json` `apps: false` round-trips through the Settings save.

## What is left to the builder

- File split, struct names, i18n keys, the exact card layout.
- The exact `styles.variables` subset mapped from omnis's theme tokens.
- How `EventAppRPC` is shaped in the audit log.

## Testing

- Go: capability advertised only when enabled; `_meta.ui` parsing
  (resourceUri, visibility, deprecated key ignored); app-only tool not
  declared; `ui` key stripped from the model's result; resource route
  (mime check, `ui://` check, size, CSP domain validation, owner token);
  rpc route (other server refused, non-app tool refused, deny rule, card on
  ask, bypass, rate limit, audit event); message route (consent, prefix,
  steering when busy); context route (last wins, injected as fenced late
  part, cleared on teardown).
- Web: node tests for CSP building, message validation, the lifecycle state
  machine (nothing sent before `initialized`, input before result).
- Live: a local fake MCP server with three self-written apps (a form calling
  an app-only tool, a page sending `ui/message` and `ui/update-model-context`,
  a page declaring a connect domain and probing an undeclared one), checked
  in both modes (proxy on a second local port).
