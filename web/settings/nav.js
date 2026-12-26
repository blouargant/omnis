// The Settings navigation model: which sections the menu shows, in what order
// and grouping, and how the ids of the old flat menu map onto them.
//
// Each item: {id, icon, subEntries?}. `icon` is a short key the shell maps to an
// SVG; `subEntries` lists old editor ids (labels settings.menu.<id>) the menu
// search offers as their own results, opening the section.
// Loaded before the other settings modules (window global) and by the node
// tests (module.exports).

(function () {
  "use strict";

  const NAV_GROUPS = [
    { key: "overview", items: [
      { id: "overview", icon: "overview" },
    ] },
    { key: "you", items: [
      { id: "preferences", icon: "preferences" },
    ] },
    { key: "use", items: [
      { id: "connectors", icon: "connectors", subEntries: ["mcp", "a2a"] },
      { id: "agents", icon: "agents" },
      { id: "skills", icon: "skills" },
      { id: "automations", icon: "automations" },
    ] },
    { key: "admin", items: [
      { id: "models", icon: "models" },
      { id: "permissions", icon: "permissions" },
      { id: "secrets", icon: "secrets" },
      { id: "hooks", icon: "hooks" },
      { id: "registries", icon: "registries" },
    ] },
    { key: "help", items: [
      { id: "documentation", icon: "documentation" },
    ] },
  ];

  // Ids of the old flat menu that are not a section id, and where they land.
  // A value may name a tab of its section ({section, tab}): the old Commands
  // editor opens the Commands tab of Skills & commands.
  const ALIASES = {
    mcp: "connectors", a2a: "connectors",
    agent: "agents", squads: "agents", plugins: "agents",
    appearance: "preferences",
    "user-commands": { section: "skills", tab: "commands" },
    automation: "automations",
  };

  const FALLBACK_SECTION = "overview";

  function sectionIds() {
    const out = [];
    for (const g of NAV_GROUPS) for (const it of g.items) out.push(it.id);
    return out;
  }

  // resolveSection maps a section id, or an old one, to {section, tab?}; an
  // unknown id lands on the Overview.
  function resolveSection(id) {
    if (sectionIds().includes(id)) return { section: id };
    if (Object.prototype.hasOwnProperty.call(ALIASES, id)) {
      const a = ALIASES[id];
      return typeof a === "object" ? { section: a.section, tab: a.tab } : { section: a };
    }
    return { section: FALLBACK_SECTION };
  }

  const nav = { NAV_GROUPS, sectionIds, resolveSection };

  if (typeof module !== "undefined" && module.exports) module.exports = nav;
  else {
    window.OmnisSettings = window.OmnisSettings || {};
    window.OmnisSettings.nav = nav;
  }
})();
