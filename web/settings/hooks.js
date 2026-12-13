// The Hooks page of the Settings dialog: the hooks of hooks.json grouped by
// event, the hook page (hook:<event>:<canonical JSON>), the new-hook page
// (new:hook) and the JSON page (json:hooks).
// Every write goes through the section store (OS.store.default) and asks
// first (a confirm object); Undo does not ask. A hook the server refuses (422:
// a matcher that does not compile, a command with no command line) shows its
// message inline in the edit block.
// Loaded after settings/shell.js, settings/permissions-model.js and
// settings/hooks-model.js.
(function () {
  "use strict";

  const OS = (window.OmnisSettings = window.OmnisSettings || {});
  const M = OS.hooksModel;
  const PM = OS.permissionsModel;
  const T = (key, vars) => (typeof tr === "function" ? tr(key, vars) : key);
  const store = () => OS.store.default;
  const handle = () => store().section("hooks");
  const go = (route) => OS.shell && OS.shell.go(route);

  const ICON = `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M18 4v6a6 6 0 0 1-12 0V8"/><path d="M6 8l-2 2M6 8l2 2"/><path d="M18 4h-3"/></svg>`;

  function el(tag, cls, text) {
    const e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text != null) e.textContent = text;
    return e;
  }

  const str = (v) => (v == null ? "" : String(v));
  const isObj = (v) => !!v && typeof v === "object" && !Array.isArray(v);
  const asArr = (v) => (Array.isArray(v) ? v : []);
  const invalid = (message) => ({ ok: false, reason: "invalid", message });
  const goneErr = () => new Error(T("set.hooks.gone"));

  // ---- sources ----
  const forceLoad = (h) => h.load({ force: true }).then(() => null, (e) => {
    if (h.etag()) return null;
    return (e && e.message) || String(e);
  });

  // error: the hooks doc failed to load.
  const src = { error: null };
  async function fetchAll() { src.error = await forceLoad(handle()); }

  const docOf = () => (src.error ? null : handle().doc()) || {};
  const originsOf = () => (handle().meta().origins) || {};
  const items = () => M.hookItems(docOf(), originsOf(), { t: T });
  const itemOf = (event, key) => asArr(items()[event]).find((it) => it.key === key) || null;

  // The matcher as a row shows it: "All" when empty or when the event has none.
  const matcherName = (event, matcher) => (M.matcherMeaning(event) && matcher ? matcher : T("set.hooks.all"));
  const hookTitle = (it) => it.event + " · " + matcherName(it.event, it.matcher);
  // hookConfirmText: "The {event} hook {matcher} will be <kind>d", or the
  // variant without a matcher when there is none to name (not "hook All").
  const hookConfirmText = (kind, event, matcher) => (M.matcherMeaning(event) && matcher
    ? T("set.hooks.confirm." + kind, { event, matcher })
    : T("set.hooks.confirm." + kind + "Any", { event }));
  const cmdLine = (c) => (isObj(c) ? str(c.command) : "");

  // ---- the page on screen ----
  // view: {kind: "list"|"hook"|"new"|"json", host, event, key, loading, saving}
  let view = null;
  let renderSeq = 0;
  const onView = (v) => !!v && view === v && v.host.isConnected && !v.loading;
  let subscribed = false;
  function subscribe() {
    if (subscribed) return;
    subscribed = true;
    handle().onChange(() => changed());
  }

  const isDirtyBlock = (b) => {
    const a = b.querySelector(":scope > .sx-edit-actions");
    return !!a && !a.hidden;
  };

  // changed repaints the page a turn after a write or a reload. A hook page
  // whose hook is gone goes back to the list, unless its own save changed it
  // (the save routes to the new key itself).
  function changed() {
    const v = view;
    if (!onView(v)) return;
    setTimeout(() => {
      if (!onView(v) || v.saving) return;
      if (v.kind === "list") { paintList(v.host); return; }
      if (v.kind === "json") { jsonChanged(v); return; }
      if (v.kind === "hook") {
        if (!itemOf(v.event, v.key)) { leaveGone(v); return; }
        const blk = v.host.querySelector(".sx-edit-block");
        if (blk && isDirtyBlock(blk)) return; // keep unsaved text
        paintHook(v);
      }
    }, 0);
  }
  // renamedFrom remembers a save that changed a hook's key ("<event>:<new
  // key>" -> old key): when Undo restores the old entry, the page follows it
  // instead of saying the hook is gone.
  const renamedFrom = new Map();
  function leaveGone(v) {
    const old = renamedFrom.get(v.event + ":" + v.key);
    if (old && itemOf(v.event, old)) {
      go({ section: "hooks", item: "hook:" + v.event + ":" + old });
      return;
    }
    OS.ui.toast(T("set.hooks.gone"));
    go({ section: "hooks" });
  }
  // A refused write fires no onChange (a declined confirm): repaint from the doc.
  const afterWrite = (res) => { if (!res || !res.ok) changed(); return res; };
  // A server refusal (422) comes back inline.
  const inlineError = (res) => (res && !res.ok && res.reason === "error" && res.message ? invalid(res.message) : res);

  function replaceDoc(d, next) {
    for (const k of Object.keys(d)) delete d[k];
    Object.assign(d, next);
  }

  function confirmFor(message, o) {
    return Object.assign({
      title: T("set.hooks.confirmTitle"),
      message,
      confirmText: T("common.save"),
      cancelText: T("common.cancel"),
    }, o || {});
  }
  const isGuard = (it) => !!it && it.shipped && it.failClosed;

  // ---- writes ----
  async function deleteHook(it) {
    const confirm = isGuard(it)
      ? confirmFor(T("set.hooks.confirm.shippedDelete"), { confirmText: T("common.delete"), danger: true })
      : confirmFor(hookConfirmText("delete", it.event, it.matcher), { confirmText: T("common.delete"), danger: true });
    // On the hook page the deleted hook's page goes back to the list (no
    // "no longer exists" toast: the Saved toast with its Undo stays).
    const v = view && view.kind === "hook" ? view : null;
    if (v) v.saving = true;
    let res;
    try {
      res = await handle().save((d) => {
        if (M.findHook(d, it.event, it.key) === null) throw goneErr();
        replaceDoc(d, M.removeHook(d, it.event, it.key));
      }, { confirm });
    } finally {
      if (v) {
        setTimeout(() => {
          v.saving = false;
          if (res && res.ok && view === v) go({ section: "hooks" });
          else changed();
        }, 0);
      }
    }
    return v ? res : afterWrite(res);
  }

  // hookEdit reads an edit block's values into applyHookEdit's input, or
  // returns {error} for a value the block can refuse itself. A matcher regex
  // is left to the server (Go's regexp, 422 inline).
  function hookEdit(event, val, curMatcher) {
    const commands = asArr(val.commands);
    if (!commands.length) return { error: T("set.hooks.err.noCommands") };
    for (const c of commands) {
      if (!str(c.command).trim()) return { error: T("set.hooks.err.command") };
      const t = str(c.timeout).trim();
      if (t && !(/^\d+$/.test(t) && Number(t) > 0)) return { error: T("set.hooks.err.timeout") };
    }
    return {
      // An event without a matcher keeps whatever the entry holds (the page
      // does not show it).
      matcher: M.matcherMeaning(event) ? str(val.matcher).trim() : str(curMatcher),
      commands: commands.map((c) => ({
        command: str(c.command).trim(),
        timeout: str(c.timeout).trim(),
        fail_closed: !!c.fail_closed,
        from: c.from,
      })),
    };
  }

  async function saveHook(v, val) {
    const event = v.event;
    const key = v.key;
    const it = itemOf(event, key);
    const cur = M.findHook(handle().doc() || {}, event, key);
    if (cur === null || !it) return invalid(T("set.hooks.gone"));
    const edit = hookEdit(event, val, isObj(cur) ? cur.matcher : "");
    if (edit.error) return invalid(edit.error);
    const next = M.applyHookEdit(cur, edit);
    const newKey = PM.canonical(next);
    const stillGuards = asArr(next.hooks).some((c) => isObj(c) && c.fail_closed === true);
    let message;
    let extra = {};
    if (isGuard(it) && !stillGuards) {
      message = T("set.hooks.confirm.shippedGuard");
      extra = { danger: true };
    } else if (it.shipped) message = T("set.hooks.confirm.shippedEdit");
    else message = hookConfirmText("save", event, next.matcher);
    v.saving = true;
    let res;
    try {
      res = await handle().save((d) => {
        if (M.findHook(d, event, key) === null) throw goneErr();
        const dup = newKey !== key && M.findHook(d, event, newKey) !== null;
        // The edit made it a duplicate of another hook: drop this one.
        replaceDoc(d, dup ? M.removeHook(d, event, key) : M.replaceHook(d, event, key, next));
      }, { confirm: confirmFor(message, extra), quietError: true });
    } finally {
      // Route once the block has taken its saved values (no leave prompt).
      setTimeout(() => {
        v.saving = false;
        if (res && res.ok && newKey !== key) renamedFrom.set(event + ":" + newKey, key);
        if (res && res.ok && newKey !== key && view === v) go({ section: "hooks", item: "hook:" + event + ":" + newKey });
        else changed();
      }, 0);
    }
    return inlineError(res);
  }

  async function addNewHook(v, val) {
    const event = M.EVENTS.includes(val.event) ? val.event : "PreToolUse";
    const edit = hookEdit(event, val, "");
    if (edit.error) return invalid(edit.error);
    const entry = M.applyHookEdit({}, edit);
    const key = PM.canonical(entry);
    if (M.findHook(handle().doc() || {}, event, key) !== null) {
      return invalid(T("set.hooks.err.exists", { event }));
    }
    const res = await handle().save((d) => {
      replaceDoc(d, M.addHook(d, event, entry));
    }, { confirm: confirmFor(hookConfirmText("add", event, entry.matcher)), quietError: true });
    if (res && res.ok) setTimeout(() => { if (view === v) go({ section: "hooks", item: "hook:" + event + ":" + key }); }, 0);
    return inlineError(res);
  }

  // ---- rows ----
  function hookBadges(it) {
    const out = [];
    if (it.failClosed) out.push({ text: T("set.hooks.badge.failClosed"), tone: "warn" });
    if (it.shipped) out.push({ text: T("set.hooks.badge.shipped") });
    const first = it.commands[0];
    const to = isObj(first) ? Number(first.timeout) : 0;
    if (Number.isInteger(to) && to > 0) out.push({ text: T("set.hooks.badge.timeout", { n: to }) });
    return out;
  }

  function hookMeta(it) {
    const first = cmdLine(it.commands[0]);
    const more = it.commands.length - 1;
    return more > 0 ? first + " " + T("set.hooks.more", { n: more }) : first;
  }

  const hookRoute = (it) => ({ section: "hooks", item: "hook:" + it.event + ":" + it.key });

  function hookMenu(it, withEdit) {
    const out = [];
    if (withEdit) out.push({ label: T("common.edit"), onClick: () => go(hookRoute(it)) });
    out.push({ label: T("common.delete"), danger: true, onClick: () => deleteHook(it) });
    return out;
  }

  function renderRow(it) {
    const row = OS.ui.rowEl({
      icon: ICON,
      name: matcherName(it.event, it.matcher),
      badges: hookBadges(it),
      meta: hookMeta(it),
      menu: hookMenu(it, true),
      onOpen: () => go(hookRoute(it)),
    });
    row.classList.add("sx-hook-row");
    return row;
  }

  const newRoute = { section: "hooks", item: "new:hook" };
  function sectionMenu() {
    return [
      { label: T("set.hooks.editJson"), onClick: () => go({ section: "hooks", item: "json:hooks" }) },
    ];
  }

  // ---- list page ----
  let filterText = "";
  function paintList(host) {
    const all = items();
    const events = M.EVENTS.concat(Object.keys(all).filter((e) => !M.EVENTS.includes(e)))
      .filter((e) => asArr(all[e]).length);
    OS.ui.renderListPage(host, {
      filterPlaceholder: T("set.hooks.filter"),
      groups: {},
      extraGroups: events.map((e) => ({ label: e, items: all[e] })),
      renderRow,
      sectionMenu: sectionMenu(),
      primaryActions: [{ label: T("set.hooks.addHook"), onClick: () => go(newRoute) }],
      emptyState: { text: T("set.hooks.empty") },
    });
    const page = host.querySelector(".sx-list");
    const groupsEl = page.querySelector(".sx-groups");
    page.insertBefore(el("p", "settings-hint sx-hook-intro", T("set.hook.intro")), groupsEl);
    // Each event group gets its hint under the title (groups come in order).
    const secs = Array.from(page.querySelectorAll(".sx-group"));
    secs.forEach((sec, i) => {
      const title = sec.querySelector(".sx-group-title");
      if (title) title.classList.add("sx-hook-event");
      const hint = el("p", "sx-hook-hint", T("hook.hint." + events[i]));
      if (title) title.after(hint); else sec.prepend(hint);
    });
    if (!events.length) {
      const empty = page.querySelector(".sx-empty");
      if (empty) {
        empty.textContent = "";
        empty.classList.add("sx-hook-empty");
        empty.appendChild(el("div", null, T("set.hooks.empty")));
        const add = el("button", "btn-small", T("set.hooks.addHook"));
        add.type = "button";
        add.addEventListener("click", () => go(newRoute));
        empty.appendChild(add);
      }
    }
    const filter = page.querySelector(".sx-filter");
    if (filter) {
      filter.addEventListener("input", () => { filterText = filter.value; });
      if (filterText) {
        filter.value = filterText;
        filter.dispatchEvent(new Event("input"));
      }
    }
    if (src.error) {
      page.insertBefore(el("p", "settings-hint sx-conn-note is-error", T("set.hooks.loadFailed", { error: src.error })), groupsEl);
    }
  }

  // enter starts a visit: a fresh view, the doc reloaded, then the first paint.
  async function enter(host, v, firstPaint) {
    const seq = ++renderSeq;
    Object.assign(v, { host, loading: true });
    view = v;
    subscribe();
    host.innerHTML = "";
    host.appendChild(el("div", "sx-meta", T("set.overview.loading")));
    await fetchAll();
    v.loading = false;
    if (seq !== renderSeq || !host.isConnected || view !== v) return;
    firstPaint(v);
  }

  function renderList(host) {
    filterText = "";
    return enter(host, { kind: "list" }, (v) => paintList(v.host));
  }

  // ---- the commands control (editBlock kind "custom") ----
  // A value is a list of {command, timeout (text), fail_closed, from}; from is
  // the row's index in the saved entry (null for a new row) so applyHookEdit
  // keeps each command's unknown keys on it. get() returns a fresh copy.
  const copyCmds = (v) => asArr(v).map((c) => ({
    command: str(c && c.command),
    timeout: str(c && c.timeout),
    fail_closed: !!(c && c.fail_closed),
    from: c && Number.isInteger(c.from) ? c.from : null,
  }));
  const blankCmd = () => ({ command: "", timeout: "", fail_closed: false, from: null });

  function commandsControl(initial) {
    const box = el("div", "sx-hook-cmds");
    const list = el("div", "sx-hook-cmd-list");
    const listeners = [];
    const fire = () => listeners.forEach((fn) => fn());
    let rows = [];
    function addRow(c) {
      const node = el("div", "sx-hook-cmd");
      const cmd = el("input", "sx-input sx-hook-cmd-line");
      cmd.type = "text";
      cmd.spellcheck = false;
      cmd.value = c.command;
      cmd.placeholder = T("set.hook.cmdPlaceholder");
      cmd.setAttribute("aria-label", T("set.hooks.field.command"));
      const to = el("input", "sx-input sx-hook-cmd-timeout");
      to.type = "text";
      to.inputMode = "numeric";
      to.value = c.timeout;
      to.placeholder = T("set.hook.timeoutPlaceholder");
      to.setAttribute("aria-label", T("set.hooks.field.timeout"));
      to.setAttribute("data-tip", T("set.hooks.field.timeout"));
      const fcLabel = el("label", "sx-hook-cmd-fc");
      fcLabel.setAttribute("data-tip", T("set.hook.failClosedTip"));
      const fc = el("input");
      fc.type = "checkbox";
      fc.checked = c.fail_closed;
      fcLabel.appendChild(fc);
      fcLabel.appendChild(el("span", null, T("set.hooks.badge.failClosed")));
      const rm = el("button", "btn-small sx-row-remove", "×");
      rm.type = "button";
      rm.setAttribute("data-tip", T("set.hooks.removeCommand"));
      rm.setAttribute("aria-label", T("set.hooks.removeCommand"));
      const r = {
        node,
        get: () => ({ command: cmd.value, timeout: to.value, fail_closed: fc.checked, from: c.from }),
      };
      rm.addEventListener("click", () => {
        rows = rows.filter((x) => x !== r);
        node.remove();
        fire();
      });
      cmd.addEventListener("input", fire);
      to.addEventListener("input", fire);
      fc.addEventListener("change", fire);
      node.appendChild(cmd);
      node.appendChild(to);
      node.appendChild(fcLabel);
      node.appendChild(rm);
      rows.push(r);
      list.appendChild(node);
    }
    function set(v) {
      rows = [];
      list.innerHTML = "";
      copyCmds(v).forEach(addRow);
    }
    set(initial);
    const add = el("button", "btn-small sx-row-add", T("set.hooks.addCommand"));
    add.type = "button";
    add.addEventListener("click", () => { addRow(blankCmd()); fire(); });
    box.appendChild(list);
    box.appendChild(add);
    return {
      node: box,
      get: () => copyCmds(rows.map((r) => r.get())),
      set,
      onInput: (fn) => listeners.push(fn),
    };
  }

  // ---- detail pages ----
  const crumbs = (extra) => [{ label: T("settings.nav.hooks"), onClick: () => go({ section: "hooks" }) }].concat(extra);

  function loadFailedPage(host, title) {
    OS.ui.detailPage(host, { crumbs: crumbs([{ label: title }]), title, description: T("set.hooks.loadFailed", { error: src.error }) });
  }

  const matcherHint = (event) => {
    const m = M.matcherMeaning(event);
    return m ? T("set.hooks.matcherHint." + m) : "";
  };

  function hookFields(o) {
    const fields = [];
    if (o.withEvent) {
      fields.push({
        key: "event", label: T("set.hooks.field.event"), kind: "select", value: o.event,
        options: M.EVENTS.map((e) => ({ value: e, label: e })),
      });
    }
    if (o.withEvent || M.matcherMeaning(o.event)) {
      fields.push({
        key: "matcher", label: T("set.hooks.field.matcher"), value: o.matcher,
        hint: matcherHint(o.event), inputClass: "sx-hook-matcher",
        showIf: o.withEvent ? (v) => !!M.matcherMeaning(v.event) : undefined,
      });
    }
    fields.push({
      key: "commands", label: T("set.hooks.field.commands"), kind: "custom",
      control: () => commandsControl(o.commands),
    });
    return fields;
  }

  function paintHook(v) {
    const it = itemOf(v.event, v.key);
    if (!it) { leaveGone(v); return; }
    const commands = it.commands.map((c, i) => ({
      command: cmdLine(c),
      timeout: isObj(c) && c.timeout != null ? str(c.timeout) : "",
      fail_closed: isObj(c) && c.fail_closed === true,
      from: i,
    }));
    const blk = OS.ui.editBlock({
      fields: hookFields({ event: it.event, matcher: it.matcher, commands }),
      onSave: (val) => saveHook(v, val),
    });
    OS.ui.detailPage(v.host, {
      crumbs: crumbs([{ label: it.event }, { label: matcherName(it.event, it.matcher) }]),
      title: hookTitle(it),
      badges: hookBadges(it),
      menu: hookMenu(it, false),
      description: [T("hook.hint." + it.event), it.shipped ? T("set.hooks.shippedHint") : ""].filter(Boolean).join(" "),
      blocks: [{ title: T("set.hooks.hookBlock"), el: blk }],
    });
  }

  function paintNew(v) {
    const event = "PreToolUse";
    const blk = OS.ui.editBlock({
      fields: hookFields({ withEvent: true, event, matcher: "", commands: [blankCmd()] }),
      onSave: (val) => addNewHook(v, val),
    });
    // The matcher hint follows the event's meaning.
    const sel = blk.querySelector("select");
    const mInput = blk.querySelector(".sx-hook-matcher");
    const hintEl = mInput && mInput.parentElement && mInput.parentElement.querySelector(".sx-field-hint");
    if (sel && hintEl) {
      sel.addEventListener("change", () => { hintEl.textContent = matcherHint(sel.value); });
    }
    OS.ui.detailPage(v.host, {
      crumbs: crumbs([{ label: T("set.hooks.newTitle") }]),
      title: T("set.hooks.newTitle"),
      description: T("set.hook.intro"),
      blocks: [{ el: blk }],
    });
  }

  // ---- the JSON page ----
  const pretty = () => JSON.stringify(handle().doc() || {}, null, 2);

  function jsonChanged(v) {
    const p = v.json;
    if (!p) return;
    if (isDirtyBlock(p.blk)) {
      p.state.stale = pretty() !== p.state.base;
      p.notice.hidden = !p.state.stale;
    } else paintJson(v);
  }

  function paintJson(v) {
    const text = pretty();
    const state = { base: text, stale: false };
    const notice = el("div", "sx-conn-stale");
    const blk = OS.ui.editBlock({
      fields: [{ key: "json", label: T("set.conn.field.json"), kind: "textarea", value: text, rows: 20, inputClass: "sx-json-input" }],
      onSave: async (val) => {
        let parsed;
        try { parsed = JSON.parse(val.json); } catch (e) {
          return invalid(T("set.conn.err.json", { error: (e && e.message) || String(e) }));
        }
        if (!isObj(parsed)) return invalid(T("set.conn.err.jsonObject"));
        if (state.stale) {
          let ok = false;
          try {
            ok = await uiConfirm({
              message: T("set.conn.jsonStaleConfirm"),
              confirmText: T("set.conn.jsonReplace"),
              cancelText: T("common.cancel"),
            });
          } catch (_) { ok = false; }
          if (!ok) return { ok: false, reason: "cancelled" };
        }
        const res = await handle().save((doc) => replaceDoc(doc, parsed), { confirm: confirmFor(T("set.hooks.confirm.json")), quietError: true });
        if (res && res.ok) {
          state.base = JSON.stringify(parsed, null, 2);
          state.stale = false;
          notice.hidden = true;
        }
        return inlineError(afterWrite(res));
      },
    });
    const ta = blk.querySelector("textarea");
    if (ta) ta.spellcheck = false;
    notice.setAttribute("role", "status");
    notice.hidden = true;
    notice.appendChild(el("span", null, T("set.conn.jsonStale")));
    const reloadBtn = el("button", "btn-small", T("set.conn.jsonReloadText"));
    reloadBtn.type = "button";
    reloadBtn.addEventListener("click", () => {
      if (typeof blk.sxReset === "function") blk.sxReset();
      paintJson(v);
    });
    notice.appendChild(reloadBtn);
    blk.insertBefore(notice, blk.firstChild);
    OS.ui.detailPage(v.host, {
      crumbs: crumbs([{ label: "hooks.json" }]),
      title: "hooks.json",
      description: T("set.hooks.jsonHint"),
      blocks: [{ el: blk }],
    });
    v.json = { blk, state, notice };
  }

  // ---- routing ----
  function renderItem(host, route) {
    const item = String(route.item || "");
    const page = (v, title, paintFn) => enter(host, v, (vv) => {
      if (src.error) { loadFailedPage(host, title); return; }
      paintFn(vv);
    });
    if (item === "json:hooks") return page({ kind: "json" }, "hooks.json", paintJson);
    if (item === "new:hook") return page({ kind: "new" }, T("set.hooks.newTitle"), paintNew);
    if (item.startsWith("hook:")) {
      const rest = item.slice("hook:".length);
      const i = rest.indexOf(":");
      const event = i > 0 ? rest.slice(0, i) : "";
      const key = i > 0 ? rest.slice(i + 1) : "";
      if (event && key) return page({ kind: "hook", event, key }, T("settings.nav.hooks"), paintHook);
    }
    view = null;
    ++renderSeq;
    return go({ section: "hooks" });
  }

  function render(host, route) {
    if (route && route.item) return renderItem(host, route);
    return renderList(host);
  }

  // The search lists the hooks once the doc is loaded: the first query starts
  // the load (read only), later ones see the entries.
  let searchLoad = null;
  let searchLoaded = false;
  function search() {
    if (!searchLoad && !searchLoaded) {
      searchLoad = handle().load().then(() => { searchLoaded = true; }, () => {}).finally(() => { searchLoad = null; });
    }
    if (!searchLoaded && !handle().etag()) return [];
    return M.hooksSearchEntries(handle().doc() || {}, { t: T });
  }

  if (M && PM && OS.shell && OS.ui && OS.store) {
    OS.shell.registerSection("hooks", { render, search, title: () => T("settings.nav.hooks") });
  }
})();
