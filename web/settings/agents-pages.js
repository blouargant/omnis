// The squad page (squad:<name>), the plugin page (plugin:<name>) and the
// fleet-settings page (fleet) of the Agents & squads section. Split out of
// agents.js, which hands over the shared helpers once through init(kit).
// Writes go through the section store like the agent page: selects, toggles
// and chips with change(), edit blocks with save().
// Loaded before settings/agents.js.
(function () {
  "use strict";

  const OS = (window.OmnisSettings = window.OmnisSettings || {});
  let K = null; // the kit agents.js passes in
  const T = (key, vars) => (typeof tr === "function" ? tr(key, vars) : key);

  let page = null; // {host, kind, name, loading, renaming}
  const onPage = () => page && page.host.isConnected;
  const str = (v) => (v == null ? "" : String(v));
  const SYSTEM = "system"; // DefaultSquadName: keeps its name

  function init(kit) { K = kit; }
  function leave() { page = null; }

  // After a write (or a refused one): repaint from the doc, keeping the edit
  // blocks that hold unsaved edits; a squad that is gone sends back to the list.
  function changed() {
    if (!onPage() || page.loading) return;
    const p = page;
    setTimeout(() => {
      if (page !== p || !onPage() || p.loading) return;
      if (p.renaming) return;
      if (p.kind === "squad" && !K.squadOf(p.name)) { K.go({ section: "agents" }); return; }
      repaint(p);
    }, 0);
  }
  function repaint(p) {
    K.paintKeeping(p.host, () => paint(p));
  }
  function paint(p) {
    if (p.kind === "squad") paintSquad(p.host, p.name);
    else if (p.kind === "plugin") paintPlugin(p.host, p.name);
    else paintFleet(p.host);
  }

  async function render(host, route, kind, name) {
    const seq = K.enter();
    const p = { host, kind, name, loading: true, renaming: null };
    page = p;
    host.innerHTML = "";
    host.appendChild(K.el("div", "sx-meta", T("set.overview.loading")));
    await K.fetchAll();
    p.loading = false;
    if (seq !== K.seq() || !host.isConnected || page !== p) return;
    const title = kind === "fleet" ? T("set.agents.fleet") : name;
    const crumb = kind === "fleet" ? [{ label: title }] : [{ label: name }];
    if (K.src.error) {
      OS.ui.detailPage(host, { crumbs: K.crumbs(crumb), title, description: T("set.agents.loadFailed", { error: K.src.error }) });
      return;
    }
    if (kind === "squad" && !K.squadOf(name)) { K.go({ section: "agents" }); return; }
    if (kind === "plugin" && !(K.src.plugins || []).some((x) => x.name === name)) { K.go({ section: "agents" }); return; }
    paint(p);
  }

  // =========================== squad page ===========================

  const isLeaderAgent = (a) => !!a.leader || str(a.name).toLowerCase() === "leader";
  const leaderless = (s) => !K.editableSquad(s);

  // changeSquad writes one squad's values through the burst (change).
  const changeSquad = (name, values) => K.handle().change((d) => {
    const i = K.asArr(d.squads).findIndex((x) => x && x.name === name);
    if (i < 0) throw K.gone(name);
    d.squads[i] = K.M.applySquadEdit(d.squads[i], values);
  }).then(K.afterWrite);

  function enabledAgents() {
    return K.asArr(K.docOf().agents).filter((a) => a && a.name && a.enabled !== false);
  }

  async function chooseLeader(name, s, value) {
    if (value === "none" && K.editableSquad(s)) {
      let ok = false;
      try {
        ok = await uiConfirm({
          title: T("set.agents.squadNoneTitle"),
          message: T("set.agents.squadNoneMsg", { name }),
          confirmText: T("set.agents.squadNoneOk"),
          cancelText: T("common.cancel"),
        });
      } catch (_) { ok = false; }
      if (!ok) { K.afterWrite({ ok: false }); return; }
    }
    return K.handle().change((d) => {
      const i = K.asArr(d.squads).findIndex((x) => x && x.name === name);
      if (i < 0) throw K.gone(name);
      const cur = d.squads[i];
      let members = K.asArr(cur.members);
      members = value === "none" ? members.slice(0, 1) : members.filter((m) => m !== value);
      d.squads[i] = K.M.applySquadEdit(cur, { leader: value, members });
    }).then(K.afterWrite);
  }

  async function saveSquadGeneral(p, init, v, canRename) {
    const name = p.name;
    // The server lower-cases squad names: a shipped "Coding" is not renamed by
    // saving its description, only a different name is a rename.
    const typed = canRename ? str(v.name).trim().toLowerCase() : name.toLowerCase();
    const renamed = typed !== name.toLowerCase();
    const newName = renamed ? typed : name;
    if (renamed) {
      const e = K.nameError(newName, K.asArr(K.docOf().squads).filter((x) => x && x.name !== name));
      if (e) return K.invalid(e);
    }
    const ch = K.changedValues(init, v);
    const edit = {};
    if ("description" in ch) edit.description = str(ch.description).trim();
    if (renamed) p.renaming = name;
    let res;
    try {
      res = await K.handle().save((d) => {
        const i = K.asArr(d.squads).findIndex((x) => x && x.name === name);
        if (i < 0) throw K.gone(name);
        d.squads[i] = K.M.applySquadEdit(d.squads[i], edit);
        if (renamed) {
          const next = K.M.renameSquad(d, name, newName);
          for (const k of Object.keys(d)) delete d[k];
          Object.assign(d, next);
        }
      });
    } finally {
      if (p.renaming === name) {
        const ok = res && res.ok;
        setTimeout(() => {
          p.renaming = null;
          if (ok) K.go({ section: "agents", item: "squad:" + newName });
          else changed();
        }, 0);
      }
    }
    return K.afterWrite(res);
  }

  function paintSquad(host, name) {
    const s = K.squadOf(name);
    if (!s || !page) return;
    const p = page;
    const system = name.toLowerCase() === SYSTEM;
    const ro = leaderless(s);
    const router = name.toLowerCase() === K.routerName();
    const agents = enabledAgents();

    // General: name, description, then the Hidden toggle (never locked).
    const init = { name, description: str(s.description) };
    const gen = K.el("div", "sx-agent-general");
    const blk = K.keyed("squad-general", OS.ui.editBlock({
      fields: [
        { key: "name", label: T("common.name"), value: name, hint: system ? T("set.squad.defaultNameHint") : "" },
        { key: "description", label: T("common.description"), kind: "textarea", rows: 2, value: init.description, placeholder: T("set.squad.descPlaceholder") },
      ],
      onSave: (v) => saveSquadGeneral(p, init, v, !system && !ro),
    }));
    if (system || ro) blk.querySelector("input").disabled = true;
    gen.appendChild(blk);
    const hidden = OS.ui.toggleField({
      label: T("set.agents.squadHidden"),
      hint: T("set.agents.squadHiddenHint"),
      checked: !!s.hidden,
      onChange: (on) => changeSquad(name, { hidden: on ? true : undefined }),
    });
    hidden.dataset.keepEnabled = "1";
    gen.appendChild(hidden);

    // Leader
    const leaderBox = K.el("div", "sx-agent-leader");
    const leaders = agents.filter(isLeaderAgent).map((a) => a.name);
    const cur = ro ? "none" : s.leader;
    const lopts = K.withSelected(leaders, ro ? [] : [s.leader]).map((n) => ({ value: n, label: n }));
    if (!system) lopts.unshift({ value: "none", label: T("set.squad.leaderNone") });
    leaderBox.appendChild(OS.ui.selectField({
      label: T("set.squad.leader"),
      hint: ro ? T("set.squad.leaderlessHint") : "",
      value: cur,
      options: lopts,
      onChange: (v) => chooseLeader(name, s, v),
    }));

    // Members: chips, one only on a leaderless squad.
    const members = K.asArr(s.members);
    const known = agents.map((a) => a.name).filter((n) => n !== s.leader);
    const mnames = K.withSelected(known, members);
    const membersBox = K.chipsField({
      hint: ro ? T("set.squad.membersHintLeaderless") : T("set.squad.membersHint"),
      options: mnames.map((n) => {
        const a = K.agentOf(n);
        return { value: n, label: n, tip: a && a.description ? String(a.description) : "" };
      }),
      selected: members,
      empty: T("set.agents.noMembers"),
      exclusive: ro ? (v) => mnames.filter((n) => n !== v) : undefined,
      onChange: (next) => changeSquad(name, { members: next }),
    });

    const blocks = [
      { title: T("set.agents.block.general"), el: gen },
      { title: T("set.squad.leader"), el: leaderBox },
      { title: T("set.squad.members"), el: membersBox },
    ];
    if (ro) for (const b of blocks) K.lockBlock(b.el);

    const it = { name };
    const badges = K.squadBadges(it);
    const menu = [];
    if (!ro && !system && !router) {
      menu.push({
        label: T("set.agents.delete"), danger: true,
        onClick: async () => { await K.deleteSquad(it); },
      });
    }
    const pg = OS.ui.detailPage(host, {
      crumbs: K.crumbs([{ label: name }]),
      title: name,
      badges,
      description: ro ? T("set.agents.squadReadonly") : "",
      blocks,
      menu,
    });
    pg.classList.add("sx-agent-page");
  }

  // =========================== plugin page ===========================

  function paintPlugin(host, name) {
    const p = (K.src.plugins || []).find((x) => x.name === name);
    if (!p) return;
    const about = K.el("div", "sx-agent-general");
    const info = (label, value) => {
      const w = K.el("div", "sx-field");
      w.appendChild(K.el("div", "sx-field-label", label));
      w.appendChild(K.el("div", "sx-meta", value));
      return w;
    };
    if (p.version) about.appendChild(info(T("set.agents.plugin.version"), p.version));
    if (p.description) about.appendChild(info(T("common.description"), p.description));
    if (p.squad) about.appendChild(info(T("set.agents.plugin.squad"), p.squad));
    about.appendChild(OS.ui.toggleField({
      label: T("set.agents.enabled"),
      checked: !!p.enabled,
      onChange: async () => { await K.togglePlugin(p); if (page && page.kind === "plugin") repaint(page); },
    }));

    const agents = K.el("div", "sx-rows-list");
    const names = K.asArr(p.agents);
    if (!names.length) agents.appendChild(K.el("div", "sx-meta", T("set.agents.plugin.noAgents")));
    for (const an of names) {
      const a = K.agentOf(an);
      const meta = a ? [a.model_ref || T("set.agents.inherit"), K.asArr(a.tools).length + " tools"].join(" · ") : "";
      agents.appendChild(OS.ui.rowEl({
        icon: K.icons.agent,
        name: an,
        badges: a && a.enabled === false ? [{ text: T("set.agents.badge.disabled"), tone: "warn" }] : [],
        meta,
        onOpen: () => K.go({ section: "agents", item: "agent:" + an }),
      }));
    }

    const mcp = K.el("div", "sx-agent-connectors");
    const servers = K.asArr(p.mcp_servers);
    mcp.appendChild(K.el("div", "sx-meta", servers.length ? servers.join(", ") : T("set.agents.plugin.noMcp")));

    OS.ui.detailPage(host, {
      crumbs: K.crumbs([{ label: name }]),
      title: name,
      badges: [{ text: T(p.enabled ? "set.plugins.enabled" : "set.plugins.disabled"), tone: p.enabled ? "info" : "neutral" }],
      blocks: [
        { title: T("set.agents.plugin.about"), el: about },
        { title: T("set.agents.tab.agents") + " (" + names.length + ")", el: agents },
        { title: T("set.agents.mcpServers"), el: mcp },
      ],
    });
  }

  // =========================== fleet page ===========================

  const EYE = `<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M1 12s4-8 11-8 11 8 11 8-4 8-11 8-11-8-11-8z"/><circle cx="12" cy="12" r="3"/></svg>`;

  // Turns a block's text input into a secret field: password type, a
  // show/hide button and a Test button probing the key server-side.
  function secretize(input, provider) {
    input.type = "password";
    input.autocomplete = "off";
    input.spellcheck = false;
    const row = K.el("div", "sx-secret-row");
    input.replaceWith(row);
    row.appendChild(input);
    const eye = K.el("button", "sx-action sx-secret-eye");
    eye.type = "button";
    eye.setAttribute("aria-label", T("set.env.showHide"));
    eye.setAttribute("data-tip", T("set.env.showHide"));
    eye.innerHTML = EYE;
    eye.addEventListener("click", () => { input.type = input.type === "password" ? "text" : "password"; });
    const test = K.el("button", "sx-action", T("set.env.testKey"));
    test.type = "button";
    const status = K.el("div", "sx-test-status");
    status.setAttribute("role", "status");
    test.addEventListener("click", async () => {
      test.disabled = true;
      status.className = "sx-test-status";
      status.textContent = T("set.env.testKeyTesting");
      try {
        const r = await apiFetch("/api/providers/websearch-test", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ provider, key: input.value }),
        });
        let j = {};
        try { j = await r.json(); } catch (_) { /* no body */ }
        if (r.ok && j.ok) {
          status.className = "sx-test-status is-ok";
          status.textContent = T("set.env.testKeyOk");
        } else {
          status.className = "sx-test-status is-fail";
          status.textContent = T("set.env.testKeyFail", { error: j.error || r.statusText || "HTTP " + r.status });
        }
      } catch (e) {
        status.className = "sx-test-status is-fail";
        status.textContent = T("set.env.testKeyFail", { error: (e && e.message) || String(e) });
      } finally { test.disabled = false; }
    });
    row.appendChild(eye);
    row.appendChild(test);
    row.insertAdjacentElement("afterend", status);
  }

  // setKeys writes the touched top-level keys: an empty value removes the key.
  function writeKeys(edit, o) {
    return K.handle().save((d) => {
      for (const k of Object.keys(edit)) {
        if (edit[k] === "" || edit[k] == null) delete d[k];
        else d[k] = edit[k];
      }
    }, o).then(K.afterWrite);
  }

  function paintFleet(host) {
    const doc = K.docOf();
    const keysInit = { serper_key: str(doc.serper_key), serpapi_key: str(doc.serpapi_key) };
    const keys = K.keyed("fleet-keys", OS.ui.editBlock({
      fields: [
        { key: "serper_key", label: "serper_key", value: keysInit.serper_key },
        { key: "serpapi_key", label: "serpapi_key", value: keysInit.serpapi_key },
      ],
      onSave: async (v) => {
        const ch = K.changedValues(keysInit, v);
        const edit = {};
        for (const k of Object.keys(ch)) edit[k] = str(ch[k]).trim();
        return writeKeys(edit, {
          confirm: {
            title: T("set.agents.fleet.confirmTitle"),
            message: T("set.agents.fleet.confirmMsg"),
            confirmText: T("common.save"),
            cancelText: T("common.cancel"),
          },
        });
      },
    }));
    const inputs = keys.querySelectorAll("input");
    secretize(inputs[0], "serper");
    secretize(inputs[1], "serpapi");

    const rtInit = {
      bash_timeout_seconds: doc.bash_timeout_seconds == null ? "" : str(doc.bash_timeout_seconds),
      mcp_config_path: str(doc.mcp_config_path),
      permissions_config_path: str(doc.permissions_config_path),
    };
    const runtime = K.keyed("fleet-runtime", OS.ui.editBlock({
      fields: [
        { key: "bash_timeout_seconds", label: "bash_timeout_seconds", value: rtInit.bash_timeout_seconds, hint: T("set.agents.fleet.bashHint") },
        { key: "mcp_config_path", label: "mcp_config_path", value: rtInit.mcp_config_path, hint: T("set.agents.fleet.mcpPathHint") },
        { key: "permissions_config_path", label: "permissions_config_path", value: rtInit.permissions_config_path, hint: T("set.agents.fleet.permPathHint") },
      ],
      onSave: async (v) => {
        const ch = K.changedValues(rtInit, v);
        const edit = {};
        for (const k of Object.keys(ch)) {
          const t = str(ch[k]).trim();
          if (k === "bash_timeout_seconds") {
            if (t && !/^\d+$/.test(t)) return K.invalid(T("set.agents.err.timeout"));
            edit[k] = t ? Number(t) : "";
          } else edit[k] = t;
        }
        return writeKeys(edit);
      },
    }));

    const more = K.el("div", "sx-agent-general");
    more.appendChild(K.el("p", "settings-hint sx-conn-line", T("set.agents.fleet.more")));
    const jsonBtn = K.el("button", "sx-action", T("set.agents.editJson"));
    jsonBtn.type = "button";
    jsonBtn.addEventListener("click", () => K.go({ section: "agents", item: "json:agent" }));
    more.appendChild(jsonBtn);

    OS.ui.detailPage(host, {
      crumbs: K.crumbs([{ label: T("set.agents.fleet") }]),
      title: T("set.agents.fleet"),
      description: T("set.agents.fleet.desc"),
      blocks: [
        { title: T("set.agents.fleet.keys"), el: keys },
        { title: T("set.agents.fleet.runtime"), el: runtime },
        { el: more },
      ],
    });
  }

  OS.agentsPages = { init, render, changed, leave };
})();
