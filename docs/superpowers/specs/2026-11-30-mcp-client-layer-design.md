# omnis MCP client layer (media + annotations) — design

Date: 2026-11-30. Status: approved 2026-11-30 (approach 1, annotations option 2, image policy from prior art).

## Intent

Second item of the MCP roadmap drawn from philschmid.de/mcp-2027 (the first,
deferred MCP tools, merged 2026-11-30). omnis reaches MCP servers through ADK's
`mcptoolset`, which:

- flattens every tool result to text inside its `Run`: an image or audio block
  becomes `[MCP image: mimeType="image/png", size=N bytes]`, so neither the model nor the user ever
  sees it;
- drops the tool annotations (`readOnlyHint`, `destructiveHint`, …), which is why
  `read_only` must be declared by hand in `mcp_config.json`;
- keeps its MCP client private, so omnis cannot add notifications, OAuth or the
  Events extension (later roadmap items).

The user wants **the model and the user** to see the images an MCP tool returns,
and wants annotations used under a **"stricter only, plus a hint to the judge"**
policy (decided 2026-11-30): a server's annotations may tighten omnis's rules but
never loosen them.

## Goals

- Images returned by an MCP tool reach the model as real images (for a model
  declared vision-capable) and are shown to the user in the chat, kept across a
  page reload.
- Audio returned by an MCP tool is playable by the user; the model gets a text note.
- `destructiveHint: true` makes a call that would be decided by the `auto` judge go
  to the user's confirmation card instead.
- `readOnlyHint` / `destructiveHint` are given to the `auto` judge as hints it weighs.
- omnis owns its MCP toolset and client, so later items (OAuth per user, Events,
  Skills over MCP) build on it.
- Everything that works today keeps working: transports, `${input:}`, `requires`,
  the pool, the listing cache, deferred MCP tools, read-only filtering, permissions.

## Non-goals

- Trusting annotations to loosen anything (option 3, rejected): `readOnlyHint`
  never mounts a server on a read-only agent, never skips a confirmation.
- Audio to the model; video; MCP Apps (UI resources); `ResourceLink` fetching.
- Fixing the `mcp__server__tool` permission-rule naming mismatch (separate follow-up).
- OAuth, Events, Skills over MCP (later items).

## Anti-goals

- A turn that breaks because an image was sent to a model that rejects images.
- Base64 image bytes inflating the persisted session, the compression estimate or
  the audit log.
- One user seeing another user's tool media (cookie mode).
- A server's annotation making omnis less careful than today.

## Constraints and facts

- go-sdk v1.9.0 gives `ClientSession.ListTools` / `CallTool`, `mcp.Tool.Annotations`
  (`ReadOnlyHint bool`, `DestructiveHint *bool`, …), content types `TextContent`,
  `ImageContent{Data, MIMEType}`, `AudioContent`, `EmbeddedResource`, `ResourceLink`,
  and `CallToolResult{Content, StructuredContent, IsError}`.
- ADK's `mcptoolset` (v2.8.0) is ~1 660 non-test lines; the parts omnis needs: tool
  conversion (`InputSchema` → `FunctionDeclaration.ParametersJsonSchema`,
  `OutputSchema` → `ResponseJsonSchema`), a session with lazy connect and one
  reconnect-and-retry on a closed connection, result rendering, `Close`.
- A tool's `Run` returns only `map[string]any`; ADK puts it in
  `genai.FunctionResponse.Response`. The adapters render a function response to text
  (`core/llm/convert.go` `renderFunctionResponse`, keys `result`/`output`/`content`).
- The OpenAI chat format (the LiteLLM gateway path) accepts no image in a `tool`
  message, and tool messages must directly follow the assistant message that made
  the calls. The native Anthropic format accepts image blocks inside a `tool_result`.
- `models.json` has no vision flag today. LiteLLM `/model/info` reports
  `supports_vision`.
- Per-session upload files live under `$OMNIS_HOME/logs/uploads/<session>/` and are
  removed with the session by the GC.

## Prior art (read 2026-11-30)

