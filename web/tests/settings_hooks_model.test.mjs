import { test } from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const m = require("../settings/hooks-model.js");
const { canonical } = require("../settings/permissions-model.js");

const shipped = () => ({
  hooks: {
    PreToolUse: [{
      matcher: "Bash",
      hooks: [{
        type: "command",
        command: 'python3 "${OMNIS_SYSTEM_CONFIG_DIR:-/etc/omnis}/hooks/k8s-validate.py"',
        timeout: 60,
        fail_closed: true,
      }],
    }],
  },
});

test("matcherMeaning", () => {
  assert.equal(m.matcherMeaning("PreToolUse"), "tool");
  assert.equal(m.matcherMeaning("PostToolUse"), "tool");
  assert.equal(m.matcherMeaning("PreCompact"), "trigger");
  assert.equal(m.matcherMeaning("SubagentStop"), "agent");
  assert.equal(m.matcherMeaning("Stop"), null);
  assert.equal(m.EVENTS.length, 9);
});

test("hookItems reads the shipped entry with its origin", () => {
  const doc = shipped();
  const items = m.hookItems(doc, { "hooks.PreToolUse": { [canonical(doc.hooks.PreToolUse[0])]: "system" } }, {});
  const it = items.PreToolUse[0];
  assert.equal(it.key, canonical(doc.hooks.PreToolUse[0]));
  assert.equal(it.matcher, "Bash");
  assert.equal(it.failClosed, true);
  assert.equal(it.shipped, true);
  assert.equal(it.origin, "system");
  assert.equal(it.commands.length, 1);
  assert.deepEqual(m.hookItems({}, null, {}).PreToolUse || [], []);
  // Absent from the map (no origins, or an edited entry): the user's own.
  assert.equal(m.hookItems(doc, null, {}).PreToolUse[0].origin, "user");
  assert.equal(m.hookItems(doc, { "hooks.PreToolUse": { other: "system" } }, {}).PreToolUse[0].shipped, false);
  assert.equal(m.findHook(doc, "PreToolUse", it.key), doc.hooks.PreToolUse[0]);
  assert.equal(m.findHook(doc, "Stop", it.key), null);
});

test("unchecking fail_closed deletes the key and keeps the timeout", () => {
  const e = shipped().hooks.PreToolUse[0];
  const out = m.applyHookEdit(e, { matcher: "Bash", commands: [
    { command: e.hooks[0].command, timeout: 60, fail_closed: false }] });
  assert.equal("fail_closed" in out.hooks[0], false);
  assert.equal(out.hooks[0].timeout, 60);
  assert.equal(out.hooks[0].type, "command");
  assert.equal(e.hooks[0].fail_closed, true, "input not mutated");
});

test("unknown keys survive; bad timeout and empty matcher dropped", () => {
  const e = { matcher: "Bash", y: 1, hooks: [{ type: "command", command: "a", x: 2, timeout: 5 }] };
  const out = m.applyHookEdit(e, { matcher: "", commands: [
    { command: "b", timeout: "", fail_closed: false }, { command: "c", timeout: 7, fail_closed: true }] });
  assert.equal(out.hooks[0].x, 2);
  assert.equal(out.y, 1);
  assert.equal("matcher" in out, false);
  assert.equal("timeout" in out.hooks[0], false);
  assert.equal(out.hooks[0].command, "b");
  assert.equal(out.hooks[1].timeout, 7);
  assert.equal(out.hooks[1].fail_closed, true);
});

test("add / replace / remove", () => {
  const doc = shipped();
  const key = canonical(doc.hooks.PreToolUse[0]);
  const gone = m.removeHook(doc, "PreToolUse", key);
  assert.equal("PreToolUse" in gone.hooks, false);
  assert.equal(doc.hooks.PreToolUse.length, 1);
  const added = m.addHook({}, "Stop", { hooks: [{ type: "command", command: "x" }] });
  assert.equal(added.hooks.Stop.length, 1);
  assert.equal(Object.keys(added.hooks).length, 1);
  const rep = m.replaceHook(doc, "PreToolUse", key, { matcher: "Edit", hooks: [] });
  assert.equal(rep.hooks.PreToolUse[0].matcher, "Edit");
  assert.equal(doc.hooks.PreToolUse[0].matcher, "Bash");
  assert.deepEqual(m.removeHook({}, "Stop", "k"), {});
});

test("command keys follow their row (from)", () => {
  const e = { matcher: "Bash", hooks: [
    { type: "command", command: "A", x: 1 },
    { type: "command", command: "B" },
    { type: "command", command: "C", y: 2 }] };
  const out = m.applyHookEdit(e, { matcher: "Bash", commands: [
    { command: "A", from: 0 }, { command: "C", from: 2 }, { command: "D", from: null }] });
  assert.equal(out.hooks.length, 3);
  assert.equal(out.hooks[0].x, 1);
  assert.equal("y" in out.hooks[0], false);
  assert.equal(out.hooks[1].y, 2);
  assert.equal("x" in out.hooks[1], false);
  assert.deepEqual(out.hooks[2], { type: "command", command: "D" });
  for (const h of out.hooks) assert.equal("from" in h, false);
});

test("hooksSearchEntries", () => {
  const doc = shipped();
  const e = m.hooksSearchEntries(doc, { t: (k) => k });
  const r = e.find((x) => x.route.item);
  assert.equal(r.route.section, "hooks");
  assert.equal(r.route.item, "hook:PreToolUse:" + canonical(doc.hooks.PreToolUse[0]));
});
