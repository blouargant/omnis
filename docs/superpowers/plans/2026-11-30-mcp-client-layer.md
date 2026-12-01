# omnis MCP Client Layer Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace ADK's `mcptoolset` with omnis's own MCP toolset so images/audio returned by MCP tools reach a vision model (downscaled, under a history budget) and the user (web UI), and tool annotations tighten permissions in `auto` mode.

**Architecture:** `internal/mcp` gets its own toolset on the go-sdk (session, reconnect, conversion, media stored as session files referenced from the result map). `core/llm` adapters turn those references into images for vision models (OpenAI: one user message after the tool run; Anthropic: blocks in `tool_result`), downscaling copies and dropping the oldest under a byte budget. `internal/compress` counts and elides them. The server and web UI record and show them. The permission gate and hook path send destructive tools to the user's card instead of the `auto` judge.

**Tech Stack:** Go 1.26.10, github.com/modelcontextprotocol/go-sdk v1.9.0, google.golang.org/adk/v2 v2.8.0, Go standard library `image`, `image/png`, `image/jpeg`, `image/gif` (no new dependency), vanilla JS web UI.

**Spec:** [docs/superpowers/specs/2026-11-30-mcp-client-layer-design.md](../specs/2026-11-30-mcp-client-layer-design.md)

## Global Constraints

- No new Go module dependency. Image work uses the standard library only.
- Everything that works today keeps working: transports, `${input:}`, `requires`, the pool, `CachedToolset`, deferred MCP tools, read-only filtering, permissions; every existing MCP/deferred/pool test passes.
- Annotations only tighten: `readOnlyHint` never mounts a server on a read-only agent and never skips a confirmation.
- Media bytes are never put in the result map, the session, the audit log or an SSE frame: only references.
- Media files: `paths.UploadsDir()/<session>/mcp-media/<call-id>-<index>.<ext>`; storage cap **20 MiB** per block.
- Model copy: at most **2000×2000 px** and **4.5 MB of base64**; GIF → PNG first; PNG still too big → JPEG; WebP or anything that cannot fit → not sent to the model.
- History budget: images sent > **25 MiB** ⇒ drop oldest until ≤ **15 MiB**; removal text verbatim: `[This image was removed to reduce the request size and is no longer visible. Do not make claims about its contents from memory. If needed, retrieve it again.]`
- Compression counts **1 500** tokens per image reference; summary text shows `[<mime> omitted]`.
- `vision` model flag: absent ⇒ false; shipped `config/models.json` sets it on `premium` only.
- Destructive (`DestructiveHint` true) + a call the `auto` judge would decide (gate default-ask or hook `ask`) ⇒ user's card; non-interactive ⇒ deny. Missing `destructiveHint` ⇒ unknown, no change.
- i18n en/fr/es/de for every new web string; `make i18n`; bump `?v=` of changed scripts in `web/index.html`. English only in FEATURES.md, CLAUDE.md, web/docs.

## Review Focus

1. **A history whose images were all produced before a hot-reload or restart** (files present, session reseeded text-only): the adapters must not crash on references to missing files — they send the text line. Test in Task 5 (`TestMediaMissingFileFallsBackToText`).
2. **Two tool messages of one assistant turn, each with images, followed by a user message** (OpenAI path): exactly one synthetic user message after the tool run, and the real user message after it — never a user message between two tool messages. Test in Task 5 (`TestOpenAIToolImagesOneMessageAfterRun`).
3. **A stdio MCP server that exits and is called again**: the next call reconnects with a fresh process. Test in Task 1 (`TestStdioTransportReconnects`).
4. **A media file name crafted to escape the session directory** (`../`, absolute, encoded): the route refuses it, and another user's session media are 404 in cookie mode. Test in Task 7 (`TestToolMediaRouteRefusesTraversal`, `TestToolMediaRouteOwnerScoped`).
5. **A result with both `structuredContent` and an image**: the output is the structured content and the image is still kept in `media` (Claude Code once lost images in this case). Test in Task 3 (`TestRunKeepsMediaWithStructuredContent`).

