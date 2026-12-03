import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const { NAV_GROUPS } = require("../settings/nav.js");
const here = new URL("..", import.meta.url);

// Every Settings section shows tr("settings.nav.<id>") in the menu (and as the
// page title of an unregistered section), every group but the Overview its
// tr("settings.navGroup.<key>") label, and every sub-entry its
// tr("settings.menu.<id>") search label: each key must exist in every locale.
test("every settings section, group and sub-entry has a localised label", () => {
  const keys = [];
  for (const g of NAV_GROUPS) {
    if (g.key !== "overview") keys.push(`settings.navGroup.${g.key}`);
    for (const it of g.items) {
      keys.push(`settings.nav.${it.id}`);
      for (const id of it.subEntries || []) keys.push(`settings.menu.${id}`);
    }
  }
  assert.ok(keys.length >= 11, `keys: ${keys}`);
  for (const loc of ["en", "fr", "es", "de"]) {
    const cat = JSON.parse(readFileSync(new URL(`i18n/${loc}.json`, here), "utf8"));
    for (const k of keys) assert.ok(cat[k], `${loc}: missing ${k}`);
  }
});
