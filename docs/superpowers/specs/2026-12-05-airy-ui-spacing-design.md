# Airy UI — shared spacing and control base (design)

Date: 2026-12-05 · Status: approved — approach option 1, density « option 2 partout »

## Intent

The web UI feels too compact. The user names three places: the collection
**Edit context** dialog, the **sidebar**, and **buttons and dropdowns**, which
look narrow. They want the look and feel to follow basic UX rules rather than a
one-off padding bump.

Today spacing is hard-coded per component (≈ 8 000 lines of CSS over 23
partials): sidebar rows 22–26 px with 3 px padding, buttons 20–24 px tall with
1–3 px vertical padding and 11–12 px text, no shared button/select/input style,
~140 font sizes below 13 px. Only radius, font family, column width and topbar
height are tokens (`web/css/features/common.css`).

## Goals

- One set of **design tokens** in `common.css` (`:root`), theme-independent like
  the existing layout tokens:
  - spacing scale on a 4/8 px grid: `--space-1` 4 · `--space-2` 8 · `--space-3`
    12 · `--space-4` 16 · `--space-5` 20 · `--space-6` 24;
  - `--control-h: 32px` (buttons, selects, text inputs, the same height so they
    line up side by side), `--control-h-sm: 28px` for dense toolbars only;
  - `--row-h: 32px` for list rows (sidebar sessions, collection headers, memory
    rows, menu items);
  - type scale: `--fs-xs: 12px` (badges, counters, timestamps only), `--fs-sm:
    13px` (UI text, control labels, field labels), `--fs-md: 14px` (body text of
    lists and dialogs); answers keep `--answer-font-size` (16 px);
  - `--dialog-pad: 20px`, `--field-gap: 20px` (between fields/sections of a
    dialog), `--control-pad-x: 12px`.
- A **shared control base**: `.btn` (+ `.btn-primary`, `.btn-ghost`,
  `.btn-danger`), a base for `select` and text `input`/`textarea`, built on the
  tokens, with visible `:focus-visible` rings and hover/active/disabled states.
  Existing button classes adopt the base instead of each carrying its own
  height/padding.
- Apply it, in this order, to:
  1. the collection **Edit context** dialog (incl. memory list, drafting
     assistant pane, memory-only and review dialogs) and the shared
     `.user-cmd-modal-*` / `.ui-modal-*` dialogs it is built on;
  2. the **sidebar**: New chat, Search/Import actions, collection headers,
     session rows, pinned section, bulk-select bar, account button and menu;
  3. **buttons and dropdowns everywhere else** (composer menus, pane toolbar,
     context menus, settings dialog, env panel, tool blocks, ask-user card).
- Basic UX rules met: click targets ≥ 32 px on desktop (≥ 44 px under
  `pointer: coarse`, which `responsive.css` already partly does), no UI text
  under 13 px except badges/counters/timestamps (12 px), spacing on the 4/8 grid,
  consistent control height, visible keyboard focus.

## Non-goals

- No density preference (« Compact / Confortable ») now — the tokens make it a
  later, one-place addition.
- No colour, palette, theme or layout-structure change (columns, panes, env
  panel stay where they are). Themes keep defining colours only.
- The chat reading column, answer typography and the composer box keep their
  current sizes (the user did not name them, and they are already the least
  dense area).
- Monaco editor and xterm content are untouched.

## Anti-goals (would be a failure even if it works)

- Controls of different heights next to each other after the change.
- The sidebar showing so few sessions that it needs scrolling for a normal day:
  32 px rows ≈ +30 % height vs today; acceptable, but no extra vertical margins
  beyond the row height.
- Layouts that break: text clipped in a fixed-height row, dialogs overflowing
  their max height, the small-screen drawer (`responsive.css`) regressing.
- Tooltips, context menus or popovers drifting because their anchor sizes
  changed.

## Constraints

- No build step: plain CSS partials imported by `web/css/styles.css`; themes
  are linked after `styles.css` and some carry higher-specificity rules
  (see the `responsive.css` `!important` note in CLAUDE.md) — check themes do
  not override heights/paddings.
- Bump the `?v=` of any changed script in `web/index.html`; CSS partials are
  served `no-cache`, no `?v=` needed.
- `make web-test` must pass; its token test (`web/tests/`) asserts tokens have
  `:root` defaults — extend it for the new tokens.
- Keep the class names JS relies on (`.slash-menu-item`, `.folder-ctx-item`,
  `.session-actions`, …); the change is CSS plus, where a button lacks any class,
  adding `btn` in markup/JS.

## Approaches

1. **Shared base, then apply to the three areas** — tokens + control base,
   migrate the named areas then the rest. Consistent, density tunable in one
   place. **Chosen.**
2. Local touch-ups of the three areas only — fast, leaves the rest cramped and
   inconsistent; rejected (does not meet "basic UX rules").
3. Option 1 plus a Compact/Comfortable preference — deferred: can be layered on
   the tokens later.

## Decided values (from the mockup, « option 2 partout »)

Rows 32 px, controls 32 px, UI text 13 px / list text 14 px, dialog padding
20 px, 8 px between adjacent controls, 20 px between dialog sections. Mockup:
`.superpowers/brainstorm/1449562-1796466662/content/spacing.html` (not
committed).

## Answers after review

User decisions:

- **13 px floor scope**: hints and secondary text (field help, row/item
  sub-lines such as `.sx-meta`, tool-block summaries, dock labels, monospace
  snippets in dialogs) go to 13 px. **12 px stays allowed only** for badges,
  counters, timestamps/dates and keyboard-shortcut hints in menus.
- **Icon-only buttons** (row ⋮/delete, collection ＋/⋯, tab ×, copy, dialog ✕):
  the visible icon/box stays small (≈ 22–24 px), the **clickable area is
  32 px** through an invisible hit area (e.g. `::before` inset / negative
  margin), so session titles keep their width. Hover-reveal behaviour is kept.

Designer's calls (correct if wrong):

- **Opt-in control base**: the input/select/textarea base applies through
  classes (`.input`, `.select`, `.textarea`, and `.btn`), not bare element
  selectors, so Monaco's widgets, xterm's helper textarea, the visually-hidden
  ask-user radios and checkboxes are never restyled. Existing component classes
  (e.g. `.sx-input`, `.user-cmd-field input`) are rewritten to use the tokens or
  extend the base; JS-built controls that carry no class get one.
- **Composer**: only the popovers it opens (＋ menu, slash/`!`/`@` menus) are
  aired; the inline controls (＋, send/steer/stop, context ring, subtle "?")
  keep their current size, so the composer box height is unchanged.
- **Touch targets**: the existing `pointer: coarse` sizes in `responsive.css`
  (34–36 px) are left as they are; phone layout is out of scope. They must not
  shrink below the new desktop 32 px hit areas.
- No theme sets heights or paddings today (checked), so themes need no edit.

## Left to the builder

- Exact mapping of each existing rule onto the tokens, and which leftover
  per-component sizes stay (icons, the context ring, badges).
- Whether `--control-h-sm` is needed at all; use it only where a 32 px control
  would visibly crowd a toolbar (pane tab bar stays at `--topbar-h`).
- Verification: screenshots before/after of each area in the terracotta and
  terracotta-dark themes and at < 820 px, via the built-in browser.
- Document the tokens in CLAUDE.md ("Web UI look") and add a FEATURES.md bullet
  under the in-development minor.
