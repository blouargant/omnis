// The Settings navigation model: the section list in menu order, and the
// mapping from the old section ids (the old flat menu) to the new sections.
import { test } from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const { sectionIds, resolveSection, NAV_GROUPS } = require("../settings/nav.js");

test("sections are listed in menu order", () => {
  assert.deepEqual(sectionIds(), [
    "overview", "preferences", "connectors", "agents", "skills", "automations",
    "models", "permissions", "secrets", "hooks", "registries", "documentation",
  ]);
});

test("nav groups keep their grouping", () => {
  assert.deepEqual(NAV_GROUPS.map((g) => g.key), ["overview", "you", "use", "admin", "help"]);
  assert.deepEqual(NAV_GROUPS[2].items.map((i) => i.id), ["connectors", "agents", "skills", "automations"]);
});
// Every old openSection id lands where it landed before the old editors were
// removed (recorded on that code): same section, same tab.
const OLD_IDS = {
  agent: { section: "agents" },
  squads: { section: "agents" },
  plugins: { section: "agents" },
  mcp: { section: "connectors" },
  a2a: { section: "connectors" },
  models: { section: "models" },
  skills: { section: "skills" },
  "user-commands": { section: "skills", tab: "commands" },
  automation: { section: "automations" },
  permissions: { section: "permissions" },
  hooks: { section: "hooks" },
  registries: { section: "registries" },
  documentation: { section: "documentation" },
  appearance: { section: "preferences" },
  preferences: { section: "preferences" },
};
for (const [id, want] of Object.entries(OLD_IDS)) {
  test(`old id "${id}" lands on ${want.section}${want.tab ? " › " + want.tab : ""}`, () => {
    assert.deepEqual(resolveSection(id), want);
  });
}

test("every section id maps to itself", () => {
  for (const id of sectionIds()) assert.deepEqual(resolveSection(id), { section: id });
});

test("an unknown id falls back to overview", () => {
  assert.deepEqual(resolveSection("nope"), { section: "overview" });
});
