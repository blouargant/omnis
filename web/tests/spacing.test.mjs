// Guards the airy spacing base (docs/superpowers/specs/2026-12-05-airy-ui-spacing-design.md):
// the opt-in control classes in controls.css, and — for every partial already
// migrated onto the tokens (MIGRATED) — the 13 px UI-text floor and the shared
// control height. A sub-13 size or a non-token control height must carry an
// `fs-exempt` / `h-exempt` comment on the same line, with a reason.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

const web = join(dirname(fileURLToPath(import.meta.url)), "..");
const read = (p) => readFileSync(join(web, p), "utf8");

// Partials migrated onto the spacing tokens. `only` limits the checks to the
// selectors it matches (a partial only partly in scope).
export const MIGRATED = [
  { file: "css/features/controls.css" },
  { file: "css/features/dialogs.css" },
];

// rules(css) -> [{selector, body}] for every leaf rule, @media blocks flattened.
// Comments are kept in bodies (the exemption markers live there) but stripped
// from selectors.
export function rules(css) {
  const out = [];
  const walk = (text) => {
    let i = 0;
    while (i < text.length) {
      const open = text.indexOf("{", i);
      if (open < 0) break;
      let depth = 1, j = open + 1;
      while (j < text.length && depth > 0) {
        if (text[j] === "{") depth++;
        else if (text[j] === "}") depth--;
        j++;
      }
      // Selector = text since the previous rule end, minus comments.
      const selector = text.slice(i, open).replace(/\/\*[\s\S]*?\*\//g, "").trim();
      const body = text.slice(open + 1, j - 1);
      if (/^@(media|supports)/.test(selector)) walk(body);
      else if (!selector.startsWith("@")) out.push({ selector, body });
      i = j;
    }
  };
  walk(css);
  return out;
}

// decls(body, prop) -> [{value, line}] for one property; `line` is the whole
// source line (to read exemption comments).
function decls(body, prop) {
  const res = [];
  for (const line of body.split("\n")) {
    const re = new RegExp(`(?:^|[;{\\s])${prop}\\s*:\\s*([^;]+)`, "g");
    for (const m of line.matchAll(re)) res.push({ value: m[1].replace(/\/\*.*$/, "").trim(), line });
  }
  return res;
}

const controls = () => rules(read("css/features/controls.css"));
const find = (rs, sel) => rs.filter((r) => r.selector.split(",").map((s) => s.trim()).includes(sel));

test("controls.css defines the opt-in base", () => {
  const rs = controls();
  for (const sel of [".btn", ".btn-primary", ".btn-ghost", ".btn-danger", ".btn-sm",
    ".btn-icon", ".input", ".select", ".textarea"]) {
    assert.ok(find(rs, sel).length, `no rule for ${sel}`);
  }
  for (const sel of [".btn", ".input", ".select"]) {
    const hs = find(rs, sel).flatMap((r) => decls(r.body, "height")).map((d) => d.value);
    assert.ok(hs.includes("var(--control-h)"), `${sel} height is not var(--control-h)`);
  }
  const sm = find(rs, ".btn-sm").flatMap((r) => decls(r.body, "height")).map((d) => d.value);
  assert.ok(sm.includes("var(--control-h-sm)"), ".btn-sm height is not var(--control-h-sm)");
});

test("controls.css has focus-visible rings", () => {
  const sels = controls().filter((r) => r.selector.includes(":focus-visible")).map((r) => r.selector);
  for (const cls of [".btn", ".btn-icon", ".input", ".select", ".textarea"]) {
    assert.ok(sels.some((s) => s.split(",").some((p) => p.trim().startsWith(cls + ":focus-visible"))),
      `no :focus-visible rule for ${cls}`);
  }
});

test("btn-icon has a 32px hit area", () => {
  const rs = controls();
  const before = find(rs, ".btn-icon::before").map((r) => r.body).join("\n");
  assert.match(before, /inset:\s*calc\(\(var\(--btn-icon-size\) - var\(--hit\)\) \/ 2\)/);
  const base = find(rs, ".btn-icon").map((r) => r.body).join("\n");
  assert.match(base, /position:\s*relative/);
});

test("controls.css never styles bare elements", () => {
  for (const r of controls()) {
    assert.doesNotMatch(r.selector, /(^|,)\s*(button|select|input|textarea)\b/,
      `bare element selector: ${r.selector}`);
  }
});

const OK_FS = /^(var\(--(fs-sm|fs-md|answer-font-size)\)|inherit|1em|100%)$/;
const SMALL_SEL = /\b(badge|count|cnt|dates?|time|stamp|kbd|shortcut)/;

function migratedRules() {
  return MIGRATED.flatMap(({ file, only }) =>
    rules(read(file)).filter((r) => !only || only.test(r.selector)).map((r) => ({ ...r, file })));
}

test("migrated partials respect the 13px floor", () => {
  const bad = [];
  for (const r of migratedRules()) {
    for (const d of decls(r.body, "font-size")) {
      if (d.line.includes("fs-exempt")) continue;
      if (d.value === "var(--fs-xs)") {
        if (!SMALL_SEL.test(r.selector)) bad.push(`${r.file}: ${r.selector} uses --fs-xs`);
        continue;
      }
      const px = d.value.match(/^(\d+(?:\.\d+)?)px$/);
      if (OK_FS.test(d.value) || (px && Number(px[1]) >= 13)) continue;
      bad.push(`${r.file}: ${r.selector} font-size ${d.value}`);
    }
  }
  assert.deepEqual(bad, []);
});

const CTRL_SEL = /btn|button|select|input(?!-)/;
const OK_H = /^var\(--(control-h|control-h-sm|row-h|btn-icon-size)\)$/;

test("migrated controls use the control height", () => {
  const bad = [];
  for (const r of migratedRules()) {
    if (!CTRL_SEL.test(r.selector)) continue;
    for (const prop of ["height", "min-height"]) {
      for (const d of decls(r.body, prop)) {
        if (d.line.includes("h-exempt") || d.line.includes("fs-exempt")) continue;
        if (!OK_H.test(d.value) && d.value !== "auto") bad.push(`${r.file}: ${r.selector} ${prop} ${d.value}`);
      }
    }
  }
  assert.deepEqual(bad, []);
});
