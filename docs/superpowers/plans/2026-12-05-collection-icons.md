# Collection Icons Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Let each user-created collection carry a Lucide icon, chosen in a searchable picker with AI-suggested icons.

**Architecture:** Lucide's sprite and tags are vendored under `web/lucide/` (tags also embedded in Go as `internal/collicons`). The icon name is stored per collection in `collections.json` beside the colour. A one-off model call turns the collection's context (or a search query) into English keywords, which `collicons.Rank` maps onto icons. The web picker searches `tags.json` locally and shows the suggestions.

**Tech Stack:** Go (gin, go:embed, genai via `model.LLM`), vanilla JS, node test runner, lucide-static 1.88.0 (ISC).

**Spec:** [docs/superpowers/specs/2026-12-05-collection-icons-design.md](../specs/2026-12-05-collection-icons-design.md)

## Global Constraints

- Lucide version pinned in the Makefile: `LUCIDE_VERSION ?= 1.88.0`; vendored files committed under `web/lucide/` (`sprite.svg`, `tags.json`, `LICENSE`) and `internal/collicons/tags.json`.
- General never has an icon (keeps its star).
- Icon name shape on disk: `^[a-z0-9][a-z0-9-]{0,63}$`; a route accepts only names `collicons.Valid` knows (400 otherwise); reads return `icon` only when `collicons.Valid` accepts it.
- Model call: `Manager.evalModel` on the current generation, `ThinkingBudget: 0`, 20 s timeout, non-streamed; instructions capped at 2,000 runes; 20 most recent non-hidden session titles; up to 12 keywords asked.
- Suggestions: top 8; search fallback: top 24; model failure ⇒ HTTP 200 `{icons: []}`; no caching.
- UI strings: i18n keys `collections.icon*` in en/fr/es/de, run `make i18n`; tooltips via `data-tip`; controls on spacing tokens (`web/tests/spacing.test.mjs`).
- Bump `?v=` of every changed script/CSS in `web/index.html`.
- Commits end with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.

## Review Focus

1. A model reply that is chatty (numbering, bullets, a sentence, quotes) — keywords must still be extracted (strip `-*•1.` prefixes, quotes, take lines ≤ 4 words). Test in Task 3.
2. Renaming a collection must keep its icon; deleting must drop it; a pruned/hand-edited orphan key must not survive. Test in Task 2.
3. A stored icon no longer in the catalogue reads as no icon (folder), without erroring. Test in Task 4.
4. Base-path deployment: the sprite `<use href>` must resolve under `OMNIS_SERVER_BASE_PATH`. Test in Task 5 (pure helper `spriteHref(base, name)`).
5. A search query with accents/case ("Écologie") must match like ASCII. Test in Task 5.

---

### Task 1: Vendor Lucide + `internal/collicons`

**Files:**
- Modify: `Makefile` (new `LUCIDE_VERSION`, target `vendor-lucide` next to `vendor-xterm`)
- Create: `web/lucide/sprite.svg`, `web/lucide/tags.json`, `web/lucide/LICENSE`, `internal/collicons/tags.json` (generated, committed)
- Create: `internal/collicons/collicons.go`, `internal/collicons/collicons_test.go`

**Interfaces:**
- Produces: `collicons.Valid(name string) bool`; `collicons.Rank(keywords []string, n int) []string`; `collicons.Count() int`.

- [ ] **Step 1: Makefile target.** `vendor-lucide`: `npm pack lucide-static@$(LUCIDE_VERSION)` into a temp dir, extract, copy `sprite.svg` and `LICENSE` to `web/lucide/`, write `tags.json` minified (`node -e` re-serialise with no spaces) to both `web/lucide/tags.json` and `internal/collicons/tags.json`. Run `make vendor-lucide`; expect 4 files, `internal/collicons/tags.json` ~410 KB.
- [ ] **Step 2: Failing tests** in `collicons_test.go`:
  - `TestCatalogueLoaded`: `Count() > 2000`; `Valid("folder")`, `Valid("leaf")` true; `Valid("nope-xyz")`, `Valid("")`, `Valid("../x")` false.
  - `TestRankExactNameFirst`: `Rank([]string{"leaf"}, 3)[0] == "leaf"`.
  - `TestRankEarlierKeywordWins`: `Rank([]string{"car", "leaf"}, 1)` returns `["car"]`.
  - `TestRankTagMatch`: `Rank([]string{"automobile"}, 5)` contains `"car"` (a tag of `car`).
  - `TestRankDedupAndLimit`: no duplicates; `len <= n`; unknown keywords only ⇒ empty, not nil-panic.
  - `TestRankCaseAndSpace`: `Rank([]string{" LEAF "}, 1)` == `["leaf"]`.
