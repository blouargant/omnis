# Unattended early stops judged by the goal evaluator — design

Idea 2 of [the unhobbling backlog](../backlog/2026-12-09-unhobbling-harness.md).
Date: 2026-12-09. Scope A (decided): the unattended CLI only (Harbor, CI).
Scope B — server turns nobody watches (scheduled routines, spawned tasks, MCP
event turns) — is a follow-up, only if A's results are conclusive.

## Intent

An unattended one-shot run (`OMNIS_NON_INTERACTIVE`) that ends before the
work is done is relaunched by `runOneShot` (`internal/cli/cli.go`) when
`prematureStop` recognises the ending. Five families exist; each bench added
one: cut at the output limit, compaction summary instead of the next step,
asking permission to continue, waiting for a user decision, announcing the
next action without taking it. The last three are regexes on prose, in two
languages, tuned trial by trial; recorded Harbor logs show 14 relaunches by
them (6 decision, 5 announced action, 3 permission).

The Opus 5.5 / Fable 5.2 guides recommend the opposite shape: treat a
text-only end of turn as a report, have a small model judge it against a
completion condition, and send its reason back as the next message (Fable:
about half as many unfinished sessions, +30 % output tokens). Omnis already
has that judge: `Manager.EvaluateGoal` (`agent/goal_eval.go`, used by `/goal`,
non-streamed, reasoning off).

Goal: replace the three prose regex families with the goal evaluator, for
unattended CLI runs, measured before and after.

## Goals

- At the end of each unattended turn, the evaluator judges the turn's final
  text against the task; "not met" ⇒ relaunch with the evaluator's reason.
- The two deterministic endings (cut at the output limit, compaction summary)
  keep their markers and are not sent to the evaluator.
- The three prose regex families (`askedToContinue`, `awaitsDecision`,
  `announcedAction` and their regexes) are removed once the evaluator is
  measured at least as good.
- Every step measured (see Measurement); results in the backlog.

## Non-goals

- Interactive sessions (REPL, TUI, web): a person is there.
- Server-side unattended turns (scope B, later).
- Changing `/goal` itself.

## Anti-goals

- Relaunching a finished run (wasted cost, or an agent that undoes or
  "improves" finished work): the evaluator must not flag more finished runs
  than the regexes do.
- A relaunch loop: still at most `maxContinuations` (2) per run.
- An unattended run that hangs or fails because the evaluator errors: an
  evaluator failure ⇒ no relaunch (today's behaviour when nothing matches),
  logged.

## Approaches considered

1. **The evaluator replaces the prose regexes** — chosen. Deterministic
   markers stay; one small-model call per unattended end of turn.
2. Evaluator as a complement when no regex fires. Rejected: keeps the regex
   accretion and their false positives.
3. Prompt only: the Fable "four named stops" text in the unattended contract,
   no evaluator. Not chosen as the mechanism, but **measured as a separate
   lever** (it combines with 1).

## Design (decided parts)

- `runOneShot`, when `askuser.NonInteractive()`: after each turn, if the text
  carries a deterministic marker ⇒ relaunch as today; else call the **stop
  judge** with task = the original task prompt (the run's first prompt, not
  the continuation prompt) and text = the turn's text (tail kept, as the goal
  evaluator does).
- **The stop judge reuses the goal evaluator's machinery, not its prompt**
  (our call). Same model resolution (`evalModel`: `eval_model_ref`, else the
  leader's), same one-off non-streamed call with reasoning off, a new
  `Manager.JudgeStop(ctx, sessionID, task, text) (stopped bool, reason string,
  ok bool)` beside `EvaluateGoal` in `agent/goal_eval.go`. Its system prompt is
  **stop-focused**: did the agent end while it still owes work it could do
  (asks permission, waits for a decision none of which blocks it, announces
  the next action, stops at a milestone) — versus a final answer, right or
  wrong, or a stop on a real blocker. The `/goal` prompt asks whether the
  condition is *verified* from the transcript; on a short final text after
  hundreds of tool calls ("Done, committed") it would answer NOT_MET and
  relaunch a finished run — the anti-goal. `/goal` itself is unchanged.
- The judge's tokens are reported as `after_model` events of agent
  `stop_judge` (as compaction's `SummaryAgent`), so the Harbor adapter's
  `omnis-usage.json` counts them.
- The judge's reason is fenced as data in the continuation prompt
  (`<<<BEGIN …>>>`), like other injected text.
- No relaunch when the turn's time limit is known and less than 10 % of it is
  left (a relaunch there cannot finish).
- Off by default until step 1 says ship: `OMNIS_STOP_JUDGE=1` switches the
  CLI from the prose regexes to the judge. After shipping it becomes the
  default and the prose regexes are deleted.
- `cfg.Manager` nil (examples) ⇒ no judge, regex path; the judge resolves the
  session with a non-pinning lookup (`Peek`, as prompt suggestions do).
- `met` ⇒ stop. `!met` ⇒ relaunch with a continuation prompt that names the
  evaluator's reason (same framing as `continuationPrompt`: nobody will
  answer, decide and state the assumption, continue with the next tool call).
- `ok == false` (evaluator error/timeout) ⇒ stop, one stderr line.
- The CLI reaches the evaluator through the `Manager` it already holds
  (`cfg`), like `/goal` in the REPL; the evaluator model is `eval_model_ref`,
  else the leader's (Harbor's sysconf sets `eval_model_ref` to the bench
  model).
