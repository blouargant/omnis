# Continuous elapsed-time signal (idea 4) — design

**Intent.** Backlog idea 4 (`docs/superpowers/backlog/2026-12-09-unhobbling-harness.md`):
the Opus 5.5 guide appends elapsed / limit to every message. Today omnis says nothing
until half of the turn's time limit is spent (`timeNote`, `agent/budget_plugin.go`).
Measure whether a signal from the first call helps unattended runs finish in time.

**Goals.** A variant behind an experiment switch, measured on Harbor TB4 against the
current behaviour. **Non-goals.** No signal on turns without a time limit
(interactive sessions); no inflated limit (the guide's "budget somewhat above the time
wanted"): the real limit, as today. **Anti-goal.** Less verification for no gain —
the guide warns time pressure makes the model check less.

**Approaches.** (A) chosen: one line on every model call before half time, the current
notes unchanged after it — only the continuous presence varies. (B) rewrite all notes
as `elapsed / limit` — mixes two changes. (C) elapsed only, no limit — Harbor always
has a limit, nothing to learn.

**Design.**
- `OMNIS_TIME_SIGNAL=continuous` (unset = today's behaviour, byte-identical).
- With it, while more than half of the limit is left, `timeNote` returns
  `[Time: N min elapsed of this run's M min limit.]` (`humanDuration` for both).
  At and past half: the existing texts.
- Read once at process start (like `OMNIS_STOP_JUDGE`).
- Harbor: agent option `time_signal` (run.sh `TIME_SIGNAL=continuous`) sets the env
  var; recorded in the trial's harness metadata.

**Measure.** TB4, 4 tasks (cargo-flight-dispatch, fin-saccr-rwa, production-planning,
sound-change-cascade), k=3, Verda DeepSeek 4.1 Flash, `AGENT_TIMEOUT_MULT=0.125`.
Two jobs launched together (3 trials in parallel each), so the provider's speed is
shared: A = current notes, B = continuous. Compare checks, cost, unfinished endings,
trials ending on the time limit, reviewer/verification calls.
**Decision.** Ship (default on for limited turns) if B ends on the time limit less
often with checks not lower and cost not higher; else drop.
