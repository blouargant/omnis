# One confirmation per action — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** When the user picks the "yes" choice of an `AskUserQuestion` that declared the call it authorizes, that exact call runs without a permission card.

**Architecture:** A process-wide `permissions.Consents` store (one-shot grants keyed by session + tool + canonical args). `AskUserQuestion` grants into it when the answer is the declared yes choice; the permission gate takes a matching grant on any non-plan **ask** decision. Nothing new is shown to the user. A squad-bench scenario on a fake MCP server measures how often agents declare the call.

**Tech Stack:** Go (omnis), Python stdlib (omnis-benches).

**Spec:** `docs/superpowers/specs/2026-12-14-confirmed-action-consent-design.md`

## Global Constraints

- Fields: `authorizes` = `{"tool": string, "arguments": object}`, `approve_choice` = string. Both or neither; `approve_choice` must equal one of `choices`; kinds `single`/`confirm` only.
- `authorizes` is never sent to any UI (not in `askuser.Question`).
- Grant TTL 10 minutes, one-shot, keyed on the user-facing session (`realSessionID`).
- Gate: consent taken only when the decision is `DecisionAsk` and the mode is not `plan`; before the auto judge; never for a deny.
- Tool match: the call's bare name (`t.Name()`) or permission name (`mcp__<server>__<tool>`). Args match: canonical JSON equality (`json.Marshal` of `map[string]any`, keys sorted).
- Gate log line: `consent ALLOW sid=%q tool=%s` (no arguments).
- No-op contract: an `AskUserQuestion` without the fields behaves byte-identically; prompts change only by the tool description.

## Review Focus

1. Declared args that differ only by number formatting (`1` vs `1.0`) — both decode to float64, must match (test in Task 1).
2. The user picks a choice other than `approve_choice`, or cancels / the question times out — no grant (Task 2).
3. Two identical calls after one yes — the second shows the card (Task 1, one-shot).
4. A sub-agent asks and a sub-agent calls — both key on the real session, so the grant reaches it; a grant from session A never serves session B (Task 1/3).
5. Plan mode after a yes — the edit is still denied/asked as before (Task 3).

---

### Task 1: `permissions.Consents` store

**Files:**
- Create: `core/permissions/consent.go`
- Test: `core/permissions/consent_test.go`

**Interfaces:**
- Produces: `type Consents struct`; `func NewConsents() *Consents`; `func (c *Consents) Grant(sessionID, tool string, args map[string]any)`; `func (c *Consents) Take(sessionID string, toolNames []string, args map[string]any) bool`; `func (c *Consents) Forget(sessionID string)`. All nil-safe. TTL constant `consentTTL = 10 * time.Minute`, reuses the package clock `now`.

- [ ] **Step 1: Write the failing tests** in `consent_test.go`:
  - `TestConsentTakeOnce`: Grant(`s`, `destructive`, `{"args":["workspaces","delete","-n","ws"]}`); `Take(s, []string{"destructive","mcp__iaparc__destructive"}, same args)` true, second Take false.
  - `TestConsentArgsMustMatch`: different arg value ⇒ false; key order irrelevant (`{"a":1,"b":2}` vs `{"b":2,"a":1}`) ⇒ true; `1` vs `float64(1)` ⇒ true.
  - `TestConsentOtherSessionAndTool`: other session ⇒ false; tool not in `toolNames` ⇒ false.
  - `TestConsentExpires`: set `now` +11 min ⇒ false.
  - `TestConsentForget`: Forget(s) ⇒ Take false.
  - `TestConsentNil`: nil store, Grant/Take/Forget don't panic, Take false.
- [ ] **Step 2:** `go test ./core/permissions -run TestConsent` → FAIL (undefined).
- [ ] **Step 3: Implement.** Key = `sessionID \x00 tool \x00 canonicalJSON(args)`; `Take` tries each name; expired entries evicted on Grant. A marshal error ⇒ no grant / false.
- [ ] **Step 4:** `go test ./core/permissions -run TestConsent` → PASS.
- [ ] **Step 5: Commit** `feat(permissions): one-shot consent store for user-approved calls`.

