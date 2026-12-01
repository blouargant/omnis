# Per-user OAuth for MCP servers Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** An HTTP MCP server declared `"auth": "oauth"` is authorised per user with the OAuth authorization-code flow, one connection per (owner, server), signing in from the chat when an agent first needs it.

**Architecture:** go-sdk v1.9's `auth.AuthorizationCodeHandler` does discovery, PKCE, CIMD/DCR and refresh; omnis adds config, a per-owner token store and shared client store, a pending sign-in registry whose `AuthorizationCodeFetcher` raises an `oauth` ask-user card (server) or a loopback listener (CLI/TUI), per-owner sessions inside `serverToolset` with a `connect_<server>` placeholder tool, and routes for start/callback/client metadata/status/sign-out.

**Tech Stack:** Go 1.26.10, ADK v2.8.0, go-sdk v1.9.0 (`auth`, `oauthex`, `mcp`), `golang.org/x/oauth2`, gin, vanilla JS web UI.

**Spec:** `docs/superpowers/specs/2026-12-01-mcp-oauth-per-user-design.md`

## Global Constraints

- `auth` absent or `"none"` ⇒ behaviour byte-identical to today (one shared session per server, header auth).
- Owner = `mcp.SetOwnerResolver(sessionID)` of the root session (`events.RootSessionFromContext`, else the context's session id); `""` when no resolver is installed.
- Per-owner root = the server's `userRoot(owner)` in cookie mode, else `paths.ConfigWriteDir()` (`$OMNIS_HOME`); installed into `internal/mcp` through a resolver, never computed there.
- Token file: `<owner root>/mcp-oauth.json`, mode 0600, atomic write, keyed by server name **and** resource URL.
- Shared client file: `$OMNIS_HOME/mcp-oauth-clients.json`, mode 0600, keyed by (issuer, redirect URI).
- Clients are public: never send a `client_secret` unless `oauth.client_secret` is configured (pre-registered confidential client); DCR registers with `token_endpoint_auth_method: "none"`.
- Redirect URI (server): `<public base>/api/mcp/oauth/callback`; public base = `server.yaml` `public_url` / env `OMNIS_PUBLIC_URL`, else the most recent authenticated browser origin of that owner (scheme from `X-Forwarded-Proto` or TLS, `Host`, plus `base_path`), else error `set public_url in server.yaml`.
- CIMD only when the public base is `https`: document at `<public base>/oauth/client-metadata.json`, `client_id` = that URL, `client_name` "Omnis", `redirect_uris` = [callback], `token_endpoint_auth_method` "none", `grant_types` ["authorization_code","refresh_token"], `response_types` ["code"].
- CLI/TUI redirect: `http://127.0.0.1:<random port>/callback`.
- Pending sign-in id and OAuth `state`: 256-bit random, single use, 10-minute expiry.
- A sign-in card is raised **only inside a tool call**; never while listing tools or initialising a session under a model request.
- No timeout on the card; Stop/session end/shutdown cancels. `askuser.NonInteractive()` ⇒ no card, tool result `Sign in to <server> first (omnis cannot ask anyone in this run)`. Cancel ⇒ `The user declined to sign in to <server>`.
- Placeholder tool name `connect_<server>`, description `Sign in to <server> to use its tools: <server description or URL>`; result on success `Connected to <server>; its tools are available from your next step`.
- Idle owner connections closed after 30 min without a call.
- Secrets (tokens, code, verifier) never logged, never in SSE payloads, never in URLs except the OAuth `code`/`state`/`iss` of the callback.
- Web UI strings: i18n keys in en/fr/es/de, run `make i18n`; bump `?v=` of edited scripts in `web/index.html`; add a FEATURES.md bullet under `## 2.3 (in development)`.

## Review Focus

1. Two owners calling the same oauth server concurrently — each must get their own session and token; the second must never reuse the first's connection (Task 4 test `TestOAuthOwnersNeverShareSession`).
2. A token revoked while a model request lists tools — listing must fall back to the placeholder without a card or a hang (Task 4 test `TestRevokedTokenDuringListingFallsBackToPlaceholder`).
3. The callback hit twice, late, or by another cookie user — nothing changes the second time; another owner gets 403 (Task 5 tests `TestCallbackStateSingleUse`, `TestCallbackRejectsOtherOwner`).
4. Editing a server's `url` after signing in — the old token is not sent to the new URL (Task 2 test `TestTokenStoreURLChangeForgets`).
5. A Settings save of an untouched oauth server — `auth` and `oauth` survive (Task 1 test `TestMCPConfigRoundTripKeepsOAuth`).

---

### Task 1: Configuration (`auth`, `oauth`, `public_url`)

**Files:**
- Modify: `internal/mcp/mcp.go` (`Server`), `internal/mcp/pool.go` (`configKey`)
- Modify: `server/config.go` (`ServerConfig`, MCP save whitelist), `server/main.go` (resolve `public_url`)
- Modify: `web/settings.js` (MCP save keeps the keys; no UI field yet)
- Test: `internal/mcp/oauth_config_test.go`, `server/config_mcp_oauth_test.go`

**Interfaces:**
- Produces: `Server.Auth string` (`json:"auth,omitempty"`), `Server.OAuth *OAuthConfig` (`json:"oauth,omitempty"`), `type OAuthConfig struct { ClientID string \`json:"client_id,omitempty"\`; ClientSecret string \`json:"client_secret,omitempty"\`; Scopes []string \`json:"scopes,omitempty"\` }`, `func (s Server) UsesOAuth() bool` (true iff `strings.ToLower(strings.TrimSpace(s.Auth)) == "oauth"` and transport is http), `ServerConfig.PublicURL string` (`yaml:"public_url,omitempty"`), `serverDeps.PublicURL string` (normalised: no trailing slash, empty if unset).

- [ ] **Step 1: Write failing tests**
  - `TestServerUsesOAuth`: `{Type:"http",URL:"https://x/mcp",Auth:"OAuth"}` → true; `Auth:"none"` → false; stdio with `Auth:"oauth"` → false.
  - `TestConfigKeyIncludesAuth`: two servers differing only in `Auth` have different `configKey`.
  - `TestMCPConfigRoundTripKeepsOAuth`: GET `/api/config/parsed/mcp` on a config with `"auth":"oauth","oauth":{"client_id":"c","scopes":["a"]}`, PUT the body back unchanged, re-read the file: both keys still present, values equal.
  - `TestPublicURLEnvOverridesYAML`: `OMNIS_PUBLIC_URL=https://a.example/` beats `public_url: https://b.example`, result `https://a.example`.
- [ ] **Step 2: Run** `go test ./internal/mcp ./server -run 'UsesOAuth|ConfigKeyIncludesAuth|RoundTripKeepsOAuth|PublicURL'` — expect FAIL (undefined).
- [ ] **Step 3: Implement** the fields, `UsesOAuth`, `configKey` hashing `Auth` and the `OAuth` fields, the whitelist keys `auth`/`oauth`, `public_url` resolution (env > yaml) into `serverDeps.PublicURL`. In `web/settings.js` the MCP save path keeps `auth` and `oauth` like it keeps `deferred`/`read_only`/`requires`.
- [ ] **Step 4: Run** the same tests plus `go test ./internal/mcp ./server` — PASS.
- [ ] **Step 5: Commit** `feat(mcp): auth/oauth server config and public_url`.

### Task 2: Token store and shared client store

**Files:**
- Create: `internal/mcp/oauth_store.go`, `internal/mcp/oauth_store_test.go`

**Interfaces:**
- Produces:
  - `type OAuthTokenStore struct` with `func OAuthTokensIn(root string) *OAuthTokenStore`, `Load(server, resource string) (*oauth2.Token, []string, bool)`, `Save(server, resource string, tok *oauth2.Token, scopes []string) error`, `Delete(server string) error` (all resources of that server), `Servers() map[string]bool` (server name → has a token).
  - `type OAuthClientStore struct` with `func OAuthClientsIn(root string) *OAuthClientStore`, `Load(issuer, redirectURI string) (*oauthex.ClientCredentials, bool)`, `Save(issuer, redirectURI string, c *oauthex.ClientCredentials) error`, `Delete(issuer, redirectURI string) error`.
  - `func SetOAuthRootResolver(fn func(owner string) string)` and `func oauthRoot(owner string) string` (resolver result, else `paths.ConfigWriteDir()`).
  - `func persistingTokenSource(src oauth2.TokenSource, save func(*oauth2.Token) error) oauth2.TokenSource` — calls `save` when the returned token's AccessToken differs from the last one seen.

- [ ] **Step 1: Write failing tests**
  - `TestTokenStoreRoundTrip`: Save then Load in a fresh `OAuthTokensIn(dir)` returns equal access/refresh/expiry and scopes; file mode `0600`.
  - `TestTokenStoreURLChangeForgets`: Save for `("gh","https://a/mcp")`, Load `("gh","https://b/mcp")` → `ok=false`.
  - `TestTokenStoreOwnersIsolated`: two roots never see each other's entries.
  - `TestTokenStoreAtomicConcurrent`: 50 concurrent Saves of different servers → all 50 loadable, file parses.
  - `TestClientStoreRoundTrip` and `TestClientStoreKeyedByRedirect`.
  - `TestPersistingTokenSourceSavesOnRefreshOnly`: a fake source returning the same token twice then a new one → `save` called twice (first + new).
- [ ] **Step 2: Run** `go test ./internal/mcp -run 'TokenStore|ClientStore|PersistingTokenSource'` — FAIL.
- [ ] **Step 3: Implement** with a per-file mutex, temp-file + rename, JSON layout `{"servers":{"<name>":{"<resource>":{"token":{...},"scopes":[...]}}}}` and `{"clients":{"<issuer>\n<redirect>":{...}}}`.
- [ ] **Step 4: Run** tests — PASS.
- [ ] **Step 5: Commit** `feat(mcp): per-owner OAuth token store and shared client store`.

### Task 3: Pending sign-ins and fetchers

**Files:**
- Create: `internal/mcp/oauth_signin.go`, `internal/mcp/oauth_signin_test.go`, `internal/mcp/oauth_loopback.go`, `internal/mcp/oauth_loopback_test.go`
- Modify: `internal/askuser/askuser.go` (`KindOAuth`, `Question.Link`, payload)

**Interfaces:**
- Consumes: `askuser.Registry.Ask`, `askuser.Registry.Resolve`, `askuser.NonInteractive()`.
- Produces:
  - `askuser.KindOAuth Kind = "oauth"`; `Question.Link string` (`json:"link,omitempty"`), emitted by `QuestionToPayload` as `"link"`.
  - `type SignIns struct` (process-wide, on `Infrastructure` later) with `func NewSignIns(reg *askuser.Registry) *SignIns`:
    - `Fetcher(owner, server, sessionID, description string) auth.AuthorizationCodeFetcher` — the returned func: refuses with `ErrSignInOutsideToolCall` unless `ctx` carries `WithToolCallSignIn(ctx)`; returns `ErrNonInteractive` (message from Global Constraints) when `askuser.NonInteractive()`; otherwise registers a pending entry `{id, state (parsed from args.URL), owner, server, session, authURL, deadline, result chan}`, asks a `KindOAuth` question (`Prompt` "Sign in to <server>", `Link` = `startPath(id)`, `Item{Kind:"mcp",Name:server}`) on the session, and waits for either the callback result or the answer (Cancelled ⇒ `ErrSignInDeclined`).
    - `Start(id, owner string) (authURL string, err error)` — owner must match; single use of the id; expired ⇒ error.
    - `Complete(state, code, iss, owner string) (server string, err error)` — finds by state; owner must match (`ErrWrongOwner`); single use; delivers `auth.AuthorizationResult{Code, State, Iss}`; resolves the question.
    - `SetStartPath(fn func(id string) string)` — the server installs `/api/mcp/oauth/start?id=<id>` under its base path.
    - Only one pending entry per (owner, server): a second Fetcher call waits on the first's result.
  - `func WithToolCallSignIn(ctx context.Context) context.Context`, `func toolCallSignIn(ctx) bool`.
  - `func LoopbackFetcher(open func(url string) error, out io.Writer) (redirectURI string, fetch auth.AuthorizationCodeFetcher, closeFn func(), err error)` — listens on `127.0.0.1:0`, prints `Sign in to <server>: <url>` to `out`, calls `open`, waits for `/callback` (state must match the URL's), answers a short HTML page, honours ctx cancel.

- [ ] **Step 1: Write failing tests**
  - `TestFetcherRefusesOutsideToolCall`: no `WithToolCallSignIn` → `ErrSignInOutsideToolCall`, no question registered.
  - `TestFetcherNonInteractive`: with `OMNIS_NON_INTERACTIVE=1` → `ErrNonInteractive`, no question.
  - `TestSignInHappyPath`: fetcher in a goroutine; a `KindOAuth` question appears with `Link` from the installed start path; `Start(id, owner)` returns the provider URL; `Complete(state,"c","iss",owner)` → fetcher returns `{Code:"c",State:state,Iss:"iss"}` and the question is resolved.
  - `TestStartWrongOwnerAndSingleUse`, `TestCompleteWrongOwner`, `TestCompleteStateSingleUse`, `TestPendingExpires` (inject a clock; after 10 min Start/Complete fail).
  - `TestSignInCancelled`: answer `Cancelled` → `ErrSignInDeclined`.
  - `TestOneSignInPerOwnerServer`: two concurrent fetchers for the same (owner, server) → one question.
  - `TestLoopbackFetcher`: drive `/callback?code=c&state=<s>` with `http.Get` → fetch returns the code; wrong state → 400 and fetch keeps waiting.
- [ ] **Step 2: Run** `go test ./internal/mcp ./internal/askuser -run 'Fetcher|SignIn|Start|Complete|Pending|Loopback'` — FAIL.
- [ ] **Step 3: Implement.** Ids and states come from `crypto/rand` (32 bytes, base64url). The `state` is the one go-sdk put in `args.URL` (parse the query), not a new one.
- [ ] **Step 4: Run** tests — PASS.
- [ ] **Step 5: Commit** `feat(mcp): pending OAuth sign-ins, oauth ask-user kind, loopback fetcher`.

### Task 4: Per-owner connections and the placeholder tool

**Files:**
- Create: `internal/mcp/oauth_conn.go`, `internal/mcp/oauth_conn_test.go`, `internal/mcp/oauth_testserver_test.go` (fake AS + MCP server behind `auth.RequireBearerToken`)
- Modify: `internal/mcp/toolset.go`, `internal/mcp/cached_toolset.go`, `internal/mcp/pool.go`, `internal/mcp/pool_status.go`, `agent/deferred_tools.go` (sizing)

**Interfaces:**
- Consumes: Task 1 `UsesOAuth`, Task 2 stores + `oauthRoot`, Task 3 `SignIns.Fetcher`, `WithToolCallSignIn`.
- Produces:
  - `type OAuthEnv struct { SignIns *SignIns; RedirectURI func(owner string) (string, error); ClientMetadataURL func(owner string) string /* "" ⇒ no CIMD */; HTTPClient *http.Client }` and `func (p *Pool) SetOAuth(env *OAuthEnv)` (CLI/TUI and server each install one; nil ⇒ an oauth server's tools all return "OAuth is not available on this surface").
  - `serverToolset` for an oauth server holds `owners map[string]*ownerConn`; `ownerConn` = handler + `StreamableClientTransport{Endpoint, HTTPClient: headers, OAuthHandler}` + session + last use. Owner from `ownerOf(ctx)` (root session → owner resolver).
  - Handler built with `auth.NewAuthorizationCodeHandler`: `RedirectURL` from `env.RedirectURI(owner)`; `ClientIDMetadataDocumentConfig` when `ClientMetadataURL(owner) != ""`; `PreregisteredClient` from `OAuthConfig.ClientID/ClientSecret` (secret through `resolveAPIKeyReference`-style env lookup: reuse the existing helper or add `resolveSecretRef` in internal/mcp) else from `OAuthClientStore.Load`; `DynamicClientRegistrationConfig` with `ClientRegistrationMetadata{ClientName:"Omnis", RedirectURIs:[redirect], TokenEndpointAuthMethod:"none", GrantTypes:[authorization_code, refresh_token]}`; `ScopeFilter` narrowing to `OAuthConfig.Scopes` when set; `AuthorizationCodeFetcher` = `SignIns.Fetcher(...)`.
  - A saved token is put in front of the handler: `TokenSource` returns `persistingTokenSource(oauth2 config refresh of the saved token, store.Save)`; when none, the handler's own.
  - `func (h *Handle) OAuthStatus(owner string) string` → `"connected" | "needs_auth" | ""` (non-oauth); `Pool.Status()` unchanged for non-oauth servers.
  - `func (p *Pool) SignOut(server, owner string) error` — deletes the token entry and closes the owner connection.
  - `func (p *Pool) InvalidateOwner(server, owner string)` — drops that owner's listing cache (called after a sign-in completes).
  - `const connectToolPrefix = "connect_"`; the placeholder tool implements `AnnotatedTool` with `ReadOnlyHint: true`.

- [ ] **Step 1: Write the fake servers** in `oauth_testserver_test.go`: an AS (`/.well-known/oauth-authorization-server` with S256, `/authorize` returning a code directly to a test hook, `/token` issuing tokens with a refresh, `/register` DCR recording calls, a toggle to revoke) and an MCP server at `/mcp` wrapped in `auth.RequireBearerToken`, serving `/.well-known/oauth-protected-resource/mcp` with `resource` = `<srv>/mcp`; record every `resource` parameter received.
- [ ] **Step 2: Write failing tests**
  - `TestOAuthPlaceholderBeforeSignIn`: Tools() for owner "alice" with no token → exactly one tool `connect_srv`; no question raised; AS `/authorize` never hit.
  - `TestOAuthSignInThenRealTools`: calling `connect_srv` inside a tool context with `WithToolCallSignIn` completes through `SignIns` (test resolves via `Complete`), result text equals the Global Constraints success text, token file written for alice, next Tools() lists the server's real tools.
  - `TestOAuthOwnersNeverShareSession`: alice signed in; bob's Tools() → placeholder; concurrent calls by alice and bob never use alice's bearer for bob (assert via the MCP server's recorded `Authorization` per request).
  - `TestRevokedTokenDuringListingFallsBackToPlaceholder`: alice signed in, AS revokes, Tools() under a model context → placeholder, no question, alice's token entry deleted.
  - `TestResourceParameterExact`: every `resource` the AS received equals `<srv>/mcp` (no trailing slash).
  - `TestDCRSharedAcrossOwners`: alice and bob sign in → `/register` called once; the client store holds one entry.
  - `TestCIMDWhenHTTPS`: with `ClientMetadataURL` set, `/register` never called and the `client_id` sent equals that URL (use an AS that advertises `client_id_metadata_document_supported`).
  - `TestNonOAuthServerUnchanged`: an existing non-oauth toolset test still passes and `Handle.OAuthStatus` returns `""`.
  - `TestIdleOwnerConnectionClosed`: with an injected clock, an owner unused for 30 min is closed on the next sweep; the token stays.
  - `TestSignOut`: `Pool.SignOut` → token gone, next Tools() → placeholder.
  - In `agent`: `TestDeferralSizesOAuthServerFromPlaceholder` — an oauth server with no listing counts as one small tool.
- [ ] **Step 3: Run** `go test ./internal/mcp ./agent -run 'OAuth|Resource|DCR|CIMD|NonOAuth|IdleOwner|SignOut|DeferralSizesOAuth'` — FAIL.
- [ ] **Step 4: Implement.** Mark tool calls with `WithToolCallSignIn` in `mcpTool.Run` (and the placeholder's Run) before touching the session, never in `Tools()`/`listTools`. On a fetcher refusal during listing, delete the owner's token entry and return the placeholder. Keep the shared-session path untouched for non-oauth servers.
- [ ] **Step 5: Run** the tests plus `go test ./internal/mcp ./agent` — PASS.
- [ ] **Step 6: Commit** `feat(mcp): per-owner OAuth connections and connect_ placeholder tool`.

### Task 5: Server routes and wiring

**Files:**
- Create: `server/mcp_oauth.go`, `server/mcp_oauth_test.go`
- Modify: `server/server.go` (routes), `server/main.go` (install `Pool.SetOAuth`, `SetOAuthRootResolver`, `SignIns.SetStartPath`), `agent/infrastructure.go` (`Infrastructure.SignIns`), `server/mcp_status.go` (per-owner status), `config/permissions.json` (allow `connect_*`)

**Interfaces:**
- Consumes: Tasks 1–4.
- Produces routes:
  - `GET /api/mcp/oauth/start?id=` (outside the bearer group; cookie mode also requires the cookie identity = pending owner) → 302 to provider URL; bad/expired id → 400 HTML page.
  - `GET /api/mcp/oauth/callback?code&state&iss` (outside the bearer group; cookie owner check in cookie mode) → `Complete`, then an HTML page "Connected to <server> — you can close this tab" (title/text by `Accept-Language` in en/fr/es/de); errors → 400 page, nothing changes.
  - `GET <base>/oauth/client-metadata.json` (no auth) → the CIMD document from Global Constraints; 404 when the public base is not https.
  - `GET /api/mcp/oauth` → `{"servers":[{"name","url","state":"connected|needs_auth"}]}` for the caller's owner (only oauth servers).
  - `POST /api/mcp/oauth/:server/start` `{session?}` → `{"url": "<start path>"}` (a pending entry raised without a waiting tool: its result just stores the token).
  - `DELETE /api/mcp/oauth/:server` → sign out, 204.
  - Event `mcp_auth_changed` `{server, state}` broadcast owner-scoped (`broadcastOwnedData`) after a completed sign-in or a sign-out.
  - Middleware `recordBrowserOrigin` on the authenticated API group storing per owner the latest origin; `publicBase(owner) (string, error)` implementing the Global Constraints order.
  - `GET /sessions/:id/mcp` rows gain `"auth":"oauth"` and `"oauth_state"` for oauth servers.

- [ ] **Step 1: Write failing tests** (drive the real router as other server tests do):
  - `TestStartRedirectsOnce`: a pending entry → first GET 302 to the provider URL, second → 400.
  - `TestCallbackStateSingleUse`: callback completes once; replay → 400, token unchanged.
  - `TestCallbackRejectsOtherOwner`: cookie mode, pending for alice, callback with bob's cookie → 403, still pending.
  - `TestClientMetadataDocument`: `public_url: https://omnis.example/base` → JSON with `client_id` `https://omnis.example/base/oauth/client-metadata.json` and redirect `https://omnis.example/base/api/mcp/oauth/callback`; http public base → 404.
  - `TestPublicBaseOrder`: public_url wins; else recorded origin with `X-Forwarded-Proto: https` + base path; else error text `set public_url in server.yaml`.
  - `TestOAuthStatusAndSignOut`: list shows `needs_auth` then `connected` after a completed sign-in; DELETE → `needs_auth`; an `mcp_auth_changed` event reaches only the owner's `/api/events` stream.
  - `TestConnectToolAllowListed`: `connect_github` resolves to allow under the shipped permissions.
- [ ] **Step 2: Run** `go test ./server -run 'Start|Callback|ClientMetadata|PublicBase|OAuthStatus|ConnectTool'` — FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** tests plus `go test ./...` — PASS.
- [ ] **Step 5: Commit** `feat(server): OAuth sign-in routes, client metadata and per-owner status`.

### Task 6: Web UI

**Files:**
- Modify: `web/app.js` (ask-user wizard step for `kind:"oauth"`, Connectors card buttons, `mcp_auth_changed` handling), `web/settings.js` (MCP server: Authentication select None/OAuth, client id, scopes; Connect/Sign out for the current user), `web/css/features/dialogs.css`, `web/css/features/env-panel.css`, `web/i18n/{en,fr,es,de}.json`, `web/i18n/locales.js` (generated), `web/index.html` (`?v=`)
- Test: `web/tests/oauth_card.test.mjs`

**Interfaces:**
- Consumes: Task 3 payload (`kind:"oauth"`, `link`, `item.name`), Task 5 routes and event.
- Produces: i18n keys `mcp.oauth.connect` ("Connect to {server}"), `mcp.oauth.connected`, `mcp.oauth.signOut`, `mcp.oauth.waiting` ("Waiting for you to sign in…"), `mcp.oauth.cancel`, `set.mcp.auth`, `set.mcp.authNone`, `set.mcp.authOAuth`, `set.mcp.clientId`, `set.mcp.scopes`.

- [ ] **Step 1: Write failing test** `web/tests/oauth_card.test.mjs`: a pure helper `oauthCardModel(payload)` (exported from a small new module `web/oauth-card.js`, loaded before app.js) returns `{title:"Connect to github", href:"<link>", cancel:true}`; a link not starting with the app's base path is rejected (`href:null`).
- [ ] **Step 2: Run** `make web-test` — FAIL.
- [ ] **Step 3: Implement**: the wizard step shows the title, a primary button opening `href` in a new tab (`rel="noopener"`), the waiting text after the click, and Cancel answering `{cancelled:true}`; the card closes on the server's resolve/cancel as other questions do. Connectors card: Connect (POST start, open the returned URL) / Sign out (DELETE) per oauth server, refreshed on `mcp_auth_changed`. Settings form writes `auth`/`oauth` only when set.
- [ ] **Step 4: Run** `make i18n && make web-test` — PASS; then a browser check (preview server) of the card with the Task 4 fake servers.
- [ ] **Step 5: Commit** `feat(web): OAuth sign-in card and connector buttons`.

### Task 7: CLI/TUI, docs

**Files:**
- Modify: `internal/cli/cli.go`, `internal/tui/tui.go` (install `Pool.SetOAuth` with `LoopbackFetcher`; redirect from the listener; no CIMD), `CLAUDE.md` (new subsection "MCP OAuth per user" + env var `OMNIS_PUBLIC_URL` row + config table), `web/docs/12-mcp.md`, `internal/features/FEATURES.md`
- Test: `internal/cli/oauth_test.go`

**Interfaces:**
- Consumes: Task 3 `LoopbackFetcher`, Task 4 `OAuthEnv`.

- [ ] **Step 1: Write failing test** `TestCLIOAuthUsesLoopback`: the CLI's OAuthEnv `RedirectURI("")` returns `http://127.0.0.1:<port>/callback` and `ClientMetadataURL("")` returns `""`.
- [ ] **Step 2: Run** `go test ./internal/cli -run OAuth` — FAIL.
- [ ] **Step 3: Implement**: the loopback listener is started per sign-in (inside the fetcher), opening the browser with `xdg-open`/`open` when available, printing the URL always; tokens under `$OMNIS_HOME`. Docs: config example from the spec, IA Parc notes (url exactly `https://<fqdn>/mcp`, https public base required on the server, DCR/CIMD automatic), GitHub needs `oauth.client_id` and the callback URL in the app settings, the no-encryption statement.
- [ ] **Step 4: Run** `go build ./... && go test ./... && make web-test` — PASS.
- [ ] **Step 5: Commit** `feat(cli): OAuth loopback sign-in; docs for per-user MCP OAuth`.
