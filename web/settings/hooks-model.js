// Hooks model: pure helpers for the Hooks section. No DOM.
// window.OmnisSettings.hooksModel + module.exports.
(function () {
  "use strict";

  const EVENTS = ["PreToolUse", "PostToolUse", "UserPromptSubmit", "Stop", "SubagentStop",
    "SessionStart", "SessionEnd", "PreCompact", "Notification"];

  const arr = (v) => (Array.isArray(v) ? v : []);
  const isObj = (v) => !!v && typeof v === "object" && !Array.isArray(v);

  // Read lazily: the browser loads permissions-model.js before this file, but
  // do not depend on load order at definition time.
  const pmodel = () => (typeof module !== "undefined" && module.exports
    ? require("./permissions-model.js")
    : (window.OmnisSettings || {}).permissionsModel);
  const canonical = (v) => pmodel().canonical(v);

  function matcherMeaning(event) {
    if (event === "PreToolUse" || event === "PostToolUse") return "tool";
    if (event === "PreCompact") return "trigger";
    if (event === "SubagentStop") return "agent";
    return null;
  }

  const hooksOf = (doc) => (isObj(doc) && isObj(doc.hooks) ? doc.hooks : {});

  // origins: {"hooks.<Event>": {<canonical entry>: layer}} from the server; an
  // entry absent from the map is the user's own.
  function hookItems(doc, origins, opts) { // eslint-disable-line no-unused-vars
    const h = hooksOf(doc);
    const out = {};
    for (const event of Object.keys(h)) {
      const org = origins && origins["hooks." + event];
      out[event] = arr(h[event]).map((entry) => {
        const e = isObj(entry) ? entry : {};
        const commands = arr(e.hooks);
        const key = canonical(entry);
        const origin = pmodel().originOf(org, key);
        return {
          event,
          key,
          entry,
          matcher: typeof e.matcher === "string" ? e.matcher : "",
          commands,
          failClosed: commands.some((c) => isObj(c) && c.fail_closed === true),
          origin,
          shipped: origin === "system",
        };
      });
    }
    return out;
  }

  function findHook(doc, event, key) {
    for (const e of arr(hooksOf(doc)[event])) if (canonical(e) === key) return e;
    return null;
  }

  function applyHookEdit(entry, edit) {
    const e = edit || {};
    const base = isObj(entry) ? { ...entry } : {};
    const old = arr(base.hooks);
    const matcher = e.matcher == null ? "" : String(e.matcher);
    if (matcher) base.matcher = matcher; else delete base.matcher;
    // A command may carry `from` (its index in entry.hooks): its unknown keys
    // come from that command, so removing or reordering a row keeps them on
    // the right one. `from: null` marks a new row (it starts from {}); a
    // command with no `from` key at all (a caller that does not track rows)
    // starts from the command at the same index. `from` is never written.
    base.hooks = arr(e.commands).map((c, i) => {
      const hasFrom = !!c && Number.isInteger(c.from);
      const src = hasFrom ? old[c.from] : (isObj(c) && "from" in c ? null : old[i]);
      const cmd = isObj(src) ? { ...src } : {};
      cmd.type = "command";
      cmd.command = String((c && c.command) == null ? "" : c.command);
      const n = Number(c && c.timeout);
      if (c && c.timeout !== "" && c.timeout != null && Number.isInteger(n) && n > 0) cmd.timeout = n;
      else delete cmd.timeout;
      if (c && c.fail_closed) cmd.fail_closed = true; else delete cmd.fail_closed;
      return cmd;
    });
    return base;
  }

  // Copy of doc with hooks[event] = list; the event key goes when list is empty.
  function withEvent(doc, event, list) {
    const d = isObj(doc) ? { ...doc } : {};
    const h = { ...hooksOf(doc) };
    if (list.length) h[event] = list; else delete h[event];
    d.hooks = h;
    return d;
  }

  function replaceHook(doc, event, key, entry) {
    const cur = arr(hooksOf(doc)[event]);
    let hit = false;
    const list = cur.map((e) => (!hit && canonical(e) === key ? ((hit = true), entry) : e));
    return hit ? withEvent(doc, event, list) : doc;
  }

  function removeHook(doc, event, key) {
    const cur = arr(hooksOf(doc)[event]);
    const list = cur.filter((e) => canonical(e) !== key);
    return list.length === cur.length ? doc : withEvent(doc, event, list);
  }

  function addHook(doc, event, entry) {
    return withEvent(doc, event, arr(hooksOf(doc)[event]).concat([entry]));
  }

  function hooksSearchEntries(doc, opts) {
    const t = (opts && opts.t) || ((k) => k);
    const out = [];
    const items = hookItems(doc, null, opts);
    for (const event of Object.keys(items)) {
      for (const it of items[event]) {
        const cmds = it.commands.map((c) => (isObj(c) && typeof c.command === "string" ? c.command : ""));
        out.push({
          label: event + (it.matcher ? " · " + it.matcher : ""),
          path: [t("settings.nav.hooks"), event],
          keywords: [it.matcher].concat(cmds).filter(Boolean),
          route: { section: "hooks", item: "hook:" + event + ":" + it.key },
        });
      }
    }
    return out;
  }

  const api = { EVENTS, matcherMeaning, hookItems, findHook, applyHookEdit,
    replaceHook, removeHook, addHook, hooksSearchEntries };
  if (typeof module !== "undefined" && module.exports) {
    module.exports = api;
    return;
  }
  (window.OmnisSettings = window.OmnisSettings || {}).hooksModel = api;
})();
