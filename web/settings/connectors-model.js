// Connectors model: pure helpers for the Connectors section (MCP servers and
// A2A peers). No DOM. window.OmnisSettings.connectorsModel + module.exports.
(function () {
  "use strict";

  const lc = (s) => String(s == null ? "" : s).toLowerCase();

  const arr = (v) => (Array.isArray(v) ? v : []);
  const isObj = (v) => !!v && typeof v === "object" && !Array.isArray(v);

  function hostOf(u) {
    try {
      return new URL(u).host || String(u);
    } catch (_) {
      return String(u == null ? "" : u);
    }
  }

  function isHttp(s) {
    const t = lc(s.type);
    return t === "http" || t === "sse" || (!s.command && !!s.url && t !== "stdio");
  }

  function connectorItems(src) {
    const { mcp, a2a, agents, status, oauth } = src || {};
    const servers = (mcp && mcp.servers) || {};
    const peers = (a2a && a2a.agents) || {};
    const enabled = (Array.isArray(agents) ? agents : []).filter((a) => a && a.enabled !== false);
    const st = new Map((Array.isArray(status) ? status : []).map((s) => [s.name, s]));
    const oa = new Map((Array.isArray(oauth) ? oauth : []).map((s) => [s.name, s]));
    const items = [];

    for (const name of Object.keys(servers)) {
      const s = servers[name] || {};
      const usedBy = enabled
        .filter((a) => arr(a.tools).includes("mcp") && arr(a.mcp_servers).some((n) => lc(n) === lc(name)))
        .map((a) => a.name);
      let meta = isHttp(s) ? "http · " + hostOf(s.url) : "stdio · " + (s.command || "");
      if (s.auth === "oauth") meta += " · OAuth";
      const item = { id: "mcp:" + name, kind: "mcp", name, meta, usedBy, state: usedBy.length ? "active" : "inactive" };
      const o = oa.get(name);
      const p = st.get(name);
      if (o && o.state === "needs_auth") {
        item.state = "attention";
        item.reason = "needs_auth";
      } else if (p && p.state === "error") {
        item.state = "attention";
        item.reason = "error";
        item.error = p.error;
      }
      items.push(item);
    }
    for (const name of Object.keys(peers)) {
      const p = peers[name] || {};
      const usedBy = enabled.filter((a) => arr(a.a2a_agents).includes(name)).map((a) => a.name);
      items.push({
        id: "a2a:" + name, kind: "a2a", name, meta: "A2A · " + hostOf(p.url), usedBy,
        state: usedBy.length ? "active" : "inactive",
      });
    }
    items.sort((a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : a.kind < b.kind ? -1 : a.kind > b.kind ? 1 : 0));
    return items;
  }

  function newMcpServer(o) {
    const out = {};
    if (o && o.type === "http") {
      out.type = "http";
      if (o.url) out.url = o.url;
    } else if (o && o.command) {
      out.command = o.command;
    }
    return out;
  }

  function renameKey(obj, from, to) {
    if (from !== to && Object.prototype.hasOwnProperty.call(obj, to)) throw new Error("'" + to + "' already exists");
    const out = {};
    for (const k of Object.keys(obj)) out[k === from ? to : k] = obj[k];
    return out;
  }

  function uniqueName(name, taken) {
    if (!taken.has(name)) return name;
    let n = 2;
    while (taken.has(name + "-" + n)) n++;
    return name + "-" + n;
  }

  function mergeImport(doc, text) {
    let parsed;
    try {
      parsed = JSON.parse(text);
    } catch (e) {
      throw new Error("Invalid JSON: " + e.message);
    }
    if (!parsed || typeof parsed !== "object") throw new Error("No servers or inputs found");
    const raw = Object.assign({}, isObj(parsed.mcpServers) ? parsed.mcpServers : {}, isObj(parsed.servers) ? parsed.servers : {});
    const incoming = {};
    for (const k of Object.keys(raw)) if (isObj(raw[k])) incoming[k] = raw[k];
    const inIds = arr(parsed.inputs).filter((i) => isObj(i) && typeof i.id === "string");
    if (!Object.keys(incoming).length && !inIds.length) throw new Error("No servers or inputs found");

    const out = JSON.parse(JSON.stringify(doc || {}));
    // Inputs first (Ruling R3): an incoming input identical to an existing one
    // with the same id is reused; a different one is renamed id-2 and the
    // ${input:id} references of the imported servers follow it.
    const reused = [], inputs = [], inputRenames = [];
    const refMap = new Map();
    if (inIds.length) {
      const existing = arr(out.inputs);
      const byId = new Map(existing.filter(isObj).map((i) => [i.id, i]));
      const ids = new Set(existing.filter(isObj).map((i) => i.id));
      const fresh = [];
      for (const inp of inIds) {
        const same = byId.get(inp.id);
        if (same && sameInput(same, inp)) {
          if (!reused.includes(inp.id)) reused.push(inp.id);
          continue;
        }
        const id = uniqueName(inp.id, ids);
        ids.add(id);
        const copy = Object.assign({}, inp, { id });
        fresh.push(copy);
        byId.set(id, copy);
        if (id !== inp.id) {
          inputs.push(id);
          inputRenames.push([inp.id, id]);
          if (!refMap.has(inp.id)) refMap.set(inp.id, id);
        }
      }
      if (fresh.length) out.inputs = existing.concat(fresh);
    }
    if (Object.keys(incoming).length) out.servers = out.servers || {};
    const taken = new Set(Object.keys(out.servers || {}));
    const added = [], renamed = [];
    for (const name of Object.keys(incoming)) {
      const n = uniqueName(name, taken);
      taken.add(n);
      out.servers[n] = rewriteRefs(JSON.parse(JSON.stringify(incoming[name])), refMap);
      added.push(n);
      if (n !== name) renamed.push([name, n]);
    }
    return { doc: out, added, renamed, inputs, reused, inputRenames };
  }

  // sameInput compares the fields that define an input.
  function sameInput(a, b) {
    for (const k of ["type", "description", "password", "options", "default"]) {
      if (JSON.stringify(a[k]) !== JSON.stringify(b[k])) return false;
    }
    return true;
  }

  // rewriteRefs replaces ${input:<old>} by ${input:<new>} in every string of v.
  function rewriteRefs(v, refMap) {
    if (!refMap.size) return v;
    if (typeof v === "string") {
      return v.replace(/\$\{input:([^}]+)\}/g, (m, id) => (refMap.has(id) ? "${input:" + refMap.get(id) + "}" : m));
    }
    if (Array.isArray(v)) return v.map((x) => rewriteRefs(x, refMap));
    if (isObj(v)) {
      for (const k of Object.keys(v)) v[k] = rewriteRefs(v[k], refMap);
    }
    return v;
  }

  function connectorSearchEntries(items) {
    return (items || []).map((it) => ({
      label: it.name,
      path: ["Connectors", it.kind === "mcp" ? "MCP" : "A2A"],
      keywords: [it.meta].filter(Boolean),
      route: { section: "connectors", item: it.id },
    }));
  }

  // applyEdit returns a copy of entry with each key of values set; a value
  // that is "", undefined, null, [] or {} deletes its key. Keys absent from
  // values (unknown ones included) are kept as they are.
  function isEmptyValue(v) {
    if (v === undefined || v === null || v === "") return true;
    if (Array.isArray(v)) return v.length === 0;
    if (isObj(v)) return Object.keys(v).length === 0;
    return false;
  }
  function applyEdit(entry, values) {
    const out = JSON.parse(JSON.stringify(isObj(entry) ? entry : {}));
    for (const k of Object.keys(values || {})) {
      const v = values[k];
      if (isEmptyValue(v)) delete out[k];
      else out[k] = JSON.parse(JSON.stringify(v));
    }
    return out;
  }
  const applyMcpEdit = (server, values) => applyEdit(server, values);
  const applyA2AEdit = (peer, values) => applyEdit(peer, values);

  // credentialsChanged tells whether a save from before to after changes a
  // credential: a value of an MCP server's env or headers, an A2A peer's
  // headers, or a server's oauth.client_secret (changed, added or removed,
  // with its entry or alone). Docs are whole mcp ({servers}) or a2a ({agents}).
  function credentialsOf(doc) {
    const out = {};
    if (!isObj(doc)) return out;
    for (const key of ["servers", "agents"]) {
      const map = isObj(doc[key]) ? doc[key] : {};
      for (const name of Object.keys(map)) {
        const e = map[name];
        if (!isObj(e)) continue;
        for (const field of ["env", "headers"]) {
          if (!isObj(e[field])) continue;
          for (const k of Object.keys(e[field])) out[JSON.stringify([key, name, field, k])] = JSON.stringify(e[field][k]);
        }
        if (isObj(e.oauth) && e.oauth.client_secret !== undefined) {
          out[JSON.stringify([key, name, "oauth.client_secret"])] = JSON.stringify(e.oauth.client_secret);
        }
      }
    }
    return out;
  }
  function credentialsChanged(before, after) {
    const a = credentialsOf(before), b = credentialsOf(after);
    const ka = Object.keys(a), kb = Object.keys(b);
    if (ka.length !== kb.length) return true;
    return ka.some((k) => !Object.prototype.hasOwnProperty.call(b, k) || a[k] !== b[k]);
  }

  const api = { connectorItems, newMcpServer, renameKey, mergeImport, connectorSearchEntries, applyMcpEdit, applyA2AEdit, isHttp, credentialsChanged };
  if (typeof module !== "undefined" && module.exports) {
    module.exports = api;
    return;
  }
  (window.OmnisSettings = window.OmnisSettings || {}).connectorsModel = api;
})();
