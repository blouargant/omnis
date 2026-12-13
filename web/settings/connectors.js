// The Connectors page of the Settings dialog: MCP servers and A2A peers in one
// list (All / MCP / A2A tabs), with the section actions (add, import, inputs,
// edit as JSON), and the detail pages: one MCP server or A2A peer, the inputs
// of each kind, and the JSON editors. Writes go through the section store
// (OS.store.default), which shows the Saved/Undo toast: selects and toggles
// with change() (one write per burst), edit blocks and menus with save().
// Loaded after settings/shell.js and settings/connectors-model.js.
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
  // A forced load that fails keeps a doc loaded earlier (it has an ETag).
  const forceLoad = (h) => h.load({ force: true }).catch(() => (h.etag() ? h.doc() : undefined));

  // Last fetched read-only sources, so a store change repaints without refetching.
  const src = { envInfo: undefined, agents: undefined, status: undefined, oauth: undefined, apps: undefined, mcpOk: false, a2aOk: false };

  // fetchAll(true) reloads the docs from the server: each visit of the page
  // (and refreshMcpAuth) starts with one, so a change made elsewhere (omnis
  // mcp add, the Helper, a Registries install, another browser) shows; within
  // a visit the repaints use the store's copy.
  async function fetchAll(force) {
    const [mcp, a2a, agent, status, oauth, apps, envInfo] = await Promise.all([
      force ? forceLoad(mcpH()) : safeLoad(mcpH()),
      force ? forceLoad(a2aH()) : safeLoad(a2aH()),
      getJSON("/api/config/parsed/agent"),
      getJSON("/api/mcp/status"),
      getJSON("/api/mcp/oauth"),
      getJSON("/api/mcp/apps"),
      getJSON("/api/mcp/environments"),
    ]);
    src.envInfo = envInfo;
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

  // While a visit's first load runs, the store's change events do not paint:
  // the visit paints once, when every source is in.
  function repaint() {
    if (onList() && !current.loading) paint(current.host);
  }

  let subscribed = false;
  function subscribe() {
    if (subscribed) return;
    subscribed = true;
    mcpH().onChange(() => { src.mcpOk = true; repaint(); detailChanged(); });
    a2aH().onChange(() => { src.a2aOk = true; repaint(); detailChanged(); });
  }

  // A refused write fires no onChange (a declined confirm): repaint from the doc.
  const afterWrite = (res) => { if (!res || !res.ok) { repaint(); detailChanged(); } return res; };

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
    parts.push(it.meta);
    if (it.envCount) parts.push(T("set.conn.env.count", { n: it.envCount }));
    parts.push(used);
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
      if (summary.reused && summary.reused.length) parts.push(T("set.conn.importReused", { ids: summary.reused.join(", ") }));
    }
    afterWrite(await h.save((d) => {
      const r = M.mergeImport(d, v.text);
      for (const k of Object.keys(d)) delete d[k];
      Object.assign(d, r.doc);
    }, parts.length ? { message: parts.join(" · ") } : undefined));
  }

  // addActions are the visible add buttons of a tab (All gets one "Add" menu).
  function addActions(tab) {
    const mcp = { label: T("set.conn.addMcp"), onClick: addMcp };
    const a2a = { label: T("set.conn.addA2a"), onClick: addA2a };
    const imp = { label: T("set.conn.importMcp"), onClick: importMcp };
    if (tab === "mcp") return [mcp, imp];
    if (tab === "a2a") return [a2a];
    return [{ label: T("set.list.add"), items: [mcp, a2a, imp] }];
  }

  function emptyText(tab) {
    if (tab === "mcp") return T("set.conn.emptyMcp");
    if (tab === "a2a") return T("set.conn.emptyA2a");
    return T("set.conn.empty");
  }

  function sectionMenu() {
    return [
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
      primaryActions: addActions(tab),
      emptyState: { text: emptyText(tab), actions: tab === "all" ? [
        { label: T("set.conn.addMcp"), onClick: addMcp },
        { label: T("set.conn.addA2a"), onClick: addA2a },
        { label: T("set.conn.importMcp"), onClick: importMcp },
      ] : undefined },
      sectionMenu: sectionMenu(),
      footerLink: {
        label: T("set.conn.browse"),
        onClick: () => OS.shell.go({ section: "registries", item: "kind:mcp" }),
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
    const cur = { host, loading: true };
    current = cur;
    detail = null;
    detailSeq++;
    filterText = ""; // a new visit starts unfiltered
    subscribe();
    host.innerHTML = "";
    host.appendChild(el("div", "sx-meta", T("set.overview.loading")));
    await fetchAll(true);
    cur.loading = false;
    if (seq !== renderSeq || !host.isConnected) return;
    paint(host);
  }

  // refresh refetches every source and repaints the list if it is on screen
  // (sign-in state changed, a Connect finished).
  // On a detail page, refreshDetail does the same.
  async function refresh() {
    if (onDetail()) return refreshDetail();
    if (!onList()) return;
    const host = current.host;
    const seq = ++renderSeq;
    await fetchAll(true);
    if (seq !== renderSeq || !host.isConnected) return;
    paint(host);
  }

  // ---- detail pages ----
  // Routes: mcp:<name>, a2a:<name>, inputs:mcp|a2a, json:mcp|a2a,
  // json:mcp:<name>, json:a2a:<name>.
  function parseItem(item) {
    const s = String(item || "");
    const i = s.indexOf(":");
    const kind = i < 0 ? s : s.slice(0, i);
    const rest = i < 0 ? "" : s.slice(i + 1);
    if (kind === "inputs") return { page: "inputs", kind: rest === "a2a" ? "a2a" : "mcp" };
    if (kind === "json") {
      const j = rest.indexOf(":");
      if (j < 0) return { page: "json", kind: rest === "a2a" ? "a2a" : "mcp", name: null };
      return { page: "json", kind: rest.slice(0, j) === "a2a" ? "a2a" : "mcp", name: rest.slice(j + 1) };
    }
    return { page: kind === "a2a" ? "a2a" : "mcp", kind: kind === "a2a" ? "a2a" : "mcp", name: rest };
  }

  const hasOwn = (o, k) => !!o && Object.prototype.hasOwnProperty.call(o, k);
  const entryOf = (kind, name) => {
    const d = handleOf(kind).doc() || {};
    const map = d[keyOf(kind)];
    return hasOwn(map, name) ? map[name] : undefined;
  };
  const loadedOk = (kind) => (kind === "mcp" ? src.mcpOk : src.a2aOk);

  // An entry page whose entry no longer exists (deleted elsewhere, an Undo)
  // goes back to the list; a page with no entry (inputs, whole JSON) stays.
  function entryGone(p) {
    if (!p.name || !loadedOk(p.kind)) return false;
    return entryOf(p.kind, p.name) === undefined;
  }

  let detail = null; // {host, route}: the detail page on screen
  let detailSeq = 0;
  let renaming = null; // the old item id of a rename in progress
  const onDetail = () => detail && detail.host.isConnected;

  // detailChanged runs after a write (or a refused one): once the edit block
  // that saved has taken its new values (a turn later), the page is repainted,
  // or left for the list when its entry is gone.
  function detailChanged() {
    if (!onDetail()) return;
    const d = detail;
    if (d.loading) return;
    setTimeout(() => {
      if (detail !== d || !onDetail() || d.loading) return;
      const p = parseItem(d.route.item);
      if (renaming && renaming === d.route.item) return;
      if (entryGone(p)) { go({ section: "connectors" }); return; }
      paintDetail(d.host, d.route);
    }, 0);
  }

  const isDirtyBlock = (b) => {
    const a = b.querySelector(":scope > .sx-edit-actions");
    return !!a && !a.hidden;
  };

  // keyed tags an edit block so a repaint keeps it when it holds unsaved edits.
  const keyed = (key, blk) => { blk.dataset.blockKey = key; return blk; };

  function crumbs(extra) {
    const out = [{ label: T("settings.nav.connectors"), onClick: () => go({ section: "connectors" }) }];
    return out.concat(extra);
  }

  // paintDetail rebuilds the page from the docs, keeping the edit blocks with
  // unsaved edits and the scroll position.
  function paintDetail(host, route) {
    const keep = {};
    for (const b of host.querySelectorAll(".sx-edit-block[data-block-key]")) {
      if (isDirtyBlock(b)) keep[b.dataset.blockKey] = b;
    }
    const scroller = host.closest(".settings-page-body");
    const top = scroller ? scroller.scrollTop : 0;
    const p = parseItem(route.item);
    if (!loadedOk(p.kind)) {
      OS.ui.detailPage(host, {
        crumbs: crumbs([{ label: p.name || (p.kind === "a2a" ? "A2A" : "MCP") }]),
        title: p.name || (p.kind === "a2a" ? "A2A" : "MCP"),
        description: T("set.conn.loadFailed", { what: p.kind === "a2a" ? "A2A" : "MCP" }),
      });
    } else if (p.page === "inputs") paintInputs(host, p.kind);
    else if (p.page === "json") paintJson(host, p.kind, p.name);
    else if (p.page === "a2a") paintA2a(host, p.name);
    else paintMcp(host, p.name);
    for (const b of host.querySelectorAll(".sx-edit-block[data-block-key]")) {
      const old = keep[b.dataset.blockKey];
      if (!old || old === b) continue;
      // A kept block learns what the fresh one would have shown (the JSON
      // block flags text taken from an older version).
      if (typeof old.sxKeptOver === "function") old.sxKeptOver(b);
      b.replaceWith(old);
    }
    if (scroller) scroller.scrollTop = top;
  }

  async function renderDetail(host, route) {
    current = null;
    const seq = ++detailSeq;
    const d = { host, route, loading: true };
    detail = d;
    openInput = null;
    skillsCache = { data: null, errors: {} };
    subscribe();
    host.innerHTML = "";
    host.appendChild(el("div", "sx-meta", T("set.overview.loading")));
    await fetchAll(true);
    d.loading = false;
    if (seq !== detailSeq || !host.isConnected) return;
    if (entryGone(parseItem(route.item))) { go({ section: "connectors" }); return; }
    paintDetail(host, route);
  }

  // refreshDetail reloads every source (sign-in state, the docs) and repaints;
  // the edit blocks with unsaved edits are kept (paintDetail).
  async function refreshDetail() {
    if (!onDetail()) return;
    const d = detail;
    await fetchAll(true);
    if (detail !== d || !onDetail()) return;
    paintDetail(d.host, d.route);
  }

  function itemFor(id) {
    return items().find((it) => it.id === id);
  }

  // changedValues keeps the fields whose value differs from the one shown, so
  // a block never writes a key the user did not touch.
  function changedValues(init, v) {
    const out = {};
    for (const k of Object.keys(v)) if (OS.store.diffDoc(init[k], v[k])) out[k] = v[k];
    return out;
  }

  const gone = (name) => new Error(T("set.conn.err.gone", { name }));
  const invalid = (message) => ({ ok: false, reason: "invalid", message });

  const entries = (m) => (m && typeof m === "object" && !Array.isArray(m)
    ? Object.keys(m).map((k) => [k, m[k] == null ? "" : String(m[k])]) : []);
  const strList = (a) => (Array.isArray(a) ? a.map((x) => String(x)) : []);
  const str = (v) => (v == null ? "" : String(v));

  // saveEntry writes the changed fields (and a rename) of one entry.
  // fieldsOut(changed) maps the block's changed values to entry keys.
  async function saveEntry(kind, name, init, v, fieldsOut) {
    const h = handleOf(kind);
    const key = keyOf(kind);
    const newName = str(v.name).trim();
    const map = (h.doc() || {})[key] || {};
    if (newName !== name) {
      const e = nameError(newName, map);
      if (e) return invalid(e);
    }
    const ch = changedValues(init, v);
    delete ch.name;
    const edit = fieldsOut(ch);
    const apply = kind === "mcp" ? M.applyMcpEdit : M.applyA2AEdit;
    let message;
    if (newName !== name) {
      const it = itemFor(kind + ":" + name);
      if (it && it.usedBy.length) {
        message = T("set.conn.renamedUsedBy", { from: name, to: newName, agents: it.usedBy.join(", ") });
      }
      renaming = kind + ":" + name;
    }
    let res;
    try {
      res = await h.save((d) => {
        const m = d[key];
        if (!hasOwn(m, name)) throw gone(name);
        m[name] = apply(m[name], edit);
        if (newName !== name) d[key] = M.renameKey(m, name, newName);
      }, message ? { message } : undefined);
    } finally {
      if (renaming === kind + ":" + name) {
        // Route once the block has taken its saved values (no leave prompt).
        const ok = res && res.ok;
        setTimeout(() => {
          renaming = null;
          if (ok) go({ section: "connectors", item: kind + ":" + newName });
          else detailChanged();
        }, 0);
      }
    }
    return afterWrite(res);
  }

  // A select or toggle writes one entry through the burst (change).
  function changeEntry(kind, name, mutate) {
    const key = keyOf(kind);
    handleOf(kind).change((d) => {
      const m = d[key];
      if (!hasOwn(m, name)) throw gone(name);
      mutate(m[name]);
    }).then(afterWrite);
  }

  function noteLine(text) {
    return el("p", "settings-hint sx-conn-line", text);
  }

  function mcpTransport(s) {
    return M.isHttp(s) ? "http" : "stdio";
  }

  // ---- MCP server page ----
  function paintMcp(host, name) {
    const s = entryOf("mcp", name) || {};
    const id = "mcp:" + name;
    const it = itemFor(id);
    const http = mcpTransport(s) === "http";
    const blocks = [];

    // General: immediate selects.
    const gen = el("div", "sx-conn-general");
    const typeField = OS.ui.selectField({
      label: T("set.mcp.type"),
      value: http ? "http" : "stdio",
      options: [
        { value: "stdio", label: T("set.mcp.typeStdio") },
        { value: "http", label: T("set.mcp.typeHttp") },
      ],
      onChange: async (v) => {
        // The Connection block shows the other transport's fields after the
        // change: unsaved edits there are asked about first (Keep ⇒ no change).
        const conn = host.querySelector('.sx-edit-block[data-block-key="connection"]');
        if (conn && isDirtyBlock(conn) && !(await OS.ui.confirmLeave())) {
          typeSel.value = http ? "http" : "stdio";
          return;
        }
        changeEntry("mcp", name, (srv) => {
          if (v === "http") srv.type = "http";
          else {
            delete srv.type;
            // A server with a URL and no command still reads as http: say stdio.
            if (!srv.command && srv.url) srv.type = "stdio";
          }
        });
      },
    });
    const typeSel = typeField.querySelector("select");
    gen.appendChild(typeField);
    gen.appendChild(OS.ui.selectField({
      label: T("set.mcp.deferred"),
      hint: T("set.mcp.deferredHint"),
      value: s.deferred === true ? "on" : s.deferred === false ? "off" : "auto",
      options: [
        { value: "auto", label: T("set.mcp.deferredAuto") },
        { value: "on", label: T("set.mcp.deferredOn") },
        { value: "off", label: T("set.mcp.deferredOff") },
      ],
      onChange: (v) => changeEntry("mcp", name, (srv) => {
        if (v === "auto") delete srv.deferred;
        else srv.deferred = v === "on";
      }),
    }));
    gen.appendChild(OS.ui.selectField({
      label: T("set.mcp.apps"),
      hint: T("set.mcp.appsHint"),
      value: s.apps === false ? "off" : "auto",
      options: [
        { value: "auto", label: T("set.mcp.appsAuto") },
        { value: "off", label: T("set.mcp.appsOff") },
      ],
      onChange: (v) => changeEntry("mcp", name, (srv) => {
        if (v === "off") srv.apps = false;
        else delete srv.apps;
      }),
    }));
    if (s.read_only === true) gen.appendChild(noteLine(T("set.conn.readOnly")));
    if (Array.isArray(s.requires) && s.requires.length) {
      const what = s.requires.map((r) => (r && (r.label || r.command)) || "").filter(Boolean).join(", ");
      gen.appendChild(noteLine(T("set.conn.requires", { what })));
    }
    blocks.push({ title: T("set.conn.general"), el: gen });

    // Connection (and name): one edit block.
    const init = http
      ? { name, url: str(s.url), headers: entries(s.headers) }
      : { name, command: str(s.command), args: strList(s.args), env: entries(s.env) };
    const fields = [{ key: "name", label: T("set.conn.field.name"), value: init.name }];
    if (http) {
      fields.push({ key: "url", label: T("set.conn.field.url"), value: init.url, placeholder: "https://example.com/mcp", hint: T("set.mcp.inputEmbedHint") });
      fields.push({ key: "headers", label: T("set.mcp.headers"), kind: "map", value: init.headers });
    } else {
      fields.push({ key: "command", label: T("set.conn.field.command"), value: init.command, placeholder: "npx" });
      fields.push({ key: "args", label: T("set.mcp.arguments"), kind: "list", value: init.args });
      fields.push({ key: "env", label: T("set.mcp.envVars"), kind: "map", value: init.env, hint: T("set.mcp.inputEmbedHint") });
    }
    blocks.push({
      title: T("set.mcp.connection"),
      el: keyed("connection", OS.ui.editBlock({
        fields,
        onSave: (v) => (http && !str(v.url).trim()) ? Promise.resolve(invalid(T("set.conn.err.url")))
          : (!http && !str(v.command).trim()) ? Promise.resolve(invalid(T("set.conn.err.command")))
          : saveEntry("mcp", name, init, v, (ch) => {
          const e = {};
          if ("url" in ch) e.url = str(ch.url).trim();
          if ("headers" in ch) e.headers = OS.ui.cleanMap(ch.headers);
          if ("command" in ch) e.command = str(ch.command).trim();
          if ("args" in ch) e.args = OS.ui.cleanList(ch.args);
          if ("env" in ch) e.env = OS.ui.cleanMap(ch.env);
          return e;
        }),
      })),
    });

    if (http && !(s.environment && s.environment.of)) {
      blocks.push({ title: T("set.conn.env.title"), el: environmentsBlock(name, s) });
    }
    if (http) {
      blocks.push({ title: T("set.mcp.auth"), el: authBlock(name, s) });
      blocks.push({ title: T("set.mcp.skills"), el: skillsBlock(name, s) });
    }

    OS.ui.detailPage(host, {
      crumbs: crumbs([{ label: name }]),
      title: name,
      badges: it ? badgesFor(it) : [{ text: "MCP", tone: "neutral" }],
      description: it ? metaFor(it) : "",
      blocks,
      menu: entryMenu(it, "mcp", name),
    });
  }

  // ---- environments of an http connector ----
  function envErrorText(code) {
    if (code === "label:none") return T("set.conn.env.err.none");
    if (code === "label:duplicate") return T("set.conn.env.err.duplicate");
    if (code === "label:label") return T("set.conn.env.err.label");
    if (code === "url") return T("set.conn.err.url");
    return code;
  }

  // envWrite runs one store save of an environment action. A failed save
  // repaints the page (afterWrite), which would wipe an inline message, so
  // the error (a refused rule, a 409 with its blockers) is shown as a toast.
  async function envWrite(box, mutate, opts) {
    const res = await mcpH().save(mutate, Object.assign({ quietError: true }, opts || {}));
    const out = afterWrite(res);
    if (res && !res.ok && res.reason !== "cancelled") {
      const msg = res.reason === "conflict" ? T("set.store.conflict") : envErrorText(res.message || "");
      OS.ui.toast(msg, { timeoutMs: 12000 });
    }
    return out;
  }

  const replaceDoc = (d, next) => { for (const k of Object.keys(d)) delete d[k]; Object.assign(d, next); };

  function environmentsBlock(name, s) {
    const box = el("div", "sx-conn-envs");
    box.appendChild(noteLine(T("set.conn.env.hint")));
    const group = M.environmentGroups(mcpH().doc()).find((g) => g.name === name);
    const locked = !!(src.envInfo && src.envInfo.default_locked);
    const oauth = s.auth === "oauth";
    const list = el("div", "sx-conn-env-list");
    for (const e of (group ? group.environments : [])) {
      const row = el("div", "sx-conn-env-row");
      const head = el("div", "sx-conn-env-head");
      head.appendChild(el("strong", null, e.label));
      if (e.default) head.appendChild(el("span", "sx-badge sx-badge--info", T("set.conn.env.default")));
      row.appendChild(head);
      row.appendChild(el("div", "sx-meta", e.url));
      const actions = el("div", "sx-conn-env-actions");
      const btn = (label, fn, danger) => {
        const b = el("button", "btn-small" + (danger ? " btn-danger" : ""), label);
        b.type = "button";
        b.addEventListener("click", fn);
        actions.appendChild(b);
      };
      if (oauth) {
        const o = (src.oauth || []).find((x) => x.name === e.server);
        if (o) {
          const signedIn = o.state === "connected";
          actions.appendChild(el("span", "sx-conn-oauth-state" + (signedIn ? " is-ok" : ""), signedIn ? T("mcp.oauth.connected") : T("mcp.oauth.needsSignIn")));
          btn(signedIn ? T("mcp.oauth.signOut") : T("mcp.oauth.connectShort"), async (ev) => {
            ev.target.disabled = true;
            try {
              if (signedIn) { if (typeof window.mcpOAuthSignOut === "function") await window.mcpOAuthSignOut(e.server); }
              else if (typeof window.mcpOAuthConnect === "function") await window.mcpOAuthConnect(e.server);
            } finally { ev.target.disabled = false; }
            refreshDetail();
          });
        }
      }
      btn(T("set.conn.env.rename"), async () => {
        const v = await formDialog({
          title: T("set.conn.env.rename"), okLabel: T("common.save"),
          fields: [{ key: "label", label: T("set.conn.env.label"), value: e.label }],
          validate: (x) => { const c = M.labelError(x.label, group, e.server); return c ? envErrorText("label:" + c) : ""; },
        });
        if (v) envWrite(box, (d) => replaceDoc(d, M.renameEnvironment(d, e.server, v.label)));
      });
      if (!locked) {
        if (e.default) btn(T("set.conn.env.noDefault"), () => envWrite(box, (d) => replaceDoc(d, M.setDefaultEnvironment(d, name, null))));
        else btn(T("set.conn.env.setDefault"), () => envWrite(box, (d) => replaceDoc(d, M.setDefaultEnvironment(d, name, e.server))));
      }
      if (!e.isParent) {
        btn(T("set.conn.open"), () => go({ section: "connectors", item: "mcp:" + e.server }));
        btn(T("set.conn.delete"), () => envWrite(box, (d) => replaceDoc(d, M.removeEnvironment(d, e.server)), {
          confirm: { title: T("set.conn.env.deleteTitle"), message: T("set.conn.env.deleteMsg", { label: e.label }), confirmText: T("set.conn.delete"), danger: true },
        }), true);
      }
      row.appendChild(actions);
      list.appendChild(row);
    }
    box.appendChild(list);
    const add = el("button", "btn-small", T("set.conn.env.add"));
    add.type = "button";
    add.addEventListener("click", async () => {
      const first = !group;
      const fields = [];
      if (first) fields.push({ key: "parentLabel", label: T("set.conn.env.parentLabel"), value: "default", hint: T("set.conn.env.parentLabelHint") });
      fields.push({ key: "label", label: T("set.conn.env.label"), placeholder: "lab" });
      fields.push({ key: "url", label: T("set.conn.field.url"), placeholder: "https://example.com/mcp" });
      const v = await formDialog({
        title: T("set.conn.env.add"), okLabel: T("set.conn.env.add"), fields,
        validate: (x) => {
          if (first && !String(x.parentLabel).trim()) return T("set.conn.env.err.label");
          const c = M.labelError(x.label, group, null);
          if (c) return envErrorText("label:" + c);
          if (first && String(x.parentLabel).trim().toLowerCase() === String(x.label).trim().toLowerCase()) return T("set.conn.env.err.duplicate");
          return !String(x.url).trim() ? T("set.conn.err.url") : "";
        },
      });
      if (!v) return;
      // One save: the parent's own environment (first time) and the new entry.
      const res = await envWrite(box, (d) => replaceDoc(d, M.addEnvironment(d, name, { label: v.label, url: v.url, parentLabel: v.parentLabel }).doc));
      if (res && res.ok) refreshDetail();
    });
    box.appendChild(add);
    return box;
  }

  function entryMenu(it, kind, name) {
    const menu = [];
    if (it) {
      menu.push({ label: T("set.conn.duplicate"), onClick: () => duplicate(it) });
    }
    menu.push({ label: T("set.conn.editJson"), onClick: () => go({ section: "connectors", item: "json:" + kind + ":" + name }) });
    if (it) menu.push({ label: T("set.conn.delete"), danger: true, onClick: () => remove(it) });
    return menu;
  }

  function authBlock(name, s) {
    const box = el("div", "sx-conn-auth");
    const oauth = s.auth === "oauth";
    box.appendChild(OS.ui.selectField({
      label: T("set.conn.authMode"),
      value: oauth ? "oauth" : "none",
      options: [
        { value: "none", label: T("set.conn.authStatic") },
        { value: "oauth", label: T("set.mcp.authOAuth") },
      ],
      onChange: (v) => changeEntry("mcp", name, (srv) => {
        if (v === "oauth") srv.auth = "oauth";
        else delete srv.auth;
      }),
    }));
    if (!oauth) return box;
    const o = s.oauth && typeof s.oauth === "object" ? s.oauth : {};
    const init = { client_id: str(o.client_id), scopes: strList(o.scopes) };
    box.appendChild(keyed("oauth", OS.ui.editBlock({
      fields: [
        { key: "client_id", label: T("set.mcp.clientId"), value: init.client_id },
        { key: "scopes", label: T("set.conn.scopes"), kind: "list", value: init.scopes, hint: T("set.conn.scopesHint") },
      ],
      onSave: async (v) => {
        const ch = changedValues(init, v);
        const edit = {};
        if ("client_id" in ch) edit.client_id = str(ch.client_id).trim();
        if ("scopes" in ch) edit.scopes = OS.ui.cleanList(ch.scopes);
        return afterWrite(await mcpH().save((d) => {
          const m = d.servers;
          if (!hasOwn(m, name)) throw gone(name);
          const srv = m[name];
          const next = M.applyMcpEdit(srv.oauth && typeof srv.oauth === "object" ? srv.oauth : {}, edit);
          if (Object.keys(next).length) srv.oauth = next;
          else delete srv.oauth;
        }));
      },
    })));
    // The caller's sign-in state (only once the server knows the server).
    const row = (src.oauth || []).find((x) => x.name === name);
    if (row) {
      const line = el("div", "sx-conn-oauth");
      const signedIn = row.state === "connected";
      line.appendChild(el("span", "sx-conn-oauth-state" + (signedIn ? " is-ok" : ""), signedIn ? T("mcp.oauth.connected") : T("mcp.oauth.needsSignIn")));
      const b = el("button", "btn-small", signedIn ? T("mcp.oauth.signOut") : T("mcp.oauth.connectShort"));
      b.type = "button";
      b.addEventListener("click", async () => {
        b.disabled = true;
        try {
          if (signedIn) { if (typeof window.mcpOAuthSignOut === "function") await window.mcpOAuthSignOut(name); }
          else if (typeof window.mcpOAuthConnect === "function") await window.mcpOAuthConnect(name);
        } finally { b.disabled = false; }
        refreshDetail();
      });
      line.appendChild(b);
      box.appendChild(line);
    }
    return box;
  }

  // GET /api/mcp/skills once per detail visit (each write repaints the page);
  // refetched after a Sync, whose error is kept so a repaint still shows it.
  let skillsCache = { data: null, errors: {} };
  async function skillsData(force) {
    const c = skillsCache;
    if (!force && c.data) return c.data;
    if (!force && c.pending) return c.pending;
    const p = getJSON("/api/mcp/skills").then((d) => { if (skillsCache === c) c.data = d || null; return d; });
    c.pending = p;
    try { return await p; } finally { if (c.pending === p) c.pending = null; }
  }

  function skillsBlock(name, s) {
    const box = el("div", "sx-conn-skills");
    box.appendChild(OS.ui.selectField({
      label: T("set.mcp.skillsMode"),
      hint: T("set.mcp.skillsHint"),
      value: s.skills === false ? "off" : "auto",
      options: [
        { value: "auto", label: T("set.mcp.skillsAuto") },
        { value: "off", label: T("set.mcp.skillsOff") },
      ],
      onChange: (v) => changeEntry("mcp", name, (srv) => {
        if (v === "off") srv.skills = false;
        else delete srv.skills;
      }),
    }));
    const status = el("div", "sx-conn-skills-status");
    box.appendChild(status);
    const locale = () => (window.I18N && window.I18N.locale) || "en";
    const paint = async () => {
      const data = await skillsData(false);
      if (!status.isConnected) return;
      const syncError = skillsCache.errors[name] || "";
      status.innerHTML = "";
      const row = data && Array.isArray(data.servers) ? data.servers.find((x) => x.server === name) : null;
      if (!row) return; // not known to the server yet
      const head = el("div", "sx-conn-skills-head");
      const line = el("span", "sx-meta" + (row.last_error && !row.unsupported ? " is-error" : ""));
      line.textContent = typeof window.skillsStatusLine === "function"
        ? window.skillsStatusLine(row, { tr: T, locale: locale() })
        : String((row.skills || []).length);
      const at = window.skillsSyncTime ? window.skillsSyncTime(row.last_sync) : Date.parse(row.last_sync || "");
      if (at) line.setAttribute("data-tip", T("set.mcp.skillsLastSync", { when: new Date(at).toLocaleString(locale()) }));
      head.appendChild(line);
      const b = el("button", "btn-small", T("set.mcp.skillsSync"));
      b.type = "button";
      b.setAttribute("data-tip", T("set.mcp.skillsSyncHint"));
      b.disabled = !!row.unsupported;
      b.addEventListener("click", async () => {
        b.disabled = true;
        b.textContent = T("set.mcp.skillsSyncing");
        let err = "";
        try {
          const res = await apiFetch("/api/mcp/" + encodeURIComponent(name) + "/skills/sync", { method: "POST" });
          if (!res.ok) {
            let body = null;
            try { body = await res.json(); } catch (_) { /* no body */ }
            err = (body && body.error) || "HTTP " + res.status;
          }
        } catch (e) { err = String((e && e.message) || e); }
        const c = skillsCache;
        await skillsData(true);
        if (skillsCache !== c) return; // another visit started meanwhile
        c.errors[name] = err;
        // The page may have been repainted during the sync: paint the block on screen.
        if (status.isConnected) paint();
        else detailChanged();
      });
      head.appendChild(b);
      status.appendChild(head);
      if (syncError) {
        const e = el("div", "sx-edit-error", T("set.mcp.skillsSyncFailed", { msg: syncError }));
        e.setAttribute("role", "alert");
        status.appendChild(e);
      }
      const names = Array.isArray(row.skills) ? row.skills : [];
      if (names.length) status.appendChild(el("div", "sx-meta", names.join(", ")));
    };
    paint();
    return box;
  }

  // ---- A2A peer page ----
  function paintA2a(host, name) {
    const p = entryOf("a2a", name) || {};
    const it = itemFor("a2a:" + name);
    const init = {
      name,
      url: str(p.url),
      description: str(p.description),
      squad: str(p.squad),
      session_name: str(p.session_name),
      headers: entries(p.headers),
    };
    const blk = keyed("peer", OS.ui.editBlock({
      fields: [
        { key: "name", label: T("set.conn.field.name"), value: init.name },
        { key: "url", label: T("set.conn.field.url"), value: init.url, placeholder: "http://peer-host:8091/" },
        { key: "description", label: T("common.description"), value: init.description, placeholder: T("set.a2a.optionalDescription") },
        { key: "squad", label: T("set.conn.field.squad"), value: init.squad, placeholder: T("set.a2a.squadPlaceholder") },
        { key: "session_name", label: T("set.a2a.sessionName"), value: init.session_name, placeholder: T("set.a2a.sessionPlaceholder") },
        { key: "headers", label: T("set.mcp.headers"), kind: "map", value: init.headers, hint: T("set.mcp.inputEmbedHint") },
      ],
      onSave: (v) => {
        if (!str(v.url).trim()) return Promise.resolve(invalid(T("set.conn.err.url")));
        return saveEntry("a2a", name, init, v, (ch) => {
          const e = {};
          for (const k of ["url", "description", "squad", "session_name"]) if (k in ch) e[k] = str(ch[k]).trim();
          if ("headers" in ch) e.headers = OS.ui.cleanMap(ch.headers);
          return e;
        });
      },
    }));
    const routing = el("div", "sx-conn-routing");
    routing.appendChild(OS.ui.toggleField({
      label: T("set.conn.createSession"),
      hint: T("set.conn.createSessionHint"),
      checked: p.create === true,
      onChange: (on) => changeEntry("a2a", name, (peer) => {
        if (on) peer.create = true;
        else delete peer.create;
      }),
    }));
    OS.ui.detailPage(host, {
      crumbs: crumbs([{ label: name }]),
      title: name,
      badges: it ? badgesFor(it) : [{ text: "A2A", tone: "neutral" }],
      description: it ? metaFor(it) : "",
      blocks: [{ title: T("set.conn.general"), el: blk }, { title: T("set.a2a.routing"), el: routing }],
      menu: entryMenu(it, "a2a", name),
    });
  }

  // ---- inputs pages ----
  // The input whose editor is open, by id (never by position: a delete,
  // here or elsewhere, would shift it onto another input). NEW_INPUT: a new one.
  const NEW_INPUT = "\u0000new";
  let openInput = null; // {kind, id}
  const isNewOpen = (kind) => !!openInput && openInput.kind === kind && openInput.id === NEW_INPUT;

  function inputEditor(kind, inputs, openId) {
    const index = openId === NEW_INPUT ? -1 : inputs.findIndex((x) => x && x.id === openId);
    const inp = index >= 0 ? inputs[index] || {} : {};
    const init = {
      id: str(inp.id),
      type: inp.type === "pickString" ? "pickString" : "promptString",
      description: str(inp.description),
      password: inp.password === true,
      options: strList(inp.options),
      default: str(inp.default),
    };
    const blk = OS.ui.editBlock({
      fields: [
        { key: "id", label: T("set.mcp.id"), value: init.id, placeholder: "api_token" },
        { key: "type", label: T("set.mcp.type"), kind: "select", value: init.type, options: [
          { value: "promptString", label: T("set.conn.inputType.prompt") },
          { value: "pickString", label: T("set.conn.inputType.pick") },
        ] },
        { key: "description", label: T("common.description"), value: init.description, placeholder: T("set.mcp.descPlaceholder") },
        { key: "password", label: T("set.mcp.treatAsPassword"), kind: "toggle", value: init.password,
          showIf: (x) => x.type !== "pickString" },
        { key: "options", label: T("set.conn.field.options"), kind: "list", value: init.options,
          showIf: (x) => x.type === "pickString" },
        { key: "default", label: T("set.mcp.defaultOptional"), value: init.default },
      ],
      onSave: async (v) => {
        const id = str(v.id).trim();
        if (!id) return invalid(T("set.mcp.idRequired"));
        // ${input:id} references match [A-Za-z0-9_.-] (internal/mcp/inputs.go).
        if (id !== init.id && /[^A-Za-z0-9_.-]/.test(id)) return invalid(T("set.conn.err.inputId"));
        if (inputs.some((x, i) => i !== index && x && x.id === id)) return invalid(T("set.mcp.idInUse", { id }));
        const ch = changedValues(init, v);
        const edit = {};
        if (index < 0 || "id" in ch) edit.id = id;
        if (index < 0 || "type" in ch) edit.type = v.type;
        if ("description" in ch) edit.description = str(v.description).trim();
        if ("password" in ch) edit.password = v.password ? true : undefined;
        if ("options" in ch) edit.options = OS.ui.cleanList(v.options);
        if ("default" in ch) edit.default = str(v.default);
        // On a type change, the other type's own field goes with it.
        if (index < 0 || "type" in ch) {
          if (v.type === "pickString") edit.password = undefined;
          else edit.options = undefined;
        }
        const oldId = init.id;
        const h = handleOf(kind);
        // Renaming an id breaks the ${input:old} references: confirm first.
        const confirm = index >= 0 && id !== oldId ? {
          title: T("set.conn.renameInputTitle"),
          message: T("set.conn.renameInputMsg", { from: oldId, to: id }),
          confirmText: T("common.rename"),
        } : undefined;
        const res = afterWrite(await h.save((d) => {
          const list = Array.isArray(d.inputs) ? d.inputs : [];
          if (list.some((x, i) => x && x.id === id && (index < 0 || x.id !== oldId))) {
            throw new Error(T("set.mcp.idInUse", { id }));
          }
          if (index < 0) list.push(M.applyMcpEdit({}, edit));
          else {
            const at = list.findIndex((x) => x && x.id === oldId);
            if (at < 0) throw gone(oldId);
            list[at] = M.applyMcpEdit(list[at], edit);
          }
          d.inputs = list;
        }, confirm ? { confirm } : undefined));
        if (res && res.ok) {
          // A new input closes its editor; a renamed one keeps it open under its new id.
          if (index < 0) setTimeout(() => { openInput = null; detailChanged(); }, 0);
          else if (id !== oldId && openInput && openInput.kind === kind && openInput.id === oldId) openInput = { kind, id };
        }
        return res;
      },
    });
    return keyed("input:" + (index < 0 ? "new" : init.id), blk);
  }

  async function removeInput(kind, id) {
    afterWrite(await handleOf(kind).save((d) => {
      const list = Array.isArray(d.inputs) ? d.inputs.filter((x) => !(x && x.id === id)) : [];
      if (list.length) d.inputs = list;
      else delete d.inputs;
    }, { confirm: {
      title: T("set.conn.deleteInputTitle"),
      message: T("set.conn.deleteInputMsg", { id }),
      confirmText: T("set.conn.delete"),
      danger: true,
    } }));
  }

  function paintInputs(host, kind) {
    const d = handleOf(kind).doc() || {};
    const inputs = Array.isArray(d.inputs) ? d.inputs : [];
    if (!openInput || openInput.kind !== kind) openInput = null;
    // The open input is gone (deleted here or elsewhere): close its editor.
    if (openInput && openInput.id !== NEW_INPUT && !inputs.some((x) => x && x.id === openInput.id)) openInput = null;
    const list = el("div", "sx-conn-inputs");
    inputs.forEach((inp) => {
      const id = str(inp && inp.id);
      const typeLabel = inp && inp.type === "pickString" ? T("set.conn.inputType.pick") : T("set.conn.inputType.prompt");
      const isOpen = () => !!openInput && openInput.kind === kind && openInput.id === id;
      const toggle = async () => {
        // Switching editors drops the open one: ask first when it has edits.
        if (!(await OS.ui.confirmLeave())) return;
        openInput = isOpen() ? null : { kind, id };
        detailChanged();
      };
      list.appendChild(OS.ui.rowEl({
        name: id || "(no id)",
        badges: inp && inp.password ? [{ text: T("set.conn.secret"), tone: "neutral" }] : [],
        meta: [typeLabel, str(inp && inp.description)].filter(Boolean).join(" · "),
        menu: [
          { label: T("common.edit"), onClick: toggle },
          { label: T("set.conn.delete"), danger: true, onClick: () => removeInput(kind, id) },
        ],
        onOpen: toggle,
      }));
      if (isOpen()) list.appendChild(inputEditor(kind, inputs, id));
    });
    if (!inputs.length && !isNewOpen(kind)) {
      list.appendChild(el("p", "settings-hint", kind === "a2a" ? T("set.a2a.noInputs") : T("set.mcp.noInputs")));
    }
    if (isNewOpen(kind)) {
      list.appendChild(inputEditor(kind, inputs, NEW_INPUT));
      const close = el("button", "btn-small", T("set.conn.closeNewInput"));
      close.type = "button";
      close.addEventListener("click", async () => {
        if (!(await OS.ui.confirmLeave())) return;
        openInput = null;
        detailChanged();
      });
      list.appendChild(close);
    }
    const add = el("button", "btn-small sx-conn-add", T("set.conn.addInput"));
    add.type = "button";
    add.addEventListener("click", async () => {
      if (!(await OS.ui.confirmLeave())) return;
      openInput = { kind, id: NEW_INPUT };
      detailChanged();
    });
    if (!isNewOpen(kind)) list.appendChild(add);
    const title = kind === "a2a" ? T("set.conn.a2aInputs") : T("set.conn.mcpInputs");
    OS.ui.detailPage(host, {
      crumbs: crumbs([{ label: title }]),
      title,
      description: T("set.conn.inputsHint"),
      blocks: [{ el: list }],
    });
  }

  // ---- JSON pages ----
  function paintJson(host, kind, name) {
    const what = kind === "a2a" ? "A2A" : "MCP";
    const d = handleOf(kind).doc();
    const value = name ? entryOf(kind, name) : (d == null ? {} : d);
    const text = JSON.stringify(value === undefined ? {} : value, null, 2);
    // base: the text the block started from. When the doc changes under
    // unsaved text (a reload, another write), stale is set: Save then replaces
    // that newer version with the text, so it asks first.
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
        const key = keyOf(kind);
        // A change of an env/headers value or an OAuth client secret asks
        // first, as the Models JSON page does for keys and base URLs.
        const before = handleOf(kind).doc() || {};
        const after = name
          ? Object.assign({}, before, { [key]: Object.assign({}, before[key], { [name]: parsed }) })
          : parsed;
        const opts = M.credentialsChanged(before, after) ? {
          confirm: {
            title: T("set.conn.credJsonTitle"),
            message: T("set.conn.credJsonMsg"),
            confirmText: T("common.save"),
            cancelText: T("common.cancel"),
          },
        } : undefined;
        const res = await handleOf(kind).save((doc) => {
          if (name) {
            if (!hasOwn(doc[key], name)) throw gone(name);
            doc[key][name] = parsed;
          } else {
            for (const k of Object.keys(doc)) delete doc[k];
            Object.assign(doc, parsed);
          }
        }, opts);
        // The saved text is the new base (before the repaint compares it).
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
    blk.sxJsonState = state;
    const notice = el("div", "sx-conn-stale");
    notice.setAttribute("role", "status");
    notice.hidden = true;
    notice.appendChild(el("span", null, T("set.conn.jsonStale")));
    const reloadBtn = el("button", "btn-small", T("set.conn.jsonReloadText"));
    reloadBtn.type = "button";
    reloadBtn.addEventListener("click", () => {
      // Drop the unsaved text, then show the current version.
      if (typeof blk.sxReset === "function") blk.sxReset();
      if (detail && onDetail()) paintDetail(detail.host, detail.route);
    });
    notice.appendChild(reloadBtn);
    blk.insertBefore(notice, blk.firstChild);
    blk.sxKeptOver = (fresh) => {
      const f = fresh.sxJsonState;
      if (!f) return;
      state.stale = f.base !== state.base;
      notice.hidden = !state.stale;
    };
    const title = name ? name : (kind === "a2a" ? T("set.conn.jsonA2a") : T("set.conn.jsonMcp"));
    const trail = name
      ? [{ label: name, onClick: () => go({ section: "connectors", item: kind + ":" + name }) }, { label: "JSON" }]
      : [{ label: title }];
    OS.ui.detailPage(host, {
      crumbs: crumbs(trail),
      title: name ? name + " · JSON" : title,
      badges: [{ text: what, tone: "neutral" }],
      description: T("set.conn.jsonHint"),
      blocks: [{ el: keyed("json", blk) }],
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
