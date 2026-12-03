// Skills model: pure helpers for the Skills & commands section. No DOM.
// window.OmnisSettings.skillsModel + module.exports.
(function () {
  "use strict";

  const arr = (v) => (Array.isArray(v) ? v : []);
  const isObj = (v) => !!v && typeof v === "object" && !Array.isArray(v);
  const lc = (s) => String(s == null ? "" : s).trim().toLowerCase();

  function skillUsers(skillName, agents) {
    const out = [];
    for (const a of arr(agents)) {
      if (!isObj(a) || !a.name || a.enabled === false) continue;
      const skills = arr(a.skills);
      const named = skills.some((s) => lc(s) === lc(skillName));
      const sees = skills.length === 0 && arr(a.tools).some((t) => lc(t) === "skill");
      if (named || sees) out.push(a.name);
    }
    return out;
  }

  const firstLine = (s) => String(s || "").split("\n")[0].trim().slice(0, 120);

  function skillItems(input) {
    const { skills, agents } = input || {};
    return arr(skills).filter((s) => isObj(s) && s.name).map((s) => {
      const usedBy = skillUsers(s.name, agents);
      const missing = arr(s.requires).filter((r) => r && r.present === false).map((r) => r.command);
      const item = {
        id: "skill:" + s.name, kind: "skill", name: s.name,
        meta: firstLine(s.description), layer: s.layer || "",
        shadows: !!s.shadows, deletable: !!s.deletable,
        state: missing.length ? "attention" : usedBy.length ? "active" : "inactive",
        usedBy,
      };
      if (missing.length) { item.reason = "requires"; item.missing = missing; }
      return item;
    });
  }

  const byName = (a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0);
  const bare = (s) => String(s || "").replace(/^\//, "");

  function commandItems(input) {
    const { commands, builtins } = input || {};
    const users = arr(commands).filter((c) => isObj(c) && c.name).map((c) => ({
      id: "command:" + c.name, kind: "command", name: c.name,
      meta: c.description || "", state: "active", args: c.args || "",
    })).sort(byName);
    const bs = arr(builtins).filter(isObj).map((b) => {
      const name = bare(b.name || b.cmd);
      return {
        id: "builtin:" + name, kind: "builtin", name,
        meta: b.description || b.desc || "", state: "active", section: b.kind || "",
      };
    }).filter((b) => b.name).sort(byName);
    return users.concat(bs);
  }

  function skillActions(item, detail) {
    const src = Object.assign({}, item || {}, detail || {});
    const deletable = !!src.deletable;
    const shadows = !!src.shadows;
    return { canDelete: deletable && !shadows, canRevert: deletable && shadows };
  }

  function skillsSearchEntries(items) {
    return arr(items).map((it) => ({
      label: it.name,
      path: [it.kind === "skill" ? "Skills" : "Commands", it.name],
      keywords: [it.meta].filter(Boolean),
      route: { section: "skills", item: it.id },
    }));
  }

  const api = { skillUsers, skillItems, commandItems, skillActions, skillsSearchEntries };
  if (typeof module !== "undefined" && module.exports) {
    module.exports = api;
    return;
  }
  (window.OmnisSettings = window.OmnisSettings || {}).skillsModel = api;
})();
