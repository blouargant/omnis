// The Settings dialog shell: the modal frame, the grouped section menu, routing
// and the Escape/Ctrl+, keys. It owns window.Settings. Every section registers
// with registerSection and renders itself.
// nextEscapeAction, isDetailRoute and menuEntries are pure and exported for the
// node tests (module.exports).
// Loaded after settings/nav.js and settings/ui.js, before settings/assistant.js
// (whose attach runs when the dialog is first built).
(function () {
  "use strict";

  // What Escape does, first match wins: a nested dialog or an open dropdown
  // owns the key (the shell leaves it alone), then the assistant drawer closes,
  // a non-empty search clears, a detail page goes back to its list, and only
  // then the dialog closes.
  function nextEscapeAction(s) {
    if (s.nestedDialog) return "nested";
    if (s.dropdownOpen) return "dropdown";
    if (s.drawerOpen) return "drawer";
    if (String(s.searchText || "").trim()) return "clearSearch";
    if (s.inDetail) return "back";
    return "close";
  }

  // A route shows a detail page (Escape goes back to the list) only on a
  // registered section.
  function isDetailRoute(route, registered) {
    return !!(registered && route && route.item);
  }

  // The menu's search entries: one per menu item, plus one per sub-entry of an
  // item (Connectors → MCP, A2A), so typing an old editor's name opens its
  // section. A sub-entry named like its section adds nothing.
  function menuEntries(groups, T) {
    const out = [];
    for (const g of groups) {
      const groupLabel = g.key === "overview" ? null : T("settings.navGroup." + g.key);
      for (const it of g.items) {
        const label = T("settings.nav." + it.id);
        out.push({ label, path: groupLabel ? [groupLabel] : [], route: { section: it.id } });
        for (const id of it.subEntries || []) {
          const sub = T("settings.menu." + id);
          if (sub.toLowerCase() === label.toLowerCase()) continue;
          out.push({ label: sub, path: [label], route: { section: it.id } });
        }
      }
    }
    return out;
  }

  // allowLeave: may the dialog leave what is on screen? Only a changing route
  // asks, and only through the page's confirmLeave (absent => yes).
  async function allowLeave(changing, confirmLeave) {
    if (!changing || typeof confirmLeave !== "function") return true;
    return !!(await confirmLeave());
  }

  // requireRestart records that a restart is pending (sticky flag, read by the
  // Overview and the banner) and shows the restart banner (settings/restart.js).
  function requireRestart(storage, restart) {
    try { if (storage) storage.setItem("agent_toolkit_restart_required", "1"); } catch (_) { /* ignore */ }
    try { if (restart && restart.requireRestart) restart.requireRestart(); } catch (_) { /* ignore */ }
  }

  // shouldWarnOnUnload: a tab reload or close asks first while an edit block
  // holds unsaved text (pageDirty is OS.ui.pageDirty, absent => no).
  function shouldWarnOnUnload(pageDirty) {
    try { return typeof pageDirty === "function" && !!pageDirty(); } catch (_) { return false; }
  }

  if (typeof module !== "undefined" && module.exports) {
    module.exports = { nextEscapeAction, isDetailRoute, menuEntries, allowLeave, requireRestart, shouldWarnOnUnload };
    return;
  }

  const OS = (window.OmnisSettings = window.OmnisSettings || {});
  const nav = OS.nav;
  const T = (key, vars) => (typeof tr === "function" ? tr(key, vars) : key);

  const svg = (inner) => `<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${inner}</svg>`;
  const ICONS = {
    overview: svg(`<rect x="3" y="3" width="7" height="7" rx="1"/><rect x="14" y="3" width="7" height="7" rx="1"/><rect x="3" y="14" width="7" height="7" rx="1"/><rect x="14" y="14" width="7" height="7" rx="1"/>`),
    preferences: svg(`<circle cx="12" cy="12" r="9"/><path d="M12 3a9 9 0 0 0 0 18c1.5 0 2-1 2-2 0-1.5 1-2 2-2h2a3 3 0 0 0 3-3 9 9 0 0 0-9-9z"/><circle cx="7.5" cy="10.5" r="1"/><circle cx="12" cy="7.5" r="1"/><circle cx="16.5" cy="10.5" r="1"/>`),
    connectors: svg(`<path d="M9 2v6"/><path d="M15 2v6"/><path d="M6 8h12v4a6 6 0 0 1-12 0z"/><path d="M12 18v4"/>`),
    agents: svg(`<rect x="3" y="7" width="18" height="13" rx="2"/><path d="M8 7V5a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2"/><circle cx="9" cy="13" r="1"/><circle cx="15" cy="13" r="1"/>`),
    skills: svg(`<path d="M4 19.5A2.5 2.5 0 0 1 6.5 17H20"/><path d="M6.5 2H20v20H6.5A2.5 2.5 0 0 1 4 19.5v-15A2.5 2.5 0 0 1 6.5 2z"/>`),
    automations: svg(`<circle cx="12" cy="12" r="9"/><polyline points="12 7 12 12 15 14"/>`),
    models: svg(`<circle cx="12" cy="12" r="3"/><path d="M12 2v3"/><path d="M12 19v3"/><path d="M4.22 4.22l2.12 2.12"/><path d="M17.66 17.66l2.12 2.12"/><path d="M2 12h3"/><path d="M19 12h3"/><path d="M4.22 19.78l2.12-2.12"/><path d="M17.66 6.34l2.12-2.12"/>`),
    permissions: svg(`<rect x="3" y="11" width="18" height="11" rx="2"/><path d="M7 11V7a5 5 0 0 1 10 0v4"/>`),
    secrets: svg(`<circle cx="7.5" cy="15.5" r="4.5"/><path d="M10.7 12.3L21 2"/><path d="M16 7l3 3"/>`),
    hooks: svg(`<path d="M18 16.98h-5.99c-1.1 0-1.95.94-2.48 1.9A4 4 0 0 1 2 17c.01-.7.2-1.4.57-2"/><path d="m6 17 3.13-5.78c.53-.97.1-2.18-.5-3.1a4 4 0 1 1 6.89-4.06"/><path d="m12 6 3.13 5.73C15.66 12.7 16.9 13 18 13a4 4 0 0 1 0 8"/>`),
    registries: svg(`<path d="M21 16V8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16z"/><polyline points="3.27 6.96 12 12.01 20.73 6.96"/><line x1="12" y1="22.08" x2="12" y2="12"/>`),
    documentation: svg(`<path d="M2 3h6a4 4 0 0 1 4 4v14a3 3 0 0 0-3-3H2z"/><path d="M22 3h-6a4 4 0 0 0-4 4v14a3 3 0 0 1 3-3h7z"/>`),
  };
  const CLOSE_ICON = `<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><line x1="18" y1="6" x2="6" y2="18"/><line x1="6" y1="6" x2="18" y2="18"/></svg>`;
  const SEARCH_ICON = `<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="11" cy="11" r="7"/><path d="M20 20l-3.5-3.5"/></svg>`;

  const sections = new Map(); // id → {render, title, search?}
  const st = { open: false, route: { section: "overview", item: null }, seq: 0, nav: 0 };
  let modalEl, navListEl, searchEl, emptyEl, resultsEl, titleEl, bodyEl;
  let hits = [], hitIdx = 0;

  function el(tag, cls, text) {
    const e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text != null) e.textContent = text;
    return e;
  }

  const navLabel = (id) => T("settings.nav." + id);

  function build() {
    if (modalEl) return;
    modalEl = el("div");
    modalEl.id = "settings-modal";
    modalEl.hidden = true;
    const closeLabel = T("settings.modal.close");
    modalEl.innerHTML = `
      <div class="settings-modal-dialog" role="dialog" aria-modal="true" aria-labelledby="settings-modal-title">
        <div class="settings-modal-head">
          <span id="settings-modal-title" class="settings-modal-title"></span>
          <button type="button" class="settings-modal-close">${CLOSE_ICON}</button>
        </div>
        <div class="settings-modal-main">
          <nav class="settings-modal-nav">
            <label class="settings-nav-search">${SEARCH_ICON}<input id="settings-nav-search" type="search" autocomplete="off" /></label>
            <div class="settings-nav-list"></div>
            <div class="settings-nav-results" role="listbox" hidden></div>
            <div class="settings-nav-empty" hidden></div>
          </nav>
          <section class="settings-modal-page">
            <div class="settings-page-head">
              <h2 class="settings-page-title"></h2>
            </div>
            <div class="settings-page-frame">
              <div class="settings-page-body"></div>
            </div>
          </section>
        </div>
      </div>`;
    modalEl.querySelector(".settings-modal-title").textContent = T("settings.label");
    const closeBtn = modalEl.querySelector(".settings-modal-close");
    closeBtn.setAttribute("data-tip", closeLabel);
    closeBtn.setAttribute("aria-label", closeLabel);
    closeBtn.addEventListener("click", requestClose);
    modalEl.querySelector(".settings-modal-nav").setAttribute("aria-label", T("settings.label"));
    searchEl = modalEl.querySelector("#settings-nav-search");
    searchEl.placeholder = T("settings.search.placeholder");
    searchEl.setAttribute("aria-label", T("settings.search.placeholder"));
    searchEl.addEventListener("input", () => updateSearch());
    searchEl.addEventListener("keydown", onSearchKey);
    resultsEl = modalEl.querySelector(".settings-nav-results");
    navListEl = modalEl.querySelector(".settings-nav-list");
    emptyEl = modalEl.querySelector(".settings-nav-empty");
    emptyEl.textContent = T("settings.search.empty");
    titleEl = modalEl.querySelector(".settings-page-title");
    bodyEl = modalEl.querySelector(".settings-page-body");

    for (const g of nav.NAV_GROUPS) {
      const group = el("div", "settings-nav-group");
      group.dataset.group = g.key;
      // The Overview group stands alone at the top, without a label.
      if (g.key !== "overview") group.appendChild(el("div", "settings-nav-group-label", T("settings.navGroup." + g.key)));
      for (const it of g.items) {
        const b = el("button", "settings-nav-item");
        b.type = "button";
        b.dataset.section = it.id;
        b.innerHTML = ICONS[it.icon] || "";
        b.appendChild(el("span", null, navLabel(it.id)));
        b.addEventListener("click", () => go({ section: it.id }));
        group.appendChild(b);
      }
      navListEl.appendChild(group);
    }
    document.body.appendChild(modalEl);
    // The assistant sits beside the page body, not in it: the body is emptied
    // on every route and scrolls, the frame does neither.
    if (OS.assistant) {
      OS.assistant.attach(modalEl.querySelector(".settings-page-frame"), {
        context: assistantContext,
        // Unsaved edit blocks: refreshing would empty the page and drop their text.
        hasUnsaved: () => !!(OS.ui && OS.ui.pageDirty && OS.ui.pageDirty()),
        onChanged: refreshAfterAssistant,
      });
    }
  }

  // The section label the assistant gives the Helper: the page title.
  function assistantContext() {
    const def = sections.get(st.route.section);
    return def ? def.title() : navLabel(st.route.section);
  }

  // After the assistant changed a setting: re-render the section (its render
  // reloads its docs from the server, e.g. Connectors' fetchAll(true), so the
  // change shows; never reached with unsaved edits, see hasUnsaved).
  function refreshAfterAssistant() {
    if (!st.open) return;
    go(st.route);
  }

  // Every menu item (and sub-entry) is a result, plus whatever each registered section lists
  // through its search().
  function allEntries() {
    const out = menuEntries(nav.NAV_GROUPS, T);
    for (const [id, def] of sections) {
      if (typeof def.search !== "function") continue;
      try {
        for (const e of def.search() || []) {
          out.push({ ...e, path: [navLabel(id)].concat(e.path || []), route: Object.assign({ section: id }, e.route) });
        }
      } catch (err) { console.error("settings search:", id, err); }
    }
    return out;
  }

  // updateSearch shows the ranked results under the input while the query is
  // not empty, and the menu otherwise.
  function updateSearch() {
    const q = searchEl.value.trim();
    hits = q ? OS.search.searchEntries(allEntries(), q) : [];
    hitIdx = 0;
    navListEl.hidden = !!q;
    // On phones the results then take their own row under the input.
    navListEl.parentElement.classList.toggle("is-searching", !!q);
    resultsEl.hidden = !q || !hits.length;
    emptyEl.hidden = !q || hits.length > 0;
    resultsEl.innerHTML = "";
    hits.forEach((h, i) => {
      const b = el("button", "settings-nav-result");
      b.type = "button";
      b.setAttribute("role", "option");
      b.appendChild(el("span", "settings-nav-result-label", h.label));
      if (h.path && h.path.length) b.appendChild(el("span", "settings-nav-result-path", h.path.join(" › ")));
      b.addEventListener("click", () => pick(h));
      b.addEventListener("mousemove", () => { if (hitIdx !== i) { hitIdx = i; markHit(false); } });
      resultsEl.appendChild(b);
    });
    markHit(false);
  }

  function markHit(scroll) {
    Array.from(resultsEl.children).forEach((b, i) => {
      b.classList.toggle("is-active", i === hitIdx);
      b.setAttribute("aria-selected", i === hitIdx ? "true" : "false");
      if (scroll && i === hitIdx) b.scrollIntoView({ block: "nearest" });
    });
  }

  function clearSearch() {
    searchEl.value = "";
    updateSearch();
  }

  function onSearchKey(e) {
    if (!hits.length) return;
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      hitIdx = (hitIdx + (e.key === "ArrowDown" ? 1 : hits.length - 1)) % hits.length;
      markHit(true);
    } else if (e.key === "Enter") {
      e.preventDefault();
      pick(hits[hitIdx]);
    }
  }

  // pick routes to a result, clears the search, then flashes its anchor as
  // soon as it is in the page (a section may render it late), for up to 2 s.
  async function pick(hit) {
    const { anchor } = hit.route;
    clearSearch();
    const seq = await go(hit.route, anchor);
    if (!anchor) return;
    const deadline = Date.now() + 2000;
    const tryFlash = () => {
      if (st.seq !== seq) return; // the user moved on
      const a = document.getElementById(anchor);
      if (!a) {
        if (Date.now() < deadline) setTimeout(tryFlash, 100);
        return;
      }
      a.classList.add("sx-flash");
      setTimeout(() => a.classList.remove("sx-flash"), 1200);
    };
    tryFlash();
  }

  // On phones the menu is a horizontal scroller: bring the active item in view.
  function syncNav() {
    for (const b of navListEl.querySelectorAll(".settings-nav-item")) {
      const on = b.dataset.section === st.route.section;
      b.classList.toggle("active", on);
      if (on) {
        b.setAttribute("aria-current", "page");
        if (st.open) b.scrollIntoView({ inline: "nearest", block: "nearest" });
      } else b.removeAttribute("aria-current");
    }
  }

  // go shows a route: {section, item?, tab?}. It resolves to the route's
  // sequence number (st.seq moves on when another route starts).
  async function go(route, anchor) {
    build();
    const changing = !st.route || st.route.section !== route.section
      || (route.item || null) !== (st.route.item || null);
    const ticket = ++st.nav;
    const allowed = await allowLeave(changing, OS.ui && OS.ui.confirmLeave);
    if (ticket !== st.nav) return st.seq; // a newer go() started meanwhile
    if (!allowed) { syncNav(); return st.seq; }
    const section = route.section;
    const def = sections.get(section);
    // An unregistered section has no detail page: drop the item, so Escape
    // closes the dialog instead of "going back" first.
    st.route = { section, item: isDetailRoute(route, !!def) ? route.item : null };
    // A tab hint (e.g. the old "user-commands" id) is for the section's list.
    if (def && route.tab) st.route.tab = route.tab;
    const seq = ++st.seq;
    syncNav();
    titleEl.textContent = def ? def.title() : navLabel(section);
    if (def) {
      // A fresh host per render: a slower, superseded render paints into a
      // detached element instead of over the newer page.
      const host = el("div", "settings-page-host");
      bodyEl.innerHTML = "";
      bodyEl.appendChild(host);
      await def.render(host, st.route);
    } else {
      bodyEl.innerHTML = "";
    }
    // A newer go() started while this one awaited: it owns the page now.
    if (seq !== st.seq) return seq;
    if (anchor) {
      requestAnimationFrame(() => {
        const a = document.getElementById(anchor);
        if (a) a.scrollIntoView({ block: "start", behavior: "smooth" });
      });
    }
    return seq;
  }

  function show() {
    build();
    if (st.open) return;
    st.open = true;
    modalEl.hidden = false;
    document.body.classList.add("settings-modal-open");
    if (OS.restart) OS.restart.placeBanner();
  }

  function open() {
    show();
    return go({ section: "overview" });
  }

  // openSection opens the dialog on the section for `id` — a new id or an old
  // one from the flat menu ("agent", "mcp", "appearance", …) — and scrolls the
  // element with id `anchor` into view once it is rendered.
  function openSection(id, anchor) {
    show();
    return go(nav.resolveSection(id), anchor);
  }

  // openItem opens the dialog on one detail page of a section, e.g.
  // openItem("connectors", "mcp:github").
  function openItem(section, item) {
    show();
    return go({ section, item });
  }

  // close is the code-driven close: synchronous, no confirmation.
  function close() {
    if (!st.open) return;
    st.open = false;
    modalEl.hidden = true;
    document.body.classList.remove("settings-modal-open");
    if (OS.restart) OS.restart.placeBanner();
  }

  // requestClose is the user-initiated close (✕, Escape): it asks first when
  // an edit block holds unsaved text. close() stays synchronous for code.
  async function requestClose() {
    if (!(await allowLeave(true, OS.ui && OS.ui.confirmLeave))) return;
    close();
  }

  function isOpen() { return st.open; }

  // registerSection installs the renderer of a section (re-rendering it when it
  // is on screen).
  function registerSection(id, def) {
    sections.set(id, def);
    if (st.open && st.route.section === id) go(st.route);
  }

  const NESTED_DIALOGS = ".ui-modal-overlay, #user-cmd-modal-overlay:not([hidden]), #skill-name-modal-overlay:not([hidden]), #ctx-browser-overlay:not([hidden]), #restart-overlay:not([hidden])";

  // Capture phase, registered at load, so it sees a nested dialog before that
  // dialog's own Escape handler removes it.
  function onKeydown(e) {
    if (e.key !== "Escape" || !st.open) return;
    const t = e.target;
    const inOwner = !!(t && t.closest && (t.closest(".monaco-editor") || t.closest('[aria-expanded="true"]')));
    const action = nextEscapeAction({
      nestedDialog: !!document.querySelector(NESTED_DIALOGS),
      dropdownOpen: inOwner || !!document.querySelector(".sx-menu"),
      drawerOpen: !!(OS.assistant && OS.assistant.isDrawerOpen()),
      searchText: searchEl.value,
      inDetail: isDetailRoute(st.route, sections.has(st.route.section)),
    });
    if (action === "nested" || action === "dropdown") return;
    e.preventDefault();
    if (action === "drawer") {
      e.stopPropagation();
      OS.assistant.hide();
    } else if (action === "clearSearch") {
      clearSearch();
    } else if (action === "back") {
      go({ section: st.route.section });
    } else requestClose();
  }
  document.addEventListener("keydown", onKeydown, true);

  // Ctrl+, (Cmd+, on macOS) opens Settings from anywhere, like desktop apps.
  document.addEventListener("keydown", (e) => {
    if (e.key !== "," || !(e.ctrlKey || e.metaKey) || e.altKey || e.shiftKey) return;
    e.preventDefault();
    if (!st.open) open(); // already open: stay on the current section
  });

  // Reloading or closing the tab with unsaved text in an edit block asks first.
  window.addEventListener("beforeunload", (e) => {
    if (!shouldWarnOnUnload(OS.ui && OS.ui.pageDirty)) return;
    e.preventDefault();
    e.returnValue = "";
  });

  // refreshSection calls the refresh() of a registered section when it is on
  // screen, and does nothing otherwise.
  function refreshSection(id) {
    const def = sections.get(id);
    if (!st.open || st.route.section !== id || !def || typeof def.refresh !== "function") return false;
    const fail = (err) => console.error("settings refresh:", id, err);
    try { Promise.resolve(def.refresh()).catch(fail); } catch (err) { fail(err); }
    return true;
  }

  window.Settings = {
    open, close, isOpen, openSection, openItem,
    prefsReady: OS.prefs ? OS.prefs.prefsReady : Promise.resolve(null),
    saveNotifications: (enabled) => (OS.prefs ? OS.prefs.saveNotifications(enabled) : Promise.resolve()),
    // Each refreshes the section concerned when it is on screen.
    refreshSchedules: () => { refreshSection("automations"); },
    refreshMcpAuth: () => {
      if (st.open && st.route.section === "overview" && OS.overview) OS.overview.refresh();
      if (st.open && st.route.section === "connectors" && OS.connectors) OS.connectors.refresh();
    },
    refreshSecrets: () => { refreshSection("secrets"); },
    refreshEventSubs: () => { refreshSection("automations"); },
  };
  // refreshSearch re-runs the typed query, for a section whose search entries
  // arrived after the keystroke.
  function refreshSearch() {
    if (st.open && searchEl && searchEl.value.trim()) updateSearch();
  }
  OS.shell = { registerSection, go, refreshSearch, route: () => Object.assign({}, st.route), nextEscapeAction, isDetailRoute,
    requireRestart: () => requireRestart(window.localStorage, OS.restart) };
})();
