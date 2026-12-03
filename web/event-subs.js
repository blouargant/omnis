// MCP event subscription helpers (Settings → Automation, /watch). Loaded before
// app.js and the settings modules (window globals) and by the node tests (module.exports).

// parseWatchCommand parses the argument of `/watch <server> <event>
// [json-arguments]: <instructions>`. It returns {server, event, arguments,
// instructions} or {error} where error is "usage" (no server/event), "json"
// (arguments are not a JSON object), "colon" (no ':' before the instructions)
// or "instructions" (nothing after the ':').
function parseWatchCommand(text) {
  const m = /^\s*(\S+)\s+([^\s:]+)([\s\S]*)$/.exec(String(text || ""));
  if (!m) return { error: "usage" };
  const server = m[1], event = m[2];
  let rest = m[3].trimStart();
  let args = {};
  if (rest.startsWith("{")) {
    const end = jsonObjectEnd(rest);
    if (end < 0) return { error: "json" };
    try {
      args = JSON.parse(rest.slice(0, end));
    } catch (_) { return { error: "json" }; }
    if (args === null || typeof args !== "object" || Array.isArray(args)) return { error: "json" };
    rest = rest.slice(end).trimStart();
  }
  if (!rest.startsWith(":")) return { error: "colon" };
  const instructions = rest.slice(1).trim();
  if (!instructions) return { error: "instructions" };
  return { server, event, arguments: args, instructions };
}

// jsonObjectEnd is the index just past the object opening s, or -1.
function jsonObjectEnd(s) {
  let depth = 0, inStr = false;
  for (let i = 0; i < s.length; i++) {
    const c = s[i];
    if (inStr) {
      if (c === "\\") i++;
      else if (c === '"') inStr = false;
    } else if (c === '"') inStr = true;
    else if (c === "{") depth++;
    else if (c === "}" && --depth === 0) return i + 1;
  }
  return -1;
}

// subscriptionFilter renders a subscription's match as `key=a|b, key2=c`.
function subscriptionFilter(sub) {
  const m = (sub && sub.match) || {};
  return Object.keys(m).sort().map(k => `${k}=${[].concat(m[k]).join("|")}`).join(", ");
}

// subscriptionSummary is the one-line form: `<server>/<event> · <filter> · <status>`
// (the filter is left out when there is none).
function subscriptionSummary(sub) {
  const s = sub || {};
  const parts = [`${s.server}/${s.event}`];
  const f = subscriptionFilter(s);
  if (f) parts.push(f);
  parts.push(s.status || "active");
  return parts.join(" · ");
}

// argumentFields turns an event's inputSchema into form fields:
// {name, kind: "text"|"number"|"boolean"|"select"|"multi"|"json", options, required, description}.
function argumentFields(schema) {
  let sc = schema;
  if (typeof sc === "string") { try { sc = JSON.parse(sc); } catch (_) { sc = null; } }
  const props = sc && typeof sc === "object" && sc.properties && typeof sc.properties === "object" ? sc.properties : {};
  const required = new Set(Array.isArray(sc && sc.required) ? sc.required : []);
  return Object.keys(props).map(name => {
    const p = props[name] || {};
    const f = { name, kind: "json", options: [], required: required.has(name), description: p.description || "" };
    if (Array.isArray(p.enum) && p.enum.length) { f.kind = "select"; f.options = p.enum.map(String); }
    else if (p.type === "array" && p.items && Array.isArray(p.items.enum) && p.items.enum.length) {
      f.kind = "multi"; f.options = p.items.enum.map(String);
    } else if (p.type === "string") f.kind = "text";
    else if (p.type === "integer" || p.type === "number") f.kind = "number";
    else if (p.type === "boolean") f.kind = "boolean";
    return f;
  });
}

// addFormServersKey identifies the server list an add form was built for.
function addFormServersKey(servers) {
  return JSON.stringify(Array.isArray(servers) ? servers : []);
}

// reusableAddForm: a kept (half-filled) add form may be re-attached only when
// it was built and its server list is still the current one.
function reusableAddForm(node, servers) {
  return !!(node && node.dataset && node.dataset.built && Array.isArray(servers) && servers.length
    && node.dataset.servers === addFormServersKey(servers));
}

if (typeof module !== "undefined" && module.exports) {
  module.exports = { parseWatchCommand, subscriptionSummary, subscriptionFilter, argumentFields, addFormServersKey, reusableAddForm };
}
if (typeof window !== "undefined") {
  window.parseWatchCommand = parseWatchCommand; window.subscriptionSummary = subscriptionSummary;
  window.subscriptionFilter = subscriptionFilter; window.argumentFields = argumentFields;
  window.addFormServersKey = addFormServersKey; window.reusableAddForm = reusableAddForm;
}
