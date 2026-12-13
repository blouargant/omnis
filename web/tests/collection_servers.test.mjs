import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const { serverRows, selectionChanged, newlyAdded, needsConfirm, conflictText, serversView, selectedNames, confirmKind } = require("../collection-servers.js");

const t = (k, v) => (v ? `${k}:${JSON.stringify(v)}` : k);

test("rows: declared servers sorted, checked case-insensitively", () => {
  const rows = serverRows([{ name: "zeta" }, { name: "Alpha" }, { name: "mid" }], ["alpha", "ZETA"]);
  assert.deepEqual(rows, [
    { name: "Alpha", checked: true },
    { name: "mid", checked: false },
    { name: "zeta", checked: true },
  ]);
});

test("rows: a stored name that is no longer declared is not listed", () => {
  assert.deepEqual(serverRows([{ name: "a" }], ["a", "gone"]), [{ name: "a", checked: true }]);
});

test("selectionChanged ignores order and case", () => {
  assert.equal(selectionChanged(["a", "B"], ["b", "A"]), false);
  assert.equal(selectionChanged(["a"], ["a", "b"]), true);
  assert.equal(selectionChanged(undefined, []), false);
});

test("newlyAdded keeps only servers absent from the initial list", () => {
  assert.deepEqual(newlyAdded(["a"], ["a", "B", "c"]), ["B", "c"]);
});

test("needsConfirm: conflicts, or a newly added unchecked server only", () => {
  assert.equal(needsConfirm({ conflicts: [], unchecked: [] }, ["x"]), false);
  assert.equal(needsConfirm({ conflicts: [{ server: "x", with: "y" }], unchecked: [] }, ["x"]), true);
  assert.equal(needsConfirm({ conflicts: [{ server: "y", with: "X" }], unchecked: [] }, ["x"]), true);
  assert.equal(needsConfirm({ conflicts: [], unchecked: ["x"] }, ["x"]), true);
  assert.equal(needsConfirm({ conflicts: [], unchecked: ["old"] }, ["x"]), false);
  assert.equal(needsConfirm(null, ["x"]), false);
});

test("conflictText names each conflict and the unchecked new servers", () => {
  const txt = conflictText(
    { conflicts: [
      { server: "a", with: "b", kind: "url" },
      { server: "c", with: "d", kind: "tools", tools: ["t1", "t2"] },
    ], unchecked: ["e", "old"] },
    ["a", "c", "e"],
    t,
  );
  assert.match(txt, /collections.servers.conflictUrl:\{"server":"a","with":"b"\}/);
  assert.match(txt, /collections.servers.conflictTools:\{"server":"c","with":"d","tools":"t1, t2"\}/);
  assert.match(txt, /collections.servers.unchecked:\{"servers":"e"\}/);
  assert.doesNotMatch(txt, /old/);
});

test("needsConfirm: a conflict between servers already accepted does not prompt again", () => {
  const res = { conflicts: [{ server: "a", with: "b", kind: "url" }], unchecked: [] };
  assert.equal(needsConfirm(res, ["c"]), false);
  assert.equal(needsConfirm(res, []), false);
  assert.doesNotMatch(conflictText(res, ["c"], t), /conflictUrl/);
});

test("serversView: a failed read of the collections shows an error, no boxes", () => {
  assert.deepEqual(serversView({ statusOk: true, collectionsOk: false, servers: [{ name: "a" }], stored: [] }), { kind: "error", rows: [] });
  assert.deepEqual(serversView({ statusOk: false, collectionsOk: true, servers: [], stored: [] }), { kind: "error", rows: [] });
  assert.deepEqual(serversView({ statusOk: true, collectionsOk: true, servers: [], stored: [] }), { kind: "empty", rows: [] });
  assert.deepEqual(serversView({ statusOk: true, collectionsOk: true, servers: [{ name: "b" }, { name: "A" }], stored: ["b"] }),
    { kind: "rows", rows: [{ name: "A", checked: false }, { name: "b", checked: true }] });
});

test("selectedNames: checked names in alphabetical order (the runtime's precedence)", () => {
  assert.deepEqual(selectedNames({ zeta: true, Alpha: true, mid: false }), ["Alpha", "zeta"]);
});

test("confirmKind: overlap when a new conflict exists, unchecked when only tools could not be checked", () => {
  assert.equal(confirmKind({ conflicts: [{ server: "x", with: "y" }], unchecked: ["x"] }, ["x"]), "conflict");
  assert.equal(confirmKind({ conflicts: [], unchecked: ["x"] }, ["x"]), "unchecked");
  assert.equal(confirmKind({ conflicts: [{ server: "a", with: "b" }], unchecked: ["x"] }, ["x"]), "unchecked");
});
