// Pure helpers of the Settings list widgets.
import { test } from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const { groupItems, filterItems } = require("../settings/ui.js");

test("groupItems keeps input order inside each group", () => {
  const items = [
    { n: "a", g: "active" }, { n: "b", g: "inactive" },
    { n: "c", g: "attention" }, { n: "d", g: "active" },
  ];
  const out = groupItems(items, (i) => i.g);
  assert.deepEqual(out.attention.map((i) => i.n), ["c"]);
  assert.deepEqual(out.active.map((i) => i.n), ["a", "d"]);
  assert.deepEqual(out.inactive.map((i) => i.n), ["b"]);
});

test("filterItems ignores case and diacritics", () => {
  const items = [{ name: "Thème sombre" }, { name: "Langue" }];
  assert.deepEqual(filterItems(items, "THEME", ["name"]), [items[0]]);
});

test("filterItems with an empty query returns everything", () => {
  const items = [{ name: "x" }, { name: "y" }];
  assert.deepEqual(filterItems(items, "", ["name"]), items);
  assert.deepEqual(filterItems(items, "  ", ["name"]), items);
});

const { cleanList, cleanMap } = require("../settings/ui.js");

test("cleanList trims, drops empties, undefined when nothing is left", () => {
  assert.deepEqual(cleanList([" a ", "", "b"]), ["a", "b"]);
  assert.equal(cleanList(["", " "]), undefined);
  assert.equal(cleanList([]), undefined);
});

test("cleanMap drops empty keys, undefined when empty", () => {
  assert.deepEqual(cleanMap([["K", "v"], ["", ""]]), { K: "v" });
  assert.equal(cleanMap([]), undefined);
  assert.equal(cleanMap([[" ", "x"]]), undefined);
});
