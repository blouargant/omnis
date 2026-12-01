import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const here = new URL("..", import.meta.url);
const src = readFileSync(new URL("settings.js", here), "utf8");

// Every settings section shows tr("settings.title.<id>") in its breadcrumb:
// each id must have that key in every locale.
test("every settings section has a localised title", () => {
  const consts = Object.fromEntries([...src.matchAll(/const (\w+_ID) = "([^"]+)"/g)].map(m => [m[1], m[2]]));
  const block = src.slice(src.indexOf("const MENU_ITEMS = ["), src.indexOf("];", src.indexOf("const MENU_ITEMS = [")));
  const ids = [...block.matchAll(/\{ id: ("([^"]+)"|(\w+)),/g)].map(m => m[2] || consts[m[3]]);
  assert.ok(ids.length >= 10 && ids.every(Boolean), `ids: ${ids}`);
  for (const loc of ["en", "fr", "es", "de"]) {
    const cat = JSON.parse(readFileSync(new URL(`i18n/${loc}.json`, here), "utf8"));
    for (const id of ids) {
      assert.ok(cat[`settings.title.${id}`], `${loc}: missing settings.title.${id}`);
    }
  }
});
