import { test } from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const M = require("../settings/registries-model.js");
const marked = require("../marked.min.js");
const t = (k) => k;

test("KINDS are ordered and verbatim", () => {
  assert.deepEqual(M.KINDS.map((k) => k.id), ["skills", "agents", "squads", "mcp", "a2a", "commands", "permissions"]);
  assert.equal(M.kindOf("mcp").listKey, "tools");
  assert.equal(M.kindOf("permissions").base, "/api/permissions-registry/remotes");
  assert.equal(M.kindOf("nope"), undefined);
});

test("mcp URL builders encode each segment, keep slashes", () => {
  const k = M.kindOf("mcp");
  assert.equal(M.browseUrl(k, "r1"), "/api/mcp/remotes/r1/browse");
  assert.equal(M.installUrl(k, "r1", "tools/a b/x"), "/api/mcp/remotes/r1/install/tools/a%20b/x");
  assert.equal(M.detailUrl(k, "r1", { dirPath: "tools/a b/x" }), "/api/mcp/remotes/r1/tool/tools/a%20b/x");
  assert.equal(M.detailUrl(k, "r1", { dirPath: "t/x", hasReadme: true }), "/api/mcp/remotes/r1/readme/t/x");
});

test("registryItems builds meta from kinds", () => {
  const [it] = M.registryItems([{ id: "a", name: "A", url: "u", provider: "github", kinds: ["skills", "mcp"], has_token: true }], { t });
  assert.equal(it.meta, "set.reg.kind.skills · set.reg.kind.mcp");
  assert.equal(it.hasToken, true);
  assert.equal(it.id, "a");
});

test("browseItems groups, ungrouped first", () => {
  const r = M.browseItems("skills", { skills: [
    { name: "b", dir_path: "g/b", group: "g", installed: true },
    { name: "a", dir_path: "a" },
    { name: "c", dir_path: "g/c", group: "g", description: "d" },
  ] });
  assert.equal(r.count, 3);
  assert.equal(r.groups[0].label, "");
  assert.equal(r.groups[0].items[0].name, "a");
  assert.equal(r.groups[1].label, "g");
  assert.equal(r.groups[1].items.length, 2);
  assert.equal(r.groups[1].items[0].installed, true);
  assert.equal(r.groups[1].items[0].dirPath, "g/b");
});

test("browseItems extras per kind", () => {
  const a = M.browseItems("agents", { agents: [{ name: "x", dir_path: "x", tools: ["Bash"], model: "m", skills: ["s"], format: "claude" }] }).groups[0].items[0];
  assert.deepEqual(a.extra.tools, ["Bash"]);
  assert.equal(a.format, "claude");
  assert.equal(M.browseItems("permissions", { permissions: [{ name: "p", dir_path: "p", rules: 3 }] }).groups[0].items[0].extra.rules, 3);
  assert.equal(M.browseItems("mcp", { tools: [{ name: "m", dir_path: "m", type: "stdio", has_readme: true }] }).groups[0].items[0].hasReadme, true);
  assert.equal(M.browseItems("skills", {}).count, 0);
});

test("renderContent escapes raw html markdown", () => {
  const r = M.renderContent("skills", {}, "<script>x</script><img src=x onerror=y>", marked);
  assert.ok(r.html);
  assert.ok(!r.html.includes("<script"));
  assert.ok(!/<img[^>]*onerror=/.test(r.html));
});

test("renderContent json pretty-printed; mcp readme vs json; claude agent markdown", () => {
  const sq = M.renderContent("squads", {}, JSON.stringify({ a: 1 }), marked);
  assert.equal(sq.text, '{\n  "a": 1\n}');
  assert.equal(M.renderContent("mcp", { hasReadme: true }, "# hi", marked).html.includes("<h1"), true);
  assert.equal(M.renderContent("mcp", { hasReadme: false }, '{"a":1}', marked).text, '{\n  "a": 1\n}');
  assert.ok(M.renderContent("agents", { format: "claude" }, "# hi", marked).html);
  assert.ok(M.renderContent("agents", {}, '{"a":1}', marked).text);
  assert.equal(M.renderContent("a2a", {}, "not json", marked).text, "not json");
});

test("installBody", () => {
  assert.deepEqual(M.installBody("agents", { enable: true }), { enable: true });
  assert.equal(M.installBody("skills", { enable: true }), undefined);
});

test("installResult", () => {
  const w = M.installResult("agents", { name: "a", enabled: false, enable_error: "boom" },
    { t: (k, v) => k + ":" + v.error });
  assert.deepEqual(w.warnings, ["set.reg.enableFailed:boom"]);
  assert.equal(w.message, "set.reg.installedWarn");
  const p = M.installResult("squads", { name: "s", added: false });
  assert.equal(p.message, "set.reg.alreadyPresent");
  assert.equal(p.added, false);
  const ok = M.installResult("skills", { name: "k", installed_deps: ["x"] });
  assert.equal(ok.message, "set.reg.installed");
  assert.deepEqual(ok.deps, ["x"]);
  assert.equal(M.installResult("mcp", { name: "m", warnings: ["w"] }).message, "set.reg.installedWarn");
});

test("needsReload and search entries", () => {
  assert.equal(M.needsReload("skills"), false);
  assert.equal(M.needsReload("agents"), true);
  const [e] = M.registriesSearchEntries([{ id: "a", name: "A", url: "u", kinds: ["skills"] }], { t });
  assert.deepEqual(e.route, { section: "registries", item: "registry:a" });
  assert.equal(e.label, "A");
});

test("browseItems drops the truncation sentinel and flags it", () => {
  const r = M.browseItems("skills", { skills: [
    { name: "a", dir_path: "a" },
    { name: "__truncated__", dir_path: "__truncated__" },
  ] });
  assert.equal(r.truncated, true);
  assert.equal(r.count, 1);
  assert.equal(r.groups[0].items.length, 1);
  assert.equal(M.browseItems("skills", { skills: [{ name: "a", dir_path: "a" }] }).truncated, false);
});

test("browseItems names a nameless item after its path", () => {
  const r = M.browseItems("skills", { skills: [{ dir_path: "x/y/my-skill" }] });
  assert.equal(r.groups[0].items[0].name, "my-skill");
});
