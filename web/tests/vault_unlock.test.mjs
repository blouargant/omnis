import { test } from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";
const { autoOpen, lockedWithSecrets, upcoming } = createRequire(import.meta.url)("../vault-unlock.js");

const locked = { exists: true, unlocked: false, needed: ["nas"], secrets: [{ name: "nas" }] };

test("the dialog opens by itself only when a task needs a locked vault", () => {
  assert.equal(autoOpen(locked, new Set()), true);
  assert.equal(autoOpen({ ...locked, needed: [] }, new Set(), true), false);
  assert.equal(autoOpen({ ...locked, unlocked: true }, new Set(), true), false);
  assert.equal(autoOpen(null, new Set(), true), false);
});

test("once dismissed it stays closed until a new request or another password", () => {
  assert.equal(autoOpen(locked, new Set(["nas"])), false);
  assert.equal(autoOpen(locked, new Set(["nas"]), true), true);
  assert.equal(autoOpen({ ...locked, needed: ["db", "nas"] }, new Set(["nas"])), true);
});

test("the menu entry shows when unlocking is of use", () => {
  assert.equal(lockedWithSecrets(locked), true);
  assert.equal(lockedWithSecrets({ ...locked, secrets: [] }), false);
  assert.equal(lockedWithSecrets({ exists: false, secrets: [] }), false);
});

test("tasks to come are announced only while nothing waits and the vault is locked", () => {
  const st = { ...locked, needed: [], schedules: [{ id: "a" }, { id: "b" }] };
  assert.equal(upcoming(st, new Set()).length, 2);
  assert.deepEqual(upcoming(st, new Set(["a"])), [{ id: "b" }]);
  assert.deepEqual(upcoming({ ...st, unlocked: true }, new Set()), []);
  assert.deepEqual(upcoming({ ...st, needed: ["nas"] }, new Set()), []);
});