- [ ] **Step 3: Run** `go test ./internal/collicons/` — FAIL (package missing).
- [ ] **Step 4: Implement** `collicons.go`: `//go:embed tags.json`, parsed once (`sync.Once`) into `map[string][]string` + sorted names. `Rank` scoring per keyword k (lowercased, trimmed, empty skipped) at position i, weight `w = len(keywords) - i`: exact name `== k` → `100*w`; a tag `== k` → `10*w`; name contains k (k ≥ 3 chars) → `3*w`; name split on `-` has a part `== k` → `5*w`. Sum per icon; order by score desc, then name asc; first n with score > 0.
- [ ] **Step 5: Run** `go test ./internal/collicons/` — PASS.
- [ ] **Step 6: Commit** `feat(collicons): vendor Lucide icons and rank them by keyword`.

### Task 2: Store the icon per collection

**Files:**
- Modify: `internal/sessions/collections.go` (`collectionsFile.Icons`, prune, rename, remove, accessors)
- Test: `internal/sessions/collections_icon_test.go`

**Interfaces:**
- Produces: `func (c *Collections) CollectionIcons() (map[string]string, error)`; `func (c *Collections) SetCollectionIcon(name, icon string) error` (empty clears; shape-checked with `ValidCollectionIcon`); `func ValidCollectionIcon(icon string) bool` (`""` or `^[a-z0-9][a-z0-9-]{0,63}$`); package-level wrappers `CollectionIcons()`, `SetCollectionIcon()` like the colour ones.

- [ ] **Step 1: Failing tests** (use `CollectionsIn(t.TempDir())`):
  - `TestSetCollectionIcon`: add "Veille", set "leaf" → `CollectionIcons()["Veille"] == "leaf"`; set "" → key gone.
  - `TestCollectionIconRejectsBadShape`: `"../x"`, `"Leaf"`, `"a b"` → error.
  - `TestCollectionIconUnknownCollection`: error.
  - `TestRenameKeepsIcon`: rename "Veille"→"Watch" → icon under "Watch", not "Veille".
  - `TestRemoveDropsIcon`: remove → map empty.
  - `TestPruneDropsOrphanIcon`: write a file with `icons: {"Ghost": "leaf"}` and no Ghost collection, load+save via `SetCollectionColor` on another → "Ghost" gone.
- [ ] **Step 2: Run** `go test ./internal/sessions/ -run Icon` — FAIL.
- [ ] **Step 3: Implement**, mirroring `Colors` exactly (`pruneIconsLocked`, migrate in `RenameCollection`, delete in `RemoveCollection`, nil the map when empty).
- [ ] **Step 4: Run** `go test ./internal/sessions/` — PASS.
- [ ] **Step 5: Commit** `feat(sessions): store an icon per collection`.

### Task 3: Keyword suggestion model call

**Files:**
- Create: `agent/collection_icons.go`, `agent/collection_icons_test.go`

**Interfaces:**
- Consumes: `Manager.evalModel(ctx, inst)`, `Manager.Current()`.
- Produces: `type IconInput struct { Name, Instructions string; Titles []string; Query string }`; `func (m *Manager) SuggestIconKeywords(ctx context.Context, in IconInput) ([]string, error)`; `func parseIconKeywords(text string) []string`; `func buildIconRequest(in IconInput) *model.LLMRequest`.

- [ ] **Step 1: Failing tests**:
  - `TestParseIconKeywords`: input `"1. leaf\n- \"tree\"\n• Nature\n\nThe best icons are these ones for you\n"` → `["leaf","tree","nature"]` (lowercased, the >4-word sentence dropped, blank skipped, at most 12, deduped).
  - `TestBuildIconRequestCapsAndReasoningOff`: instructions of 3,000 runes appear truncated to 2,000 in the prompt; `ThinkingBudget` is 0; titles beyond 20 dropped; a `Query` input produces the search prompt (contains the query, not "Collection:").
  - `TestSuggestIconKeywordsUsesFakeModel`: with a fake `model.LLM` returning `"leaf\ntree"` (follow the fake used in `agent/goal_eval_test.go`), returns `["leaf","tree"]`.
