// The Automations page of the Settings dialog: durable schedules, the loops of
// open chats and MCP event subscriptions in one list (Schedules / Loops / Events
// tabs), the section actions (new schedule, new event subscription) and the item
// pages (schedule:<id>, loop:<id>, event:<id>, new:schedule, new:event).
// Automations do not use the section store: they go through /api/schedules and
// /api/event-subscriptions. The agent doc (squads) and /api/collections are
// only read, for the item pages.
// Loaded after settings/shell.js and settings/automations-model.js, before settings.js.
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
    for (const b of host.querySelectorAll(".sx-edit-block[data-block-key]")) {
      const old = keep[b.dataset.blockKey];
      if (old && old !== b) b.replaceWith(old);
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
    menu.push({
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

  function sectionMenu() {
    const out = [{ label: T("set.auto.newSchedule"), onClick: () => go({ section: "automations", item: "new:schedule" }) }];
    if (src.watcher) out.push({ label: T("set.auto.newEvent"), onClick: () => go({ section: "automations", item: "new:event" }) });
    return out;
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
      sectionMenu: sectionMenu(),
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
    // The list's own empty line names what this tab holds and how to add one.
    const empty = page.querySelector(".sx-empty");
    if (empty && !items.length) empty.textContent = T("set.auto.empty." + tab);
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

  // ---- item pages (schedule:/loop: and new:schedule in Task 3, event: and
  // new:event in Task 4; placeholders until then) ----
  const crumbs = (extra) => [{ label: T("settings.nav.automations"), onClick: () => go({ section: "automations" }) }].concat(extra);

  function notFoundPage(host) {
    OS.ui.detailPage(host, {
      crumbs: crumbs([{ label: T("set.auto.notFoundTitle") }]),
      title: T("set.auto.notFoundTitle"),
      description: T("set.auto.notFound"),
    });
    const desc = host.querySelector(".sx-detail-desc");
    if (desc) desc.classList.add("is-error");
  }

  function paintItem(host, route) {
    const item = String(route.item || "");
    if (item === "new:schedule" || item === "new:event") {
      const title = T(item === "new:schedule" ? "set.auto.newScheduleTitle" : "set.auto.newEventTitle");
      OS.ui.detailPage(host, { crumbs: crumbs([{ label: title }]), title });
      return;
    }
    const kind = item.slice(0, item.indexOf(":"));
    const list = kind === "event" ? eventList() : kind === "loop" ? loopList() : scheduleList();
    const it = list.find((x) => x.id === item);
    if (!it) return notFoundPage(host);
    const isEvent = kind === "event";
    const raw = isEvent ? subOf(it) : jobOf(it);
    OS.ui.detailPage(host, {
      crumbs: crumbs([{ label: it.name }]),
      title: it.name,
      badges: isEvent ? subBadges(it, raw) : jobBadges(it, raw),
      menu: isEvent ? subMenu(it, raw, { page: true }) : jobMenu(it, raw, { page: true }),
      description: it.meta,
    });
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