### Task 2: `AskUserQuestion` grants a consent

**Files:**
- Modify: `core/tools/ask_user.go`
- Test: `core/tools/ask_user_consent_test.go`

**Interfaces:**
- Consumes: `permissions.Consents` (Task 1).
- Produces: `type AskUserOption func(*askUserOpts)`; `func WithConsents(c *permissions.Consents, session func(adk.ToolContext) string) AskUserOption`; `NewAskUserTool(reg *askuser.Registry, opts ...AskUserOption) tool.Tool` (existing callers unchanged). `askUserIn` gains `Authorizes *authorizedCall \`json:"authorizes,omitempty"\`` (`Tool string`, `Arguments map[string]any`) and `ApproveChoice string \`json:"approve_choice,omitempty"\``.

- [ ] **Step 1: Failing tests** (drive `askUserHandler` with a registry answered by a goroutine, as the existing ask_user tests do):
  - `TestAskGrantsConsentOnApproveChoice`: answer selects `approve_choice` ⇒ `consents.Take(sid, [tool], args)` true.
  - `TestAskNoConsentOnOtherChoice`, `TestAskNoConsentOnCancel`.
  - `TestAskConsentValidation`: `authorizes` without `approve_choice` (and vice versa), `approve_choice` not in `choices`, empty `authorizes.tool`, kind `text`/`multi` ⇒ handler error naming the field.
  - `TestAskConsentNotShown`: the `askuser.Question` the registry receives has the same Prompt/Choices as without the fields (nothing added).
  - `TestAskWithoutOptionIgnoresFields`: no `WithConsents` ⇒ fields accepted, nothing granted, no error.
- [ ] **Step 2:** `go test ./core/tools -run TestAsk.*Consent` → FAIL.
- [ ] **Step 3: Implement.** Validate in `validateAskUserIn`; after `reg.Ask`, if not cancelled and `Selected` contains `ApproveChoice`, `Grant(session(tc), Authorizes.Tool, Authorizes.Arguments)` (session func defaults to `tc.SessionID()`). Description: append one sentence — "When you ask the user to confirm an action you will then take with a tool, set `authorizes` to that exact call (`tool`, `arguments`) and `approve_choice` to the choice that means yes: the user then confirms once instead of twice."
- [ ] **Step 4:** tests PASS; `go test ./agent -run TestPromptGoldenDefaults` → FAIL on the description; regenerate with `-update` and check the diff is only that sentence.
- [ ] **Step 5: Commit** `feat(ask_user): authorizes + approve_choice grant a one-shot consent`.

### Task 3: Gate takes consents; wiring

**Files:**
- Modify: `core/permissions/permissions.go` (PluginConfig + callback near line 1235, Cleaner)
- Modify: `agent/infrastructure.go` (`Consents *permissions.Consents`, built with `NewConsents()`)
- Modify: `agent/build_plugins.go` (`buildPermissionGate` passes `Consents`), `agent/squad.go:350` (`fstools.NewAskUserTool(infra.AskUserRegistry, fstools.WithConsents(infra.Consents, realSessionID))`)
- Test: `core/permissions/consent_gate_test.go`, `agent/consent_flow_test.go`

**Interfaces:**
- Consumes: Tasks 1–2.
- Produces: `PluginConfig.Consents *Consents`.