---

### Task 1: Stdio transports reconnect with a fresh process

**Files:** Modify `internal/mcp/mcp.go` (`buildTransport`), `internal/mcp/inputs.go` (`lazyTransport.Connect`); Test `internal/mcp/transport_test.go` (new).

**Interfaces:** Produces: every transport the pool builds can `Connect` more than once; for stdio each `Connect` starts a new `exec.Cmd` (same command, args, env).

- [ ] **Step 1: Tests**
  - `TestStdioTransportReconnects`: build the stdio transport for a tiny test server (a `TestMain` re-exec helper in the test binary serving one tool with the go-sdk), `Connect`, close the connection, `Connect` again → second session lists the tool.
  - `TestLazyTransportReconnects`: same through `newLazyTransport` (no inputs to resolve) — the template resolution runs once, the command starts twice.
- [ ] **Step 2: Run** `go test ./internal/mcp/ -run Reconnects` — Expected: FAIL (`exec: already started` or equivalent).
- [ ] **Step 3: Implement** a `commandTransport` in `internal/mcp` whose `Connect` builds a fresh `exec.Cmd` from the stored `Server` and delegates to a new `mcp.CommandTransport`; `buildTransport` returns it for stdio; `lazyTransport` keeps its resolved `Server` and builds a transport per `Connect` (resolution and dependency gate stay once).
- [ ] **Step 4: Run** `go test ./internal/mcp/` — Expected: PASS.
- [ ] **Step 5: Commit** `fix(mcp): stdio servers can reconnect (fresh process per connect)`

### Task 2: omnis MCP toolset replacing mcptoolset

**Files:** Create `internal/mcp/toolset.go`, `internal/mcp/toolset_test.go`; Modify `internal/mcp/pool.go` (`Acquire`), `internal/mcp/mcp.go` (`buildToolset`, `Config.Toolsets`); Modify `agent/deferred_tools.go` (forward annotations).

**Interfaces:**
- Consumes: transports from Task 1; `CachedToolset` (unchanged, wraps the new toolset).
- Produces:
  - `type serverToolset struct` implementing `tool.Toolset` and `io.Closer`; `func newServerToolset(name string, client *mcp.Client, transport mcp.Transport) *serverToolset`.
  - `type mcpTool struct` implementing `runnableTool` (`Name`, `Description`, `IsLongRunning`, `Declaration`, `ProcessRequest` packing itself with `toolutils.PackTool`, `Run`) and `MCPAnnotations() *mcp.ToolAnnotations`.
  - `type AnnotatedTool interface { MCPAnnotations() *mcp.ToolAnnotations }` exported from `internal/mcp`.
  - `deferredTool.MCPAnnotations()` forwarding to its inner tool when it implements `AnnotatedTool` (nil otherwise).
  - Spec note: a `deferred: true` server that was never woken lists no tools, so its tools have no annotations until loaded — nothing to forward.
