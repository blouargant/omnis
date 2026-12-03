// The Skills & commands page of the Settings dialog: installed skills and slash
// commands in one list (Skills / Commands tabs), the section actions (new skill,
// upload an archive, new command, browse registries), and the item pages
// (skill:<name>, command:<name>, builtin:<name>).
// Skills and commands do not use the section store: skills go through
// /api/skills/registry, commands through window.UserCommands (web/app.js). The
// agent doc is only read, for "Used by".
// Loaded after settings/shell.js and settings/skills-model.js, before settings.js.
(function () {
  "use strict";

  const OS = (window.OmnisSettings = window.OmnisSettings || {});
  const M = OS.skillsModel;
  const T = (key, vars) => (typeof tr === "function" ? tr(key, vars) : key);
  const agentH = () => OS.store.default.section("agent");
  const UC = () => window.UserCommands;
  const go = (route) => OS.shell && OS.shell.go(route);
  const enc = encodeURIComponent;
  const asArr = (v) => (Array.isArray(v) ? v : []);

  const svg = (inner) => `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${inner}</svg>`;
  const ICONS = {
    skill: svg(`<path d="M4 19.5A2.5 2.5 0 0 1 6.5 17H20"/><path d="M6.5 2H20v20H6.5A2.5 2.5 0 0 1 4 19.5v-15A2.5 2.5 0 0 1 6.5 2z"/>`),
    command: svg(`<polyline points="4 17 10 11 4 5"/><line x1="12" y1="19" x2="20" y2="19"/>`),
    builtin: svg(`<polyline points="4 17 10 11 4 5"/><line x1="12" y1="19" x2="20" y2="19"/>`),
  };

  // Same rules as the server (skillNameRe) and the command editor.
  const SKILL_NAME_RE = /^[a-z0-9][a-z0-9._-]{0,63}$/;
  const COMMAND_NAME_RE = /^[a-zA-Z0-9_-]{1,40}$/;
  const ARCHIVE_RE = /\.(zip|tar\.gz|tgz)$/i;

  function el(tag, cls, text) {
    const e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text != null) e.textContent = text;
    return e;
  }

  // ---- the tab, remembered for the browser session ----
  const TAB_KEY = "agent_settings_skills_tab";
  let tabMem = "skills";
  function getTab() {
    let t = tabMem;
    try { t = sessionStorage.getItem(TAB_KEY) || tabMem; } catch (_) { /* no storage */ }
    return t === "commands" ? "commands" : "skills";
  }
  function setTab(t) {
    tabMem = t;
    try { sessionStorage.setItem(TAB_KEY, t); } catch (_) { /* no storage */ }
  }

  // ---- sources ----
  // skills: the registry list (undefined = failed, error says why); agents: the
  // agent doc's agents (read only).
  const src = { skills: [], error: null, agents: [] };

  async function readError(r) {
    let j = null;
    try { j = await r.json(); } catch (_) { /* no body */ }
    return { body: j || {}, message: (j && (j.error || j.message)) || "HTTP " + r.status };
  }

  async function fetchSkills() {
    try {
      const r = await apiFetch("/api/skills/registry");
      if (!r.ok) throw new Error((await readError(r)).message);
      const j = await r.json();
      src.skills = asArr(j && j.skills);
      src.error = null;
    } catch (e) {
      src.skills = [];
      src.error = (e && e.message) || String(e);
    }
  }
  async function fetchAgents() {
    try { await agentH().load({ force: true }); } catch (_) { /* keep an earlier copy */ }
    const d = agentH().doc();
    src.agents = asArr(d && d.agents);
  }
  async function fetchCommands() {
    try { if (UC()) await UC().refresh(); } catch (_) { /* the list stays as it was */ }
  }
  // Every visit reloads the three, in parallel. Read only.
  function fetchAll() { return Promise.all([fetchSkills(), fetchAgents(), fetchCommands()]); }

  const skillList = () => M.skillItems({ skills: src.skills, agents: src.agents });
  const commandList = () => M.commandItems({
    commands: UC() ? UC().list() : [],
    builtins: UC() ? UC().builtins() : [],
  });

  // ---- the page on screen ----
  let current = null; // {host, loading}
  let renderSeq = 0;
  const onList = () => current && current.host.isConnected;
  function repaint() {
    if (onList() && !current.loading) paint(current.host);
  }
  async function reloadList() {
    if (!onList()) return;
    const cur = current;
    cur.loading = true;
    await fetchAll();
    cur.loading = false;
    if (cur === current) repaint();
  }

  let subscribed = false;
  function subscribe() {
    if (subscribed || !UC()) return;
    subscribed = true;
    // A command saved or deleted anywhere (the composer's modal, another page)
    // repaints the Commands tab when it is on screen.
    UC().onChanged(() => { if (getTab() === "commands") repaint(); });
  }

  // ---- skill actions ----
  async function deleteSkill(it, revert) {
    const ok = await uiConfirm({
      title: T(revert ? "set.skills.revertTitle" : "set.skills.deleteTitle"),
      message: T(revert ? "set.skills.revertMsg" : "set.skills.deleteMsg", { name: it.name }),
      confirmText: T(revert ? "set.skills.revert" : "set.skills.delete"),
      cancelText: T("common.cancel"),
      danger: true,
    });
    if (!ok) return;
    const send = (force) => apiFetch("/api/skills/registry/" + enc(it.name) + (force ? "?force=1" : ""), { method: "DELETE" });
    try {
      let r = await send(false);
      if (r.status === 409) {
        const e = await readError(r);
        if (e.body.code !== "LINKED_IN_AGENTS") throw new Error(e.message);
        const agents = asArr(e.body.details && e.body.details.agents);
        const again = await uiConfirm({
          title: T("set.skills.deleteTitle"),
          message: T("set.skills.deleteLinkedMsg", { name: it.name, agents: agents.join(", ") }),
          confirmText: T("set.skills.delete"),
          cancelText: T("common.cancel"),
          danger: true,
        });
        if (!again) return;
        r = await send(true);
      }
      if (!r.ok) throw new Error((await readError(r)).message);
      OS.ui.toast(T(revert ? "set.skills.reverted" : "set.skills.deleted", { name: it.name }));
    } catch (e) {
      OS.ui.toast(T("set.skills.actionFailed", { error: (e && e.message) || String(e) }));
    }
    await reloadList();
  }

  async function newSkill() {
    let name;
    try {
      name = await uiPrompt({
        title: T("set.skills.newSkillTitle"),
        label: T("set.skills.field.name"),
        placeholder: "my-skill",
        confirmText: T("set.skills.create"),
      });
    } catch (_) { name = null; }
    if (name == null) return;
    name = String(name).trim();
    if (!SKILL_NAME_RE.test(name)) { OS.ui.toast(T("set.skills.err.badSkillName")); return; }
    try {
      const r = await apiFetch("/api/skills/registry", { method: "POST", body: JSON.stringify({ name }) });
      if (!r.ok) throw new Error((await readError(r)).message);
    } catch (e) {
      OS.ui.toast(T("set.skills.actionFailed", { error: (e && e.message) || String(e) }));
      return;
    }
    setTab("skills");
    go({ section: "skills", item: "skill:" + name });
  }

  // uploadArchive posts the archive; a name already in the user layer asks
  // before resending with ?overwrite=1.
  async function uploadArchive(file, overwrite) {
    if (!ARCHIVE_RE.test(file.name)) { OS.ui.toast(T("set.skills.err.archiveOnly")); return; }
    const fd = new FormData();
    fd.append("file", file);
    let name = "";
    try {
      OS.ui.toast(T("set.skills.uploading"), { timeoutMs: 60000 });
      const r = await apiFetch("/api/skills/registry/upload" + (overwrite ? "?overwrite=1" : ""), { method: "POST", body: fd });
      if (r.status === 409) {
        const e = await readError(r);
        if (e.body.code !== "NAME_TAKEN") throw new Error(e.message);
        const m = String(e.message).match(/"([^"]+)"/);
        const ok = await uiConfirm({
          title: T("set.skills.uploadTitle"),
          message: T("set.skills.overwriteMsg", { name: m ? m[1] : file.name }),
          confirmText: T("set.skills.overwrite"),
          cancelText: T("common.cancel"),
          danger: true,
        });
        if (ok) await uploadArchive(file, true);
        else OS.ui.toast(T("set.skills.uploadCancelled"));
        return;
      }
      if (!r.ok) throw new Error((await readError(r)).message);
      const j = await r.json().catch(() => ({}));
      name = (j && j.name) || "";
    } catch (e) {
      OS.ui.toast(T("set.skills.uploadFailed", { error: (e && e.message) || String(e) }));
      return;
    }
    OS.ui.toast(T("set.skills.uploaded", { name }), name ? {
      actionLabel: T("set.skills.open"),
      onAction: () => go({ section: "skills", item: "skill:" + name }),
    } : {});
    await reloadList();
  }

  function pickArchive() {
    const input = el("input");
    input.type = "file";
    input.accept = ".zip,.tar.gz,.tgz";
    input.addEventListener("change", () => {
      const f = input.files && input.files[0];
      if (f) uploadArchive(f, false);
    });
    input.click();
  }

  // The drop zone covers the whole Skills tab.
  function dropZone(node) {
    node.addEventListener("dragover", (e) => {
      if (!e.dataTransfer || !Array.from(e.dataTransfer.types || []).includes("Files")) return;
      e.preventDefault();
      node.classList.add("drop-active");
    });
    node.addEventListener("dragleave", (e) => { if (!node.contains(e.relatedTarget)) node.classList.remove("drop-active"); });
    node.addEventListener("drop", (e) => {
      node.classList.remove("drop-active");
      const f = e.dataTransfer && e.dataTransfer.files && e.dataTransfer.files[0];
      if (!f) return;
      e.preventDefault();
      uploadArchive(f, false);
    });
  }

  // ---- command actions ----
  function copyName(name, taken) {
    const lower = new Set(taken.map((n) => String(n).toLowerCase()));
    for (let i = 1; ; i++) {
      const n = (name + "-copy" + (i > 1 ? "-" + i : "")).slice(0, 40);
      if (!lower.has(n.toLowerCase())) return n;
      if (i > 99) return null;
    }
  }

  async function duplicateCommand(it) {
    const all = UC() ? UC().list() : [];
    const c = all.find((x) => x && x.name === it.name);
    if (!c) return;
    const builtinNames = commandList().filter((x) => x.kind === "builtin").map((x) => x.name);
    const name = copyName(c.name, all.map((x) => x.name).concat(builtinNames));
    if (!name || !COMMAND_NAME_RE.test(name)) { OS.ui.toast(T("set.skills.err.badCommandName")); return; }
    try {
      const r = await apiFetch("/api/user-commands", {
        method: "POST",
        body: JSON.stringify({ name, description: c.description || "", args: c.args || "", prompt: c.prompt || "" }),
      });
      if (!r.ok) throw new Error((await readError(r)).message);
    } catch (e) {
      OS.ui.toast(T("set.skills.actionFailed", { error: (e && e.message) || String(e) }));
      return;
    }
    await fetchCommands();
    go({ section: "skills", item: "command:" + name });
  }

  async function deleteCommand(it) {
    const ok = await uiConfirm({
      title: T("set.skills.deleteCommandTitle"),
      message: T("set.skills.deleteCommandMsg", { name: it.name }),
      confirmText: T("set.skills.delete"),
      cancelText: T("common.cancel"),
      danger: true,
    });
    if (!ok) return;
    try {
      await UC().remove(it.name); // fires onChanged, which repaints
      OS.ui.toast(T("set.skills.commandDeleted", { name: it.name }));
    } catch (e) {
      OS.ui.toast(T("set.skills.actionFailed", { error: (e && e.message) || String(e) }));
    }
  }

  // ---- rows ----
  const LAYERS = ["system", "plugin", "agentskills", "local"];
  function skillBadges(it) {
    const out = [];
    if (LAYERS.includes(it.layer)) out.push({ text: T("set.skills.layer." + it.layer), tone: "neutral" });
    for (const c of asArr(it.missing)) out.push({ text: T("set.skills.badge.missing", { command: c }), tone: "warn" });
    return out;
  }

  function renderSkillRow(it) {
    const open = () => go({ section: "skills", item: it.id });
    const acts = M.skillActions(it);
    const menu = [{ label: T("set.skills.open"), onClick: open }];
    if (acts.canDelete) menu.push({ label: T("set.skills.delete"), danger: true, onClick: () => deleteSkill(it, false) });
    else if (acts.canRevert) menu.push({ label: T("set.skills.revert"), danger: true, onClick: () => deleteSkill(it, true) });
    else menu.push({ label: T("set.skills.delete"), disabled: true, tip: T("set.skills.deleteShippedTip") });
    const used = it.usedBy.length
      ? T("set.skills.usedBy", { names: it.usedBy.join(", ") })
      : T("set.skills.unused");
    return OS.ui.rowEl({
      icon: ICONS.skill,
      name: it.name,
      badges: skillBadges(it),
      meta: [it.meta, used].filter(Boolean).join(" · "),
      menu,
      onOpen: open,
    });
  }

  function renderCommandRow(it) {
    const open = () => go({ section: "skills", item: it.id });
    const menu = [{ label: T("set.skills.open"), onClick: open }];
    if (it.kind === "command") {
      menu.push({ label: T("set.skills.duplicate"), onClick: () => duplicateCommand(it) });
      menu.push({ label: T("set.skills.delete"), danger: true, onClick: () => deleteCommand(it) });
    }
    return OS.ui.rowEl({
      icon: ICONS[it.kind],
      name: "/" + it.name + (it.args ? " " + it.args : ""),
      badges: [],
      meta: it.meta,
      menu,
      onOpen: open,
    });
  }

  function sectionMenu() {
    return [
      { label: T("set.skills.newSkill"), onClick: newSkill },
      { label: T("set.skills.uploadArchive"), onClick: pickArchive },
      { label: T("set.skills.newCommand"), onClick: () => { setTab("commands"); go({ section: "skills", item: "command:" }); } },
      { label: T("set.skills.browse"), onClick: () => window.Settings && window.Settings.openSection("registries") },
    ];
  }

  // ---- list page ----
  let filterText = "";
  function paint(host) {
    const tab = getTab();
    const tabs = [
      { id: "skills", label: T("set.skills.tab.skills") },
      { id: "commands", label: T("set.skills.tab.commands") },
    ];
    const common = {
      filterPlaceholder: T("set.skills.filter"),
      tabs,
      activeTab: tab,
      onTab: (id) => { setTab(id); paint(host); },
      sectionMenu: sectionMenu(),
      footerLink: {
        label: T("set.skills.browse"),
        onClick: () => window.Settings && window.Settings.openSection("registries"),
      },
    };
    if (tab === "commands") {
      const items = commandList();
      OS.ui.renderListPage(host, Object.assign(common, {
        groups: {},
        extraGroups: [
          { label: T("set.skills.group.user"), items: items.filter((i) => i.kind === "command") },
          { label: T("set.skills.group.builtin"), items: items.filter((i) => i.kind === "builtin") },
        ],
        renderRow: renderCommandRow,
      }));
    } else {
      OS.ui.renderListPage(host, Object.assign(common, {
        groups: OS.ui.groupItems(skillList(), (it) => it.state),
        renderRow: renderSkillRow,
      }));
    }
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
    if (tab === "skills") {
      if (src.error) addNote(T("set.skills.loadFailed", { error: src.error }));
      addNote(T("set.skills.dropHint"));
      dropZone(page);
    } else if (!commandList().some((i) => i.kind === "command")) {
      addNote(T("set.skills.noCommands"));
    }
  }

  async function renderList(host, route) {
    const seq = ++renderSeq;
    const cur = { host, loading: true };
    current = cur;
    if (route && route.tab) setTab(route.tab);
    filterText = ""; // a new visit starts unfiltered
    subscribe();
    host.innerHTML = "";
    host.appendChild(el("div", "sx-meta", T("set.overview.loading")));
    await fetchAll();
    cur.loading = false;
    if (seq !== renderSeq || !host.isConnected) return;
    paint(host);
  }

  // ---- item pages (skill: Task 4, command:/builtin: Task 5) ----
  const crumbs = (extra) => [{ label: T("settings.nav.skills"), onClick: () => go({ section: "skills" }) }].concat(extra);

  function renderItem(host, route) {
    current = null;
    ++renderSeq;
    if (route.tab) setTab(route.tab); // going back lands on the item's tab
    const item = String(route.item || "");
    const i = item.indexOf(":");
    const kind = i < 0 ? "" : item.slice(0, i);
    const name = i < 0 ? "" : item.slice(i + 1);
    if (!["skill", "command", "builtin"].includes(kind)) return go({ section: "skills" });
    OS.ui.detailPage(host, {
      crumbs: crumbs([{ label: name || T("set.skills.newCommand") }]),
      title: kind === "skill" ? name : "/" + (name || "…"),
      description: T("set.skills.pageSoon"),
    });
    return undefined;
  }

  function render(host, route) {
    if (route && route.item) return renderItem(host, route);
    return renderList(host, route);
  }

  // The search lists the skills and commands once they are loaded: the first
  // query starts the load (read only), later ones see the entries.
  let searchLoad = null;
  let searchLoaded = false;
  function search() {
    if (!searchLoad && !searchLoaded) {
      searchLoad = Promise.all([fetchSkills(), fetchCommands()])
        .then(() => { searchLoaded = true; }, () => {})
        .finally(() => { searchLoad = null; });
    }
    const label = { skills: T("set.skills.tab.skills"), commands: T("set.skills.tab.commands") };
    const tabEntries = [{ label: label.commands, path: [], route: { tab: "commands" } }];
    if (!searchLoaded) return tabEntries;
    const items = skillList().concat(commandList());
    return tabEntries.concat(M.skillsSearchEntries(items).map((e, i) => {
      const it = items[i];
      const tab = it.kind === "skill" ? "skills" : "commands";
      return Object.assign({}, e, {
        label: it.kind === "skill" ? it.name : "/" + it.name,
        path: [label[tab]],
        route: { item: it.id, tab },
      });
    }));
  }

  if (M && OS.shell && OS.ui && OS.store) {
    OS.shell.registerSection("skills", { render, search, title: () => T("settings.nav.skills") });
  }
})();
