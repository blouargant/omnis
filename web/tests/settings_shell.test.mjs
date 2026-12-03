// Pure routing part of the Settings shell: what Escape does.
import { test } from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const { nextEscapeAction } = require("../settings/shell.js");

const none = { nestedDialog: false, dropdownOpen: false, drawerOpen: false, searchText: "", inDetail: false };

test("a nested dialog owns Escape even when everything else is set", () => {
  assert.equal(nextEscapeAction({ nestedDialog: true, dropdownOpen: true, drawerOpen: true, searchText: "x", inDetail: true }), "nested");
});

test("priority: dropdown, then drawer, then search, then detail", () => {
  assert.equal(nextEscapeAction({ ...none, dropdownOpen: true, drawerOpen: true, searchText: "x", inDetail: true }), "dropdown");
  assert.equal(nextEscapeAction({ ...none, drawerOpen: true, searchText: "x", inDetail: true }), "drawer");
  assert.equal(nextEscapeAction({ ...none, searchText: "x", inDetail: true }), "clearSearch");
});

test("only inDetail goes back to the list", () => {
  assert.equal(nextEscapeAction({ ...none, inDetail: true }), "back");
});

test("nothing set closes the dialog", () => {
  assert.equal(nextEscapeAction(none), "close");
  assert.equal(nextEscapeAction({ ...none, searchText: "   " }), "close");
});

const { isDetailRoute, menuEntries } = require("../settings/shell.js");

test("a route is a detail page only on a registered section", () => {
  assert.equal(isDetailRoute({ section: "overview", item: "x" }, true), true);
  // An Overview row landing on a bridged section names an item it ignores.
  assert.equal(isDetailRoute({ section: "connectors", item: "aiforge" }, false), false);
  assert.equal(isDetailRoute({ section: "overview", item: null }, true), false);
  const action = nextEscapeAction({ ...none, inDetail: isDetailRoute({ section: "models", item: "scw" }, false) });
  assert.equal(action, "close");
});

test("menuEntries adds one entry per sub-entry of an item", () => {
  const labels = {
    "settings.navGroup.use": "Use", "settings.nav.connectors": "Connectors", "settings.nav.agents": "Agents & squads",
    "settings.menu.mcp": "MCP", "settings.menu.a2a": "A2A", "settings.menu.connectors": "Connectors",
  };
  const T = (k) => labels[k] || k;
  const groups = [{ key: "use", items: [
    { id: "connectors", subEntries: ["mcp", "a2a", "connectors"] },
    { id: "agents" },
  ] }];
  const entries = menuEntries(groups, T);
  const by = Object.fromEntries(entries.map((e) => [e.label, e]));
  assert.deepEqual(by.MCP.route, { section: "connectors" });
  assert.deepEqual(by.MCP.path, ["Connectors"]);
  assert.deepEqual(by.A2A.route, { section: "connectors" });
  // A sub-entry named like its section adds nothing.
  assert.equal(entries.filter((e) => e.label === "Connectors").length, 1);
  assert.deepEqual(by.Connectors.route, { section: "connectors" });
  assert.deepEqual(by.Connectors.path, ["Use"]);
  assert.deepEqual(by["Agents & squads"].route, { section: "agents" });
});

const { allowLeave } = require("../settings/shell.js");

test("allowLeave: a refused confirmation keeps the route", async () => {
  let asked = 0;
  const no = async () => { asked++; return false; };
  assert.equal(await allowLeave(true, no), false);
  assert.equal(asked, 1);
});

test("allowLeave: same route or accepted confirmation lets go", async () => {
  let asked = 0;
  const no = async () => { asked++; return false; };
  assert.equal(await allowLeave(false, no), true);
  assert.equal(asked, 0);
  assert.equal(await allowLeave(true, async () => true), true);
  assert.equal(await allowLeave(true, null), true);
});

const { requireRestart } = require("../settings/shell.js");

test("requireRestart sets the sticky flag and shows the restart banner", () => {
  const store = {};
  const storage = { setItem: (k, v) => { store[k] = v; } };
  let shown = 0;
  requireRestart(storage, { requireRestart: () => { shown++; } });
  assert.equal(store.agent_toolkit_restart_required, "1");
  assert.equal(shown, 1);
  // Without a banner or storage it still does not throw.
  requireRestart(null, null);
});

const { shouldWarnOnUnload } = require("../settings/shell.js");

test("shouldWarnOnUnload warns only while an edit block is dirty", () => {
  assert.equal(shouldWarnOnUnload(() => true), true);
  assert.equal(shouldWarnOnUnload(() => false), false);
  assert.equal(shouldWarnOnUnload(undefined), false);
  assert.equal(shouldWarnOnUnload(() => { throw new Error("x"); }), false);
});
