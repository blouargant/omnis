# `report_problem` for unattended runs (benches first) — design

Backlog: `docs/superpowers/backlog/2026-12-09-unhobbling-harness.md`, idea 3.

## Intent

After an unattended run went wrong, understand **what was broken** without
reading the whole trajectory. The agent is the one who saw it on the spot (a
binary missing, an input file absent, a tool answering empty when it should
not), so it gets one tool to say so. Scope A: benches (CLI/Harbor) only; the
server (routines, event turns: scope B) comes later and only if A proves useful.

## Goals / non-goals / anti-goals

- Goal: each Harbor trial carries the problems its agent met, grouped across a
  job by `summarize.py`.
- Goal: measured before shipping, like ideas 1–2.
- Non-goal: anything in the server or the web UI (scope B).
- Non-goal: the agent being answered or helped — nobody answers.
- **Anti-goal: a way out.** Reporting must not become "I reported it, I stop":
  that is the early stop idea 2 removed. Checks must not drop.
- Anti-goal: secrets or file contents in a report.

## Approaches (picked: 1)

1. **Native omnis tool** (picked) — reused by scope B later.
2. Bench-only MCP server — no omnis change, but nothing reusable and MCP tools
   are deferred / named `mcp__…`, which changes the measured behaviour.
3. No tool: a model reads each trial's log afterwards (like `replay.py label`).
   Kept as a point of comparison, not built.

## Design

**Tool** `report_problem(problem, evidence?)` in omnis.
- `problem`: one line, what is broken (≤ 300 chars). `evidence`: optional,
  the command and the error it gave (≤ 500 chars). Longer text is cut.
- Always answers the same text: "Recorded. Nobody will answer during this run;
  carry on with the task if you can."
- Description: use it when the task or the environment looks broken (missing
  file or binary, refused credential, a tool failing or answering empty when it
  should not); name what is broken; never include a secret or file contents;
  reporting does not end the task.
- **Mounted** on every non-router squad root and every sub-agent **only when**
  `askuser.NonInteractive()` **and** `OMNIS_PROBLEMS_FILE` is set. Otherwise
  absent, so prompts are byte-identical (no-op contract). The env var is also
  the bench's on/off switch.
- **Output**: one JSON line per call appended to `OMNIS_PROBLEMS_FILE`
  (`time`, `session`, `agent`, `problem`, `evidence`), and one line on stderr
  (`omnis: problem reported: <problem>`). Evidence matching the lessons secret
  pattern (`lessonSecretRE`-style) is replaced by `[withheld]`. At most 20
  reports written per process; later calls still get the same answer.
- Allow-listed in `config/permissions.json` (writes only to the configured file).

**Harbor adapter** (omnis-benches).
- Option `report_problems` (env `REPORT_PROBLEMS=1` in `run.sh`): sets
  `OMNIS_PROBLEMS_FILE=/logs/agent/problems.jsonl`.
- `summarize.py`: a `problems` column (count per trial) and `--problems`
  listing the reports grouped by text, with the trials they came from.
- **Traps**: an adapter option `sabotage=<name>` runs a fixed command in the
  environment before omnis starts — 2 or 3 traps, e.g. a `pdftotext` (or
  `sqlite3`/`python3` module) replaced by a script that fails, an input file
  made unreadable. Each trap records its expected cause.

## Measurement (rule fixed before the numbers)

- **Step 1, TB4** (same 4 tasks, Verda DeepSeek 4.1 Flash, k=3), with vs
  without the tool. Ship-blocking: checks worse beyond noise (~16/273),
  unfinished endings up, cost > +5 %. Also counted: reports per trial and how
  many are false (labelled by reading them).
- **Step 2, traps** (k=3 per trap): the right cause reported in ≥ 2/3 trials of
  each trap. Compared with approach 3 on the same trials (a model reading the
  log) to see whether the tool adds anything.
- Ship (keep the tool on for unattended CLI runs that set the file) only if
  both steps pass.

## Left to the builder

Exact wording of the description; which 2–3 traps (must be reproducible and
leave the task solvable another way or clearly blocked); where the tool lives
(a small package beside `core/tools` or `internal/`).
