// Theme catalogue and helpers of the Settings preferences core.
import { test } from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { readdirSync } from "node:fs";

const require = createRequire(import.meta.url);
const prefs = require("../settings/prefs.js");

test("normalizeThemeId maps legacy ids and empty values", () => {
  assert.equal(prefs.normalizeThemeId("claude-light"), "ivory");
  assert.equal(prefs.normalizeThemeId(""), prefs.DEFAULT_THEME);
  assert.equal(prefs.normalizeThemeId(null), prefs.DEFAULT_THEME);
  assert.equal(prefs.normalizeThemeId("nord"), "nord");
});

test("the default theme is in the catalogue", () => {
  assert.ok(prefs.THEMES.some((t) => t.id === prefs.DEFAULT_THEME));
});

test("every theme has a stylesheet and a known tier", () => {
  const files = new Set(readdirSync(new URL("../css/themes/", import.meta.url)));
  const tiers = new Set(prefs.TIERS.map((t) => t.id));
  for (const t of prefs.THEMES) {
    assert.ok(files.has(`${t.id}.css`), `missing css/themes/${t.id}.css`);
    assert.ok(tiers.has(t.tier), `${t.id}: unknown tier ${t.tier}`);
  }
});