- [ ] **Step 2: Run** `go test ./agent/ -run Icon` — FAIL.
- [ ] **Step 3: Implement.** Prompt (system instruction): the reader names the subject of a chat collection (or a search), answers with up to 12 short English keywords, one per line, most fitting first, a Lucide icon name allowed as a keyword, nothing else. User part: `Collection: <name>\nInstructions: <…>\nRecent conversations:\n- <title>…` or `Search: <query>`. 20 s timeout via `context.WithTimeout`.
- [ ] **Step 4: Run** `go test ./agent/ -run Icon` — PASS.
- [ ] **Step 5: Commit** `feat(agent): suggest icon keywords from a collection's context`.

### Task 4: Routes

**Files:**
- Modify: `server/collections.go` (list/create/patch/context GET: `icon`), `server/server.go` (register two routes)
- Create: `server/collection_icons.go`, `server/collection_icons_test.go`

**Interfaces:**
- Consumes: Task 1 `collicons.Valid/Rank`, Task 2 accessors, Task 3 `SuggestIconKeywords`.
- Produces: `POST /api/collections/:name/icon-suggestions` (body optional `{name}`; `:name` may be `_new` with body name for an uncreated collection) → `{icons}` top 8; `POST /api/icon-search {query}` → `{icons}` top 24. Seam `serverDeps`-level `iconKeywords func(context.Context, agent.IconInput) ([]string, error)` (defaults to `d.Manager.SuggestIconKeywords`) so tests inject a fake.

- [ ] **Step 1: Failing tests** (drive the real router like `server/collections_active_test.go`):
  - `TestCollectionIconPatchAndList`: PATCH `{icon:"leaf"}` → 200; GET `/api/collections` row has `icon:"leaf"`; PATCH `{icon:"nope-xyz"}` → 400; PATCH `{icon:""}` clears.
  - `TestCollectionIconCreate`: POST `{name:"Veille", icon:"leaf"}` → row has icon.
  - `TestStaleIconReadsAsNone`: write `icons:{"Veille":"not-an-icon"}` directly via `SetCollectionIcon` (shape-valid), GET → row has no `icon`; the file still holds it.
  - `TestIconSuggestions`: fake keywords `["leaf","tree"]` → `icons[0]=="leaf"`, len ≤ 8; fake error → 200 `{icons:[]}`.
  - `TestIconSearch`: fake `["car"]` → contains `"car"`, len ≤ 24; empty query → 400.
  - `TestIconSuggestionsGeneral` → 400 (General has no icon).
- [ ] **Step 2: Run** `go test ./server/ -run Icon` — FAIL.
- [ ] **Step 3: Implement.** Suggestions input: name, `ctxStoreFor(login).ReadInstructions(name)`, titles of the 20 most recently used non-hidden sessions whose effective collection is `name` (from `d.Registry.List()`, owner-filtered like the list route). PATCH/POST validate with `collicons.Valid`; writes broadcast `collections_changed` like the colour path. GET list + context GET filter through `collicons.Valid`.
- [ ] **Step 4: Run** `go test ./server/` — PASS.
- [ ] **Step 5: Commit** `feat(server): collection icon field and AI icon suggestions`.

### Task 5: Web — pure icon helpers

**Files:**
- Create: `web/icon-search.js` (loaded before app.js; `window.IconSearch`, `module.exports`)
- Test: `web/tests/icon_search.test.mjs`
- Modify: `web/index.html` (script tag)

**Interfaces:**
- Produces: `searchIcons(tags: {name: string[]}, query: string, limit: number) -> string[]`; `spriteHref(base: string, name: string) -> string`; `iconSvg(href: string) -> string` (the `<svg class="lucide-icon" …><use href="…"/></svg>` markup, escaped href).

- [ ] **Step 1: Failing tests**:
  - `searchIcons` ranks name prefix > name substring > tag match: tags `{leaf:["nature"], "leafy-green":[], tree:["leaf"]}`, query `"leaf"` → `["leaf","leafy-green","tree"]`.
  - accents/case: tags `{ecology:[]}`, query `"ÉCO"` → `["ecology"]`.
  - empty query → `[]`; limit respected.
  - `spriteHref("/omnis/", "leaf")` → `"/omnis/assets/lucide/sprite.svg#leaf"`; `spriteHref("/", "leaf")` → `"/assets/lucide/sprite.svg#leaf"`.
  - `iconSvg` escapes `"` and `<` in the href.
