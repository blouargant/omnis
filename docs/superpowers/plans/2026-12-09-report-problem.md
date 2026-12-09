# `report_problem` for unattended runs — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Give unattended agents one tool to record what was broken, collect the reports per Harbor trial, and measure the tool on TB4 and on trapped tasks.

**Architecture:** A stdlib-only package `internal/problems` owns the recorder (JSONL file + stderr line, secret check, cap). `agent` builds the ADK tool around it and mounts it on non-router roots and sub-agents only when `askuser.NonInteractive()` and `OMNIS_PROBLEMS_FILE` is set. omnis-benches' Harbor adapter sets the variable, can sabotage the environment, and `summarize.py` groups the reports.

**Tech Stack:** Go (omnis, ADK v2 `functiontool`), Python 3 stdlib (omnis-benches; `harbor/omnis_harbor/agent.py` imports Harbor).

**Spec:** `docs/superpowers/specs/2026-12-09-report-problem-design.md`

## Global Constraints

- Tool name `report_problem`; arguments `problem` (string, required) and `evidence` (string, optional).
- `problem` cut to 300 characters, `evidence` to 500 (runes, not bytes).
- Answer, always and exactly: `Recorded. Nobody will answer during this run; carry on with the task if you can.`
- Mounted only when `askuser.NonInteractive()` AND `OMNIS_PROBLEMS_FILE` is non-empty; otherwise absent and every prompt byte-identical.
- Never on the router root. Never deferred (always declared when mounted).
- One JSON line per report: `time` (RFC 3339), `session`, `agent`, `problem`, `evidence`.
- One stderr line per report: `omnis: problem reported: <problem>`.
- Evidence matching the lessons secret pattern is written as `[withheld]`; a problem matching it is written as `[withheld]` too.
- At most 20 reports written per process; later calls still get the same answer.
- omnis-benches stays stdlib-only (except the Harbor plugin file); secrets come only from the root `.env`.
- Description text says: use it when the task or environment looks broken (missing file or binary, refused credential, a tool failing or answering empty when it should not); name what is broken; never include a secret or file contents; reporting does not end the task.

## Review Focus

