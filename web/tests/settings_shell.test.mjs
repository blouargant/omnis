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
