// Shared page widgets of the Settings dialog: grouped list, row, detail page,
// toast and the ⋯ menu. Pure helpers (groupItems, filterItems) are also
// exported for the node tests; the DOM builders need a browser.
// Loaded before settings.js (window.OmnisSettings.ui).
(function () {
  "use strict";

  function groupItems(items, classify) {
    const out = { attention: [], active: [], inactive: [] };
    for (const it of items) {
      const g = classify(it);
      (out[g] || out.active).push(it);
    }
    return out;
  }

  function fold(s) {
    return String(s == null ? "" : s).normalize("NFD").replace(/[̀-ͯ]/g, "").toLowerCase();
  }

  function filterItems(items, query, fields) {
    const q = fold(query).trim();
    if (!q) return items.slice();
    return items.filter((it) => fields.some((f) => fold(it[f]).includes(q)));
  }

  const T = (key, fallback) => (typeof tr === "function" ? tr(key) : fallback);

  function el(tag, cls, text) {
    const e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text != null) e.textContent = text;
    return e;
  }

  // ---- ⋯ menu (one at a time, reusing the folder context-menu look) ----
  let openMenu = null;
  function closeMenu() {
    if (openMenu) { openMenu.remove(); openMenu = null; }
    document.removeEventListener("click", closeMenu, true);
    document.removeEventListener("keydown", onMenuKey, true);
    window.removeEventListener("scroll", closeMenu, true);
    window.removeEventListener("resize", closeMenu);
  }
  function onMenuKey(e) {
    if (e.key === "Escape") { e.stopPropagation(); closeMenu(); }
  }

  function showMenu(anchor, items) {
    closeMenu();
    const m = el("div", "sx-menu");
    for (const it of items) {
      const b = el("button", "folder-ctx-item", it.label);
      b.type = "button";
      if (it.danger) b.classList.add("sx-danger");
      if (it.disabled) b.disabled = true;
      else b.addEventListener("click", () => { closeMenu(); if (it.onClick) it.onClick(); });
      m.appendChild(b);
    }
    document.body.appendChild(m);
    const r = anchor.getBoundingClientRect();
    const x = Math.min(r.right - m.offsetWidth, window.innerWidth - m.offsetWidth - 4);
    const y = Math.min(r.bottom + 4, window.innerHeight - m.offsetHeight - 4);
    m.style.left = Math.max(4, x) + "px";
    m.style.top = Math.max(4, y) + "px";
    openMenu = m;
    // Capture-phase close, armed after the opening click has finished.
    setTimeout(() => {
      if (openMenu !== m) return;
      document.addEventListener("click", closeMenu, true);
      document.addEventListener("keydown", onMenuKey, true);
      window.addEventListener("scroll", closeMenu, true);
      window.addEventListener("resize", closeMenu);
    }, 0);
  }

  function menuButton(items) {
    const b = el("button", "sx-more", "⋯");
    b.type = "button";
    b.setAttribute("aria-haspopup", "menu");
    const more = T("set.list.more", "More");
    b.setAttribute("aria-label", more);
    b.setAttribute("data-tip", more);
    b.addEventListener("click", (e) => { e.stopPropagation(); showMenu(b, items); });
    return b;
  }

  function badgesEl(badges) {
    const wrap = el("span", "sx-badges");
    for (const b of badges || []) {
      wrap.appendChild(el("span", "sx-badge sx-badge--" + (b.tone || "neutral"), b.text));
    }
    return wrap;
  }

  function rowEl(o) {
    const row = el("div", "sx-row");
    const tile = el("span", "sx-tile");
    if (o.icon) {
      if (/^\s*</.test(o.icon)) tile.innerHTML = o.icon; // trusted SVG markup
      else tile.textContent = o.icon;
    }
    row.appendChild(tile);
    const main = el("div", "sx-main");
    const head = el("div", "sx-head");
    head.appendChild(el("span", "sx-name", o.name));
    head.appendChild(badgesEl(o.badges));
    main.appendChild(head);
    if (o.meta) main.appendChild(el("div", "sx-meta", o.meta));
    row.appendChild(main);
    if (o.action) {
      const a = el("button", "sx-action", o.action.label);
      a.type = "button";
      a.addEventListener("click", (e) => { e.stopPropagation(); o.action.onClick(); });
      row.appendChild(a);
    }
    if (o.menu && o.menu.length) row.appendChild(menuButton(o.menu));
    if (o.onOpen) {
      row.classList.add("is-clickable");
      row.addEventListener("click", (e) => {
        if (e.target.closest(".sx-action, .sx-more")) return;
        o.onOpen();
      });
      row.tabIndex = 0;
      row.setAttribute("role", "button");
      row.addEventListener("keydown", (e) => {
        if (e.target !== row) return;
        if (e.key === "Enter" || e.key === " ") { e.preventDefault(); o.onOpen(); }
      });
    }
    return row;
  }

  const GROUPS = [
    ["attention", "set.list.attention", "Needs attention"],
    ["active", "set.list.active", "Active"],
    ["inactive", "set.list.inactive", "Inactive"],
  ];

  function renderListPage(host, o) {
    host.innerHTML = "";
    const page = el("div", "sx-list");
    const bar = el("div", "sx-bar");
    const filter = el("input", "sx-filter");
    filter.type = "search";
    filter.placeholder = o.filterPlaceholder || T("set.list.filter", "Filter");
    bar.appendChild(filter);
    if (o.sectionMenu && o.sectionMenu.length) bar.appendChild(menuButton(o.sectionMenu));
    page.appendChild(bar);
    if (o.tabs && o.tabs.length) {
      const tabs = el("div", "sx-tabs");
      for (const t of o.tabs) {
        const b = el("button", "sx-tab", t.label);
        b.type = "button";
        if (t.id === o.activeTab) b.classList.add("is-active");
        b.addEventListener("click", () => { if (o.onTab) o.onTab(t.id); });
        tabs.appendChild(b);
      }
      page.appendChild(tabs);
    }
    const body = el("div", "sx-groups");
    page.appendChild(body);
    if (o.footerLink) {
      const f = el("button", "sx-footer-link", o.footerLink.label);
      f.type = "button";
      f.addEventListener("click", o.footerLink.onClick);
      page.appendChild(f);
    }
    host.appendChild(page);

    // Filtering hides rows by their visible text; groups left empty vanish.
    const sections = [];
    for (const [key, i18n, fb] of GROUPS) {
      const items = (o.groups && o.groups[key]) || [];
      if (!items.length) continue;
      const sec = el("section", "sx-group");
      sec.appendChild(el("h3", "sx-group-title", T(i18n, fb)));
      const rows = [];
      for (const it of items) {
        const r = o.renderRow(it);
        sec.appendChild(r);
        rows.push(r);
      }
      body.appendChild(sec);
      sections.push({ sec, rows });
    }
    const empty = el("div", "sx-empty", T("set.list.empty", "Nothing here yet"));
    body.appendChild(empty);
    function apply() {
      const q = fold(filter.value).trim();
      let any = false;
      for (const { sec, rows } of sections) {
        let shown = 0;
        for (const r of rows) {
          const ok = !q || fold(r.textContent).includes(q);
          r.hidden = !ok;
          if (ok) shown++;
        }
        sec.hidden = shown === 0;
        if (shown) any = true;
      }
      empty.hidden = any;
    }
    filter.addEventListener("input", apply);
    apply();
    return page;
  }

  function detailPage(host, o) {
    host.innerHTML = "";
    const page = el("div", "sx-detail");
    const crumbs = el("nav", "sx-crumbs");
    (o.crumbs || []).forEach((c, i) => {
      if (i) crumbs.appendChild(el("span", "sx-crumb-sep", "›"));
      if (c.onClick) {
        const b = el("button", "sx-crumb", c.label);
        b.type = "button";
        b.addEventListener("click", c.onClick);
        crumbs.appendChild(b);
      } else crumbs.appendChild(el("span", "sx-crumb is-current", c.label));
    });
    page.appendChild(crumbs);
    const head = el("div", "sx-detail-head");
    const titles = el("div", "sx-detail-titles");
    titles.appendChild(el("h2", "sx-detail-title", o.title));
    titles.appendChild(badgesEl(o.badges));
    head.appendChild(titles);
    if (o.menu && o.menu.length) head.appendChild(menuButton(o.menu));
    page.appendChild(head);
    if (o.description) page.appendChild(el("p", "sx-detail-desc", o.description));
    for (const b of o.blocks || []) {
      const blk = el("section", "sx-block");
      if (b.title) blk.appendChild(el("h3", "sx-block-title", b.title));
      if (b.el) blk.appendChild(b.el);
      page.appendChild(blk);
    }
    host.appendChild(page);
    return page;
  }

  let toastEl = null;
  let toastTimer = null;
  function toast(message, o) {
    o = o || {};
    if (toastEl) { toastEl.remove(); clearTimeout(toastTimer); toastEl = null; }
    const t = el("div", "sx-toast");
    t.setAttribute("role", "status");
    t.appendChild(el("span", "sx-toast-msg", message));
    const dismiss = () => { if (toastEl === t) toastEl = null; t.remove(); clearTimeout(toastTimer); };
    if (o.actionLabel) {
      const a = el("button", "sx-toast-action", o.actionLabel);
      a.type = "button";
      a.addEventListener("click", () => { dismiss(); if (o.onAction) o.onAction(); });
      t.appendChild(a);
    }
    const host = document.querySelector(".settings-modal-dialog") || document.body;
    host.appendChild(t);
    toastEl = t;
    toastTimer = setTimeout(dismiss, o.timeoutMs == null ? 6000 : o.timeoutMs);
    return t;
  }

  const ui = { groupItems, filterItems, renderListPage, rowEl, detailPage, toast };
  if (typeof module !== "undefined" && module.exports) module.exports = ui;
  else {
    window.OmnisSettings = window.OmnisSettings || {};
    window.OmnisSettings.ui = ui;
  }
})();