| | Pi | OpenCode | Claude Code |
|---|---|---|---|
| OpenAI-style providers | one user message after the tool messages | same | — |
| Anthropic | image inside the `tool_result` | same | same |
| Non-vision model | text note instead of the image | same | — |
| Older images | all kept, no limit | all kept; over 25 MiB, drop oldest to 15 MiB in a batch | all kept; batch removal of the oldest past a cap |
| Downscaling | 2000×2000 px, 4.5 MB base64, other formats to PNG | none | yes, thresholds not published |
| Compaction | image counted as 4 800 chars, absent from the summary | 1 500 tokens per image, `[mime omitted]` | not documented |
| Tool audio to the model | no | no (saved to a file + note) | not documented |

Sources: Pi `packages/ai/src/api/transform-messages.ts`, `openai-completions.ts`,
`coding-agent/src/utils/image-resize.ts`; OpenCode `packages/core/src/session/model-request.ts`
(`boundImages`), `compaction.ts`; Claude Code docs pages "MCP" and "Prompt caching".

## Approaches considered

1. **omnis's own MCP toolset on the go-sdk** — chosen. It keeps the raw result and the
   annotations, and owns the client for later items. Costs re-implementing reconnect
   and schema conversion (~200 lines in ADK).
2. **Copy ADK's `mcptoolset` into omnis and modify it**: faster to start, but a
   ~700-line Apache-2.0 copy to keep in step with ADK, carrying unused features.
3. *(Not viable)* Wrap ADK's tool: the media are already lost inside its `Run`.
4. *(Rejected for now)* Contribute raw results upstream to ADK: slow and uncertain.

## Design

### 1. Toolset (internal/mcp)

New `internal/mcp/toolset.go` replacing `mcptoolset` in `Pool.Acquire`:

- `type serverToolset` implementing `tool.Toolset`, built on the transport the pool
  already makes (lazy transport, status tracking unchanged) and an `mcp.Client`
  created by the pool with the existing `ToolListChangedHandler`.
