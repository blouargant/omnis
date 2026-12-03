// The Settings navigation model: which sections the menu shows, in what order
// and grouping, and how the ids of the old flat menu map onto them.
//
// Each item: {id, icon, legacy}. `icon` is a short key the shell maps to an
// SVG; `legacy` lists the ids of the old flat menu this section absorbed, so a
// saved or linked id still lands on the right place.
// Loaded before settings.js (window global) and by the node tests (module.exports).

(function () {
  "use strict";

  const NAV_GROUPS = [
    { key: "overview", items: [
      { id: "overview", icon: "overview", legacy: [] },
    ] },
    { key: "you", items: [
      { id: "preferences", icon: "preferences", legacy: [] },
    ] },
    { key: "use", items: [
      { id: "connectors", icon: "connectors", legacy: ["mcp", "a2a"] },
      { id: "agents", icon: "agents", legacy: ["agent"] },
      { id: "skills", icon: "skills", legacy: [] }, // rewritten: the old id "skills" is its own
      { id: "automations", icon: "automations", legacy: [] }, // rewritten: the old id "automation" is an alias
    ] },
    { key: "admin", items: [
      { id: "models", icon: "models", legacy: [] }, // rewritten: the old id "models" is its own
      { id: "permissions", icon: "permissions", legacy: [] }, // rewritten: the old id "permissions" is its own
      { id: "hooks", icon: "hooks", legacy: [] }, // rewritten: the old id "hooks" is its own
      { id: "registries", icon: "registries", legacy: [] }, // rewritten: the old id "registries" is its own
    ] },
    { key: "help", items: [
      { id: "documentation", icon: "documentation", legacy: [] }, // rewritten: the old id "documentation" is its own
    ] },
  ];

  // Old ids that are not a `legacy` entry of any item but still resolve (the
  // former Appearance section, folded into Preferences with no legacy id kept).
  // A value may name a tab of its section ({section, tab}): the old Commands
  // editor opens the Commands tab of Skills & commands.
  const EXTRA_ALIASES = {
    appearance: "preferences", squads: "agents", plugins: "agents",
    "user-commands": { section: "skills", tab: "commands" },
    automation: "automations",
  };

  const FALLBACK_SECTION = "overview";

  function sectionIds() {
    const out = [];
    for (const g of NAV_GROUPS) for (const it of g.items) out.push(it.id);
    return out;
  }

  function resolveSection(id) {
    for (const g of NAV_GROUPS) {
      for (const it of g.items) {
        if (it.id === id) {
          return { section: it.id, legacy: it.legacy.length ? it.legacy[0] : null };
        }
        if (it.legacy.includes(id)) return { section: it.id, legacy: id };
      }
    }
    if (Object.prototype.hasOwnProperty.call(EXTRA_ALIASES, id)) {
      const a = EXTRA_ALIASES[id];
      if (typeof a === "object") return { section: a.section, legacy: null, tab: a.tab };
      return { section: a, legacy: null };
    }
    return { section: FALLBACK_SECTION, legacy: null };
  }

  const nav = { NAV_GROUPS, sectionIds, resolveSection };

  if (typeof module !== "undefined" && module.exports) module.exports = nav;
  else {
    window.OmnisSettings = window.OmnisSettings || {};
    window.OmnisSettings.nav = nav;
  }
})();
