# GEPA tool: testing Rayo's Twin2Harness ideas — design

Date: 2026-12-20. Code lives in `omnis-benches` (`gepa/`, `squad-bench/`, `harbor/`);
this document sits next to the original GEPA design
(`2026-11-23-gepa-prompt-evolution-design.md`).

## Intent

Rayo's Twin2Harness v2 (https://www.rayo.com/blog/twin2harness-v2/) lifts
Haiku 5.5 from 58 % to 91 % on adherence-bench by editing only the harness:
narrow rules distilled from failed runs, tasks synthesised to target the
decisions agents get wrong, keep-or-revert on repeats, a human confirming each
cause, and a replayed "twin" of each system.

Our GEPA tool (`omnis-benches/gepa`) does the same job generically, and its only
run was not adopted. The subject of this study is **the tool, not an agent**: do
Rayo's ideas, added as features of the tool, make it find held-out improvements
more often, or more cheaply, on harnesses it was not tuned for? We want to know
what each idea is worth before integrating any of it for good.

## Goals

- Add Rayo's five ideas to the GEPA tool as switchable features (one flag each),
  so each can be measured against the tool without it.
- Measure each feature, in order, on our own suites (phase B), then run the
  frozen tool once on an external benchmark it never saw (phase A).
- Decide, per feature, keep / drop / undecided, with the numbers.

## Non-goals

- Improving one particular agent. A patch the tool produces is a side effect; it
  is reported, never applied to omnis by this work.
- Changing omnis's Go code. If a feature needs an omnis change (e.g. recording
  tool responses), it is listed as a finding, not built here.
- Reproducing Rayo's 91 %.

## Anti-goals (failure even if it "works")

- The tool improves only on our suites: phase A exists to catch this, with the
  tool frozen before phase A starts.
- Gains inside run-to-run noise reported as gains. Every comparison uses the
  existing held-out verdict (bootstrap 90 % interval) and repeats.
- Proposals that learn the bench (scenario names, expected answers): the
  existing guards stay on in every arm.

## Constraints

- Agent under test: **DeepSeek 4.1 Flash on Verda** (`deepseek-4-1-flash-1017`,
  `https://inference.verda.com/v1`, key `VERDA_KEY` in the root `.env`). At most
  6 concurrent calls to Verda.
- Reflection / proposal model: `premium` (Sonnet 5.5) as today — *my call*: the
  proposer is the part Rayo does with an engineer + coding agent, so it gets the
  strong model; it is the same in every arm.