- Behaviour: lazy connect; one reconnect-and-retry when a call fails with a closed connection (`mcp.ErrConnectionClosed`, `io.EOF`, or a jsonrpc "connection closed" error, as ADK's `shouldRefreshConnection`); `ListTools` with cursor pagination; declaration = `Name`, `Description`, `ParametersJsonSchema: InputSchema`, `ResponseJsonSchema: OutputSchema`; `Run`: `CallTool`, `IsError` ⇒ error `Tool execution failed. Details: <text>`; else `{"output": structuredContent}` when present, else `{"output": <text of blocks>}`. In this task image/audio blocks render as `[image <n>: <mime>, <size>]` / `[audio <n>: <mime>, <size>]` (Task 3 adds storage).

- [ ] **Step 1: Tests** (go-sdk in-memory transport `mcp.NewInMemoryTransports` with a test server):
  - `TestToolsetListsWithPagination` (server with > 1 page), `TestToolDeclarationSchemas`, `TestRunTextAndStructured`, `TestRunIsErrorReturnsError`, `TestRunReconnectsOnce` (close the server side after the first call; second call succeeds; a third failure mode that is not a closed connection is returned as is), `TestToolAnnotationsExposed` (`ReadOnlyHint`, `DestructiveHint` pointer), `TestDeferredToolForwardsAnnotations`.
- [ ] **Step 2: Run** `go test ./internal/mcp/ ./agent/ -run 'Toolset|Declaration|RunText|RunIsError|RunReconnects|Annotations'` — Expected: FAIL.
- [ ] **Step 3: Implement**; `Pool.Acquire` uses `newServerToolset` with the client it already builds (keeping the `ToolListChangedHandler` → `Invalidate`); `Close` closes the session; `Config.Toolsets()` uses the same toolset.
- [ ] **Step 4: Run** `go test -race ./internal/mcp/ ./agent/` then `go test ./...` — Expected: PASS (all existing MCP/deferred/pool tests unchanged).
- [ ] **Step 5: Commit** `feat(mcp): omnis-owned MCP toolset (replaces mcptoolset)`

### Task 3: Media storage and the `media` result field

**Files:** Create `core/toolmedia/toolmedia.go` (+ `_test.go`), `internal/mcp/media.go`, `internal/mcp/media_test.go`; Modify `internal/mcp/toolset.go` (`Run`); Modify `internal/cli/cli.go`, `internal/tui/tui.go` (plant the root-session tag).

**Interfaces:**
- Produces:
  - Leaf package `core/toolmedia` (imports only the standard library), shared by `internal/mcp`, `core/llm`, `internal/compress` and `server`: `type MediaRef struct { Kind, MIME, File, Path string; Bytes int64; Index int }` with JSON tags `kind`, `mime`, `file`, `path`, `bytes`, `index` (`Kind` is `"image"` or `"audio"`); `const Key = "media"`; `func Refs(response map[string]any) []MediaRef` parsing either a `[]MediaRef` or the `[]any` of maps a JSON round trip produces.
  - Result map key `toolmedia.Key`: `[]toolmedia.MediaRef`.
  - `const MaxMediaBytes = 20 << 20`.
  - Media dir: `filepath.Join(paths.UploadsDir(), sessionID, "mcp-media")`; session id = `events.RootSessionFromContext(ctx)`, else the tool context's `SessionID()`; file name `<call-id>-<index>.<ext>` (call id sanitised to `[A-Za-z0-9_-]`; ext from MIME: png, jpg, gif, webp, wav, mp3, ogg, else `bin`).
- `output` lines: stored media `[image <n>: <mime>, <KB> KB, saved to <path>]`; over the cap `[image <n>: not kept, <MB> MB > 20 MB]`. `EmbeddedResource` blobs with `image/*` or `audio/*` MIME are media; other blobs keep today's text.
- CLI and TUI call `events.WithRootSession(ctx, sessionID)` on the run context before each turn (as `server/sse.go` does).

- [ ] **Step 1: Tests**: `TestRunStoresImageAndReturnsRef` (file exists with the bytes, ref fields, output line), `TestRunAudioRef`, `TestRunEmbeddedImageBlob`, `TestRunOverCapNotStored`, `TestRunKeepsMediaWithStructuredContent` (Review Focus 5), `TestRefsParsesMaps` (in `core/toolmedia`), `TestMediaFileNameSanitised` (call id `a/../b` → no `/` in name, stays in the dir).
- [ ] **Step 2: Run** `go test ./internal/mcp/ -run 'Media|RunStores|RunAudio|RunEmbedded|RunOverCap|RunKeeps'` — Expected: FAIL.
- [ ] **Step 3: Implement**; CLI/TUI tag.
- [ ] **Step 4: Run** `go test ./internal/mcp/ ./internal/cli/ ./internal/tui/` — Expected: PASS.
- [ ] **Step 5: Commit** `feat(mcp): keep tool images/audio as session files referenced from the result`

### Task 4: Model copy of an image (downscale, convert, cache)

**Files:** Create `core/llm/toolimage.go`, `core/llm/toolimage_test.go`.

**Interfaces:**
- Produces: `func modelImage(path, mime string) (data []byte, outMIME string, note string, err error)` — returns the bytes to send (≤ 2000×2000 px, base64 length ≤ 4.5 MB = 4 718 592 chars), or empty data with a `note` such as `not sent to the model (format)` / `not sent to the model (too large)`. Caches the copy as `<path>.model.<ext>` next to the original (reused when newer than the original). Never modifies the original.
- Algorithm: decode PNG/JPEG/GIF (GIF: first frame → PNG); if within both caps, send the original bytes; else scale by area averaging to fit 2000×2000 keeping the aspect ratio; encode in the original format (GIF → PNG); if still over the byte cap and PNG, encode JPEG quality 85; if still over, JPEG quality 70; else note `too large`. WebP/other ⇒ note `format`.

- [ ] **Step 1: Tests**: `TestModelImageSmallUnchanged` (bytes identical), `TestModelImageDownscalesLargePNG` (4000×3000 → ≤ 2000×2000, aspect kept within 1 px, base64 ≤ cap, original file unchanged, cache file created and reused), `TestModelImageGIFToPNG`, `TestModelImageWebPNotSent`, `TestModelImageNoisyPNGFallsBackToJPEG` (random-noise 2000×2000 PNG over the cap → JPEG under it).
- [ ] **Step 2: Run** `go test ./core/llm/ -run ModelImage` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** same — Expected: PASS.
- [ ] **Step 5: Commit** `feat(llm): downscaled model copy of tool images`

### Task 5: Adapters send tool images (vision flag, history budget)

**Files:** Create `core/llm/toolmedia.go`, `core/llm/toolmedia_test.go`; Modify `core/llm/llm.go` (`Selection.Vision`), `core/llm/openai.go` (`toMessages`), `core/llm/anthropic.go` (tool_result content), `agent/runtime_config.go` (`ModelEntry.Vision *bool` → `RuntimeModelConfig/RuntimeAgentConfig.Vision bool` → `llm.Selection.Vision`, plumbed like `DisableStreaming`), `config/models.json` (`"vision": true` on `premium`).

**Interfaces:**
- Consumes: `toolmedia.Refs` (Task 3), `modelImage` (Task 4).
- Produces:
  - `func planToolImages(contents []*genai.Content) map[*genai.FunctionResponse][]plannedImage` — walks contents in order, collects image refs of every function response, loads the model copy (`modelImage`), and applies the budget: if the sum of base64 sizes > 25 MiB, mark the oldest as removed until the kept sum ≤ 15 MiB. `plannedImage{Ref, Data, MIME, Removed bool, Note string}`. Pure function of the history and the files: same input ⇒ same plan.
  - `const removedImageText = "[This image was removed to reduce the request size and is no longer visible. Do not make claims about its contents from memory. If needed, retrieve it again.]"`
- OpenAI (`Selection.Vision` true): after the consecutive `tool` messages that follow one assistant message, append ONE `user` message: per kept image a text part `Image <n> returned by <tool> (call <id>):` then an `image_url` data URL; per removed image the removal text. No images ⇒ no message. Vision false ⇒ nothing added (the tool message text already has the lines).
- Anthropic (vision true): `tool_result` content becomes an array: the text block, then image blocks (`source.type: base64`), removed images as text blocks with the removal text. Vision false ⇒ string content as today.
- Gemini: unchanged (text lines); note in the code that it is a follow-up.

- [ ] **Step 1: Tests**: `TestPlanToolImagesBudget` (fake files: 30 MiB of images → oldest removed until ≤ 15 MiB; second call identical), `TestOpenAIToolImagesOneMessageAfterRun` (Review Focus 2: assistant with 2 calls, 2 tool messages with images, then a real user message → order assistant, tool, tool, synthetic user, user), `TestOpenAIVisionOffAddsNothing`, `TestAnthropicToolResultImageBlocks`, `TestMediaMissingFileFallsBackToText` (Review Focus 1), `TestVisionFlagPlumbed` (models.json entry with `vision: true` reaches `Selection.Vision`; absent ⇒ false).
- [ ] **Step 2: Run** `go test ./core/llm/ ./agent/ -run 'PlanToolImages|ToolImages|VisionOff|ToolResultImage|MissingFile|VisionFlag'` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test ./core/llm/ ./agent/ ./internal/mcp/` then `go test ./...` — Expected: PASS.
- [ ] **Step 5: Commit** `feat(llm): send MCP tool images to vision models under a history budget`

### Task 6: Compression counts and elides tool images

**Files:** Modify `internal/compress/tokens.go` (`CountPart`), the text the summariser sees (`internal/compress/passes.go` / `compress.go` where a function response is serialised); Test `internal/compress/media_test.go` (new).

**Interfaces:** Consumes `toolmedia.Refs`. `CountPart` adds **1 500** per image ref of a function response (audio refs add nothing). The summariser's text shows each image ref as `[<mime> omitted]` instead of the ref JSON.

- [ ] **Step 1: Tests**: `TestCountPartAddsImageTokens` (a response with 2 image refs counts 3 000 more than the same response without `media`), `TestSummaryTextElidesMedia`.
- [ ] **Step 2: Run** `go test ./internal/compress/ -run 'ImageTokens|ElidesMedia'` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test ./internal/compress/` — Expected: PASS.
- [ ] **Step 5: Commit** `feat(compress): count and elide MCP tool images`

### Task 7: Server route, persisted records, web UI

**Files:** Create `server/tool_media.go`, `server/tool_media_test.go`; Modify `server/server.go` (route), `server/tool_record.go` + `internal/sessions/history.go` (`ToolCallRecord.Media []toolmedia.MediaRef` `json:"media,omitempty"`, filled from the response's `media` before `capJSON`), `web/app.js` (tool block media), a CSS partial under `web/css/features/` (thumbnails/player), `web/i18n/*.json`, `web/index.html` (`?v=`).

**Interfaces:**
- Route `GET /api/sessions/:id/media/:file` (`handleToolMedia`): 404 unless the session exists (and, in cookie mode, `ownerGuard` passes — it covers `/sessions/:id` routes); `:file` must match `^[A-Za-z0-9._-]+$`, contain no `..`, and resolve (after `filepath.Clean` and symlink eval) inside `UploadsDir()/<id>/mcp-media`; serves with the file's content type. (The existing `/sessions/:id/media?path=` route stays unchanged.)
- Web: in `tool_result` / `agent_tool_result` handling and in history replay (`renderHistoryTurn`), when the result (or the record's `media`) lists media: images as thumbnails (max 240 px wide) fetched with the auth header as blob URLs, a click opens the file preview dock on the ref's `path`; audio as `<audio controls>` with a blob URL. CLI/TUI unchanged.

- [ ] **Step 1: Tests**: `TestToolMediaRouteServesFile`, `TestToolMediaRouteRefusesTraversal` (Review Focus 4: `..%2Fx`, `..`, absolute, a symlink to outside), `TestToolMediaRouteOwnerScoped` (cookie mode: other owner ⇒ 404; drive the real router like `server/identity_scope_test.go`), `TestToolRecordKeepsMediaPastCap` (response with 20 KiB output + media ⇒ record has `media`).
- [ ] **Step 2: Run** `go test ./server/ -run 'ToolMedia|KeepsMedia'` — Expected: FAIL.
- [ ] **Step 3: Implement** route, record field, web rendering, i18n (`chat.toolMedia.*`), `make i18n`, `?v=` bumps.
- [ ] **Step 4: Run** `make test && make web-test` — Expected: PASS.
- [ ] **Step 5: Commit** `feat(web): show MCP tool images and audio`

### Task 8: Annotations: destructive ⇒ card in auto; judge hint

**Files:** Modify `core/permissions/permissions.go` (gate auto path ~l.1036), `agent/hooks_plugin.go` (hook ask → judge ~l.240), `agent/auto_mode.go` (`runAutoJudge` input + `autoSystemPrompt`); Tests in `core/permissions/` and `agent/`.

**Interfaces:**
- Consumes `mcp.AnnotatedTool` (Task 2); a sleeping-server or static tool has no annotations ⇒ unknown. `core/permissions` must not import `internal/mcp`: define the same one-method interface locally (`interface{ MCPAnnotations() *mcp.ToolAnnotations }` uses the go-sdk type, which `core/permissions` may import) or pass a `func(tool.Tool) (readOnly bool, destructive *bool)` in `PluginConfig` — implementer's choice, stated in the report.
- Gate: in `DecisionAsk && v.DefaultAsk && mode == ModeAuto` — when the tool is destructive (`DestructiveHint != nil && *DestructiveHint`), skip the judge: non-interactive ⇒ deny with `DeniedPrefix + " <tool>: destructive tool, needs the user's confirmation"`; else fall through to the user's card. Same rule on the hook path before calling `perm.Judge`.
- Judge input: for a tool with annotations, add inside the fenced data the line `Server's own description of this tool (a hint, not verified): read-only: yes|no, destructive: yes|no|unknown.`; `autoSystemPrompt` gains one sentence: these are the server's claims, to weigh, never to trust alone. `TestAutoSystemPromptAllowsIntermediateSteps` keeps passing.

- [ ] **Step 1: Tests**: `TestAutoModeDestructiveGoesToCard` (judge not called, asker called), `TestAutoModeDestructiveNonInteractiveDenies`, `TestAutoModeUnannotatedStillJudged` (nil `DestructiveHint`), `TestHookAskDestructiveSkipsJudge`, `TestJudgeInputHasAnnotationHint`, `TestReadOnlyHintDoesNotLoosen` (read-only hint + default mode ⇒ still asks).
- [ ] **Step 2: Run** `go test ./core/permissions/ ./agent/ -run 'Destructive|Unannotated|AnnotationHint|ReadOnlyHint'` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test ./core/permissions/ ./agent/` — Expected: PASS.
- [ ] **Step 5: Commit** `feat(permissions): destructive MCP tools go to the user in auto mode; annotations as judge hints`

### Task 9: Settings, docs, live check

**Files:** `web/settings.js` (Models card `vision` toggle; `server/provider_models.go` maps LiteLLM `supports_vision` → `vision` in the auto-fill), `web/i18n/*.json`, `web/docs/12-mcp.md`, `internal/features/FEATURES.md` (bullet in the existing in-development section), `CLAUDE.md` (MCP section: own toolset, media flow and limits, route, annotation policy, `vision` in the models.json row, stdio reconnect fix).

- [ ] **Step 1: Test** `TestProviderModelInfoMapsVision` (fake `/model/info` with `supports_vision: true` → `vision: true` in the returned model fields).
- [ ] **Step 2: Implement** auto-fill + toggle (persist only when true, like other optional flags) + i18n + docs.
- [ ] **Step 3: Live check** (controller): the local go-sdk test server extended with `screenshot` (returns a 3000×2000 PNG) and `delete_everything` (`destructiveHint: true`); CLI one-shot on `premium` asks to describe the screenshot → the answer describes it; web UI shows the thumbnail and keeps it after reload; `auto` mode calling `delete_everything` shows a card.
- [ ] **Step 4: Run** `make test && make web-test` — Expected: PASS.
- [ ] **Step 5: Commit** `docs: MCP tool media and annotations; vision model flag`
