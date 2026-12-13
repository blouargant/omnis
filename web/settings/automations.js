// The Automations page of the Settings dialog: durable schedules, the loops of
// open chats and MCP event subscriptions in one list (Schedules / Loops / Events
// tabs), the section actions (new schedule, new event subscription) and the item
// pages (schedule:<id>, loop:<id>, event:<id>, new:schedule, new:event).
// Automations do not use the section store: they go through /api/schedules and
// /api/event-subscriptions. The agent doc (squads) and /api/collections are
// only read, for the item pages.
// Loaded after settings/shell.js and settings/automations-model.js.
(function () {
  "use strict";

  const OS = (window.OmnisSettings = window.OmnisSettings || {});
  const M = OS.automationsModel;
  const T = (key, vars) => (typeof tr === "function" ? tr(key, vars) : key);
  const agentH = () => OS.store.default.section("agent");
  const go = (route) => OS.shell && OS.shell.go(route);
  const enc = encodeURIComponent;
  const asArr = (v) => (Array.isArray(v) ? v : []);

  const svg = (inner) => `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${inner}</svg>`;
  const ICONS = {
    schedule: svg(`<circle cx="12" cy="12" r="9"/><polyline points="12 7 12 12 15 14"/>`),
    loop: svg(`<polyline points="17 1 21 5 17 9"/><path d="M3 11V9a4 4 0 0 1 4-4h14"/><polyline points="7 23 3 19 7 15"/><path d="M21 13v2a4 4 0 0 1-4 4H3"/>`),
    event: svg(`<path d="M18 8a6 6 0 0 0-12 0c0 7-3 9-3 9h18s-3-2-3-9"/><path d="M13.73 21a2 2 0 0 1-3.46 0"/>`),
  };

  function el(tag, cls, text) {
    const e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text != null) e.textContent = text;
    return e;
  }

  // ---- the tab, remembered for the browser session ----
  const TAB_KEY = "agent_settings_automations_tab";
  const TABS = ["schedules", "loops", "events"];
  let tabMem = "schedules";
  function getTab() {
    let t = tabMem;
    try { t = sessionStorage.getItem(TAB_KEY) || tabMem; } catch (_) { /* no storage */ }
    if (!TABS.includes(t)) t = "schedules";
    if (t === "events" && !src.watcher) t = "schedules";
    return t;
  }
  function setTab(t) {
    tabMem = t;
    try { sessionStorage.setItem(TAB_KEY, t); } catch (_) { /* no storage */ }
  }
  const TAB_OF = { schedule: "schedules", loop: "loops", event: "events" };

  // ---- sources ----
  // jobs: /api/schedules (error says why when it failed); subs/servers:
  // /api/event-subscriptions, watcher false on a 503 (no event watcher on this
  // server: the Events tab is hidden); squads: the agent doc; collections.
  const src = { jobs: [], error: null, subs: [], servers: [], watcher: false, subsError: null, squads: [], collections: [] };

  async function readError(r) {
    let j = null;
    try { j = await r.json(); } catch (_) { /* no body */ }
    return { body: j || {}, message: (j && (j.error || j.message)) || "HTTP " + r.status };
  }

  async function fetchJobs() {
    try {
      const r = await apiFetch("/api/schedules");
      if (!r.ok) throw new Error((await readError(r)).message);
      const j = await r.json();
      src.jobs = asArr(j && j.jobs);
      src.error = null;
    } catch (e) {
      src.error = (e && e.message) || String(e);
    }
  }
  async function fetchSubs() {
    try {
      const r = await apiFetch("/api/event-subscriptions");
      if (r.status === 503) { src.watcher = false; src.subs = []; src.servers = []; src.subsError = null; return; }
      // Any other failure: the watcher may well be there, so the Events tab
      // stays and its error note says why it is empty.
      src.watcher = true;
      if (!r.ok) throw new Error((await readError(r)).message);
      const j = await r.json();
      src.subs = asArr(j && j.subscriptions);
      src.servers = asArr(j && j.servers);
      src.subsError = null;
    } catch (e) {
      // A network error: the watcher may well be there, keep the tab and the note.
      src.watcher = true;
      src.subsError = (e && e.message) || String(e);
    }
  }
  async function fetchSquads() {
    try { await agentH().load({ force: true }); } catch (_) { /* keep an earlier copy */ }
    const d = agentH().doc();
    src.squads = asArr(d && d.squads);
  }
  async function fetchCollections() {
    try {
      const r = await apiFetch("/api/collections");
      if (!r.ok) return;
      const j = await r.json();
      src.collections = asArr(j && j.collections);
    } catch (_) { /* keep an earlier copy */ }
  }
  // Every visit reloads the four, in parallel. Read only.
  function fetchAll() { return Promise.all([fetchJobs(), fetchSubs(), fetchSquads(), fetchCollections()]); }

  const labels = { t: (key, vars) => T(key, vars) };
  const scheduleList = () => M.scheduleItems(src.jobs, undefined, labels);
  const loopList = () => M.loopItems(src.jobs, undefined, labels);
  const eventList = () => (src.watcher ? M.subscriptionItems(src.subs, undefined, labels) : []);
  const jobOf = (it) => src.jobs.find((j) => j && it.kind + ":" + j.id === it.id);
  const subOf = (it) => src.subs.find((s) => s && "event:" + s.id === it.id);
  const rawId = (it) => it.id.slice(it.id.indexOf(":") + 1);

  // ---- the page on screen ----
  // current: {host, kind: "list"|"item", route, loading}.
  let current = null;
  let renderSeq = 0;
  const onPage = () => current && current.host.isConnected;

  const isDirtyBlock = (b) => {
    const a = b.querySelector(":scope > .sx-edit-actions");
    return !!a && !a.hidden;
  };
  // paintKeeping rebuilds a page, keeping the edit blocks with unsaved edits
  // and the scroll position.
  function paintKeeping(host, paintFn) {
    const keep = {};
    for (const b of host.querySelectorAll(".sx-edit-block[data-block-key]")) {
      if (isDirtyBlock(b)) keep[b.dataset.blockKey] = b;
    }
    const scroller = host.closest(".settings-page-body");
    const top = scroller ? scroller.scrollTop : 0;
    paintFn();
    const placed = new Set();
    for (const b of host.querySelectorAll(".sx-edit-block[data-block-key]")) {
      const old = keep[b.dataset.blockKey];
      placed.add(b.dataset.blockKey);
      if (old && old !== b) b.replaceWith(old);
    }
    // The job is gone (a one-time schedule that ran) while its prompt was being
    // edited: keep the typed text visible and copyable rather than dropping it.
    const lost = keep.definition && !placed.has("definition") ? keep.definition.querySelector("textarea") : null;
    if (lost && lost.value.trim()) {
      const box = el("div", "sx-auto-lost");
      box.appendChild(el("p", "settings-hint", T("set.auto.lostPrompt")));
      const ta = el("textarea", "sx-input");
      ta.readOnly = true;
      ta.rows = 5;
      ta.value = lost.value;
      box.appendChild(ta);
      host.appendChild(box);
    }
    if (scroller) scroller.scrollTop = top;
  }

  function paintCurrent() {
    const cur = current;
    if (!cur) return;
    if (cur.kind === "list") paintList(cur.host);
    else paintItem(cur.host, cur.route);
  }

  // refresh reloads the data and repaints the page on screen (the shell calls it
  // on schedule_run, schedule_changed and event_subscriptions_changed). Calls
  // arriving while one runs are folded into one more pass.
  let refreshing = null;
  let refreshAgain = false;
  async function refresh() {
    if (!onPage()) return;
    if (refreshing) { refreshAgain = true; return refreshing; }
    refreshing = (async () => {
      try {
        do {
          refreshAgain = false;
          const cur = current;
          await fetchAll();
          if (cur !== current || !onPage() || cur.loading) continue;
          paintKeeping(cur.host, paintCurrent);
        } while (refreshAgain && onPage());
      } finally { refreshing = null; }
    })();
    return refreshing;
  }

  // ---- actions ----
  const failed = (e) => OS.ui.toast(T("set.auto.actionFailed", { error: (e && e.message) || String(e) }));

  async function send(path, opts) {
    const r = await apiFetch(path, opts);
    if (!r.ok && r.status !== 204) throw new Error((await readError(r)).message);
    return r;
  }

  async function runNow(it) {
    try {
      await send("/api/schedules/" + enc(rawId(it)) + "/run", { method: "POST" });
      OS.ui.toast(T("set.auto.runStarted", { name: it.name }));
    } catch (e) { failed(e); }
    // The job changed server-side (runs, next run) before its schedule_run
    // event, which only comes when the turn ends (or never without the stream).
    await refresh();
  }

  // setJobEnabled pauses or resumes a schedule or loop; the toast offers Undo.
  async function setJobEnabled(it, enabled, undoable) {
    try {
      await send("/api/schedules/" + enc(rawId(it)), { method: "PATCH", body: JSON.stringify({ enabled }) });
    } catch (e) { failed(e); await refresh(); return; }
    OS.ui.toast(T(enabled ? "set.auto.resumed" : "set.auto.pausedToast", { name: it.name }), undoable === false ? {} : {
      actionLabel: T("set.auto.undo"),
      onAction: () => setJobEnabled(it, !enabled, false),
    });
    await refresh();
  }

  async function deleteJob(it) {
    const job = jobOf(it) || {};
    const choices = M.deleteChoices(job);
    const loop = it.kind === "loop";
    const res = await uiConfirm({
      title: T(loop ? "set.auto.deleteLoopTitle" : "set.auto.deleteTitle"),
      message: T(loop ? "set.auto.deleteLoopMsg" : "set.auto.deleteMsg", { spec: job.spec || it.name }),
      confirmText: T("set.auto.delete"),
      cancelText: T("common.cancel"),
      danger: true,
      checkbox: choices.canDeleteRuns ? { label: T("set.auto.deleteWithRuns"), checked: false } : undefined,
    });
    const ok = choices.canDeleteRuns ? !!(res && res.ok) : !!res;
    if (!ok) return false;
    const withRuns = choices.canDeleteRuns && res.checked;
    try {
      await send("/api/schedules/" + enc(rawId(it)) + (withRuns ? "?delete_runs=true" : ""), { method: "DELETE" });
      OS.ui.toast(T("set.auto.deleted", { name: it.name }));
    } catch (e) { failed(e); await refresh(); return false; }
    await refresh();
    return true;
  }

  // setSubPaused pauses or resumes a subscription (resume also retries one that
  // needs attention: the server polls it at once).
  async function setSubPaused(it, paused, toastKey, undoable) {
    try {
      await send("/api/event-subscriptions/" + enc(rawId(it)), { method: "PATCH", body: JSON.stringify({ paused }) });
    } catch (e) { failed(e); await refresh(); return; }
    OS.ui.toast(T(toastKey, { name: it.name }), undoable ? {
      actionLabel: T("set.auto.undo"),
      onAction: () => setSubPaused(it, !paused, paused ? "set.auto.resumed" : "set.auto.pausedToast", false),
    } : {});
    await refresh();
  }

  async function deleteSub(it) {
    const ok = await uiConfirm({
      title: T("set.auto.deleteEventTitle"),
      message: T("set.auto.deleteEventMsg", { name: it.name }),
      confirmText: T("set.auto.delete"),
      cancelText: T("common.cancel"),
      danger: true,
    });
    if (!ok) return false;
    try {
      await send("/api/event-subscriptions/" + enc(rawId(it)), { method: "DELETE" });
      OS.ui.toast(T("set.auto.deleted", { name: it.name }));
    } catch (e) { failed(e); await refresh(); return false; }
    await refresh();
    return true;
  }

  function openChat(sid) {
    if (sid && typeof selectSession === "function") selectSession(sid);
  }

  // ---- rows ----
  function jobBadges(it, job) {
    const out = [];
    if (job && !job.enabled) out.push({ text: T("set.auto.badge.paused"), tone: "neutral" });
    if (it.reason === "lastRunFailed") out.push({ text: T("set.auto.badge.lastRunFailed"), tone: "error" });
    return out;
  }

  // jobMenu is the ⋯ menu of a schedule or loop (row or page).
  function jobMenu(it, job, opts) {
    const o = opts || {};
    const menu = [];
    if (!o.page) menu.push({ label: T("set.auto.open"), onClick: () => go({ section: "automations", item: it.id }) });
    if (o.page) menu.push({ label: T("set.auto.run"), onClick: () => runNow(it) });
    if (it.kind === "loop" && job && job.session_id) menu.push({ label: T("set.auto.openChat"), onClick: () => openChat(job.session_id) });
    const enabled = !!(job && job.enabled);
    menu.push({ label: T(enabled ? "set.auto.pause" : "set.auto.resume"), onClick: () => setJobEnabled(it, !enabled) });
    menu.push({ label: T("set.auto.delete"), danger: true, onClick: async () => {
      if (await deleteJob(it) && o.page) go({ section: "automations" });
    } });
    return menu;
  }

  function renderJobRow(it) {
    const job = jobOf(it);
    const open = () => go({ section: "automations", item: it.id });
    return OS.ui.rowEl({
      icon: ICONS[it.kind],
      name: it.name,
      badges: jobBadges(it, job),
      meta: it.meta,
      action: { label: T("set.auto.run"), onClick: () => runNow(it) },
      menu: jobMenu(it, job),
      onOpen: open,
    });
  }

  const STATUSES = ["active", "paused", "needs_sign_in", "needs_input", "unsupported", "error", "expired"];
  function statusLabel(st) {
    return STATUSES.includes(st) ? T("set.auto.status." + st) : String(st || "");
  }
  function subBadges(it, sub) {
    const st = (sub && sub.status) || "";
    const tone = st === "error" || st === "expired" ? "error"
      : it.state === "attention" ? "warn" : st === "active" ? "info" : "neutral";
    return [
      { text: T("set.auto.kind." + it.subKind), tone: "neutral" },
      { text: statusLabel(st), tone },
    ];
  }
  const RETRYABLE = { needs_sign_in: 1, needs_input: 1, error: 1 };

  function subMenu(it, sub, opts) {
    const o = opts || {};
    const menu = [];
    if (!o.page) menu.push({ label: T("set.auto.open"), onClick: () => go({ section: "automations", item: it.id }) });
    if (it.subKind === "chat" && sub && sub.session_id) menu.push({ label: T("set.auto.openChat"), onClick: () => openChat(sub.session_id) });
    const paused = !!sub && sub.status === "paused";
    // An expired subscription is gone server-side on any PATCH: delete only.
    if (!sub || sub.status !== "expired") menu.push({
      label: T(paused ? "set.auto.resume" : "set.auto.pause"),
      onClick: () => setSubPaused(it, !paused, paused ? "set.auto.resumed" : "set.auto.pausedToast", true),
    });
    menu.push({ label: T("set.auto.delete"), danger: true, onClick: async () => {
      if (await deleteSub(it) && o.page) go({ section: "automations" });
    } });
    return menu;
  }

  function renderSubRow(it) {
    const sub = subOf(it);
    const open = () => go({ section: "automations", item: it.id });
    const meta = [it.meta, it.error].filter(Boolean).join(" · ");
    return OS.ui.rowEl({
      icon: ICONS.event,
      name: it.name,
      badges: subBadges(it, sub),
      meta,
      action: sub && RETRYABLE[sub.status]
        ? { label: T("set.auto.retry"), onClick: () => setSubPaused(it, false, "set.auto.retrying", false) }
        : null,
      menu: subMenu(it, sub),
      onOpen: open,
    });
  }

  // addActions are the visible add buttons of a tab. Loops have none: a loop
  // is started with /loop in the chat it belongs to.
  function addActions(tab) {
    if (tab === "schedules") return [{ label: T("set.auto.newSchedule"), onClick: () => go({ section: "automations", item: "new:schedule" }) }];
    if (tab === "events" && src.watcher) return [{ label: T("set.auto.newEvent"), onClick: () => go({ section: "automations", item: "new:event" }) }];
    return [];
  }

  // ---- list page ----
  let filterText = "";
  function paintList(host) {
    const tab = getTab();
    const tabs = [
      { id: "schedules", label: T("set.auto.tab.schedules") },
      { id: "loops", label: T("set.auto.tab.loops") },
    ];
    if (src.watcher) tabs.push({ id: "events", label: T("set.auto.tab.events") });
    const items = tab === "events" ? eventList() : tab === "loops" ? loopList() : scheduleList();
    OS.ui.renderListPage(host, {
      filterPlaceholder: T("set.auto.filter"),
      tabs,
      activeTab: tab,
      onTab: (id) => { setTab(id); paintList(host); },
      primaryActions: addActions(tab),
      emptyState: { text: T("set.auto.empty." + tab) },
      groups: OS.ui.groupItems(items, (it) => it.state),
      renderRow: tab === "events" ? renderSubRow : renderJobRow,
    });
    const page = host.querySelector(".sx-list");
    const filter = page.querySelector(".sx-filter");
    if (filter) {
      filter.addEventListener("input", () => { filterText = filter.value; });
      if (filterText) {
        filter.value = filterText;
        filter.dispatchEvent(new Event("input"));
      }
    }
    const groups = page.querySelector(".sx-groups");
    const addNote = (text, cls) => page.insertBefore(el("p", "settings-hint sx-conn-note" + (cls ? " " + cls : ""), text), groups);
    const err = tab === "events" ? src.subsError : src.error;
    if (err) addNote(T("set.auto.loadFailed", { error: err }), "is-error");
    page.appendChild(el("p", "settings-hint sx-auto-hint", T("set.auto.hint")));
  }

  async function renderList(host, route) {
    const seq = ++renderSeq;
    const cur = { host, kind: "list", route, loading: true };
    current = cur;
    // The tab hint (a search entry) applies once: a later re-render of the same
    // route (the assistant) keeps the tab picked since.
    if (route && route.tab) { setTab(route.tab); delete route.tab; }
    filterText = ""; // a new visit starts unfiltered
    host.innerHTML = "";
    host.appendChild(el("div", "sx-meta", T("set.overview.loading")));
    await fetchAll();
    cur.loading = false;
    if (seq !== renderSeq || !host.isConnected) return;
    paintList(host);
  }

  // ---- item pages: schedule:/loop: (definition, about, runs), new:schedule,
  // event: (status, filter, settings or chat) and new:event ----
  const crumbs = (extra) => [{ label: T("settings.nav.automations"), onClick: () => go({ section: "automations" }) }].concat(extra);

  function notFoundPage(host, kind) {
    OS.ui.detailPage(host, {
      crumbs: crumbs([{ label: T("set.auto.notFoundTitle") }]),
      title: T("set.auto.notFoundTitle"),
      description: T(kind === "schedule" ? "set.auto.notFoundSchedule" : "set.auto.notFound"),
    });
    const desc = host.querySelector(".sx-detail-desc");
    if (desc) desc.classList.add("is-error");
  }

  const keyed = (key, blk) => { blk.dataset.blockKey = key; return blk; };

  // timeEl: a relative time with the full date in its tooltip ("never" when unset).
  function timeEl(iso, cls) {
    const rel = M.relativeTime(iso);
    const s = el("span", cls || "sx-auto-info-value", rel || T("set.auto.never"));
    if (rel) s.setAttribute("data-tip", new Date(iso).toLocaleString(window.I18N && I18N.locale));
    return s;
  }

  function infoRow(label, value) {
    const row = el("div", "sx-auto-info");
    row.appendChild(el("span", "sx-auto-info-label", label));
    row.appendChild(typeof value === "string" ? el("span", "sx-auto-info-value", value) : value);
    return row;
  }

  function chatLink(sid) {
    const b = el("button", "sx-auto-link", sid);
    b.type = "button";
    b.addEventListener("click", () => openChat(sid));
    return b;
  }

  const squadLabel = (name) => name || T("set.auto.defaultSquad");

  // definitionBlock edits a schedule's or loop's spec and prompt. Save sends
  // only the changed keys; the server's refusal (a bad spec) shows inline.
  function definitionBlock(it, job) {
    let base = { spec: String(job.spec || ""), prompt: String(job.prompt || "") };
    return keyed("definition", OS.ui.editBlock({
      title: T("set.auto.definition"),
      fields: [
        { key: "spec", label: T("set.auto.when"), hint: T("set.auto.whenHint"), value: base.spec },
        { key: "prompt", label: T("set.auto.prompt"), kind: "textarea", rows: 6, value: base.prompt },
      ],
      onSave: async (v) => {
        const spec = String(v.spec || "").trim();
        const prompt = String(v.prompt || "").trim();
        if (!spec || !prompt) return { ok: false, reason: "invalid", message: T("set.auto.needBoth") };
        const body = {};
        if (spec !== base.spec.trim()) body.spec = spec;
        if (prompt !== base.prompt.trim()) body.prompt = prompt;
        if (!Object.keys(body).length) return { ok: true };
        let r;
        try {
          r = await apiFetch("/api/schedules/" + enc(rawId(it)), { method: "PATCH", body: JSON.stringify(body) });
        } catch (e) {
          return { ok: false, reason: "invalid", message: (e && e.message) || String(e) };
        }
        if (!r.ok) return { ok: false, reason: "invalid", message: (await readError(r)).message };
        base = { spec, prompt };
        OS.ui.toast(T("set.auto.saved", { name: it.name }));
        // Not awaited: the block is marked saved before the repaint replaces it.
        refresh();
        return { ok: true };
      },
    }));
  }

  function aboutBlock(it, job) {
    const box = el("div", "sx-auto-about");
    const loop = it.kind === "loop";
    box.appendChild(infoRow(T("set.auto.nextRun"), timeEl(job.next_run)));
    box.appendChild(infoRow(T("set.auto.lastRun"), timeEl(job.last_run)));
    const done = el("span", "sx-auto-info-value", String(job.runs || 0));
    done.setAttribute("data-tip", T("set.auto.runsDoneTip"));
    box.appendChild(infoRow(T("set.auto.runsDone"), done));
    const max = Number(job.max_runs) || 0;
    box.appendChild(infoRow(T("set.auto.maxRuns"), max > 0 ? String(max) : T("set.auto.unlimited")));
    if (!loop) box.appendChild(infoRow(T("set.auto.squad"), squadLabel(job.squad)));
    if (job.session_id) box.appendChild(infoRow(T(loop ? "set.auto.boundSession" : "set.auto.targetSession"), chatLink(job.session_id)));
    else if (!loop) box.appendChild(infoRow(T("set.auto.targetSession"), T("set.auto.freshSession")));
    box.appendChild(OS.ui.toggleField({
      label: T("set.auto.enabled"),
      hint: T("set.auto.enabledHint"),
      checked: !!job.enabled,
      onChange: (on) => setJobEnabled(it, on),
    }));
    return box;
  }

  async function deleteRun(it, job, run) {
    const ok = await uiConfirm({
      title: T("set.auto.deleteRunTitle"),
      message: T(M.runDeletesSession(job, run) ? "set.auto.deleteRunMsgSession"
        : !job.session_id && !run.session_id ? "set.auto.deleteRunMsgPlain" : "set.auto.deleteRunMsg"),
      confirmText: T("set.auto.delete"),
      cancelText: T("common.cancel"),
      danger: true,
    });
    if (!ok) return;
    try {
      await send("/api/schedules/" + enc(rawId(it)) + "/history/" + enc(run.id), { method: "DELETE" });
      OS.ui.toast(T("set.auto.runDeleted"));
    } catch (e) { failed(e); }
    await refresh();
  }

  async function clearRuns(it, job) {
    const sessions = M.runsNewestFirst(job).some((r) => M.runDeletesSession(job, r));
    const ok = await uiConfirm({
      title: T("set.auto.clearRunsTitle"),
      message: T(sessions ? "set.auto.clearRunsMsgSessions"
        : !job.session_id && !M.runsNewestFirst(job).some((r) => r.session_id) ? "set.auto.clearRunsMsgPlain" : "set.auto.clearRunsMsg"),
      confirmText: T("set.auto.clearRuns"),
      cancelText: T("common.cancel"),
      danger: true,
    });
    if (!ok) return;
    try {
      await send("/api/schedules/" + enc(rawId(it)) + "/history", { method: "DELETE" });
      OS.ui.toast(T("set.auto.runsCleared", { name: it.name }));
    } catch (e) { failed(e); }
    await refresh();
  }

  function runsBlock(it, job) {
    const box = el("div", "sx-auto-runs");
    const runs = M.runsNewestFirst(job);
    if (!runs.length) {
      box.appendChild(el("p", "settings-hint", T("set.auto.noRuns")));
      return box;
    }
    const head = el("div", "sx-auto-runs-head");
    head.appendChild(el("span", "sx-meta", typeof trN === "function" ? trN("set.auto.runsRecorded", runs.length) : String(runs.length)));
    const clear = el("button", "sx-action", T("set.auto.clearRuns"));
    clear.type = "button";
    clear.addEventListener("click", () => clearRuns(it, job));
    head.appendChild(clear);
    box.appendChild(head);
    const list = el("div", "sx-auto-run-list");
    for (const r of runs) {
      const row = el("div", "sx-auto-run");
      const failedRun = r.status === "error";
      const dot = el("span", "sx-auto-run-dot" + (failedRun ? " is-error" : r.status === "ok" ? " is-ok" : ""));
      dot.setAttribute("data-tip", T(failedRun ? "set.auto.runFailed" : r.status === "ok" ? "set.auto.runOk" : "set.auto.runUnknown"));
      dot.setAttribute("aria-label", dot.getAttribute("data-tip"));
      dot.setAttribute("role", "img");
      row.appendChild(dot);
      row.appendChild(timeEl(r.at, "sx-auto-run-when"));
      row.appendChild(el("span", "sx-auto-run-note", r.note || ""));
      if (r.session_id) {
        const open = el("button", "sx-auto-link", T("set.auto.openRun"));
        open.type = "button";
        open.addEventListener("click", () => openChat(r.session_id));
        row.appendChild(open);
      }
      if (r.id) {
        const del = el("button", "sx-auto-run-del", "×");
        del.type = "button";
        del.setAttribute("data-tip", T("set.auto.deleteRun"));
        del.setAttribute("aria-label", T("set.auto.deleteRun"));
        del.addEventListener("click", () => deleteRun(it, job, r));
        row.appendChild(del);
      }
      list.appendChild(row);
    }
    box.appendChild(list);
    return box;
  }

  function paintJobPage(host, it, job) {
    OS.ui.detailPage(host, {
      crumbs: crumbs([{ label: it.name }]),
      title: it.name,
      badges: jobBadges(it, job),
      menu: jobMenu(it, job, { page: true }),
      blocks: [
        { el: definitionBlock(it, job) },
        { title: T("set.auto.about"), el: aboutBlock(it, job) },
        { title: T("set.auto.runs"), el: runsBlock(it, job) },
      ],
    });
  }

  // ---- new schedule ----
  function squadOptions() {
    const out = [{ value: "", label: T("set.auto.defaultSquad") }];
    for (const s of src.squads) {
      if (!s || !s.name || s.hidden) continue;
      out.push({ value: s.name, label: s.name });
    }
    return out;
  }

  function newScheduleBlock() {
    const blk = keyed("new", OS.ui.editBlock({
      fields: [
        { key: "spec", label: T("set.auto.when"), hint: T("set.auto.whenHint") },
        { key: "prompt", label: T("set.auto.prompt"), kind: "textarea", rows: 6 },
        { key: "squad", label: T("set.auto.squad"), kind: "select", options: squadOptions(), value: "" },
        { key: "max_runs", label: T("set.auto.maxRuns"), hint: T("set.auto.maxRunsHint"), inputClass: "sx-auto-maxruns" },
      ],
      onSave: async (v) => {
        const spec = String(v.spec || "").trim();
        const prompt = String(v.prompt || "").trim();
        if (!spec || !prompt) return { ok: false, reason: "invalid", message: T("set.auto.needBoth") };
        const body = { kind: "schedule", spec, prompt };
        if (v.squad) body.squad = v.squad;
        const mr = String(v.max_runs || "").trim();
        if (mr) {
          if (!/^\d+$/.test(mr)) return { ok: false, reason: "invalid", message: T("set.auto.badMaxRuns") };
          if (Number(mr) > 0) body.max_runs = Number(mr);
        }
        let r;
        try {
          r = await apiFetch("/api/schedules", { method: "POST", body: JSON.stringify(body) });
        } catch (e) {
          return { ok: false, reason: "invalid", message: (e && e.message) || String(e) };
        }
        if (!r.ok) return { ok: false, reason: "invalid", message: (await readError(r)).message };
        let job = null;
        try { job = await r.json(); } catch (_) { /* no body */ }
        OS.ui.toast(T("set.auto.created", { name: prompt.split("\n")[0].slice(0, 80) }));
        // After the block is marked saved, so leaving does not ask.
        setTimeout(() => go(job && job.id
          ? { section: "automations", item: "schedule:" + job.id }
          : { section: "automations" }), 0);
        return { ok: true };
      },
    }));
    const mr = blk.querySelector(".sx-auto-maxruns");
    if (mr) { mr.type = "number"; mr.min = "0"; mr.step = "1"; mr.inputMode = "numeric"; }
    return blk;
  }

  function paintNewSchedule(host) {
    const title = T("set.auto.newScheduleTitle");
    OS.ui.detailPage(host, {
      crumbs: crumbs([{ label: title }]),
      title,
      description: T("set.auto.newScheduleHint"),
      blocks: [{ el: newScheduleBlock() }],
    });
  }

  // ---- event subscription page ----
  // Squads are stored lower-cased by the server: the options use that value.
  function eventSquadOptions() {
    const out = [{ value: "", label: T("set.auto.defaultSquad") }];
    for (const s of src.squads) {
      if (!s || !s.name || s.hidden) continue;
      out.push({ value: String(s.name).toLowerCase(), label: s.name });
    }
    return out;
  }
  function collectionOptions(current) {
    const out = [{ value: "", label: "General" }];
    for (const c of src.collections) {
      const n = c && c.name;
      if (!n || String(n).toLowerCase() === "general") continue;
      out.push({ value: n, label: n });
    }
    // A collection since removed still shows as the current value.
    return withCurrent(out, current);
  }
  function withCurrent(options, current) {
    if (current && !options.some((o) => o.value === current)) options.push({ value: current, label: current });
    return options;
  }

  function actionButton(label, onClick, tip) {
    const b = el("button", "sx-action", label);
    b.type = "button";
    if (tip) b.setAttribute("data-tip", tip);
    b.addEventListener("click", onClick);
    return b;
  }

  function subStatusBlock(it, sub) {
    const box = el("div", "sx-auto-about");
    const st = sub.status || "active";
    const status = el("span", "sx-auto-info-value" + (st === "error" || st === "expired" ? " is-error" : RETRYABLE[st] ? " is-warn" : ""), statusLabel(st));
    box.appendChild(infoRow(T("set.auto.statusLabel"), status));
    if (sub.last_error) box.appendChild(infoRow(T("set.auto.lastError"), el("span", "sx-auto-info-value is-error", sub.last_error)));
    box.appendChild(infoRow(T("set.auto.lastEventLabel"), timeEl(sub.last_event_at)));
    if (sub.kind === "chat" && sub.expires_at) box.appendChild(infoRow(T("set.auto.expires"), timeEl(sub.expires_at)));
    const acts = el("div", "sx-auto-actions");
    if (st === "needs_sign_in") {
      acts.appendChild(actionButton(T("set.auto.connect"), async () => {
        if (typeof window.mcpOAuthConnect === "function") await window.mcpOAuthConnect(sub.server);
      }, T("set.auto.connectTip", { server: sub.server })));
    }
    if (RETRYABLE[st]) {
      acts.appendChild(actionButton(T("set.auto.retry"), () => setSubPaused(it, false, "set.auto.retrying", false), T("set.auto.retryTip")));
    }
    if (acts.childNodes.length) box.appendChild(acts);
    return box;
  }

  function subFilterBlock(sub) {
    const box = el("div", "sx-auto-about");
    const args = sub.arguments && typeof sub.arguments === "object" && Object.keys(sub.arguments).length
      ? JSON.stringify(sub.arguments) : "";
    const code = (text) => el("code", "sx-auto-info-value sx-auto-code", text);
    box.appendChild(infoRow(T("set.auto.arguments"), args ? code(args) : T("set.auto.none")));
    const filter = typeof window.subscriptionFilter === "function" ? window.subscriptionFilter(sub) : "";
    box.appendChild(infoRow(T("set.auto.matchLabel"), filter ? code(filter) : T("set.auto.none")));
    return box;
  }

  // subSettingsBlock edits a standing subscription's instructions, squad and
  // collection; Save sends only the changed keys.
  function subSettingsBlock(it, sub) {
    let base = { instructions: String(sub.instructions || ""), squad: String(sub.squad || ""), collection: String(sub.collection || "") };
    return keyed("settings", OS.ui.editBlock({
      title: T("set.auto.subSettings"),
      fields: [
        { key: "instructions", label: T("set.auto.instructions"), hint: T("set.auto.instrHint"), kind: "textarea", rows: 5, value: base.instructions },
        { key: "squad", label: T("set.auto.squad"), kind: "select", options: withCurrent(eventSquadOptions(), base.squad), value: base.squad },
        { key: "collection", label: T("set.auto.collection"), kind: "select", options: collectionOptions(base.collection), value: base.collection },
      ],
      onSave: async (v) => {
        const next = { instructions: String(v.instructions || "").trim(), squad: v.squad || "", collection: v.collection || "" };
        if (!next.instructions) return { ok: false, reason: "invalid", message: T("set.auto.needInstructions") };
        const body = {};
        if (next.instructions !== base.instructions.trim()) body.instructions = next.instructions;
        if (next.squad !== base.squad) body.squad = next.squad;
        if (next.collection !== base.collection) body.collection = next.collection;
        if (!Object.keys(body).length) return { ok: true };
        let r;
        try {
          r = await apiFetch("/api/event-subscriptions/" + enc(rawId(it)), { method: "PATCH", body: JSON.stringify(body) });
        } catch (e) {
          return { ok: false, reason: "invalid", message: (e && e.message) || String(e) };
        }
        if (!r.ok) return { ok: false, reason: "invalid", message: (await readError(r)).message };
        base = next;
        OS.ui.toast(T("set.auto.saved", { name: it.name }));
        refresh();
        return { ok: true };
      },
    }));
  }

  function subChatBlock(sub) {
    const box = el("div", "sx-auto-about");
    box.appendChild(el("p", "settings-hint sx-auto-chat-note", T(sub.once ? "set.auto.chatOwnedOnce" : "set.auto.chatOwned")));
    if (sub.note) box.appendChild(infoRow(T("set.auto.agentNote"), sub.note));
    if (sub.session_id) box.appendChild(infoRow(T("set.auto.boundSession"), chatLink(sub.session_id)));
    return box;
  }

  function paintSubPage(host, it, sub) {
    const blocks = [
      { title: T("set.auto.statusTitle"), el: subStatusBlock(it, sub) },
      { title: T("set.auto.filterTitle"), el: subFilterBlock(sub) },
    ];
    if (sub.kind === "chat") blocks.push({ title: T("set.auto.chatTitle"), el: subChatBlock(sub) });
    else blocks.push({ el: subSettingsBlock(it, sub) });
    OS.ui.detailPage(host, {
      crumbs: crumbs([{ label: it.name }]),
      title: it.name,
      badges: subBadges(it, sub),
      menu: subMenu(it, sub, { page: true }),
      blocks,
    });
  }

  // ---- new event subscription ----
  // The server, event and argument fields are built by hand (the event list and
  // its arguments depend on the server); they are summed up in a hidden field of
  // the edit block so it counts them as unsaved edits (Save button, leave
  // guard, and the page refresh keeps the dirty block).
  function argControl(f) {
    let node;
    if (f.kind === "select" || f.kind === "boolean") {
      node = el("select", "sx-input");
      const opts = f.kind === "boolean" ? ["true", "false"] : f.options;
      node.appendChild(el("option", null, ""));
      for (const o of opts) { const e = el("option", null, o); e.value = o; node.appendChild(e); }
    } else if (f.kind === "multi") {
      node = el("div", "sx-auto-checks");
      for (const o of f.options) {
        const lab = el("label", "sx-auto-check");
        const c = el("input");
        c.type = "checkbox";
        c.value = o;
        lab.appendChild(c);
        lab.appendChild(document.createTextNode(" " + o));
        node.appendChild(lab);
      }
    } else {
      node = el("input", "sx-input");
      node.type = f.kind === "number" ? "number" : "text";
      if (f.kind === "json") node.placeholder = "JSON";
    }
    node.dataset.arg = f.name;
    node.dataset.kind = f.kind;
    const w = el("div", "sx-field");
    w.appendChild(el("div", "sx-field-label", f.name + (f.required ? " *" : "")));
    if (f.description) w.appendChild(el("div", "sx-field-hint", f.description));
    w.appendChild(node);
    return w;
  }

  // collectArgs reads the argument fields into an object, or {error}.
  function collectArgs(root) {
    const out = {};
    const raw = root.querySelector(".sx-auto-args-json");
    if (raw && raw.value.trim()) {
      let o;
      try { o = JSON.parse(raw.value); } catch (_) { return { error: T("set.auto.badJson") }; }
      if (!o || typeof o !== "object" || Array.isArray(o)) return { error: T("set.auto.badJson") };
      Object.assign(out, o);
    }
    for (const n of root.querySelectorAll("[data-arg]")) {
      const name = n.dataset.arg, kind = n.dataset.kind;
      if (kind === "multi") {
        const vals = Array.from(n.querySelectorAll("input:checked")).map((i) => i.value);
        if (vals.length) out[name] = vals;
        continue;
      }
      const v = String(n.value || "").trim();
      if (v === "") continue;
      if (kind === "number") out[name] = Number(v);
      else if (kind === "boolean") out[name] = v === "true";
      else if (kind === "json") {
        try { out[name] = JSON.parse(v); } catch (_) { return { error: T("set.auto.badJsonField", { name }) }; }
      } else out[name] = v;
    }
    return { args: out };
  }

  function newEventBlock() {
    const blk = keyed("newEvent", OS.ui.editBlock({
      fields: [
        { key: "picked", label: "", inputClass: "sx-auto-picked", showIf: () => false },
        { key: "match", label: T("set.auto.matchLabel"), hint: T("set.auto.matchHint"), kind: "map", value: [], keyPlaceholder: T("set.auto.matchKey"), valuePlaceholder: T("set.auto.matchValues") },
        { key: "instructions", label: T("set.auto.instructions"), hint: T("set.auto.instrHint"), kind: "textarea", rows: 5 },
        { key: "squad", label: T("set.auto.squad"), kind: "select", options: eventSquadOptions(), value: "" },
        { key: "collection", label: T("set.auto.collection"), kind: "select", options: collectionOptions(""), value: "" },
      ],
      onSave: async (v) => {
        const server = serverSel.value, event = eventSel.value;
        const instructions = String(v.instructions || "").trim();
        if (!server || !event || !instructions) return { ok: false, reason: "invalid", message: T("set.auto.needAll") };
        const a = collectArgs(fieldsBox);
        if (a.error) return { ok: false, reason: "invalid", message: a.error };
        const match = {};
        for (const p of v.match || []) {
          const k = String(p[0] || "").trim();
          const vals = String(p[1] || "").split(",").map((x) => x.trim()).filter(Boolean);
          if (k && vals.length) match[k] = vals;
        }
        let r;
        try {
          r = await apiFetch("/api/event-subscriptions", { method: "POST", body: JSON.stringify({
            server, event, arguments: a.args, match, instructions, squad: v.squad || "", collection: v.collection || "",
          }) });
        } catch (e) {
          return { ok: false, reason: "invalid", message: (e && e.message) || String(e) };
        }
        if (!r.ok) return { ok: false, reason: "invalid", message: (await readError(r)).message };
        let j = null;
        try { j = await r.json(); } catch (_) { /* no body */ }
        const sub = j && j.subscription;
        OS.ui.toast(T("set.auto.created", { name: server + " · " + event }));
        setTimeout(() => go(sub && sub.id
          ? { section: "automations", item: "event:" + sub.id }
          : { section: "automations" }), 0);
        return { ok: true };
      },
    }));
    const picked = blk.querySelector(".sx-auto-picked");
    const pickedWrap = picked.closest(".sx-field");

    const box = el("div", "sx-auto-pick");
    const serverSel = el("select", "sx-input");
    serverSel.appendChild(el("option", null, ""));
    for (const n of src.servers) { const o = el("option", null, n); o.value = n; serverSel.appendChild(o); }
    const sw = el("div", "sx-field");
    sw.appendChild(el("div", "sx-field-label", T("set.auto.server")));
    sw.appendChild(serverSel);
    const eventSel = el("select", "sx-input");
    const ew = el("div", "sx-field");
    ew.appendChild(el("div", "sx-field-label", T("set.auto.event")));
    ew.appendChild(eventSel);
    ew.hidden = true;
    const note = el("p", "settings-hint sx-auto-pick-note");
    note.setAttribute("role", "status");
    note.hidden = true;
    const fieldsBox = el("div", "sx-auto-args");
    box.appendChild(sw);
    box.appendChild(ew);
    box.appendChild(note);
    box.appendChild(fieldsBox);
    pickedWrap.after(box);

    let events = [];
    let loadSeq = 0;
    const setNote = (text, isError) => {
      note.textContent = text || "";
      note.hidden = !text;
      note.classList.toggle("is-error", !!isError);
    };
    // sync puts the hand-built part's state in the hidden field ("" when blank).
    const sync = () => {
      const state = [serverSel.value, eventSel.value];
      for (const n of fieldsBox.querySelectorAll("[data-arg]")) {
        state.push(n.dataset.kind === "multi"
          ? Array.from(n.querySelectorAll("input:checked")).map((i) => i.value).join(",")
          : n.value);
      }
      const raw = fieldsBox.querySelector(".sx-auto-args-json");
      if (raw) state.push(raw.value);
      const s = state.some((x) => x) ? JSON.stringify(state) : "";
      if (picked.value !== s) {
        picked.value = s;
        picked.dispatchEvent(new Event("input"));
      }
    };
    box.addEventListener("input", sync);
    box.addEventListener("change", sync);

    function renderFields() {
      fieldsBox.innerHTML = "";
      const ev = events.find((e) => e && e.name === eventSel.value);
      if (!ev) return;
      // delivery is a list ("poll", "push") in the spec; a lone string is accepted too.
      const delivery = [].concat(ev.delivery || []).filter(Boolean).join(", ");
      const meta = [ev.description, delivery ? T("set.auto.delivery", { delivery }) : ""].filter(Boolean).join(" · ");
      if (meta) fieldsBox.appendChild(el("p", "sx-field-hint sx-auto-event-desc", meta));
      const fs = typeof window.argumentFields === "function" ? window.argumentFields(ev.inputSchema) : [];
      for (const f of fs) fieldsBox.appendChild(argControl(f));
      const rw = el("div", "sx-field");
      rw.appendChild(el("div", "sx-field-label", T("set.auto.argsJson")));
      const raw = el("textarea", "sx-input sx-auto-args-json");
      raw.rows = 2;
      raw.placeholder = "{}";
      rw.appendChild(raw);
      fieldsBox.appendChild(rw);
    }

    async function loadEvents(server) {
      const seq = ++loadSeq;
      events = [];
      eventSel.innerHTML = "";
      ew.hidden = true;
      fieldsBox.innerHTML = "";
      setNote("");
      if (!server) return;
      setNote(T("set.overview.loading"));
      let msg = "";
      try {
        const r = await apiFetch("/api/mcp/" + enc(server) + "/events");
        if (seq !== loadSeq) return; // a newer pick won
        if (!r.ok) msg = (await readError(r)).message;
        else {
          const j = await r.json();
          events = asArr(j && j.events);
        }
      } catch (e) { msg = (e && e.message) || String(e); }
      if (seq !== loadSeq) return;
      if (msg) { setNote(msg, true); sync(); return; }
      if (!events.length) { setNote(T("set.auto.noEvents")); sync(); return; }
      setNote("");
      for (const e of events) {
        if (!e || !e.name) continue;
        const o = el("option", null, e.name);
        o.value = e.name;
        eventSel.appendChild(o);
      }
      ew.hidden = false;
      renderFields();
      sync();
    }
    serverSel.addEventListener("change", () => loadEvents(serverSel.value));
    eventSel.addEventListener("change", renderFields);

    // Cancel empties the hand-built part too.
    const cancel = blk.querySelector(":scope > .sx-edit-actions .btn-small:not(.sx-save)");
    if (cancel) cancel.addEventListener("click", () => { serverSel.value = ""; loadEvents(""); });
    return blk;
  }

  function paintNewEvent(host) {
    const title = T("set.auto.newEventTitle");
    if (!src.watcher) {
      OS.ui.detailPage(host, { crumbs: crumbs([{ label: title }]), title, description: T("set.auto.noWatcher") });
      return;
    }
    if (!src.servers.length) {
      OS.ui.detailPage(host, { crumbs: crumbs([{ label: title }]), title, description: T("set.auto.noServers") });
      return;
    }
    OS.ui.detailPage(host, {
      crumbs: crumbs([{ label: title }]),
      title,
      description: T("set.auto.newEventHint"),
      blocks: [{ el: newEventBlock() }],
    });
  }

  function paintItem(host, route) {
    const item = String(route.item || "");
    if (item === "new:schedule") return paintNewSchedule(host);
    if (item === "new:event") return paintNewEvent(host);
    const kind = item.slice(0, item.indexOf(":"));
    const list = kind === "event" ? eventList() : kind === "loop" ? loopList() : scheduleList();
    const it = list.find((x) => x.id === item);
    if (!it) return notFoundPage(host, kind);
    if (kind !== "event") return paintJobPage(host, it, jobOf(it) || {});
    return paintSubPage(host, it, subOf(it) || {});
  }

  async function renderItem(host, route) {
    const seq = ++renderSeq;
    const item = String(route.item || "");
    const kind = item.indexOf(":") < 0 ? "" : item.slice(0, item.indexOf(":"));
    if (!["schedule", "loop", "event", "new"].includes(kind)) return go({ section: "automations" });
    if (route.tab) { setTab(route.tab); delete route.tab; } // going back lands on the item's tab
    else if (TAB_OF[kind]) setTab(TAB_OF[kind]);
    const cur = { host, kind: "item", route, loading: true };
    current = cur;
    host.innerHTML = "";
    host.appendChild(el("div", "sx-meta", T("set.overview.loading")));
    await fetchAll();
    cur.loading = false;
    if (seq !== renderSeq || !host.isConnected) return undefined;
    paintItem(host, route);
    return undefined;
  }

  function render(host, route) {
    if (route && route.item) return renderItem(host, route);
    return renderList(host, route);
  }

  // The search lists the automations once they are loaded: the first query
  // starts the load (read only), later ones see the entries.
  let searchLoad = null;
  let searchLoaded = false;
  function search() {
    if (!searchLoad && !searchLoaded) {
      searchLoad = Promise.all([fetchJobs(), fetchSubs()])
        .then(() => { searchLoaded = true; }, () => {})
        .finally(() => { searchLoad = null; });
    }
    const labels = {
      schedules: T("set.auto.tab.schedules"),
      loops: T("set.auto.tab.loops"),
      events: T("set.auto.tab.events"),
    };
    const tabEntries = [
      { label: labels.schedules, path: [], route: { tab: "schedules" } },
      { label: labels.loops, path: [], route: { tab: "loops" } },
    ];
    if (src.watcher) tabEntries.push({ label: labels.events, path: [], route: { tab: "events" } });
    if (!searchLoaded) return tabEntries;
    const items = scheduleList().concat(loopList(), eventList());
    return tabEntries.concat(M.automationsSearchEntries(items, labels).map((e, i) => {
      const tab = TAB_OF[items[i].kind];
      return Object.assign({}, e, { path: [labels[tab]], route: { item: items[i].id, tab } });
    }));
  }

  if (M && OS.shell && OS.ui && OS.store) {
    OS.automations = { refresh };
    OS.shell.registerSection("automations", { render, search, refresh, title: () => T("settings.nav.automations") });
  }
})();
