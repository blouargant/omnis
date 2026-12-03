// Registries model: pure helpers for the Registries section. No DOM.
// window.OmnisSettings.registriesModel + module.exports.
(function () {
  "use strict";

  const arr = (v) => (Array.isArray(v) ? v : []);

  const KINDS = [
    { id: "skills", labelKey: "set.reg.kind.skills", base: "/api/skills/remotes", listKey: "skills", detail: "skill", content: "markdown" },
    { id: "agents", labelKey: "set.reg.kind.agents", base: "/api/agents/remotes", listKey: "agents", detail: "agent", content: "agent" },
    { id: "squads", labelKey: "set.reg.kind.squads", base: "/api/squads-registry/remotes", listKey: "squads", detail: "squad", content: "json" },
    { id: "mcp", labelKey: "set.reg.kind.mcp", base: "/api/mcp/remotes", listKey: "tools", detail: "tool", content: "mcp" },
    { id: "a2a", labelKey: "set.reg.kind.a2a", base: "/api/a2a/remotes", listKey: "agents", detail: "agent", content: "json" },
    { id: "commands", labelKey: "set.reg.kind.commands", base: "/api/commands/remotes", listKey: "commands", detail: "command", content: "markdown" },
    { id: "permissions", labelKey: "set.reg.kind.permissions", base: "/api/permissions-registry/remotes", listKey: "permissions", detail: "permission", content: "json" },
  ];

  // Accepts a kind object or its id.
  function kindOf(k) {
    const id = k && typeof k === "object" ? k.id : k;
    return KINDS.find((x) => x.id === id);
  }

  const enc = (s) => encodeURIComponent(String(s));
  const encPath = (p) => String(p || "").split("/").map(encodeURIComponent).join("/");

  function browseUrl(kind, regId) {
    return kindOf(kind).base + "/" + enc(regId) + "/browse";
  }
  function detailUrl(kind, regId, item) {
    const k = kindOf(kind);
    const it = item || {};
    const dir = it.dirPath != null ? it.dirPath : it.dir_path;
    const readme = it.hasReadme != null ? it.hasReadme : it.has_readme;
    const seg = k.id === "mcp" && readme ? "readme" : k.detail;
    return k.base + "/" + enc(regId) + "/" + seg + "/" + encPath(dir);
  }
  function installUrl(kind, regId, dirPath) {
    return kindOf(kind).base + "/" + enc(regId) + "/install/" + encPath(dirPath);
  }

  function registryItems(remotes, opts) {
    const t = (opts && opts.t) || ((k) => k);
    return arr(remotes).map((r) => {
      const kinds = arr(r.kinds).length ? r.kinds : r.kind ? [r.kind] : [];
      return {
        id: r.id, name: r.name || r.url || r.id, url: r.url, provider: r.provider,
        kinds, hasToken: !!r.has_token,
        meta: kinds.map((id) => { const k = kindOf(id); return k ? t(k.labelKey) : id; }).join(" · "),
      };
    });
  }

  function extraOf(kindId, it) {
    switch (kindId) {
      case "skills": return { author: it.author || "", tags: arr(it.tags) };
      case "agents": return { tools: arr(it.tools), model: it.model || "", skills: arr(it.skills), mcpServers: arr(it.mcp_servers), builtin: !!it.builtin };
      case "squads": return { leader: it.leader || "", members: arr(it.members) };
      case "mcp": return { type: it.type || "" };
      case "a2a": return { url: it.url || "" };
      case "commands": return { argumentHint: it.argument_hint || "" };
      case "permissions": return { rules: it.rules };
      default: return {};
    }
  }

  function browseItems(kind, body) {
    const k = kindOf(kind);
    const all = arr(body && body[k.listKey]);
    const isSentinel = (it) => it && (it.dir_path === "__truncated__" || it.name === "__truncated__");
    const truncated = all.some(isSentinel);
    const list = all.filter((it) => !isSentinel(it));
    const order = [];
    const by = new Map();
    for (const it of list) {
      const g = it.group || "";
      if (!by.has(g)) { by.set(g, []); order.push(g); }
      by.get(g).push({
        name: it.name || String(it.dir_path || "").split("/").filter(Boolean).pop() || "",
        dirPath: it.dir_path, description: it.description || "",
        installed: !!it.installed, format: it.format || "", hasReadme: !!it.has_readme,
        extra: extraOf(k.id, it),
      });
    }
    order.sort((a, b) => (a === "" ? -1 : b === "" ? 1 : 0)); // ungrouped first, rest stable
    return { groups: order.map((g) => ({ label: g, items: by.get(g) })), count: list.length, truncated };
  }

  // Read lazily (R1): the shared safe renderer lives in skills-model.js.
  function skillsModel() {
    if (typeof module !== "undefined" && module.exports) return require("./skills-model.js");
    return window.OmnisSettings && window.OmnisSettings.skillsModel;
  }

  function prettyJson(s) {
    try { return JSON.stringify(JSON.parse(s), null, 2); } catch (_) { return String(s == null ? "" : s); }
  }

  // body: the raw content string, or a {content} detail response.
  function renderContent(kind, item, body, markedLib) {
    const k = kindOf(kind);
    const it = item || {};
    const raw = body && typeof body === "object" ? body.content : body;
    const md = k.content === "markdown" ||
      (k.content === "agent" && it.format === "claude") ||
      (k.content === "mcp" && !!(it.hasReadme != null ? it.hasReadme : it.has_readme));
    if (md) return { html: skillsModel().renderSafeMarkdown(markedLib, raw) };
    return { text: prettyJson(raw) };
  }

  function installBody(kind, opts) {
    return kindOf(kind).id === "agents" ? { enable: !!(opts && opts.enable) } : undefined;
  }

  function installResult(kind, res, opts) {
    const t = (opts && opts.t) || ((k) => k);
    const r = res || {};
    const warnings = arr(r.warnings).map(String);
    if (r.enable_error) warnings.push(t("set.reg.enableFailed", { error: r.enable_error }));
    const added = r.added !== false;
    return {
      name: r.name || "", added, warnings, deps: arr(r.installed_deps),
      message: !added ? "set.reg.alreadyPresent" : warnings.length ? "set.reg.installedWarn" : "set.reg.installed",
    };
  }

  const needsReload = (kind) => kindOf(kind).id !== "skills";

  function registriesSearchEntries(remotes, opts) {
    return registryItems(remotes, opts).map((it) => ({
      label: it.name,
      path: [it.name],
      keywords: [it.url, it.provider, it.meta].filter(Boolean),
      route: { section: "registries", item: "registry:" + it.id },
    }));
  }

  const api = { KINDS, kindOf, browseUrl, detailUrl, installUrl, registryItems, browseItems,
    renderContent, installBody, installResult, needsReload, registriesSearchEntries };
  if (typeof module !== "undefined" && module.exports) {
    module.exports = api;
    return;
  }
  (window.OmnisSettings = window.OmnisSettings || {}).registriesModel = api;
})();
