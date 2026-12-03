# Settings redesign — Plan 6: Automations

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace the bridged Automation editor with a rewritten **Automations** section. Today that editor is one long page: a Schedules list with an inline add form, a Loops list, and the Event subscriptions block. The new section has:
- one list of schedules, loops and event subscriptions;
- a page for a schedule or loop, with its runs;
- a page for an event subscription;
- the "new schedule" and "new event subscription" forms.

**Architecture:**
- **Client only.** The routes already exist and keep their contracts:
  - `/api/schedules*`: list, create, PATCH `{enabled?, spec?, prompt?}`, delete `?delete_runs=true`, run now, clear history, delete one run;
  - `/api/event-subscriptions*`: list `{subscriptions, servers}`, create, PATCH `{paused?, instructions?, squad?, collection?}`, delete;
  - `GET /api/mcp/:server/events`.
- **New plain-script modules** in the plan-1–5 pattern:
  - `automations-model.js` (pure): items, states, labels;
  - `automations.js`: the section.
- **The existing pure helpers in `web/event-subs.js` are reused, not copied:** `argumentFields`, `subscriptionSummary`, `subscriptionFilter`, `parseWatchCommand`.
- **Writes go through these routes, not the section store.** Every write is a deliberate action (Save, Run now, Pause/Resume, Delete), with a toast. The Pause/Resume toggle offers **Undo** (it sends the opposite PATCH). Delete asks first.
- **The live events refresh the list:** `schedule_run`, `schedule_changed`, `event_subscriptions_changed`, `event_delivered`. `window.Settings.refreshSchedules` / `refreshEventSubs` repaint the section when it is on screen.
- The legacy renderers stay in `settings.js`, unreachable, until plan 9.

**Tech Stack:** Vanilla JS (ES2020, no bundler); CSS in `web/css/settings/shell.css`; node `--test`; i18n JSON + `make i18n`. No Go changes.

**Spec:** `docs/superpowers/specs/2026-12-02-settings-redesign-design.md` — sections:
- Anti-goals;
- "List page anatomy": Automations, where attention = status not `active`, active = enabled schedules, live loops and active subscriptions, inactive = disabled / paused;
- "Detail page";
- "Saving".

**Builds on plans 1–5** (done on `feat/settings-redesign`):
- `OS.ui` widgets:
  - list and page: `renderListPage` (with `extraGroups`), `rowEl`, `detailPage`, `groupItems`, `filterItems`;
  - controls and feedback: `toast`, `editBlock`, `selectField`, `toggleField`;
  - leave guard: `pageDirty`, `confirmLeave`;
  - disabled menu items with `tip`.
- The shell: `registerSection`, `go` (with `route.tab`), `requestClose`.
- `OS.store.default.section("agent")`, read-only here, for the squad select.
- The Skills section, the model for a section that uses its own routes (no store):
  - forced load per visit, with a `renderSeq` guard;
  - `subscribe`-style repaint;
  - local `formDialog`;
  - delete confirms.
- Globals from app.js: `apiFetch`, `uiConfirm` (with its optional `checkbox` → `{ok, checked}`), `uiPrompt`, `tr`, `trN`, `selectSession(id)` (open a chat).
- Collections come from `GET /api/collections`.

## Global Constraints

- **Plan-1–5 constraints hold.**
  - No build step. Scripts load with `defer` in `web/index.html` and carry `?v=`: new scripts `?v=1`, before `assets/settings.js`; bump the `?v=` of every changed script and of `i18n/locales.js`.
  - Every string goes through `tr()`, in `web/i18n/{en,fr,es,de}.json`, then `make i18n`.
  - Left untranslated: cron specs, `/loop`, `/schedule`, `/watch`, server and event names, JSON.
  - Tooltips use `data-tip`, never `title`.
  - CSS uses tokens only, readable in `terracotta` and `terracotta-dark`.
  - Phone width (< 820px) is full-screen.
