// The Permissions page of the Settings dialog: the default mode, the rules of
// permissions.json in three groups (Deny / Ask / Allow) plus the rules skills
// contribute (read only), the rule page (rule:<tier>:<canonical JSON>), the
// new-rule page (new:rule:<tier>) and the JSON page (json:permissions).
// Every write goes through the section store (OS.store.default) and asks
// first (a confirm object); Undo does not ask. A rule the server refuses (422)
// shows its message inline in the edit block.
// Loaded after settings/shell.js and settings/permissions-model.js.
(function () {
  "use strict";

  const OS = (window.OmnisSettings = window.OmnisSettings || {});
  const M = OS.permissionsModel;
  const T = (key, vars) => (typeof tr === "function" ? tr(key, vars) : key);
  const store = () => OS.store.default;
  const handle = () => store().section("permissions");
  const go = (route) => OS.shell && OS.shell.go(route);

  const svg = (inner) => `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${inner}</svg>`;
  const ICONS = {
    deny: svg(`<circle cx="12" cy="12" r="9"/><path d="M5.6 5.6l12.8 12.8"/>`),
    ask: svg(`<circle cx="12" cy="12" r="9"/><path d="M9.1 9a3 3 0 0 1 5.8 1c0 2-3 3-3 3"/><path d="M12 17h.01"/>`),
    allow: svg(`<circle cx="12" cy="12" r="9"/><path d="M8 12l3 3 5-6"/>`),
    skill: svg(`<path d="M13 2L3 14h9l-1 8 10-12h-9z"/>`),
  };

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
  const goneErr = () => new Error(T("set.perms.gone"));
  const tierLabel = (tier) => T("set.perms.group." + tier);
  // The tier inside a sentence (lower case: "the ask rule …").
  const tierWord = (tier) => T("set.perm.tier." + tier);

  // ---- sources ----
  async function getJSON(path) {
    try {
      const r = await apiFetch(path);
      if (!r.ok) return undefined;
      return await r.json();
    } catch (_) { return undefined; }
  }
  const forceLoad = (h) => h.load({ force: true }).then(() => null, (e) => {
    if (h.etag()) return null;
    return (e && e.message) || String(e);
  });

  // error: the permissions doc failed to load. skills: the rules skills
  // contribute (list page only). bypassDisabled: the administrator forbids
  // bypassPermissions.
  const src = { error: null, skills: [], bypassDisabled: false };

  async function fetchAll(withSkills) {
    const jobs = [forceLoad(handle()), getJSON("/api/permission-mode")];
    if (withSkills) jobs.push(getJSON("/api/config/skill-permissions"));
    const [err, pm, sk] = await Promise.all(jobs);
    src.error = err;
    src.bypassDisabled = !!(pm && pm.bypass_disabled);
    if (withSkills) src.skills = asArr(sk && sk.contributions);
  }

  const docOf = () => (src.error ? null : handle().doc()) || {};
  const originsOf = () => (handle().meta().origins) || {};
  const items = () => M.ruleItems(docOf(), originsOf(), { t: T });
  const itemOf = (tier, key) => asArr(items()[tier]).find((it) => it.key === key) || null;
  const modeOf = () => {
    const p = docOf().permissions;
    return (isObj(p) && typeof p.defaultMode === "string" && p.defaultMode) || "default";
  };

  // ---- the page on screen ----
  // view: {kind: "list"|"rule"|"new"|"json", host, tier, key, loading, saving}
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

  // changed repaints the page a turn after a write or a reload. A rule page
  // whose rule is gone goes back to the list, unless its own save renamed it
  // (the save routes to the new key itself).
  function changed() {
    const v = view;
    if (!onView(v)) return;
    setTimeout(() => {
      if (!onView(v) || v.saving) return;
      if (v.kind === "list") { paintList(v.host); return; }
      if (v.kind === "json") { jsonChanged(v); return; }
      if (v.kind === "rule") {
        if (!itemOf(v.tier, v.key)) { leaveGone(v); return; }
        const blk = v.host.querySelector(".sx-edit-block");
        if (blk && isDirtyBlock(blk)) return; // keep unsaved text
        paintRule(v);
      }
    }, 0);
  }
  // renamedFrom remembers a save that changed a rule's key ("<tier>:<new
  // key>" -> old key): when Undo restores the old rule, the page follows it
  // instead of saying the rule is gone.
  const renamedFrom = new Map();
  function leaveGone(v) {
    const old = renamedFrom.get(v.tier + ":" + v.key);
    if (old && itemOf(v.tier, old)) {
      go({ section: "permissions", item: "rule:" + v.tier + ":" + old });
      return;
    }
    OS.ui.toast(T("set.perms.gone"));
    go({ section: "permissions" });
  }
  // A refused write fires no onChange (a declined confirm): repaint from the doc.
  const afterWrite = (res) => { if (!res || !res.ok) changed(); return res; };

  // A server refusal (a rule that does not compile: 422) comes back inline.
  const inlineError = (res) => (res && !res.ok && res.reason === "error" && res.message ? invalid(res.message) : res);

  // replaceDoc turns a model result (a new doc) into the draft the store holds.
  function replaceDoc(d, next) {
    for (const k of Object.keys(d)) delete d[k];
    Object.assign(d, next);
  }

  function confirmFor(message, o) {
    return Object.assign({
      title: T("set.perms.confirmTitle"),
      message,
      confirmText: T("common.save"),
      cancelText: T("common.cancel"),
    }, o || {});
  }
  const shippedDeny = (it) => !!it && it.shipped && it.tier === "deny";

  // ---- writes ----
  async function deleteRule(it) {
    const confirm = shippedDeny(it)
      ? confirmFor(T("set.perms.confirm.shippedDeny"), { confirmText: T("common.delete"), danger: true })
      : confirmFor(T("set.perms.confirm.delete", { tier: tierWord(it.tier), rule: it.text }), { confirmText: T("common.delete"), danger: true });
    // On the rule page the deleted rule's page goes back to the list (no
    // "no longer exists" toast: the Saved toast with its Undo stays).
    const v = view && view.kind === "rule" ? view : null;
    if (v) v.saving = true;
    let res;
    try {
      res = await handle().save((d) => {
        if (M.findRule(d, it.tier, it.key) === null) throw goneErr();
        replaceDoc(d, M.removeRule(d, it.tier, it.key));
      }, { confirm });
    } finally {
      if (v) {
        setTimeout(() => {
          v.saving = false;
          if (res && res.ok && view === v) go({ section: "permissions" });
          else changed();
        }, 0);
      }
    }
    return v ? res : afterWrite(res);
  }

  async function moveRule(it, to) {
    const confirm = shippedDeny(it)
      ? confirmFor(T("set.perms.confirm.shippedDeny"), { confirmText: T("set.perms.move"), danger: true })
      : confirmFor(T("set.perms.confirm.move", { rule: it.text, from: tierWord(it.tier), to: tierWord(to) }), { confirmText: T("set.perms.move") });
    const v = view && view.kind === "rule" ? view : null;
    if (v) v.saving = true;
    let res;
    try {
      res = await handle().save((d) => {
        if (M.findRule(d, it.tier, it.key) === null) throw goneErr();
        replaceDoc(d, M.moveRule(d, it.tier, it.key, to));
      }, { confirm });
    } finally {
      setTimeout(() => {
        if (v) v.saving = false;
        if (v && res && res.ok && view === v) go({ section: "permissions", item: "rule:" + to + ":" + it.key });
        else changed();
      }, 0);
    }
    return res;
  }

  // A deliberate action (save, not change): two quick picks are two writes,
  // each with its own confirm, never one write after two confirms.
  function changeMode(mode) {
    const risky = mode === "bypassPermissions" || mode === "dontAsk";
    return handle().save((d) => {
      if (!isObj(d.permissions)) d.permissions = {};
      d.permissions.defaultMode = mode;
    }, { confirm: confirmFor(T("set.perms.confirm.mode", { mode }), { confirmText: T("set.perms.changeMode"), danger: risky }) }).then(afterWrite);
  }

  // ruleEdit reads an edit block's values into applyRuleEdit's input.
  function ruleEdit(val) {
    return {
      pattern: str(val.pattern).trim(),
      reason: str(val.reason).trim(),
      tools: OS.ui.cleanList(val.tools) || [],
      cwd: str(val.cwd).trim(),
    };
  }

  async function saveRule(v, val) {
    const edit = ruleEdit(val);
    if (!edit.pattern) return invalid(T("set.perms.err.pattern"));
    const tier = v.tier;
    const key = v.key;
    const cur = M.findRule(handle().doc() || {}, tier, key);
    if (cur === null) return invalid(T("set.perms.gone"));
    const next = M.applyRuleEdit(cur, edit);
    const newKey = M.canonical(next);
    // A shipped deny whose match changes (pattern, tools, cwd) no longer
    // blocks what it blocked: as serious as deleting it.
    const it = itemOf(tier, key);
    const curTools = isObj(cur) ? asArr(cur.tools) : [];
    const nextTools = isObj(next) ? asArr(next.tools) : [];
    const curCwd = isObj(cur) && typeof cur.cwd === "string" ? cur.cwd : "";
    const nextCwd = isObj(next) && typeof next.cwd === "string" ? next.cwd : "";
    const matchChanged = M.ruleText(cur) !== M.ruleText(next)
      || M.canonical(curTools) !== M.canonical(nextTools) || curCwd !== nextCwd;
    const confirm = shippedDeny(it) && matchChanged
      ? confirmFor(T("set.perms.confirm.shippedDenyEdit"), { danger: true })
      : confirmFor(T("set.perms.confirm.save", { tier: tierWord(tier), rule: M.ruleText(next) }));
    v.saving = true;
    let res;
    try {
      res = await handle().save((d) => {
        const list = asArr(isObj(d.permissions) ? d.permissions[tier] : null).slice();
        const i = list.findIndex((r) => M.canonical(r) === key);
        if (i < 0) throw goneErr();
        const j = list.findIndex((r, n) => n !== i && M.canonical(r) === newKey);
        if (j >= 0) list.splice(i, 1); // the edit made it a duplicate
        else list[i] = next;
        replaceDoc(d, M.setRules(d, tier, list));
      }, { confirm, quietError: true });
    } finally {
      // Route once the block has taken its saved values (no leave prompt).
      setTimeout(() => {
        v.saving = false;
        if (res && res.ok && newKey !== key) renamedFrom.set(tier + ":" + newKey, key);
        if (res && res.ok && newKey !== key && view === v) go({ section: "permissions", item: "rule:" + tier + ":" + newKey });
        else changed();
      }, 0);
    }
    return inlineError(res);
  }

  async function addNewRule(v, val) {
    const edit = ruleEdit(val);
    if (!edit.pattern) return invalid(T("set.perms.err.pattern"));
    const tier = M.TIERS.includes(val.tier) ? val.tier : "ask";
    const rule = M.applyRuleEdit("", edit);
    const key = M.canonical(rule);
    if (M.findRule(handle().doc() || {}, tier, key) !== null) {
      return invalid(T("set.perms.err.exists", { tier: tierWord(tier) }));
    }
    const res = await handle().save((d) => {
      replaceDoc(d, M.addRule(d, tier, rule));
    }, { confirm: confirmFor(T("set.perms.confirm.add", { tier: tierWord(tier), rule: M.ruleText(rule) })), quietError: true });
    if (res && res.ok) setTimeout(() => { if (view === v) go({ section: "permissions", item: "rule:" + tier + ":" + key }); }, 0);
    return inlineError(res);
  }

  // ---- rows ----
  function ruleBadges(it, withTier) {
    const out = [];
    if (withTier) out.push({ text: tierLabel(it.tier), tone: it.tier === "deny" ? "error" : it.tier === "ask" ? "warn" : "info" });
    if (isObj(it.rule) && typeof it.rule.regex === "string") out.push({ text: T("set.perms.badge.regex") });
    if (it.shipped) out.push({ text: T("set.perms.badge.shipped") });
    if (it.cwd) out.push({ text: T("set.perms.badge.project") });
    return out;
  }

  function ruleMeta(it) {
    const parts = [];
    if (it.reason) parts.push(it.reason);
    if (it.tools.length) parts.push(T("set.perms.meta.tools", { tools: it.tools.join(", ") }));
    if (it.cwd) parts.push(it.cwd);
    return parts.join(" · ");
  }

  const ruleRoute = (it) => ({ section: "permissions", item: "rule:" + it.tier + ":" + it.key });

  function ruleMenu(it, withEdit) {
    const out = [];
    if (withEdit) out.push({ label: T("common.edit"), onClick: () => go(ruleRoute(it)) });
    for (const to of M.TIERS) {
      if (to !== it.tier) out.push({ label: T("set.perms.moveTo", { tier: tierWord(to) }), onClick: () => moveRule(it, to) });
    }
    out.push({ label: T("common.delete"), danger: true, onClick: () => deleteRule(it) });
    return out;
  }

  function renderRow(it) {
    if (it.skill) return skillRow(it);
    const row = OS.ui.rowEl({
      icon: ICONS[it.tier],
      name: it.text,
      badges: ruleBadges(it, false),
      meta: ruleMeta(it),
      menu: ruleMenu(it, true),
      onOpen: () => go(ruleRoute(it)),
    });
    row.classList.add("sx-perm-row", "sx-perm-row--" + it.tier);
    return row;
  }

  // A rule a skill contributes: read only, not clickable.
  function skillRow(it) {
    const row = OS.ui.rowEl({
      icon: ICONS.skill,
      name: it.pattern,
      badges: [
        { text: tierLabel(it.tier), tone: it.tier === "deny" ? "error" : it.tier === "ask" ? "warn" : "info" },
        { text: it.skill },
      ],
      meta: it.reason,
    });
    row.classList.add("sx-perm-row", "sx-perm-skill");
    return row;
  }

  function skillItems() {
    const out = [];
    for (const c of src.skills) {
      if (!isObj(c)) continue;
      for (const tier of M.TIERS) {
        for (const r of asArr(c[tier])) {
          const pattern = typeof r === "string" ? r : str(r && r.pattern);
          if (!pattern) continue;
          out.push({ skill: str(c.skill), tier, pattern, reason: isObj(r) ? str(r.reason) : "" });
        }
      }
    }
    return out;
  }

  // addActions: one "Add rule" button whose menu picks the tier.
  function addActions() {
    return [{
      label: T("set.perms.addRuleBtn"),
      items: M.TIERS.map((tier) => ({
        label: T("set.perms.addRule", { tier: tierWord(tier) }),
        onClick: () => go({ section: "permissions", item: "new:rule:" + tier }),
      })),
    }];
  }

  function sectionMenu() {
    return [
      { label: T("set.perms.editJson"), onClick: () => go({ section: "permissions", item: "json:permissions" }) },
    ];
  }

  // ---- list page ----
  function modeBlock() {
    const box = el("section", "sx-perm-mode");
    box.appendChild(el("h3", "sx-group-title", T("set.hdr.defaultMode")));
    const field = OS.ui.selectField({
      label: T("set.perms.modeLabel"),
      hint: T("set.perm.modeHint") + " " + T("set.perm.sessionHint"),
      value: modeOf(),
      options: M.MODES.map((m) => ({ value: m, label: m })),
      onChange: (m) => { changeMode(m); },
    });
    if (src.bypassDisabled) {
      const sel = field.querySelector("select");
      const opt = sel && sel.querySelector('option[value="bypassPermissions"]');
      if (opt) opt.disabled = true;
      if (sel) sel.setAttribute("data-tip", T("set.perms.bypassDisabled"));
      field.appendChild(el("div", "sx-field-hint", T("set.perms.bypassDisabled")));
    }
    box.appendChild(field);
    return box;
  }

  let filterText = "";
  function paintList(host) {
    const all = items();
    const skills = skillItems();
    OS.ui.renderListPage(host, {
      filterPlaceholder: T("set.perms.filter"),
      groups: {},
      extraGroups: M.TIERS.map((tier) => ({ label: tierLabel(tier), items: all[tier] }))
        .concat([{ label: T("set.hdr.fromSkills"), items: skills }]),
      renderRow,
      sectionMenu: sectionMenu(),
      primaryActions: addActions(),
      emptyState: { text: T("set.perms.empty") },
      footerLink: { label: T("set.perms.browseRegistries"), onClick: () => go({ section: "registries", item: "kind:permissions" }) },
    });
    const page = host.querySelector(".sx-list");
    page.insertBefore(modeBlock(), page.firstChild);
    const filter = page.querySelector(".sx-filter");
    if (filter) {
      filter.addEventListener("input", () => { filterText = filter.value; });
      if (filterText) {
        filter.value = filterText;
        filter.dispatchEvent(new Event("input"));
      }
    }
    if (src.error) {
      const groups = page.querySelector(".sx-groups");
      page.insertBefore(el("p", "settings-hint sx-conn-note is-error", T("set.perms.loadFailed", { error: src.error })), groups);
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
    await fetchAll(v.kind === "list");
    v.loading = false;
    if (seq !== renderSeq || !host.isConnected || view !== v) return;
    firstPaint(v);
  }

  function renderList(host) {
    filterText = "";
    return enter(host, { kind: "list" }, (v) => paintList(v.host));
  }

  // ---- detail pages ----
  const crumbs = (extra) => [{ label: T("settings.nav.permissions"), onClick: () => go({ section: "permissions" }) }].concat(extra);

  function loadFailedPage(host, title) {
    OS.ui.detailPage(host, { crumbs: crumbs([{ label: title }]), title, description: T("set.perms.loadFailed", { error: src.error }) });
  }

  function ruleFields(o) {
    return [
      { key: "pattern", label: T("set.perms.field.pattern"), value: o.pattern, hint: T("set.perms.hint.pattern"), inputClass: "sx-perm-mono" },
      { key: "reason", label: T("set.perms.field.reason"), value: o.reason, hint: T("set.perms.hint.reason") },
      { key: "tools", label: T("set.perms.field.tools"), kind: "list", value: o.tools, hint: T("set.perms.hint.tools") },
      { key: "cwd", label: T("set.perms.field.cwd"), value: o.cwd, hint: T("set.perms.hint.cwd") },
    ];
  }

  function paintRule(v) {
    const it = itemOf(v.tier, v.key);
    if (!it) { leaveGone(v); return; }
    const blk = OS.ui.editBlock({
      fields: ruleFields({ pattern: it.text, reason: it.reason, tools: it.tools.map(str), cwd: it.cwd }),
      onSave: (val) => saveRule(v, val),
    });
    const page = OS.ui.detailPage(v.host, {
      crumbs: crumbs([{ label: tierLabel(it.tier) }, { label: it.text }]),
      title: it.text,
      badges: ruleBadges(it, true),
      menu: ruleMenu(it, false),
      description: it.shipped ? T("set.perms.shippedHint") : "",
      blocks: [{ title: T("set.perms.ruleBlock"), el: blk }],
    });
    const title = page.querySelector(".sx-detail-title");
    if (title) title.classList.add("sx-perm-mono");
  }

  function paintNew(v) {
    const fields = [{
      key: "tier", label: T("set.perms.field.tier"), kind: "select", value: v.tier,
      options: M.TIERS.map((t) => ({ value: t, label: tierLabel(t) })),
    }].concat(ruleFields({ pattern: "", reason: "", tools: [], cwd: "" }));
    const blk = OS.ui.editBlock({ fields, onSave: (val) => addNewRule(v, val) });
    OS.ui.detailPage(v.host, {
      crumbs: crumbs([{ label: T("set.perms.newTitle") }]),
      title: T("set.perms.newTitle"),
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
        const res = await handle().save((doc) => replaceDoc(doc, parsed), { confirm: confirmFor(T("set.perms.confirm.json")), quietError: true });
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
      crumbs: crumbs([{ label: "permissions.json" }]),
      title: "permissions.json",
      description: T("set.perms.jsonHint"),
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
    if (item === "json:permissions") return page({ kind: "json" }, "permissions.json", paintJson);
    if (item.startsWith("new:rule:")) {
      const tier = item.slice("new:rule:".length);
      return page({ kind: "new", tier: M.TIERS.includes(tier) ? tier : "ask" }, T("set.perms.newTitle"), paintNew);
    }
    if (item.startsWith("rule:")) {
      const rest = item.slice("rule:".length);
      const i = rest.indexOf(":");
      const tier = i > 0 ? rest.slice(0, i) : "";
      const key = i > 0 ? rest.slice(i + 1) : "";
      if (M.TIERS.includes(tier) && key) {
        return page({ kind: "rule", tier, key }, T("settings.nav.permissions"), paintRule);
      }
    }
    view = null;
    ++renderSeq;
    return go({ section: "permissions" });
  }

  function render(host, route) {
    if (route && route.item) return renderItem(host, route);
    return renderList(host);
  }

  // The search lists the rules once the doc is loaded: the first query starts
  // the load (read only), later ones see the entries.
  let searchLoad = null;
  let searchLoaded = false;
  function search() {
    if (!searchLoad && !searchLoaded) {
      searchLoad = handle().load().then(() => { searchLoaded = true; }, () => {}).finally(() => { searchLoad = null; });
    }
    if (!searchLoaded && !handle().etag()) return [];
    return M.permissionsSearchEntries(handle().doc() || {}, { t: T });
  }

  if (M && OS.shell && OS.ui && OS.store) {
    OS.shell.registerSection("permissions", { render, search, title: () => T("settings.nav.permissions") });
  }
})();
