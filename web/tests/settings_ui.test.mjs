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

// ---- editBlock custom kind (minimal fake DOM) ----
function fakeEl(tag) {
  const n = {
    tagName: tag.toUpperCase(), isConnected: true, children: [], className: "", hidden: false, listeners: {},
    classList: { add() {} }, textContent: "", style: {},
    appendChild(c) { n.children.push(c); return c; },
    addEventListener(ev, fn) { (n.listeners[ev] = n.listeners[ev] || []).push(fn); },
    setAttribute() {},
  };
  return n;
}

test("editBlock custom kind round-trips and marks dirty", async () => {
  globalThis.document = { createElement: fakeEl, addEventListener() {}, removeEventListener() {} };
  globalThis.window = globalThis.window || { addEventListener() {}, removeEventListener() {} };
  const ui = require("../settings/ui.js");
  let v = "a";
  let cb = null;
  const control = {
    node: fakeEl("div"),
    get: () => v,
    set: (x) => { v = x; },
    onInput: (fn) => { cb = fn; },
  };
  let saved = null;
  const blk = ui.editBlock({
    fields: [{ key: "c", label: "C", kind: "custom", control: () => control }],
    onSave: async (vals) => { saved = vals; return { ok: true }; },
  });
  assert.equal(ui.pageDirty(), false);
  v = "b"; cb();
  assert.equal(ui.pageDirty(), true);
  blk.sxReset();
  assert.equal(v, "a");
  assert.equal(ui.pageDirty(), false);
  v = "z"; cb();
  assert.equal(ui.pageDirty(), true);
  const actions = blk.children.find((c) => c.className === "sx-edit-actions");
  await Promise.all(actions.children[0].listeners.click.map((f) => f()));
  assert.deepEqual(saved, { c: "z" });
  assert.equal(ui.pageDirty(), false);
});

const { emptyMode } = require("../settings/ui.js");
test("emptyMode: items shown → none", () => assert.equal(emptyMode(3, 2, true), "none"));
test("emptyMode: no items + empty state → empty", () => assert.equal(emptyMode(0, 0, true), "empty"));
test("emptyMode: no items, no empty state → nomatch", () => assert.equal(emptyMode(0, 0, false), "nomatch"));
test("emptyMode: filter hides everything → nomatch", () => assert.equal(emptyMode(4, 0, true), "nomatch"));

test("draftChanges keeps only the fields that differ from the saved values", () => {
  const ui = require("../settings/ui.js");
  const initial = { url: "old", scopes: ["a"], headers: [["A", "1"]], deferred: "auto" };
  const values = { url: "old", scopes: ["a", "b"], headers: [["A", "1"]], deferred: "off" };
  assert.deepEqual(ui.draftChanges(initial, values), { scopes: ["a", "b"], deferred: "off" });
  assert.deepEqual(ui.draftChanges(initial, { ...initial }), {});
});
