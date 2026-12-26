// Documentation model: pure helpers for the Documentation section. No DOM.
// window.OmnisSettings.docsModel + module.exports.
(function () {
  "use strict";

  // Ordered list of the markdown files served from /assets/docs/ (web/docs/).
  // `group` partitions the list; labels are translated (set.docs.page.<id>,
  // set.docs.group.<group>), the document text itself stays English.
  const PAGES = [
    { id: "about", file: "00-about.md", group: "about" },
    { id: "getting-started", file: "01-getting-started.md", group: "webui" },
    { id: "composer", file: "02-composer.md", group: "webui" },
    { id: "sessions", file: "03-sessions.md", group: "webui" },
    { id: "settings-panel", file: "04-settings-panel.md", group: "webui" },
    { id: "themes", file: "05-themes.md", group: "webui" },
    { id: "architecture", file: "10-architecture.md", group: "core" },
    { id: "skills-concept", file: "11-skills.md", group: "core" },
    { id: "learning-recall", file: "20-learning-and-recall.md", group: "core" },
    { id: "agents-settings", file: "19-agents.md", group: "core" },
    { id: "mcp-concept", file: "12-mcp.md", group: "core" },
    { id: "a2a", file: "17-a2a.md", group: "core" },
    { id: "commands", file: "18-commands.md", group: "core" },
    { id: "agent-md", file: "21-agent-md.md", group: "core" },
    { id: "permissions-concept", file: "13-permissions.md", group: "core" },
    { id: "passwords", file: "24-passwords.md", group: "core" },
    { id: "hooks-concept", file: "22-hooks.md", group: "core" },
    { id: "plugins-concept", file: "23-plugins.md", group: "core" },
    { id: "config", file: "14-config.md", group: "core" },
    { id: "providers", file: "15-providers.md", group: "core" },
    { id: "env-vars", file: "16-env-vars.md", group: "core" },
  ].map((p) => Object.assign({ labelKey: "set.docs.page." + p.id }, p));

  function pageById(id) {
    return PAGES.find((p) => p.id === id) || PAGES[0];
  }

  // groups -> [{label, pages}] in page order, each group once.
  function groups(opts) {
    const t = (opts && opts.t) || ((k) => k);
    const out = [];
    for (const p of PAGES) {
      let g = out.find((x) => x.key === p.group);
      if (!g) { g = { key: p.group, label: t("set.docs.group." + p.group), pages: [] }; out.push(g); }
      g.pages.push(p);
    }
    return out.map(({ label, pages }) => ({ label, pages }));
  }

  // linkTarget maps a relative href onto a documentation page; null for
  // anything else (a scheme, //host, an unknown file, a bare #anchor).
  function linkTarget(href) {
    if (typeof href !== "string") return null;
    const h = href.trim();
    if (!h || /^[a-z][a-z0-9+.-]*:/i.test(h) || h.startsWith("//") || h.startsWith("#")) return null;
    const m = /^(?:\.\/)?([^/?#]+)(?:#(.*))?$/.exec(h);
    if (!m) return null;
    const page = PAGES.find((p) => p.file === m[1]);
    if (!page) return null;
    let anchor = m[2] || "";
    try { anchor = decodeURIComponent(anchor); } catch (_) { /* keep raw */ }
    return { page: page.id, anchor };
  }

  function docsSearchEntries(opts) {
    const t = (opts && opts.t) || ((k) => k);
    return PAGES.map((p) => ({
      label: t(p.labelKey),
      path: [],
      keywords: [p.file],
      route: { section: "documentation", item: "doc:" + p.id },
    }));
  }

  const api = { PAGES, pageById, groups, linkTarget, docsSearchEntries };
  if (typeof module !== "undefined" && module.exports) {
    module.exports = api;
    return;
  }
  (window.OmnisSettings = window.OmnisSettings || {}).docsModel = api;
})();