- Session: connected on first use; a call that fails with a closed connection
  reconnects once and retries (same rule as ADK's `shouldRefreshConnection`); `Close`
  closes the session. **A stdio reconnect needs a fresh `exec.Cmd`** (an `exec.Cmd`
  starts only once): the pool's transports (`statusTransport`, `lazyTransport`) must
  build a new command on each `Connect`. Today stdio reconnect does not work at all —
  ADK's own fix only applies to a bare `*mcp.CommandTransport`, which omnis never passes.
- `Tools(ctx)`: `ListTools` with pagination, each converted to an `mcpTool`.
  `CachedToolset` keeps wrapping it, unchanged.
- `mcpTool` implements `runnableTool` (`Name`, `Description`, `Declaration`,
  `ProcessRequest` packing itself, `Run`) plus `MCPAnnotations() *mcp.ToolAnnotations`.
- `Run`: `CallTool`; `IsError` → error with the text content (as today); otherwise the
  result map:
  - `"output"`: `structuredContent` when present, else the text of the content blocks
    in order (same rendering as today for text, embedded text resources and resource
    links; media blocks become one line each, e.g. `[image 1: image/png, 182 KB]`).
  - `"media"`: list of `{"kind": "image"|"audio", "mime", "file", "path", "bytes",
    "index"}` for every image/audio block (including an `EmbeddedResource` whose blob has
    an `image/*` or `audio/*` MIME type). `file` is the stored file's name, `path` its
    absolute path (the adapters in `core/llm` cannot compute a per-session directory, so
    they read `path`), never the bytes. *(Designer's call.)*
- The confirmation, metadata-provider, tool-name-prefix and tracking-header features
  of ADK's toolset are not reproduced.
- `Config.Toolsets()` / `buildToolset` (examples) switch to the same toolset.

### 2. Media storage

- Bytes are written by the tool's `Run` to
  `paths.UploadsDir()/<session>/mcp-media/<call-id>-<index>.<ext>` — the **shared**
  uploads directory, in cookie mode too, exactly like user attachments today; isolation
  comes from unique session ids and `ownerGuard` on the media route, and the existing
  uploads GC (`sweepUploadsDir`, `deleteSessionUploads`) removes the files with the
  session. *(Designer's call: per-user roots would need a new sweep.)* `<session>` is the
  user-facing session from the root-session context tag (`events.RootSessionFromContext`),
  else `tc.SessionID()`. The server, A2A and injected-turn paths plant that tag today;
  **the CLI and TUI do not** — they will plant it too (`events.WithRootSession` before
  each run), so a sub-agent's media land under the real session there as well.
  Extension from the MIME type.
- Storage limit *(designer's call, as OpenCode's 20 MiB media ingest cap)*: a block
  over **20 MiB** is not stored and its `output` line says why
  (`[image 2: not kept, 31 MB > 20 MB]`). There is no per-result count limit: what the
  model receives is bounded by §3's history budget.
- Removed with the session by the existing uploads GC (no new sweep). (CLI/TUI: no GC;
  the files stay under `logs/uploads/<session>/` like any CLI-session artefact.)

### 3. To the model

- **Sub-agents** *(designer's call)*: images reach the model of the agent that called
  the tool. When that agent is a sub-agent, its caller gets the sub-agent's text answer
  only (passing media up is a follow-up); the user still sees the images through the
  `agent_tool_result` frame.
- New model flag `"vision": true` in `models.json` (`ModelEntry.Vision *bool`, plumbed
  like `disable_streaming` to `llm.Selection`). Absent ⇒ **false** *(designer's call:
  images are sent automatically, without the user asking, so a non-vision model must
  never receive one; user attachments are unchanged)*. The Models editor fills it from
  LiteLLM `/model/info` `supports_vision`, like the other auto-filled fields. The shipped
  `config/models.json` sets `"vision": true` on `premium` (`claude-sonnet-5-5`) only
  *(designer's call; the gateway models get it from auto-fill when an operator edits
  them)*.
- The adapters read `media` from a function response when the model is vision-capable:
  - **OpenAI/compat**: after the run of `tool` messages that answers one assistant
    message, add **one** `user` message holding, for each image of those results, a text
    part `Image <n> returned by <tool> (call <id>):` and an `image_url` data URL read
    from the stored file. Order of images follows the tool messages.
  - **Anthropic native**: the `tool_result` content becomes `[text, image…]` blocks.
  - **Gemini**: omnis has no Gemini adapter (it uses ADK's `model/gemini`); a thin
    request rewrite before that model puts the images in `FunctionResponse.Parts` as
    inline data. *(Builder may defer Gemini to a follow-up if that model ignores Parts;
    it then gets the text lines.)*
- **Downscaled copy for the model** (decided by the user 2026-11-30, Pi's limits):
  the copy sent to the model is at most **2000×2000 px** and **4.5 MB of base64**
  (headroom under Anthropic's 5 MB per image). PNG and JPEG are resized with the Go
  standard library (no new dependency; a simple area-averaging scaler), GIF is converted
  to PNG first; if a PNG still exceeds the byte cap after resizing it is re-encoded as
  JPEG. WebP (no standard-library decoder) and any image that cannot be brought under
  the caps are not sent to the model — its line says
  `[image 1: image/webp, not sent to the model (format)]` — and stay visible to the
  user. The original file is never modified; the downscaled copy is cached next to it
  (`<name>.model.<ext>`) so it is computed once. The model's text line keeps the file's
  absolute path so the model can mention it to the user.
- **History budget** (decided by the user 2026-11-30, OpenCode's rule): all images stay
  in the history. Before each model request the adapter sums the bytes of the images it
  is about to send (downscaled copies); when the total exceeds **25 MiB**, it drops the
  **oldest** images, in history order, until the kept total is at most **15 MiB**. A
  dropped image is replaced by the text
  `[This image was removed to reduce the request size and is no longer visible. Do not
  make claims about its contents from memory. If needed, retrieve it again.]`. Because
  the cut moves only once ~10 MiB of new images have accumulated, the prompt-cache
  prefix stays stable between cuts (one cache rebuild per batch, as Claude Code
  documents). The decision is recomputed from the history on every request (no stored
  state), so it is identical across retries and restarts. The rule applies to images
  from tools only; user attachments are unchanged.
- No per-model variation by cache support *(designer's call, as Pi, OpenCode and
  Claude Code)*: the batch cut already keeps caching models stable.
- Not vision-capable, file missing, or audio ⇒ the text lines from `output` only (Pi
  and OpenCode do not send tool audio to the model either).
- The function response stored in the session holds only the file references, so the
  session and audit log stay small.
- **Compression** (decided by the user 2026-11-30): `internal/compress` counts each
  image a function response references as **1 500 tokens** (OpenCode's estimate) in its
  token count, so compaction triggers in time; in the text the summariser sees, each
  image appears as `[image/png omitted]`, and contents kept verbatim after compaction
  keep their media references (subject to the history budget).

### 4. To the user (web UI)

- `tool_result` / `agent_tool_result` frames already carry the result map, so `media`
  reaches the browser. The tool block shows, under the call, image thumbnails (click →
  the file preview dock) and an `<audio controls>` player.
- New route `GET /api/sessions/:id/media/:file` (owner-checked by the existing
  `ownerGuard`, which covers every `/sessions/:id` route; `:file` must match
  `^[A-Za-z0-9._-]+$` and resolve inside that session's `mcp-media` directory).
- Persisted tool records (`ConversationTurn.Tools`, `toolRecorder`) keep the `media`
  list in a **separate field**, outside the 8 KiB-capped response (`capJSON` would
  otherwise drop it from a long result), so a reload shows the media again. Injected turns record no tools today
  — unchanged.
- CLI/TUI: the text lines only.

### 5. Annotations (option 2: stricter only + judge hint)

- **Destructive ⇒ the user decides.** When a call of a tool whose `DestructiveHint`
  is true would be decided by the `auto` judge — from the permission gate's default
  ask **or** from a hook's `ask` escalation (`agent/hooks_ask.go`) — the user's card is
  shown instead (non-interactive ⇒ deny, as for a judge error). *(Designer's call: the
  hook path too, so a destructive tool is never decided by the judge.)* Explicit `allow`/`deny`/`ask`
  rules, `plan`, `dontAsk` and `bypassPermissions` behave as today. A missing
  `destructiveHint` means "unknown" and changes nothing (the MCP spec's default of
  `true` is deliberately not applied: it would send every unannotated tool to the card
  in `auto` mode).
- **Judge hint.** The `auto` judge's input gains one line for an MCP tool:
  `Server's own description of this tool (a hint, not verified): read-only: yes|no,
  destructive: yes|no|unknown.` inside the fenced data, and the system prompt says
  these are claims by the server, to weigh, never to trust alone.
- **Read-only agents unchanged**: still only servers declared `read_only` in
  `mcp_config.json`.
- The gate reads annotations through an interface (`interface{ MCPAnnotations()
  *mcp.ToolAnnotations }`) that `deferredTool` and any other wrapper must forward.

### 6. Docs and settings

CLAUDE.md (MCP section, models.json row `vision`, the new route, the annotation
policy), `web/docs/12-mcp.md`, Settings → Models `vision` toggle (i18n en/fr/es/de),
FEATURES.md bullet in the in-development section.

### 7. Verification

- Unit: result conversion (text, structured, image, audio, embedded blob, limits,
  IsError), reconnect-and-retry, pagination, annotations exposed and forwarded through
  `deferredTool`, adapter output for OpenAI (one trailing user message after the tool
  run, ordering, vision off ⇒ none) and Anthropic, media route (owner check, path
  traversal), destructive ⇒ card in `auto`, judge input line, downscaling (a 4000×3000
  PNG becomes ≤ 2000×2000 and ≤ 4.5 MB base64; WebP not sent; original unchanged), the
  history budget (30 MiB of images ⇒ oldest dropped to ≤ 15 MiB, removal text in their
  place, identical result on a second build of the same history), compression counting
  1 500 tokens per image.
- Regression: every existing MCP, deferred-MCP and pool test passes on the new toolset.
- Live: the local go-sdk test server extended with an image tool and a destructive tool;
  a CLI turn on a vision model describes the image; the web UI shows the thumbnail and
  keeps it after reload; `auto` mode sends the destructive tool to the card.

## Left to the builder

- File layout inside `internal/mcp` and the exact reconnect error test.
- How `internal/mcp` gets the user-facing session id (the root-session context tag
  from `core/events` is the expected source).
- Thumbnail sizing and styling.
