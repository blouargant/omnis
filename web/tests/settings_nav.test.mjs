// The Settings navigation model: the section list in menu order, and the
// mapping from legacy section ids (the old flat menu) to the new sections.
import { test } from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const { sectionIds, resolveSection, NAV_GROUPS } = require("../settings/nav.js");

test("sections are listed in menu order", () => {
  assert.deepEqual(sectionIds(), [
    "overview", "preferences", "connectors", "agents", "skills", "automations",
    "models", "permissions", "hooks", "registries", "documentation",
  ]);
});

test("nav groups keep their grouping", () => {
  assert.deepEqual(NAV_GROUPS.map((g) => g.key), ["overview", "you", "use", "admin", "help"]);
  assert.deepEqual(NAV_GROUPS[2].items.map((i) => i.id), ["connectors", "agents", "skills", "automations"]);
});

test("a legacy id with no new home maps to the section that absorbed it", () => {
  assert.deepEqual(resolveSection("appearance"), { section: "preferences", legacy: null });
});

test("legacy ids keep their old name as legacy", () => {
  assert.deepEqual(resolveSection("agent"), { section: "agents", legacy: "agent" });
  assert.deepEqual(resolveSection("a2a"), { section: "connectors", legacy: "a2a" });
});

test("the old commands id opens the Commands tab of Skills & commands", () => {
  assert.deepEqual(resolveSection("user-commands"), { section: "skills", legacy: null, tab: "commands" });
  assert.deepEqual(resolveSection("skills"), { section: "skills", legacy: null });
});

test("a new id maps to itself, with its first legacy id", () => {
  assert.deepEqual(resolveSection("connectors"), { section: "connectors", legacy: "mcp" });
  assert.deepEqual(resolveSection("overview"), { section: "overview", legacy: null });
});

test("the old models id lands on the rewritten models section", () => {
  assert.deepEqual(resolveSection("models"), { section: "models", legacy: null });
});

test("the old permissions id lands on the rewritten permissions section", () => {
  assert.deepEqual(resolveSection("permissions"), { section: "permissions", legacy: null });
});

test("the old hooks id lands on the rewritten hooks section", () => {
  assert.deepEqual(resolveSection("hooks"), { section: "hooks", legacy: null });
});

test("the old documentation id lands on the rewritten documentation section", () => {
  assert.deepEqual(resolveSection("documentation"), { section: "documentation", legacy: null });
});

test("the old registries id lands on the rewritten registries section", () => {
  assert.deepEqual(resolveSection("registries"), { section: "registries", legacy: null });
});

test("the old squads and plugins ids land on the agents section", () => {
  assert.deepEqual(resolveSection("squads"), { section: "agents", legacy: null });
  assert.deepEqual(resolveSection("plugins"), { section: "agents", legacy: null });
});

test("the old automation id lands on the rewritten automations section", () => {
  assert.deepEqual(resolveSection("automation"), { section: "automations", legacy: null });
  assert.deepEqual(resolveSection("automations"), { section: "automations", legacy: null });
});

test("an unknown id falls back to overview", () => {
  assert.deepEqual(resolveSection("nope"), { section: "overview", legacy: null });
});
