# Continuous Elapsed-Time Signal Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** An experiment switch that adds an elapsed-time line to every model call of a time-limited turn, and the Harbor arm to measure it.

**Architecture:** `timeNote` gains a `continuous` mode read from `OMNIS_TIME_SIGNAL`; the Harbor agent sets the env var from a new option.

**Tech Stack:** Go (omnis `agent/`), Python stdlib + Harbor plugin (omnis-benches `harbor/`).

**Spec:** `docs/superpowers/specs/2026-12-10-time-signal-design.md`

## Global Constraints

- Env var `OMNIS_TIME_SIGNAL`, value `continuous`; unset (or any other value) = today's behaviour, byte-identical.
- Line before half time: `[Time: N min elapsed of this run's M min limit.]` (both via `humanDuration`).
- At and past half: the existing texts unchanged.

## Review Focus

- Elapsed under two minutes renders as seconds (`humanDuration`): `[Time: 30 s elapsed of this run's 30 min limit.]`.
- A turn with no limit (`limit <= 0`) gets no line in either mode.

---

### Task 1: omnis — continuous mode of `timeNote`

**Files:** Modify `agent/budget_plugin.go`; Test `agent/time_note_test.go`; doc `CLAUDE.md` (Per-turn spend budget → time limit paragraph) and the env-var table.

**Interfaces:** Produces `timeNoteMode(left, limit time.Duration, continuous bool) string`; `timeNote(left, limit)` = `timeNoteMode(left, limit, timeSignalContinuous)` where `timeSignalContinuous` is a package var set from `os.Getenv("OMNIS_TIME_SIGNAL") == "continuous"` at init.

- [ ] Test `TestTimeNoteContinuous`: limit 30 min — `timeNoteMode(29m30s, 30m, true)` == `[Time: 30 s elapsed of this run's 30 min limit.]`; `timeNoteMode(20m, 30m, true)` == `[Time: 10 min elapsed of this run's 30 min limit.]`; `timeNoteMode(12m, 30m, true)` == `timeNoteMode(12m, 30m, false)`; `timeNoteMode(20m, 30m, false)` == ""; `timeNoteMode(x, 0, true)` == "".
- [ ] Run `go test ./agent -run TestTimeNote` → FAIL, implement, → PASS; full `go test ./agent`.
- [ ] Commit.

### Task 2: omnis-benches — Harbor arm

**Files:** Modify `harbor/omnis_harbor/agent.py` (option `time_signal: str = ""`, env `OMNIS_TIME_SIGNAL` when non-empty, recorded in the harness metadata dict), `harbor/run.sh` (`TIME_SIGNAL` → `--ak time_signal=…`, job-name suffix `-ts$TIME_SIGNAL`, doc comment), `harbor/README.md`.

- [ ] `python3 -m unittest discover -s harbor` passes; commit.

### Task 3: Measure

- [ ] Two TB4 jobs launched together (`CONCURRENCY=3` each, `OMNIS_REF` = Task 1 commit): `ts-base-tb4` and `ts-cont-tb4` (`TIME_SIGNAL=continuous`).
- [ ] Compare checks, cost, unfinished endings, trials ending on the limit (agent_s near the limit / timeout exception), reviewer calls; report in omnis-benches `reports/time-signal-2026-12.md`; backlog row 4 updated.
