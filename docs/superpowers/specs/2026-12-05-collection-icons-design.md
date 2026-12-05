# Collection icons — design

Date: 2026-12-05. Status: draft for approval.

## Intent

Each collection can show its own icon in place of the fixed folder glyph, so a
collection is recognised at a glance (with its colour). The user picks the icon
from a large stock catalogue (Lucide), with a search box and, at the top of the
picker, a few icons the AI suggests from the collection's name, its
instructions and the titles of its conversations.

## Goals

- Any user-created collection can have an icon chosen among ~2,500 Lucide icons.
- The icon is drawn wherever the collection's folder glyph is drawn today and
  keeps the collection's colour tint.
- The picker offers: a search box over the catalogue, a row of AI suggestions
  (about 8), and the full catalogue to scroll.
- Searching in another language than English still works: when the local search
  finds few results, Enter asks the model for icons matching the query.
- Works offline (vendored library, like Monaco and xterm).

## Non-goals

- Icons for General (it keeps its star, as it keeps no colour) or for sessions.
- User-uploaded icons, emojis, or other icon sets.
- Caching suggestions between picker openings (rejected approach B).

## Anti-goals

- A picker that blocks on the model: the catalogue and the search must be usable
  immediately; suggestions arrive when they arrive (or not at all).
- Loading the whole catalogue on every page load: the sprite is cached by the
  browser and the tags file is loaded only when the picker opens.
- An icon name reaching disk or the page without being checked against the
  catalogue.

## Constraints (from the project)

- Web UI: vanilla JS, no build step; vendored libraries are pinned in the
  Makefile and committed (`make vendor-monaco`, `make vendor-xterm`); CLAUDE.md
  asks to keep them current.
- Collections: names and colours live in `collections.json`
  ([internal/sessions/collections.go](../../../internal/sessions/collections.go)),
  colours are a palette token keyed by canonical name, migrated on rename and
  dropped on delete; routes in [server/collections.go](../../../server/collections.go);
  `collections_changed` keeps other browsers in sync; cookie mode stores one
  `collections.json` per user (`collectionsFor`).
- One-off model calls follow the `SuggestNextPrompt` / `EvaluateGoal` pattern:
  non-streamed, `evalModel` (`eval_model_ref` → leader), reasoning off
  (`ThinkingBudget: 0`), short timeout, no runner or event bus.
- All UI strings translated (en/fr/es/de), `make web-test` enforces the
  catalogue; tooltips via `data-tip`; spacing tokens (`spacing.test.mjs`).

## Approaches

The look (Lucide vs emojis) was decided by the user: **Lucide**, outline icons in
the style of the current glyphs, tinted by the collection's colour.

For the AI suggestions three ways were considered:

- **A. One model call each time the picker opens** — name + instructions + ~20
  conversation titles → ~8 Lucide names, filtered server-side against the
  catalogue. 1–2 s before the row appears; a tiny cost per opening. **Chosen**:
  picking an icon is rare, so per-opening cost is negligible and nothing can be
  stale.
- B. Same call, cached per collection and refreshed when the context or the
  conversations change: instant, but needs invalidation for a rare action.
- C. No model, local tag search with the name's words: free and instant, but
  Lucide tags are English and collection names are often French ("Veille"), so
  it finds almost nothing.

The search fallback (Enter asks the model when local results are few) was
proposed and accepted together with A.

## Design

### Library (vendored)

- `make vendor-lucide` (Makefile var `LUCIDE_VERSION`, 1.88.0) fetches
  `lucide-static` and writes into `web/lucide/`:
  - `sprite.svg` — the package's sprite as is (one `<symbol id="<name">` per
    icon, 640 KB, ~107 KB gzip), keeping its ISC licence comment;
  - `tags.json` — `{name: [tags…]}` minified (~410 KB), read only by the picker;
  - `LICENSE`.
  It also writes `internal/collicons/tags.json` (the same minified file),
  embedded with `go:embed`, so the server can validate names and rank icons by
  keyword without reading the web dir.
- Rendering: `<svg class="lucide-icon" viewBox="0 0 24 24" fill="none"
  stroke="currentColor" stroke-width="2" stroke-linecap="round"
  stroke-linejoin="round"><use href="assets/lucide/sprite.svg#<name>"/></svg>`.
  The symbols carry no paint attributes, so they inherit `currentColor` and the
  collection tint works as for the folder glyph. The href is resolved against
  `document.baseURI` (base-path deployments).
- `collectionGlyph(c)` returns this SVG when `c.icon` is set, else the folder
  (General: the star). Every place that draws a collection glyph goes through
  it: tree group header, draft picker's collection selector, Manage collections
  dialog, the env panel's collection row, the "Move to" menus.

