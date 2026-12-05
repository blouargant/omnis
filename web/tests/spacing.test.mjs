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
  { file: "css/features/sidebar.css" },
  { file: "css/features/collections.css" },
  { file: "css/features/folders.css" },
  { file: "css/features/composer.css", only: /#slash-menu|slash-menu|attach-menu|subtle-ask-pop/ },
  { file: "css/features/messages.css" },
  { file: "css/features/panes.css" },
  { file: "css/features/tools.css" },
  { file: "css/features/env-panel.css" },
  { file: "css/features/context.css" },
  { file: "css/features/notifications.css" },
  { file: "css/features/file-preview.css" },
  { file: "css/features/terminal.css" },
  { file: "css/features/mcp-apps.css" },
  { file: "css/features/editor.css" },
  { file: "css/settings/assistant.css" },
  { file: "css/settings/modal.css" },
  { file: "css/settings/shell.css" },
  { file: "css/settings/sidebar.css" },
  { file: "css/settings/status.css" },
  { file: "css/settings/theme.css" },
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
      const rem = d.value.match(/^(\d*\.?\d+)rem$/);
      if (OK_FS.test(d.value) || (px && Number(px[1]) >= 13) || (rem && Number(rem[1]) * 16 >= 13)) continue;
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

// The phone/touch sizes (responsive.css `pointer: coarse`) are out of scope:
// they must stay exactly as they were when the airy base landed.
const TOUCH_SNAPSHOT = [
  "#squad-toggle | width: 34px",
  "#squad-toggle | height: 34px",
  ".session-action-btn | width: 34px",
  ".session-action-btn | height: 34px",
  ".group-actions button | width: 34px",
  ".group-actions button | height: 34px",
  "#collections-sort, #collections-new | width: 34px",
  "#collections-sort, #collections-new | height: 34px",
  "#sidebar-search-close | width: 34px",
  "#sidebar-search-close | height: 34px",
  ".pane-menu-btn | width: 36px",
  ".pane-menu-btn | height: 36px",
  ".pane-tab-close | width: 24px",
  ".pane-tab-close | height: 24px",
  ".pane-newtab-btn | width: 40px",
  ".pane-toolbar button | width: 32px",
  ".pane-toolbar button | height: 32px",
  "#attach-btn, #send | width: 36px",
  "#attach-btn, #send | height: 36px",
  ".copy-msg-btn, .copy-msg-caret | height: 32px",
  ".copy-msg-btn | width: 32px",
  ".copy-msg-caret | width: 24px"
];

function touchSizes() {
  const css = read("css/features/responsive.css");
  const i = css.indexOf("@media (pointer: coarse)");
  assert.ok(i >= 0, "no pointer: coarse block");
  let j = css.indexOf("{", i), d = 0;
  const start = j;
  do { if (css[j] === "{") d++; if (css[j] === "}") d--; j++; } while (d);
  const block = css.slice(start + 1, j - 1).replace(/\/\*[\s\S]*?\*\//g, "");
  const out = [];
  for (const m of block.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
    for (const x of m[2].matchAll(/(?:^|[;\s])((?:min-|max-)?(?:width|height))\s*:\s*([^;]+)/g)) {
      out.push(m[1].trim().replace(/\s+/g, " ") + " | " + x[1] + ": " + x[2].trim());
    }
  }
  return out;
}

test("touch sizes unchanged", () => {
  assert.deepEqual(touchSizes(), TOUCH_SNAPSHOT);
});

// ── Regressions found by the branch review ──────────────────────────────

// Last value of `prop` for an exact selector, in source (cascade) order.
function lastDecl(file, selector, prop) {
  let v = null;
  for (const r of rules(read(file))) {
    if (!r.selector.split(",").map((s) => s.trim()).includes(selector)) continue;
    for (const d of decls(r.body, prop)) v = d.value;
  }
  return v;
}

test("floating icon buttons stay absolutely positioned", () => {
  for (const sel of [".code-copy-btn", ".turn-action-btn"]) {
    assert.equal(lastDecl("css/features/messages.css", sel, "position"), "absolute", sel);
  }
});

test("session rows stay flex in every mode", () => {
  for (const r of rules(read("css/features/sidebar.css"))) {
    // Only rules whose target IS the row (no descendant after `li…`).
    const rows = r.selector.split(",").map((x) => x.trim()).filter((x) => /\.collection-sessions li[^\s>]*$/.test(x));
    if (!rows.length) continue;
    for (const d of decls(r.body, "display")) {
      assert.ok(["flex", "none"].includes(d.value), `${rows.join(", ")} display ${d.value}`);
    }
  }
});

test("icon-button groups leave room for their hit areas", () => {
  for (const [file, sel] of [["css/features/collections.css", "#collections-header"],
    ["css/features/collections.css", ".group-actions"], ["css/features/sidebar.css", ".session-actions"],
    ["css/features/panes.css", ".pane-toolbar"]]) {
    assert.equal(lastDecl(file, sel, "gap"), "var(--space-2)", `${sel} gap`);
  }
});

// A text button with a fixed height must not wrap (a wrapped label overflows it).
test("fixed-height text buttons do not wrap", () => {
  const bad = [];
  for (const { file, only } of MIGRATED) {
    const rs = rules(read(file)).filter((r) => !only || only.test(r.selector));
    const nowrap = new Set();
    for (const r of rs) if (/white-space:\s*nowrap/.test(r.body)) r.selector.split(",").forEach((s) => nowrap.add(s.trim()));
    for (const r of rs) {
      if (/input|select|textarea|::before|icon|-close|chev|-tile|swatch|avatar/.test(r.selector)) continue;
      const fixed = decls(r.body, "height").some((d) => /^var\(--control-h(-sm)?\)$/.test(d.value));
      if (!fixed) continue;
      for (const s of r.selector.split(",").map((x) => x.trim())) {
        if (/\b(btn|button)\b|-btn|-submit|-restore|ph-test|-chip|-more|-tab\b/.test(s) && !nowrap.has(s) && !/^\.btn(-small)?$|^\.btn-sm$/.test(s)) bad.push(`${file}: ${s}`);
      }
    }
  }
  assert.deepEqual(bad, []);
});