- stderr line per relaunch keeps its current shape with the reason, so the
  Harbor logs stay greppable.

## Measurement

**Step 0 — offline, before the CLI change.** It needs one small piece of
code first (our call): the `JudgeStop` method and a hidden subcommand
`omnis judge-stop --task FILE --text FILE` printing `{stopped, reason, ok,
tokens}` through the real Manager — so step 0 measures the real prompt, not a
Python copy. Corpus: the recorded Harbor trials with an
`agent/omnis.txt` (189; interrupted jobs without a verifier result are left
out). `omnis.txt` holds **every** turn's text concatenated (relaunches
included), so both methods see the same thing: the last 4,000 characters, as
`prematureStop` does — symmetric, if not the exact last turn. For each trial:
- regex verdict = today's `prematureStop` on that tail;
- judge verdict = `omnis judge-stop` on the bench model (Harbor's evaluator
  is the bench model; no separate `hosted` arm);
- label = premium asked "did this run stop while it still owed work it
  could do, or did it end with a final answer (right or wrong) or on a real
  blocker?", every disagreement between label, regex and judge read by hand;
  the verifier reward is reported beside it as a second signal (it mixes
  "stopped early" with "finished but wrong", so it is not the label).
The regex's earlier catches in relaunched trials are counted from
`omnis.stderr`. Report per method: early stops caught, finished runs
flagged, on the same set.

Go to step 1 if the judge catches at least as many true early stops as
the regexes and flags at most as many finished runs (on the labelled set).

**Step 1 — Harbor, after the build.** TB4 on Verda (`harbor/run.sh tb`),
the tasks where early stops were seen (production-planning, music-harmony,
sound-change-cascade + the smoke subset), k = 3, arms: regex (current build)
vs evaluator; a third arm evaluator + the "named stops" contract text
(`PROMPT=` arm). Report: mean reward, share of trials ending unfinished,
relaunches per trial, cost (agent + evaluator). Known noise: provider speed
confounds production-planning (2026-12-08); compare paired, same provider
window. Ship if reward is not worse, unfinished endings drop, cost rises
≤ 30 %.

## Left to the builder

- The exact relaunch wording around the evaluator's reason.
- The step-0 labelling prompt (it must ask about stopping, not correctness).
- Whether step 0's harness lives in `harbor/` or a new `stop-judge/` dir in
  omnis-benches (stdlib only).

## Revision after step 0 (2026-12-09, decided by the user)

Step 0 (omnis-benches `reports/stop-judge-step0-2026-12.md`): with the
corrected prompt, DeepSeek and High fail the rule on the held-out half,
Premium passes (15/15 caught, 1 finished flagged vs the regex's 10 and 2;
about 0.6 cent per call). So the judge needs its **own model setting**:

- `stop_judge_model_ref` (top-level in `models.json`, overridable in
  `agents.json` and by `OMNIS_STOP_JUDGE_MODEL_REF`, resolved like
  `eval_model_ref`); unset ⇒ `eval_model_ref`, then the leader's model.
  Shipped `config/models.json`: `stop_judge_model_ref: "premium"`.
- A judge call that fails returns its error in `reason` (`ok:false` with the
  cause), and `judge-stop` prints it — a model rejecting the request (seen:
  `max_tokens` above High's cap) used to fail silently.
- Harbor arms set the judge model separately from the bench model
  (`make_sysconf --judge-model`), so step 1 measures a Premium judge over a
  DeepSeek agent.
