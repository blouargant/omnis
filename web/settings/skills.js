// The Skills & commands page of the Settings dialog: installed skills and slash
// commands in one list (Skills / Commands tabs), the section actions (new skill,
// upload an archive, new command, browse registries), and the item pages
// (skill:<name>, command:<name>, builtin:<name>).
// Skills and commands do not use the section store: skills go through
// /api/skills/registry, commands through window.UserCommands (web/app.js). The
// agent doc is only read, for "Used by".
// Loaded after settings/shell.js and settings/skills-model.js.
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
  // deleteSkill deletes (or reverts) a skill after asking; resolves true when
  // it was removed.
  async function deleteSkill(it, revert) {
    const ok = await uiConfirm({
      title: T(revert ? "set.skills.revertTitle" : "set.skills.deleteTitle"),
      message: T(revert ? "set.skills.revertMsg" : "set.skills.deleteMsg", { name: it.name }),
      confirmText: T(revert ? "set.skills.revert" : "set.skills.delete"),
      cancelText: T("common.cancel"),
      danger: true,
    });
    if (!ok) return false;
    const send = (force) => apiFetch("/api/skills/registry/" + enc(it.name) + (force ? "?force=1" : ""), { method: "DELETE" });
    try {
      let r = await send(false);
      if (r.status === 409) {
        const e = await readError(r);
        if (e.body.code !== "LINKED_IN_AGENTS") throw new Error(e.message);
        const agents = asArr(e.body.details && e.body.details.agents);
        // An agent whose explicit list is exactly this skill would be left with
        // an empty list (= every skill): the forced delete is refused for it,
        // so say so instead of offering a confirm that can only fail.
        const lower = it.name.toLowerCase();
        const wouldEmpty = new Set(asArr(e.body.details && e.body.details.would_empty));
        for (const a of src.agents) {
          const sk = asArr(a && a.skills);
          if (a && a.name && agents.includes(a.name) && sk.length === 1 && String(sk[0]).toLowerCase() === lower) wouldEmpty.add(a.name);
        }
        if (wouldEmpty.size) {
          OS.ui.toast(T("set.skills.deleteWouldEmpty", { name: it.name, agents: Array.from(wouldEmpty).sort().join(", ") }),
            { timeoutMs: 15000 });
          return false;
        }
        const again = await uiConfirm({
          title: T("set.skills.deleteTitle"),
          message: T("set.skills.deleteLinkedMsg", { name: it.name, agents: agents.join(", ") }),
          confirmText: T("set.skills.delete"),
          cancelText: T("common.cancel"),
          danger: true,
        });
        if (!again) return false;
        r = await send(true);
      }
      if (!r.ok) throw new Error((await readError(r)).message);
      OS.ui.toast(T(revert ? "set.skills.reverted" : "set.skills.deleted", { name: it.name }));
    } catch (e) {
      OS.ui.toast(T("set.skills.actionFailed", { error: (e && e.message) || String(e) }));
      await reloadList();
      return false;
    }
    await reloadList();
    return true;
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
    // A skill of that name in any layer: creating would hide it behind an
    // empty skeleton. The server refuses it too (409 NAME_TAKEN).
    const taken = () => OS.ui.toast(T("set.skills.err.nameTaken", { name }), {
      actionLabel: T("set.skills.open"),
      onAction: () => go({ section: "skills", item: "skill:" + name }),
      timeoutMs: 15000,
    });
    if (src.skills.some((s) => s && s.name === name)) { taken(); return; }
    try {
      const r = await apiFetch("/api/skills/registry", { method: "POST", body: JSON.stringify({ name }) });
      if (r.status === 409) {
        const e = await readError(r);
        if (e.body.code === "NAME_TAKEN") { taken(); return; }
        throw new Error(e.message);
      }
      if (!r.ok) throw new Error((await readError(r)).message);
    } catch (e) {
      OS.ui.toast(T("set.skills.actionFailed", { error: (e && e.message) || String(e) }));
      return;
    }
    setTab("skills");
    go({ section: "skills", item: "skill:" + name });
  }

  // uploadArchive posts the archive; a name already installed in any layer
  // asks before resending with ?overwrite=1 (the server refuses a name whose
  // winning copy sits above the user layer, NAME_SHADOWED).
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
    if (!ok) return false;
    try {
      await UC().remove(it.name); // fires onChanged, which repaints
      OS.ui.toast(T("set.skills.commandDeleted", { name: it.name }));
      return true;
    } catch (e) {
      OS.ui.toast(T("set.skills.actionFailed", { error: (e && e.message) || String(e) }));
      return false;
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

  // skillRemoveItems is the Delete / Revert entry of a skill's ⋯ menu (row or
  // page); after(revert) runs once the skill was removed.
  function skillRemoveItems(it, detail, after) {
    const acts = M.skillActions(it, detail);
    const run = (revert) => async () => {
      // From the skill page, unsaved SKILL.md text would be lost: ask first.
      if (!(await OS.ui.confirmLeave())) return;
      if (await deleteSkill(it, revert) && after) after(revert);
    };
    if (acts.canDelete) return [{ label: T("set.skills.delete"), danger: true, onClick: run(false) }];
    if (acts.canRevert) return [{ label: T("set.skills.revert"), danger: true, onClick: run(true) }];
    return [{ label: T("set.skills.delete"), disabled: true, tip: T("set.skills.deleteShippedTip") }];
  }

  function renderSkillRow(it) {
    const open = () => go({ section: "skills", item: it.id });
    const menu = [{ label: T("set.skills.open"), onClick: open }].concat(skillRemoveItems(it));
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
      { label: T("set.skills.browse"), onClick: () => go({ section: "registries", item: "kind:" + getTab() }) },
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
      primaryActions: tab === "commands"
        ? [{ label: T("set.skills.newCommand"), onClick: () => go({ section: "skills", item: "command:" }) }]
        : [
          { label: T("set.skills.newSkill"), onClick: newSkill },
          { label: T("set.skills.uploadArchive"), onClick: pickArchive },
        ],
      emptyState: { text: tab === "commands" ? T("set.skills.emptyCommands") : T("set.skills.emptySkills") },
      footerLink: {
        label: T("set.skills.browse"),
        onClick: () => go({ section: "registries", item: "kind:" + tab }),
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
    // The tab hint (old "user-commands" id, a search entry) applies once: a later
    // re-render of the same route (the assistant) keeps the tab picked since.
    if (route && route.tab) { setTab(route.tab); delete route.tab; }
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

  // ---- skill page ----
  // The detail is read on each visit; the only write is the SKILL.md Save (and
  // the ⋯ Delete / Revert).
  const LOWER_LAYERS = ["system", "plugin", "agentskills"];
  let skillPage = null; // {host, name, detail, error}

  // stripFrontmatter drops the YAML block for the preview.
  function stripFrontmatter(content) {
    const s = String(content || "").trimStart();
    if (!s.startsWith("---")) return String(content || "");
    const rest = s.slice(3);
    const idx = rest.indexOf("\n---");
    if (idx < 0) return String(content || "");
    return rest.slice(idx + 4).replace(/^[^\n]*\n?/, "").trimStart();
  }

  // readDetail fetches the skill's detail: {detail, error}.
  async function readDetail(name) {
    try {
      const r = await apiFetch("/api/skills/registry/" + enc(name));
      if (r.status === 404) return { detail: null, error: T("set.skills.notFound", { name }) };
      if (!r.ok) throw new Error((await readError(r)).message);
      return { detail: await r.json(), error: null };
    } catch (e) {
      return { detail: null, error: T("set.skills.detailFailed", { error: (e && e.message) || String(e) }) };
    }
  }
  async function fetchDetail(p) {
    const got = await readDetail(p.name);
    p.detail = got.detail;
    p.error = got.error;
  }

  async function renderSkillPage(host, name, seq) {
    const p = { host, name, detail: null, error: null };
    skillPage = p;
    host.innerHTML = "";
    host.appendChild(el("div", "sx-meta", T("set.overview.loading")));
    await Promise.all([fetchDetail(p), fetchAgents()]);
    if (seq !== renderSeq || skillPage !== p || !host.isConnected) return;
    paintSkill(p);
  }

  // reloadSkill re-reads the detail (and the list) and repaints the page. When
  // the SKILL.md block holds unsaved text once the read answers, the page is
  // not repainted (that would drop the text) and only the layer facts are
  // taken: the mtime stays the one the text was based on, so a later Save of a
  // file changed elsewhere is refused instead of overwriting it.
  async function reloadSkill(p) {
    const [got] = await Promise.all([readDetail(p.name), fetchSkills()]);
    if (skillPage !== p || !p.host.isConnected) return;
    const dirty = !!p.host.querySelector(".sx-skill-md .sx-edit-block") && OS.ui.pageDirty();
    if (dirty) {
      if (got.detail && p.detail) {
        for (const k of ["layer", "shadows", "deletable"]) p.detail[k] = got.detail[k];
      }
      return;
    }
    p.detail = got.detail;
    p.error = got.error;
    paintSkill(p);
  }

  function infoLine(label, valueNode) {
    const row = el("div", "sx-skill-info");
    row.appendChild(el("span", "sx-skill-info-label", label));
    row.appendChild(typeof valueNode === "string" ? el("span", "sx-skill-info-value", valueNode) : valueNode);
    return row;
  }

  function aboutBlock(p) {
    const d = p.detail;
    const box = el("div", "sx-skill-about");
    box.appendChild(el("p", d.description ? "sx-skill-desc" : "settings-hint sx-conn-line",
      d.description || T("set.skills.noDescription")));
    if (d.author) box.appendChild(infoLine(T("set.skills.field.author"), d.author));
    const tags = asArr(d.tags);
    if (tags.length) {
      const chips = el("div", "sx-chips");
      for (const t of tags) chips.appendChild(el("span", "sx-chip sx-skill-tag", t));
      box.appendChild(infoLine(T("set.skills.field.tags"), chips));
    }
    const meta = d.metadata && typeof d.metadata === "object" ? d.metadata : {};
    for (const k of Object.keys(meta).sort()) {
      if (k === "author" || k === "tags") continue;
      const v = meta[k];
      box.appendChild(infoLine(k, typeof v === "string" ? v : JSON.stringify(v)));
    }

    const users = M.skillUsers(p.name, src.agents);
    const named = new Set(src.agents
      .filter((a) => a && asArr(a.skills).some((s) => String(s).toLowerCase() === p.name.toLowerCase()))
      .map((a) => a.name));
    const used = el("div", "sx-models-used");
    if (!users.length) used.appendChild(el("p", "settings-hint sx-conn-line", T("set.skills.inactiveHint")));
    for (const u of users) {
      const all = !named.has(u);
      const b = el("button", "sx-chip sx-models-link", all ? T("set.skills.allSkillsChip", { name: u }) : u);
      b.type = "button";
      if (all) b.setAttribute("data-tip", T("set.skills.allSkillsTip"));
      b.addEventListener("click", () => go({ section: "agents", item: "agent:" + u }));
      used.appendChild(b);
    }
    box.appendChild(infoLine(T("set.skills.usedByTitle"), used));
    return box;
  }

  function requiresBlock(reqs) {
    const box = el("div", "sx-skill-reqs");
    for (const r of reqs) {
      const row = el("div", "sx-skill-req");
      const head = el("div", "sx-skill-req-head");
      head.appendChild(el("code", "sx-skill-mono", r.command || ""));
      if (r.label) head.appendChild(el("span", "sx-meta", r.label));
      head.appendChild(badge(r.present));
      row.appendChild(head);
      if (r.install) {
        const inst = el("div", "sx-skill-req-install");
        inst.appendChild(el("span", "sx-meta", T("set.skills.req.install")));
        inst.appendChild(el("code", "sx-skill-mono", r.install));
        row.appendChild(inst);
      }
      box.appendChild(row);
    }
    return box;
  }
  function badge(present) {
    return el("span", "sx-badge sx-badge--" + (present ? "neutral" : "warn"),
      T(present ? "set.skills.req.present" : "set.skills.req.missing"));
  }

  function filesBlock(files) {
    if (!files.length) return el("p", "settings-hint sx-conn-line", T("set.skills.noFiles"));
    const ul = el("ul", "sx-skill-files");
    for (const f of files) ul.appendChild(el("li", "sx-skill-mono", f));
    return ul;
  }

  async function saveSkill(p, content) {
    const lower = LOWER_LAYERS.includes(p.detail.layer);
    let r;
    try {
      r = await apiFetch("/api/skills/registry/" + enc(p.name), {
        method: "PUT",
        body: JSON.stringify({ content, mtime: p.detail.mtime }),
      });
    } catch (e) {
      OS.ui.toast(T("set.skills.saveFailed", { error: (e && e.message) || String(e) }));
      return { ok: false };
    }
    if (r.status === 409) {
      OS.ui.toast(T("set.skills.changedElsewhere"), {
        actionLabel: T("set.skills.reload"),
        onAction: () => {
          const blk = p.host.querySelector(".sx-skill-md .sx-edit-block");
          if (blk && blk.sxReset) blk.sxReset();
          reloadSkill(p);
        },
        timeoutMs: 15000,
      });
      return { ok: false, reason: "invalid", message: T("set.skills.changedElsewhere") };
    }
    if (!r.ok) {
      OS.ui.toast(T("set.skills.saveFailed", { error: (await readError(r)).message }));
      return { ok: false };
    }
    const j = await r.json().catch(() => ({}));
    if (j && j.mtime) p.detail.mtime = j.mtime;
    OS.ui.toast(T(lower ? "set.skills.savedCopied" : "set.skills.saved", { name: p.name }));
    // Repaint from the server once the block holds no newer text; else keep the
    // text and the mtime this PUT returned, and only take the layer facts.
    setTimeout(() => { if (skillPage === p) reloadSkill(p); }, 0);
    return { ok: true };
  }

  function skillMdBlock(p) {
    const d = p.detail;
    const box = el("div", "sx-skill-md");
    const bar = el("div", "sx-skill-md-bar");
    const toggle = el("button", "sx-action", T("set.skills.preview"));
    toggle.type = "button";
    bar.appendChild(toggle);
    box.appendChild(bar);
    if (LOWER_LAYERS.includes(d.layer)) box.appendChild(el("p", "settings-hint sx-conn-line", T("set.skills.forkHint")));
    const blk = OS.ui.editBlock({
      fields: [{ key: "content", kind: "textarea", label: "", rows: 22, inputClass: "sx-skill-md-input", value: d.content || "" }],
      onSave: (v) => saveSkill(p, v.content),
    });
    const ta = blk.querySelector("textarea");
    if (ta) { ta.spellcheck = false; ta.setAttribute("autocapitalize", "off"); }
    const preview = el("div", "sx-skill-preview markdown-body");
    preview.hidden = true;
    toggle.addEventListener("click", () => {
      const on = preview.hidden;
      preview.hidden = !on;
      if (ta) ta.closest(".sx-field").hidden = on;
      toggle.textContent = T(on ? "set.skills.edit" : "set.skills.preview");
      if (on) {
        const body = stripFrontmatter(ta ? ta.value : d.content);
        // A skill may come from a third-party registry or archive: render it
        // without its raw HTML or script URLs (never the chat's renderMarkdown).
        if (typeof marked !== "undefined") preview.innerHTML = M.renderSafeMarkdown(marked, body);
        else preview.textContent = body;
      }
    });
    blk.insertBefore(preview, blk.firstChild);
    box.appendChild(blk);
    return box;
  }

  function paintSkill(p) {
    const host = p.host;
    if (!p.detail) {
      OS.ui.detailPage(host, {
        crumbs: crumbs([{ label: p.name }]),
        title: p.name,
        description: p.error || "",
      });
      const desc = host.querySelector(".sx-detail-desc");
      if (desc) desc.classList.add("is-error");
      return;
    }
    const d = p.detail;
    const item = { name: p.name, layer: d.layer, deletable: d.deletable, shadows: d.shadows };
    const reqs = asArr(d.requires);
    const missing = reqs.filter((r) => r && r.present === false).map((r) => r.command);
    const badges = skillBadges({ layer: d.layer, missing });
    const after = (revert) => {
      if (revert) reloadSkill(p);
      else go({ section: "skills" });
    };
    const blocks = [{ title: T("set.skills.about"), el: aboutBlock(p) }];
    if (reqs.length) blocks.push({ title: T("set.skills.requirements"), el: requiresBlock(reqs) });
    blocks.push({ title: T("set.skills.files"), el: filesBlock(asArr(d.resources)) });
    blocks.push({ title: "SKILL.md", el: skillMdBlock(p) });
    OS.ui.detailPage(host, {
      crumbs: crumbs([{ label: p.name }]),
      title: p.name,
      badges,
      menu: skillRemoveItems(item, d, after),
      blocks,
    });
  }

  // ---- command page (also the new-command page: name "") ----
  // Opening and leaving write nothing; the only write is the block's Save.
  let cmdPage = null;

  async function saveCommand(p, v) {
    const name = String(v.name || "").trim();
    const bare = name.replace(/^\//, "").toLowerCase();
    if (commandList().some((x) => x.kind === "builtin" && x.name.toLowerCase() === bare)) {
      return { ok: false, reason: "invalid", message: T("set.skills.cmd.err.builtin", { name: bare }) };
    }
    const body = JSON.stringify({ name, description: v.description, args: v.args, prompt: v.prompt });
    let r;
    try {
      r = await apiFetch(p.name ? "/api/user-commands/" + enc(p.name) : "/api/user-commands", { method: p.name ? "PUT" : "POST", body });
    } catch (e) {
      OS.ui.toast(T("set.skills.saveFailed", { error: (e && e.message) || String(e) }));
      return { ok: false };
    }
    if (!r.ok) return { ok: false, reason: "invalid", message: (await readError(r)).message };
    await fetchCommands();
    OS.ui.toast(T("set.skills.cmd.saved", { name: bare }));
    if (bare !== p.name) {
      // Leave after the block took the saved values, or the leave guard asks.
      setTimeout(() => { if (cmdPage === p) go({ section: "skills", item: "command:" + bare }); }, 0);
    }
    return { ok: true };
  }

  function commandBlock(p, c) {
    const box = el("div", "sx-skill-md");
    box.appendChild(OS.ui.editBlock({
      fields: [
        { key: "name", kind: "text", label: T("set.skills.field.name"), hint: T("set.skills.cmd.nameHint"), placeholder: "my-command", value: c.name },
        { key: "description", kind: "text", label: T("set.skills.cmd.description"), value: c.description || "" },
        { key: "args", kind: "text", label: T("set.skills.cmd.args"), hint: T("set.skills.cmd.argsHint"), placeholder: "<file> [message]", value: c.args || "" },
        { key: "prompt", kind: "textarea", label: T("set.skills.cmd.prompt"), hint: T("set.skills.cmd.promptHint"), rows: 10, inputClass: "sx-skill-md-input", value: c.prompt || "" },
      ],
      onSave: (v) => saveCommand(p, v),
    }));
    return box;
  }

  function notFoundPage(host, name) {
    OS.ui.detailPage(host, {
      crumbs: crumbs([{ label: "/" + name }]),
      title: "/" + name,
      description: T("set.skills.cmd.notFound", { name }),
    });
    const desc = host.querySelector(".sx-detail-desc");
    if (desc) desc.classList.add("is-error");
  }

  async function renderCommandPage(host, name, seq) {
    const p = { host, name };
    cmdPage = p;
    host.innerHTML = "";
    host.appendChild(el("div", "sx-meta", T("set.overview.loading")));
    await fetchCommands();
    if (seq !== renderSeq || cmdPage !== p || !host.isConnected) return;
    const c = name ? (UC() ? UC().list() : []).find((x) => x && x.name === name) : { name: "", description: "", args: "", prompt: "" };
    if (!c) return notFoundPage(host, name);
    const menu = name ? [
      { label: T("set.skills.duplicate"), onClick: () => duplicateCommand({ name }) },
      { label: T("set.skills.delete"), danger: true, onClick: async () => { if (await deleteCommand({ name })) go({ section: "skills" }); } },
    ] : [];
    const title = name ? "/" + name : T("set.skills.newCommand");
    OS.ui.detailPage(host, {
      crumbs: crumbs([{ label: title }]),
      title,
      menu,
      description: name ? T("set.skills.cmd.runHint", { name }) : T("set.skills.cmd.newHint"),
      blocks: [{ title: T("set.skills.cmd.definition"), el: commandBlock(p, c) }],
    });
    return undefined;
  }

  function renderBuiltinPage(host, name) {
    const b = commandList().find((x) => x.kind === "builtin" && x.name === name);
    if (!b) return notFoundPage(host, name);
    const box = el("div", "sx-skill-about");
    box.appendChild(infoLine(T("set.skills.field.name"), "/" + b.name));
    const secKey = "set.skills.cmd.sec." + b.section;
    const sec = b.section ? T(secKey) : "";
    box.appendChild(infoLine(T("set.skills.cmd.section"), sec && sec !== secKey ? sec : b.section || "-"));
    box.appendChild(infoLine(T("set.skills.cmd.description"), b.meta || T("set.skills.noDescription")));
    box.appendChild(el("p", "settings-hint sx-conn-line", T("set.skills.cmd.builtinReadonly")));
    OS.ui.detailPage(host, {
      crumbs: crumbs([{ label: "/" + b.name }]),
      title: "/" + b.name,
      description: T("set.skills.cmd.runHint", { name: b.name }),
      blocks: [{ title: T("set.skills.cmd.builtinTitle"), el: box }],
    });
    return undefined;
  }

  function renderItem(host, route) {
    current = null;
    ++renderSeq;
    if (route.tab) { setTab(route.tab); delete route.tab; } // going back lands on the item's tab
    const item = String(route.item || "");
    const i = item.indexOf(":");
    const kind = i < 0 ? "" : item.slice(0, i);
    const name = i < 0 ? "" : item.slice(i + 1);
    if (!["skill", "command", "builtin"].includes(kind)) return go({ section: "skills" });
    if (kind === "skill") return renderSkillPage(host, name, renderSeq);
    if (kind === "command") return renderCommandPage(host, name, renderSeq);
    return renderBuiltinPage(host, name);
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
    return tabEntries.concat(M.skillsSearchEntries(items, label).map((e, i) => {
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