- [ ] **Step 2: Run** `node --test web/tests/icon_search.test.mjs` — FAIL.
- [ ] **Step 3: Implement** (normalise with `NFD` + strip `\p{M}`, lowercase).
- [ ] **Step 4: Run** `make web-test` — PASS.
- [ ] **Step 5: Commit** `feat(web): icon search and sprite helpers`.

### Task 6: Web — draw the icon everywhere

**Files:**
- Modify: `web/app.js` (`collectionGlyph`, tree group header `buildGroup`, manage dialog row, env-panel collection row, move-to menus), `web/css/features/collections.css` (`.lucide-icon` size 13 px like the folder)

**Interfaces:**
- Consumes: Task 5 `IconSearch.spriteHref/iconSvg`; collection objects now carry `icon`.
- Produces: `collectionGlyph(c)` returns the Lucide SVG when `c.icon`, else folder (General: star); `collectionGlyphByName(name)`.

- [ ] **Step 1: Implement.** Base for `spriteHref` = `document.baseURI` pathname. Replace every hand-written `ICON_FOLDER` used for a collection (tree header at `buildGroup`, manage dialog row, the "Move to" submenu items, draft picker, env panel collection row) by `collectionGlyph`.
- [ ] **Step 2: Verify in the browser** (temporary launch config on a scratch `OMNIS_HOME`, PATCH an icon via `fetch`): the tree, manage dialog and draft picker show the icon in the collection colour; reverting to no icon shows the folder. Revert `.claude/launch.json`.
- [ ] **Step 3: Run** `make web-test` — PASS.
- [ ] **Step 4: Commit** `feat(web): draw a collection's icon wherever its folder was`.

### Task 7: Web — the picker

**Files:**
- Modify: `web/app.js` (`collectionDialog` icon field; new `openIconPicker({current, collection, name}) -> Promise<string|null>`; menu label), `web/css/features/dialogs.css` (`.icon-picker-*`), `web/i18n/{en,fr,es,de}.json` + `make i18n`, `web/index.html` (`?v=` bumps)

**Interfaces:**
- Consumes: Task 4 routes, Task 5 `searchIcons`.
- Produces: `collectionDialog` resolves `{name, color, icon}`; `createCollection` / recolour path send `icon`.

- [ ] **Step 1: Implement the picker:** loads `assets/lucide/tags.json` once (cached in memory); search box focused; "Suggested" row with skeleton → `POST /api/collections/<name>/icon-suggestions` (`_new` + body name in the create dialog; skipped when the name is empty), hidden when empty or while searching; grid rendered in chunks of 120 via an `IntersectionObserver` sentinel; "No icon" cell; < 6 local results ⇒ hint "Press Enter to ask the AI" and Enter → `POST /api/icon-search` → "Suggested for “…”" row; arrows move focus in the grid, Enter picks, Escape closes the picker only. Cells: `button` with `data-tip` = name, on `--control-h` sizing.
- [ ] **Step 2: i18n keys** (en/fr/es/de): `collections.icon`, `collections.iconChoose`, `collections.iconNone`, `collections.iconSearch`, `collections.iconSuggested`, `collections.iconSuggestedFor`, `collections.iconAskAi`, `collections.iconNoResult`, `collections.changeIconColor` (replaces the "Change color…" label key; remove the old key if unused). Run `make i18n`.
- [ ] **Step 3: Run** `make web-test` — PASS (i18n catalogue + spacing).
- [ ] **Step 4: Verify in the browser** with a real eval model: create "Veille" → suggestions appear; search "voiture" → few results, Enter → AI row contains a car icon; Save → icon in tree; another browser tab updates via `collections_changed`. Revert `.claude/launch.json`.
- [ ] **Step 5: Commit** `feat(web): icon picker with search and AI suggestions`.

### Task 8: Docs

**Files:**
- Modify: `web/docs/03-sessions.md`, `CLAUDE.md` (Session collections: icon storage + routes; Vendored frontend library table: Lucide row + `make vendor-lucide`), `internal/features/FEATURES.md` (2.4 bullet "Collection icons")

- [ ] **Step 1: Write the three updates.**
- [ ] **Step 2: Run** `go test ./internal/features/` and `make web-test` — PASS.
- [ ] **Step 3: Commit** `docs: collection icons`.
