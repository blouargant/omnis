// The Agents & squads page of the Settings dialog: agents, squads and Claude
// Code plugins in one list (Agents / Squads / Plugins tabs), the section
// actions (add, import, fleet settings, edit as JSON), the agent page
// (agent:<name>) and the JSON pages (json:agent, json:agent:<name>). The squad,
// plugin and fleet pages live in settings/agents-pages.js (handed the shared
// helpers by pagesKit below).
// Writes go through the section store (OS.store.default): menus and dialogs
// with save(), the enable switch with change().
// Loaded after settings/shell.js, agents-model.js and agents-pages.js.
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
  // Defaults: the shipped description and instruction of those agents.
  const src = { plugins: undefined, builtin: [], defaults: {}, error: null };

  async function fetchAll() {
    const [err, plugins, builtin] = await Promise.all([
      forceLoad(),
      getJSON("/api/plugins"),
      getJSON("/api/agent/builtin-defaults"),
    ]);
    src.error = err;
    src.plugins = plugins && Array.isArray(plugins.plugins) ? plugins.plugins : undefined;
    src.builtin = builtin && Array.isArray(builtin.names) ? builtin.names : [];
    src.defaults = builtin && builtin.agents && typeof builtin.agents === "object" ? builtin.agents : {};
  }

  const docOf = () => (src.error ? null : handle().doc()) || {};
  const asArr = (v) => (Array.isArray(v) ? v : []);
  const agentOf = (name) => asArr(docOf().agents).find((a) => a && a.name === name);
  const squadOf = (name) => asArr(docOf().squads).find((s) => s && s.name === name);
  const routerName = () => String(docOf().router_squad || "omnis").toLowerCase();
  const isCustom = (it) => !it.builtin && !it.plugin && !src.builtin.includes(it.name);
  // ownAgent: an agent the user created (no layer below the user's ships it).
  // Only those can be deleted or renamed: a shipped agent comes back from the
  // system layer, and other config (sub-agent edges, the Kubernetes guard's
  // hook) names it.
  const ownAgent = (it) => {
    const a = agentOf(it.name);
    return isCustom(it) && !!a && a.shipped !== true && a.source !== "system";
  };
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
    handle().onChange(() => { repaint(); jsonChanged(); detailChanged(); });
  }
  // A refused write fires no onChange (a declined confirm): repaint from the doc.
  const afterWrite = (res) => { if (!res || !res.ok) { repaint(); detailChanged(); } return res; };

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

  // Disabling an agent that others list as a sub-agent would break the
  // configuration (a sub-agent must be enabled): ask, then drop those edges in
  // the same write. Cancelling leaves everything as it was (the toggle repaints).
  function setEnabled(it, on) {
    const refs = on ? [] : M.subagentReferrers(docOf(), it.name);
    const opts = refs.length ? {
      confirm: {
        title: T("set.agents.disableTitle"),
        message: T("set.agents.disableRefs", { name: it.name, refs: refs.join(", ") }),
        confirmText: T("set.agents.disable"),
        danger: true,
      },
    } : undefined;
    return handle().change((d) => {
      const i = asArr(d.agents).findIndex((x) => x && x.name === it.name);
      if (i < 0) throw new Error(T("set.agents.err.gone", { name: it.name }));
      d.agents[i] = M.applyAgentEdit(d.agents[i], { enabled: on });
      if (refs.length) {
        const next = M.dropSubagentEdges(d, it.name);
        d.agents = next.agents;
      }
    }, opts).then(afterWrite);
  }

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
      const next = M.removeAgent(d, it.name);
      for (const k of Object.keys(d)) delete d[k];
      Object.assign(d, next);
    }, { confirm }));
  }

  async function toggleSquadHidden(it) {
    afterWrite(await handle().save((d) => {
      const i = asArr(d.squads).findIndex((x) => x && x.name === it.name);
      if (i < 0) throw new Error(T("set.agents.err.gone", { name: it.name }));
      // Showing a squad a lower layer hides sends hidden:false (else it comes back).
      d.squads[i] = M.applySquadEdit(d.squads[i], { hidden: d.squads[i].hidden ? undefined : true });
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
      if (ownAgent(it)) menu.push({ label: T("set.agents.delete"), danger: true, onClick: () => deleteAgent(it) });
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

  // what: "agent" (a path segment: letters, digits, - and _) or "squad" (inner
  // spaces allowed). Uniqueness ignores case; pass list without the item
  // being renamed so a case change of its own name stays allowed.
  function nameError(name, list, what) {
    if (!name) return T("set.agents.err.name");
    if (!M.validName(what || "agent", name)) return T(what === "squad" ? "set.agents.err.badSquadName" : "set.agents.err.badName");
    if (asArr(list).some((e) => e && M.sameName(e.name, name))) return T("set.agents.err.nameTaken", { name });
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
      if (d.agents.some((a) => a && M.sameName(a.name, name))) throw new Error(T("set.agents.err.nameTaken", { name }));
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
        const e = nameError(x.name.trim(), asArr(handle().doc().squads), "squad");
        if (e) return e;
        if (x.leader === "none" && !x.member) return T("set.agents.err.member");
        return "";
      },
    });
    if (!v) return;
    const name = v.name.trim().toLowerCase(); // the server lower-cases squad names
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
      try { const r = await apiFetch("/api/config/reload", { method: "POST" }); if (r && r.ok !== false && OS.announceReload) OS.announceReload(); } catch (_) { /* shown by the next load */ }
    }
    await forceLoad();
    OS.ui.toast(T("set.agents.imported", { names: got.map((a) => a.name).join(", ") }));
    if (enabledNames.length) go({ section: "agents", item: "agent:" + enabledNames[enabledNames.length - 1] });
    else repaint();
  }

  function sectionMenu() {
    return [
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
      primaryActions: tab === "squads" ? [{ label: T("set.agents.addSquad"), onClick: addSquad }]
        : tab === "plugins" ? []
        : [
          { label: T("set.agents.addAgent"), onClick: addAgent },
          { label: T("set.agents.importAgent"), onClick: importAgent },
        ],
      emptyState: tab === "plugins" ? undefined
        : { text: tab === "squads" ? T("set.agents.emptySquads") : T("set.agents.emptyAgents") },
      footerLink: {
        label: T("set.agents.browse"),
        onClick: () => OS.shell.go({ section: "registries", item: "kind:agents" }),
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
    detail = null;
    leavePages();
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

  // What agents-pages.js needs from this file (built once, on first use).
  let pagesReady = false;
  function pagesKit() {
    if (!pagesReady && OS.agentsPages) {
      pagesReady = true;
      OS.agentsPages.init({
        OS, M, el, go, crumbs, chipsField, withSelected, changedValues, invalid, gone, keyed, lockBlock,
        paintKeeping, subscribe, nameError, afterWrite, togglePlugin, deleteSquad, squadBadges, fetchAll,
        handle, docOf, asArr, agentOf, squadOf, routerName, editableSquad, src, str,
        icons: ICONS,
        enter: () => { current = null; jsonPage = null; detail = null; return ++renderSeq; },
        seq: () => renderSeq,
      });
    }
    return OS.agentsPages;
  }
  function leavePages() { if (OS.agentsPages) OS.agentsPages.leave(); }

  // ---- the agent page: shared bits ----
  const str = (v) => (v == null ? "" : String(v));
  const invalid = (message) => ({ ok: false, reason: "invalid", message });
  const gone = (name) => new Error(T("set.agents.err.gone", { name }));
  const enc = encodeURIComponent;

  // Tool groups offered as chips (carried over from the old editor). The web
  // search providers each register a "WebSearch" tool, so at most one may be on.
  const TOOL_GROUPS = ["Bash", "Read", "Write", "Edit", "Grep", "Glob", "revert", "mime", "mcp", "Skill", "calc", "ddg", "serper", "serpapi", "web", "registries", "code_search", "docs", "secrets"];
  const TOOL_MUTEX = {
    ddg: ["serper", "serpapi"],
    serper: ["ddg", "serpapi"],
    serpapi: ["ddg", "serper"],
  };
  const toolTip = (t) => {
    const disp = T("tool.display." + t);
    const desc = T("tool.desc." + t);
    const has = (s, k) => s && s !== k;
    return [has(disp, "tool.display." + t) ? disp : "", has(desc, "tool.desc." + t) ? desc : ""].filter(Boolean).join(" — ");
  };

  // Read-only sources of the agent page, fetched once per visit.
  const extra = { models: [], embedRef: "", skills: null, skillsError: "", mcp: [], a2a: [], lessons: [] };

  async function fetchAgentExtras(name) {
    const docKeys = (sec, key) => store().section(sec).load().then(
      (d) => (d && d[key] && typeof d[key] === "object" ? Object.keys(d[key]) : []),
      () => [],
    );
    const skills = (async () => {
      try {
        const r = await apiFetch("/api/skills/registry");
        let b = null;
        try { b = await r.json(); } catch (_) { /* no body */ }
        if (!r.ok) return { error: (b && b.error) || "HTTP " + r.status };
        return { list: b && Array.isArray(b.skills) ? b.skills : [] };
      } catch (e) { return { error: (e && e.message) || String(e) }; }
    })();
    const [models, sk, mcp, a2a, lessons] = await Promise.all([
      getJSON("/api/config/parsed/models"),
      skills,
      docKeys("mcp", "servers"),
      docKeys("a2a", "agents"),
      getJSON("/api/agents/" + enc(name) + "/lessons"),
    ]);
    const md = models && models.data && typeof models.data === "object" ? models.data : {};
    const cat = md.models && typeof md.models === "object" ? md.models : {};
    extra.models = Object.keys(cat).filter((k) => !(cat[k] && cat[k].embedding === true)).sort();
    extra.embedRef = str(md.embed_model_ref).trim();
    extra.skills = sk.list || null;
    extra.skillsError = sk.error || "";
    extra.mcp = mcp.sort();
    extra.a2a = a2a.sort();
    extra.lessons = lessons && Array.isArray(lessons.lessons) ? lessons.lessons : [];
  }

  // chipsField: a row of toggle chips written at once (onChange(next) on each
  // click). options [{value, label, tip, disabled}]; selected keeps its order,
  // a chip turned on is appended; exclusive(value) names the chips it turns off.
  function chipsField(o) {
    const w = el("div", "sx-field");
    if (o.label) w.appendChild(el("div", "sx-field-label", o.label));
    if (o.hint) w.appendChild(el("div", "sx-field-hint", o.hint));
    const box = el("div", "sx-chips");
    let sel = asArr(o.selected).slice();
    const btns = new Map();
    const sync = () => {
      for (const [v, b] of btns) {
        const on = sel.includes(v);
        b.classList.toggle("is-on", on);
        b.setAttribute("aria-pressed", on ? "true" : "false");
      }
    };
    for (const opt of o.options) {
      const b = el("button", "sx-chip", opt.label);
      b.type = "button";
      if (opt.tip) b.setAttribute("data-tip", opt.tip);
      if (o.disabled || opt.disabled) b.disabled = true;
      b.addEventListener("click", () => {
        if (sel.includes(opt.value)) sel = sel.filter((x) => x !== opt.value);
        else {
          const drop = o.exclusive ? o.exclusive(opt.value) : [];
          sel = sel.filter((x) => !drop.includes(x)).concat([opt.value]);
        }
        sync();
        o.onChange(sel.slice());
      });
      btns.set(opt.value, b);
      box.appendChild(b);
    }
    if (!o.options.length && o.empty) box.appendChild(el("span", "sx-meta", o.empty));
    sync();
    w.appendChild(box);
    return w;
  }

  // Options: the known values, then the selected ones the list does not know.
  const withSelected = (known, selected) => known.concat(asArr(selected).filter((v) => !known.includes(v)));

  // changeAgent writes one agent's values through the burst (change).
  const changeAgent = (name, values) => handle().change((d) => {
    const i = asArr(d.agents).findIndex((x) => x && x.name === name);
    if (i < 0) throw gone(name);
    d.agents[i] = M.applyAgentEdit(d.agents[i], values);
  }).then(afterWrite);

  // changedValues keeps the fields whose value differs from the one shown, so
  // a block never writes a key the user did not touch.
  function changedValues(init, v) {
    const out = {};
    for (const k of Object.keys(v)) if (OS.store.diffDoc(init[k], v[k])) out[k] = v[k];
    return out;
  }

  // The instruction's front matter sets the description (it wins at runtime).
  const FRONT_DESC_RE = /^---\r?\n(?:(?!---\r?\n)[\s\S])*?^description\s*:/m;
  const frontmatterDescription = (text) => /^---\r?\n/.test(str(text)) && FRONT_DESC_RE.test(str(text));

  // ---- the agent page on screen ----
  let detail = null; // {host, route, name, loading}
  let renaming = null; // the old name of a rename in progress
  let skillPickFor = null; // the agent whose Skills block shows the chips with none picked
  const onDetail = () => detail && detail.host.isConnected;

  // detailChanged runs after a write (or a refused one): once the edit block
  // that saved has taken its new values (a turn later), the page is repainted,
  // or left for the list when its agent is gone.
  function detailChanged() {
    if (OS.agentsPages) OS.agentsPages.changed();
    if (!onDetail() || detail.loading) return;
    const d = detail;
    setTimeout(() => {
      if (detail !== d || !onDetail() || d.loading) return;
      if (renaming && renaming === d.name) return;
      if (!agentOf(d.name)) { go({ section: "agents" }); return; }
      paintAgentKeeping(d.host, d.name);
    }, 0);
  }

  const isDirtyBlock = (b) => {
    const a = b.querySelector(":scope > .sx-edit-actions");
    return !!a && !a.hidden;
  };
  // keyed tags an edit block so a repaint keeps it when it holds unsaved edits.
  const keyed = (key, blk) => { blk.dataset.blockKey = key; return blk; };

  // paintAgentKeeping rebuilds the page from the doc, keeping the edit blocks
  // with unsaved edits and the scroll position.
  function paintAgentKeeping(host, name) { paintKeeping(host, () => paintAgent(host, name)); }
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

  async function renderAgent(host, route, name) {
    current = null;
    jsonPage = null;
    leavePages();
    const seq = ++renderSeq;
    const d = { host, route, name, loading: true };
    detail = d;
    skillPickFor = null;
    subscribe();
    host.innerHTML = "";
    host.appendChild(el("div", "sx-meta", T("set.overview.loading")));
    await Promise.all([fetchAll(), fetchAgentExtras(name)]);
    d.loading = false;
    if (seq !== renderSeq || !host.isConnected || detail !== d) return;
    if (src.error) {
      OS.ui.detailPage(host, { crumbs: crumbs([{ label: name }]), title: name, description: T("set.agents.loadFailed", { error: src.error }) });
      return;
    }
    if (!agentOf(name)) { go({ section: "agents" }); return; }
    paintAgent(host, name);
  }

  // ---- the agent page ----
  function agentMenu(it, a, custom) {
    const menu = [];
    if (custom) menu.push({ label: T("set.agents.duplicate"), onClick: () => duplicateAgent(it) });
    const on = a.enabled !== false;
    menu.push({ label: T(on ? "set.agents.disable" : "set.agents.enable"), onClick: () => setEnabled(it, !on) });
    menu.push({ label: T("set.agents.editJson"), onClick: () => go({ section: "agents", item: "json:agent:" + it.name }) });
    if (ownAgent(it)) menu.push({ label: T("set.agents.delete"), danger: true, onClick: () => deleteAgent(it) });
    return menu;
  }

  function generalBlock(name, a) {
    const box = el("div", "sx-agent-general");
    const enabled = OS.ui.toggleField({
      label: T("set.agents.enabled"),
      checked: a.enabled !== false,
      onChange: (on) => setEnabled({ name }, on),
    });
    // The default squad's leader always runs (as in the old editor).
    if (name === "leader") enabled.querySelector("input").disabled = true;
    else enabled.dataset.keepEnabled = "1";
    box.appendChild(enabled);
    const models = withSelected(extra.models, a.model_ref ? [a.model_ref] : []);
    box.appendChild(OS.ui.selectField({
      label: T("set.agent.modelRef"),
      hint: a.recommended_model ? T("set.agents.recommended", { model: a.recommended_model }) : "",
      value: a.model_ref || "",
      options: [{ value: "", label: T("set.agents.inherit") }].concat(models.map((m) => ({ value: m, label: m }))),
      onChange: (v) => changeAgent(name, { model_ref: v }),
    }));
    box.appendChild(OS.ui.toggleField({
      label: T("set.agent.canLead"),
      hint: T("set.agents.canLeadHint"),
      checked: !!a.leader,
      onChange: (on) => changeAgent(name, { leader: on }),
    }));
    box.appendChild(OS.ui.toggleField({
      label: T("set.agent.fileAttachments"),
      hint: T("set.agents.fileAttachmentsHint"),
      checked: !!a.allow_file_attachments,
      onChange: (on) => changeAgent(name, { allow_file_attachments: on }),
    }));
    const refs = M.referencers(docOf(), name);
    const line = el("div", "sx-field");
    line.appendChild(el("div", "sx-field-label", T("set.agent.referencedBy")));
    line.appendChild(el("div", "sx-meta", refs.length ? refs.join(", ") : T("set.agent.referencedByNone")));
    box.appendChild(line);
    return box;
  }

  function instructionBlock(name, a, custom, ro, own) {
    const defaults = src.defaults[name] || {};
    const desc = str(a.description) || (ro ? str(defaults.description) : "");
    const instr = str(a.instruction) || (ro ? str(defaults.instruction) : "");
    const init = { description: desc, instruction: instr };
    const fields = [];
    if (own) { init.name = name; fields.push({ key: "name", label: T("set.agents.field.name"), value: name }); }
    fields.push({
      key: "description", label: T("set.agent.publicDesc"), kind: "textarea", rows: 3, value: desc,
      placeholder: T("set.agent.descPlaceholder"),
      hint: frontmatterDescription(instr) ? T("set.agents.descFrontmatter") : "",
    });
    fields.push({ key: "instruction", label: T("set.agent.systemInstructions"), kind: "textarea", rows: 16, value: instr,
      placeholder: T("set.agent.instrPlaceholder"), inputClass: "sx-instr-input" });
    const blk = keyed("instruction", OS.ui.editBlock({
      fields,
      onSave: (v) => saveInstruction(name, own, init, v),
    }));
    const tas = blk.querySelectorAll("textarea");
    const descTa = tas[0];
    const instrTa = tas[1];
    // The token estimate the old editor showed, under the instruction.
    const count = el("div", "sx-field-hint sx-instr-count");
    const paintCount = () => { count.textContent = T("set.agent.tokensUsed", { count: Math.ceil(instrTa.value.length / 4) }); };
    paintCount();
    instrTa.addEventListener("input", paintCount);
    // Cancel and Save set the value without an input event.
    blk.addEventListener("click", () => setTimeout(paintCount, 0));
    instrTa.insertAdjacentElement("afterend", count);
    if (custom && !ro) {
      const bar = el("div", "sx-instr-bar");
      const b = el("button", "sx-action sx-instr-asst", "✦ " + T("set.agent.asstBtn"));
      b.type = "button";
      b.setAttribute("data-tip", T("set.agent.asstTip"));
      b.addEventListener("click", () => {
        const cur = agentOf(name) || a;
        if (OS.agentAssistant) OS.agentAssistant.open(cur, { instruction: instrTa, description: descTa });
      });
      bar.appendChild(b);
      blk.insertBefore(bar, blk.firstChild);
    }
    return blk;
  }

  async function saveInstruction(name, own, init, v) {
    const newName = own ? str(v.name).trim() : name;
    if (newName !== name) {
      const e = nameError(newName, asArr(docOf().agents).filter((x) => x && x.name !== name));
      if (e) return invalid(e);
    }
    const ch = changedValues(init, v);
    const edit = {};
    if ("description" in ch) edit.description = str(ch.description);
    if ("instruction" in ch) edit.instruction = str(ch.instruction);
    if (newName !== name) renaming = name;
    let res;
    try {
      res = await handle().save((d) => {
        const i = asArr(d.agents).findIndex((x) => x && x.name === name);
        if (i < 0) throw gone(name);
        d.agents[i] = M.applyAgentEdit(d.agents[i], edit);
        if (newName !== name) {
          const next = M.renameAgent(d, name, newName);
          for (const k of Object.keys(d)) delete d[k];
          Object.assign(d, next);
        }
      });
    } finally {
      if (renaming === name) {
        // Route once the block has taken its saved values (no leave prompt).
        const ok = res && res.ok;
        setTimeout(() => {
          renaming = null;
          if (ok) go({ section: "agents", item: "agent:" + newName });
          else detailChanged();
        }, 0);
      }
    }
    return afterWrite(res);
  }

  function toolsBlock(name, a) {
    const box = el("div", "sx-agent-tools");
    const tools = asArr(a.tools);
    const doc = docOf();
    const missing = {
      serper: !doc.serper_key,
      serpapi: !doc.serpapi_key,
      code_search: !(str(doc.embed_model_ref).trim() || extra.embedRef),
    };
    box.appendChild(chipsField({
      label: T("set.agents.toolGroups"),
      hint: T("set.agents.toolGroupsHint"),
      options: withSelected(TOOL_GROUPS, tools).map((t) => ({
        value: t, label: t, tip: toolTip(t),
        // A provider with no key stays removable once on.
        disabled: !!missing[t] && !tools.includes(t),
      })),
      selected: tools,
      exclusive: (t) => TOOL_MUTEX[t] || [],
      onChange: (next) => changeAgent(name, { tools: next }),
    }));
    const init = { deferred_tools: asArr(a.deferred_tools).map(String) };
    box.appendChild(keyed("deferred", OS.ui.editBlock({
      fields: [{ key: "deferred_tools", label: T("set.agents.deferredTools"), kind: "list", value: init.deferred_tools,
        placeholder: "lsp_*", hint: T("set.agents.deferredToolsHint") }],
      onSave: async (v) => afterWrite(await handle().save((d) => {
        const i = asArr(d.agents).findIndex((x) => x && x.name === name);
        if (i < 0) throw gone(name);
        d.agents[i] = M.applyAgentEdit(d.agents[i], { deferred_tools: OS.ui.cleanList(v.deferred_tools) });
      })),
    })));
    return box;
  }

  function teamBlock(name, a) {
    const subs = asArr(a.subagents);
    return chipsField({
      hint: T("set.agent.teamHint"),
      options: withSelected(M.teamCandidates(docOf(), name), subs).map((n) => ({ value: n, label: n })),
      selected: subs,
      empty: T("set.block.noTeamCandidates"),
      onChange: (next) => changeAgent(name, { subagents: next }),
    });
  }

  function skillsBlock(name, a) {
    const box = el("div", "sx-agent-skills");
    if (!asArr(a.tools).includes("Skill")) {
      box.appendChild(el("p", "settings-hint sx-conn-line", T("set.agents.skillsNeedTool")));
      return box;
    }
    const skills = asArr(a.skills);
    const all = !skills.length && skillPickFor !== name;
    box.appendChild(OS.ui.toggleField({
      label: T("set.agents.allSkills"),
      hint: T("set.agents.allSkillsHint"),
      checked: all,
      onChange: (on) => {
        skillPickFor = on ? null : name;
        if (on && skills.length) changeAgent(name, { skills: undefined });
        else detailChanged();
      },
    }));
    if (all) return box;
    if (extra.skillsError) {
      box.appendChild(el("p", "settings-error sx-conn-line", T("set.block.skillsUnavailable", { error: extra.skillsError })));
    }
    const reg = asArr(extra.skills);
    const order = reg.map((s) => s && s.name).filter(Boolean);
    box.appendChild(chipsField({
      options: withSelected(order, skills).map((n) => {
        const s = reg.find((x) => x && x.name === n);
        return { value: n, label: n, tip: s && s.description ? String(s.description) : "" };
      }),
      selected: skills,
      empty: T("set.block.noSkills"),
      onChange: (next) => {
        // No skill picked means every installed skill: say so with the toggle.
        if (!next.length) skillPickFor = null;
        const ordered = withSelected(order.filter((n) => next.includes(n)), next);
        changeAgent(name, { skills: ordered });
      },
    }));
    return box;
  }

  function connectorsBlock(name, a) {
    const box = el("div", "sx-agent-connectors");
    if (asArr(a.tools).includes("mcp")) {
      box.appendChild(chipsField({
        label: T("set.agents.mcpServers"),
        options: withSelected(extra.mcp, a.mcp_servers).map((n) => ({ value: n, label: n })),
        selected: asArr(a.mcp_servers),
        empty: T("set.agents.noMcp"),
        onChange: (next) => changeAgent(name, { mcp_servers: next }),
      }));
    } else {
      const w = el("div", "sx-field");
      w.appendChild(el("div", "sx-field-label", T("set.agents.mcpServers")));
      w.appendChild(el("div", "sx-field-hint", T("set.agents.mcpNeedsTool")));
      box.appendChild(w);
    }
    box.appendChild(chipsField({
      label: T("set.agents.a2aPeers"),
      options: withSelected(extra.a2a, a.a2a_agents).map((n) => ({ value: n, label: n })),
      selected: asArr(a.a2a_agents),
      empty: T("set.agents.noA2a"),
      onChange: (next) => changeAgent(name, { a2a_agents: next }),
    }));
    return box;
  }

  const capOf = (v) => (Number(v) > 0 ? String(Math.floor(Number(v))) : "");

  function behaviourBlock(name, a) {
    const box = el("div", "sx-agent-behaviour");
    const n = Math.max(1, parseInt(a.max_instances, 10) || 1);
    const counts = [];
    for (let i = 1; i <= 10; i++) counts.push(i);
    if (n > 10) counts.push(n);
    box.appendChild(OS.ui.selectField({
      label: T("set.agent.maxInstances"),
      hint: T("set.agent.maxInstancesHint"),
      value: String(n),
      options: counts.map((i) => ({ value: String(i), label: String(i) })),
      onChange: (v) => changeAgent(name, { max_instances: Number(v) }),
    }));
    box.appendChild(OS.ui.toggleField({
      label: T("set.agent.resumable"),
      hint: T("set.agent.resumableHint"),
      checked: a.resumable_sessions !== false,
      onChange: (on) => changeAgent(name, { resumable_sessions: on }),
    }));
    box.appendChild(OS.ui.toggleField({
      label: T("set.agent.collectionConnectors"),
      hint: T("set.agent.collectionConnectorsHint"),
      checked: a.collection_connectors !== false,
      onChange: (on) => changeAgent(name, { collection_connectors: on }),
    }));
    box.appendChild(OS.ui.toggleField({
      label: T("set.agents.readOnly"),
      hint: T("set.agents.readOnlyHint"),
      checked: a.read_only === true,
      onChange: (on) => changeAgent(name, { read_only: on }),
    }));
    const init = {
      max_tool_calls: capOf(a.max_tool_calls),
      max_tool_calls_per_call: capOf(a.max_tool_calls_per_call),
      turn_reminder: str(a.turn_reminder),
    };
    box.appendChild(keyed("behaviour", OS.ui.editBlock({
      fields: [
        { key: "max_tool_calls", label: T("set.agents.maxToolCalls"), value: init.max_tool_calls, placeholder: "0", hint: T("set.agents.maxToolCallsHint") },
        { key: "max_tool_calls_per_call", label: T("set.agents.maxToolCallsPerCall"), value: init.max_tool_calls_per_call, placeholder: "0", hint: T("set.agents.maxToolCallsPerCallHint") },
        { key: "turn_reminder", label: T("set.agents.turnReminder"), kind: "textarea", rows: 3, value: init.turn_reminder, hint: T("set.agents.turnReminderHint") },
      ],
      onSave: async (v) => {
        const edit = {};
        for (const k of ["max_tool_calls", "max_tool_calls_per_call"]) {
          const t = str(v[k]).trim();
          if (t && !/^\d+$/.test(t)) return invalid(T("set.agents.err.cap"));
          if (OS.store.diffDoc(init[k], v[k])) edit[k] = t ? Number(t) : 0;
        }
        if (OS.store.diffDoc(init.turn_reminder, v.turn_reminder)) edit.turn_reminder = str(v.turn_reminder).trim();
        return afterWrite(await handle().save((d) => {
          const i = asArr(d.agents).findIndex((x) => x && x.name === name);
          if (i < 0) throw gone(name);
          d.agents[i] = M.applyAgentEdit(d.agents[i], edit);
        }));
      },
    })));
    return box;
  }

  function lessonsBlock(name, a) {
    const box = el("div", "sx-agent-lessons");
    box.appendChild(OS.ui.toggleField({
      label: T("set.agent.lessons.toggle"),
      hint: T("set.agent.lessons.toggleTip"),
      checked: a.lessons !== false,
      onChange: (on) => changeAgent(name, { lessons: on }),
    }));
    const list = asArr(extra.lessons);
    if (!list.length) return box;
    box.appendChild(el("p", "settings-hint sx-conn-line", T("set.agent.lessons.intro")));
    const rows = el("div", "sx-lessons");
    const fmt = (iso) => { const d = new Date(iso); return isNaN(d) ? "" : d.toLocaleString((window.I18N && window.I18N.locale) || "en"); };
    for (const l of list) {
      const row = el("div", "sx-lesson");
      const state = ["hint", "prompt", "retired"].includes(l.state) ? l.state : "hint";
      row.appendChild(el("span", "sx-badge sx-badge--" + (state === "prompt" ? "info" : "neutral"), T("set.agent.lessons." + state)));
      if (l.tool) row.appendChild(el("span", "sx-lesson-tool", l.tool));
      row.appendChild(el("span", "sx-lesson-text", str(l.cue) + " → " + str(l.text)));
      row.setAttribute("data-tip",
        T("set.agent.lessons.counters", { seen: l.seen, hinted: l.hinted, recovered: l.recovered, repeated: l.repeated }) +
        "\n" + fmt(l.created) + " → " + fmt(l.last_seen));
      const del = el("button", "sx-action", T("set.agent.lessons.delete"));
      del.type = "button";
      del.addEventListener("click", async () => {
        let ok = false;
        try {
          ok = await uiConfirm({
            title: T("set.agent.lessons.title"),
            message: T("set.agent.lessons.deleteConfirm"),
            confirmText: T("set.agent.lessons.delete"),
            cancelText: T("common.cancel"),
            danger: true,
          });
        } catch (_) { ok = false; }
        if (!ok) return;
        try {
          const r = await apiFetch("/api/agents/" + enc(name) + "/lessons/" + enc(l.id), { method: "DELETE" });
          if (!r.ok && r.status !== 404) { OS.ui.toast(T("set.agents.lessonFailed", { error: "HTTP " + r.status })); return; }
        } catch (e) {
          OS.ui.toast(T("set.agents.lessonFailed", { error: (e && e.message) || String(e) }));
          return;
        }
        extra.lessons = asArr(extra.lessons).filter((x) => x !== l);
        detailChanged();
      });
      row.appendChild(del);
      rows.appendChild(row);
    }
    box.appendChild(rows);
    return box;
  }

  function advancedBlock(name, a) {
    const init = { mcp_config_path: str(a.mcp_config_path), permissions_config_path: str(a.permissions_config_path) };
    return keyed("advanced", OS.ui.editBlock({
      fields: [
        { key: "mcp_config_path", label: "mcp_config_path", value: init.mcp_config_path, hint: T("set.agents.mcpConfigPathHint") },
        { key: "permissions_config_path", label: "permissions_config_path", value: init.permissions_config_path, hint: T("set.agents.permConfigPathHint") },
      ],
      onSave: async (v) => {
        const ch = changedValues(init, v);
        const edit = {};
        for (const k of Object.keys(ch)) edit[k] = str(ch[k]).trim();
        return afterWrite(await handle().save((d) => {
          const i = asArr(d.agents).findIndex((x) => x && x.name === name);
          if (i < 0) throw gone(name);
          d.agents[i] = M.applyAgentEdit(d.agents[i], edit);
        }));
      },
    }));
  }

  // A built-in agent can only be switched on or off.
  function lockBlock(node) {
    for (const c of node.querySelectorAll("input, select, textarea, button")) {
      if (c.closest("[data-keep-enabled]")) continue;
      c.disabled = true;
    }
  }

  function paintAgent(host, name) {
    const a = agentOf(name);
    if (!a) return;
    const it = agentList().find((x) => x.name === name) || { id: "agent:" + name, kind: "agent", name, builtin: !!a.builtin };
    if (a.plugin && !it.plugin) it.plugin = a.plugin;
    const custom = isCustom(it);
    const ro = a.builtin === true || src.builtin.includes(name);
    const blocks = [
      { title: T("set.agents.block.general"), el: generalBlock(name, a) },
      { title: T("set.agents.block.instruction"), el: instructionBlock(name, a, custom, ro, ownAgent(it)) },
      { title: T("set.agents.block.tools"), el: toolsBlock(name, a) },
      { title: T("set.hdr.team"), el: teamBlock(name, a) },
      { title: T("set.agents.block.skills"), el: skillsBlock(name, a) },
      { title: T("set.agents.block.connectors"), el: connectorsBlock(name, a) },
      { title: T("set.agents.block.behaviour"), el: behaviourBlock(name, a) },
      { title: T("set.agent.lessons.title"), el: lessonsBlock(name, a) },
      { title: T("set.agents.block.advanced"), el: advancedBlock(name, a) },
    ];
    if (ro) for (const b of blocks) lockBlock(b.el);
    const page = OS.ui.detailPage(host, {
      crumbs: crumbs([{ label: name }]),
      title: name,
      badges: agentBadges(it),
      description: ro ? T("set.agent.builtinReadonly") : (it.reason || ""),
      blocks,
      menu: agentMenu(it, a, custom),
    });
    page.classList.add("sx-agent-page");
  }

  // ---- the JSON page (the whole doc, or one agent: json:agent:<name>) ----
  let jsonPage = null; // {host, name, blk, state, notice}
  const pretty = (name) => {
    const d = handle().doc();
    const v = name ? agentOf(name) : d;
    return JSON.stringify(v == null ? {} : v, null, 2);
  };

  // After a write or a reload: refresh the text when it is untouched, else
  // flag the unsaved text as taken from an older version.
  function jsonChanged() {
    const p = jsonPage;
    if (!p || !p.host.isConnected) return;
    setTimeout(() => {
      if (jsonPage !== p || !p.host.isConnected) return;
      if (p.name && !agentOf(p.name) && !renaming) { go({ section: "agents" }); return; }
      if (isDirtyBlock(p.blk)) {
        p.state.stale = pretty(p.name) !== p.state.base;
        p.notice.hidden = !p.state.stale;
      } else paintJson(p.host, p.name);
    }, 0);
  }

  function paintJson(host, name) {
    const text = pretty(name);
    const state = { base: text, stale: false };
    const blk = OS.ui.editBlock({
      fields: [{ key: "json", label: T("set.conn.field.json"), kind: "textarea", value: text, rows: 20, inputClass: "sx-json-input" }],
      onSave: async (v) => {
        let parsed;
        try { parsed = JSON.parse(v.json); } catch (e) {
          return invalid(T("set.conn.err.json", { error: (e && e.message) || String(e) }));
        }
        if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return invalid(T("set.conn.err.jsonObject"));
        if (name && parsed.name !== name) return invalid(T("set.agents.err.jsonName", { name }));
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
          if (name) {
            const i = asArr(doc.agents).findIndex((x) => x && x.name === name);
            if (i < 0) throw gone(name);
            doc.agents[i] = parsed;
            return;
          }
          for (const k of Object.keys(doc)) delete doc[k];
          Object.assign(doc, parsed);
        });
        if (res && res.ok) {
          state.base = JSON.stringify(parsed, null, 2);
          state.stale = false;
          notice.hidden = true;
        }
        return afterWrite(res);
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
      paintJson(host, name);
    });
    notice.appendChild(reloadBtn);
    blk.insertBefore(notice, blk.firstChild);
    const trail = name
      ? [{ label: name, onClick: () => go({ section: "agents", item: "agent:" + name }) }, { label: "JSON" }]
      : [{ label: T("set.agents.jsonTitle") }];
    OS.ui.detailPage(host, {
      crumbs: crumbs(trail),
      title: name ? name + " · JSON" : T("set.agents.jsonTitle"),
      description: name ? T("set.agents.jsonAgentHint") : T("set.agents.jsonHint"),
      blocks: [{ el: blk }],
    });
    jsonPage = { host, name, blk, state, notice };
  }

  async function renderJson(host, name) {
    current = null;
    detail = null;
    leavePages();
    const seq = ++renderSeq;
    jsonPage = null;
    subscribe();
    host.innerHTML = "";
    host.appendChild(el("div", "sx-meta", T("set.overview.loading")));
    await fetchAll();
    if (seq !== renderSeq || !host.isConnected) return;
    const title = name || T("set.agents.jsonTitle");
    if (src.error) {
      OS.ui.detailPage(host, { crumbs: crumbs([{ label: title }]), title, description: T("set.agents.loadFailed", { error: src.error }) });
      return;
    }
    if (name && !agentOf(name)) { go({ section: "agents" }); return; }
    paintJson(host, name);
  }

  async function renderItem(host, route) {
    const item = String(route.item || "");
    if (item === "json:agent") return renderJson(host, null);
    if (item.startsWith("json:agent:")) return renderJson(host, item.slice("json:agent:".length));
    if (item.startsWith("agent:")) return renderAgent(host, route, item.slice("agent:".length));
    const pg = pagesKit();
    if (pg && item === "fleet") return pg.render(host, route, "fleet", "");
    if (pg && item.startsWith("squad:")) return pg.render(host, route, "squad", item.slice("squad:".length));
    if (pg && item.startsWith("plugin:")) return pg.render(host, route, "plugin", item.slice("plugin:".length));
    current = null;
    jsonPage = null;
    detail = null;
    ++renderSeq;
    return go({ section: "agents" });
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
