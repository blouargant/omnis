# Prompt profiles Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Scaffold prompt texts depend on a category (`prompt_profile`) declared on the model running each agent, so premium gets lighter texts and weaker models keep theirs — built only if a step-0 measurement says it pays.

**Architecture:** `prompt_overrides.json` gains a `profiles` section (profile → id → text, merged across layers as a `mapColl`). Each reader of a shared text resolves the agent's profile from `RuntimeSettings.AgentConfig(agent).PromptProfile` and looks up profile → global → default. Empty text drops an optional scaffold.

**Tech Stack:** Go (omnis), Python stdlib (omnis-benches).

**Spec:** `docs/superpowers/specs/2026-12-09-prompt-profiles-design.md`

## Global Constraints

- No `profiles` section and no `prompt_profile` anywhere ⇒ every request byte-identical: `go test ./agent -run TestPromptGoldenDefaults` passes unchanged, never re-run with `-update` in this plan.
- Profile names match `^[a-z][a-z0-9_-]{0,31}$`; absent `prompt_profile` = `guided`; `guided` means code defaults + global `prompts`.
- Empty text = drop, allowed only for the optional ids: `memory.reminder`, `block.steering`, `block.choice.handoff`, `block.language.delegates`, `block.language.evidence`, `turn_reminder.<agent>`. Empty for any other id ⇒ left out with a config warning.
- `turn_reminder.<agent>` is valid only inside a profile.
- Unknown id, unknown agent in `turn_reminder.<agent>`, a profile no model uses ⇒ config warning, never an error.
- `batchCallsRule` / `contract.root` are not in the light set.
- Measurement: 3 runs per task per arm, `--nonce` on every squad-bench run, results recorded in `docs/superpowers/backlog/2026-12-09-unhobbling-harness.md`.
- Deviation from the spec, decided here: `profiles` reuses the existing `mapColl` merge (`deepMergeValue` already merges per profile then per id; `profiles_removed` drops a whole profile). No per-id tombstone inside a profile in v1 (YAGNI: nothing writes the file).

## Review Focus

- A profile set on a model but an agent inheriting its model from the leader (empty `model_ref`) — the agent must get the leader's model's profile, as it gets its connection.
- The single-model override on (`override_model_enabled`) — every agent's profile follows the override model, like `Vision`.
- An optional block dropped while its condition is off (e.g. `block.choice.handoff` with routing disabled) — output identical to the default-off case, no stray blank line or header.
- A reload that removes a profile — the next generation's agents get guided texts again.
- The router root (`omnis`) — it receives no memory reminder or turn reminder whatever its profile.

---

## Phase A — step 0 (gate)

### Task 1: Empty text drops an optional scaffold (global `prompts`)

**Files:**
- Modify: `agent/prompt_overrides.go`, `agent/prompt_reach.go`, `agent/steer_plugin.go:153`, `agent/language_policy.go:39-43`, `agent/choice_policy.go:52-54`, `agent/collection_plugin.go:211-233`, `agent/build_plugins.go:171-178`
- Test: `agent/prompt_overrides_test.go`

**Interfaces:**
- Produces: `var optionalPromptIDs = []string{"memory.reminder","block.steering","block.choice.handoff","block.language.delegates","block.language.evidence"}`; `func optionalPart(runtime RuntimeSettings, id, agent, def string) (string, bool)` — `false` when the resolved text is empty (records reach either way); `collectionCtxPlugin(name string, forRouter bool, rules string, reminder *string)` — `nil` = default, `""` = no reminder.

- [ ] **Step 1: Write the failing tests**
  - `TestEmptyOptionalOverrideIsKept`: file `{"prompts": {"memory.reminder": "", "block.steering": "", "block.choice": ""}}` ⇒ `resolvePromptOverrides` returns `memory.reminder:""` and `block.steering:""`, no `block.choice`, exactly one warning naming `block.choice`.
  - `TestDroppedSteeringBlockLeavesNothing`: with `block.steering:""`, the steering block built by the function at `agent/steer_plugin.go:153` returns `""`.
  - `TestDroppedLanguageBulletsAndChoiceHandoff`: `block.language.delegates:""` ⇒ `languagePolicyBlockFor(rt, "leader", true)` has no delegates bullet and no empty `- ` line; `block.choice.handoff:""` ⇒ `choicePolicyBlockFor(rt, "leader", true) == choicePolicyBlockFor(rt, "leader", false)`.
  - `TestDroppedMemoryReminderAddsNothing`: `injectCollectionCtx` with reminder `""` leaves the user content's parts count unchanged.