### Storage and routes

- `collectionsFile` gains `Icons map[string]string \`json:"icons,omitempty"\``,
  handled exactly like `Colors`: keyed by canonical name, migrated by
  `RenameCollection`, dropped by `RemoveCollection` and by the orphan prune;
  accessors `CollectionIcons()` / `SetCollectionIcon(name, icon)` on the store
  (cookie mode: per-user store through `collectionsFor`).
- `internal/collicons`: `Valid(name) bool`, `Rank(keywords []string, n int)
  []string` (see Suggestions).
- **A saved name that a later Lucide version removed or renamed** (my call): it
  stays on disk, but `GET /api/collections` (and the context GET) return `icon`
  only when `collicons.Valid` accepts it, so the client draws the folder glyph.
  The stored value is kept, so a later bump that restores the name brings it
  back. No alias table. (The server decides because the client does not load
  `tags.json` at boot.)
- `GET /api/collections` rows carry `icon`. `POST /api/collections` and `PATCH
  /api/collections/:name` accept `icon` (empty clears it); an unknown name → 400.
  The change broadcasts `collections_changed` like a colour change.
- `GET /api/collections/:name/context` includes `icon`.

### Suggestions

- `POST /api/collections/:name/icon-suggestions` (POST because it costs a model
  call; owner-scoped like the other collection routes; also accepts a body
  `{name}` so the create dialog can ask for a collection not yet created) →
  `{icons: [names…]}`.
- `POST /api/icon-search` `{query}` → `{icons: [names…]}` for the search
  fallback.
- Both call `Manager.SuggestIconKeywords(ctx, input)` in `agent/`
  (new file `collection_icons.go`): one non-streamed call on `evalModel` (the
  current generation's, no session needed), reasoning off, 20 s timeout. Input:
  collection name, instructions (capped at 2,000 runes), the titles of its 20
  most recent non-hidden sessions — or, for a search, the query.
- **The model does not choose from memory** (my call, after the review: a small
  model with reasoning off knows few of the 2,500 names, and a French name would
  often give an empty row). It is asked for up to 12 short **English keywords**
  describing the subject (most fitting first), one per line; it may give a
  Lucide icon name as a keyword when it knows one. The server then ranks the
  catalogue with `collicons.Rank`: per keyword, an exact icon-name match scores
  highest, then an exact tag match, then a name containing the keyword; earlier
  keywords weigh more; an icon is counted once. The route returns the top 8
  (search fallback: top 24). Model failure → `{icons: []}` with 200 (the picker
  just shows no row); no caching.

### Picker

- `collectionDialog` gains an **Icon** field beside the colour swatches: a
  button showing the current icon (folder when none) that opens the picker
  (a nested `uiModalShell`, or an inline panel under the field — builder's call).
  The menu item "Change color…" becomes "Change icon and color…".
- Picker contents, top to bottom:
  1. Search box (focused). Local search over `tags.json`: a name match ranks
     above a tag match; prefix above substring; diacritics and case ignored.
  2. "Suggested" row: a skeleton while `icon-suggestions` runs, then up to 8
     icons; hidden when the call returns none. Hidden while searching.
  3. The grid: all icons (or the search results), lazily rendered in chunks as
     the user scrolls (2,500 `<use>` nodes at once is too many); each cell is a
     button with `data-tip` = the icon name.
  4. "No icon" (back to the folder) and the selected state.
- When the local search returns fewer than 6 results, the empty/short result
  area shows "Press Enter to ask the AI"; Enter calls `/api/icon-search` and
  shows its icons in a "Suggested for “…”" row above the local results.
- Keyboard: arrows move in the grid, Enter picks, Escape closes the picker
  only (the parent dialog stays).
- Choosing an icon only sets the dialog's value; Save writes it (PATCH/POST),
  like the colour.

### Docs, i18n, tests

- i18n keys under `collections.icon*` (en/fr/es/de).
- `web/docs/03-sessions.md` (collections), CLAUDE.md (session collections +
  vendored libraries table), `internal/features/FEATURES.md` (2.4 bullet).
- Go tests: icons map follows rename/delete/prune; routes reject unknown names;
  suggestion filtering keeps only valid names (fake model).
- Web tests: the search ranking (pure function in a small module, e.g.
  `web/icon-search.js`), and the i18n catalogue.

## Left to the builder

- Whether the picker is a nested modal or an inline panel of the collection
  dialog.
- Grid chunk size and cell size (on the spacing tokens).
- Exact prompt wording for the model.
