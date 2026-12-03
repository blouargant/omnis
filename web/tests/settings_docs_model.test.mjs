// Documentation model: the page list, the groups and the link resolution.
import { test } from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import fs from "node:fs";

const require = createRequire(import.meta.url);
const M = require("../settings/docs-model.js");
const t = (k) => k;

test("linkTarget resolves a relative link to a known document", () => {
  assert.deepEqual(M.linkTarget("22-hooks.md"), { page: "hooks-concept", anchor: "" });
  assert.deepEqual(M.linkTarget("./22-hooks.md#matchers"), { page: "hooks-concept", anchor: "matchers" });
});

test("linkTarget refuses external, scheme and unknown links", () => {
  assert.equal(M.linkTarget("https://x/22-hooks.md"), null);
  assert.equal(M.linkTarget("//x/22-hooks.md"), null);
  assert.equal(M.linkTarget("mailto:a@b.c"), null);
  assert.equal(M.linkTarget("missing.md"), null);
  assert.equal(M.linkTarget("#local"), null);
  assert.equal(M.linkTarget(""), null);
});

test("pageById falls back to the first page", () => {
  assert.equal(M.pageById("nope").id, M.PAGES[0].id);
  assert.equal(M.pageById("hooks-concept").file, "22-hooks.md");
});

test("every page file exists in web/docs", () => {
  const dir = new URL("../docs/", import.meta.url);
  for (const p of M.PAGES) assert.ok(fs.existsSync(new URL(p.file, dir)), p.file);
});

test("page ids and files are unique", () => {
  assert.equal(new Set(M.PAGES.map((p) => p.id)).size, M.PAGES.length);
  assert.equal(new Set(M.PAGES.map((p) => p.file)).size, M.PAGES.length);
});

test("groups keep page order and translate labels", () => {
  const g = M.groups({ t });
  assert.equal(g[0].label, "set.docs.group.about");
  assert.equal(g[0].pages[0].id, "about");
  assert.equal(g.reduce((n, x) => n + x.pages.length, 0), M.PAGES.length);
});

test("search entries route to doc:<id>", () => {
  const e = M.docsSearchEntries({ t });
  assert.equal(e.length, M.PAGES.length);
  const h = e.find((x) => x.route.item === "doc:hooks-concept");
  assert.equal(h.label, "set.docs.page.hooks-concept");
});
