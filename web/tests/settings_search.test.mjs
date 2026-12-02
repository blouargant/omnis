// Settings search: ranking and diacritic-insensitive matching.
import { test } from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const { searchEntries } = require("../settings/search.js");

const entries = [
  { label: "Thème" },
  { label: "Notifications" },
  { label: "Mode de permission par défaut", keywords: ["theme"] },
];
const labels = (q, limit) => searchEntries(entries, q, limit).map((e) => e.label);

test("diacritics and keywords match, label first", () => {
  assert.deepEqual(labels("theme"), ["Thème", "Mode de permission par défaut"]);
});
test("case-insensitive prefix", () => assert.deepEqual(labels("THÈ"), ["Thème", "Mode de permission par défaut"]));
test("no match", () => assert.deepEqual(labels("z"), []));
test("empty query yields nothing", () => assert.deepEqual(labels("  "), []));
test("ranks prefix > word start > substring > path/keyword; ties keep order", () => {
  const e = [
    { label: "Dark theme" }, { label: "The end" }, { label: "Bathe" },
    { label: "Other", path: ["Theme group"] }, { label: "Theme b" },
  ];
  assert.deepEqual(searchEntries(e, "the").map((x) => x.label),
    ["The end", "Theme b", "Dark theme", "Bathe", "Other"]);
});
test("limit", () => {
  const e = Array.from({ length: 30 }, (_, i) => ({ label: "item " + i }));
  assert.equal(searchEntries(e, "item").length, 20);
  assert.equal(searchEntries(e, "item", 5).length, 5);
});
