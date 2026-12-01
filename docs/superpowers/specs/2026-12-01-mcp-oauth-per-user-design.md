# Per-user OAuth for MCP servers — design

Date: 2026-12-01. Step 3 of the MCP 2027 roadmap (after deferred tools and the
omnis-owned MCP client layer, both merged).

## Intent

omnis must be able to use remote MCP servers protected by OAuth 2.1 (the MCP
authorization spec): public services (GitHub, Linear, Notion, …) and the
IA Parc MCP service, which also accepts a standard OAuth login. Each **user**
signs in with **their own** account, and that must hold in a shared (cookie
identity) deployment where many users share one omnis process.

Today the only way to authenticate a remote MCP server is a fixed header
(`"headers": {"Authorization": "Bearer ${input:token}"}`), and the pool keeps
**one connection per server for the whole process**: in cookie mode the first
user to connect supplies the credential every other user then runs with
(documented limitation in CLAUDE.md, "The MCP `${input:id}` answer cache is per
owner in cookie mode"). OAuth per user removes both problems for servers that
support it.

## Goals

- An HTTP MCP server declared `"auth": "oauth"` in `mcp_config.json` is
  authorised per user through the OAuth authorization-code flow (PKCE,
  discovery of protected-resource and authorization-server metadata, client
  registration, token refresh) — all of which the go-sdk v1.9 `auth` package
  already implements (`auth.AuthorizationCodeHandler`,
  `StreamableClientTransport.OAuthHandler`).
- One MCP connection per **(owner, server)** for such servers; tokens of one
  user are never used for another user's call.
- Sign-in happens **when an agent first needs the server**: a "Connect to
  <server>" card appears in the chat, the turn waits, and resumes by itself once
  the user has signed in. Users can also sign in ahead of time (Connectors card
  of the environment panel, Settings → MCP) and sign out.
- Tokens persist per user across restarts and refresh automatically.
- Works on every surface: web (server callback route), CLI/TUI (loopback
  callback on 127.0.0.1).

## Non-goals

- Enterprise-managed authorization / token exchange (SEP-990, go-sdk
  `auth/extauth`): needs an OIDC ID token from an enterprise IdP; to be added
  later when IA Parc exposes one (approach B).
- OAuth for stdio servers (they authenticate through their own env).
- omnis acting as an OAuth **server** (its inbound A2A/API auth is unchanged).
- Per-user OAuth for non-MCP things (A2A peers, model providers).

## Anti-goals (would be a failure even if it works)

- A user's token reaching another user's request, transcript, log, event or the
  model's context.
- A turn that hangs forever with nothing visible, or an unattended run that
  waits on a login nobody will do.
- Every listed agent tool forcing a login up front: a server nobody uses in a
  turn must never ask anyone to sign in.
- Breaking existing header-authenticated servers (byte-identical when no server
  declares `auth: oauth`).

## Constraints

- go-sdk v1.9.0, ADK v2.8.0 (current develop). No new third-party dependency
  beyond what go-sdk already pulls (`golang.org/x/oauth2`).
- Ownership comes from the existing resolvers: `mcp.SetOwnerResolver` (session →
  owner) in cookie mode; owner `""` otherwise (single user, CLI, TUI, identity
  header mode — one user per process).
- Per-user state lives under `userRoot(owner)` in cookie mode
  (`$OMNIS_HOME/users/<LoginSegment>/`), else `$OMNIS_HOME`.
- Secrets never go in URLs except the standard OAuth `code`/`state` on the
  callback; never logged; never in SSE payloads.

## Approaches considered

- **A. Authorization-code flow, one connection per (owner, server), callback
  route in omnis. — chosen.** One mechanism covers public services and IA Parc
  (which accepts the same login). It is what Claude Code, Claude Desktop and
  VS Code do.
- **B. A + enterprise token exchange for IA Parc now.** No login for IA Parc
  users, but two mechanisms and an OIDC IdP on the IA Parc side that is not
  confirmed. Deferred.
- **C. Store user-pasted tokens per user, no OAuth.** Small, but no refresh,
  no discovery; tokens expire and must be pasted again. Rejected.

## Design

### Configuration

`mcp_config.json`, per server (HTTP transports only):

```json
"github": {
  "url": "https://api.githubcopilot.com/mcp/",
  "auth": "oauth",
  "oauth": {
    "client_id": "…",            // optional: pre-registered client
    "client_secret": "GITHUB_OAUTH_SECRET", // optional, env-var name like other secrets
    "scopes": ["repo", "read:org"]           // optional: narrows discovered scopes
  }
}
```

- `auth` absent or `"none"` ⇒ today's behaviour, unchanged.
- Client registration order is go-sdk's: Client ID Metadata Document (not used
  in v1), pre-registered client (`oauth.client_id`), then Dynamic Client
  Registration. GitHub needs a pre-registered OAuth app (no DCR); many others
  (and IA Parc) support DCR, so `oauth` may be omitted entirely.
