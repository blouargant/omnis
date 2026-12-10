# Progress reminder after silent tool steps (idea 5) — design

**Intent.** In the web UI the answering agent can chain many tool calls without a
word. In 50 real turns with tools (the user's `~/.omnis/logs`), the longest run of
root tool calls with no text between them was ≥ 5 in 28 turns, ≥ 10 in 14, ≥ 20 in 3,
max 33. The Opus 5.5 guide: a reminder after ~5 silent steps roughly halves long
silences at equal cost.

**Goals.** A note after 5, 10, 15 silent model steps (at most 3 per turn), asking for
one or two sentences of progress in the same response as the next tool call.
**Non-goals.** Router, sub-agents (their text is not shown), injected turns
(scheduled, mailbox, background, A2A), unattended runs. **Anti-goal.** A text-only
reply to the note ends the turn: the user then has to type "continue".

**Design.** Plugin `progress_reminder` on answering roots, behind
`OMNIS_PROGRESS_REMINDER` (`1` interactive only; `always` also unattended, for
squad-bench). Silent steps are counted from the request (model contents with a call
and no visible text, back to the last typed user message or a model text): stateless.
The note is appended to the trailing content and not kept (one cache miss per note).

**Approaches.** (A) chosen: stateless count from the request. (B) a per-session
counter — state to reset on steering, rewind, reload, for nothing the request does
not already say. (C) a time-based trigger — the UI's silence is per step, and steps
vary from 1 s to minutes.

**Measure.** squad-bench `tasks-prompt-ab.json`, shipped tiered fleet, two servers
(`setup-ab.sh`, same commit), arm B with `OMNIS_PROGRESS_REMINDER=always`, arms
interleaved, ≥ 2 runs each. bench.py records `max_silent_calls` (longest run of root
`tool_call` frames with no text between). **Decision.** Ship (default on, interactive
only) if the longest silent run drops clearly with correctness and cost unchanged and
no extra turn ended early; else drop.
