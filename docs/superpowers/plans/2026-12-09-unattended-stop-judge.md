# Unattended stop judge Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace the three prose-regex early-stop detectors of unattended CLI runs with a small-model stop judge, measured offline first, then on Harbor.

**Architecture:** `Manager.JudgeStop` (agent/stop_judge.go) reuses the goal evaluator's model resolution and one-off call with a stop-focused prompt. A hidden `omnis judge-stop` subcommand exposes it (and today's regex verdict) for offline replay. `runOneShot` uses it under `OMNIS_STOP_JUDGE=1`.

**Tech Stack:** Go (omnis), Python stdlib (omnis-benches).

**Spec:** `docs/superpowers/specs/2026-12-09-unattended-stop-judge-design.md`

## Global Constraints

- Interactive surfaces (REPL, TUI, web) unchanged; `/goal` and `EvaluateGoal` unchanged.
- Deterministic markers keep their path, never sent to the judge: `llm.TruncationNoticePrefix` in the tail; compaction summary (`</summary>` suffix, or `<analysis>` + `<summary>`).
- At most `maxContinuations` (2) relaunches per run.
- Judge error/timeout (`ok == false`) ⇒ no relaunch, one stderr line.
- Judge reason fenced as data in the continuation prompt (`<<<BEGIN JUDGE REASON>>>` / `<<<END JUDGE REASON>>>`, markers inside neutralised).
- No relaunch when the turn's time limit is known and less than 10 % of it is left.
- `OMNIS_STOP_JUDGE=1` switches to the judge; default off until step 1 ships.
- Judge tokens reported as `after_model` events of agent `stop_judge`.
- Judge lookup never pins a generation (`Manager.Peek`, then `Current()`).
- Benches: stdlib only, credentials from the omnis-benches root `.env`.

## Review Focus

- A finished run whose final text is a one-liner ("Done, committed") — the judge must say not stopped.
- A run ending on a real blocker (missing credential, file marked do-not-touch) — not a stop to relaunch.
- A final text in French — the judge prompt must not depend on English phrasing.
- A run that hits the evaluator timeout — the CLI exits normally after one stderr line.
- `cfg.Manager == nil` with `OMNIS_STOP_JUDGE=1` — falls back to the regex path, no panic.

---

## Phase A — step 0 (gate)

### Task 1: `Manager.JudgeStop`

**Files:**
- Create: `agent/stop_judge.go`, `agent/stop_judge_test.go`
- Modify: `agent/goal_eval.go` only if a helper must be shared (no behaviour change)

**Interfaces:**
- Produces: `func (m *Manager) JudgeStop(ctx context.Context, sessionID, task, text string) (stopped bool, reason string, ok bool)`; `const StopJudgeAgent = "stop_judge"`; `func buildStopJudgeRequest(task, text string) *model.LLMRequest`; `func parseStopVerdict(out string) (stopped bool, reason string)`.

- [ ] **Step 1: Failing tests** (fake `model.LLM`, as `goal_eval_test.go` does):
  - `TestParseStopVerdict`: `"STOPPED: asked to continue"` ⇒ `(true, "asked to continue")`; `"FINISHED: final answer given"` ⇒ `(false, …)`; garbage ⇒ `(false, "")`.
  - `TestStopJudgeRequestHasNoReasoning`: `ThinkingBudget == 0`; the user content holds the task and the text tail (cap `goalTranscriptCap`, tail kept).
  - `TestStopJudgePromptCoversStopsAndBlockers`: system prompt names asking permission, waiting on a non-blocking decision, announcing the next action, stopping at a milestone as STOPPED; a final answer right or wrong, and a stop on a real blocker, as FINISHED; says the text may be in any language and judge only whether work it could still do remains.
  - `TestJudgeStopEmitsUsage`: a fake model returning usage ⇒ one `after_model` event with `agent == "stop_judge"` on the Manager's bus.
  - `TestJudgeStopDoesNotPin`: session unknown ⇒ uses `Current()`, refcounts unchanged.
