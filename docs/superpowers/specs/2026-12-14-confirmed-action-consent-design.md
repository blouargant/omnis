# One confirmation per action: the user's yes authorizes the call

Date: 2026-12-14. Short design (small change).

## Why

A user asked omnis to delete an IA Parc workspace through MCP and had to say
yes twice: once to the agent's question ("Je vais exécuter `workspaces delete -n
ws-min-cpu` … Confirmez-vous ?" → "Oui, supprimer"), then to omnis's permission
card for `mcp__iaparc-test__destructive` (destructive tools always ask). For the
user the two questions are the same decision. The IA Parc skills require the
agent's question, and the permission card exists because the host cannot rely
on the model; neither knows about the other.

## Goal

When the user approves an action in the agent's own question, that answer
authorizes the one tool call the agent named, and no permission card follows.

- The user sees only the agent's question and its buttons. Nothing technical
  is shown (no tool name, no JSON, no "details" fold) — the user's choice.
- An agent that does not declare the call gets today's behaviour (two
  confirmations), never zero.

## Non-goals / anti-goals

- No guessing from the question's text or an LLM reading the answer.
- A yes never authorizes a different tool, different arguments, a second call,
  or a call after the grant expired.
- A `deny` rule, plan mode, and hooks are untouched (hooks run before the gate;
  a hook block still blocks).

## Accepted trade-off

The user approves the agent's sentence, not the call. If the sentence and the
declared call disagree, the yes still authorizes the declared call. The user
chose this over showing the call.

## Approaches considered

1. **The agent declares the call in its question (chosen).** Exact binding,
   host-enforced, no technical text shown.
2. Host guesses (yes followed by a call whose arguments appear in the question).
   Rejected: telling yes from no needs a model, and a misread authorizes a
   deletion.
3. Drop the agent's question, put its explanation on the card. Rejected:
   contradicts the IA Parc skills, still model-dependent.

## Design

- **`AskUserQuestion` gains two optional fields:** `authorizes` = `{tool,
  arguments}` (the call the agent will make, tool by the name it calls it), and
  `approve_choice` = the text of the choice that means yes (must be one of
  `choices`; kinds `single`/`confirm` only). Both or neither; invalid ⇒ the
  question is rejected with an error the model can fix.
- **Nothing changes in what is shown.** `authorizes` is not sent to the UI.
- **Grant.** When the answer selects `approve_choice`, the tool records a
  consent in a process-wide store on `Infrastructure`, keyed by the user-facing
  session (`realSessionID`) + tool + canonical JSON of the arguments. One-shot,
  10-minute TTL, dropped on session end. A cancel, a timeout, another choice:
  no consent.
- **Use.** The permission gate (root and sub-agents, same callback) takes a
  matching consent when the decision is a **mode-default ask** (a destructive
  MCP tool included) and allows the call. *Narrowed after review:* an explicit
  `ask` rule keeps its card — the operator wrote it to show the exact call,
  and a prompt injection could otherwise pass `Bash(rm *)` with one yes to an
  innocent sentence. A later "no"/cancel to the same declared call revokes the
  consent; a Deny on a card for that tool drops the session's consents for it. The tool matches by its
  bare name or its permission name (`mcp__<server>__<tool>`); arguments by
  canonical JSON equality. Never consulted for a deny, never in plan mode.
  In auto mode a consent is taken before the judge.
- **Telling the agent.** `AskUserQuestion`'s description says: when asking the
  user to confirm an action you will take with a tool, set `authorizes` to that
  exact call and `approve_choice` to the yes choice; otherwise a second
  confirmation will be shown.
- **Logs.** `consent ALLOW sid=… tool=…` in the gate log; no arguments.

## Measurement

squad-bench scenario: delete a workspace on a fake MCP server exposing a
destructive tool; the bench answers the agent's question with the yes choice
(new: answers `ask_user` frames from a script) and counts permission cards.
Run on premium and balanced; report how often the agent fills `authorizes`.

## Left to the builder

Exact field names, the store's package, i18n (none needed: nothing shown),
docs (`web/docs`, `FEATURES.md`, `CLAUDE.md`).
