import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync, readdirSync } from "node:fs";

// Keeps the i18n catalogue honest: every key the web sources ask for exists,
// every key of en.json is used somewhere, and the four locales have the same
// keys. Sources: web/*.js, web/settings/*.js, web/index.html (not the
// generated web/i18n/locales.js nor the vendored libraries).

const web = new URL("..", import.meta.url);
const read = (rel) => readFileSync(new URL(rel, web), "utf8");
const catalogue = (loc) => JSON.parse(read(`i18n/${loc}.json`));

const VENDORED = new Set(["marked.min.js"]);
const SOURCES = [
  ...readdirSync(web).filter((f) => f.endsWith(".js") && !VENDORED.has(f)),
  ...readdirSync(new URL("settings/", web)).filter((f) => f.endsWith(".js")).map((f) => `settings/${f}`),
  "index.html",
];

// Key families whose last part is computed at run time. A key under one of
// these prefixes counts as used. Add the prefix here (with the file building
// it) when you write tr("x.y." + something); never list a single key here.
const DYNAMIC_PREFIXES = [
  "memory.type.",          // app.js: tr("memory.type." + m.type)
  "tool.row.",             // app.js: tool row titles by kind
  "watch.err.",            // app.js: /watch error codes
  "env.taskStatus.",       // app.js: background task status
  "set.mcp.skillsCount.",  // mcp-skills.js: skills status line
  "env.mcp.",              // oauth-card.js: connector state labels
  "permmode.desc.",        // perm-mode.js: one description per mode
  "permmode.name.",        // perm-mode.js: one display name per mode
  "tool.run.",             // tool-summary.js: running-tool verbs
  "tool.sum.",             // tool-summary.js: tool summary lines
  "tool.display.",         // settings/agents.js: tool group names
  "tool.desc.",            // settings/agents.js: tool group descriptions
  "set.agent.lessons.",    // settings/agents.js: lesson states
  "set.auto.status.",      // settings/automations.js: job / subscription status
  "set.auto.kind.",        // settings/automations.js: subscription kind badge
  "set.auto.empty.",       // settings/automations.js: empty tab notes
  "set.docs.page.",        // settings/docs-model.js: one label per doc page
  "set.docs.group.",       // settings/docs-model.js: doc groups
  "set.hooks.confirm.",    // settings/hooks.js: confirm texts per action
  "hook.hint.",            // settings/hooks.js: one hint per hook event
  "set.hooks.matcherHint.",// settings/hooks.js: matcher hint per event kind
  "set.models.delete",     // settings/models.js: "set.models.delete" + "Model" / "Provider"…
  "set.perms.group.",      // settings/permissions.js, permissions-model.js: rule groups
  "set.perm.tier.",        // settings/permissions.js: allow / ask / deny tiers
  "theme.tier.",           // settings/preferences.js: theme tiers
  "theme.tone.",           // settings/preferences.js: light / dark
  "set.regs.hint.",        // settings/registries.js: per-kind hints
  "settings.navGroup.",    // settings/shell.js: menu group labels
  "settings.nav.",         // settings/shell.js: section labels
  "settings.menu.",        // settings/shell.js: sub-entry search labels
  "set.skills.layer.",     // settings/skills.js: skill layer badges
  "set.skills.cmd.sec.",   // settings/skills.js: built-in command sections
];

const PLURAL = /\.(zero|one|two|few|many|other)$/;
const base = (k) => k.replace(PLURAL, "");

// Comments name keys as examples ("tr("area.key")"); a key only a comment
// mentions is not used. Only whole-line comments are dropped: a "//" or "/*"
// inside a string (a URL, a glob) must stay.
const stripComments = (src) =>
  src
    .replace(/^\s*\/\*[\s\S]*?\*\//gm, "")
    .replace(/^\s*\/\/.*$/gm, "")
    .replace(/<!--[\s\S]*?-->/g, "");

function scan() {
  const called = new Map(); // key -> first file, for keys passed literally to a translate call
  const literals = new Set(); // every quoted key-shaped literal of the sources
  for (const f of SOURCES) {
    const src = stripComments(read(f));
    // tr("k"), trN("k", n), T("k"), TN("k", n), t("k") (the injected {t} of
    // the models), I18N.trIn(locale, "k"): a literal followed by , or ) —
    // a literal followed by + is a dynamic prefix, not a key.
    for (const m of src.matchAll(/\b(?:tr|trN|T|TN|t)\(\s*(["'])([a-zA-Z][\w.-]*)\1\s*[,)]/g)) {
      if (!called.has(m[2])) called.set(m[2], f);
    }
    for (const m of src.matchAll(/\btrIn\([^,()]*,\s*(["'])([a-zA-Z][\w.-]*)\1\s*[,)]/g)) {
      if (!called.has(m[2])) called.set(m[2], f);
    }
    for (const m of src.matchAll(/\bdata-i18n(?:-[a-z-]+)?=(["'])([^"']+)\1/g)) {
      if (!called.has(m[2])) called.set(m[2], f);
    }
    // A key can also travel in data (labelKey: "set.docs.page.x", tip: "…")
    // before reaching tr(): any quoted literal naming a key is a use.
    for (const m of src.matchAll(/(["'`])([a-zA-Z][\w-]*(?:\.[\w-]+)+)\1/g)) literals.add(m[2]);
  }
  return { called, literals };
}

const en = catalogue("en");
const enKeys = Object.keys(en);
const enSet = new Set(enKeys);
const hasKey = (k) => enSet.has(k) || enSet.has(`${k}.one`) || enSet.has(`${k}.other`);

test("every key the web sources ask for exists in en.json", () => {
  const { called } = scan();
  const missing = [...called].filter(([k]) => !hasKey(k)).map(([k, f]) => `${k} (${f})`);
  assert.deepEqual(missing, []);
});

test("every en.json key is used, literally or under a dynamic prefix", () => {
  const { called, literals } = scan();
  const used = (k) =>
    called.has(k) || literals.has(k) || called.has(base(k)) || literals.has(base(k)) ||
    DYNAMIC_PREFIXES.some((p) => k.startsWith(p));
  const unused = enKeys.filter((k) => !used(k));
  assert.deepEqual(unused, []);
});

test("every dynamic prefix still names at least one key", () => {
  const dead = DYNAMIC_PREFIXES.filter((p) => !enKeys.some((k) => k.startsWith(p)));
  assert.deepEqual(dead, []);
});

for (const loc of ["fr", "es", "de"]) {
  test(`${loc}.json has exactly the keys of en.json`, () => {
    const keys = new Set(Object.keys(catalogue(loc)));
    assert.deepEqual(enKeys.filter((k) => !keys.has(k)), [], `${loc} lacks keys`);
    assert.deepEqual([...keys].filter((k) => !enSet.has(k)), [], `${loc} has extra keys`);
  });
}