- **No write on a visit.** Opening the list and any page, then going back, sends only GETs.
- **Sessions produced by runs are the user's data.**
  - Deleting a schedule deletes its result sessions only when the user ticks "Also delete the result sessions" (`?delete_runs=true`), as the legacy editor does.
  - Clearing a schedule's history, or deleting one run, deletes the fresh per-run sessions. The server already scopes this to fresh sessions. The confirm says so.
  - A loop's bound session and a schedule's fixed target session are never deleted (server rule; the UI never offers it).
- **A chat-bound event subscription** (kind `chat`) is owned by the agent that created it. Its page offers Pause/Resume and Delete only, never an instructions edit, as the PATCH route enforces.
- **Server validation errors show inline** in the block that caused them. That covers a bad spec, a missing input, an unsupported server and a sign-in needed (422 with message). Nothing is written.
- **Item routes:** `schedule:<id>`, `loop:<id>`, `event:<id>`, `new:schedule`, `new:event`. The old id `automation` resolves to this section.
- Work on `feat/settings-redesign` in its worktree.

## Review Focus

1. **Deleting a schedule that has produced sessions.**
   - Without the checkbox, the result sessions stay.
   - With it, they are deleted.
   - A schedule with a fixed target session never offers the checkbox.

   Test: Task 1 (`deleteChoices`). Browser check in Task 3.
2. **A run arriving while a page is open.** A `schedule_run` event while the schedule page has unsaved spec or prompt text adds the run to the history. It never replaces the typed text. Browser check in Task 3.
3. **A bad spec.** Saving `every 5s` (below the 30-second floor) or a malformed cron shows the server's message inline. The schedule is unchanged. Browser check in Task 3.
4. **An event subscription that needs attention.**
   - A subscription in `needs_sign_in`, `needs_input` or `error` is listed under Needs attention, with its `last_error`.
   - Retry sends `PATCH {paused:false}`.

   Test: Task 1 (`subscriptionItems`). Browser check in Task 4.
5. **The new-subscription form loses nothing on a background refresh.** An `event_subscriptions_changed` event arriving while the form is half filled keeps every field, as the legacy form does. Browser check in Task 4.

---

### Task 1: Automations model (pure)

**Files:**
- Create: `web/settings/automations-model.js`
- Test: `web/tests/settings_automations_model.test.mjs`

**Interfaces:**
- **Consumes:** `OS.ui.groupItems` (view only), and `subscriptionSummary` / `subscriptionFilter` from `web/event-subs.js`, required lazily under node.
- **Produces** `scheduleItems(jobs)` → `Item[]` for the `kind === "schedule"` jobs.
  - `Item = {id: "schedule:<id>", kind: "schedule", name, meta, state, reason?, lastRun?, nextRun?, runs, maxRuns, squad?, target?}`.
  - `name` is the prompt's first line, cut to 80 characters.
  - `meta` = `<spec> · next <relative time of next_run>`, plus `· <runs>/<max_runs> runs` when `max_runs` > 0.
  - `state` is `attention` with reason `lastRunFailed` when the newest history record has `status === "error"`. Otherwise it is `active` when `enabled`, else `inactive`.
  - `target` = `session_id` when set; a fixed target is never deleted.
- **Produces** `loopItems(jobs)` → `Item[]` for the `kind === "loop"` jobs, with the same fields and the id `loop:<id>`. `meta` names the bound session's id.
- **Produces** `subscriptionItems(subs)` → `Item[]`.
  - `id: "event:<id>"`, `kind: "event"`, `subKind` `chat` | `standing`.
  - `name` = `<server> · <event>`.
  - `meta` = `subscriptionSummary(sub)`, plus `· last event <relative>` when present.
  - `state` is `attention` when `status` is `needs_sign_in`, `needs_input`, `error` or `expired`, with `reason` = that status and `error` = `last_error`. It is `inactive` when `paused` or `unsupported`, else `active`.