- [ ] **Step 2:** `go test ./agent -run 'TestEmptyOptional|TestDropped' -v` → FAIL.
- [ ] **Step 3:** In `resolvePromptOverrides`, accept `""` for ids in `optionalPromptIDs`; add `optionalPart` in `prompt_reach.go`; at each site skip the whole section/bullet/line when `optionalPart` returns false; change `memoryReminderText` to return `*string` (nil when no override) and `collectionCtxPlugin` to take it.
- [ ] **Step 4:** `go test ./agent/... ./internal/configedit/...` → PASS, including `TestPromptGoldenDefaults` unchanged.
- [ ] **Step 5:** Commit `feat(prompts): an empty override drops an optional scaffold`.

### Task 2: Bench support for step 0 (omnis-benches)

**Files:**
- Modify: `../omnis-benches/squad-bench/memory_bench.py` (+ `test_memory_bench.py`), `../omnis-benches/squad-bench/fake_overlay.py`
- Create: `../omnis-benches/squad-bench/profiles/light/prompt_overrides.json`, `../omnis-benches/squad-bench/profiles/light/registry/agents/leader/agent.json`, `../omnis-benches/squad-bench/README-prompt-profiles.md`

**Interfaces:**
- Produces: `memory_bench.py --squad NAME` (session created with that squad; absent = server default, unchanged); `fake_overlay.py --merge DIR` (deep-merges every `*.json` under DIR into the overlay at the same relative path, DIR wins).

- [ ] **Step 1:** Tests: `test_memory_bench.py::test_squad_is_sent` (the create-session body carries `squad` only when given); a `fake_overlay` test that `--merge` keeps the fake `model_ref` and adds `"turn_reminder": ""` to the leader file.
- [ ] **Step 2:** `python3 -m unittest discover -s squad-bench` → FAIL.
- [ ] **Step 3:** Implement both options. Write the light set: `prompt_overrides.json` with `memory.reminder: ""` and calm rewordings (normal volume, reasons kept, no MUST/NEVER) of `memory.rules`, `block.choice`, `block.subagents`; leader `agent.json` = `{"turn_reminder": ""}`. README: the four arms, commands, decision rule copied from the spec.
- [ ] **Step 4:** unittest → PASS.
- [ ] **Step 5:** Commit in omnis-benches `feat(squad-bench): step-0 support for prompt profiles`.

### Task 3: Run step 0 and decide

Not code. Uses the Task 1 build (`setup-ab.sh <work> <arm> <ref> <port>`).

- [ ] **Step 1:** Baselines and light arms, each 3 runs, `--nonce`:
  - P-cur / P-light: `MODEL=ref:premium`, light via `OVERLAY=profiles/light` — `tasks-prompt-ab.json`, `tasks-leader-real.json`, `memory_bench.py` + `memory_quality.py`.
  - same with `MODEL=ref:balanced` (B-cur / B-light).
  - `tasks-leader-fake.json`, `-direct.json`: `MODEL=tiered`, `fake_overlay.py --leader leader --leader-model <premium|balanced> --merge profiles/light` for light arms.
  - `prompt-size/run.sh` on both texts; report the dropped reminders' static size separately.
- [ ] **Step 2:** Apply the spec's rule (quality per task on the median; cost pooled over real benches; leader calls/tokens on fake benches; ≥10 %; a tool-call gain does not count if cost rises).
- [ ] **Step 3:** Write the report `../omnis-benches/reports/prompt-profiles-step0-2026-12.md` and update the backlog row. **Stop here** if the verdict is "stop" (record why) or "change defaults for everyone" (that becomes a separate small change, not Phase B).

## Phase B — build (only if step 0 says "build profiles")

### Task 4: `prompt_profile` on models

**Files:**
- Modify: `agent/runtime_config.go` (`ModelEntry`, `RuntimeModelConfig`, `RuntimeAgentConfig`, catalogue normalisation ~785/852, leader inheritance ~962, `applyModelOverride` ~1814)
- Test: `agent/prompt_profile_test.go` (new), `server/config_models_profile_test.go` (new)

**Interfaces:**
- Produces: `ModelEntry.PromptProfile string \`json:"prompt_profile,omitempty"\``; `RuntimeAgentConfig.PromptProfile string` (resolved: `""` → `"guided"`); `func validProfileName(s string) bool`.