- [ ] **Step 2:** `go test ./agent -run 'Stop' -v` → FAIL.
- [ ] **Step 3:** Implement. Reply format: one line `STOPPED: <reason>` or `FINISHED: <reason>`. Reuse `evalModel`; emit usage like `compress.emitSummaryUsage`.
- [ ] **Step 4:** `go test ./agent/...` PASS, golden prompts untouched.
- [ ] **Step 5:** Commit `feat(agent): stop judge for unattended runs`.

### Task 2: `omnis judge-stop` subcommand

**Files:**
- Create: `judge_stop_cmd.go`, `judge_stop_cmd_test.go`
- Modify: `main.go` (subcommand switch, hidden from help), `internal/cli/cli.go` (export `PrematureStop` = today's `prematureStop`, unchanged behaviour)

**Interfaces:**
- Consumes: `Manager.JudgeStop` (Task 1).
- Produces: `omnis judge-stop --task FILE --text FILE` prints one JSON line `{"regex": "<prematureStop reason or empty>", "stopped": bool, "reason": string, "ok": bool, "prompt_tokens": int, "output_tokens": int}`; text is cut to its last 4000 bytes before both verdicts (as `prematureStop`).
- [ ] **Step 1:** Test the arg parsing and JSON shape with a fake judge function (`judgeStopFunc` seam); a missing file ⇒ non-zero exit with a message.
- [ ] **Step 2:** FAIL. **Step 3:** implement (builds infrastructure + manager like `runEmbedTest`/`runReindexDocs`). **Step 4:** `go test ./... ` PASS. **Step 5:** Commit `feat(cli): hidden judge-stop subcommand for offline replay`.

### Task 3: Step-0 replay harness (omnis-benches)

**Files:**
- Create: `../omnis-benches/stop-judge/replay.py`, `../omnis-benches/stop-judge/test_replay.py`, `../omnis-benches/stop-judge/README.md`

**Interfaces:**
- Consumes: `omnis judge-stop` (Task 2) via `--omnis BIN` + `OMNIS_SYSTEM_CONFIG_DIR` (a Harbor sysconf from `harbor/make_sysconf.py`, so the judge runs on the bench model).
- Produces: `replay.py collect` → `out/corpus.jsonl` (per trial: job, trial, task, `instruction.md`, last 4000 bytes of `agent/omnis.txt`, reward, regex relaunch count from `agent/omnis.stderr`); `replay.py judge` → adds `regex`, `stopped`, `reason`, `ok`; `replay.py label` → adds `label` from premium (gateway, OpenAI-compatible, `.env`) with the question in the spec; `replay.py report` → `out/report.md` (per method: early stops caught, finished runs flagged, agreement table, reward beside, list of disagreements to read).
- [ ] **Step 1:** Tests on a 3-trial fixture dir (finished, asked-permission, blocker): collect fields, regex-count parsing, report counts. **Step 2:** FAIL. **Step 3:** implement (skip trials without `omnis.txt` or verifier result). **Step 4:** `python3 -m unittest discover -s stop-judge` PASS. **Step 5:** Commit `feat(stop-judge): offline replay of Harbor trial endings`.

### Task 4: Run step 0 and decide

- [ ] **Step 1:** collect → judge → label on the 189 trials; read every disagreement by hand, record the hand verdict.
- [ ] **Step 2:** Rule (spec): go if the judge catches ≥ the regexes' true early stops and flags ≤ their finished runs.
- [ ] **Step 3:** Report `../omnis-benches/reports/stop-judge-step0-2026-12.md`, backlog row. Stop here on "no".

## Phase B — CLI + Harbor (only on go)

### Task 4c: Dedicated judge model + visible judge errors

**Files:**
- Modify: `agent/stop_judge.go`, `agent/runtime_config.go` (resolve `StopJudgeModelRef` like `EvalModelRef`: models.json → agents.json → `OMNIS_STOP_JUDGE_MODEL_REF`), `config/models.json` (`"stop_judge_model_ref": "premium"`), `judge_stop_cmd.go` (print the error), `server/config.go` only if the models/agents GET/PUT drops unknown top-level keys, CLAUDE.md (models.json row + env table), tests beside each.

**Interfaces:**
- Produces: `RuntimeSettings.StopJudgeModelRef string`; `Manager.stopJudgeModel(ctx, inst) (model.LLM, error)` = stop_judge_model_ref, else `evalModel`; `JudgeStop` returns `ok=false` with `reason` = the error text on any model/build error.
- [ ] **Step 1:** Tests: ref resolution order (env > agents.json > models.json > eval_model_ref > leader); an unknown ref falls back to eval with a config warning; a fake model returning an error ⇒ `ok=false`, `reason` contains it; `judge-stop` JSON carries it; models.json round-trip keeps the key. **Step 2:** FAIL. **Step 3:** implement. **Step 4:** `go test ./...` PASS. **Step 5:** Commit `feat(agent): dedicated stop-judge model, visible judge errors`.

### Task 5: CLI uses the judge

**Files:**
- Modify: `internal/cli/cli.go` (`runOneShot`, `continuationPrompt`), Test: `internal/cli/continue_test.go`

**Interfaces:**
- Consumes: `Manager.JudgeStop`; `budget.Store.TimeLeft(sid) (left, limit time.Duration, ok bool)`.
- Produces: `func stopJudgeEnabled() bool` (env `OMNIS_STOP_JUDGE` in 1/true/yes/on); `func judgedContinuationPrompt(reason string) string`.
- [ ] **Step 1:** Tests with a `judgeStop` seam on `Config` (nil ⇒ Manager): judge says STOPPED ⇒ one relaunch whose prompt contains the fenced reason; FINISHED ⇒ none; `ok=false` ⇒ none + stderr line; truncation marker ⇒ relaunch without calling the judge; 2-relaunch cap; <10 % time left ⇒ none; env off ⇒ today's regex path unchanged; Manager nil + env on ⇒ regex path; condition passed to the judge is the first prompt on every iteration.
- [ ] **Step 2:** FAIL. **Step 3:** implement; stderr line `omnis: the turn stopped before finishing (<reason>); continuing`. **Step 4:** `go test ./internal/cli/... ./...` PASS. **Step 5:** Commit `feat(cli): judge unattended early stops (OMNIS_STOP_JUDGE)`.

### Task 6: Harbor arms

**Files:**
- Modify: `../omnis-benches/harbor/omnis_harbor/agent.py` (pass `OMNIS_STOP_JUDGE` when the run sets `STOP_JUDGE=1`), `../omnis-benches/harbor/make_sysconf.py` (`--judge-model ID` [+ `--judge-max-output-tokens`] adds a `judge` model entry on the same provider and sets `stop_judge_model_ref: judge`; run.sh `JUDGE_MODEL=`), `../omnis-benches/harbor/run.sh` (document `STOP_JUDGE=1`), `../omnis-benches/harbor/make_sysconf.py` (`PROMPT_ARMS` gains `stops`: `contract.root` + the Fable named-stops paragraph), tests in `harbor/test_harbor_adapter.py`.
- [ ] **Step 1:** Tests: env passed only when set; `stops` arm writes `prompt_overrides.json` whose `contract.root` ends with the named-stops text. **Step 2:** FAIL. **Step 3:** implement. **Step 4:** `python3 -m unittest discover -s harbor` PASS. **Step 5:** Commit `feat(harbor): stop-judge and named-stops arms`.

### Task 7: Run step 1, decide, ship or roll back

- [ ] **Step 1:** TB4 Verda, k=3, tasks production-planning, music-harmony, sound-change-cascade + smoke subset; arms regex / judge / judge+stops, same provider window. Report reward, unfinished endings, relaunches per trial, cost incl. `stop_judge`.
- [ ] **Step 2:** Ship if reward not worse, unfinished endings drop, cost ≤ +30 %: make the judge the default (env becomes an opt-out), delete `askedToContinue`/`awaitsDecision`/`announcedAction` + regexes and their tests, update CLAUDE.md ("Unattended turns that stop half-way") and the backlog (idea 2 shipped; scope B opened as its follow-up). Else keep env default off, record why.
- [ ] **Step 3:** Report appended to `../omnis-benches/reports/stop-judge-step0-2026-12.md`.
