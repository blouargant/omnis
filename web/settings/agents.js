// The Agents & squads page of the Settings dialog: agents, squads and Claude
// Code plugins in one list (Agents / Squads / Plugins tabs), the section
// actions (add, import, fleet settings, edit as JSON) and the JSON page. The
// agent, squad, plugin and fleet detail pages are drawn by renderDetail below.
// Writes go through the section store (OS.store.default): menus and dialogs
// with save(), the enable switch with change().
// Loaded after settings/shell.js and settings/agents-model.js, before settings.js.
(function () {
  "use strict";

  const OS = (window.OmnisSettings = window.OmnisSettings || {});
  const M = OS.agentsModel;
  const T = (key, vars) => (typeof tr === "function" ? tr(key, vars) : key);
  const store = () => OS.store.default;
  const handle = () => store().section("agent");
  const go = (route) => OS.shell && OS.shell.go(route);

  const svg = (inner) => `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${inner}</svg>`;
  const ICONS = {
    agent: svg(`<circle cx="12" cy="8" r="4"/><path d="M4 21a8 8 0 0 1 16 0"/>`),
    squad: svg(`<circle cx="9" cy="8" r="3"/><circle cx="17" cy="9" r="2.5"/><path d="M3 20a6 6 0 0 1 12 0"/><path d="M15 15a5 5 0 0 1 6 5"/>`),
    plugin: svg(`<path d="M9 2v5"/><path d="M15 2v5"/><path d="M6 7h12v4a6 6 0 0 1-12 0z"/><path d="M12 17v5"/>`),
  };

  function el(tag, cls, text) {
    const e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text != null) e.textContent = text;
    return e;
  }

  // ---- the tab, remembered for the browser session ----
  const TAB_KEY = "agent_settings_agents_tab";
  let tabMem = "agents";
  function getTab() {
    try { return sessionStorage.getItem(TAB_KEY) || tabMem; } catch (_) { return tabMem; }
  }
  function setTab(t) {
    tabMem = t;
    try { sessionStorage.setItem(TAB_KEY, t); } catch (_) { /* no storage */ }
  }

  // ---- sources ----
  async function getJSON(path) {
    try {
      const r = await apiFetch(path);
      if (!r.ok) return undefined;
      return await r.json();
    } catch (_) { return undefined; }
  }
  // A forced load that fails keeps a doc loaded earlier (it has an ETag).
  const forceLoad = () => handle().load({ force: true }).then(() => null, (e) => {
    if (handle().etag()) return null;
    return (e && e.message) || String(e);
  });

  // Last fetched read-only sources: plugins (undefined = failed) and the names
  // of the agents wired into the binary.
  const src = { plugins: undefined, builtin: [], error: null };

  async function fetchAll() {
    const [err, plugins, builtin] = await Promise.all([
      forceLoad(),
      getJSON("/api/plugins"),
      getJSON("/api/agent/builtin-defaults"),
    ]);
    src.error = err;
    src.plugins = plugins && Array.isArray(plugins.plugins) ? plugins.plugins : undefined;
    src.builtin = builtin && Array.isArray(builtin.names) ? builtin.names : [];
  }

  const docOf = () => (src.error ? null : handle().doc()) || {};
  const asArr = (v) => (Array.isArray(v) ? v : []);
  const agentOf = (name) => asArr(docOf().agents).find((a) => a && a.name === name);
  const squadOf = (name) => asArr(docOf().squads).find((s) => s && s.name === name);
  const routerName = () => String(docOf().router_squad || "omnis").toLowerCase();
  const isCustom = (it) => !it.builtin && !it.plugin && !src.builtin.includes(it.name);
  const editableSquad = (s) => !!s && !!s.leader && s.leader !== "none";

  function warnings() { return handle().warnings(); }
  function agentList() { return M.agentItems({ doc: docOf(), warnings: warnings() }); }
  function squadList() { return M.squadItems({ doc: docOf(), warnings: warnings() }); }
  const pluginList = () => (src.plugins ? M.pluginItems(src.plugins) : []);

  // ---- the page on screen ----
  let current = null; // {host, loading}
  let renderSeq = 0;
  const onList = () => current && current.host.isConnected;
  function repaint() {
    if (onList() && !current.loading) paint(current.host);
  }
  let subscribed = false;
  function subscribe() {
    if (subscribed) return;
    subscribed = true;
    handle().onChange(() => { repaint(); jsonChanged(); });
  }
  // A refused write fires no onChange (a declined confirm): repaint from the doc.
  const afterWrite = (res) => { if (!res || !res.ok) repaint(); return res; };

  // ---- rows ----
  function agentBadges(it) {
    const out = [];
    if (it.builtin) out.push({ text: T("set.agents.badge.builtin"), tone: "neutral" });
    if (it.plugin) out.push({ text: it.plugin, tone: "info" });
    const a = agentOf(it.name);
    if (a && a.leader) out.push({ text: T("set.agents.badge.leader"), tone: "neutral" });
    if (a && a.enabled === false) out.push({ text: T("set.agents.badge.disabled"), tone: "warn" });
    return out;
  }
  function squadBadges(it) {
    const out = [];
    const s = squadOf(it.name);
    if (s && s.hidden) out.push({ text: T("set.agents.badge.hidden"), tone: "neutral" });
    if (it.name.toLowerCase() === routerName()) out.push({ text: T("set.agents.badge.router"), tone: "info" });
    return out;
  }

  function copyName(name, taken) {
    let n = name + "-copy";
    let i = 2;
    while (taken.has(n)) n = name + "-copy-" + i++;
    return n;
  }

  async function duplicateAgent(it) {
    let name = "";
    const res = afterWrite(await handle().save((d) => {
      const list = asArr(d.agents);
      const a = list.find((x) => x && x.name === it.name);
      if (!a) throw new Error(T("set.agents.err.gone", { name: it.name }));
      name = copyName(it.name, new Set(list.map((x) => x && x.name)));
      const copy = JSON.parse(JSON.stringify(a));
      delete copy.builtin;
      delete copy.leader;
      copy.name = name;
      list.push(copy);
    }));
    if (res && res.ok && name) go({ section: "agents", item: "agent:" + name });
  }

  const setEnabled = (it, on) => handle().change((d) => {
    const i = asArr(d.agents).findIndex((x) => x && x.name === it.name);
    if (i < 0) throw new Error(T("set.agents.err.gone", { name: it.name }));
    d.agents[i] = M.applyAgentEdit(d.agents[i], { enabled: on });
  }).then(afterWrite);

  async function deleteAgent(it) {
    const refs = M.referencers(docOf(), it.name);
    const confirm = {
      title: T("set.agents.deleteAgentTitle"),
      message: refs.length
        ? T("set.agents.deleteAgentRefs", { name: it.name, refs: refs.join(", ") })
        : T("set.agents.deleteAgentMsg", { name: it.name }),
      confirmText: T("set.agents.delete"),
      danger: true,
    };
    afterWrite(await handle().save((d) => {
      d.agents = asArr(d.agents).filter((a) => a && a.name !== it.name);
      d.squads = asArr(d.squads)
        .filter((s) => s && s.leader !== it.name)
        .map((s) => (asArr(s.members).includes(it.name)
          ? Object.assign({}, s, { members: s.members.filter((m) => m !== it.name) }) : s));
      for (const a of d.agents) {
        if (asArr(a.subagents).includes(it.name)) a.subagents = a.subagents.filter((n) => n !== it.name);
      }
    }, { confirm }));
  }

  async function toggleSquadHidden(it) {
    afterWrite(await handle().save((d) => {
      const s = asArr(d.squads).find((x) => x && x.name === it.name);
      if (!s) throw new Error(T("set.agents.err.gone", { name: it.name }));
      if (s.hidden) delete s.hidden;
      else s.hidden = true;
    }));
  }

  async function deleteSquad(it) {
    const confirm = {
      title: T("set.agents.deleteSquadTitle"),
      message: T("set.agents.deleteSquadMsg", { name: it.name }),
      confirmText: T("set.agents.delete"),
      danger: true,
    };
    afterWrite(await handle().save((d) => {
      d.squads = asArr(d.squads).filter((s) => s && s.name !== it.name);
    }, { confirm }));
  }

  // A plugin switch is not a store write (no Undo): PUT, then reload the doc.
  async function togglePlugin(p) {
    const on = !p.enabled;
    if (OS.ui.pageDirty && OS.ui.pageDirty()) {
      let ok = false;
      try {
        ok = await uiConfirm({ message: T("set.agents.pluginDiscard"), cancelText: T("common.cancel") });
      } catch (_) { ok = false; }
      if (!ok) return;
    }
    let j;
    try {
      const r = await apiFetch("/api/plugins/" + encodeURIComponent(p.name), {
        method: "PUT", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ enabled: on }),
      });
      if (!r.ok) {
        let b = null;
        try { b = await r.json(); } catch (_) { /* no body */ }
        throw new Error((b && b.error) || "HTTP " + r.status);
      }
      j = await r.json().catch(() => ({}));
    } catch (e) {
      OS.ui.toast(T("set.agents.pluginFailed", { error: (e && e.message) || String(e) }));
      return;
    }
    if (Array.isArray(j.plugins)) src.plugins = j.plugins;
    OS.ui.toast(T(on ? "set.agents.pluginOn" : "set.agents.pluginOff", { name: p.name }));
    if (j.reload_error) OS.ui.toast(T("set.agents.pluginReloadError", { error: j.reload_error }));
    const err = await forceLoad();
    if (err) src.error = err;
    else src.error = null;
    repaint();
  }

  function renderRow(it) {
    if (it.kind === "plugin") {
      const p = (src.plugins || []).find((x) => x.name === it.name) || { name: it.name, enabled: it.state === "active" };
      const open = () => go({ section: "agents", item: it.id });
      return OS.ui.rowEl({
        icon: ICONS.plugin,
        name: it.name,
        badges: [],
        meta: [p.description, trN("set.agents.pluginAgents", asArr(p.agents).length)].filter(Boolean).join(" · "),
        action: { label: T(p.enabled ? "set.agents.disable" : "set.agents.enable"), onClick: () => togglePlugin(p) },
        menu: [{ label: T("set.agents.open"), onClick: open }],
        onOpen: open,
      });
    }
    const open = () => go({ section: "agents", item: it.id });
    const menu = [{ label: T("set.agents.open"), onClick: open }];
    if (it.kind === "agent") {
      const a = agentOf(it.name);
      const custom = isCustom(it);
      if (custom) menu.push({ label: T("set.agents.duplicate"), onClick: () => duplicateAgent(it) });
      const on = !(a && a.enabled === false);
      menu.push({ label: T(on ? "set.agents.disable" : "set.agents.enable"), onClick: () => setEnabled(it, !on) });
      if (custom) menu.push({ label: T("set.agents.delete"), danger: true, onClick: () => deleteAgent(it) });
    } else {
      const s = squadOf(it.name);
      menu.push({ label: T(s && s.hidden ? "set.agents.show" : "set.agents.hide"), onClick: () => toggleSquadHidden(it) });
      // Ruling R1: only a squad with a leader can be edited, so deleted.
      if (editableSquad(s) && it.name.toLowerCase() !== routerName()) {
        menu.push({ label: T("set.agents.delete"), danger: true, onClick: () => deleteSquad(it) });
      }
    }
    return OS.ui.rowEl({
      icon: ICONS[it.kind],
      name: it.name,
      badges: it.kind === "agent" ? agentBadges(it) : squadBadges(it),
      meta: it.meta,
      menu,
      onOpen: open,
    });
  }

  // ---- dialogs ----
  // formDialog builds a small form in the app's modal shell. fields:
  // [{key, label, kind: "text"|"select"|"textarea"|"toggle", options, value, hint,
  //   placeholder, file, showIf(values)}]. validate(values) returns an error
  // text or "". Resolves the values, or null when cancelled.
  function formDialog(o) {
    return new Promise((resolve) => {
      const overlay = uiModalShell(o.title);
      const body = overlay.querySelector(".user-cmd-modal-body");
      const ok = overlay.querySelector(".ui-modal-ok");
      ok.textContent = o.okLabel;
      overlay.querySelector(".ui-modal-cancel").textContent = T("common.cancel");
      const ctl = {};
      const wraps = {};
      for (const f of o.fields) {
        const w = el("label", "user-cmd-field");
        w.appendChild(el("span", "user-cmd-field-label", f.label));
        let input;
        if (f.kind === "select") {
          input = el("select");
          for (const opt of f.options) {
            const e = el("option", null, opt.label);
            e.value = opt.value;
            input.appendChild(e);
          }
        } else if (f.kind === "textarea") {
          input = el("textarea", "sx-dialog-textarea");
          input.rows = 10;
          input.spellcheck = false;
        } else if (f.kind === "toggle") {
          input = el("input");
          input.type = "checkbox";
          input.checked = f.value !== false;
        } else {
          input = el("input");
          input.type = "text";
          input.autocomplete = "off";
          input.spellcheck = false;
        }
        if (f.placeholder) input.placeholder = f.placeholder;
        if (f.value != null && f.kind !== "toggle") input.value = f.value;
        w.appendChild(input);
        if (f.file) {
          const pick = el("input");
          pick.type = "file";
          pick.accept = ".md,.json,text/plain,application/json";
          pick.addEventListener("change", () => {
            const file = pick.files && pick.files[0];
            if (!file) return;
            const rd = new FileReader();
            rd.onload = (e) => { input.value = String(e.target.result || ""); input.dispatchEvent(new Event("input")); };
            rd.readAsText(file);
          });
          w.appendChild(pick);
        }
        if (f.hint) w.appendChild(el("span", "sx-dialog-hint", f.hint));
        body.appendChild(w);
        ctl[f.key] = input;
        wraps[f.key] = w;
      }
      const err = el("div", "sx-dialog-error");
      err.setAttribute("role", "alert");
      err.hidden = true;
      body.appendChild(err);

      const values = () => {
        const v = {};
        for (const k of Object.keys(ctl)) v[k] = ctl[k].type === "checkbox" ? ctl[k].checked : ctl[k].value;
        return v;
      };
      const sync = () => {
        const v = values();
        for (const f of o.fields) if (f.showIf) wraps[f.key].hidden = !f.showIf(v);
      };
      for (const k of Object.keys(ctl)) {
        ctl[k].addEventListener("input", () => { err.hidden = true; sync(); });
        ctl[k].addEventListener("change", sync);
      }
      sync();

      let done = false;
      const close = (val) => {
        if (done) return;
        done = true;
        overlay.remove();
        document.removeEventListener("keydown", onKey, true);
        resolve(val);
      };
      const submit = () => {
        const v = values();
        const msg = o.validate ? o.validate(v) : "";
        if (msg) {
          err.textContent = msg;
          err.hidden = false;
          return;
        }
        close(v);
      };
      ok.addEventListener("click", submit);
      overlay.querySelector(".ui-modal-cancel").addEventListener("click", () => close(null));
      overlay.querySelector(".ui-modal-close").addEventListener("click", () => close(null));
      overlay.addEventListener("mousedown", (e) => { if (e.target === overlay) close(null); });
      const onKey = (e) => {
        if (e.key === "Escape") { e.preventDefault(); e.stopPropagation(); close(null); }
        else if (e.key === "Enter" && e.target && e.target.tagName === "INPUT" && e.target.type === "text") { e.preventDefault(); submit(); }
      };
      document.addEventListener("keydown", onKey, true);
      setTimeout(() => { const first = ctl[o.fields[0].key]; if (first) first.focus(); }, 0);
    });
  }

  const NAME_RE = /^[a-z0-9][a-z0-9_-]{0,63}$/i;
  function nameError(name, list) {
    if (!name) return T("set.agents.err.name");
    if (!NAME_RE.test(name)) return T("set.agents.err.badName");
    if (asArr(list).some((e) => e && String(e.name).toLowerCase() === name.toLowerCase())) return T("set.agents.err.nameTaken", { name });
    return "";
  }

  async function ensureLoaded() {
    try { await handle().load(); return true; } catch (e) {
      OS.ui.toast(T("set.store.error", { error: (e && e.message) || String(e) }));
      return false;
    }
  }

  async function addAgent() {
    if (!(await ensureLoaded())) return;
    let name = "";
    try {
      name = await uiPrompt({
        title: T("set.agents.addAgentTitle"),
        label: T("set.agents.field.name"),
        placeholder: "my-agent",
        confirmText: T("set.agents.add"),
      });
    } catch (_) { name = null; }
    if (name == null) return;
    name = String(name).trim();
    const bad = nameError(name, asArr(handle().doc().agents));
    if (bad) { OS.ui.toast(bad); return; }
    const res = afterWrite(await handle().save((d) => {
      d.agents = asArr(d.agents);
      if (d.agents.some((a) => a && a.name === name)) throw new Error(T("set.agents.err.nameTaken", { name }));
      d.agents.push(M.newAgent(name));
    }));
    if (res && res.ok) go({ section: "agents", item: "agent:" + name });
  }

  async function addSquad() {
    if (!(await ensureLoaded())) return;
    const d0 = handle().doc();
    const enabled = asArr(d0.agents).filter((a) => a && a.enabled !== false);
    const leaders = enabled.filter((a) => a.leader);
    const v = await formDialog({
      title: T("set.agents.addSquadTitle"),
      okLabel: T("set.agents.add"),
      fields: [
        { key: "name", label: T("set.agents.field.name"), placeholder: "my-squad" },
        { key: "leader", label: T("set.agents.field.leader"), kind: "select", value: leaders[0] ? leaders[0].name : "none", options: leaders
          .map((a) => ({ value: a.name, label: a.name }))
          .concat([{ value: "none", label: T("set.agents.leaderNone") }]) },
        { key: "member", label: T("set.agents.field.member"), kind: "select", value: enabled[0] ? enabled[0].name : "",
          options: enabled.map((a) => ({ value: a.name, label: a.name })), showIf: (x) => x.leader === "none" },
      ],
      validate: (x) => {
        const e = nameError(x.name.trim(), asArr(handle().doc().squads));
        if (e) return e;
        if (x.leader === "none" && !x.member) return T("set.agents.err.member");
        return "";
      },
    });
    if (!v) return;
    const name = v.name.trim();
    const squad = M.newSquad(name, v.leader);
    if (v.leader === "none") squad.members = [v.member];
    const res = afterWrite(await handle().save((d) => {
      d.squads = asArr(d.squads);
      if (d.squads.some((s) => s && s.name === name)) throw new Error(T("set.agents.err.nameTaken", { name }));
      d.squads.push(squad);
    }));
    if (res && res.ok) go({ section: "agents", item: "squad:" + name });
  }

  async function importAgent() {
    if (!(await ensureLoaded())) return;
    const v = await formDialog({
      title: T("set.agents.importTitle"),
      okLabel: T("set.agents.importBtn"),
      fields: [
        { key: "content", label: T("set.agents.importTitle"), kind: "textarea", file: true,
          placeholder: "---\nname: my-agent\ndescription: What this agent does\ntools: Read, Grep, Bash\nmodel: sonnet\n---\n\n…",
          hint: T("set.agents.importHint") },
        { key: "enable", label: T("set.agents.importEnable"), kind: "toggle", value: true },
      ],
      validate: (x) => (x.content.trim() ? "" : T("set.agents.err.name")),
    });
    if (!v) return;
    let res;
    try {
      const r = await apiFetch("/api/agents/import", {
        method: "POST", headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ content: v.content.trim(), enable: v.enable }),
      });
      let b = null;
      try { b = await r.json(); } catch (_) { /* no body */ }
      if (!r.ok) throw new Error((b && b.error) || "HTTP " + r.status);
      res = b || {};
    } catch (e) {
      OS.ui.toast(T("set.agents.importFailed", { error: (e && e.message) || String(e) }));
      return;
    }
    const got = asArr(res.agents);
    const enabledNames = got.filter((a) => a.enabled).map((a) => a.name);
    if (enabledNames.length) {
      try { await apiFetch("/api/config/reload", { method: "POST" }); } catch (_) { /* shown by the next load */ }
    }
    await forceLoad();
    OS.ui.toast(T("set.agents.imported", { names: got.map((a) => a.name).join(", ") }));
    if (enabledNames.length) go({ section: "agents", item: "agent:" + enabledNames[enabledNames.length - 1] });
    else repaint();
  }

  function sectionMenu() {
    return [
      { label: T("set.agents.addAgent"), onClick: addAgent },
      { label: T("set.agents.importAgent"), onClick: importAgent },
      { label: T("set.agents.addSquad"), onClick: addSquad },
      { label: T("set.agents.fleet"), onClick: () => go({ section: "agents", item: "fleet" }) },
      { label: T("set.agents.editJson"), onClick: () => go({ section: "agents", item: "json:agent" }) },
    ];
  }

  // ---- list page ----
  let filterText = "";
  function paint(host) {
    let tab = getTab();
    const plugins = pluginList();
    const hasPlugins = plugins.length > 0;
    if (tab === "plugins" && !hasPlugins) tab = "agents";
    const shown = tab === "squads" ? squadList() : tab === "plugins" ? plugins : agentList();
    const tabs = [
      { id: "agents", label: T("set.agents.tab.agents") },
      { id: "squads", label: T("set.agents.tab.squads") },
    ];
    if (hasPlugins) tabs.push({ id: "plugins", label: T("set.agents.tab.plugins") });
    OS.ui.renderListPage(host, {
      filterPlaceholder: T("set.agents.filter"),
      tabs,
      activeTab: tab,
      onTab: (id) => { setTab(id); paint(host); },
      groups: OS.ui.groupItems(shown, (it) => it.state),
      renderRow,
      sectionMenu: sectionMenu(),
      footerLink: {
        label: T("set.agents.browse"),
        onClick: () => window.Settings && window.Settings.openSection("registries"),
      },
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
    // Hints go above the groups: a failed load, then the warnings naming no item.
    const groups = page.querySelector(".sx-groups");
    const addNote = (text) => page.insertBefore(el("p", "settings-hint sx-conn-note", text), groups);
    if (src.error) addNote(T("set.agents.loadFailed", { error: src.error }));
    else {
      const named = new Set(agentList().concat(squadList()).map((it) => it.reason).filter(Boolean));
      for (const w of warnings()) if (typeof w === "string" && !named.has(w)) addNote(w);
    }
  }

  async function renderList(host) {
    const seq = ++renderSeq;
    const cur = { host, loading: true };
    current = cur;
    jsonPage = null;
    filterText = ""; // a new visit starts unfiltered
    subscribe();
    host.innerHTML = "";
    host.appendChild(el("div", "sx-meta", T("set.overview.loading")));
    await fetchAll();
    cur.loading = false;
    if (seq !== renderSeq || !host.isConnected) return;
    paint(host);
  }

  // ---- detail pages ----
  const crumbs = (extra) => [{ label: T("settings.nav.agents"), onClick: () => go({ section: "agents" }) }].concat(extra);

  // A placeholder: the agent, squad, plugin and fleet pages replace it.
  function renderDetail(host, route) {
    const name = String(route.item || "");
    OS.ui.detailPage(host, {
      crumbs: crumbs([{ label: name }]),
      title: name,
      description: T("set.agents.comingSoon"),
      blocks: [],
    });
  }

  // ---- the JSON page ----
  let jsonPage = null; // {host, blk, state, notice}
  const isDirtyBlock = (b) => {
    const a = b.querySelector(":scope > .sx-edit-actions");
    return !!a && !a.hidden;
  };
  const pretty = () => JSON.stringify(handle().doc() == null ? {} : handle().doc(), null, 2);
  const invalid = (message) => ({ ok: false, reason: "invalid", message });

  // After a write or a reload: refresh the text when it is untouched, else
  // flag the unsaved text as taken from an older version.
  function jsonChanged() {
    const p = jsonPage;
    if (!p || !p.host.isConnected) return;
    setTimeout(() => {
      if (jsonPage !== p || !p.host.isConnected) return;
      if (isDirtyBlock(p.blk)) {
        p.state.stale = pretty() !== p.state.base;
        p.notice.hidden = !p.state.stale;
      } else paintJson(p.host);
    }, 0);
  }

  function paintJson(host) {
    const text = pretty();
    const state = { base: text, stale: false };
    const blk = OS.ui.editBlock({
      fields: [{ key: "json", label: T("set.conn.field.json"), kind: "textarea", value: text, rows: 20, inputClass: "sx-json-input" }],
      onSave: async (v) => {
        let parsed;
        try { parsed = JSON.parse(v.json); } catch (e) {
          return invalid(T("set.conn.err.json", { error: (e && e.message) || String(e) }));
        }
        if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return invalid(T("set.conn.err.jsonObject"));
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
        const res = await handle().save((doc) => {
          for (const k of Object.keys(doc)) delete doc[k];
          Object.assign(doc, parsed);
        });
        if (res && res.ok) {
          state.base = JSON.stringify(parsed, null, 2);
          state.stale = false;
          notice.hidden = true;
        }
        return res;
      },
    });
    const ta = blk.querySelector("textarea");
    if (ta) ta.spellcheck = false;
    const notice = el("div", "sx-conn-stale");
    notice.setAttribute("role", "status");
    notice.hidden = true;
    notice.appendChild(el("span", null, T("set.conn.jsonStale")));
    const reloadBtn = el("button", "btn-small", T("set.conn.jsonReloadText"));
    reloadBtn.type = "button";
    reloadBtn.addEventListener("click", () => {
      if (typeof blk.sxReset === "function") blk.sxReset();
      paintJson(host);
    });
    notice.appendChild(reloadBtn);
    blk.insertBefore(notice, blk.firstChild);
    OS.ui.detailPage(host, {
      crumbs: crumbs([{ label: T("set.agents.jsonTitle") }]),
      title: T("set.agents.jsonTitle"),
      description: T("set.agents.jsonHint"),
      blocks: [{ el: blk }],
    });
    jsonPage = { host, blk, state, notice };
  }

  async function renderJson(host) {
    current = null;
    const seq = ++renderSeq;
    jsonPage = null;
    subscribe();
    host.innerHTML = "";
    host.appendChild(el("div", "sx-meta", T("set.overview.loading")));
    await fetchAll();
    if (seq !== renderSeq || !host.isConnected) return;
    if (src.error) {
      OS.ui.detailPage(host, { crumbs: crumbs([{ label: T("set.agents.jsonTitle") }]), title: T("set.agents.jsonTitle"), description: T("set.agents.loadFailed", { error: src.error }) });
      return;
    }
    paintJson(host);
  }

  async function renderItem(host, route) {
    if (route.item === "json:agent") return renderJson(host);
    current = null;
    jsonPage = null;
    ++renderSeq;
    return renderDetail(host, route);
  }

  function render(host, route) {
    if (route && route.item) return renderItem(host, route);
    return renderList(host);
  }

  // The search lists the fleet once the doc is loaded: the first query starts
  // the load (read only), later ones see the entries.
  let searchLoad = null;
  let searchLoaded = false;
  function search() {
    if (!searchLoad && !searchLoaded) {
      searchLoad = handle().load().then(() => { searchLoaded = true; }, () => {}).finally(() => { searchLoad = null; });
    }
    if (!searchLoaded && !handle().etag()) return [];
    const doc = handle().doc() || {};
    const items = M.agentItems({ doc, warnings: [] })
      .concat(M.squadItems({ doc, warnings: [] }))
      .concat(pluginList());
    return M.agentsSearchEntries(items).map((e) => Object.assign({}, e, { path: [e.path[1]] }));
  }

  if (M && OS.shell && OS.ui && OS.store) {
    OS.shell.registerSection("agents", { render, search, title: () => T("settings.nav.agents") });
  }
})();