- **Produces** `deleteChoices(job)` → `{canDeleteRuns: boolean}`. It is true only for a schedule with no fixed `session_id` and at least one history record with a `session_id`.
- **Produces** `relativeTime(iso, now)` → a short string ("in 5 min", "2 h ago", "tomorrow 09:00"), in `Intl.RelativeTimeFormat` of the current locale. `now` is injectable for tests.
- **Produces** `automationsSearchEntries(items, labels)` → `[{label, path, keywords, route}]`. `labels` holds the translated tab names.
- **Exports:** `window.OmnisSettings.automationsModel` and `module.exports`.

- [ ] **Step 1: Write the failing tests:**
  - a schedule whose newest run failed is attention;
  - a disabled schedule is inactive;
  - `max_runs` shows in `meta`;
  - a loop gets the `loop:` id;
  - a subscription in `needs_sign_in` is attention with its `last_error`; a paused one is inactive; an `unsupported` one is inactive;
  - `deleteChoices`:
    - a schedule with a fixed target → false;
    - a fresh-session schedule with runs → true;
    - a loop → false;
  - `relativeTime` with a fixed `now`.
- [ ] **Step 2:** Run `node --test web/tests/settings_automations_model.test.mjs`. Expected: FAIL.
- [ ] **Step 3:** Implement. Add the `<script>` tag.
- [ ] **Step 4:** Run the file and `make web-test`. Expected: PASS.
- [ ] **Step 5:** Commit `feat(settings): automations model`.

### Task 2: Automations list page

**Files:**
- Create: `web/settings/automations.js`
- Modify:
  - `web/settings/nav.js`: `automations` is no longer bridged;
  - `web/settings/shell.js`: `refreshSchedules` / `refreshEventSubs` call the registered section's refresh when it is on screen, and fall back to legacy otherwise;
  - `web/index.html`, `web/i18n/*.json`, `web/css/settings/shell.css`.

**Interfaces:**
- **Produces** `registerSection("automations", {title, render(host, route), search, refresh()})`. Item routes go to the Task 3 and Task 4 renderers in the same file, through tiny placeholders until then.
- **Loading:** each visit force-loads, in parallel:
  - `GET /api/schedules`;
  - `GET /api/event-subscriptions` (a 503 means no watcher: hide the Events tab);
  - the agent doc, for squads;
  - `GET /api/collections`.
- **List:** `renderListPage` with the tabs Schedules / Loops / Events, remembered for the session, each grouped Needs attention / Active / Inactive.
  - **Schedule rows:**
    - badges: `Paused`, `Last run failed`;
    - primary action **Run now** (`POST /api/schedules/:id/run` → toast);
    - ⋯ menu: Open, Pause/Resume (`PATCH {enabled}`; toast with Undo), Delete. Delete uses `uiConfirm` with the checkbox only when `deleteChoices` says so; `?delete_runs=true` when it is ticked.
  - **Loop rows:** the same, plus **Open chat** (`selectSession(session_id)`).
  - **Event rows:**
    - kind badge (`chat` / `standing`) and a status badge;
    - primary action **Retry** when in attention (`PATCH {paused:false}`);
    - ⋯ menu: Open, Pause/Resume, Delete (confirm); **Open chat** for a chat subscription.
- **Section ⋯ menu:** **New schedule…** (route `new:schedule`), **New event subscription…** (route `new:event`, hidden without a watcher).
- **A hint under the list** names the chat commands: `/loop`, `/schedule`, `/watch`.
- **Live refresh:** `refresh()` reloads the data and repaints, keeping dirty edit blocks (`paintKeeping`). The shell calls it on `schedule_run`, `schedule_changed` and `event_subscriptions_changed` when the section is on screen.

