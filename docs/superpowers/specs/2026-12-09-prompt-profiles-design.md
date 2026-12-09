# Prompt profiles: scaffold texts by model category — design

Idea 1 of [the unhobbling backlog](../backlog/2026-12-09-unhobbling-harness.md).
Date: 2026-12-09.

## Intent

A harness's scaffold texts (reminders, imperative rules, delegation nudges)
help weak models and can over-constrain strong ones ("Unhobbling agent
harnesses", 2026-12-08: a mandatory-delegation rule +55 % cost, a "be extra
careful" booster +11 %, at equal accuracy). Omnis measured both sides on its
own fleet: the System leader's `turn_reminder` took delegation from 1/25 to
5/5 on `balanced` and changed nothing on `premium`; the imperative memory
rules took `high` from 7/15 to 15/15. Yet every leader ships on `premium`
(Sonnet 5.5) — `leader`, `coder`, `k8s_leader`, `knowledge_leader`,
`skill_editor` — so premium pays for structure written for balanced.

Goal: the scaffold texts an agent receives depend on the **category of the
model running it**, declared on the model, so strong models get lighter
texts and weak models keep what was measured to help them.

## Goals

- A model in `models.json` declares `prompt_profile` (a category name).
- `prompt_overrides.json` gains per-profile text sets that apply on top of
  the defaults for agents whose model is in that profile.
- An agent's `turn_reminder` can be replaced or dropped per profile.
- Every step is measured with omnis-benches before and after (see
  "Measurement"); results go into the backlog.

## Non-goals

- No change to which model an agent uses.
- No automatic classification of models (a model is classed by one line).
- No Settings UI in v1 (the key round-trips; edit JSON or `set_model` /
  `update_config`).
- No per-profile tool descriptions in v1 (`tool.<Name>` stays global).

## Anti-goals (a failure even if it works)

- Shipping light texts that make any tier worse on a bench, or that save
  nothing measurable on premium.
- Changing any request when no profile set is configured (byte-identical,
  golden test).
- Letting a profile drop a text the harness needs to behave correctly (the
  operating contract, skill rules, memory rules: they can be reworded, never
  removed).

## Approaches considered

1. **Per-profile sections in `prompt_overrides.json`** — chosen. Data, not
   code: tuned without a rebuild, GEPA can evolve them (it already writes
   this file), `/api/prompts` can expose them, no-op when absent.
2. Two hard-coded variants per text in Go. Rejected: every tweak needs a
   rebuild and GEPA cannot work on the light variant.
3. A per-profile on/off switch for blocks. Rejected: covers dropping a
   reminder but not rewording `memory.rules` calmly, which must stay.

Keying: on a **category declared on the model** (`prompt_profile`), not on
the model name — chosen by the user. A new model is classed in one line; the
single-model override changes an agent's profile automatically with its
model.

## Design (decided parts)

### Model category

- `ModelEntry.PromptProfile string` (`json:"prompt_profile,omitempty"`),
  resolved into `RuntimeModelConfig` / `RuntimeAgentConfig` like `Vision`.
  Absent ⇒ `guided`. It follows the single-model override like the rest of
  the model's connection.
- Profile names: `^[a-z][a-z0-9_-]{0,31}$`. `guided` is the implicit default
  and means "the code's defaults + global overrides".

### Override file

```json
{
  "prompts": { "memory.rules": "…" },
  "profiles": {
    "light": {
      "memory.reminder": "",
      "turn_reminder.leader": "",
      "block.choice": "…"
    }
  }
}
```

- Resolution for an agent: profile text if its model's profile lists the id,
  else the global `prompts` text, else the code default.
- `profiles` merges across layers by profile, then by id. This is **new merge
  code** in `internal/configedit` (`sectionSpecs` only knows collections at
  fixed paths; profile names are dynamic): a map of maps, higher layer wins
  per id, tombstone `profiles_removed` for whole profiles and a per-profile
  `removed` list for ids. Nothing writes the file in v1, so no diff code.
- **Empty string = drop**, allowed only for optional texts: `memory.reminder`,
  `turn_reminder.<agent>`, `block.steering`, `block.choice.handoff`,
  `block.language.delegates`, `block.language.evidence`. An empty text for
  any other id is left out with a config warning (as today for `prompts`).
- New id family **`turn_reminder.<agent>`**, valid only inside a profile: it
  replaces (or, empty, drops) that agent's `turn_reminder` from `agent.json`.
  An agent with no `turn_reminder` may receive one from a profile.
- Unknown ids, unknown agents in `turn_reminder.<agent>`, and a profile no
  model uses are config warnings, never errors.

### Plumbing

- The call sites know the agent, but three readers take no agent today and
  need their signature changed: `promptText` (used for `skills.rules`,
  reach recorded separately in `agent.go`), `memoryReminderText` (reach added
  by hand in `build_plugins.go`) and `turnReminderPlugin` (receives the text
  only). The profile is resolved per agent at build time (agents are built
  per generation) and the text looked up with it.
- Reach (`Instance.PromptReach`, `/api/prompts`) records `(id, agent,
  profile)`; `/api/prompts` adds per entry the profile overrides and which
  agents get which. GEPA keeps working on global texts unchanged; evolving a
  profile text is a follow-up for the GEPA tool.
- Settings round-trip: `prompt_profile` must survive the models GET/PUT
  (test like `TestMCPConfigRoundTripKeepsApps`).

### What ships

Only after step 0 says go (below):
- `config/models.json`: `premium` declares `prompt_profile: "light"`; every
  other model stays `guided` (absent).
- `config/prompt_overrides.json` (new system-layer file) with the `light`
  set that step 0 validated.

### No-op contract

No `profiles` section and no `prompt_profile` anywhere ⇒ every request is
byte-identical (`TestPromptGoldenDefaults`). A model declaring a profile no
file defines ⇒ guided texts.

## Measurement (gates the build)

**Step 0 — before any code**, with existing tools only: an overlay
(`setup-ab.sh` `OVERLAY`) carrying a global `prompt_overrides.json` with the
candidate light texts, plus an `agent.json` overlay removing `leader`'s
`turn_reminder`; every agent forced onto one model (`MODEL=ref:<name>`).

| Arm | Model | Texts |
|---|---|---|
| P-cur | premium | current |
| P-light | premium | light |
| B-cur | balanced | current |
| B-light | balanced | light |

Benches, each with a per-run prompt nonce (the gateway caches responses, so
fixed prompts replay):
- `prompt-size/` — fixed prompt per agent (light should be smaller).
- squad-bench `tasks-leader-fake.json`, `-direct.json`, `-real.json` —
  System leader delegation, empty replies.
- squad-bench `tasks-prompt-ab.json` — general behaviour across squads.
- `memory_bench.py` (+ `memory_quality.py`) — memory rules and reminder.
- ≥2 runs per task per arm; compare per task, paired.

Candidate light set (the texts to write and measure; the wording is the
builder's): drop `turn_reminder.leader` and `memory.reminder`; reword
`memory.rules`, `block.choice`, `block.subagents` at normal volume (no
MUST/NEVER, reasons kept). **`batchCallsRule` is not in the light set**
(our call): it sits inside `contract.root` and was measured as a cost win
(−17 % on TB4), so it is not a scaffold to remove.

**Step 0a — one small code change first** (our call). Today an empty text in
global `prompts` is rejected and `collectionCtxPlugin` reads an empty
reminder as "use the default", so step 0 could not drop `memory.reminder`.
Allow empty = drop for the optional ids listed above, in global `prompts`
too. It is part of the final design anyway and a no-op when unused (golden
test). Step 0 then uses the branch build (`setup-ab.sh` with a ref).

**Wiring per bench** (our call):
- `prompt-ab`, `leader-real`, memory benches: every agent forced onto the
  arm's model (`MODEL=ref:premium` / `ref:balanced`), light texts via
  `OVERLAY`.
- `leader-fake` / `-direct`: the fakes need `MODEL=tiered` and
  `fake_overlay.py`; the arm is "leader on X (`--leader-model`), sub-agents
  scripted". The `turn_reminder` removal is merged into the same
  `registry/agents/leader/agent.json` overlay file `fake_overlay.py` writes.
- `prompt-size` counts only the system text and tool declarations of the
  first request, so it cannot see the two reminders: report their static
  size separately (characters of the dropped texts × user messages). After
  the build, its `probe` model must declare `prompt_profile: "light"` for the
  light arm.

**Runs and rule details** (our call, fixed before running): 3 runs per task
per arm (known run-to-run spread; 2 is too few). Quality is judged **per
task on the median of its runs**. Cost gain is judged on the real-model
benches pooled (`prompt-ab`, `leader-real`, memory); on the fake benches,
where sub-agent cost is scripted, the gain is judged on leader tool calls
and leader tokens. A gain in tool calls does not count if cost rises.

Decision rule, fixed before running:
- **Go** if P-light is not worse than P-cur on quality (correct / facts /
  memory score within one task or one point per bench) **and** is cheaper by
  ≥10 % in cost or tool calls, paired.
- **Stop** if P-light is worse on quality or gains under 10 %: record it in
  the backlog; nothing is built.
- B-light vs B-cur decides **whether profiles are needed at all**: if
  B-light is also not worse, change the defaults for everyone instead of
  building profiles (simpler); if B-light is worse, build profiles.

**After the build**: re-run P-light/P-cur through the real mechanism
(`premium` = `light` in `models.json`, tiered fleet `MODEL=tiered`) on the
same benches, check the golden test, and record the result in the backlog.
Under the tiered fleet a "remember…" request goes to the Helper (balanced),
so the after-build memory runs pin their session to the System squad
(leader on premium) — otherwise the light `memory.rules` is never measured.
`memory_bench.py` has no squad option today: adding one is a small bench
change in omnis-benches.

## Left to the builder

- Exact light wordings (measured in step 0, kept in the overlay used).
- Field names inside `/api/prompts` for the per-profile data.
- Whether the profile lookup is cached per agent at build time (agents are
  built per generation, so a build-time resolution is natural).
