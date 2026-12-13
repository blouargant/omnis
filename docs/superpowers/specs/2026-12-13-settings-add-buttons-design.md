# Settings: visible, contextual "Add" buttons — design

## Why
Adding an item in Settings (an MCP server, an A2A peer, a skill, a command…) is
hidden in the ⋯ menu next to the filter, mixed with secondary entries (inputs,
Edit as JSON). Users do not find it. An empty list says only "Nothing here yet".

## Goals
- Every Settings list shows its add action as a visible button next to the
  filter, matching the active tab.
- An empty list (or a tab with no item) shows an empty state: one sentence of
  explanation and the add buttons.
- The ⋯ menu keeps only secondary actions.

## Non-goals
- No change to the add flows themselves (dialogs, pages, routes, store).
- No change to detail pages.

## Approaches
1. **Shared options on `renderListPage`** (chosen): `primaryActions` (buttons
   beside the filter; an action with `items` opens a small menu) and
   `emptyState` (`{text, actions}`), filled by each section per tab. One
   rendering, one look, every list.
2. Each section inserts its own buttons into the page after rendering (as the
   notes are added today): eight different implementations, drift.
3. A single global "+" in the dialog header: not contextual, same discovery
   problem as ⋯.

## Per list (button → ⋯ keeps)
| List | Tab | Primary button(s) | Empty-state text | ⋯ keeps |
|---|---|---|---|---|
| Connectors | All | "+ Add" menu: MCP server / A2A peer / Import MCP JSON | Connect a tool server (MCP) or another agent (A2A) | inputs, JSON |
| | MCP | + Add MCP server, Import JSON | | |
| | A2A | + Add A2A peer | | |
| Agents & squads | Agents | + New agent, Import | | Fleet settings, JSON |
| | Squads | + New squad | | |
| | Plugins | none | Plugins are installed by an administrator under /etc/agentskills/claude | |
| Skills & commands | Skills | + New skill, Upload archive | | Browse registries |
| | Commands | + New command | | |
| Automations | Schedules | + New schedule | | |
| | Loops | none | Start a loop from a chat with /loop | |
| | Events | + New subscription (when the watcher runs) | | |
| Models | Providers | + Add provider | | General, JSON |
| | Models | + Add model | | |
| Permissions | — | "+ Add rule" menu: Deny / Ask / Allow | | JSON |
| Hooks | — | + Add hook | | JSON |
| Registries | — | + Add registry | | Reindex |

The "Browse registries" footer link stays where it is today.

## Look
Primary button = `.btn .btn-sm` (controls.css), accent for the first action,
ghost for the others; height `--control-h`, same row as the filter. Empty state
centred in the list area, text `--fs-sm`, buttons below. Labels are i18n keys
(en/fr/es/de); empty-state texts are new keys.

## Builder's calls
- An empty list hidden by the filter keeps the plain "No match" note (not the
  empty state).
- Narrow screens: the buttons wrap under the filter.
- Tests: node test on a pure helper deciding which actions/empty state a tab
  shows, plus the existing `make web-test`.
