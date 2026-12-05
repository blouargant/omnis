// Collection icon helpers: local catalogue search and the sprite reference.
import { test } from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const { searchIcons, spriteHref, iconSvg } = require("../icon-search.js");

test("name prefix > name substring > tag match", () => {
  const tags = { leaf: ["nature"], "leafy-green": [], tree: ["leaf"], "maple-leaf": [] };
  assert.deepEqual(searchIcons(tags, "leaf", 10), ["leaf", "leafy-green", "maple-leaf", "tree"]);
});

test("accents and case are ignored", () => {
  assert.deepEqual(searchIcons({ ecology: [], car: [] }, "ÉCO", 10), ["ecology"]);
  assert.deepEqual(searchIcons({ car: ["véhicule"] }, "vehicule", 10), ["car"]);
});

test("empty query and limit", () => {
  assert.deepEqual(searchIcons({ leaf: [] }, "  ", 10), []);
  assert.equal(searchIcons({ a1: [], a2: [], a3: [] }, "a", 2).length, 2);
});

test("spriteHref follows the base path", () => {
  assert.equal(spriteHref("/omnis/", "leaf"), "/omnis/assets/lucide/sprite.svg#leaf");
  assert.equal(spriteHref("/", "leaf"), "/assets/lucide/sprite.svg#leaf");
  assert.equal(spriteHref("/omnis", "leaf"), "/omnis/assets/lucide/sprite.svg#leaf");
});

test("iconSvg escapes the href", () => {
  const svg = iconSvg('/a"b<c');
  assert.ok(!svg.includes('a"b'), svg);
  assert.ok(!svg.includes("<c"), svg);
  assert.match(svg, /<use href="\/a&quot;b&lt;c"/);
});