- `client_secret` resolves like other config secrets (env-var name first,
  `resolveAPIKeyReference`; unresolved name ⇒ treated as absent).
- `auth` and `oauth` must round-trip through the Settings MCP editor (the save
  whitelist dropped `deferred`/`read_only`/`requires` before — add both keys and
  a test).
- `${input:}` headers on an oauth server are allowed (extra headers) but the
  `Authorization` header is owned by the OAuth handler.

### Server-side public URL (redirect URI)

The redirect URI is `<public base>/api/mcp/oauth/callback`. go-sdk fixes it
when the handler is built (it is part of the DCR registration and of the
provider URL built before the fetcher runs), so it must be known **before** any
browser opens anything. `<public base>` is, in order:

1. `server.yaml` `public_url` (new, env `OMNIS_PUBLIC_URL`);
2. else the origin of the **most recent authenticated browser request of that
   owner** (scheme from `X-Forwarded-Proto`/TLS, host from `Host`, plus
   `base_path`), recorded by a small middleware on the API group — the user is
   necessarily using a browser to see the card, so this is known for every
   interactive turn, injected ones included;
3. else the sign-in fails with "set public_url in server.yaml".

*(Builder-check ruling, my call.)* A handler is built per (owner, server,
redirect URI); when the public base changes, a new one is built and, with DCR,
registers again. A pre-registered client must list the callback URL in its app
settings (documented in `web/docs/12-mcp.md`).

CLI/TUI: a loopback listener on `127.0.0.1:<random port>` started for the
duration of one sign-in; redirect URI `http://127.0.0.1:<port>/callback`
(RFC 8252); the URL is printed and opened in the browser when possible.

### Client registration (CIMD, then DCR)

go-sdk tries, in order: a Client ID Metadata Document (CIMD), a pre-registered
client, then Dynamic Client Registration (DCR). omnis uses:

- **CIMD when `public_url` is an `https` URL**: omnis serves its client metadata
  document at `<public_url>/oauth/client-metadata.json` (route outside auth:
  `client_id` = that URL, `client_name` "Omnis", `redirect_uris` =
  [`<public_url>/api/mcp/oauth/callback`], `token_endpoint_auth_method` "none",
  grant types `authorization_code`, `refresh_token`) and passes that URL as
  `ClientIDMetadataDocumentConfig`. Nothing is registered or stored: simplest
  for one deployment per instance.
- **DCR otherwise** (no `public_url`, an `http` one, or CLI/TUI loopback), as
  public clients (`token_endpoint_auth_method: none`, no secret), with the shared
  client store described under Tokens.
- `oauth.client_id` in `mcp_config.json` stays possible for providers that need
  a pre-registered client (GitHub), but is not needed for IA Parc.

### IA Parc MCP service (target, confirmed 2026-12-01)

