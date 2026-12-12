// Archive dialog helpers: restore count, the archived-sessions filter, badges.
import { test } from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const { defaultRestoreCount, clampRestore, filterOptions, statusBadgeKey } = require("../archive-model.js");

test("defaultRestoreCount offers at most ten", () => {
  assert.equal(defaultRestoreCount(3), 3);
  assert.equal(defaultRestoreCount(10), 10);
  assert.equal(defaultRestoreCount(25), 10);
  assert.equal(defaultRestoreCount(0), 0);
  assert.equal(defaultRestoreCount(-4), 0);
  assert.equal(defaultRestoreCount(NaN), 0);
  assert.equal(defaultRestoreCount(undefined), 0);
});

test("clampRestore keeps an integer within [0, restorable]", () => {
  assert.equal(clampRestore(-1, 4), 0);
  assert.equal(clampRestore(9, 4), 4);
  assert.equal(clampRestore(2.7, 4), 2);
  assert.equal(clampRestore("3", 4), 3);
  assert.equal(clampRestore("x", 4), 0);
  assert.equal(clampRestore(2, -1), 0);
});

test("filterOptions: All, General, then active, archived, deleted, by name", () => {
  const t = (k) => "[" + k + "]";
  const rows = [
    { name: "zeta", status: "deleted", count: 1 },
    { name: "Beta", status: "archived", count: 2 },
    { name: "General", status: "general", count: 5 },
    { name: "alpha", status: "archived", count: 1 },
    { name: "Omega", status: "active", count: 3 },
    { name: "delta", status: "active", count: 1 },
    { name: "eta", status: "deleted", count: 4 },
  ];
  const opts = filterOptions(rows, t);
  assert.deepEqual(opts.map((o) => o.value), ["", "General", "delta", "Omega", "alpha", "Beta", "eta", "zeta"]);
  assert.equal(opts[0].label, "[archive.filter.all]");
  assert.equal(opts[1].status, "general");
  assert.equal(opts[4].status, "archived");
  assert.ok(opts[1].label.includes("[collections.general]"));
  assert.ok(opts[2].label.includes("delta"));
});

test("filterOptions tolerates missing input", () => {
  const opts = filterOptions(null, (k) => k);
  assert.deepEqual(opts.map((o) => o.value), [""]);
});

test("statusBadgeKey only for archived and deleted", () => {
  assert.equal(statusBadgeKey("archived"), "archive.status.archived");
  assert.equal(statusBadgeKey("deleted"), "archive.status.deleted");
  assert.equal(statusBadgeKey("active"), null);
  assert.equal(statusBadgeKey("general"), null);
  assert.equal(statusBadgeKey(undefined), null);
});
