# Providers & Models

The agent is provider-agnostic. A single dispatcher in `core/llm/` routes
calls to one of four backends:

| Provider         | Use for |
|---|---|
| `anthropic`      | Claude (native Anthropic API). |
| `openai`         | OpenAI's first-party API. |
| `gemini`         | Google AI Studio / Vertex Gemini. |
| `openai_compat`  | Any OpenAI-compatible endpoint (vLLM, Together, Groq, …). The default. |

## Selecting a model

Models live in their own `models.json` file (separate from `agents.json`)
with two top-level sections:

- `providers` — credentials + endpoint for each upstream API. A provider
  picks a `kind` (the four above), a `base_url`, and an `api_key`.
- `models` — model profiles. Each one points at a provider via
  `provider_ref` and inherits its credentials. Optional inline
  `provider` / `base_url` / `api_key` fields still override the inherited
  values when set.

Each agent references a model by its profile name via `model_ref` in
`registry/agents/<name>/agent.json`.

`base_url` and `api_key` are resolved as env-var names first (see
Configuration). Override leader credentials at runtime with
`OMNIS_PROVIDER`, `OMNIS_MODEL`, `OMNIS_BASE_URL`, `OMNIS_API_KEY`. The
provider-specific env vars `ANTHROPIC_API_KEY`, `OPENAI_API_KEY`,
`GOOGLE_API_KEY` are also recognised.

A startup-time check rejects configs that still declare `models` inline
in `agents.json` — move the block to `models.json` (the loader points at
the expected path in the error message).

## Per-agent models

Different sub-agents can use different models. A common configuration:

- **leader** — top-tier reasoning model (Opus, GPT-5, Gemini 2.x Pro).
- **investigator / summariser** — smaller, faster model for evidence
  gathering and text condensation.

The **Models** section in Settings (first in the administration group, after
Automations) exposes every
field. See [Using the Models section](#using-the-models-section) below.

## Prompt caching

**OpenAI** and most OpenAI-compatible gateways cache automatically server-side —
no client annotation is needed, and the cache-stats plugin reports the hit rate
(read from `usage.prompt_tokens_details.cached_tokens`) in the context popup.

**Anthropic models behind a LiteLLM proxy** (reached via the `openai_compat`
provider) do **not** cache unless the request carries explicit `cache_control`
breakpoints — by Anthropic's own measure an un-annotated request shows a 0% hit
rate. Turn on the per-model **Prompt cache** toggle (Settings → Models → a model, persisted
as `prompt_cache` in `models.json`) to have the adapter mark the long-lived
prefix (system instruction + tool catalogue) and the latest turn as cacheable;
LiteLLM forwards those breakpoints to Anthropic as `cache_control: {"type":
"ephemeral"}`. A healthy run then shows >80% hit rates after the first turn.

Leave the toggle **off** for a plain OpenAI endpoint — it caches automatically
and may reject the `cache_control` annotation. The minimum cacheable prefix is
model-dependent (≈1–4K tokens); a prefix below it is a silent no-op (the hit
rate just stays at 0), never an error.

## Output-token ceiling (replies cut short)

By default omnis sends no `max_tokens` and lets the provider choose. A **LiteLLM
gateway** then fills it in for Anthropic models — and for a model its bundled
price list does not know yet (a new Claude release), it falls back to **4096
tokens**, thinking included. Replies stop mid-sentence, and a long tool call
arrives with incomplete arguments.

Set **Max output tokens** on the model (Settings → Models, persisted as
`max_output_tokens` in `models.json`) to send your own ceiling on every request:

```json
"sonnet": { "provider_ref": "gateway", "model": "claude-sonnet-5-5",
            "context_length": 200000, "max_output_tokens": 32000 }
```

Leave room for the prompt: keep **context length + max output tokens** within
the model's real window. On vLLM-backed models a value that does not fit is
rejected with HTTP 400, so set it only where replies are being cut.

The lasting fix is on the gateway: set `DEFAULT_ANTHROPIC_CHAT_MAX_TOKENS` on
the LiteLLM proxy, or upgrade LiteLLM to a release whose price list includes
the model.

## Using the Models section

**Settings → Models** lists **Providers** and **Models** in two tabs, plus a
**General** page. Pick a row to open its page; text fields have Save/Cancel,
selects and toggles apply at once, and every write offers **Undo**. If the file
changed elsewhere meanwhile, you are asked to reload instead of overwriting it.

- **Provider page** — kind, `base_url` and `api_key` (only `api_key` is shown
  masked; both may be an env-var name). **Test connection** probes the values currently typed,
  without saving; a blank field falls back to the saved provider. Saving a
  changed credential asks for confirmation first.
- **Model page** — provider, model id, limits and prices (context length,
  max output tokens, input/cached/output prices), **Streaming**,
  **Prompt cache** and **Vision** toggles, and **Embedding** with its
  dimension. **List models** asks the provider for its models; picking one
  fills the fields you left empty (context length, prices, dimension, embedding
  flag), never overwriting what you set. **Detect** reads an embedding model's
  dimension with one small request. A page shows which agents use the model.
  Models cannot be renamed: use **Duplicate**, then **Delete** the old one.
  When a model carries its own `provider` / `base_url` / `api_key`, picking a
  provider asks first, then removes them so the provider's connection applies.
- Number fields refuse a value the browser cannot read (for example `12,5`)
  instead of saving it as cleared.
- **Delete** is unavailable for a model an agent's `model_ref` names, and for
  a provider a model uses; the tooltip names them. The server also refuses
  such a write (nothing is written), since a dangling reference would stop the
  configuration from loading.
- **General** — the single-model override ("use one model for all agents"),
  the `/goal` evaluator model, the internal embedding model, and the
  Claude Code plugin model aliases (`claude_model_map`). Clearing a set model
  writes an explicit empty value, so a model chosen in a lower layer is unset
  too; removing an alias a lower layer declares writes a
  `claude_model_map_removed` entry, so it stays removed.
- **Restart** — changing the embedding model (or its id, dimension or
  provider connection) needs a server restart; the restart banner appears.
  Everything else applies on reload. Unticking **Embedding** on the model
  currently used as embedder keeps it selected: change the embedding model in
  General.
- **Edit as JSON** — raw `models.json` (or one model); a save that changes an
  `api_key` or `base_url` asks for confirmation.

The provider-health popup shown above the composer still edits `models.json`
directly, without the changed-elsewhere check.