- Metadata at `/.well-known/oauth-protected-resource/mcp` and
  `/.well-known/oauth-authorization-server` (go-sdk's discovery covers both).
- PKCE required, S256 only (go-sdk refuses an AS without S256 anyway).
- DCR at `/oauth/register`; CIMD accepted; no pre-registration possible.
- Public clients only: never send a `client_secret`.
- Redirect URIs: `https` on a DNS name, or `http` on `127.0.0.1`, `[::1]` or
  `localhost` with any port; private schemes refused. So the web callback needs
  an `https` public base (true in the test-system deployment behind its
  ingress), and the CLI/TUI loopback works as designed.
- The `resource` parameter must be exactly `https://<fqdn>/mcp`: the server's
  configured `url` must be written that way (no trailing slash), and the test
  must assert the `resource` value sent in the authorization and token
  requests.

### Connections per owner

`serverToolset` (internal/mcp/toolset.go) keeps, for an oauth server, a map
`owner → *ownerConn` instead of one session. Each `ownerConn` owns a
`StreamableClientTransport` whose `OAuthHandler` is that owner's
`auth.AuthorizationCodeHandler`, plus its session and its own tool-list cache.
The owner is resolved from the tool / readonly context (root session through
`events.RootSessionFromContext`, then the owner resolver — the same resolution
the media store and input cache use). Non-oauth servers keep the single shared
session, byte-identical.

`CachedToolset`'s listing cache becomes per owner for oauth servers (TTL,
`list_changed` invalidation and failure backoff apply per owner).
`Pool.Status()` reports an oauth server as `needs_auth` / `connected` for the
**asking** owner (the Connectors card passes its session).

Idle owner connections are closed after 30 min without a call (bounded map);
tokens stay on disk.

### Tokens

Per owner, one file `mcp-oauth.json` under the owner's root, mode 0600, written
atomically: per server (keyed by server name **and** resource URL, so editing
the URL forgets the old token) the `oauth2.Token` (access, refresh, expiry) and
the granted scopes.

Dynamically registered **clients are shared by the whole process**, one per
(authorization server issuer, redirect URI), in `$OMNIS_HOME/mcp-oauth-clients.json`
(0600): a client registration identifies omnis, not a user, so registering one
per user would only multiply registrations at the provider. go-sdk keeps its
registrations in a private map, so a saved client is handed back to a new
handler as `PreregisteredClient`; if the provider then rejects it
(`invalid_client`), the entry is dropped and the next handler registers again.
*(Builder-check ruling, my call.)* The handler's `TokenSource` is wrapped so a
refreshed token is written back. No extra encryption: in a shared deployment
every user runs as the same Unix account, so a key in the process would not
protect the file from that account (same trust as `preferences.json`); this is
stated in the docs.

Sign-out (`DELETE`, below) removes the server's entry and closes the owner's
connection. A refresh that fails with `invalid_grant` drops the entry so the next
use asks to sign in again.

### Sign-in when an agent needs the server

Before an owner is connected the toolset cannot list the server's tools (the
server answers 401). Rather than blocking every model call on a login, an oauth
server with no usable token for the calling owner exposes **one placeholder
tool** `connect_<server>` ("Sign in to <server> to use its tools: <server
description>"). Calling it (or any real tool whose call hits 401 / an expired
refresh) runs the sign-in:

1. omnis builds the authorization URL through the handler's
   `AuthorizationCodeFetcher`. On the server, the fetcher registers a pending
   sign-in `{state → owner, server, session, PKCE verifier, deadline}` and raises
   an ask-user question of a new kind `oauth` carrying the server name, its
   description and the **start URL** `/api/mcp/oauth/start?id=<pending id>`
   (never the provider URL with state directly, so the card can be reopened and
   the URL is short-lived).
2. The web UI renders it as a "Connect to <server>" card (ask-user wizard step
   with a primary button opening the start URL in a new tab and a Cancel). The
   start route is outside the bearer-token group (a new browser tab cannot send
   the bearer header): the pending id — 256-bit random, single use, 10-minute
   expiry, shown only in the owner's card — is its credential; in cookie mode
   the cookie identity must also equal the pending owner. *(Builder-check
   ruling, my call.)* It then 302-redirects to the provider's authorization URL.
3. The provider redirects to `/api/mcp/oauth/callback?code&state&iss`. The
   callback route is **outside** the bearer-token group (the browser follows a
   redirect, no header); it is authenticated by the unguessable, single-use,
   10-minute `state` bound to the pending entry (and, in cookie mode, also checks
   the cookie identity equals the pending owner). It hands `{code, state, iss}`
   to the waiting fetcher and shows a small "Connected — you can close this tab"
   page.
