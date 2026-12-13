// The Models page of the Settings dialog: providers and models in one list
// (Providers / Models tabs), the section actions (add a provider or a model,
// General, edit as JSON), the provider page (provider:<name>), the model page
// (model:<name>), the General page (general) and the JSON pages (json:models,
// json:models:<model>).
// Writes go through the section store (OS.store.default): selects and toggles
// with change(), edit blocks and menus with save(). The store's afterWrite
// hook arms the restart banner when the embedder changes.
// Loaded after settings/shell.js and settings/models-model.js.
(function () {
  "use strict";

  const OS = (window.OmnisSettings = window.OmnisSettings || {});
  const M = OS.modelsModel;
  const T = (key, vars) => (typeof tr === "function" ? tr(key, vars) : key);
  const store = () => OS.store.default;
  const handle = () => store().section("models");
  const agentH = () => store().section("agent");
  const go = (route) => OS.shell && OS.shell.go(route);

  const KINDS = ["anthropic", "openai", "openai_compat", "gemini"];

  const svg = (inner) => `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${inner}</svg>`;
  const ICONS = {
    provider: svg(`<rect x="3" y="4" width="18" height="7" rx="1.5"/><rect x="3" y="13" width="18" height="7" rx="1.5"/><path d="M7 7.5h.01"/><path d="M7 16.5h.01"/>`),
    model: svg(`<path d="M12 2l8 4.5v9L12 20l-8-4.5v-9z"/><path d="M12 11l8-4.5"/><path d="M12 11v9"/><path d="M12 11L4 6.5"/>`),
  };
  const EYE = `<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M1 12s4-8 11-8 11 8 11 8-4 8-11 8-11-8-11-8z"/><circle cx="12" cy="12" r="3"/></svg>`;

  function el(tag, cls, text) {
    const e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text != null) e.textContent = text;
    return e;
  }

  const str = (v) => (v == null ? "" : String(v));
  const lc = (v) => str(v).trim().toLowerCase();
  const isObj = (v) => !!v && typeof v === "object" && !Array.isArray(v);
  const asArr = (v) => (Array.isArray(v) ? v : []);
  const invalid = (message) => ({ ok: false, reason: "invalid", message });
  const gone = (name) => new Error(T("set.models.err.gone", { name }));
  const hasOwn = (o, k) => Object.prototype.hasOwnProperty.call(o, k);

  // ---- the tab, remembered for the browser session ----
  const TAB_KEY = "agent_settings_models_tab";
  let tabMem = "providers";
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
  const forceLoad = (h) => h.load({ force: true }).then(() => null, (e) => {
    if (h.etag()) return null;
    return (e && e.message) || String(e);
  });

  // error: the models doc failed to load. agents: the agent section's agents
  // (read only, for "used by"). health: the last provider probe (undefined
  // while it runs).
  const src = { error: null, agents: [], health: undefined };

  // fetchAll reloads both docs (each visit starts with one) and starts the
  // health probe, which may take 12 s per unreachable provider: onHealth runs
  // when it answers.
  // isCurrent() tells whether the visit that started the probe is still the
  // current one: an older visit's answer must not overwrite a newer one's.
  async function fetchAll(isCurrent, onHealth) {
    getJSON("/api/providers/health").then((h) => {
      if (!isCurrent()) return;
      src.health = h;
      if (onHealth) onHealth();
    }).catch(() => { /* a repaint error must not surface as an unhandled rejection */ });
    const [err] = await Promise.all([forceLoad(handle()), forceLoad(agentH())]);
    src.error = err;
    const ad = agentH().doc();
    src.agents = ad && Array.isArray(ad.agents) ? ad.agents : [];
  }

  const docOf = () => (src.error ? null : handle().doc()) || {};
  // keyOf finds the doc's own key for a name (catalogue lookups ignore case).
  function keyOf(map, name) {
    if (!isObj(map)) return null;
    if (hasOwn(map, name)) return name;
    return Object.keys(map).find((k) => lc(k) === lc(name)) || null;
  }
  const providerOf = (name) => { const d = docOf(); const k = keyOf(d.providers, name); return k ? d.providers[k] : null; };
  const modelOf = (name) => { const d = docOf(); const k = keyOf(d.models, name); return k ? d.models[k] : null; };
  const providerList = () => M.providerItems({ doc: docOf(), health: src.health });
  const modelList = () => M.modelItems({ doc: docOf(), agents: src.agents, health: src.health });
  const healthOf = (ref) => asArr(src.health && src.health.providers).find((p) => p && lc(p.ref) === lc(ref));
  const chatModels = () => { const m = docOf().models; return isObj(m) ? Object.keys(m).filter((k) => isObj(m[k]) && !m[k].embedding).sort() : []; };
  const embedModels = () => { const m = docOf().models; return isObj(m) ? Object.keys(m).filter((k) => isObj(m[k]) && m[k].embedding).sort() : []; };

  // ---- the page on screen ----
  // view: {kind: "list"|"provider"|"general"|"json"|"model", host, name, loading}
  let view = null;
  let renderSeq = 0;
  const onView = (v) => !!v && view === v && v.host.isConnected && !v.loading;
  let subscribed = false;
  function subscribe() {
    if (subscribed) return;
    subscribed = true;
    handle().onChange(() => changed());
  }

  // changed repaints the page once an edit block that saved has taken its new
  // values (a turn later). A page whose item is gone goes back to the list.
  function changed() {
    const v = view;
    if (!onView(v)) return;
    setTimeout(() => {
      if (!onView(v)) return;
      if (v.kind === "list") { paintList(v.host); return; }
      if (v.kind === "json") { jsonChanged(v); return; }
      if (v.kind === "provider" && !providerOf(v.name)) { go({ section: "models" }); return; }
      if (v.kind === "model" && !modelOf(v.name)) { go({ section: "models" }); return; }
      paintKeeping(v.host, () => paintView(v));
    }, 0);
  }
  // A refused write fires no onChange (a declined confirm): repaint from the doc.
  const afterWrite = (res) => { if (!res || !res.ok) changed(); return res; };

  const isDirtyBlock = (b) => {
    const a = b.querySelector(":scope > .sx-edit-actions");
    return !!a && !a.hidden;
  };
  const keyed = (key, blk) => { blk.dataset.blockKey = key; return blk; };
  // paintKeeping rebuilds a page, keeping the edit blocks with unsaved edits
  // and the scroll position.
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

  // changedValues keeps the fields whose value differs from the one shown.
  function changedValues(init, v) {
    const out = {};
    for (const k of Object.keys(v)) if (OS.store.diffDoc(init[k], v[k])) out[k] = v[k];
    return out;
  }

  // setTop writes a top-level ref: a value sets it; clearing a key the doc
  // holds sends "" (a lower layer's value must not come back), else deletes it.
  function setTop(d, key, value) {
    if (value) d[key] = value;
    else if (str(d[key]) !== "") d[key] = "";
    else delete d[key];
  }

  // ---- writes ----
  function copyName(name, taken) {
    let n = name + "-copy";
    let i = 2;
    while (taken.has(lc(n))) n = name + "-copy-" + i++;
    return n;
  }

  async function duplicate(kind, name) {
    const coll = kind === "provider" ? "providers" : "models";
    let copy = "";
    const res = afterWrite(await handle().save((d) => {
      const k = keyOf(d[coll], name);
      if (!k) throw gone(name);
      copy = copyName(k, new Set(Object.keys(d[coll]).map(lc)));
      d[coll][copy] = JSON.parse(JSON.stringify(d[coll][k]));
    }));
    if (res && res.ok && copy) go({ section: "models", item: kind + ":" + copy });
  }

  async function deleteItem(kind, name) {
    const refs = M.referencers(docOf(), src.agents, name, kind);
    const coll = kind === "provider" ? "providers" : "models";
    const P = kind === "provider" ? "Provider" : "Model";
    const confirm = {
      title: T("set.models.delete" + P + "Title"),
      // A provider is only deletable with no model naming it (deleteProviderEntry).
      message: refs.length && kind === "model"
        ? T("set.models.deleteModelRefs", { name, refs: refs.join(", ") })
        : T("set.models.delete" + P + "Msg", { name }),
      confirmText: T("set.models.delete"),
      cancelText: T("common.cancel"),
      danger: true,
    };
    // A detail page whose item is gone goes back to the list (changed()).
    afterWrite(await handle().save((d) => {
      const k = keyOf(d[coll], name);
      if (!k) throw gone(name);
      delete d[coll][k];
    }, { confirm }));
  }

  // The menu entry deleting a provider: disabled while a model's provider_ref
  // names it (the configuration would no longer resolve; the server refuses).
  function deleteProviderEntry(name) {
    const users = M.referencers(docOf(), src.agents, name, "provider");
    if (users.length) {
      return { label: T("set.models.delete"), danger: true, disabled: true, tip: T("set.models.deleteProviderBlocked", { models: users.join(", ") }) };
    }
    return { label: T("set.models.delete"), danger: true, onClick: () => deleteItem("provider", name) };
  }

  // The menu entry deleting a model: disabled while an agent names it.
  function deleteModelEntry(name) {
    const users = M.agentReferencers(src.agents, name);
    if (users.length) {
      return { label: T("set.models.delete"), danger: true, disabled: true, tip: T("set.models.deleteBlocked", { agents: users.join(", ") }) };
    }
    return { label: T("set.models.delete"), danger: true, onClick: () => deleteItem("model", name) };
  }

  const changeProvider = (name, values) => handle().change((d) => {
    const k = keyOf(d.providers, name);
    if (!k) throw gone(name);
    d.providers[k] = M.applyProviderEdit(d.providers[k], values);
  }).then(afterWrite);

  // Probe a provider: {ref} alone tests the saved values; typed values override.
  async function testProvider(body) {
    try {
      const r = await apiFetch("/api/providers/test", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body),
      });
      let j = {};
      try { j = await r.json(); } catch (_) { /* no body */ }
      if (r.ok && j.ok) return { ok: true, count: Number(j.model_count) || 0 };
      return { ok: false, error: j.error || r.statusText || "HTTP " + r.status };
    } catch (e) {
      return { ok: false, error: (e && e.message) || String(e) };
    }
  }

  async function testFromRow(name) {
    OS.ui.toast(T("set.models.testing", { name }));
    const r = await testProvider({ ref: name });
    OS.ui.toast(r.ok ? T("set.models.reachable", { name, count: r.count }) : T("set.models.testFailed", { name, error: r.error }));
  }

  // ---- rows ----
  function providerMeta(name) {
    const p = providerOf(name) || {};
    let host = T("set.models.defaultEndpoint");
    if (p.base_url) {
      try { host = new URL(p.base_url).host || str(p.base_url); } catch (_) { host = str(p.base_url); }
    }
    return [p.kind || "?", host, T(p.api_key ? "set.models.keySet" : "set.models.noKey")].join(" · ");
  }

  function providerBadges(it) {
    const p = providerOf(it.name) || {};
    const out = [{ text: p.kind || "?", tone: "neutral" }];
    if (it.reason === "unreachable") out.push({ text: T("set.models.badge.unreachable"), tone: "error" });
    return out;
  }

  const isOverride = (name) => { const d = docOf(); return !!d.override_model_enabled && lc(d.override_model_ref) === lc(name); };
  function modelBadges(it) {
    const m = modelOf(it.name) || {};
    const out = [];
    if (m.embedding) out.push({ text: T("set.models.badge.embedding"), tone: "info" });
    if (m.vision === true) out.push({ text: T("set.models.badge.vision"), tone: "neutral" });
    if (isOverride(it.name)) out.push({ text: T("set.models.badge.override"), tone: "warn" });
    return out;
  }
  const modelMeta = (it) => [it.meta].concat(asArr(it.usedBy).length ? [T("set.models.usedBy", { names: it.usedBy.join(", ") })] : []).join(" · ");

  function renderRow(it) {
    const open = () => go({ section: "models", item: it.id });
    if (it.kind === "provider") {
      const meta = [providerMeta(it.name)].concat(it.error ? [it.error] : []).join(" · ");
      return OS.ui.rowEl({
        icon: ICONS.provider,
        name: it.name,
        badges: providerBadges(it),
        meta,
        action: { label: T("set.models.test"), onClick: () => testFromRow(it.name) },
        menu: [
          { label: T("set.models.open"), onClick: open },
          { label: T("set.models.duplicate"), onClick: () => duplicate("provider", it.name) },
          deleteProviderEntry(it.name),
        ],
        onOpen: open,
      });
    }
    return OS.ui.rowEl({
      icon: ICONS.model,
      name: it.name,
      badges: modelBadges(it),
      meta: modelMeta(it),
      menu: [
        { label: T("set.models.open"), onClick: open },
        { label: T("set.models.duplicate"), onClick: () => duplicate("model", it.name) },
        deleteModelEntry(it.name),
      ],
      onOpen: open,
    });
  }

  // ---- dialogs ----
  // formDialog builds a small form in the app's modal shell. fields:
  // [{key, label, kind: "text"|"select", options, value, placeholder}].
  // validate(values) returns an error text or "". Resolves the values, or null.
  function formDialog(o) {
    return new Promise((resolve) => {
      const overlay = uiModalShell(o.title);
      const body = overlay.querySelector(".user-cmd-modal-body");
      const ok = overlay.querySelector(".ui-modal-ok");
      ok.textContent = o.okLabel;
      overlay.querySelector(".ui-modal-cancel").textContent = T("common.cancel");
      const ctl = {};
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
        } else {
          input = el("input");
          input.type = "text";
          input.autocomplete = "off";
          input.spellcheck = false;
        }
        if (f.placeholder) input.placeholder = f.placeholder;
        if (f.value != null) input.value = f.value;
        w.appendChild(input);
        body.appendChild(w);
        ctl[f.key] = input;
      }
      const err = el("div", "sx-dialog-error");
      err.setAttribute("role", "alert");
      err.hidden = true;
      body.appendChild(err);
      for (const k of Object.keys(ctl)) ctl[k].addEventListener("input", () => { err.hidden = true; });
      const values = () => {
        const v = {};
        for (const k of Object.keys(ctl)) v[k] = ctl[k].value;
        return v;
      };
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
        if (msg) { err.textContent = msg; err.hidden = false; return; }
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

  const NAME_RE = /^[a-z0-9][a-z0-9._-]*$/;
  function nameError(name, map) {
    if (!name) return T("set.models.err.name");
    if (!NAME_RE.test(name)) return T("set.models.err.badName");
    if (keyOf(map, name)) return T("set.models.err.nameTaken", { name });
    return "";
  }

  async function ensureLoaded() {
    try { await handle().load(); return true; } catch (e) {
      OS.ui.toast(T("set.store.error", { error: (e && e.message) || String(e) }));
      return false;
    }
  }

  async function addProvider() {
    if (!(await ensureLoaded())) return;
    const v = await formDialog({
      title: T("set.models.addProviderTitle"),
      okLabel: T("set.models.add"),
      fields: [
        { key: "name", label: T("set.models.field.name"), placeholder: "my-provider" },
        { key: "kind", label: T("set.models.field.kind"), kind: "select", value: "openai_compat",
          options: KINDS.map((k) => ({ value: k, label: k })) },
      ],
      validate: (x) => nameError(lc(x.name), handle().doc() && handle().doc().providers),
    });
    if (!v) return;
    const name = lc(v.name);
    const res = afterWrite(await handle().save((d) => {
      if (!isObj(d.providers)) d.providers = {};
      if (keyOf(d.providers, name)) throw new Error(T("set.models.err.nameTaken", { name }));
      d.providers[name] = M.newProvider(v.kind);
    }));
    if (res && res.ok) go({ section: "models", item: "provider:" + name });
  }

  async function addModel() {
    if (!(await ensureLoaded())) return;
    const d0 = handle().doc() || {};
    const provs = isObj(d0.providers) ? Object.keys(d0.providers) : [];
    if (!provs.length) { OS.ui.toast(T("set.models.err.noProvider")); return; }
    const v = await formDialog({
      title: T("set.models.addModelTitle"),
      okLabel: T("set.models.add"),
      fields: [
        { key: "name", label: T("set.models.field.name"), placeholder: T("set.models.namePlaceholder") },
        { key: "provider", label: T("set.models.field.provider"), kind: "select", value: provs[0],
          options: provs.map((p) => ({ value: p, label: p })) },
        { key: "model", label: T("set.models.field.modelId"), placeholder: "gpt-4o-mini" },
      ],
      validate: (x) => {
        const e = nameError(lc(x.name), handle().doc() && handle().doc().models);
        if (e) return e;
        if (!x.model.trim()) return T("set.models.err.modelId");
        return "";
      },
    });
    if (!v) return;
    const name = lc(v.name);
    const res = afterWrite(await handle().save((d) => {
      if (!isObj(d.models)) d.models = {};
      if (keyOf(d.models, name)) throw new Error(T("set.models.err.nameTaken", { name }));
      d.models[name] = M.newModel(v.provider, v.model.trim());
    }));
    if (res && res.ok) go({ section: "models", item: "model:" + name });
  }

  function sectionMenu() {
    return [
      { label: T("set.models.general"), onClick: () => go({ section: "models", item: "general" }) },
      { label: T("set.models.editJson"), onClick: () => go({ section: "models", item: "json:models" }) },
    ];
  }

  // ---- list page ----
  let filterText = "";
  function paintList(host) {
    const tab = getTab() === "models" ? "models" : "providers";
    const shown = tab === "models" ? modelList() : providerList();
    OS.ui.renderListPage(host, {
      filterPlaceholder: T("set.models.filter"),
      tabs: [
        { id: "providers", label: T("set.models.tab.providers") },
        { id: "models", label: T("set.models.tab.models") },
      ],
      activeTab: tab,
      onTab: (id) => { setTab(id); paintList(host); },
      groups: OS.ui.groupItems(shown, (it) => it.state),
      renderRow,
      sectionMenu: sectionMenu(),
      primaryActions: tab === "models"
        ? [{ label: T("set.models.addModel"), onClick: addModel }]
        : [{ label: T("set.models.addProvider"), onClick: addProvider }],
      emptyState: { text: tab === "models" ? T("set.models.emptyModels") : T("set.models.emptyProviders") },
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
    const groups = page.querySelector(".sx-groups");
    const addNote = (text) => page.insertBefore(el("p", "settings-hint sx-conn-note", text), groups);
    if (src.error) addNote(T("set.models.loadFailed", { error: src.error }));
    else if (src.health === undefined) addNote(T("set.models.checking"));
  }

  // enter starts a visit of a page: a fresh view, the docs reloaded, then the
  // first paint; the health probe repaints when it answers (same view only).
  async function enter(host, kind, name, firstPaint) {
    const seq = ++renderSeq;
    const v = { kind, host, name, loading: true };
    view = v;
    subscribe();
    host.innerHTML = "";
    host.appendChild(el("div", "sx-meta", T("set.overview.loading")));
    src.health = undefined;
    await fetchAll(() => seq === renderSeq, changed);
    v.loading = false;
    if (seq !== renderSeq || !host.isConnected || view !== v) return;
    firstPaint(v);
  }

  function renderList(host) {
    filterText = ""; // a new visit starts unfiltered
    return enter(host, "list", "", (v) => paintList(v.host));
  }

  // ---- detail pages ----
  const crumbs = (extra) => [{ label: T("settings.nav.models"), onClick: () => go({ section: "models" }) }].concat(extra);

  function paintView(v) {
    if (v.kind === "provider") paintProvider(v.host, v.name);
    else if (v.kind === "general") paintGeneral(v.host);
    else if (v.kind === "model") paintModel(v.host, v.name);
  }

  function loadFailedPage(host, title) {
    OS.ui.detailPage(host, { crumbs: crumbs([{ label: title }]), title, description: T("set.models.loadFailed", { error: src.error }) });
  }

  // Turns a block's text input into a secret field: password type and a
  // show/hide button.
  function secretize(input) {
    input.type = "password";
    input.autocomplete = "off";
    input.spellcheck = false;
    const row = el("div", "sx-secret-row");
    input.replaceWith(row);
    row.appendChild(input);
    const eye = el("button", "sx-action sx-secret-eye");
    eye.type = "button";
    eye.setAttribute("aria-label", T("set.env.showHide"));
    eye.setAttribute("data-tip", T("set.env.showHide"));
    eye.innerHTML = EYE;
    eye.addEventListener("click", () => { input.type = input.type === "password" ? "text" : "password"; });
    row.appendChild(eye);
  }

  function providerMenu(name) {
    return [
      { label: T("set.models.duplicate"), onClick: () => duplicate("provider", name) },
      { label: T("set.models.editJson"), onClick: () => go({ section: "models", item: "json:models" }) },
      deleteProviderEntry(name),
    ];
  }

  function paintProvider(host, name) {
    const p = providerOf(name);
    if (!p) return;
    const general = el("div", "sx-agent-general");
    const kind = str(p.kind);
    general.appendChild(OS.ui.selectField({
      label: T("set.models.field.kind"),
      value: kind,
      options: (KINDS.includes(kind) || !kind ? KINDS : KINDS.concat([kind])).map((k) => ({ value: k, label: k }))
        .concat(kind ? [] : [{ value: "", label: "—" }]),
      onChange: (val) => changeProvider(name, { kind: val }),
    }));

    const init = { base_url: str(p.base_url), api_key: str(p.api_key) };
    const conn = keyed("connection", OS.ui.editBlock({
      fields: [
        { key: "base_url", label: "base_url", value: init.base_url, placeholder: "https://…", hint: T("set.models.envHint") },
        { key: "api_key", label: "api_key", value: init.api_key, placeholder: "OPENAI_API_KEY" },
      ],
      onSave: async (v) => {
        const ch = changedValues(init, v);
        const edit = {};
        for (const k of Object.keys(ch)) edit[k] = str(ch[k]).trim();
        return afterWrite(await handle().save((d) => {
          const k = keyOf(d.providers, name);
          if (!k) throw gone(name);
          d.providers[k] = M.applyProviderEdit(d.providers[k], edit);
        }, {
          confirm: {
            title: T("set.models.credConfirmTitle"),
            message: T("set.models.credConfirmMsg", { name }),
            confirmText: T("common.save"),
            cancelText: T("common.cancel"),
          },
        }));
      },
    }));
    const inputs = conn.querySelectorAll("input");
    const urlIn = inputs[0];
    const keyIn = inputs[1];
    secretize(keyIn);

    // Test connection probes the edited, unsaved values; blank fields fall
    // back to the saved provider (server side).
    const testRow = el("div", "sx-instr-bar");
    const testBtn = el("button", "sx-action", T("set.models.testConn"));
    testBtn.type = "button";
    const status = el("div", "sx-test-status");
    status.setAttribute("role", "status");
    testBtn.addEventListener("click", async () => {
      testBtn.disabled = true;
      status.className = "sx-test-status";
      status.textContent = T("set.models.testing", { name });
      const cur = providerOf(name) || p;
      const r = await testProvider({ ref: name, kind: str(cur.kind), base_url: urlIn.value.trim(), api_key: keyIn.value.trim() });
      testBtn.disabled = false;
      status.className = "sx-test-status " + (r.ok ? "is-ok" : "is-fail");
      status.textContent = r.ok ? T("set.models.testOk", { count: r.count }) : T("set.models.testFail", { error: r.error });
    });
    testRow.appendChild(testBtn);
    conn.appendChild(testRow);
    conn.appendChild(status);

    const users = Object.keys(isObj(docOf().models) ? docOf().models : {})
      .filter((m) => lc(docOf().models[m] && docOf().models[m].provider_ref) === lc(name)).sort();
    const used = el("div", "sx-models-used");
    if (!users.length) used.appendChild(el("p", "settings-hint sx-conn-line", T("set.models.noUsers")));
    for (const m of users) {
      const b = el("button", "sx-chip sx-models-link", m);
      b.type = "button";
      b.addEventListener("click", () => go({ section: "models", item: "model:" + m }));
      used.appendChild(b);
    }

    const h = healthOf(name);
    const badges = [{ text: kind || "?", tone: "neutral" }];
    let description = "";
    if (h && h.ok === false) {
      badges.push({ text: T("set.models.badge.unreachable"), tone: "error" });
      description = T("set.models.unreachable", { error: h.error || "" });
    } else if (src.health === undefined) description = T("set.models.checking");
    const page = OS.ui.detailPage(host, {
      crumbs: crumbs([{ label: name }]),
      title: name,
      badges,
      description,
      blocks: [
        { title: T("set.models.block.general"), el: general },
        { title: T("set.models.block.connection"), el: conn },
        { title: T("set.models.block.usedBy"), el: used },
      ],
      menu: providerMenu(name),
    });
    if (h && h.ok === false) {
      const d = page.querySelector(".sx-detail-desc");
      if (d) d.classList.add("is-error");
    }
  }

  // ---- General page ----
  function refSelect(o) {
    const known = o.models;
    const cur = str(o.value);
    const match = known.find((k) => lc(k) === lc(cur));
    const opts = [{ value: "", label: o.empty }].concat(known.map((k) => ({ value: k, label: k })));
    if (cur && !match) opts.push({ value: cur, label: cur });
    const f = OS.ui.selectField({ label: o.label, hint: o.hint, value: match || cur, options: opts, onChange: o.onChange });
    return f;
  }

  const changeTop = (key, value) => handle().change((d) => setTop(d, key, value)).then(afterWrite);

  function paintGeneral(host) {
    const d = docOf();
    const chats = chatModels();
    const embeds = embedModels();

    const override = el("div", "sx-agent-general");
    const enabled = !!d.override_model_enabled;
    const pick = refSelect({
      label: T("set.models.overrideModel"),
      value: d.override_model_ref,
      models: chats,
      empty: T(chats.length ? "set.models.overridePick" : "set.models.overrideNoModels"),
      onChange: (v) => changeTop("override_model_ref", v),
    });
    pick.hidden = !enabled;
    override.appendChild(OS.ui.toggleField({
      label: T("set.models.overrideEnable"),
      hint: T("set.models.overrideDesc"),
      checked: enabled,
      onChange: (on) => {
        pick.hidden = !on;
        handle().change((doc) => { doc.override_model_enabled = on; }).then(afterWrite);
      },
    }));
    override.appendChild(pick);

    const roles = el("div", "sx-agent-general");
    roles.appendChild(refSelect({
      label: T("set.models.evalModel"),
      hint: T("set.models.evalDesc"),
      value: d.eval_model_ref,
      models: chats,
      empty: T("set.models.evalDefault"),
      onChange: (v) => changeTop("eval_model_ref", v),
    }));
    roles.appendChild(refSelect({
      label: T("set.models.embedModel"),
      hint: T("set.models.embedDesc"),
      value: d.embed_model_ref,
      models: embeds,
      empty: T(embeds.length ? "set.models.embedNone" : "set.models.noEmbedModels"),
      onChange: (v) => changeTop("embed_model_ref", v),
    }));

    const map = isObj(d.claude_model_map) ? d.claude_model_map : {};
    const init = { claude_model_map: Object.keys(map).map((k) => [k, str(map[k])]) };
    const aliases = keyed("claude-map", OS.ui.editBlock({
      fields: [{ key: "claude_model_map", label: T("set.models.claudeMap"), kind: "map", value: init.claude_model_map,
        hint: T("set.models.claudeMapHint") }],
      onSave: async (v) => {
        const next = OS.ui.cleanMap(v.claude_model_map);
        const names = isObj(docOf().models) ? Object.keys(docOf().models) : [];
        for (const alias of Object.keys(next || {})) {
          const target = str(next[alias]).trim();
          const k = names.find((n) => lc(n) === lc(target));
          if (!k) return invalid(T("set.models.err.claudeMap", { alias, model: target }));
          next[alias] = k;
        }
        return afterWrite(await handle().save((doc) => {
          if (next) doc.claude_model_map = next;
          else if (isObj(doc.claude_model_map) && Object.keys(doc.claude_model_map).length) doc.claude_model_map = {};
          else delete doc.claude_model_map;
        }));
      },
    }));

    OS.ui.detailPage(host, {
      crumbs: crumbs([{ label: T("set.models.general") }]),
      title: T("set.models.general"),
      description: T("set.models.generalDesc"),
      blocks: [
        { title: T("set.models.block.override"), el: override },
        { title: T("set.models.block.roles"), el: roles },
        { title: T("set.models.block.aliases"), el: aliases },
      ],
    });
  }

  // ---- model page ----
  // The kind of a model's provider: the model's inline provider, else its
  // provider_ref's kind (read from the doc given, the store's draft in writes).
  function modelKind(d, m) {
    if (!m) return "";
    if (m.provider) return str(m.provider);
    const pk = keyOf(d && d.providers, m.provider_ref);
    return pk ? str(d.providers[pk].kind) : "";
  }

  const isEmptyField = (v) => v == null || v === "" || v === 0 || v === false;

  // The mutation applying values to a model through applyModelEdit. A key of
  // `ifEmpty` is only set when the model holds no value for it (prefills).
  function modelMutation(name, values, ifEmpty) {
    return (d) => {
      const k = keyOf(d.models, name);
      if (!k) throw gone(name);
      const m = d.models[k];
      const vals = Object.assign({}, values);
      for (const key of Object.keys(ifEmpty || {})) {
        if (isEmptyField(m[key])) vals[key] = ifEmpty[key];
      }
      d.models[k] = M.applyModelEdit(m, vals, modelKind(d, m));
    };
  }
  const changeModel = (name, values) => handle().change(modelMutation(name, values)).then(afterWrite);

  // The body of a List / Detect call: the provider_ref (its key stays on the
  // server), else a model's inline provider settings. Always a POST body.
  function providerBody(m) {
    const ref = str(m.provider_ref).trim();
    if (ref) return { provider_ref: ref };
    const provider = str(m.provider).trim();
    if (!provider) return null;
    const b = { provider };
    if (m.api_key) b.api_key = m.api_key;
    if (m.base_url) b.base_url = m.base_url;
    return b;
  }

  async function postJSON(path, body) {
    try {
      const r = await apiFetch(path, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body),
      });
      let j = {};
      try { j = await r.json(); } catch (_) { /* no body */ }
      if (!r.ok) return { ok: false, error: j.error || r.statusText || "HTTP " + r.status };
      return { ok: true, body: j };
    } catch (e) {
      return { ok: false, error: (e && e.message) || String(e) };
    }
  }

  // numberInputs turns an edit block's text inputs (in field order) into
  // number inputs; a field's tip goes on its wrapper.
  function numberInputs(blk, fields) {
    const inputs = blk.querySelectorAll(".sx-field > input.sx-input");
    fields.forEach((f, i) => {
      const input = inputs[i];
      if (!input) return;
      input.type = "number";
      input.min = "0";
      input.step = f.int ? "1" : "any";
      input.inputMode = f.int ? "numeric" : "decimal";
      if (f.tip) input.closest(".sx-field").setAttribute("data-tip", f.tip);
    });
    return inputs;
  }

  // parseNumber reads a number field: "" is undefined (cleared), else a
  // number of 0 or more (whole when int). Returns {value} or {error}.
  function parseNumber(key, raw, int) {
    const t = str(raw).trim();
    if (!t) return { value: undefined };
    const n = Number(t);
    if (!Number.isFinite(n) || n < 0) return { error: T("set.models.err.number", { key }) };
    if (int && !Number.isInteger(n)) return { error: T("set.models.err.integer", { key }) };
    return { value: n };
  }

  const numText = (v, zeroIsEmpty) => (v == null || v === "" || (zeroIsEmpty && v === 0) ? "" : String(v));
  const statusLine = () => { const s = el("div", "sx-test-status"); s.setAttribute("role", "status"); return s; };
  const setStatus = (s, cls, text) => { s.className = "sx-test-status" + (cls ? " " + cls : ""); s.textContent = text; };

  // A model's own connection settings, which override its provider_ref's.
  const INLINE_CONN_KEYS = ["provider", "base_url", "api_key"];

  // badNumberInput names the first number input the browser could not parse
  // (its value then reads "", which would otherwise save as cleared).
  function badNumberInput(inputs, keys) {
    for (let i = 0; i < inputs.length; i++) {
      if (inputs[i] && inputs[i].validity && inputs[i].validity.badInput) return keys[i];
    }
    return null;
  }

  const PREFILL_KEYS = ["context_length", "input_token_price_per_million", "cached_input_token_price_per_million",
    "cache_creation_token_price_per_million", "output_token_price_per_million", "dim", "embedding"];

  // The Connection block: the provider select (saved at once) and the model
  // id with List models. A picked id may carry LiteLLM metadata: the fields
  // the model leaves empty are filled with it when the block is saved.
  function connectionBlock(name, m) {
    const box = el("div", "sx-agent-general");
    const d = docOf();
    const provs = isObj(d.providers) ? Object.keys(d.providers) : [];
    const cur = str(m.provider_ref);
    const match = provs.find((p) => lc(p) === lc(cur));
    const opts = provs.map((p) => ({ value: p, label: p }));
    if (cur && !match) opts.push({ value: cur, label: cur });
    if (!cur) opts.unshift({ value: "", label: m.provider ? T("set.models.inlineProvider", { kind: str(m.provider) }) : "—" });
    const provField = OS.ui.selectField({
      label: T("set.models.field.provider"),
      value: match || cur,
      options: opts,
      onChange: async (val) => {
        if (!val) return;
        // An inline provider/base_url/api_key overrides the provider's at
        // resolution, so picking a provider would change nothing: ask, then
        // drop them in the same write. Cancel puts the select back.
        const now = modelOf(name) || m;
        const inline = INLINE_CONN_KEYS.filter((k) => str(now[k]).trim());
        if (!inline.length) { changeModel(name, { provider_ref: val }); return; }
        const values = { provider_ref: val };
        for (const k of INLINE_CONN_KEYS) values[k] = "";
        const res = afterWrite(await handle().save(modelMutation(name, values), {
          confirm: {
            title: T("set.models.dropInlineTitle"),
            message: T("set.models.dropInlineMsg", { provider: val, keys: inline.join(", ") }),
            confirmText: T("common.save"),
            cancelText: T("common.cancel"),
          },
        }));
        if (!res || !res.ok) {
          const sel = provField.querySelector("select");
          if (sel) sel.value = match || cur;
        }
      },
    });
    box.appendChild(provField);

    let pending = null; // {id, values}: the metadata of the picked id
    const note = el("p", "settings-hint sx-models-prefill");
    note.hidden = true;
    const clearPending = () => { pending = null; note.hidden = true; };
    const blk = keyed("model-id", OS.ui.editBlock({
      fields: [{ key: "model", label: T("set.models.field.modelId"), value: str(m.model) }],
      onSave: async (v) => {
        const id = str(v.model).trim();
        if (!id) return invalid(T("set.models.err.modelId"));
        const fill = pending && pending.id === id ? pending.values : null;
        const res = afterWrite(await handle().save(modelMutation(name, { model: id }, fill)));
        if (res && res.ok) clearPending();
        return res;
      },
    }));
    const input = blk.querySelector("input.sx-input");
    input.spellcheck = false;
    input.autocomplete = "off";

    const bar = el("div", "sx-instr-bar");
    const listBtn = el("button", "sx-action", T("set.models.listModels"));
    listBtn.type = "button";
    bar.appendChild(listBtn);
    const status = statusLine();
    const picker = el("div", "sx-models-pick");
    picker.hidden = true;
    const filter = el("input", "sx-input sx-models-pick-filter");
    filter.type = "text";
    filter.placeholder = T("set.models.pickFilter");
    filter.autocomplete = "off";
    filter.spellcheck = false;
    filter.setAttribute("aria-label", T("set.models.pickFilter"));
    const list = el("div", "sx-models-pick-list");
    picker.appendChild(filter);
    picker.appendChild(list);

    let models = [];
    function paintPick() {
      list.innerHTML = "";
      const q = lc(filter.value);
      const shown = q ? models.filter((x) => lc(x.id).includes(q) || lc(x.display_name).includes(q)) : models;
      if (!shown.length) { list.appendChild(el("div", "settings-hint sx-models-pick-empty", T("set.models.noMatch"))); return; }
      for (const x of shown) {
        const b = el("button", "sx-models-pick-item");
        b.type = "button";
        b.appendChild(el("span", "sx-models-pick-id", x.id));
        if (x.display_name && x.display_name !== x.id) b.appendChild(el("span", "sx-models-pick-name", x.display_name));
        b.addEventListener("click", () => pick(x));
        list.appendChild(b);
      }
    }
    filter.addEventListener("input", paintPick);

    function pick(x) {
      const now = modelOf(name) || m;
      const values = {};
      for (const k of PREFILL_KEYS) {
        if (x[k] && isEmptyField(now[k])) values[k] = x[k];
      }
      input.value = x.id;
      input.dispatchEvent(new Event("input"));
      pending = Object.keys(values).length ? { id: x.id, values } : null;
      if (pending) {
        note.textContent = T("set.models.prefillNote", { keys: Object.keys(values).map((k) => k + " " + values[k]).join(", ") });
        note.hidden = false;
      } else note.hidden = true;
      picker.hidden = true;
      input.focus();
    }
    // A hand-typed id, or Cancel, drops the picked metadata.
    input.addEventListener("input", () => {
      if (pending && str(input.value).trim() !== pending.id) clearPending();
    });
    const cancel = blk.querySelector(".sx-edit-actions .btn-small:not(.sx-save)");
    if (cancel) cancel.addEventListener("click", clearPending);

    listBtn.addEventListener("click", async () => {
      const body = providerBody(modelOf(name) || m);
      if (!body) { setStatus(status, "is-fail", T("set.models.setProviderFirst")); return; }
      listBtn.disabled = true;
      picker.hidden = true;
      setStatus(status, "", T("set.models.listing"));
      const r = await postJSON("/api/providers/models", body);
      listBtn.disabled = false;
      if (!r.ok) {
        setStatus(status, "is-fail", T("set.models.listFailed", { error: r.error }));
        return;
      }
      models = asArr(r.body && r.body.models).filter((x) => x && x.id)
        .sort((a, b) => str(a.id).localeCompare(str(b.id), undefined, { sensitivity: "base" }));
      setStatus(status, "is-ok", T("set.models.listed", { count: models.length }));
      filter.value = "";
      paintPick();
      picker.hidden = false;
      filter.focus();
    });

    const err = blk.querySelector(".sx-edit-error");
    for (const n of [bar, status, picker, note]) blk.insertBefore(n, err);
    box.appendChild(blk);
    return box;
  }

  const LIMIT_FIELDS = [
    { key: "context_length", int: true },
    { key: "max_output_tokens", int: true, tip: "set.models.maxOutputTip", zeroIsEmpty: true },
    { key: "input_token_price_per_million" },
    { key: "cached_input_token_price_per_million", tip: "set.models.cachedInputTip" },
    { key: "cache_creation_token_price_per_million", tip: "set.models.cacheCreationTip" },
    { key: "output_token_price_per_million" },
  ];

  function limitsBlock(name, m) {
    const init = {};
    for (const f of LIMIT_FIELDS) init[f.key] = numText(m[f.key], f.zeroIsEmpty);
    const blk = keyed("limits", OS.ui.editBlock({
      fields: LIMIT_FIELDS.map((f) => ({
        key: f.key,
        label: f.key,
        value: init[f.key],
        placeholder: f.key === "max_output_tokens" ? T("set.models.none") : "",
      })),
      onSave: async (v) => {
        const bad = badNumberInput(inputs, LIMIT_FIELDS.map((f) => f.key));
        if (bad) return invalid(T("set.models.err.number", { key: bad }));
        const ch = changedValues(init, v);
        const edit = {};
        for (const f of LIMIT_FIELDS) {
          if (!hasOwn(ch, f.key)) continue;
          const r = parseNumber(f.key, ch[f.key], f.int);
          if (r.error) return invalid(r.error);
          edit[f.key] = r.value;
        }
        if (!Object.keys(edit).length) return { ok: true };
        return afterWrite(await handle().save(modelMutation(name, edit)));
      },
    }));
    const inputs = numberInputs(blk, LIMIT_FIELDS.map((f) => ({ int: f.int, tip: f.tip ? T(f.tip) : "" })));
    blk.classList.add("sx-models-limits");
    return blk;
  }

  function behaviourBlock(name, m) {
    const box = el("div", "sx-agent-general");
    const kind = modelKind(docOf(), m);
    const def = M.promptCacheDefault(kind);
    box.appendChild(OS.ui.toggleField({
      label: T("set.models.streaming"),
      hint: T("set.models.streamTip"),
      checked: !m.disable_streaming,
      onChange: (on) => changeModel(name, { disable_streaming: !on }),
    }));
    const cache = OS.ui.toggleField({
      label: T("set.models.promptCache"),
      hint: T("set.models.cacheDefault", { kind: kind || "?", state: T(def ? "set.models.on" : "set.models.off") }),
      checked: m.prompt_cache == null ? def : !!m.prompt_cache,
      onChange: (on) => changeModel(name, { prompt_cache: on }),
    });
    cache.setAttribute("data-tip", T("set.models.cacheTip"));
    box.appendChild(cache);
    box.appendChild(OS.ui.toggleField({
      label: T("set.models.vision"),
      hint: T("set.models.visionTip"),
      checked: m.vision === true,
      onChange: (on) => changeModel(name, { vision: on }),
    }));
    return box;
  }

  function embeddingBlock(name, m) {
    const box = el("div", "sx-agent-general");
    box.appendChild(OS.ui.toggleField({
      label: T("set.models.embeddingToggle"),
      hint: T("set.models.embeddingHint"),
      checked: m.embedding === true,
      onChange: (on) => changeModel(name, { embedding: on }),
    }));
    if (m.embedding !== true) return box;
    const blk = keyed("dim", OS.ui.editBlock({
      fields: [{ key: "dim", label: "dim", value: numText(m.dim, true), hint: T("set.models.dimHint") }],
      onSave: async (v) => {
        if (badNumberInput([input], ["dim"])) return invalid(T("set.models.err.integer", { key: "dim" }));
        const r = parseNumber("dim", v.dim, true);
        if (r.error) return invalid(r.error);
        if (r.value === 0) return invalid(T("set.models.err.integer", { key: "dim" }));
        return afterWrite(await handle().save(modelMutation(name, { dim: r.value })));
      },
    }));
    const input = numberInputs(blk, [{ int: true }])[0];
    const bar = el("div", "sx-instr-bar");
    const detect = el("button", "sx-action", T("set.models.detect"));
    detect.type = "button";
    bar.appendChild(detect);
    const status = statusLine();
    detect.addEventListener("click", async () => {
      const cur = modelOf(name) || m;
      const id = str(cur.model).trim();
      if (!id) { setStatus(status, "is-fail", T("set.models.setModelFirst")); return; }
      const body = providerBody(cur);
      if (!body) { setStatus(status, "is-fail", T("set.models.setProviderFirst")); return; }
      body.model = id;
      detect.disabled = true;
      setStatus(status, "", T("set.models.detecting"));
      const r = await postJSON("/api/providers/embedding-dim", body);
      detect.disabled = false;
      const dim = r.ok && r.body ? Number(r.body.dim) : 0;
      if (!r.ok || !dim) {
        setStatus(status, "is-fail", T("set.models.detectFailed", { error: r.ok ? T("set.models.noDim") : r.error }));
        return;
      }
      input.value = String(dim);
      input.dispatchEvent(new Event("input"));
      setStatus(status, "is-ok", T("set.models.detected", { dim }));
    });
    const err = blk.querySelector(".sx-edit-error");
    blk.insertBefore(bar, err);
    blk.insertBefore(status, err);
    box.appendChild(blk);
    return box;
  }

  function usedByBlock(name) {
    const box = el("div", "sx-models-used");
    const refs = M.referencers(docOf(), src.agents, name, "model");
    const agents = new Set(M.agentReferencers(src.agents, name));
    if (!refs.length) box.appendChild(el("p", "settings-hint sx-conn-line", T("set.models.notUsed")));
    for (const r of refs) {
      const b = el("button", "sx-chip sx-models-link", r);
      b.type = "button";
      const route = agents.has(r) ? { section: "agents", item: "agent:" + r } : { section: "models", item: "general" };
      b.addEventListener("click", () => go(route));
      box.appendChild(b);
    }
    return box;
  }

  function paintModel(host, name) {
    const m = modelOf(name);
    if (!m) return;
    const it = modelList().find((x) => lc(x.name) === lc(name)) || { name, meta: "", usedBy: [] };
    const h = m.provider_ref ? healthOf(m.provider_ref) : null;
    const bad = !!h && h.ok === false;
    const page = OS.ui.detailPage(host, {
      crumbs: crumbs([{ label: name }]),
      title: name,
      badges: modelBadges(it),
      description: bad ? T("set.models.providerUnreachable", { provider: str(m.provider_ref), error: h.error || "" }) : it.meta,
      blocks: [
        { title: T("set.models.block.connection"), el: connectionBlock(name, m) },
        { title: T("set.models.block.limits"), el: limitsBlock(name, m) },
        { title: T("set.models.block.behaviour"), el: behaviourBlock(name, m) },
        { title: T("set.models.block.embedding"), el: embeddingBlock(name, m) },
        { title: T("set.models.block.modelUsedBy"), el: usedByBlock(name) },
      ],
      menu: [
        { label: T("set.models.duplicate"), onClick: () => duplicate("model", name) },
        { label: T("set.models.editJson"), onClick: () => go({ section: "models", item: "json:models:" + name }) },
        deleteModelEntry(name),
      ],
    });
    page.classList.add("sx-models-model");
    if (bad) {
      const d = page.querySelector(".sx-detail-desc");
      if (d) d.classList.add("is-error");
    }
  }

  // ---- the JSON pages ----
  // json:models edits the whole doc, json:models:<name> one model (v.name).
  function jsonValue(v) {
    if (!v.name) return handle().doc() || {};
    return modelOf(v.name) || {};
  }
  const pretty = (v) => JSON.stringify(jsonValue(v), null, 2);

  // credentialsChanged tells whether an api_key or base_url of a provider or
  // of a model itself differs between two docs (a sensitive write).
  function credentialsChanged(before, after) {
    for (const coll of ["providers", "models"]) {
      const a = isObj(before && before[coll]) ? before[coll] : {};
      const b = isObj(after && after[coll]) ? after[coll] : {};
      for (const k of new Set(Object.keys(a).concat(Object.keys(b)))) {
        const x = isObj(a[k]) ? a[k] : {};
        const y = isObj(b[k]) ? b[k] : {};
        if (str(x.api_key) !== str(y.api_key) || str(x.base_url) !== str(y.base_url)) return true;
      }
    }
    return false;
  }

  // After a write or a reload: refresh the text when it is untouched, else
  // flag the unsaved text as taken from an older version.
  function jsonChanged(v) {
    const p = v.json;
    if (!p) return;
    if (v.name && !modelOf(v.name)) { go({ section: "models" }); return; }
    if (isDirtyBlock(p.blk)) {
      p.state.stale = pretty(v) !== p.state.base;
      p.notice.hidden = !p.state.stale;
    } else paintJson(v);
  }

  function paintJson(v) {
    const host = v.host;
    const name = v.name;
    const text = pretty(v);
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
        const before = handle().doc() || {};
        const after = name
          ? Object.assign({}, before, { models: Object.assign({}, before.models, { [keyOf(before.models, name) || name]: parsed }) })
          : parsed;
        const opts = credentialsChanged(before, after) ? {
          confirm: {
            title: T("set.models.credJsonTitle"),
            message: T("set.models.credJsonMsg"),
            confirmText: T("common.save"),
            cancelText: T("common.cancel"),
          },
        } : undefined;
        const res = await handle().save((doc) => {
          if (name) {
            const k = keyOf(doc.models, name);
            if (!k) throw gone(name);
            doc.models[k] = parsed;
            return;
          }
          for (const k of Object.keys(doc)) delete doc[k];
          Object.assign(doc, parsed);
        }, opts);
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
    OS.ui.detailPage(host, {
      crumbs: name
        ? crumbs([{ label: name, onClick: () => go({ section: "models", item: "model:" + name }) }, { label: "JSON" }])
        : crumbs([{ label: T("set.models.jsonTitle") }]),
      title: name ? name : T("set.models.jsonTitle"),
      description: T(name ? "set.models.modelJsonHint" : "set.models.jsonHint"),
      blocks: [{ el: blk }],
    });
    v.json = { blk, state, notice };
  }

  // ---- routing ----
  function renderItem(host, route) {
    const item = String(route.item || "");
    const page = (kind, name, title, paintFn) => enter(host, kind, name, (v) => {
      if (src.error) { loadFailedPage(host, title); return; }
      paintFn(v);
    });
    if (item === "json:models") return page("json", "", T("set.models.jsonTitle"), paintJson);
    if (item.startsWith("json:models:")) {
      const name = item.slice("json:models:".length);
      return page("json", name, name, (v) => {
        if (!modelOf(name)) { go({ section: "models" }); return; }
        v.name = keyOf(docOf().models, name);
        paintJson(v);
      });
    }
    if (item === "general") return page("general", "", T("set.models.general"), (v) => paintGeneral(v.host));
    if (item.startsWith("provider:")) {
      const name = item.slice("provider:".length);
      return page("provider", name, name, (v) => {
        if (!providerOf(name)) { go({ section: "models" }); return; }
        // The doc's own key (a route may carry another case).
        v.name = keyOf(docOf().providers, name);
        paintProvider(v.host, v.name);
      });
    }
    if (item.startsWith("model:")) {
      const name = item.slice("model:".length);
      return page("model", name, name, (v) => {
        if (!modelOf(name)) { go({ section: "models" }); return; }
        v.name = keyOf(docOf().models, name);
        paintModel(v.host, v.name);
      });
    }
    view = null;
    ++renderSeq;
    return go({ section: "models" });
  }

  function render(host, route) {
    if (route && route.item) return renderItem(host, route);
    return renderList(host);
  }

  // The search lists the catalogue once the doc is loaded: the first query
  // starts the load (read only), later ones see the entries.
  let searchLoad = null;
  let searchLoaded = false;
  function search() {
    if (!searchLoad && !searchLoaded) {
      searchLoad = handle().load().then(() => { searchLoaded = true; }, () => {}).finally(() => { searchLoad = null; });
    }
    if (!searchLoaded && !handle().etag()) return [];
    const doc = handle().doc() || {};
    const items = M.providerItems({ doc }).concat(M.modelItems({ doc, agents: [] }));
    return M.modelsSearchEntries(items).map((e) => Object.assign({}, e, { path: [e.path[1]] }));
  }

  if (M && OS.shell && OS.ui && OS.store) {
    OS.shell.registerSection("models", { render, search, title: () => T("settings.nav.models") });
  }
})();
