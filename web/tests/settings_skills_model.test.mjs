import { test } from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const M = require("../settings/skills-model.js");

const agents = [
  { name: "a", enabled: true, tools: ["Skill"], skills: [] },
  { name: "off", enabled: false, tools: ["Skill"] },
  { name: "b", enabled: true, tools: ["Skill"], skills: ["Other"] },
  { name: "c", enabled: true, tools: ["Bash"] },
];

test("agent seeing every skill makes it active", () => {
  const it = M.skillItems({ skills: [{ name: "x", description: "d" }], agents })[0];
  assert.equal(it.state, "active");
  assert.deepEqual(it.usedBy, ["a"]);
  assert.equal(it.id, "skill:x");
});
test("disabled agent does not count; case-insensitive match", () => {
  assert.deepEqual(M.skillUsers("other", agents), ["a", "b"]);
  assert.ok(!M.skillUsers("x", agents).includes("off"));
});
test("missing required command is attention", () => {
  const it = M.skillItems({ skills: [{ name: "x", requires: [{ command: "lit", present: false }, { command: "ok", present: true }] }], agents })[0];
  assert.equal(it.state, "attention");
  assert.equal(it.reason, "requires");
  assert.deepEqual(it.missing, ["lit"]);
});
test("unused skill is inactive", () => {
  const it = M.skillItems({ skills: [{ name: "x" }], agents: [{ name: "c", enabled: true, tools: ["Bash"] }] })[0];
  assert.equal(it.state, "inactive");
});
test("meta is first line cut to 120; deletable and shadows carried", () => {
  const it = M.skillItems({ skills: [{ name: "x", description: "a".repeat(200) + "\nb", deletable: true, shadows: true }], agents: [] })[0];
  assert.equal(it.meta.length, 120);
  assert.equal(it.deletable, true);
  assert.equal(it.shadows, true);
});
test("built-ins come after user commands", () => {
  const items = M.commandItems({
    commands: [{ name: "zed", description: "z", args: "$1" }, { name: "alpha", description: "a" }],
    builtins: [{ name: "help", kind: "common", description: "h" }, { cmd: "/init", desc: "i", kind: "common" }],
  });
  assert.deepEqual(items.map((i) => i.id), ["command:alpha", "command:zed", "builtin:help", "builtin:init"]);
  assert.equal(items[2].section, "common");
  assert.equal(items[1].args, "$1");
});
test("skillActions uses deletable", () => {
  assert.deepEqual(M.skillActions({ deletable: true, shadows: false }), { canDelete: true, canRevert: false });
  assert.deepEqual(M.skillActions({ deletable: true, shadows: true }), { canDelete: false, canRevert: true });
  assert.deepEqual(M.skillActions({ layer: "system" }), { canDelete: false, canRevert: false });
  assert.deepEqual(M.skillActions({ layer: "user", deletable: false }), { canDelete: false, canRevert: false });
  assert.deepEqual(M.skillActions({}, { deletable: true }), { canDelete: true, canRevert: false });
});
test("search entries", () => {
  const e = M.skillsSearchEntries(M.skillItems({ skills: [{ name: "x", description: "d" }], agents: [] }));
  assert.equal(e[0].label, "x");
  assert.deepEqual(e[0].route, { section: "skills", item: "skill:x" });
});

test("search entries carry the translated tab names", () => {
  const items = M.skillItems({ skills: [{ name: "x", description: "d" }], agents: [] });
  const e = M.skillsSearchEntries(items, { skills: "Compétences", commands: "Commandes" });
  assert.deepEqual(e[0].path, ["Compétences", "x"]);
});

const marked = require("../marked.min.js");

test("safe preview escapes raw HTML and drops script URLs", () => {
  const md = "# T\n\n<script>alert(1)</script>\n\n<img src=x onerror=alert(2)>\n\n" +
    "text <b onclick=x>b</b>\n\n[a](javascript:alert(3)) [b](<JaVa\tScRiPt:alert(4)>) [ok](https://e.com) [rel](docs/x.md)\n\n" +
    "![i](javascript:alert(5)) ![j](data:text/html,x) ![k](img.png)\n";
  const html = M.renderSafeMarkdown(marked, md);
  assert.ok(!/<script/i.test(html), html);
  assert.ok(!/<img src="x"/i.test(html), html);
  assert.ok(!/<b onclick/i.test(html), html);
  assert.ok(!/href="[^"]*script:/i.test(html), html);
  assert.ok(!/src="(javascript|data):/i.test(html), html);
  assert.ok(html.includes('href="https://e.com"'), html);
  assert.ok(html.includes('href="docs/x.md"'), html);
  assert.ok(html.includes('src="img.png"'), html);
  assert.ok(html.includes("&lt;script&gt;"), html);
});

test("safe preview leaves the global marked defaults alone", () => {
  M.renderSafeMarkdown(marked, "x");
  assert.equal(marked.parse("<b>x</b>").trim(), "<p><b>x</b></p>");
});