- [ ] **Step 1:** Implement. Add i18n keys `set.auto.*`, reusing the wording of `set.sched.*` and `set.evsub.*`. Run `make i18n`.
- [ ] **Step 2: Browser check.** Use the plan-5 setup: the repo config as the system layer, a fresh temp home, no token, `env -u OMNIS_CONFIG_PATH`. Create a schedule with `/schedule every 1m say hi` in a chat, and a loop with `/loop 1m hi`. Then check:
  - both appear in the right tabs;
  - opening the list sends only GETs;
  - Run now creates a run, and the list refreshes with no reload;
  - Pause then Undo restores;
  - Delete of the schedule asks, with the checkbox once it has runs;
  - the Events tab is hidden when the server answers 503.
- [ ] **Step 3:** Run `make web-test`. Expected: PASS.
- [ ] **Step 4:** Commit `feat(settings): Automations list page`.

### Task 3: Schedule and loop page, new schedule

**Files:**
- Modify: `web/settings/automations.js` (or `automations-pages.js` if it passes ~1200 lines), `web/css/settings/shell.css`, `web/i18n/*.json`

**Interfaces:**
- **Page `schedule:<id>` / `loop:<id>`.**
  - Breadcrumb: Automations › name. Badges as on the row.
  - ⋯ menu: Run now, Pause/Resume, Delete (same confirms as the row).
  - **Definition block** (`editBlock`):
    - **When** (`spec`, text, with the hint "30m, every 2h, in 90m, at 09:00, or a cron expression");
    - **Prompt** (textarea).
    - Save sends `PATCH /api/schedules/:id {spec, prompt}` with only the changed keys. A 4xx shows the server's message inline and writes nothing.
  - **About block** (read-only):
    - next run and last run (relative time, full date in `data-tip`);
    - runs, and max runs;
    - squad (schedule);
    - target session or bound session (link → `selectSession`);
    - enabled state with a toggle that writes at once (Undo in the toast).
  - **Runs block:** the history, newest first.
    - Each run shows its status dot, time and note.
    - **Open** links to its session when it has one (`selectSession`).
    - Each run has a **×** that deletes that run, behind a confirm that says its result session is deleted too when it is a fresh per-run session.
    - **Clear runs** asks first, with the same wording.
  - **Live updates:** a refresh adds new runs and updates the next/last run without touching a dirty Definition block.
- **Page `new:schedule`:** one `editBlock`.
  - Fields: When, Prompt, Squad (select of visible squads + "Default for new chats"), Max runs (number, empty = unlimited).
  - Save sends `POST /api/schedules {kind:"schedule", spec, prompt, squad?, max_runs?}`, then routes to `schedule:<new id>`. A 4xx shows inline.
  - A loop cannot be created here (it is bound to a chat); the hint says so and points to `/loop`.

- [ ] **Step 1:** Implement. Add i18n keys. Run `make i18n`.
- [ ] **Step 2: Browser check** (same setup as Task 2):
  - edit a schedule's prompt and Save → one PATCH with only `prompt`;
  - a bad spec `every 5s` shows the server error inline and nothing changes;
  - with unsaved prompt text, trigger Run now from the ⋯ menu → the run appears in the history and the typed text stays;
  - delete one run → its session disappears from the sidebar;
  - Clear runs asks and clears;
  - New schedule with an empty prompt is refused inline; a valid one opens its page;
  - Escape with unsaved text asks;
  - phone width (390px) is readable.
- [ ] **Step 3:** Run `make web-test`. Expected: PASS.
- [ ] **Step 4:** Commit `feat(settings): schedule and loop page`.

### Task 4: Event subscription page, new subscription

**Files:**
- Modify: `web/settings/automations.js` (or the split file), `web/css/settings/shell.css`, `web/i18n/*.json`

