# Backlog — "Unhobbling agent harnesses" (2026-12-09)

Ideas taken from Lance Martin, *Unhobbling agent harnesses*
(<https://claude.dev/blog/unhobbling-agent-harnesses/>, 2026-12-08) and the
pages it links. Each idea is explored one at a time; **update its status here
when it moves** (spec written, benched, shipped, dropped — with the reason and
the report/commit), so nothing is lost between sessions.

Status values: `open` · `exploring` · `spec` · `benched` · `shipped` · `dropped`.

## The thesis, and why Omnis must read it carefully

A harness adds structure (rules, fixed steps, narrow tools, reviewers,
budgets, boosters) to patch a model's gaps. The right amount of structure
**moves with each model**: what helped an older model over-constrains a newer
one. Measured on a toy support desk (small samples — directional only), at
equal accuracy: a "re-check after refund" ritual +23 % cost, a reviewer on
every tool call +89 %, mandatory delegation +55 %, "be extra careful" +11 %;
an undersized token budget shown as a countdown dropped late-shift tickets
from 100 % to 41 % resolved.

The advice is calibrated for Claude 5. Most of the Omnis fleet runs cheaper
models where structure still pays: `turn_reminder` took System-leader
delegation from 1/25 to 5/5 on balanced and changed nothing on premium; the
imperative memory rules took high from 7/15 to 15/15. That is the article's
curve. **The lesson for Omnis is "structure is per model", not "remove
structure".**

Already in line with the article (no action): Knowledge leader researches
itself (−67 %), k8s second audit pass dropped, deferred tools + skills,
host-enforced turn budget not shown to the model, deterministic verify loop
kept on `coder`, reviewer capped at two rounds, hook escalation after 3
attempts, empty replies never accepted as done, stable compaction prefix.

## Ideas

| # | Idea | Status | Notes / result |
|---|---|---|---|
| 1 | Structure per model tier | shipped (branch `feat/prompt-profiles`) | `prompt_profile` on models + `profiles` in `prompt_overrides.json`; premium = `light`. Step 0: premium light same quality, leader turns −54 %; balanced light clearly worse ⇒ profiles. After build (tiered fleet): same quality, real benches −12.7 % (leader turns −46 %, memory −27 %); premium no longer delegates a small read-only task unprompted. Report: omnis-benches `reports/prompt-profiles-step0-2026-12.md`. Spec: `docs/superpowers/specs/2026-12-09-prompt-profiles-design.md` |
| 2 | `/goal` evaluator for unattended early stops | shipped (named-stops prompt) | Step 0 (189 Harbor endings): only a Premium judge beats the regexes (15/15 vs 10/15 caught, 1 vs 2 false). Step 1 TB4 k=3: judge alone worse on checks (180 vs 196/273), judge + named-stops prompt removes unfinished endings (2 → 0) at equal checks but +66 % cost (rule ≤ +30 %). `OMNIS_STOP_JUDGE` off by default, `stop_judge_model_ref` (premium) kept. Step 2 TB4 k=3, named-stops prompt alone (no judge): 0/12 unfinished vs 2/12, checks 196 vs 180/273, cost −18 % → shipped as `agentkit.UnattendedStopsRule`, appended to the root contract when `OMNIS_NON_INTERACTIVE`. Report: omnis-benches `reports/stop-judge-step0-2026-12.md`. Scope B not started. |
| 3 | `report_problem` tool for unattended runs | measured, not shipped (branch deleted) | TB4 k=3 (Verda DS 4.1 Flash): checks 179 vs 164/273 (noise), cost −8 %, but unfinished endings up (1 → 2–3), and both trials that reported then stopped (one report false). Traps (missing input, broken python3): the tool names the cause in 6/12 trials, because agents that work around a problem don't report it; a model reading the trace afterwards (omnis-benches `harbor/readlog.py`) names it in 12/12 and finds other real problems. Use the log reader instead. Surfaced: leader delegates writes to the read-only investigator; TB4 images lack pdftotext/curl. Report: omnis-benches `reports/report-problem-2026-12.md`. Spec: `docs/superpowers/specs/2026-12-09-report-problem-design.md` |
| 4 | Continuous elapsed-time signal | measured, not shipped (branch deleted) | `OMNIS_TIME_SIGNAL=continuous` (elapsed / limit on every model call). TB4 k=3 ×2 runs (Verda DS 4.1 Flash, both arms together): cost −67 % ($1.05 vs $3.23), checks about equal (production-planning 74 → 62), but unfinished endings 5–6 vs 0–1 — trials stopping after 82–147 s of a 59 min limit, handing decisions back or leaving required files unwritten. No trial reached the limit in either arm. Report: omnis-benches `reports/time-signal-2026-12.md`. Spec: `docs/superpowers/specs/2026-12-10-time-signal-design.md` |
| 5 | Progress reminder after silent tool calls | measured, dropped (branch deleted) | Real web turns: longest silent run ≥ 5 calls in 28/50, all long ones on Knowledge (premium). `OMNIS_PROGRESS_REMINDER` note after 5/10/15 silent steps: delivered, but the premium Knowledge leader ignores it (13 silent steps unchanged at 5 and 10). squad-bench Knowledge research ×2: silent runs unchanged, cost $2.56 vs $2.13. Kept: bench.py `max_silent_calls`. Report: omnis-benches `reports/progress-reminder-2026-12.md`. Spec: `docs/superpowers/specs/2026-12-10-progress-reminder-design.md` |
| 6 | Per-model reasoning effort | open | |
| 7 | Single agent vs router (experiment) | open | |
| 8 | `prompt-audit` pass on Omnis prompts | open | |
| 9 | Small `harness-audit` findings | open | |

### 1. Structure per model tier

Scaffold texts (`turn_reminder`, imperative `collmem.Rules`, `batchCallsRule`,
delegation reminders) apply by the **model** running the agent, not by the
agent alone. `prompt_overrides.json` is the natural carrier: add a per
`model_ref` (or per tier) key, so balanced keeps the structure and premium
gets a lighter variant. Bench: the existing `tasks-leader-fake*.json` /
memory bench on balanced and premium, both arms.

### 2. `/goal` evaluator for unattended early stops

The CLI auto-continue grows a regex per observed stop (`prematureStop`,
`announcedAction`, `awaitsDecision`, …). The Opus 5.5 / Fable 5.2 guides
recommend: name the four early-stop patterns in the prompt (summary that
announces the next step; offer to continue; list of decisions none of which
block; stopping at a milestone or after a long turn), treat a text-only end of
turn as a report, and have a small model judge each end of turn against a
stated completion condition, its reason sent back as the next message, 2–3
continuations max. `Manager.EvaluateGoal` exists: under
`OMNIS_NON_INTERACTIVE` the task becomes an implicit goal. Bench on Harbor
(TB4) against the regex version. Fable guide: ~half as many unfinished
sessions, +30 % output tokens.

### 3. `report_problem` tool for unattended runs

One tool the agent calls when the task or environment looks broken (missing
file, broken credential, tool failing silently). Description: name what is
broken, never include a secret or file contents. Always returns the same
acknowledgment ("recorded; nobody will answer during this run"). Reports go to
a place someone reads (server log / bench output / notification), duplicates
grouped. Mount only when unattended (Harbor, scheduled routines, event turns).
Source: `harness-audit` (claude-api skill, `shared/harness-audit.md`).

### 4. Continuous elapsed-time signal

Today the time note appears only past half of `max_seconds`. The Opus 5.5
guide appends `elapsed 340s / 1200s` to every message, budget set somewhat
above the time wanted; with no budget, elapsed time alone plus "time matters
here". Caveat from the guide: under time pressure the model searches and
verifies a little less. Our earlier time-notes conclusion was withdrawn
(provider-speed confound, see the harness benches study): this is a variant to
measure, not to ship blind.

### 5. Progress reminder after silent tool calls

After ~5 consecutive tool-calling steps with no user-visible text, append "The
user hasn't heard from you in a while: say in a few words what you're doing,
then continue"; stop after 2–3 reminders; append, never insert, so the cache
holds. Guide: roughly halves long silent stretches at equal cost. Web UI
value mostly.

### 6. Per-model reasoning effort

The OpenAI-compat adapter only sends `reasoning_effort` to turn reasoning off
(`core/llm/openai.go`). A `reasoning_effort` field per model (and/or per
agent) would let us raise effort before adding instructions when work looks
shallow, and lower it on gatherers. Guide: lower effort stops early more
often — pair with idea 2.

### 7. Single agent vs router (experiment)

`harness-audit` flags "specialist sub-agents split by product, with a router"
— the Omnis shape (router + squads). The router is a source of delicate cases
(tool calls written as text, `ask_squad` loops, reasoning to 32k tokens).
Experiment: one Omnis agent with the squads' skills and deferred tools vs the
router, on squad-bench, folding one squad at a time, per-task comparison, ≥2
runs each. The "fold subagents" article: one customer ~2× faster with a single
loop; tool choice degrades past ~30–50 always-loaded tools (hence deferral).

### 8. `prompt-audit` pass on Omnis prompts

Read-only run of the claude-api skill's `prompt-audit` over
`registry/agents/*/instruction.md`, skills, tool descriptions and shared
blocks. Targets: pressure language, rules born from one incident, prohibition
runs, over-steering tool descriptions (Claude Code cut TodoWrite from 9,100
chars to one line + an enum — compare ours in `internal/todo`). **Do not
remove** what was measured useful on weak models (see the thesis) — filter
findings through idea 1.

### 9. Small `harness-audit` findings

- Bash output is not stripped of ANSI escape codes (tokens wasted).
- A sub-agent's tool description could state what a call costs and when it is
  worth it (Fable: a longer description roughly halved spawn counts at
  `high`). The wrapper already generates `max_instances` / per-call budget
  text there.
- Prune accumulated verification and prohibition rules at each model change
  (Claude Code team: rules "only grow if you let them").

## Sources read

- Article: <https://claude.dev/blog/unhobbling-agent-harnesses/>
- <https://claude.dev/blog/the-new-rules-of-context-engineering-for-claude-5-generation-models/>
- <https://claude.com/resources/articles/building-agents-when-to-fold-subagents-into-your-main-agent-loop>
- <https://claude.dev/blog/safely-scaling-multi-agent-teams-with-fable-5-2/>
- <https://claude.dev/blog/how-the-claude-code-team-thinks-about-verification/>
- <https://platform.claude.com/docs/en/build-with-claude/prompt-engineering/prompting-claude-opus-5-5>
- <https://platform.claude.com/docs/en/build-with-claude/prompt-engineering/prompting-claude-fable-5-2>
- <https://platform.claude.com/docs/en/build-with-claude/prompt-engineering/prompting-claude-opus-5>
- `harness-audit` / `prompt-audit`: <https://github.com/anthropics/skills/tree/main/skills/claude-api> (`shared/`)