- [ ] **Step 1:** Tests: `TestAgentGetsModelProfile` (model `light` ⇒ agent `light`; absent ⇒ `guided`); `TestProfileFollowsLeaderInheritance` (empty `model_ref` ⇒ leader model's profile); `TestProfileFollowsSingleModelOverride`; `TestInvalidProfileNameIsWarning` (`"Light!"` ⇒ `guided` + warning); `TestModelsConfigRoundTripKeepsPromptProfile` (GET→PUT keeps the key, like `TestMCPConfigRoundTripKeepsApps`).
- [ ] **Step 2:** `go test ./agent ./server -run 'Profile' -v` → FAIL.
- [ ] **Step 3:** Implement, mirroring `Vision` at every site listed.
- [ ] **Step 4:** Tests PASS; `go test ./agent/... ./server/...` PASS.
- [ ] **Step 5:** Commit `feat(models): prompt_profile category on models`.

### Task 5: Per-profile texts

**Files:**
- Modify: `agent/prompt_overrides.go`, `agent/prompt_reach.go`, `agent/agent.go:235`, `agent/build_toolsets.go:39`, `agent/collection_plugin.go`, `agent/build_plugins.go:171-186`, `agent/turn_reminder.go`, `internal/configedit/merge.go:95`
- Test: `agent/prompt_profile_test.go`, `internal/configedit/merge_test.go`

**Interfaces:**
- Consumes: `RuntimeAgentConfig.PromptProfile` (Task 4), `optionalPart` (Task 1).
- Produces: `RuntimeSettings.PromptProfiles map[string]map[string]string`; `func promptTextFor(runtime RuntimeSettings, id, agent, def string) string` (profile → global → def); `usePrompt`/`optionalPart` call it; `func turnReminderFor(runtime RuntimeSettings, cfg RuntimeAgentConfig) string` (profile `turn_reminder.<name>` if present, else `cfg.TurnReminder`); `memoryReminderText(runtime, agent string) *string`.

- [ ] **Step 1:** Tests:
  - `TestProfilesMergeAcrossLayers`: lo `{"profiles":{"light":{"block.choice":"lo","memory.reminder":""}}}`, hi `{"profiles":{"light":{"block.choice":"hi"}}}` ⇒ `light` = `{block.choice:"hi", memory.reminder:""}`; hi `{"profiles_removed":["light"]}` ⇒ no `light`.
  - `TestProfileTextWinsForItsAgentsOnly`: `leader` on a `light` model gets the profile `block.choice`, `investigator` on a `guided` model the global/default.
  - `TestTurnReminderPerProfile`: `turn_reminder.leader: ""` drops it; `turn_reminder.coder: "X"` adds one to an agent without.
  - `TestProfileWarnings`: unknown id, `turn_reminder.nobody`, `turn_reminder.leader` inside global `prompts`, empty `block.choice` in a profile, a profile no model uses — each one warning, none fatal.
  - `TestRouterGetsNoRemindersWhateverProfile`.
  - `TestNoProfilesIsByteIdentical` = `TestPromptGoldenDefaults` still passing.
- [ ] **Step 2:** `go test ./agent ./internal/configedit -run 'Profile|TurnReminderPerProfile|RouterGetsNo' -v` → FAIL.
- [ ] **Step 3:** Add `{path: []string{"profiles"}, kind: mapColl}` to `sectionSpecs["prompt_overrides.json"]`; resolve and validate profiles in `applyPromptOverrides` (needs the resolved agents, so validate unused profiles / unknown agents after agents resolve); route every reader through `promptTextFor` with the agent name it already has; build the turn-reminder plugin from `turnReminderFor`.
- [ ] **Step 4:** All `./agent/... ./internal/configedit/...` tests PASS.
- [ ] **Step 5:** Commit `feat(prompts): per-profile scaffold texts`.

### Task 6: `/api/prompts` shows profiles; ship the light set

**Files:**
- Modify: `agent/prompt_reach.go` (`Instance.Prompts`, reach with profile), `server/prompts.go`, `config/models.json` (`premium`: `"prompt_profile": "light"`), Create: `config/prompt_overrides.json` (the `profiles.light` set from step 0), `CLAUDE.md` ("Prompt overrides" section), `web/docs` page on prompt overrides if one exists.
- Test: `server/prompts_test.go`

**Interfaces:**
- Produces: each `/api/prompts` entry gains `profiles: {<name>: {text, agents}}`.

- [ ] **Step 1:** Test `TestPromptsRouteListsProfiles`: a `light` override on `block.choice` with `leader` on a light model ⇒ entry `block.choice` has `profiles.light.agents == ["leader"]` and `agents` (guided) without `leader`.
- [ ] **Step 2:** FAIL. **Step 3:** implement; add the config files; document. **Step 4:** `make test` PASS. **Step 5:** Commit `feat(prompts): light profile for premium, /api/prompts per profile`.

### Task 7: After-build measurement

- [ ] **Step 1:** `MODEL=tiered` arms: shipped config vs the same with `config/prompt_overrides.json` removed (P-cur), 3 runs, `--nonce`; `memory_bench.py --squad System`; leader-fake benches with `--leader-model premium`; `prompt-size` with its `probe` model declaring `prompt_profile: "light"`.
- [ ] **Step 2:** Confirm the step-0 verdict holds through the real mechanism; report in `../omnis-benches/reports/`, backlog row → `shipped` (or roll back Task 6's config and record why).