**Interfaces:**
- **Page `event:<id>`.**
  - Breadcrumb: Automations › `<server> · <event>`. Badges: kind and status.
  - ⋯ menu: Pause/Resume, Delete; Open chat for a chat subscription.
  - **Status block:**
    - status, `last_error`, and last event;
    - Retry when in `needs_sign_in`, `needs_input` or `error`;
    - for `needs_sign_in`, a **Connect** button calling `window.mcpOAuthConnect(server)`.
  - **Filter block** (read-only): `arguments` and `match` as `subscriptionFilter` prints them.
  - **Standing only:** an `editBlock` for Instructions (textarea), Squad (select) and Collection (select). Save sends `PATCH /api/event-subscriptions/:id` with only the changed keys.
  - **Chat:** a line saying it was created by the agent in that chat and ends when it fires (`once`) or after 7 days.
- **Page `new:event`:** the legacy add form, ported.
  - Server select (from `servers` of the list response).
  - Event select (`GET /api/mcp/:server/events`): name, description, delivery.
  - Argument fields built from `argumentFields(inputSchema)`:
    - an enum becomes a select;
    - an array of enum becomes checkboxes;
    - a number, text or boolean becomes the matching input;
    - anything else becomes a JSON box;
    - plus a raw JSON box.
  - Match rows (path = value, add/remove).
  - Instructions, Squad, Collection.
  - Save sends `POST /api/event-subscriptions {server, event, arguments, match, instructions, squad, collection}`.
    - 409, 404 and 422 show the server's message inline.
    - Success routes to `event:<id>`.
  - **The form survives background refreshes**, as the legacy one does: keep its DOM node across `refresh()`, and do not rebuild it while it is dirty.

- [ ] **Step 1:** Implement, reusing `window.argumentFields` / `subscriptionSummary` from `web/event-subs.js`. Read the legacy `renderEventFields` / `renderEventSubs` in `web/settings.js` for the exact field handling and wording. Add i18n keys. Run `make i18n`.
- [ ] **Step 2: Browser check.** No real events server is required: use a stub HTTP MCP server, or check only what works without one. Check:
  - the Events tab and new-subscription form against a server that answers -32601: the "unsupported" message shows inline;
  - with a server whose events are listed (if available in the test setup), the argument fields render;
  - a half-filled form survives an `event_subscriptions_changed` refresh;
  - the page of a subscription in `needs_sign_in` shows Connect and Retry.

  Report honestly what could not be exercised without a real events server.
- [ ] **Step 3:** Run `make web-test`. Expected: PASS.
- [ ] **Step 4:** Commit `feat(settings): event subscription pages`.

### Task 5: Docs

**Files:**
- Modify:
  - `CLAUDE.md`:
    - "Settings dialog": the modules table gains `automations-model.js` and `automations.js`; Automations is rewritten, with its routes, the no-store rationale and the live refresh;
    - "Scheduled prompts": the Settings → Automation page description;
    - "MCP Events (poll)": the Web UI paragraph;
  - `web/docs/04-settings-panel.md`;
  - the `web/docs` pages that describe the Automation page.

- [ ] **Step 1:** Update the files above. Check every claim against the code.
- [ ] **Step 2:** Run `make web-test`. Expected: PASS.
- [ ] **Step 3:** Commit `docs(settings): Automations section`.

---

## Rulings made while planning

- **No conflict detection on schedules and subscriptions.** Their routes carry no ETag, and their only text fields belong to one item. A concurrent edit from another browser is last-write-wins, as today. Cost if wrong: an ETag on two more routes.
- **Undo only on Pause/Resume.** Everything else is a deliberate Save, Run or Delete. A Delete cannot be undone, since the result sessions may be gone. Cost if wrong: Undo to add on edits.
- **Loops are not created from Settings.** A loop belongs to a chat, and `/loop` in that chat creates it. Cost if wrong: one more form.
- **A schedule's target session and squad are not editable after creation.** The PATCH route takes only `enabled`, `spec` and `prompt`. Changing them means a new schedule. Cost if wrong: a server change.

## Left for later plans

- Deleting the legacy Automation renderers: plan 9.
