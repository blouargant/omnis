import { test } from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const M = require("../settings/permissions-model.js");

test("constants", () => {
  assert.deepEqual(M.TIERS, ["deny", "ask", "allow"]);
  assert.equal(M.MODES.length, 6);
});

test("canonical sorts keys", () => {
  assert.equal(M.canonical({ b: 1, a: 2 }), '{"a":2,"b":1}');
});

test("ruleText", () => {
  assert.equal(M.ruleText("Bash(ls)"), "Bash(ls)");
  assert.equal(M.ruleText({ rule: "Read" }), "Read");
  assert.equal(M.ruleText({ regex: "^x$" }), "/^x$/");
});

test("applyRuleEdit regex keeps other keys", () => {
  assert.deepEqual(
    M.applyRuleEdit({ regex: "a", reason: "r", tools: ["Bash"], cwd: "/p" },
      { pattern: "/b/", reason: "r", tools: ["Bash"], cwd: "/p" }),
    { regex: "b", reason: "r", tools: ["Bash"], cwd: "/p" });
});

test("applyRuleEdit string stays string unless extras", () => {
  assert.equal(M.applyRuleEdit("Read", { pattern: "Edit", reason: "", tools: [], cwd: "" }), "Edit");
  assert.deepEqual(M.applyRuleEdit("Read", { pattern: "Edit", reason: "why", tools: [], cwd: "" }),
    { rule: "Edit", reason: "why" });
  assert.deepEqual(M.applyRuleEdit({ rule: "Read" }, { pattern: "Read", reason: "", tools: [], cwd: "" }),
    { rule: "Read" });
});

test("applyRuleEdit switches rule/regex, keeps unknown keys, drops empties", () => {
  assert.deepEqual(
    M.applyRuleEdit({ rule: "a", reason: "x", extra: 1 }, { pattern: "/re/", reason: "", tools: [], cwd: "" }),
    { regex: "re", extra: 1 });
  assert.deepEqual(
    M.applyRuleEdit({ regex: "a", extra: 1 }, { pattern: "Read", reason: "", tools: [], cwd: "" }),
    { rule: "Read", extra: 1 });
});

const doc = () => ({ permissions: { defaultMode: "default", allow: ["Read", { rule: "Edit", reason: "r" }], deny: ["Bash(rm *)"] } });

test("ruleItems looks origins up by identity and handles missing", () => {
  const d = doc();
  const it = M.ruleItems(d, { "permissions.allow": { [M.canonical("Read")]: "system" } }, {});
  assert.equal(it.allow[0].origin, "system");
  assert.equal(it.allow[0].shipped, true);
  assert.equal(it.allow[1].origin, "user");
  assert.equal(it.allow[1].shipped, false);
  assert.equal(it.allow[1].reason, "r");
  assert.equal(it.allow[1].key, M.canonical({ rule: "Edit", reason: "r" }));
  assert.deepEqual(it.ask, []);
  const no = M.ruleItems(d, undefined, {});
  assert.equal(no.deny[0].origin, "user");
  assert.equal(no.deny[0].shipped, false);
  assert.equal(no.deny[0].tier, "deny");
  assert.deepEqual(M.ruleItems(null, null, {}), { deny: [], ask: [], allow: [] });
});

// The review's repro: deny = [S1, S2 (system), U1]; after deleting S1 the
// origins hold S2 and U1 only. The Undo restores S1 in front: S2 must still
// read as shipped (it used to shift onto U1's "user" slot).
test("ruleItems origins survive a reordered list (Undo)", () => {
  const origins = { "permissions.deny": { [M.canonical("S2")]: "system", [M.canonical("U1")]: "user" } };
  const restored = { permissions: { deny: ["S1", "S2", "U1"] } };
  const it = M.ruleItems(restored, origins, {});
  assert.deepEqual(it.deny.map((r) => r.origin), ["user", "system", "user"]);
  assert.equal(it.deny[1].shipped, true);
  // An edited shipped rule is a new identity: user, not shipped.
  const edited = { permissions: { deny: [{ rule: "S2", reason: "x" }] } };
  assert.equal(M.ruleItems(edited, origins, {}).deny[0].shipped, false);
});

test("findRule", () => {
  const d = doc();
  assert.equal(M.findRule(d, "allow", M.canonical("Read")), "Read");
  assert.equal(M.findRule(d, "ask", M.canonical("Read")), null);
});

test("mutators do not mutate and add no stray keys", () => {
  const d = doc();
  const snap = JSON.stringify(d);
  const r = M.removeRule(d, "allow", M.canonical("Read"));
  assert.equal(JSON.stringify(d), snap);
  assert.deepEqual(r.permissions.allow, [{ rule: "Edit", reason: "r" }]);
  assert.equal("ask" in r.permissions, false);
  const e = M.addRule({}, "ask", "Read");
  assert.deepEqual(e, { permissions: { ask: ["Read"] } });
  const s = M.setRules(d, "ask", ["X"]);
  assert.equal(JSON.stringify(d), snap);
  assert.deepEqual(s.permissions.ask, ["X"]);
});

test("addRule twice adds once", () => {
  let d = M.addRule(doc(), "ask", { rule: "Z", reason: "q" });
  d = M.addRule(d, "ask", { reason: "q", rule: "Z" });
  assert.equal(d.permissions.ask.length, 1);
});

test("moveRule keeps shape and leaves old tier", () => {
  const d = doc();
  const rule = { rule: "Edit", reason: "r" };
  const m = M.moveRule(d, "allow", M.canonical(rule), "ask");
  assert.deepEqual(m.permissions.ask, [rule]);
  assert.deepEqual(m.permissions.allow, ["Read"]);
  assert.notEqual(M.findRule(d, "allow", M.canonical(rule)), null);
});

test("search entries", () => {
  const e = M.permissionsSearchEntries(doc(), { t: (k) => "T:" + k });
  assert.equal(e.length, 4);
  assert.ok(e.some((x) => x.label === "Bash(rm *)"));
  assert.ok(e.some((x) => x.label.startsWith("T:")));
  assert.equal(e[0].route.section, "permissions");
  const deny = e.find((x) => x.label === "Bash(rm *)");
  assert.equal(deny.route.item, "rule:deny:" + M.canonical("Bash(rm *)"));
});