- Stdlib only, except `gepa/` (its venv) and the Harbor plugin, as today.
- Credentials only through the root `.env`.
- Every step measured, baseline first (the user's standing rule).
- **Budget**: $150 for phase 0 + phase B together; phase A gets $100, confirmed
  with the user before it starts (decided by the user).
- Bench jobs launched visibly (`run_in_background`), not detached.
- Nothing in `gepa/out/` or a patch is applied to omnis automatically.

## Approaches considered

- **A. adherence-bench only** (Decagon, MIT, runs on Harbor; 100 tasks, 5
  companies; train on 3, verdict on 2). External and comparable to Rayo, but the
  heaviest integration (multi-turn customer simulator, company MCP tools,
  simulator + judge cost) and slow feedback.
- **B. Our own suites only**, chosen where DeepSeek fails often. Integrated
  already, cheap and fast; but few tasks, written by us — risk of tuning the
  tool to them.
- **C. B then A** — **chosen by the user.** Build and tune the features on B
  with fast feedback, freeze the tool, then one confirmation run on A, which
  answers whether the tool works on ground it never saw.

## Measuring the tool

A **tool run** = one `optimize.py run` on one (agent, components) target with a
fixed budget. Its outcome: held-out verdict (adopt or not), held-out gain in
points per model, dollars spent, model calls. A tool run is itself random, so
each arm runs **twice per target**; an arm is better when it wins on adopt rate
and gain without costing more than 1.5× (*my call*, to be read with the numbers,
not as a hard gate).

**Verdict model** (*my call*): the held-out verdict runs on DeepSeek-Verda only.
A winning candidate is also run once on `premium` for information; that row does
not decide adoption (the only past run was refused on its `premium` row alone).

**Decision rule per feature** (*my call*): primary measure is the mean held-out
gain (points) over the arm's runs, with adopt rate alongside. A feature is
**kept** when it adds at least 5 points over the previous arm on both targets
without exceeding the cost guide; **dropped** when it adds nothing or loses on
both; **undecided** otherwise. Dropped and undecided features are switched off
for the following arms; undecided ones are listed as such, not re-run.

Arms are cumulative, in the order below: `vanilla` (today's tool), `+flips`,
`+synth`, `+rule`, `+diagnose`, `+replay`. A feature that does not help is
switched off for the following arms.

## The features

1. **Flip targeting** (`--target-flips`). Before the search, run the seed k=5
   on the train tasks; minibatches draw only from tasks with 0 < pass rate < 1
   (always-passed and never-passed tasks carry no signal). Report the flip set.
   The k=5 seed runs are charged to the tool run's ledger.
2. **Task synthesis + discrimination filter** (`gepa/synth.py`). From the
   failures of the seed, the proposal model writes candidate tasks in three
   versions (rule applies / does not apply / edge case) in squad-bench format
   (fake scripts included). A synthesised task is kept only if (a) it shares no
   long phrase with any held-out task (n-gram check), and (b) over k=5 seed runs
   it both passes and fails (*my call*: the earlier "known-good text" clause is
   dropped, nothing defines such a text). Kept tasks join the train set only,
   never val or held-out. Synthesised tasks are fake-scripted squad-bench tasks,
   so they serve fake-sub-agent targets only; in phase A the feature is ported to
   the adherence-bench task format only if it was kept in phase B.
3. **Rule mode** (`--mode rule`). Instead of rewriting the component, the
   proposer adds (or narrows, or removes) **one** rule: one sentence, with its
   condition and the policy or failure it comes from. Accepted only if the tasks
   it targets improve and nothing regresses on GEPA's minibatch and the val set
   (keep-or-revert; *my call*: no full re-run of every train task, so rule mode
   stays inside GEPA's loop and at the same budget as the other arms). The length
   guard becomes "+1 rule".
4. **Diagnosis with confirmation** (`gepa/diagnose.py`). For each failed record,
   a model finds the first wrong step in the transcript and states the cause;
   a reviewer confirms or rejects it before it reaches the proposer. Reviewer
   (*my call*): an in-loop model call on a model other than the proposer, Kimi
   K3.1 Pro on Verda, so the run stays unattended and the check is independent;
   an offline mode writes the causes to a file for the user to review instead.
   Only confirmed causes feed the proposal.
5. **Tool replay** (`squad-bench` record/replay). Record the tool responses of a
   real-squad run (web, MCP, Bash reads) and replay them for later evaluations,
   so external systems add no variance. First check what can be done from
   squad-bench alone (sub-agent tools are already scriptable); a need for omnis
   support is reported as a finding.

## Phase 0 — find headroom (before any feature)

Run DeepSeek-Verda as the leader on the candidate suites (System, Kubernetes,
Coding leaders on fake sub-agents; `tasks-leader-real.json`), k=5. In-target TB4
tasks (excluding music-harmony) are run as a headroom probe only: GEPA cannot
evaluate candidates through Harbor, and that adapter is built in phase A only
(*my call*). Keep targets whose seed score sits between 0.3 and 0.85 and that
have at least 3 flip tasks.

Held-out sets (*my call*): `k8s_leader` and `coder` have none today, so I write
at least 8 held-out tasks for each, and enlarge the System leader's held-out set
(9 tasks, its seed already near the ceiling), following the existing task
format and the no-calendar-date rule for scripted replies. If fewer than two targets qualify,
write new tasks first (feature 2 is then partly built by hand). Report:
headroom per suite, cost per evaluation.

## Phase B — features on our suites

For each qualifying target (at least two, so a feature is not judged on one):
run `vanilla` twice, then each arm twice, reporting the table after each arm.
Write `reports/gepa-rayo-phaseB-<date>.md`.

## Phase A — frozen tool on adherence-bench

1. Integrate omnis as a harness in adherence-bench (Harbor, multi-turn with the
   customer simulator, company MCP tools), v1.0.0 tag. The agent is a new omnis
   customer-service agent (leaderless squad) whose instruction is the evolved
   component; it must stay company-agnostic, and the denylist is built from the
   five companies' names, records and policies (*my call*).
   **Simulator and judge** (decided by the user): judge on `premium` (Sonnet 5.5,
   gateway), customer simulator on DeepSeek-Verda; both are the same in every
   arm, their cost is charged to the run's ledger, and the results are not
   comparable with Rayo's or the public board.
2. Seed run, all 100 tasks, k=3, to pick the split: 3 train companies, 2
   held-out (choose so both sides have headroom).
3. Run `vanilla` and the frozen best arm, twice each, on the train companies;
   verdict on the 2 held-out companies.
4. **TB4, third terrain** (decided by the user): once the Harbor adapter exists,
   run the frozen tool (vanilla and best arm, once or twice each) on the in-target
   TB4 tasks (music-harmony excluded), DeepSeek-Verda, within the phase A budget.
5. Report against Rayo's curve, stating the differences (our split, our models).

## Left to the builder

- Flag names, file layout inside `gepa/`, report formats.
- The n-gram length for the no-overlap check, and k values beyond those above.
- Exact budget per tool run, from `calibrate`.
