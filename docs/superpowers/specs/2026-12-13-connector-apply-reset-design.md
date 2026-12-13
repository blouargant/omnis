# Connector pages: Apply / Reset, visible sign-in

## Intent

On a connector's settings page (Settings → Connectors → an MCP server or an
A2A peer), two things confuse users:

- A select saves the instant it changes. Choosing "OAuth" in Sign-in has
  already written the config before anyone pressed anything.
- Once a server uses OAuth, the need to sign in is a small grey line near the
  bottom of the Authentication block, easy to miss.

Goals: every setting change on these pages goes through one **Apply**, with
**Reset** to drop the edits. Both buttons are always visible and disabled
until a field differs from the saved value. A server that needs a sign-in
says so at the top of its page.

Non-goals: the other Settings sections (agents, models, …) keep their
current behaviour; the inputs pages and the JSON pages keep their own
Save/Cancel. Anti-goal: an edit silently lost, or applied without the user
pressing Apply.

## Approaches

- **A, chosen: one form per page.** One Apply/Reset bar for the whole page,
  covering every field, selects and toggles included. One write, one reload.
- B: the same, across every Settings section. Larger, deferred: the bar is
  built so another section can adopt it later.
- C: Apply/Reset per block. Closer to today, but several Apply buttons on one
  page.

## Design

**A page form** (`OS.ui.pageForm`, new in `web/settings/ui.js`). It builds
field widgets (text, list, map, select, toggle: the same controls as
`editBlock`) that the page places in its own sections, and a bar:
Apply (primary) and Reset, plus an "Unsaved changes" note when dirty and an
inline error line. The bar sticks to the bottom of the page scroller.
Dirty = any field differs from its initial value (`diffDoc`, as `editBlock`).
The form joins the page dirty set, so leaving the page or closing Settings
with edits asks first, as today. `showIf(values)` hides a field from the draft
(its value is still sent).

**Apply** calls the page's `onApply(values)` once. The connector page turns
the changed fields into one store save of that entry, rename included (the
existing `saveEntry` path, extended to the General, Sign-in and Skills keys).
A check failing (empty URL/command, bad name) shows in the bar's error line;
nothing is written. On success the form takes the sent values as its new
initial ones. Reset puts every field back to its initial value.

**Which fields join the form**
- MCP: Type, Load tools, Apps, name, URL/headers or command/args/env,
  Sign-in, Client ID, Scopes, Skills mode.
- A2A: name, URL, description, squad, session name, headers, "Create
  session".

Type switches the Connection fields shown, and Sign-in shows Client ID and
Scopes, from the draft (before Apply).

**Stays immediate** (actions, not settings): Connect / Sign out, Skills Sync,
the environment actions (add, rename, default, delete, open), Duplicate,
Delete, Edit as JSON.

**Repaints** (another write, a sign-in finishing) rebuild the page from the
saved docs. A dirty form's draft is re-applied to the new form, so the edits
survive and it stays dirty; this replaces the "keep dirty blocks" logic on
these two pages.

**Sign-in visibility**
- A warning banner under the page header while the saved config uses OAuth
  and the caller is not signed in: "Sign-in needed — this server uses OAuth.
  [Connect]". It follows the same `src.oauth` state as the existing line.
- While the draft says OAuth but the saved config does not, a hint under
  Sign-in: "After Apply, you will need to sign in."
- After an Apply that changes Sign-in, the page reloads its sources
  (`refreshDetail`), so the banner shows at once.
- The existing line in the Authentication block stays.

## Left to the builder

The pure part goes in `connectors-model.js` with node tests: the entry edit
built from initial and applied values (`mcpPageEdit`, `a2aPageEdit`) and
whether the banner shows (`signInNeeded`). Wording in en/fr/es/de, docs
(`web/docs/04-settings-panel.md`), a FEATURES.md bullet, CLAUDE.md row update.
Undo stays on the store's toast after an Apply.

Known limit: switching Type from stdio to http in the draft shows the http
connection fields, but the Environments, Authentication and Skills sections
appear only after Apply (they act on the saved server).