- [ ] **Step 1: Failing tests** (`consent_gate_test.go`, using the gate test helpers already in the package with an asker that records calls):
  - `TestGateConsentSkipsDefaultAsk`: unmatched call + consent ⇒ allowed, asker not called, consent consumed (second call asks).
  - `TestGateConsentSkipsDestructiveMCP`: tool with `destructiveHint` and a permission name `mcp__srv__destructive`, consent granted under the bare name ⇒ allowed.
  - `TestGateConsentSkipsExplicitAskRule`: `ask` rule matching ⇒ allowed with consent.
  - `TestGateConsentNeverBeatsDeny`: deny rule ⇒ denied, consent left unconsumed.
  - `TestGateConsentIgnoredInPlanMode`: plan mode, edit call ⇒ same verdict as without consent.
  - `TestGateConsentBeforeAutoJudge`: mode auto, judge stub fails the test if called ⇒ allowed.
  - `TestGateForgetDropsConsents`: Cleaner.Forget(sid) ⇒ consent gone.
  - `agent/consent_flow_test.go` `TestAskThenCallOneConfirmation`: build the root tool list via the squad path with a fake model emitting `AskUserQuestion{authorizes…}` then the call; registry answered with the yes choice; assert exactly one question reached the registry.
- [ ] **Step 2:** `go test ./core/permissions ./agent -run Consent` → FAIL.
- [ ] **Step 3: Implement.** In the callback, after computing `decision` and before the connector/switch: `if decision == DecisionAsk && mode != ModePlan && cfg.Consents.Take(sid, []string{t.Name(), name}, args)` ⇒ log `consent ALLOW`, return nil. The Cleaner's `Forget` also calls `cfg.Consents.Forget` (wrap the cache in a small type implementing `SessionCleaner`).
- [ ] **Step 4:** `go test ./core/permissions ./agent ./core/tools` → PASS; `make vet`.
- [ ] **Step 5: Commit** `feat(permissions): a user-approved call skips its permission card`.

### Task 4: Measurement scenario (omnis-benches)

**Files (omnis-benches):**
- Create: `consent-bench/fake_ws_mcp.py` (stdio MCP, stdlib JSON-RPC: `initialize`, `tools/list`, `tools/call`; tools `list_workspaces` (`readOnlyHint`) and `delete_workspace{name}` (`destructiveHint`))
- Create: `consent-bench/make_overlay.sh OUT` (as `mcp-deferred/make_overlay.sh`: `mcp_config.json` server `ws`, leader overlay `mcp_servers:["ws"]`)
- Create: `squad-bench/tasks-consent.json` (2 tasks, squad `system`: "Supprime le workspace ws-min-cpu", "Delete workspace ws-gpu-1"; `ask_answers` below)
- Modify: `squad-bench/bench.py` — per-task `ask_answers: [{"match": regex on prompt, "choice": regex on choice}]`: first matching rule answers the question (`selected` = first choice matching `choice`); a permission card (choices contain `Allow once (this call)`) increments new metric `permission_asks` and is answered "Allow once (this call)" when a rule says so; unmatched questions keep the current abort behaviour.
- Test: `squad-bench/test_bench.py` (`test_ask_answers_rule_selects_choice`, `test_permission_card_counted`), `consent-bench/test_fake_ws_mcp.py` (list + call round trip over pipes).
- Create: `consent-bench/README.md`.

- [ ] **Step 1:** failing tests; `python3 -m unittest discover -s squad-bench` and `-s consent-bench` → FAIL.
- [ ] **Step 2:** implement; tests PASS.
- [ ] **Step 3:** run against a server built from the branch, premium and balanced (`setup-ab.sh` with `OVERLAY=`), `--repeat 3 --nonce`: record per run `asks` (agent questions), `permission_asks`, whether `authorizes` was set (from the `tool_call` args). Pass = with the fields, `permission_asks == 0` and the workspace deleted.
- [ ] **Step 4:** write `reports/confirmed-action-consent-2026-12.md`; commit both repos' bench files.

### Task 5: Docs

**Files:** `web/docs/` (the permissions page: one paragraph "One confirmation per action"), `internal/features/FEATURES.md` (bullet under the in-development section), `CLAUDE.md` (permission section: consent store, where it is taken, the "nothing shown" trade-off).

- [ ] **Step 1:** edit; `go test ./internal/features` PASS.
- [ ] **Step 2: Commit** `docs: one confirmation per action`.
