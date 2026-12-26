// The Overview page of the Settings dialog: what needs attention (broken
// sign-ins, unreachable providers, a pending update/restart, failing event
// subscriptions…) and one tile per domain. collectAttention and tiles are
// pure and exported for the node tests (module.exports).
// Loaded after settings/shell.js (it registers with the shell).
(function () {
  "use strict";

  // tr with an English fallback, so the pure helpers also run under node.
  function T(key, vars, fallback) {
    if (typeof tr === "function") return tr(key, vars);
    return String(fallback || key).replace(/\{(\w+)\}/g, (_, k) => (vars && vars[k] != null ? vars[k] : ""));
  }
  function TN(key, n, one, other) {
    if (typeof trN === "function") return trN(key, n);
    return String(n === 1 ? one : other).replace("{count}", n);
  }

  const asArr = (x) => (Array.isArray(x) ? x : []);
  const ERROR_KINDS = ["provider", "warning"];
  // Skills-sync statuses the server sets (internal/mcpskills/scheduler.go statusError)
  // that need no action from the user: they clear on their own.
  const SKILLS_PASSIVE_ERRORS = [
    "The server is not loaded yet",
    "No user has a credential for this server yet",
  ];

  // A configuration warning that names a squad opens that squad's page.
  function warningRoute(w, agents) {
    if (typeof w !== "string") return { section: "agents" };
    const m = /squad "([^"]+)"/.exec(w);
    if (m) return { section: "agents", item: "squad:" + m[1] };
    for (const q of w.match(/"([^"]+)"/g) || []) {
      const n = q.slice(1, -1);
      if (asArr(agents).includes(n)) return { section: "agents", item: "agent:" + n };
    }
    return { section: "agents" };
  }

  function collectAttention(src) {
    src = src || {};
    const out = [];
    const signIn = new Set();
    for (const s of asArr(src.oauth && src.oauth.servers)) {
      if (s.state !== "needs_auth") continue;
      signIn.add(s.name);
      out.push({
        kind: "oauth",
        title: T("set.overview.att.oauth", { server: s.name }, "Sign in to {server}"),
        detail: s.url || "",
        actionLabel: T("set.overview.act.signIn", null, "Sign in"),
        route: { section: "connectors", item: "mcp:" + s.name },
        action: "signIn",
        server: s.name,
      });
    }
    for (const p of asArr(src.health && src.health.providers)) {
      if (p.ok !== false) continue;
      out.push({
        kind: "provider",
        title: T("set.overview.att.provider", { provider: p.ref }, "Provider {provider} is unreachable"),
        detail: p.error || "",
        actionLabel: T("set.overview.act.open", null, "Open"),
        route: { section: "models", item: "provider:" + p.ref },
      });
    }
    if (src.update && src.update.available) {
      out.push({
        kind: "update",
        title: T("set.overview.att.update", { version: src.update.latest || "" }, "Update available: {version}"),
        detail: src.update.current ? T("set.overview.att.updateFrom", { version: src.update.current }, "Installed: {version}") : "",
        actionLabel: T("set.overview.act.update", null, "Update"),
        action: "update",
        latest: src.update.latest || "",
        releaseUrl: src.update.release_url || "",
      });
    }
    for (const s of asArr(src.eventSubs && src.eventSubs.subscriptions)) {
      if (!["needs_sign_in", "needs_input", "error"].includes(s.status)) continue;
      out.push({
        kind: "subscription",
        title: T("set.overview.att.sub", { server: s.server, event: s.event }, "Event subscription {server}/{event} is stuck"),
        detail: s.last_error || s.status,
        actionLabel: T("set.overview.act.retry", null, "Retry"),
        route: { section: "automations", item: "event:" + s.id },
        action: "retrySub",
        id: s.id,
      });
    }
    for (const s of asArr(src.mcpSkills && src.mcpSkills.servers)) {
      // A server already listed for sign-in syncs its skills once signed in.
      if (!s.last_error || signIn.has(s.server) || SKILLS_PASSIVE_ERRORS.includes(s.last_error)) continue;
      out.push({
        kind: "mcpSkills",
        title: T("set.overview.att.skills", { server: s.server }, "Skills sync failed for {server}"),
        detail: s.last_error,
        actionLabel: T("set.overview.act.open", null, "Open"),
        route: { section: "connectors", item: "mcp:" + s.server },
      });
    }
    for (const w of asArr(src.configWarnings)) {
      out.push({
        kind: "warning",
        title: T("set.overview.att.warning", null, "Configuration warning"),
        detail: typeof w === "string" ? w : JSON.stringify(w),
        actionLabel: T("set.overview.act.open", null, "Open"),
        route: warningRoute(w, src.agentNames),
      });
    }
    // Saved passwords are out of reach of scheduled tasks until it is unlocked.
    if (src.secrets && src.secrets.exists && !src.secrets.unlocked && asArr(src.secrets.secrets).length) {
      out.push({
        kind: "secrets",
        title: T("set.overview.att.secrets", null, "The password vault is locked"),
        detail: T("set.overview.att.secretsDetail", null, "Scheduled tasks cannot use your saved passwords until you unlock it."),
        actionLabel: T("set.overview.act.open", null, "Open"),
        route: { section: "secrets" },
      });
    }
    if (src.restartPending) {
      out.push({
        kind: "restart",
        title: T("set.overview.att.restart", null, "A restart is needed to apply a change"),
        detail: "",
        actionLabel: T("set.overview.act.restart", null, "Restart"),
        action: "restart",
      });
    }
    return out;
  }

  function countHooks(hooks) {
    let n = 0;
    const ev = (hooks && hooks.hooks) || {};
    for (const k of Object.keys(ev)) {
      for (const m of asArr(ev[k])) n += asArr(m && m.hooks).length;
    }
    return n;
  }
  const keyCount = (o) => (o && typeof o === "object" && !Array.isArray(o) ? Object.keys(o).length : 0);

  function tiles(s) {
    s = s || {};
    const out = [];
    if (s.agent) {
      const agents = asArr(s.agent.agents).length;
      const squads = asArr(s.agent.squads).filter((q) => !q.hidden).length;
      out.push({
        section: "agents", title: T("settings.nav.agents", null, "Agents & squads"),
        line: TN("set.overview.tile.agents", agents, "{count} agent", "{count} agents") + " · " +
          TN("set.overview.tile.squads", squads, "{count} squad", "{count} squads"),
      });
    }
    if (s.mcp || s.a2a) {
      const n = keyCount(s.mcp && s.mcp.servers) + keyCount(s.a2a && s.a2a.agents);
      const k = asArr(s.oauth && s.oauth.servers).filter((x) => x.state === "needs_auth").length;
      let line = TN("set.overview.tile.connectors", n, "{count} connector", "{count} connectors");
      if (k > 0) line += " · " + T("set.overview.tile.reconnect", { count: k }, "{count} to reconnect");
      out.push({ section: "connectors", title: T("settings.nav.connectors", null, "Connectors"), line });
    }
    if (s.models) {
      const n = keyCount(s.models.models);
      const k = asArr(s.health && s.health.providers).filter((p) => p.ok === false).length;
      let line = TN("set.overview.tile.models", n, "{count} model", "{count} models");
      if (k > 0) line += " · " + TN("set.overview.tile.unreachable", k, "{count} provider unreachable", "{count} providers unreachable");
      out.push({ section: "models", title: T("settings.nav.models", null, "Models"), line });
    }
    if (s.permissions || s.hooks) {
      const mode = (s.permissions && s.permissions.permissions && s.permissions.permissions.defaultMode) || "default";
      out.push({
        section: "permissions", title: T("set.overview.tile.security", null, "Security"),
        line: T("set.overview.tile.mode", { mode }, "Mode: {mode}") + " · " +
          TN("set.overview.tile.hooks", countHooks(s.hooks), "{count} hook", "{count} hooks"),
      });
    }
    return out;
  }

  if (typeof module !== "undefined" && module.exports) {
    module.exports = { collectAttention, tiles };
    return;
  }

  const OS = (window.OmnisSettings = window.OmnisSettings || {});

  // A failed fetch (network, non-2xx, 503 without a watcher, dev-build update…)
  // just drops that source.
  async function getJSON(path) {
    try {
      const r = await apiFetch(path);
      if (!r.ok) return undefined;
      return await r.json();
    } catch (_) { return undefined; }
  }
  const data = (j) => (j && j.data !== undefined ? j.data : undefined);

  // The fast sources: everything but the provider health probe, which may take
  // up to 12 s (one unreachable provider) and is fetched on its own.
  async function fetchFast() {
    const [oauth, update, eventSubs, mcpSkills, agent, mcp, a2a, models, permissions, hooks, secrets] = await Promise.all([
      getJSON("/api/mcp/oauth"), getJSON("/api/update/status"),
      getJSON("/api/event-subscriptions"), getJSON("/api/mcp/skills"), getJSON("/api/config/parsed/agent"),
      getJSON("/api/config/parsed/mcp"), getJSON("/api/config/parsed/a2a"), getJSON("/api/config/parsed/models"),
      getJSON("/api/config/parsed/permissions"), getJSON("/api/config/parsed/hooks"),
      getJSON("/api/secrets"),
    ]);
    let restartPending = false;
    try { restartPending = localStorage.getItem("agent_toolkit_restart_required") === "1"; } catch (_) { /* no storage */ }
    return { oauth, update, eventSubs, mcpSkills, agent, mcp, a2a, models, permissions, hooks, secrets, restartPending };
  }

  // view builds what the page shows. Until the health probe has answered
  // (healthDone false) it has no provider rows and no Models tile.
  function view(f, health, healthDone) {
    return {
      attention: collectAttention({
        oauth: f.oauth, health, update: f.update, eventSubs: f.eventSubs, mcpSkills: f.mcpSkills, secrets: f.secrets,
        restartPending: f.restartPending, configWarnings: f.agent && f.agent.warnings,
        agentNames: asArr(data(f.agent) && data(f.agent).agents).map((a) => a && a.name),
      }),
      tiles: tiles({
        agent: data(f.agent), mcp: data(f.mcp), a2a: data(f.a2a), models: healthDone ? data(f.models) : undefined,
        permissions: data(f.permissions), hooks: data(f.hooks), oauth: f.oauth, health,
      }),
    };
  }

  function el(tag, cls, text) {
    const e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text != null) e.textContent = text;
    return e;
  }

  const go = (route) => OS.shell && OS.shell.go(route);

  async function runAction(it, rerender) {
    if (it.action === "signIn") {
      if (typeof window.mcpOAuthConnect === "function") await window.mcpOAuthConnect(it.server);
    } else if (it.action === "update") {
      await openUpdate(it);
    } else if (it.action === "restart") {
      const R = window.OmnisSettings && window.OmnisSettings.restart;
      if (R) await R.restartServer();
    } else if (it.action === "retrySub") {
      try {
        const r = await apiFetch("/api/event-subscriptions/" + encodeURIComponent(it.id), {
          method: "PATCH", body: JSON.stringify({ paused: false }),
        });
        if (!r.ok) {
          const j = await r.json().catch(() => ({}));
          OS.ui.toast(j.error || "HTTP " + r.status);
          return;
        }
      } catch (e) {
        OS.ui.toast(String((e && e.message) || e));
        return;
      }
      // The retry polls once; give the new status a moment to show.
      setTimeout(rerender, 1500);
    } else if (it.route) go(it.route);
  }

  // openUpdateDialog (app.js) is silent without its own update status, so make
  // sure it has one; if the dialog still cannot open, say where the release is.
  async function openUpdate(it) {
    if (typeof checkForUpdate === "function") { try { await checkForUpdate(); } catch (_) { /* ignore */ } }
    const before = document.querySelectorAll(".ui-modal-overlay").length;
    if (typeof openUpdateDialog === "function") openUpdateDialog();
    if (document.querySelectorAll(".ui-modal-overlay").length > before) return;
    OS.ui.toast(T("set.overview.updateAvailable", { version: it.latest, url: it.releaseUrl },
      "A newer version ({version}) is available: {url}"), { timeoutMs: 12000 });
  }

  let current = null; // {host}: the page on screen, for refresh()
  let renderSeq = 0;
  function refresh() {
    if (current && current.host.isConnected) render(current.host);
  }

  const WARN_ICON = `<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M10.3 3.9L1.8 18a2 2 0 0 0 1.7 3h17a2 2 0 0 0 1.7-3L13.7 3.9a2 2 0 0 0-3.4 0z"/><line x1="12" y1="9" x2="12" y2="13"/><line x1="12" y1="17" x2="12.01" y2="17"/></svg>`;

  // render paints the fast sources at once, then repaints with the provider
  // rows and the Models tile when the health probe answers — only if this page
  // is still the one on screen.
  async function render(host) {
    const seq = ++renderSeq;
    current = { host };
    host.innerHTML = "";
    host.appendChild(el("div", "sx-meta", T("set.overview.loading", null, "Loading…")));
    const healthP = getJSON("/api/providers/health");
    const fast = await fetchFast();
    const live = () => seq === renderSeq && host.isConnected;
    if (!live()) return;
    paint(host, view(fast, undefined, false));
    // Not awaited: the shell's go() resolves once the first paint is done.
    healthP.then((health) => { if (live()) paint(host, view(fast, health, true)); });
  }

  function paint(host, res) {
    host.innerHTML = "";
    const page = el("div", "sx-overview");
    if (res.attention.length) {
      const sec = el("section", "sx-group");
      sec.appendChild(el("h3", "sx-group-title", T("set.list.attention", null, "Needs attention")));
      for (const it of res.attention) {
        const isError = ERROR_KINDS.includes(it.kind);
        sec.appendChild(OS.ui.rowEl({
          icon: WARN_ICON,
          name: it.title,
          badges: [{
            text: isError ? T("set.overview.badge.error", null, "Error") : T("set.overview.badge.warn", null, "Warning"),
            tone: isError ? "error" : "warn",
          }],
          meta: it.detail,
          action: { label: it.actionLabel, onClick: () => runAction(it, () => render(host)) },
          onOpen: it.route ? () => go(it.route) : null,
        }));
      }
      page.appendChild(sec);
    }
    const grid = el("div", "sx-tiles");
    for (const t of res.tiles) {
      const b = el("button", "sx-tile-card");
      b.type = "button";
      b.appendChild(el("span", "sx-tile-title", t.title));
      b.appendChild(el("span", "sx-tile-line", t.line));
      b.addEventListener("click", () => go({ section: t.section }));
      grid.appendChild(b);
    }
    page.appendChild(grid);
    host.appendChild(page);
  }

  OS.overview = { refresh };
  if (OS.shell) {
    OS.shell.registerSection("overview", { render, title: () => T("settings.nav.overview", null, "Overview") });
  }
})();
