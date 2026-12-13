// Shared page widgets of the Settings dialog: grouped list, row, detail page,
// toast and the ⋯ menu. Pure helpers (groupItems, filterItems) are also
// exported for the node tests; the DOM builders need a browser.
// Loaded before the section modules (window.OmnisSettings.ui).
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
      if (it.tip) b.setAttribute("data-tip", it.tip);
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

  // emptyMode decides what a list shows when no row is visible: "none" (rows
  // are shown), "empty" (the list has no item and the page offers an empty
  // state with its add buttons) or "nomatch" (the filter hid everything, or
  // there is no empty state).
  function emptyMode(total, shown, hasEmptyState) {
    if (shown > 0) return "none";
    return total === 0 && hasEmptyState ? "empty" : "nomatch";
  }

  // actionsEl renders add buttons: the first is primary; an action with
  // `items` opens the same popover as the ⋯ menu.
  function actionsEl(actions) {
    const wrap = el("div", "sx-actions");
    (actions || []).forEach((a, i) => {
      const b = el("button", "btn " + (i === 0 ? "btn-primary" : "btn-ghost"), a.label);
      b.type = "button";
      if (a.items && a.items.length) {
        b.setAttribute("aria-haspopup", "menu");
        b.addEventListener("click", (e) => { e.stopPropagation(); showMenu(b, a.items); });
      } else if (a.onClick) {
        b.addEventListener("click", a.onClick);
      }
      wrap.appendChild(b);
    });
    return wrap;
  }

  function renderListPage(host, o) {
    host.innerHTML = "";
    const page = el("div", "sx-list");
    const bar = el("div", "sx-bar");
    const filter = el("input", "sx-filter");
    filter.type = "search";
    filter.placeholder = o.filterPlaceholder || T("set.list.filter", "Filter");
    bar.appendChild(filter);
    const topActions = o.primaryActions && o.primaryActions.length ? actionsEl(o.primaryActions) : null;
    if (topActions) bar.appendChild(topActions);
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
    // o.extraGroups ([{label, items}]) come after the three state groups.
    const defs = GROUPS.map(([key, i18n, fb]) => ({ label: T(i18n, fb), items: (o.groups && o.groups[key]) || [] }))
      .concat(o.extraGroups || []);
    const sections = [];
    for (const { label, items } of defs) {
      if (!items || !items.length) continue;
      const sec = el("section", "sx-group");
      sec.appendChild(el("h3", "sx-group-title", label));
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
    let emptyState = null;
    if (o.emptyState) {
      emptyState = el("div", "sx-empty-state");
      emptyState.appendChild(el("p", "sx-empty-text", o.emptyState.text));
      const acts = o.emptyState.actions || o.primaryActions;
      if (acts && acts.length) emptyState.appendChild(actionsEl(acts));
      body.appendChild(emptyState);
    }
    const total = sections.reduce((n, s) => n + s.rows.length, 0);
    function apply() {
      const q = fold(filter.value).trim();
      let shownRows = 0;
      for (const { sec, rows } of sections) {
        let shown = 0;
        for (const r of rows) {
          const ok = !q || fold(r.textContent).includes(q);
          r.hidden = !ok;
          if (ok) shown++;
        }
        sec.hidden = shown === 0;
        shownRows += shown;
      }
      const mode = emptyMode(total, shownRows, !!emptyState);
      empty.hidden = mode !== "nomatch";
      empty.textContent = total > 0 ? T("set.list.noMatch", "No match") : T("set.list.empty", "Nothing here yet");
      if (emptyState) emptyState.hidden = mode !== "empty";
      // The empty state carries the buttons: no duplicate above it.
      if (topActions) topActions.hidden = mode === "empty";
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
    // In the Settings dialog while it is shown; otherwise (a store write from
    // the chat, e.g. the provider-health modal) on the page, above modals.
    const modal = document.getElementById("settings-modal");
    const dialog = modal && !modal.hidden ? modal.querySelector(".settings-modal-dialog") : null;
    if (!dialog) t.classList.add("sx-toast--page");
    (dialog || document.body).appendChild(t);
    toastEl = t;
    toastTimer = setTimeout(dismiss, o.timeoutMs == null ? 6000 : o.timeoutMs);
    return t;
  }

  // ---- value cleaning (pure): callers turn undefined into a deleted key ----
  function cleanList(arr) {
    const out = (arr || []).map((s) => String(s == null ? "" : s).trim()).filter(Boolean);
    return out.length ? out : undefined;
  }
  function cleanMap(pairs) {
    const out = {};
    let n = 0;
    for (const p of pairs || []) {
      const k = String(p[0] == null ? "" : p[0]).trim();
      if (!k) continue;
      out[k] = p[1] == null ? "" : String(p[1]);
      n++;
    }
    return n ? out : undefined;
  }

  // ---- field widgets (they never write on render) ----
  function fieldWrap(label, hint) {
    const w = el("div", "sx-field");
    w.appendChild(el("div", "sx-field-label", label));
    if (hint) w.appendChild(el("div", "sx-field-hint", hint));
    return w;
  }

  function selectField(o) {
    const w = fieldWrap(o.label, o.hint);
    const s = el("select", "sx-input");
    for (const opt of o.options || []) {
      const e = el("option", null, opt.label);
      e.value = opt.value;
      s.appendChild(e);
    }
    s.value = o.value;
    s.addEventListener("change", () => o.onChange && o.onChange(s.value));
    w.appendChild(s);
    return w;
  }

  function toggleField(o) {
    const w = el("label", "sx-field sx-field-toggle");
    const c = el("input");
    c.type = "checkbox";
    c.checked = !!o.checked;
    c.addEventListener("change", () => o.onChange && o.onChange(c.checked));
    const body = el("div", "sx-field-toggle-body");
    body.appendChild(el("div", "sx-field-label", o.label));
    if (o.hint) body.appendChild(el("div", "sx-field-hint", o.hint));
    w.appendChild(c);
    w.appendChild(body);
    return w;
  }

  // Each control returns {node, get(), set(v), onInput(fn)} so editBlock can
  // read, compare and restore values uniformly.
  function textControl(f, multiline) {
    const i = el(multiline ? "textarea" : "input", "sx-input");
    if (multiline) i.rows = 4; else i.type = "text";
    if (f.placeholder) i.placeholder = f.placeholder;
    i.value = f.value == null ? "" : f.value;
    return {
      node: i,
      get: () => i.value,
      set: (v) => { i.value = v == null ? "" : v; },
      onInput: (fn) => i.addEventListener("input", fn),
    };
  }

  function rowsControl(f, makeRow, blank) {
    const box = el("div", "sx-rows");
    const rowsEl = el("div", "sx-rows-list");
    const listeners = [];
    const fire = () => listeners.forEach((fn) => fn());
    const rows = [];
    function addRow(v) {
      const r = makeRow(v, fire);
      const rm = el("button", "btn-small sx-row-remove", "×");
      rm.type = "button";
      rm.setAttribute("data-tip", T("set.field.remove", "Remove"));
      rm.setAttribute("aria-label", T("set.field.remove", "Remove"));
      rm.addEventListener("click", () => {
        rows.splice(rows.indexOf(r), 1);
        r.node.remove();
        fire();
      });
      r.node.appendChild(rm);
      rows.push(r);
      rowsEl.appendChild(r.node);
    }
    function set(vals) {
      rows.length = 0;
      rowsEl.innerHTML = "";
      (vals || []).forEach(addRow);
    }
    set(f.value);
    const add = el("button", "btn-small sx-row-add", T("set.field.add", "Add"));
    add.type = "button";
    add.addEventListener("click", () => { addRow(blank()); fire(); });
    box.appendChild(rowsEl);
    box.appendChild(add);
    return {
      node: box,
      get: () => rows.map((r) => r.get()),
      set,
      onInput: (fn) => listeners.push(fn),
    };
  }

  function selectControl(f) {
    const s = el("select", "sx-input");
    for (const opt of f.options || []) {
      const e = el("option", null, opt.label);
      e.value = opt.value;
      s.appendChild(e);
    }
    s.value = f.value == null ? "" : f.value;
    return {
      node: s,
      get: () => s.value,
      set: (v) => { s.value = v == null ? "" : v; },
      onInput: (fn) => s.addEventListener("change", fn),
    };
  }

  function toggleControl(f) {
    const c = el("input");
    c.type = "checkbox";
    c.checked = !!f.value;
    return {
      node: c,
      get: () => c.checked,
      set: (v) => { c.checked = !!v; },
      onInput: (fn) => c.addEventListener("change", fn),
    };
  }

  function listControl(f) {
    return rowsControl(f, (v, fire) => {
      const node = el("div", "sx-list-row");
      const i = el("input", "sx-input");
      i.type = "text";
      i.value = v == null ? "" : v;
      if (f.placeholder) i.placeholder = f.placeholder;
      i.addEventListener("input", fire);
      node.appendChild(i);
      return { node, get: () => i.value };
    }, () => "");
  }

  function mapControl(f) {
    return rowsControl(f, (v, fire) => {
      const node = el("div", "sx-kv-row");
      const k = el("input", "sx-input");
      const val = el("input", "sx-input");
      k.type = val.type = "text";
      k.placeholder = f.keyPlaceholder || T("set.field.key", "Key");
      val.placeholder = f.valuePlaceholder || T("set.field.value", "Value");
      k.value = v && v[0] != null ? v[0] : "";
      val.value = v && v[1] != null ? v[1] : "";
      k.addEventListener("input", fire);
      val.addEventListener("input", fire);
      node.appendChild(k);
      node.appendChild(val);
      return { node, get: () => [k.value, val.value] };
    }, () => ["", ""]);
  }

  // ---- edit blocks and the page-level dirty set ----
  const dirtySet = new Map(); // block element -> reset()
  const pageDirty = () => {
    for (const b of Array.from(dirtySet.keys())) if (!b.isConnected) dirtySet.delete(b);
    return dirtySet.size > 0;
  };

  let leavePending = null;
  function confirmLeave() {
    if (!pageDirty()) return Promise.resolve(true);
    if (leavePending) return leavePending;
    leavePending = (async () => {
      try {
        const ok = await uiConfirm({
          message: tr("set.leave.message"),
          confirmText: tr("set.leave.discard"),
          cancelText: tr("set.leave.keep"),
        });
        if (ok) {
          for (const reset of Array.from(dirtySet.values())) reset();
          dirtySet.clear();
        }
        return !!ok;
      } finally { leavePending = null; }
    })();
    return leavePending;
  }

  function editBlock(o) {
    const diffDoc = window.OmnisSettings && window.OmnisSettings.store && window.OmnisSettings.store.diffDoc;
    const blk = el("section", "sx-edit-block");
    if (o.title) blk.appendChild(el("h3", "sx-edit-title", o.title));
    const controls = {};
    let initial = {};
    const wraps = {};
    for (const f of o.fields) {
      const ctl = f.kind === "list" ? listControl(f)
        : f.kind === "map" ? mapControl(f)
        : f.kind === "select" ? selectControl(f)
        : f.kind === "toggle" ? toggleControl(f)
        : f.kind === "custom" ? f.control()
        : textControl(f, f.kind === "textarea");
      if (f.rows && ctl.node.tagName === "TEXTAREA") ctl.node.rows = f.rows;
      if (f.inputClass) ctl.node.classList.add(f.inputClass);
      controls[f.key] = ctl;
      initial[f.key] = ctl.get();
      let w;
      if (f.kind === "toggle") {
        w = el("label", "sx-field sx-field-toggle");
        const body = el("div", "sx-field-toggle-body");
        body.appendChild(el("div", "sx-field-label", f.label));
        if (f.hint) body.appendChild(el("div", "sx-field-hint", f.hint));
        w.appendChild(ctl.node);
        w.appendChild(body);
      } else {
        w = fieldWrap(f.label, f.hint);
        w.appendChild(ctl.node);
      }
      wraps[f.key] = w;
      blk.appendChild(w);
      ctl.onInput(refresh);
    }
    // showIf(values) hides a field (its value is still passed to onSave).
    const syncShown = () => {
      const v = values();
      for (const f of o.fields) if (f.showIf) wraps[f.key].hidden = !f.showIf(v);
    };
    const actions = el("div", "sx-edit-actions");
    actions.hidden = true;
    const save = el("button", "btn-small sx-save", T("common.save", "Save"));
    const cancel = el("button", "btn-small", T("common.cancel", "Cancel"));
    save.type = cancel.type = "button";
    actions.appendChild(save);
    actions.appendChild(cancel);
    // A check of the block's own (onSave resolving {ok:false, reason:"invalid",
    // message}) is shown here; store errors have their own toast.
    const errEl = el("div", "sx-edit-error");
    errEl.setAttribute("role", "alert");
    errEl.hidden = true;
    blk.appendChild(errEl);
    blk.appendChild(actions);

    const values = () => {
      const v = {};
      for (const k of Object.keys(controls)) v[k] = controls[k].get();
      return v;
    };
    const differs = () => (diffDoc ? diffDoc(initial, values()) : JSON.stringify(initial) !== JSON.stringify(values()));
    function refresh() {
      errEl.hidden = true;
      syncShown();
      const d = differs();
      actions.hidden = !d;
      if (d) dirtySet.set(blk, restore); else dirtySet.delete(blk);
    }
    function restore() {
      for (const k of Object.keys(controls)) controls[k].set(initial[k]);
      refresh();
    }
    cancel.addEventListener("click", restore);
    save.addEventListener("click", async () => {
      save.disabled = true;
      try {
        // The values sent become the saved ones: text typed during the save
        // stays dirty.
        const sent = values();
        const res = await o.onSave(sent);
        if (res && res.ok) { initial = sent; refresh(); }
        else if (res && res.reason === "invalid") {
          errEl.textContent = res.message || "";
          errEl.hidden = false;
        }
      } finally { save.disabled = false; }
    });
    syncShown();
    // sxReset drops the block's unsaved edits (a page's "Reload text").
    blk.sxReset = restore;
    return blk;
  }

  // draftChanges keeps the fields of values that differ from initial: the part
  // of a draft the user typed, re-applied over fresh saved values.
  function draftChanges(initial, values) {
    const store = typeof window !== "undefined" && window.OmnisSettings && window.OmnisSettings.store;
    const differ = store && store.diffDoc ? store.diffDoc : (a, b) => JSON.stringify(a) !== JSON.stringify(b);
    const out = {};
    for (const k of Object.keys(values || {})) if (differ((initial || {})[k], values[k])) out[k] = values[k];
    return out;
  }

  // pageForm: one form for a whole page. Its fields are placed by the page
  // (field(key)); its bar (Apply, Reset) is always shown, disabled while
  // nothing differs from the saved values. onApply(values) writes once.
  function pageForm(o) {
    const diffDoc = window.OmnisSettings && window.OmnisSettings.store && window.OmnisSettings.store.diffDoc;
    const controls = {};
    const wraps = {};
    let initial = {};
    const listeners = [];
    for (const f of o.fields) {
      const ctl = f.kind === "list" ? listControl(f)
        : f.kind === "map" ? mapControl(f)
        : f.kind === "select" ? selectControl(f)
        : f.kind === "toggle" ? toggleControl(f)
        : textControl(f, f.kind === "textarea");
      controls[f.key] = ctl;
      initial[f.key] = ctl.get();
      let w;
      if (f.kind === "toggle") {
        w = el("label", "sx-field sx-field-toggle");
        const body = el("div", "sx-field-toggle-body");
        body.appendChild(el("div", "sx-field-label", f.label));
        if (f.hint) body.appendChild(el("div", "sx-field-hint", f.hint));
        w.appendChild(ctl.node);
        w.appendChild(body);
      } else {
        w = fieldWrap(f.label, f.hint);
        w.appendChild(ctl.node);
      }
      wraps[f.key] = w;
      ctl.onInput(refresh);
    }
    const bar = el("div", "sx-form-bar");
    const note = el("span", "sx-form-note", T("set.form.unsaved", "Unsaved changes"));
    const errEl = el("div", "sx-edit-error");
    errEl.setAttribute("role", "alert");
    errEl.hidden = true;
    const apply = el("button", "btn-small sx-apply", T("set.form.apply", "Apply"));
    const reset = el("button", "btn-small sx-reset", T("set.form.reset", "Reset"));
    apply.type = reset.type = "button";
    const btns = el("div", "sx-form-buttons");
    btns.appendChild(reset);
    btns.appendChild(apply);
    const left = el("div", "sx-form-status");
    left.appendChild(note);
    left.appendChild(errEl);
    bar.appendChild(left);
    bar.appendChild(btns);
    let busy = false;

    const values = () => {
      const v = {};
      for (const k of Object.keys(controls)) v[k] = controls[k].get();
      return v;
    };
    const dirty = () => (diffDoc ? diffDoc(initial, values()) : JSON.stringify(initial) !== JSON.stringify(values()));
    const form = { bar, values, dirty };
    function syncShown() {
      const v = values();
      for (const f of o.fields) if (f.showIf) wraps[f.key].hidden = !f.showIf(v);
    }
    function paint() {
      const d = dirty();
      note.hidden = !d;
      apply.disabled = reset.disabled = !d || busy;
      bar.classList.toggle("is-dirty", d);
      if (d) dirtySet.set(bar, doReset); else dirtySet.delete(bar);
    }
    function refresh() {
      errEl.hidden = true;
      syncShown();
      paint();
      for (const fn of listeners) fn(values());
    }
    function doReset() {
      for (const k of Object.keys(controls)) controls[k].set(initial[k]);
      refresh();
    }
    reset.addEventListener("click", doReset);
    apply.addEventListener("click", async () => {
      if (busy || !dirty()) return;
      busy = true;
      paint();
      try {
        const sent = values();
        const res = await o.onApply(sent);
        if (res && res.ok) { initial = sent; errEl.hidden = true; }
        else if (res && res.reason === "invalid") {
          errEl.textContent = res.message || "";
          errEl.hidden = false;
        }
      } finally {
        busy = false;
        paint();
      }
    });
    form.field = (key) => wraps[key];
    // changes: the fields the user changed (what a repaint must keep).
    form.changes = () => draftChanges(initial, values());
    form.onChange = (fn) => { listeners.push(fn); };
    // setDraft puts values (a draft kept over a repaint) in the controls; the
    // saved values stay the initial ones.
    form.setDraft = (v) => {
      for (const k of Object.keys(controls)) if (v && Object.prototype.hasOwnProperty.call(v, k)) controls[k].set(v[k]);
      refresh();
    };
    syncShown();
    paint();
    return form;
  }

  const ui = { groupItems, filterItems, emptyMode, renderListPage, rowEl, detailPage, toast,
    cleanList, cleanMap, selectField, toggleField, editBlock, pageForm, draftChanges, pageDirty, confirmLeave };
  if (typeof module !== "undefined" && module.exports) module.exports = ui;
  else {
    window.OmnisSettings = window.OmnisSettings || {};
    window.OmnisSettings.ui = ui;
  }
})();
