# MCP connector default permissions — design

Date: 2026-12-14. Status: draft for approval.

## Intent

Every call to an MCP tool asks for confirmation today: no MCP tool is in the
shipped allow tier, `acceptEdits` covers file edits only, and "Allow always"
on an MCP tool persists the exact arguments, so the next call with other
arguments asks again. With the IA Parc connector this means a card for every
`iapcli_read`. The user wants MCP connectors allowed by default, the way skill
tools are, with a per-connector setting to change that default.

## Goals

- By default, a tool of an MCP server runs without a card, **except a tool the
  server marks `destructiveHint`**, which keeps asking.
- A per-connector setting, **Permissions**, on the connector page
  (Settings → Connectors → the server), with four values:
  - **Automatic** (default; nothing written): everything except tools marked
    destructive.
  - **Allow all**: every tool, destructive ones included.
  - **Read only**: only tools marked `readOnlyHint` pass; the rest ask.
  - **Always ask**: today's behaviour.
- Stored in `mcp_config.json` as the server key `permissions`
  (`""`/absent = automatic, `"allow"`, `"read_only"`, `"ask"`). Shared by every
  user in cookie mode, like the servers themselves.

## Non-goals

- No change to how written permission rules work.
- No per-tool setting in the connector page (per-tool control stays a rule in
  Settings → Permissions).
- No change to read-only agents (they only mount `read_only` servers anyway).

## Anti-goals

- A written rule must never be overridden by the connector default: a `deny`
  or `ask` rule naming an MCP tool keeps denying or asking.
- `plan` mode must never let an MCP tool run because of the default.
- A hook's `deny` or `ask` must keep its effect (hooks run before the gate).

## Constraints

- The default applies only at the gate's "no rule matched" step.
- Annotations are the server's claims: under **Automatic** a destructive tool
  mislabelled as safe passes. Accepted by the user.
- Upgrade effect: every existing MCP server becomes "automatic" on upgrade,
  so its non-destructive tools stop asking. Announced in FEATURES.md.

## Approaches

1. **A connector default at the gate's no-rule step** (chosen). The gate
   already clears a default ask for one case (a plugin leader delegating to
   its own plugin's agent, `PluginConfig.DefaultAllow`). The connector default
   joins that step, so rules, `plan` mode and hooks win with no extra code.
   Two cases need their own handling: `dontAsk` mode (an unmatched call is a
   deny there, before that step) and the MCP Apps path (`CheckExternal`).
2. Generate `allow` rules at load (`mcp__<srv>__*`). Rejected: a text rule
   cannot exclude destructive tools (annotations are known only once the
   server is listed), and the rules would look user-written in Settings.
3. Mark tools pre-approved in the MCP layer. Rejected: bypasses the gate
   instead of joining it and misses the Apps path.

## Design

### Config

- `Server.Permissions string` (`json:"permissions,omitempty"`) in
  `internal/mcp`. Valid: `""`, `"allow"`, `"read_only"`, `"ask"`. Any other
  value is logged once at load and treated as `"ask"` (fail closed).
- Round-trips through the Settings MCP save (a key missing from the save
  whitelist is dropped) and `omnis mcp get` shows it.
- Connector-level, like `read_only`: `NormalizeEnvironments` copies the
  parent's `permissions` onto each environment at load, so the value the
  connector page shows is the one every environment uses (no drift).
- An invalid value is also reported in `ConfigWarnings` (shown in Settings).

### Decision rule

One pure function, e.g.
`ConnectorDefaultAllows(permissions string, ann *mcp.ToolAnnotations) bool`:

| permissions | allows when |
|---|---|
| `""` (automatic) | not `destructiveHint` |
| `"allow"` | always |
| `"read_only"` | `readOnlyHint` is true |
| `"ask"` / invalid | never |

A tool with no annotations is not destructive and not read-only.

### Reaching it from a tool

The MCP tool knows its server's setting (captured when the toolset is built
from the handle's server config) and exposes it through a method, like
`MCPAnnotations()` and `PermissionName()`. **Every wrapper around an MCP tool
must forward it** (`deferredTool`, `describedTool`, any future one) — same
GOTCHA as the annotations. A helper in `core/permissions` reads it through a
type assertion; a tool without it gets no default.

### Gate

- **default, acceptEdits, auto modes:** at the existing step
  `decision == DecisionAsk && v.DefaultAsk` the gate also clears the ask when
  the connector default allows the tool (logged `connector ALLOW`). It runs
  before the auto judge, so an allowed tool never reaches the judge; a
  destructive one under Automatic keeps today's path (card; denied when
  unattended).
- **dontAsk:** an unmatched call (`Unmatched`, deny from step 8) is allowed
  when the connector default allows it.
- **plan:** unchanged (`DefaultAsk` is false in plan mode; nothing clears).
- **bypassPermissions:** unchanged (already allows).
- Session grants, the approval cache, persisted rules: unchanged.

### MCP Apps (`CheckExternal`)

The same rule applies to an app's `tools/call` when no rule matched. The Apps
path's existing stricter rule stays: a `destructiveHint` tool always asks
there (denied in `dontAsk`), even under **Allow all**.

### UI

Connector page (Settings → Connectors → an MCP server), General block: a
**Permissions** select with the four values and a one-line hint each. Part
of the page form (Apply / Reset). `permissions` is only written when not
automatic; choosing Automatic removes the key. en/fr/es/de.

### Docs

CLAUDE.md (permissions section and MCP client layer GOTCHA about forwarding
the method), FEATURES.md bullet (with the upgrade effect),
`web/docs/12-mcp.md`.

## Settled calls (from the builder check)

Each is the designer's call, open to correction.

1. **An MCP tool named like a built-in** (`Bash`, `Read`…) gets the connector
   default like any MCP tool: it is the server's tool, not the shell. Deny and
   ask rules still reach it through its bare name, as today, so `Bash(rm *)`
   in the deny tier still blocks it.
2. **"Always ask" only removes the default.** Hook clearances, session grants
   and the approval cache keep working as today.
3. **Auto mode:** the user approved "auto respects the default": a tool the
   connector allows skips the judge; destructive tools under Automatic keep
   the card.
4. **Cookie mode:** no extra restriction on "Allow all". Any user can already
   write an `mcp__<srv>__*` allow rule in the shared Settings; a role-based
   restriction belongs to the future admin tier.
5. **Apps path:** `CheckExternal` gets the server's setting from its caller
   (agent/mcp_apps.go, which knows the server); a signature change is fine.

## Left to the builder

- Method and helper names; whether `DefaultAllow` takes the tool or a sibling
  hook is added.
- The select's hint texts.
