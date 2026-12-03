// Permissions model: pure helpers for the Permissions section. No DOM.
// window.OmnisSettings.permissionsModel + module.exports.
(function () {
  "use strict";

  const TIERS = ["deny", "ask", "allow"];
  const MODES = ["default", "acceptEdits", "plan", "auto", "dontAsk", "bypassPermissions"];

  const arr = (v) => (Array.isArray(v) ? v : []);
  const isObj = (v) => !!v && typeof v === "object" && !Array.isArray(v);

  // Sorted-key JSON: a stable identity for a rule whatever its key order.
  function canonical(v) {
    if (Array.isArray(v)) return "[" + v.map(canonical).join(",") + "]";
    if (isObj(v)) {
      return "{" + Object.keys(v).sort()
        .map((k) => JSON.stringify(k) + ":" + canonical(v[k])).join(",") + "}";
    }
    return JSON.stringify(v);
  }

  function ruleText(rule) {
    if (typeof rule === "string") return rule;
    if (!isObj(rule)) return "";
    if (typeof rule.rule === "string") return rule.rule;
    if (typeof rule.regex === "string") return "/" + rule.regex + "/";
    return "";
  }

  const perms = (doc) => (isObj(doc) && isObj(doc.permissions) ? doc.permissions : {});

  // originOf looks an entry up in a server origins map ({canonical: layer}):
  // an entry it does not list is the user's own ("user", never shipped).
  function originOf(map, key) {
    const o = isObj(map) && typeof map[key] === "string" ? map[key] : "";
    return o || "user";
  }

  // origins: {"permissions.<tier>": {<canonical rule>: layer}} from the server.
  function ruleItems(doc, origins, opts) { // eslint-disable-line no-unused-vars
    const p = perms(doc);
    const out = { deny: [], ask: [], allow: [] };
    for (const tier of TIERS) {
      const org = origins && origins["permissions." + tier];
      out[tier] = arr(p[tier]).map((rule) => {
        const o = isObj(rule) ? rule : {};
        const origin = originOf(org, canonical(rule));
        return {
          tier,
          key: canonical(rule),
          rule,
          text: ruleText(rule),
          reason: typeof o.reason === "string" ? o.reason : "",
          tools: arr(o.tools),
          cwd: typeof o.cwd === "string" ? o.cwd : "",
          origin,
          shipped: origin === "system",
        };
      });
    }
    return out;
  }

  function findRule(doc, tier, key) {
    for (const r of arr(perms(doc)[tier])) if (canonical(r) === key) return r;
    return null;
  }

  function applyRuleEdit(rule, edit) {
    const e = edit || {};
    const pattern = String(e.pattern == null ? "" : e.pattern);
    const reason = e.reason || "";
    const cwd = e.cwd || "";
    const tools = arr(e.tools);
    const wasString = typeof rule === "string";
    const base = isObj(rule) ? { ...rule } : {};
    delete base.rule;
    delete base.regex;
    if (reason) base.reason = reason; else delete base.reason;
    if (cwd) base.cwd = cwd; else delete base.cwd;
    if (tools.length) base.tools = tools.slice(); else delete base.tools;
    const m = /^\/(.+)\/$/s.exec(pattern);
    if (m) base.regex = m[1]; else base.rule = pattern;
    if (wasString && !reason && !cwd && !tools.length && !m) return pattern;
    return base;
  }

  // Copy of doc with permissions[tier] = list; nothing else added.
  function withTier(doc, tier, list) {
    const d = isObj(doc) ? { ...doc } : {};
    d.permissions = { ...perms(doc), [tier]: list };
    return d;
  }

  function setRules(doc, tier, list) {
    return withTier(doc, tier, arr(list).slice());
  }

  function removeRule(doc, tier, key) {
    return withTier(doc, tier, arr(perms(doc)[tier]).filter((r) => canonical(r) !== key));
  }

  function addRule(doc, tier, rule) {
    const cur = arr(perms(doc)[tier]);
    const k = canonical(rule);
    if (cur.some((r) => canonical(r) === k)) return doc;
    return withTier(doc, tier, cur.concat([rule]));
  }

  function moveRule(doc, from, key, to) {
    const rule = findRule(doc, from, key);
    if (rule === null || from === to) return doc;
    return addRule(removeRule(doc, from, key), to, rule);
  }

  function permissionsSearchEntries(doc, opts) {
    const t = (opts && opts.t) || ((k) => k);
    const out = [{
      label: t("set.hdr.defaultMode"),
      path: [t("settings.nav.permissions")],
      keywords: [perms(doc).defaultMode || ""].filter(Boolean),
      route: { section: "permissions" },
    }];
    const items = ruleItems(doc, null, opts);
    for (const tier of TIERS) {
      for (const it of items[tier]) {
        out.push({
          label: it.text,
          path: [t("settings.nav.permissions"), t("set.perms.group." + tier)],
          keywords: [tier, it.reason].filter(Boolean),
          route: { section: "permissions", item: "rule:" + tier + ":" + it.key },
        });
      }
    }
    return out;
  }

  const api = { TIERS, MODES, canonical, originOf, ruleText, ruleItems, findRule, applyRuleEdit,
    setRules, removeRule, moveRule, addRule, permissionsSearchEntries };
  if (typeof module !== "undefined" && module.exports) {
    module.exports = api;
    return;
  }
  (window.OmnisSettings = window.OmnisSettings || {}).permissionsModel = api;
})();