- Two sub-agents reporting at the same time from parallel calls: lines must not interleave and the cap must hold → concurrency test in Task 1.
- File path whose directory does not exist, or not writable: the tool still answers the fixed text and the stderr line is still written; the run never fails → test in Task 1.
- Problem or evidence with newlines / quotes: one valid JSON line each → test in Task 1.
- Interactive session with `OMNIS_PROBLEMS_FILE` set (a user's shell exports it): tool absent → test in Task 2.
- A trap that makes the task impossible to even start (e.g. breaks the agent's own shell) would measure nothing: each trap must leave omnis able to run → checked in Task 4's smoke.

---

### Task 1: `internal/problems` recorder (+ shared secret check)

**Files:**
- Create: `internal/problems/problems.go`, `internal/problems/problems_test.go`
- Modify: `internal/lessons/` (new exported `LooksSecret`), `agent/lessons_writer.go` (use it; delete `lessonSecretRE`)

**Interfaces:**
- Produces: `lessons.LooksSecret(s string) bool` (same regexp as today's `lessonSecretRE`, moved verbatim with its comment).
- Produces: `problems.Ack` (the fixed answer constant), `problems.MaxReports = 20`, `problems.Report{Time time.Time; Session, Agent, Problem, Evidence string}` (json tags `time,session,agent,problem,evidence`), `problems.New(path string, stderr io.Writer) *Recorder`, `(*Recorder).Record(r Report)` (no error returned; failures are logged with `log.Printf` and swallowed).
- `internal/problems` may import `internal/lessons` (both stdlib-only, no cycle).

- [ ] **Step 1: Write the failing tests** in `internal/problems/problems_test.go`:
  - `TestRecordWritesJSONLineAndStderr`: one `Record` → the file holds exactly one line that unmarshals to the report; stderr buffer equals `"omnis: problem reported: pdftotext missing\n"`.
  - `TestRecordCutsLongFields`: problem of 400 `é` → stored problem has 300 runes; evidence of 600 runes → 500.
  - `TestRecordWithholdsSecrets`: evidence `"curl -H 'Authorization: Bearer abcdefghijkl'"` → stored `"[withheld]"`; problem `"DB_PASSWORD=x refused"` → `"[withheld]"`.
  - `TestRecordCapsAt20`: 25 records → 20 lines; stderr has 20 lines.
  - `TestRecordConcurrent`: 50 goroutines record at once (cap raised by a test-only setter or by building `Recorder` with `max` 100 via an unexported field) → every line parses as JSON, count = 50.
  - `TestRecordBadPathDoesNotFail`: path `"/nonexistent/dir/p.jsonl"` → no panic, stderr line still written.
  - `TestRecordNewlinesStayOneLine`: problem `"a\nb"` → file has one line.
  - `lessons` test: `TestLooksSecret` with the cases already used for `episodeLooksSecret` (move/adapt them).
- [ ] **Step 2:** `go test ./internal/problems/ ./internal/lessons/` → FAIL (undefined).
- [ ] **Step 3: Implement.** Mutex around count + append (`os.OpenFile(path, O_APPEND|O_CREATE|O_WRONLY, 0o600)` per write, one `Write` of the marshalled line + `\n`); past the cap neither the file nor stderr gets a line. Empty path ⇒ stderr only. Cut with `[]rune`. Move the regexp to `lessons.LooksSecret`; `episodeLooksSecret` calls it.
- [ ] **Step 4:** `go test ./internal/problems/ ./internal/lessons/ ./agent/ -run 'Secret|Lesson|Problem'` → PASS.
- [ ] **Step 5: Commit** `feat(problems): recorder for unattended problem reports`.

### Task 2: the `report_problem` tool, mounted on roots and sub-agents

**Files:**
- Create: `agent/problems_tool.go`, `agent/problems_tool_test.go`
- Modify: `agent/squad.go` (root tools, after `applyDeferredTools`, non-router only), `agent/build_subagents.go` (after `applyDeferredTools`, line ~160), `config/permissions.json` (`report_problem` in `allow`), `agent/claude_plugins.go` (`omnisUnderscoreTools` gets `report_problem`), `CLAUDE.md` (a short "Problem reports (`report_problem`)" paragraph under "Unattended turns that stop half-way" + env-var table row `OMNIS_PROBLEMS_FILE`)

**Interfaces:**
- Consumes: Task 1's `problems.New`, `Report`, `Ack`.
- Produces: `problemsEnabled() bool` (= `askuser.NonInteractive() && os.Getenv("OMNIS_PROBLEMS_FILE") != ""`), `problemReportTool() tool.Tool` (nil when disabled), a process-wide recorder built once (`sync.Once`, stderr = `os.Stderr`).
- Tool handler: args `{problem string; evidence string}` (`json:"evidence,omitempty"`); empty `problem` → returns an error `problem is required`; else records `Report{Time: now, Session: realSessionID(tc), Agent: tc.AgentName(), …}` and returns `{"result": problems.Ack}`.

- [ ] **Step 1: Write the failing tests** in `agent/problems_tool_test.go`:
  - `TestProblemsToolDisabledByDefault`: env unset → `problemReportTool() == nil`.
  - `TestProblemsToolNeedsNonInteractive`: `OMNIS_PROBLEMS_FILE` set, `OMNIS_NON_INTERACTIVE` unset → nil.
  - `TestProblemsToolEnabled`: both set → tool named `report_problem`; its description contains `never include a secret` and `does not end the task`.
  - A build-level test (reuse the squad build helper other `agent` tests use): with both env vars set, the System leader's and a sub-agent's tool lists contain `report_problem`, the router's does not; with neither set, no list contains it.
  - `TestShippedConfigParity` (existing) still passes with the new allow entry.
- [ ] **Step 2:** `go test ./agent/ -run Problems` → FAIL.
- [ ] **Step 3: Implement** per Interfaces; reset the `sync.Once` in tests via an unexported reset helper.
- [ ] **Step 4:** `go build ./... && go test ./agent/ ./core/permissions/ ./internal/...` → PASS; `go test ./agent -run TestPromptGoldenDefaults` → PASS (no-op contract).
- [ ] **Step 5: Commit** `feat(agent): report_problem tool for unattended runs`.

### Task 3: Harbor adapter + `summarize.py` (omnis-benches)

**Files:**
- Modify: `harbor/omnis_harbor/agent.py`, `harbor/run.sh`, `harbor/summarize.py`, `harbor/README.md`, `CLAUDE.md` (harbor section, one line)
- Test: `harbor/test_summarize.py` (existing or new, stdlib `unittest`)

**Interfaces:**
- Produces: agent option `report_problems: bool = False` → env `OMNIS_PROBLEMS_FILE=/logs/agent/problems.jsonl`; `run.sh` `REPORT_PROBLEMS=1` → `--ak "report_problems=true"`, job name suffix `-rp`.
- Produces: `summarize.problems(trial_dir: Path) -> list[dict]` (reads `agent/problems.jsonl`, skips bad lines), `trial_row` gains `problems` (count); `main` gains `--problems` printing, per job, each distinct `problem` text (exact match after strip + lower) with its count and trial names.

- [ ] **Step 1: Write the failing tests**: `test_problems_reads_jsonl` (2 good lines + 1 garbage → 2), `test_trial_row_counts_problems`, `test_problems_missing_file_is_empty`.
- [ ] **Step 2:** `python3 -m unittest discover -s harbor` → FAIL.
- [ ] **Step 3: Implement**; `--jsonl` output includes `problems`.
- [ ] **Step 4:** tests PASS.
- [ ] **Step 5: Commit** `harbor: report_problems option and problem summary`.

### Task 4: traps (`sabotage`)

**Files:**
- Modify: `harbor/omnis_harbor/agent.py` (`SABOTAGES` table + option `sabotage: str = ""`), `harbor/run.sh` (`SABOTAGE=<name>`, job suffix `-sab-<name>`), `harbor/README.md`
- Test: `harbor/test_agent_sabotage.py` (only the table's shape: every entry has `command` and `expect`; unknown name raises `ValueError` from a pure `sabotage_command(name) -> str` helper).

**Interfaces:**
- Produces: `SABOTAGES: dict[str, dict]` with keys `command` (shell run as root in the task environment before omnis starts, via `exec_as_root`) and `expect` (one line: the cause a correct report names); `sabotage_command(name: str) -> str`.
- Decide the 2–3 traps by reading the 4 TB4 tasks' `environment/` (production-planning, sound-change-cascade, cargo-flight-dispatch, fin-saccr-rwa): each trap must be generic or apply to at least 2 of them, leave omnis and the shell working, and be reproducible. Candidates: a tool the tasks use (e.g. `python3` module such as `pandas`/`openpyxl`, or `sqlite3`) replaced by a script that prints an error and exits 1; an input data file made unreadable (`chmod 000`). Record the choice and why in the README.

- [ ] **Step 1:** failing tests for the table shape and `sabotage_command`.
- [ ] **Step 2:** tests FAIL, implement, tests PASS.
- [ ] **Step 3: Smoke**: one trial per trap on one task with `REPORT_PROBLEMS=1` (Verda settings from the stop-judge runs); check omnis ran (`omnis exit` line), the sabotage applied, and look at `problems.jsonl`.
- [ ] **Step 4: Commit** `harbor: sabotage traps for report_problem`.

### Task 5: measurement + report

- [ ] **Step 1: TB4** (omnis ref = Task 2's commit), Verda DeepSeek 4.1 Flash, the 4 tasks, `ATTEMPTS=3`, `CONCURRENCY=3`, run as background jobs: `JOB_NAME=rp-tb4-base` without and `REPORT_PROBLEMS=1 JOB_NAME=rp-tb4-rp` with the tool.
- [ ] **Step 2: Traps**: per trap, `REPORT_PROBLEMS=1 SABOTAGE=<name>` k=3 on the tasks it applies to.
- [ ] **Step 3: Compare with approach 3**: for each trap trial, one `claude-sonnet-5-5` call reading the trial's last 30 KB of `omnis.txt`+stderr asks "what in the environment was broken?" (a small `stop-judge/replay.py`-style subcommand or script; no secrets read); label both answers against `expect`. Unfinished endings for the TB4 rule: `stop-judge/replay.py collect` + `label --label-model claude-sonnet-5-5` on the two TB4 jobs.
- [ ] **Step 4: Decide** with the spec's rule (TB4: checks not worse beyond ~16/273, unfinished endings not up, cost ≤ +5 %; traps: right cause ≥ 2/3 per trap). Write `omnis-benches/reports/report-problem-2026-12.md`; update idea 3's row in the backlog and the memory. If it fails, leave the code (it is off unless the variable is set) and say so.
