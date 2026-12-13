// The Registries page of the Settings dialog: the remote registries (GitHub,
// GitLab, Gitea repositories) skills, agents, squads, MCP servers, A2A peers,
// commands and permission rule-sets are installed from.
//
// Routes (item): kind:<kind> (the list filtered to one kind), registry:<id>
// and registry:<id>:<kind> (a registry's settings + one tab per served kind),
// item:<id>:<kind>:<dir_path> (one remote item), new:registry.
//
// No section store: registries go through /api/registries, browsing and
// installing through each kind's /remotes routes (registries-model.js builds
// the URLs). A visit sends only GETs; every write is a deliberate Save,
// Delete, Install or Reindex. Remote content is untrusted: markdown renders
// only through renderSafeMarkdown (registriesModel.renderContent), anything
// else as text.
// Loaded after settings/shell.js, settings/skills-model.js and
// settings/registries-model.js.
(function () {
  "use strict";

  const OS = (window.OmnisSettings = window.OmnisSettings || {});
  const M = OS.registriesModel;
  const T = (key, vars) => (typeof tr === "function" ? tr(key, vars) : key);
  const go = (route) => OS.shell && OS.shell.go(route);
  const asArr = (v) => (Array.isArray(v) ? v : []);
  const enc = encodeURIComponent;

  const ICON = `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 16V8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16z"/><polyline points="3.27 6.96 12 12.01 20.73 6.96"/><line x1="12" y1="22.08" x2="12" y2="12"/></svg>`;
  const PROVIDERS = ["github", "gitlab", "gitea"];

  function el(tag, cls, text) {
    const e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text != null) e.textContent = text;
    return e;
  }

  const kindLabel = (id) => { const k = M.kindOf(id); return k ? T(k.labelKey) : id; };
  const errMsg = (e) => (e && e.message) || String(e);

  async function readError(r) {
    let j = null;
    try { j = await r.json(); } catch (_) { /* no body */ }
    return { body: j || {}, message: (j && (j.error || j.message)) || "HTTP " + r.status };
  }

  // ---- sources (GET only) ----
  const src = { remotes: [], error: null, reindex: false };

  async function fetchRemotes() {
    try {
      const r = await apiFetch("/api/registries");
      if (!r.ok) throw new Error((await readError(r)).message);
      const j = await r.json();
      src.remotes = asArr(j && j.remotes);
      src.error = null;
    } catch (e) {
      src.remotes = [];
      src.error = errMsg(e);
    }
  }
  async function fetchReindex() {
    try {
      const r = await apiFetch("/api/registries/reindex");
      const j = r.ok ? await r.json() : null;
      src.reindex = !!(j && j.available);
    } catch (_) { src.reindex = false; }
  }

  const items = () => M.registryItems(src.remotes, { t: T });
  const findReg = (id) => items().find((r) => r.id === id) || null;

  // ---- writes ----
  async function deleteRegistry(reg) {
    const kinds = reg.kinds.map(kindLabel).join(", ") || "-";
    const ok = await uiConfirm({
      title: T("set.regs.deleteTitle"),
      message: T("set.regs.deleteMsg", { name: reg.name, kinds }),
      confirmText: T("set.regs.delete"),
      cancelText: T("common.cancel"),
      danger: true,
    });
    if (!ok) return false;
    try {
      const r = await apiFetch("/api/registries/" + enc(reg.id), { method: "DELETE" });
      if (!r.ok && r.status !== 404) throw new Error((await readError(r)).message);
    } catch (e) {
      OS.ui.toast(T("set.regs.actionFailed", { error: errMsg(e) }));
      return false;
    }
    OS.ui.toast(T("set.regs.deleted", { name: reg.name }));
    return true;
  }

  async function reindex() {
    OS.ui.toast(T("set.regs.reindexing"), { timeoutMs: 120000 });
    try {
      const r = await apiFetch("/api/registries/reindex", { method: "POST" });
      if (!r.ok) throw new Error((await readError(r)).message);
      const j = await r.json().catch(() => ({}));
      OS.ui.toast(T("set.regs.reindexed", { count: (j && j.indexed) || 0 }));
    } catch (e) {
      OS.ui.toast(T("set.regs.reindexFailed", { error: errMsg(e) }));
    }
  }

  // installNote names what may come with the item (Global Constraints).
  function installNote(kind) {
    switch (kind) {
      case "agents": return T("set.regs.install.withAgent");
      case "squads": return T("set.regs.install.withSquad");
      case "skills": return T("set.regs.install.withSkill");
      case "permissions": return T("set.regs.install.withPermissions");
      default: return "";
    }
  }

  // The warnings of the last install of each item, kept for its item page.
  const lastInstall = new Map(); // "<id>:<kind>:<dir>" -> {warnings, deps}
  const itemKey = (regId, kind, dir) => regId + ":" + kind + ":" + dir;
  // A browse may not see an install made since the server started (its
  // "installed" check reads the skill dir resolved at boot): an item installed
  // from this page counts as installed.
  const isInstalled = (regId, kind, it) => !!(it.installed || lastInstall.has(itemKey(regId, kind, it.dirPath)));

  // reloadConfig reloads the configuration and the store sections an install
  // may change; it resolves the error message when the reload failed (null
  // otherwise). The caller reports it: a toast of its own would be replaced by
  // the install toast right after.
  async function reloadConfig() {
    try {
      const r = await apiFetch("/api/config/reload", { method: "POST" });
      if (!r.ok) throw new Error((await readError(r)).message);
    } catch (e) {
      return errMsg(e);
    }
    if (OS.announceReload) OS.announceReload();
    const st = OS.store && OS.store.default;
    if (!st) return;
    await Promise.all(["agent", "mcp", "a2a", "permissions"].map((n) =>
      Promise.resolve().then(() => st.section(n).load({ force: true })).catch(() => {})));
    return null;
  }

  // install asks, posts, reports; resolves true when the item was installed.
  async function install(reg, kind, it) {
    const note = installNote(kind);
    const message = T(it.installed ? "set.regs.reinstallMsg" : "set.regs.installMsg", {
      name: it.name, registry: reg.name, kind: kindLabel(kind),
    }) + (note ? "\n\n" + note : "");
    const askOpts = {
      title: T(it.installed ? "set.regs.reinstallTitle" : "set.regs.installTitle"),
      message,
      confirmText: T(it.installed ? "set.regs.reinstall" : "set.regs.install"),
      cancelText: T("common.cancel"),
    };
    if (kind === "agents") askOpts.checkbox = { label: T("set.regs.enableNow"), checked: true };
    const ans = await uiConfirm(askOpts);
    const ok = kind === "agents" ? !!(ans && ans.ok) : !!ans;
    if (!ok) return false;
    const enable = kind === "agents" ? !!(ans && ans.checked) : false;
    const body = M.installBody(kind, { enable });
    let res;
    try {
      OS.ui.toast(T("set.regs.installing", { name: it.name }), { timeoutMs: 120000 });
      const r = await apiFetch(M.installUrl(kind, reg.id, it.dirPath), {
        method: "POST",
        body: body === undefined ? undefined : JSON.stringify(body),
      });
      if (!r.ok) throw new Error((await readError(r)).message);
      res = await r.json().catch(() => ({}));
    } catch (e) {
      OS.ui.toast(T("set.regs.installFailed", { name: it.name, error: errMsg(e) }), { timeoutMs: 15000 });
      return false;
    }
    const out = M.installResult(kind, res, { t: T });
    lastInstall.set(itemKey(reg.id, kind, it.dirPath), out);
    // A skill install that merged commands / permission rule-sets changed the
    // permissions document too.
    if (kind === "skills" && out.deps && out.deps.length) {
      const st = OS.store && OS.store.default;
      if (st) await Promise.resolve().then(() => st.section("permissions").load({ force: true })).catch(() => {});
    }
    const reloadErr = M.needsReload(kind) ? await reloadConfig() : null;
    const name = out.name || it.name;
    if (reloadErr) {
      // Listed with the install warnings on the item page too.
      const n = out.warnings.length;
      out.warnings.push(T("set.regs.reloadFailedWarn", { error: reloadErr }));
      OS.ui.toast(name + ": " + T("set.regs.reloadFailed", { error: reloadErr }) +
        (n ? " · " + T("set.regs.warnCount", { count: n }) : ""), { timeoutMs: 20000 });
    } else {
      OS.ui.toast(name + ": " + T(out.message, { count: out.warnings.length }),
        { timeoutMs: out.warnings.length ? 15000 : 6000 });
    }
    return true;
  }

  // ---- registry rows ----
  function badgesOf(reg) {
    const b = reg.kinds.map((id) => ({ text: kindLabel(id), tone: "neutral" }));
    if (reg.hasToken) b.push({ text: T("set.regs.token"), tone: "info" });
    return b;
  }

  // ---- the page on screen ----
  let renderSeq = 0;
  let current = null; // {host, kind} on a list page

  function sectionMenu() {
    return src.reindex ? [{ label: T("set.regs.reindex"), onClick: reindex }] : [];
  }

  function paintList(host, kind) {
    const all = items();
    const list = kind ? all.filter((r) => r.kinds.includes(kind)) : all;
    const open = (r) => go({ section: "registries", item: "registry:" + r.id + (kind ? ":" + kind : "") });
    OS.ui.renderListPage(host, {
      filterPlaceholder: T("set.regs.filter"),
      sectionMenu: sectionMenu(),
      primaryActions: [{ label: T("set.regs.add"), onClick: () => go({ section: "registries", item: "new:registry" + (kind ? ":" + kind : "") }) }],
      emptyState: { text: T("set.regs.empty") },
      groups: {},
      extraGroups: [{ label: kind ? kindLabel(kind) : T("settings.nav.registries"), items: list }],
      renderRow: (r) => OS.ui.rowEl({
        icon: ICON,
        name: r.name,
        badges: badgesOf(r),
        meta: r.url,
        menu: [
          { label: T("set.regs.open"), onClick: () => open(r) },
          { label: T("set.regs.delete"), danger: true, onClick: async () => { if (await deleteRegistry(r)) reloadList(); } },
        ],
        onOpen: () => open(r),
      }),
      footerLink: kind ? { label: T("set.regs.allRegistries"), onClick: () => go({ section: "registries" }) } : undefined,
    });
    const page = host.querySelector(".sx-list");
    const groups = page.querySelector(".sx-groups");
    if (src.error) page.insertBefore(el("p", "settings-hint sx-conn-note sx-reg-error", T("set.regs.loadFailed", { error: src.error })), groups);
    if (!list.length) {
      const empty = el("div", "sx-reg-empty");
      empty.appendChild(el("p", "settings-hint", T(kind ? "set.regs.emptyKind" : "set.regs.empty", { kind: kind ? kindLabel(kind) : "" })));
      const add = el("button", "sx-action", T("set.regs.add"));
      add.type = "button";
      add.addEventListener("click", () => go({ section: "registries", item: "new:registry" + (kind ? ":" + kind : "") }));
      empty.appendChild(add);
      const def = groups.querySelector(".sx-empty");
      if (def) def.remove();
      groups.appendChild(empty);
    }
  }

  async function renderList(host, kind) {
    const seq = ++renderSeq;
    current = { host, kind };
    host.innerHTML = "";
    host.appendChild(el("div", "sx-meta", T("set.overview.loading")));
    await Promise.all([fetchRemotes(), fetchReindex()]);
    if (seq !== renderSeq || !host.isConnected) return;
    paintList(host, kind);
  }

  async function reloadList() {
    if (!current || !current.host.isConnected) return;
    await renderList(current.host, current.kind);
  }

  // ---- the edit block (registry page and new:registry) ----
  function kindsControl(value) {
    const box = el("div", "sx-reg-kinds");
    const boxes = [];
    for (const k of M.KINDS) {
      const lab = el("label", "sx-reg-kind");
      const c = el("input");
      c.type = "checkbox";
      c.value = k.id;
      c.checked = value.includes(k.id);
      lab.appendChild(c);
      lab.appendChild(el("span", null, T(k.labelKey)));
      box.appendChild(lab);
      boxes.push(c);
    }
    return {
      node: box,
      get: () => boxes.filter((c) => c.checked).map((c) => c.value),
      set: (v) => { const s = asArr(v); for (const c of boxes) c.checked = s.includes(c.value); },
      onInput: (fn) => boxes.forEach((c) => c.addEventListener("change", fn)),
    };
  }

  function tokenControl() {
    const i = el("input", "sx-input");
    i.type = "password";
    i.autocomplete = "new-password";
    i.spellcheck = false;
    i.placeholder = T("set.regs.tokenPlaceholder");
    return {
      node: i,
      get: () => i.value,
      set: (v) => { i.value = v == null ? "" : v; },
      onInput: (fn) => i.addEventListener("input", fn),
    };
  }

  function registryBlock(o) {
    return OS.ui.editBlock({
      fields: [
        { key: "name", kind: "text", label: T("set.regs.field.name"), placeholder: T("set.regs.namePlaceholder"), value: o.name || "" },
        { key: "url", kind: "text", label: T("set.regs.field.url"), hint: T("set.regs.urlHint"), placeholder: "https://github.com/org/repo/tree/main/skills", value: o.url || "" },
        {
          key: "provider", kind: "select", label: T("set.regs.field.provider"), value: o.provider || "",
          options: [{ value: "", label: T("set.regs.providerAuto") }].concat(PROVIDERS.map((p) => ({ value: p, label: p }))),
        },
        { key: "kinds", kind: "custom", label: T("set.regs.field.kinds"), hint: T("set.regs.kindsHint"), control: () => kindsControl(asArr(o.kinds)) },
        {
          key: "token", kind: "custom", label: T("set.regs.field.token"),
          hint: T(o.hasToken ? "set.regs.tokenKeepHint" : "set.regs.tokenHint"), control: tokenControl,
        },
      ],
      onSave: o.onSave,
    });
  }

  function checkValues(v) {
    if (!String(v.url || "").trim()) return { ok: false, reason: "invalid", message: T("set.regs.err.url") };
    if (!asArr(v.kinds).length) return { ok: false, reason: "invalid", message: T("set.regs.err.kinds") };
    return null;
  }

  async function saveError(r) {
    const e = await readError(r);
    if (r.status === 400 || r.status === 409) {
      const key = e.body.code === "BAD_URL" ? "set.regs.err.badUrl"
        : e.body.code === "DUPLICATE" ? "set.regs.err.duplicate" : "set.regs.err.invalid";
      return { ok: false, reason: "invalid", message: T(key, { error: e.message }) };
    }
    OS.ui.toast(T("set.regs.saveFailed", { error: e.message }));
    return { ok: false };
  }

  // ---- registry page ----
  let regPage = null; // {host, id, tab, reg}

  async function saveRegistry(p, v) {
    const bad = checkValues(v);
    if (bad) return bad;
    const body = {
      name: String(v.name || "").trim(),
      url: String(v.url || "").trim(),
      provider: v.provider || "",
      kinds: asArr(v.kinds),
    };
    if (String(v.token || "").trim()) body.token = String(v.token).trim();
    let r;
    try {
      r = await apiFetch("/api/registries/" + enc(p.id), { method: "PUT", body: JSON.stringify(body) });
    } catch (e) {
      OS.ui.toast(T("set.regs.saveFailed", { error: errMsg(e) }));
      return { ok: false };
    }
    if (!r.ok) return saveError(r);
    OS.ui.toast(T("set.regs.saved", { name: body.name || p.reg.name }));
    // Repaint from the server once the block took the saved values: the token
    // field empties and the tabs follow the kinds.
    setTimeout(() => { if (regPage === p && p.host.isConnected) renderRegistryPage(p.host, p.id, p.tab, ++renderSeq); }, 0);
    return { ok: true };
  }

  function tabBody(p, box) {
    const reg = p.reg;
    const kind = p.tab;
    box.innerHTML = "";
    const seq = (p.tabSeq = (p.tabSeq || 0) + 1);
    box.appendChild(el("div", "sx-meta", T("set.regs.browsing", { kind: kindLabel(kind) })));
    (async () => {
      let body = null;
      let error = null;
      try {
        const r = await apiFetch(M.browseUrl(kind, reg.id));
        if (!r.ok) throw new Error((await readError(r)).message);
        body = await r.json();
      } catch (e) { error = errMsg(e); }
      if (regPage !== p || p.tabSeq !== seq || !box.isConnected) return;
      box.innerHTML = "";
      if (error) {
        box.appendChild(el("p", "sx-reg-error", T("set.regs.browseFailed", { kind: kindLabel(kind), error })));
        return;
      }
      const res = M.browseItems(kind, body);
      if (res.truncated) box.appendChild(el("p", "settings-hint", T("set.regs.truncated")));
      if (!res.count) {
        box.appendChild(el("p", "settings-hint", T("set.regs.browseEmpty", { kind: kindLabel(kind) })));
        return;
      }
      box.appendChild(el("div", "sx-meta sx-reg-count", T("set.regs.itemCount", { count: res.count })));
      for (const g of res.groups) {
        const sec = el("section", "sx-reg-browse-group");
        if (g.label) sec.appendChild(el("h4", "sx-reg-group-title", g.label));
        for (const it of g.items) sec.appendChild(itemRow(reg, kind, it, () => tabBody(p, box)));
        box.appendChild(sec);
      }
    })();
  }

  function itemRow(reg, kind, it, rebrowse) {
    it = Object.assign({}, it, { installed: isInstalled(reg.id, kind, it) });
    const open = () => go({ section: "registries", item: "item:" + reg.id + ":" + kind + ":" + it.dirPath });
    let btn = null;
    const row = OS.ui.rowEl({
      name: it.name,
      badges: it.installed ? [{ text: T("set.reg.installed"), tone: "info" }] : [],
      meta: it.description || it.dirPath,
      action: {
        label: T(it.installed ? "set.regs.reinstall" : "set.regs.install"),
        onClick: async () => {
          if (btn && btn.disabled) return;
          if (btn) btn.disabled = true;
          let done = false;
          try { done = await install(reg, kind, it); } finally { if (btn) btn.disabled = false; }
          if (done) rebrowse();
        },
      },
      onOpen: open,
    });
    btn = row.querySelector(".sx-action");
    return row;
  }

  function tabsBlock(p) {
    const wrap = el("div", "sx-reg-tabs-wrap");
    const kinds = p.reg.kinds.filter((k) => M.kindOf(k));
    if (!kinds.length) {
      wrap.appendChild(el("p", "settings-hint", T("set.regs.noKinds")));
      return wrap;
    }
    if (!kinds.includes(p.tab)) p.tab = kinds[0];
    const tabs = el("div", "sx-tabs");
    const box = el("div", "sx-reg-browse");
    const paintTabs = () => {
      tabs.innerHTML = "";
      for (const k of kinds) {
        const b = el("button", "sx-tab", kindLabel(k));
        b.type = "button";
        if (k === p.tab) b.classList.add("is-active");
        b.addEventListener("click", () => {
          if (k === p.tab) return;
          p.tab = k; // local switch: the settings block keeps its edits
          paintTabs();
          tabBody(p, box);
        });
        tabs.appendChild(b);
      }
    };
    paintTabs();
    wrap.appendChild(tabs);
    wrap.appendChild(box);
    tabBody(p, box);
    return wrap;
  }

  const crumbs = (extra) => [{ label: T("settings.nav.registries"), onClick: () => go({ section: "registries" }) }].concat(extra);

  function notFound(host, label) {
    OS.ui.detailPage(host, {
      crumbs: crumbs([{ label }]),
      title: label,
      description: src.error ? T("set.regs.loadFailed", { error: src.error }) : T("set.regs.notFound"),
    });
    const d = host.querySelector(".sx-detail-desc");
    if (d) d.classList.add("is-error");
  }

  async function renderRegistryPage(host, id, tab, seq) {
    const p = { host, id, tab, reg: null };
    regPage = p;
    host.innerHTML = "";
    host.appendChild(el("div", "sx-meta", T("set.overview.loading")));
    await fetchRemotes();
    if (seq !== renderSeq || regPage !== p || !host.isConnected) return;
    p.reg = findReg(id);
    if (!p.reg) return notFound(host, id);
    const reg = p.reg;
    OS.ui.detailPage(host, {
      crumbs: crumbs([{ label: reg.name }]),
      title: reg.name,
      badges: badgesOf(reg),
      menu: [{
        label: T("set.regs.delete"), danger: true,
        onClick: async () => {
          if (!(await OS.ui.confirmLeave())) return;
          if (await deleteRegistry(reg)) go({ section: "registries" });
        },
      }],
      description: reg.url,
      blocks: [
        { title: T("set.regs.settings"), el: registryBlock(Object.assign({}, reg, { onSave: (v) => saveRegistry(p, v) })) },
        { title: T("set.regs.content"), el: tabsBlock(p) },
      ],
    });
    return undefined;
  }

  // ---- new:registry[:<kind>] ----
  async function saveNew(v, back) {
    const bad = checkValues(v);
    if (bad) return bad;
    const body = {
      url: String(v.url || "").trim(),
      provider: v.provider || "",
      kinds: asArr(v.kinds),
    };
    if (String(v.name || "").trim()) body.name = String(v.name).trim();
    if (String(v.token || "").trim()) body.token = String(v.token).trim();
    let r;
    try {
      r = await apiFetch("/api/registries", { method: "POST", body: JSON.stringify(body) });
    } catch (e) {
      OS.ui.toast(T("set.regs.saveFailed", { error: errMsg(e) }));
      return { ok: false };
    }
    if (!r.ok) return saveError(r);
    const j = await r.json().catch(() => ({}));
    const existed = !!(j && j.id && src.remotes.some((x) => x && x.id === j.id));
    OS.ui.toast(existed ? T("set.regs.alreadyExisted")
      : T("set.regs.added", { name: (j && j.name) || body.url }));
    // Leave after the block took the saved values, or the leave guard asks.
    setTimeout(() => {
      go(j && j.id ? { section: "registries", item: "registry:" + j.id + (back ? ":" + back : "") }
        : { section: "registries" });
    }, 0);
    return { ok: true };
  }

  function renderNewPage(host, kind) {
    const k = M.kindOf(kind) ? kind : "";
    const blk = registryBlock({ kinds: k ? [k] : [], onSave: (v) => saveNew(v, k) });
    OS.ui.detailPage(host, {
      crumbs: crumbs(k ? [{ label: kindLabel(k), onClick: () => go({ section: "registries", item: "kind:" + k }) }, { label: T("set.regs.add") }]
        : [{ label: T("set.regs.add") }]),
      title: T("set.regs.addTitle"),
      description: T("set.regs.addHint"),
      blocks: [{ el: blk }],
    });
    return undefined;
  }

  // ---- item page ----
  function infoLine(label, value) {
    const row = el("div", "sx-reg-info");
    row.appendChild(el("span", "sx-reg-info-label", label));
    if (Array.isArray(value)) {
      const chips = el("span", "sx-chips sx-reg-info-value");
      for (const v of value) chips.appendChild(el("span", "sx-chip", String(v)));
      row.appendChild(chips);
    } else row.appendChild(el("span", "sx-reg-info-value", String(value)));
    return row;
  }

  // hintsBlock lists the kind's extra facts (browseItems' extra).
  function hintsBlock(kind, it) {
    const x = it.extra || {};
    const box = el("div", "sx-reg-about");
    if (it.description) box.appendChild(el("p", "sx-reg-desc", it.description));
    box.appendChild(infoLine(T("set.regs.hint.path"), it.dirPath));
    const add = (key, v) => {
      if (v == null || v === "" || (Array.isArray(v) && !v.length)) return;
      box.appendChild(infoLine(T("set.regs.hint." + key), typeof v === "object" && !Array.isArray(v) ? JSON.stringify(v) : v));
    };
    switch (kind) {
      case "skills": add("author", x.author); add("tags", x.tags); break;
      case "agents": add("model", x.model); add("tools", x.tools); add("skills", x.skills); add("mcpServers", x.mcpServers); break;
      case "squads": add("leader", x.leader); add("members", x.members); break;
      case "mcp": add("type", x.type); break;
      case "a2a": add("url", x.url); break;
      case "commands": add("argumentHint", x.argumentHint); break;
      case "permissions": add("rules", x.rules); break;
      default: break;
    }
    if (it.format) add("format", it.format);
    return box;
  }

  function contentBlock(kind, it, body) {
    const box = el("div", "sx-reg-content");
    let out = null;
    const raw = body && typeof body === "object" ? body.content : body;
    // A YAML front matter block shows as text above the rendered markdown.
    const fm = /^\s*---\r?\n([\s\S]*?)\r?\n---[^\n]*\n?/.exec(String(raw == null ? "" : raw));
    if (OS.skillsModel && typeof marked !== "undefined") {
      try {
        out = M.renderContent(kind, it, fm ? String(raw).slice(fm[0].length) : body, marked);
        if (fm && out && out.html == null) out = M.renderContent(kind, it, body, marked);
        else if (fm && out) box.appendChild(el("pre", "sx-reg-pre sx-reg-fm", fm[1]));
      } catch (_) { out = null; }
    }
    if (out && out.html != null) {
      const md = el("div", "sx-skill-preview markdown-body");
      md.innerHTML = out.html; // renderSafeMarkdown output only
      box.appendChild(md);
    } else {
      box.appendChild(el("pre", "sx-reg-pre", out && out.text != null ? out.text : String(raw == null ? "" : raw)));
    }
    return box;
  }

  function warningsBlock(res) {
    const box = el("div", "sx-reg-warnings");
    if (res.deps.length) box.appendChild(infoLine(T("set.regs.installedDeps"), res.deps));
    if (!res.warnings.length) box.appendChild(el("p", "settings-hint", T("set.regs.noWarnings")));
    else {
      const ul = el("ul", "sx-reg-warn-list");
      for (const w of res.warnings) ul.appendChild(el("li", null, w));
      box.appendChild(ul);
    }
    return box;
  }

  let itemPage = null;

  async function renderItemPage(host, regId, kind, dir, seq) {
    const p = { host };
    itemPage = p;
    host.innerHTML = "";
    host.appendChild(el("div", "sx-meta", T("set.overview.loading")));
    await fetchRemotes();
    if (seq !== renderSeq || itemPage !== p || !host.isConnected) return;
    const reg = findReg(regId);
    if (!reg || !M.kindOf(kind)) return notFound(host, dir || regId);
    const back = { label: reg.name, onClick: () => go({ section: "registries", item: "registry:" + reg.id + ":" + kind }) };
    // The item's facts come from the browse list; its content from the detail route.
    let it = null;
    let error = null;
    try {
      const r = await apiFetch(M.browseUrl(kind, reg.id));
      if (!r.ok) throw new Error((await readError(r)).message);
      const res = M.browseItems(kind, await r.json());
      for (const g of res.groups) for (const x of g.items) if (x.dirPath === dir) it = x;
      if (!it) error = T("set.regs.itemNotFound", { path: dir });
    } catch (e) { error = T("set.regs.browseFailed", { kind: kindLabel(kind), error: errMsg(e) }); }
    let body = null;
    let contentErr = null;
    if (it) {
      try {
        const r = await apiFetch(M.detailUrl(kind, reg.id, it));
        if (!r.ok) throw new Error((await readError(r)).message);
        body = await r.json();
      } catch (e) { contentErr = errMsg(e); }
    }
    if (seq !== renderSeq || itemPage !== p || !host.isConnected) return;
    if (!it) {
      OS.ui.detailPage(host, { crumbs: crumbs([back, { label: dir }]), title: dir, description: error });
      const d = host.querySelector(".sx-detail-desc");
      if (d) d.classList.add("is-error");
      return;
    }
    it.installed = isInstalled(reg.id, kind, it);
    const badges = [{ text: kindLabel(kind), tone: "neutral" }];
    if (it.installed) badges.push({ text: T("set.reg.installed"), tone: "info" });
    const actions = el("div", "sx-reg-actions");
    const btn = el("button", "sx-action", T(it.installed ? "set.regs.reinstall" : "set.regs.install"));
    btn.type = "button";
    btn.addEventListener("click", async () => {
      btn.disabled = true;
      try {
        if (await install(reg, kind, it)) renderItemPage(host, regId, kind, dir, ++renderSeq);
      } finally { btn.disabled = false; }
    });
    actions.appendChild(btn);
    const last = lastInstall.get(itemKey(reg.id, kind, dir));
    const blocks = [
      { title: T("set.regs.about"), el: hintsBlock(kind, it) },
      { title: T("set.regs.install"), el: actions },
    ];
    if (last) blocks.push({ title: T("set.regs.lastInstall"), el: warningsBlock(last) });
    blocks.push({
      title: T("set.regs.contentTitle"),
      el: contentErr ? el("p", "sx-reg-error", T("set.regs.contentFailed", { error: contentErr })) : contentBlock(kind, it, body),
    });
    OS.ui.detailPage(host, {
      crumbs: crumbs([back, { label: it.name }]),
      title: it.name,
      badges,
      description: T("set.regs.itemFrom", { registry: reg.name }),
      blocks,
    });
  }

  // ---- routing ----
  function parseItem(item) {
    const s = String(item || "");
    const i = s.indexOf(":");
    const kind = i < 0 ? s : s.slice(0, i);
    const rest = i < 0 ? "" : s.slice(i + 1);
    return { kind, rest };
  }

  function render(host, route) {
    if (!route || !route.item) { ++renderSeq; return renderList(host, ""); }
    const { kind, rest } = parseItem(route.item);
    current = null;
    const seq = ++renderSeq;
    if (kind === "kind") return M.kindOf(rest) ? renderList(host, rest) : go({ section: "registries" });
    if (kind === "new") return renderNewPage(host, rest.replace(/^registry:?/, ""));
    if (kind === "registry") {
      const j = rest.lastIndexOf(":");
      const tail = j < 0 ? "" : rest.slice(j + 1);
      if (j >= 0 && M.kindOf(tail)) return renderRegistryPage(host, rest.slice(0, j), tail, seq);
      return renderRegistryPage(host, rest, "", seq);
    }
    if (kind === "item") {
      const a = rest.indexOf(":");
      const b = a < 0 ? -1 : rest.indexOf(":", a + 1);
      if (b < 0) return go({ section: "registries" });
      return renderItemPage(host, rest.slice(0, a), rest.slice(a + 1, b), rest.slice(b + 1), seq);
    }
    return go({ section: "registries" });
  }

  function title() {
    const r = OS.shell && OS.shell.route ? OS.shell.route() : null;
    const it = r && r.item ? parseItem(r.item) : null;
    if (it && it.kind === "kind" && M.kindOf(it.rest)) {
      return T("set.regs.kindTitle", { kind: kindLabel(it.rest) });
    }
    return T("settings.nav.registries");
  }

  // The search lists the registries once loaded (the first query starts the
  // read-only load), plus one entry per kind.
  let searchLoad = null;
  let searchLoaded = false;
  function search() {
    if (!searchLoad && !searchLoaded) {
      searchLoad = fetchRemotes().then(() => { searchLoaded = true; }, () => {})
        .finally(() => {
          searchLoad = null;
          if (OS.shell && OS.shell.refreshSearch) OS.shell.refreshSearch();
        });
    }
    const kindEntries = M.KINDS.map((k) => ({
      label: T("set.regs.kindTitle", { kind: T(k.labelKey) }),
      path: [],
      route: { item: "kind:" + k.id },
    }));
    if (!searchLoaded) return kindEntries;
    return kindEntries.concat(M.registriesSearchEntries(src.remotes, { t: T }).map((e) => Object.assign({}, e, { path: [] })));
  }

  if (M && OS.shell && OS.ui) {
    OS.shell.registerSection("registries", { render, search, title: () => title() });
  }
})();