4. The handler exchanges the code (PKCE, RFC 9207 `iss` check — go-sdk), the
   token is stored, the ask-user question resolves, the placeholder tool returns
   "Connected to <server>; its tools are available from your next step", and the
   tool list cache for that owner is invalidated so the real tools appear on the
   next model call. A real tool call that triggered the sign-in is retried once
   by the transport (go-sdk behaviour).

**A card is raised only from a tool call** (the placeholder or a real tool).
A 401/403 that go-sdk meets while listing tools or initialising the session
under a model request (a revoked token, a failed refresh) never raises a card:
the fetcher refuses outside a tool call, the token entry is dropped and the
server falls back to the placeholder tool for that owner. *(Builder-check
ruling, my call.)*

The wait has **no timeout**, like other ask-user questions (it ends with Stop /
session end / shutdown). Cancel ⇒ the tool returns "The user declined to sign in
to <server>". `OMNIS_NON_INTERACTIVE` ⇒ no card, the tool returns at once "Sign
in to <server> first (omnis cannot ask anyone in this run)". The question is
**not durable** (a restart loses the pending PKCE state; the user retries).

Only one sign-in per (owner, server) at a time: concurrent calls wait on the
first.

Deferral (`mcpDeferral`) sizes an oauth server from the first listing it has for
any owner; with none yet it counts the placeholder only.

### Sign-in ahead of time and sign-out

- Environment panel → Connectors card: an oauth server shows "Connect" /
  "Connected (as …)" / "Sign out" for the focused session's owner.
- Settings → MCP → a server with `auth: oauth`: the same buttons for the
  current user.
- Routes (bearer/cookie group, owner-scoped): `POST /api/mcp/oauth/:server/start`
  (returns the start URL, same pending mechanism without a waiting tool call),
  `DELETE /api/mcp/oauth/:server` (sign out), `GET /api/mcp/oauth` (servers and
  their state for the caller). Event `mcp_auth_changed` (owner-scoped) refreshes
  open cards.

### CLI / TUI

Same handler, loopback fetcher: print "Sign in to <server>: <url>", try
`xdg-open`/`open`, wait for the loopback callback (no timeout, Ctrl-C cancels).
Tokens under `$OMNIS_HOME` (owner `""`).

### Errors and edge cases the builder must handle

- Server without protected-resource metadata or without any registration method
  ⇒ the placeholder tool returns a clear error naming what is missing (e.g.
  "github requires a pre-registered OAuth client: set oauth.client_id").
- 403 insufficient_scope ⇒ go-sdk's step-up re-authorization ⇒ a new card.
- Callback with an unknown/expired/used state ⇒ error page, nothing changes.
- Two browsers of the same user ⇒ the card shows in both (ask-user replay);
  either completes it.
- A2A inbound turns have no owner in cookie mode (A2A is refused in cookie mode);
  in single-user mode they use owner `""` and may show the card to the user.

## What is left to the builder

- Exact struct names, file split inside `internal/mcp` (suggested `oauth.go`,
  `oauth_store.go`, `server/mcp_oauth.go`).
- The callback page's look (plain, themed, i18n en/fr/es/de).
- Whether the placeholder tool is a real `tool.Tool` in the toolset or injected
  by `CachedToolset` (either is fine as long as deferral and permission rules see
  a stable name; it is read-only-safe and goes in the shipped allow-list).

## Testing

- Unit: token store (per-owner isolation, atomic write, URL change forgets),
  per-owner connections (two owners never share a session or a token), state
  single use / expiry, callback owner check, placeholder → real tools after
  sign-in, non-interactive refusal, no-oauth config byte-identical.
- Integration: a local OAuth test server (go-sdk ships test helpers in its
  `auth`/`oauthex` tests to model on) + an MCP server protected by
  `auth.RequireBearerToken`, driving the full flow through the real routes.
- Live: one DCR server and one pre-registered (GitHub) in the web UI, plus the
  IA Parc MCP service in the test-system deployment (two users, cookie mode).
