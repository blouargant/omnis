// The Connectors page of the Settings dialog: MCP servers and A2A peers in one
// list (All / MCP / A2A tabs), with the section actions (add, import, inputs,
// edit as JSON). Writes go through the section store (OS.store.default), which
// shows the Saved/Undo toast. renderDetail is a placeholder until the detail,
// inputs and JSON pages are written.
// Loaded after settings/shell.js and settings/connectors-model.js, before settings.js.
(function () {
  "use strict";

  const OS = (window.OmnisSettings = window.OmnisSettings || {});
  const M = OS.connectorsModel;
  const T = (key, vars) => (typeof tr === "function" ? tr(key, vars) : key);
  const store = () => OS.store.default;
  const mcpH = () => store().section("mcp");
  const a2aH = () => store().section("a2a");
  const go = (route) => OS.shell && OS.shell.go(route);

  const svg = (inner) => `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${inner}</svg>`;
  const MCP_ICON = svg(`<path d="M9 2v6"/><path d="M15 2v6"/><path d="M6 8h12v4a6 6 0 0 1-12 0z"/><path d="M12 18v4"/>`);
  const A2A_ICON = svg(`<path d="M7 7h13"/><path d="m16 3 4 4-4 4"/><path d="M17 17H4"/><path d="m8 13-4 4 4 4"/>`);

  function el(tag, cls, text) {
    const e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text != null) e.textContent = text;
    return e;
  }

  // ---- the tab, remembered for the browser session ----
  const TAB_KEY = "agent_settings_connectors_tab";
  let tabMem = "all";
  function getTab() {
    try { return sessionStorage.getItem(TAB_KEY) || tabMem; } catch (_) { return tabMem; }
  }
  function setTab(t) {
    tabMem = t;
    try { sessionStorage.setItem(TAB_KEY, t); } catch (_) { /* no storage */ }
  }

  // ---- sources ----
  // A failed source drops out: undefined.
  async function getJSON(path) {
    try {
      const r = await apiFetch(path);
      if (!r.ok) return undefined;
      return await r.json();
    } catch (_) { return undefined; }
  }
  const safeLoad = (h) => h.load().catch(() => undefined);

  // Last fetched read-only sources, so a store change repaints without refetching.
  const src = { agents: undefined, status: undefined, oauth: undefined, apps: undefined, mcpOk: false, a2aOk: false };

  async function fetchAll(force) {
    const [mcp, a2a, agent, status, oauth, apps] = await Promise.all([
      force ? mcpH().load({ force: true }).catch(() => undefined) : safeLoad(mcpH()),
      force ? a2aH().load({ force: true }).catch(() => undefined) : safeLoad(a2aH()),
      getJSON("/api/config/parsed/agent"),
      getJSON("/api/mcp/status"),
      getJSON("/api/mcp/oauth"),
      getJSON("/api/mcp/apps"),
    ]);
    src.mcpOk = mcp !== undefined;
    src.a2aOk = a2a !== undefined;
    src.agents = agent && agent.data ? agent.data.agents : undefined;
    src.status = status && status.servers;
    src.oauth = oauth && oauth.servers;
    src.apps = apps;
  }

  function items() {
    return M.connectorItems({
      mcp: src.mcpOk ? mcpH().doc() : undefined,
      a2a: src.a2aOk ? a2aH().doc() : undefined,
      agents: src.agents,
      status: src.status,
      oauth: src.oauth,
    });
  }

  const oauthState = (name) => {
    for (const s of src.oauth || []) if (s.name === name) return s.state;
    return "";
  };

  // ---- the page on screen ----
  let current = null; // {host}: the list page on screen, for repaint/refresh
  let renderSeq = 0;
  const onList = () => current && current.host.isConnected;

  function repaint() {
    if (onList()) paint(current.host);
  }

  let subscribed = false;
  function subscribe() {
    if (subscribed) return;
    subscribed = true;
    mcpH().onChange(() => { src.mcpOk = true; repaint(); });
    a2aH().onChange(() => { src.a2aOk = true; repaint(); });
  }

  // A refused write fires no onChange (a declined confirm): repaint from the doc.
  const afterWrite = (res) => { if (!res || !res.ok) repaint(); return res; };

  // ---- rows ----
  function badgesFor(it) {
    const out = [{ text: it.kind === "mcp" ? "MCP" : "A2A", tone: "neutral" }];
    if (it.reason === "needs_auth") out.push({ text: T("set.conn.badge.signIn"), tone: "warn" });
    else if (it.reason === "error") out.push({ text: T("set.conn.badge.error"), tone: "error" });
    else if (it.kind === "mcp" && oauthState(it.name) === "connected") out.push({ text: T("set.conn.badge.oauth"), tone: "info" });
    return out;
  }

  function metaFor(it) {
    const used = it.usedBy.length ? T("set.conn.usedBy", { agents: it.usedBy.join(", ") }) : T("set.conn.unused");
    const parts = [];
    if (it.reason === "error" && it.error) parts.push(it.error);
    parts.push(it.meta, used);
    return parts.filter(Boolean).join(" · ");
  }

  function renderRow(it) {
    const open = () => go({ section: "connectors", item: it.id });
    const menu = [
      { label: T("set.conn.open"), onClick: open },
      { label: T("set.conn.duplicate"), onClick: () => duplicate(it) },
      { label: T("set.conn.delete"), danger: true, onClick: () => remove(it) },
    ];
    const o = {
      icon: it.kind === "mcp" ? MCP_ICON : A2A_ICON,
      name: it.name,
      badges: badgesFor(it),
      meta: metaFor(it),
      menu,
      onOpen: open,
    };
    if (it.reason === "needs_auth") {
      o.action = {
        label: T("set.conn.connect"),
        onClick: async () => {
          if (typeof window.mcpOAuthConnect === "function") await window.mcpOAuthConnect(it.name);
          refresh();
        },
      };
    }
    return OS.ui.rowEl(o);
  }

  // ---- row actions ----
  const keyOf = (kind) => (kind === "mcp" ? "servers" : "agents");
  const handleOf = (kind) => (kind === "mcp" ? mcpH() : a2aH());

  function copyName(name, taken) {
    let n = name + "-copy";
    let i = 2;
    while (taken.has(n)) n = name + "-copy-" + i++;
    return n;
  }

  async function duplicate(it) {
    const h = handleOf(it.kind);
    const key = keyOf(it.kind);
    // The copy name is chosen against the doc of this write.
    afterWrite(await h.save((d) => {
      const map = d[key];
      if (!map || !map[it.name]) return;
      map[copyName(it.name, new Set(Object.keys(map)))] = JSON.parse(JSON.stringify(map[it.name]));
    }));
  }

  async function remove(it) {
    const h = handleOf(it.kind);
    const key = keyOf(it.kind);
    const confirm = {
      title: T("set.conn.deleteTitle"),
      message: T("set.conn.deleteMsg", { name: it.name }),
      confirmText: T("set.conn.delete"),
      danger: true,
    };
    afterWrite(await h.save((d) => {
      if (d && d[key]) delete d[key][it.name];
    }, { confirm }));
  }

  // ---- dialogs ----
  // formDialog builds a small form in the app's modal shell. fields:
  // [{key, label, kind: "text"|"select"|"textarea", options, placeholder, value,
  //   hint, showIf(values)}]. validate(values) returns an error text or "".
  // Resolves the values, or null when cancelled.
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
        } else {
          input = el("input");
          input.type = "text";
          input.autocomplete = "off";
          input.spellcheck = false;
        }
        if (f.placeholder) input.placeholder = f.placeholder;
        if (f.value != null) input.value = f.value;
        w.appendChild(input);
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
        for (const k of Object.keys(ctl)) v[k] = ctl[k].value;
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
        else if (e.key === "Enter" && e.target && e.target.tagName === "INPUT") { e.preventDefault(); submit(); }
      };
      document.addEventListener("keydown", onKey, true);
      setTimeout(() => { const first = ctl[o.fields[0].key]; if (first) first.focus(); }, 0);
    });
  }

  // nameError checks a new name against the existing ones of that kind.
  function nameError(name, map) {
    if (!name) return T("set.conn.err.name");
    if (/\s/.test(name)) return T("set.conn.err.nameSpace");
    if (map && Object.prototype.hasOwnProperty.call(map, name)) return T("set.conn.err.nameTaken", { name });
    return "";
  }

  async function ensureLoaded(h) {
    try { await h.load(); return true; } catch (e) {
      OS.ui.toast(T("set.store.error", { error: (e && e.message) || String(e) }));
      return false;
    }
  }

  async function addMcp() {
    const h = mcpH();
    if (!(await ensureLoaded(h))) return;
    const existing = () => (h.doc() || {}).servers || {};
    const v = await formDialog({
      title: T("set.conn.addMcpTitle"),
      okLabel: T("set.conn.add"),
      fields: [
        { key: "name", label: T("set.conn.field.name"), placeholder: "github" },
        { key: "type", label: T("set.conn.field.type"), kind: "select", value: "stdio", options: [
          { value: "stdio", label: T("set.conn.type.stdio") },
          { value: "http", label: T("set.conn.type.http") },
        ] },
        { key: "command", label: T("set.conn.field.command"), placeholder: "npx",
          hint: T("set.conn.commandHint"), showIf: (x) => x.type !== "http" },
        { key: "url", label: T("set.conn.field.url"), placeholder: "https://example.com/mcp", showIf: (x) => x.type === "http" },
      ],
      validate: (x) => {
        const e = nameError(x.name.trim(), existing());
        if (e) return e;
        if (x.type === "http" && !x.url.trim()) return T("set.conn.err.url");
        if (x.type !== "http" && !x.command.trim()) return T("set.conn.err.command");
        return "";
      },
    });
    if (!v) return;
    const name = v.name.trim();
    const server = M.newMcpServer({ type: v.type, command: v.command.trim(), url: v.url.trim() });
    const res = afterWrite(await h.save((d) => {
      d.servers = d.servers || {};
      if (Object.prototype.hasOwnProperty.call(d.servers, name)) throw new Error(T("set.conn.err.nameTaken", { name }));
      d.servers[name] = server;
    }));
    if (res && res.ok) go({ section: "connectors", item: "mcp:" + name });
  }

  async function addA2a() {
    const h = a2aH();
    if (!(await ensureLoaded(h))) return;
    const existing = () => (h.doc() || {}).agents || {};
    const v = await formDialog({
      title: T("set.conn.addA2aTitle"),
      okLabel: T("set.conn.add"),
      fields: [
        { key: "name", label: T("set.conn.field.name"), placeholder: "peer-omnis" },
        { key: "url", label: T("set.conn.field.url"), placeholder: "http://peer-host:8091/" },
      ],
      validate: (x) => nameError(x.name.trim(), existing()) || (x.url.trim() ? "" : T("set.conn.err.url")),
    });
    if (!v) return;
    const name = v.name.trim();
    const url = v.url.trim();
    const res = afterWrite(await h.save((d) => {
      d.agents = d.agents || {};
      if (Object.prototype.hasOwnProperty.call(d.agents, name)) throw new Error(T("set.conn.err.nameTaken", { name }));
      d.agents[name] = { url };
    }));
    if (res && res.ok) go({ section: "connectors", item: "a2a:" + name });
  }

  async function importMcp() {
    const h = mcpH();
    if (!(await ensureLoaded(h))) return;
    let summary = null;
    const v = await formDialog({
      title: T("set.conn.importTitle"),
      okLabel: T("set.conn.importBtn"),
      fields: [{ key: "text", label: T("set.conn.field.json"), kind: "textarea",
        placeholder: '{ "servers": { "name": { "command": "npx", "args": [] } } }',
        hint: T("set.conn.importHint") }],
      validate: (x) => {
        try {
          summary = M.mergeImport(h.doc() || {}, x.text);
          return "";
        } catch (e) { return (e && e.message) || String(e); }
      },
    });
    if (!v) return;
    // The summary (shown in the Saved toast, with its Undo) comes from the
    // dialog's check; the write merges again against its own doc.
    const parts = [];
    if (summary) {
      if (summary.added.length) parts.push(T("set.conn.imported", { names: summary.added.join(", ") }));
      if (summary.renamed.length) {
        parts.push(T("set.conn.importRenamed", { names: summary.renamed.map((p) => p[0] + " → " + p[1]).join(", ") }));
      }
      if (summary.inputs.length) parts.push(T("set.conn.importInputs", { ids: summary.inputs.join(", ") }));
    }
    afterWrite(await h.save((d) => {
      const r = M.mergeImport(d, v.text);
      for (const k of Object.keys(d)) delete d[k];
      Object.assign(d, r.doc);
    }, parts.length ? { message: parts.join(" · ") } : undefined));
  }

  function sectionMenu() {
    return [
      { label: T("set.conn.addMcp"), onClick: addMcp },
      { label: T("set.conn.addA2a"), onClick: addA2a },
      { label: T("set.conn.importMcp"), onClick: importMcp },
      { label: T("set.conn.mcpInputs"), onClick: () => go({ section: "connectors", item: "inputs:mcp" }) },
      { label: T("set.conn.a2aInputs"), onClick: () => go({ section: "connectors", item: "inputs:a2a" }) },
      { label: T("set.conn.jsonMcp"), onClick: () => go({ section: "connectors", item: "json:mcp" }) },
      { label: T("set.conn.jsonA2a"), onClick: () => go({ section: "connectors", item: "json:a2a" }) },
    ];
  }

  // ---- list page ----
  let filterText = "";
  function paint(host) {
    const tab = getTab();
    const all = items();
    const shown = tab === "all" ? all : all.filter((it) => it.kind === tab);
    OS.ui.renderListPage(host, {
      filterPlaceholder: T("set.conn.filter"),
      tabs: [
        { id: "all", label: T("set.conn.tab.all") },
        { id: "mcp", label: "MCP" },
        { id: "a2a", label: "A2A" },
      ],
      activeTab: tab,
      onTab: (id) => { setTab(id); paint(host); },
      groups: OS.ui.groupItems(shown, (it) => it.state),
      renderRow,
      sectionMenu: sectionMenu(),
      footerLink: {
        label: T("set.conn.browse"),
        onClick: () => window.Settings && window.Settings.openSection("registries"),
      },
    });
    const page = host.querySelector(".sx-list");
    // The filter text survives a repaint (a write, a tab switch, a sign-in).
    const filter = page.querySelector(".sx-filter");
    if (filter) {
      filter.addEventListener("input", () => { filterText = filter.value; });
      if (filterText) {
        filter.value = filterText;
        filter.dispatchEvent(new Event("input"));
      }
    }
    // Notes go above the "Browse registries" link.
    const footer = page.querySelector(".sx-footer-link");
    const addNote = (text) => page.insertBefore(el("p", "settings-hint sx-conn-note", text), footer);
    if (!src.mcpOk) addNote(T("set.conn.loadFailed", { what: "MCP" }));
    if (!src.a2aOk) addNote(T("set.conn.loadFailed", { what: "A2A" }));
    if (src.apps && (tab === "all" || tab === "mcp")) {
      addNote(src.apps.mode === "proxy"
        ? T("set.mcp.appsModeProxy", { origin: src.apps.apps_origin || "" })
        : T("set.mcp.appsModeSealed"));
    }
  }

  async function renderList(host) {
    const seq = ++renderSeq;
    current = { host };
    filterText = ""; // a new visit starts unfiltered
    subscribe();
    host.innerHTML = "";
    host.appendChild(el("div", "sx-meta", T("set.overview.loading")));
    await fetchAll(false);
    if (seq !== renderSeq || !host.isConnected) return;
    paint(host);
  }

  // refresh refetches every source and repaints the list if it is on screen
  // (sign-in state changed, a Connect finished).
  async function refresh() {
    if (!onList()) return;
    const host = current.host;
    const seq = ++renderSeq;
    await fetchAll(false);
    if (seq !== renderSeq || !host.isConnected) return;
    paint(host);
  }

  // ---- detail (placeholder until the detail, inputs and JSON pages land) ----
  function itemLabel(item) {
    const [kind, ...rest] = String(item).split(":");
    const name = rest.join(":");
    if (kind === "inputs") return name === "a2a" ? T("set.conn.a2aInputs") : T("set.conn.mcpInputs");
    if (kind === "json") return name === "a2a" ? T("set.conn.jsonA2a") : T("set.conn.jsonMcp");
    return name || item;
  }

  function renderDetail(host, route) {
    current = null;
    const label = itemLabel(route.item);
    OS.ui.detailPage(host, {
      crumbs: [
        { label: T("settings.nav.connectors"), onClick: () => go({ section: "connectors" }) },
        { label },
      ],
      title: label,
    });
  }

  function render(host, route) {
    if (route && route.item) return renderDetail(host, route);
    return renderList(host);
  }

  // The search lists the connectors once the docs are loaded: the first query
  // starts the load (read only), later ones see the entries.
  let searchLoad = null;
  function search() {
    if (!searchLoad && !(src.mcpOk && src.a2aOk)) {
      searchLoad = Promise.all([
        mcpH().load().then(() => { src.mcpOk = true; }, () => {}),
        a2aH().load().then(() => { src.a2aOk = true; }, () => {}),
      ]).finally(() => { searchLoad = null; });
    }
    return M.connectorSearchEntries(items()).map((e) => Object.assign({}, e, { path: [e.path[1]] }));
  }

  OS.connectors = { refresh };
  if (M && OS.shell && OS.ui && OS.store) {
    OS.shell.registerSection("connectors", { render, search, title: () => T("settings.nav.connectors") });
  }
})();
