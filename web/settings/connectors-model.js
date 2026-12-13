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

    const envCounts = new Map();
    for (const g of environmentGroups(mcp)) envCounts.set(g.name, g.environments.length);
    for (const name of Object.keys(servers)) {
      const s = servers[name] || {};
      if (isObj(s.environment) && s.environment.of) continue; // listed under its connector
      const usedBy = enabled
        .filter((a) => arr(a.tools).includes("mcp") && arr(a.mcp_servers).some((n) => lc(n) === lc(name)))
        .map((a) => a.name);
      let meta = isHttp(s) ? "http · " + hostOf(s.url) : "stdio · " + (s.command || "");
      if (s.auth === "oauth") meta += " · OAuth";
      const item = { id: "mcp:" + name, kind: "mcp", name, meta, usedBy, state: usedBy.length ? "active" : "inactive" };
      if (envCounts.has(name)) item.envCount = envCounts.get(name);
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


  // ---- environments (a connector = a parent server + the entries naming it in environment.of) ----
  // Same grouping rules as mcpcfg.Connectors: http only, a connector exists
  // once its parent has at least one environment entry.
  function envOf(s) { return isObj(s) && isObj(s.environment) ? s.environment : null; }

  function slugOf(label) {
    const out = lc(label).replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "");
    return out || "env";
  }

  function environmentGroups(doc) {
    const servers = (doc && isObj(doc.servers) && doc.servers) || {};
    const out = [];
    for (const name of Object.keys(servers).sort((a, b) => (lc(a) < lc(b) ? -1 : lc(a) > lc(b) ? 1 : 0))) {
      const p = servers[name];
      const pe = envOf(p);
      if (!isObj(p) || (pe && pe.of) || !isHttp(p)) continue;
      const kids = Object.keys(servers).filter((n) => { const e = envOf(servers[n]); return e && e.of === name; });
      if (!kids.length) continue;
      const row = (n, isParent) => {
        const s = servers[n], e = envOf(s) || {};
        return { server: n, label: e.label || (isParent ? "default" : n), url: s.url || "", default: e.default === true, isParent };
      };
      out.push({ name, environments: [row(name, true)].concat(kids.map((n) => row(n, false))) });
    }
    return out;
  }

  function labelError(label, group, except) {
    const l = String(label == null ? "" : label).trim();
    if (!l) return "label";
    if (lc(l) === "none") return "none";
    if (group && group.environments.some((e) => e.server !== except && lc(e.label) === lc(l))) return "duplicate";
    return "";
  }

  // `permissions` is not copied: NormalizeEnvironments gives an environment its
  // parent's value at load, so a copy would be dead data that goes stale.
  const ENV_COPY_KEYS = ["type", "auth", "oauth", "headers", "skills", "apps", "deferred"];

  // addEnvironment returns {doc, server}: a copy of doc with a new environment
  // of connector. The first one also gives the parent its environment (label
  // opts.parentLabel, default "default"; it becomes the connector's default).
  function addEnvironment(doc, connector, o) {
    const out = JSON.parse(JSON.stringify(doc || {}));
    const servers = (out.servers = isObj(out.servers) ? out.servers : {});
    const parent = servers[connector];
    if (!isObj(parent) || !isHttp(parent) || (envOf(parent) && envOf(parent).of)) throw new Error("not an http connector");
    const label = String((o && o.label) || "").trim();
    const url = String((o && o.url) || "").trim();
    const group = environmentGroups(doc).find((g) => g.name === connector);
    const bad = labelError(label, group, null);
    if (bad) throw new Error("label:" + bad);
    if (!url) throw new Error("url");
    if (group) {
      // later additions leave the parent alone
    } else {
      const pl = String((o && o.parentLabel) || "").trim() || "default";
      if (lc(pl) === lc(label) || lc(pl) === "none") throw new Error("label:" + (lc(pl) === "none" ? "none" : "duplicate"));
      parent.environment = Object.assign({}, envOf(parent) || {}, { label: pl, default: true });
    }
    const slug = slugOf(label);
    const base = connector + "-" + slug;
    let server = base;
    for (let i = 2; Object.prototype.hasOwnProperty.call(servers, server); i++) server = base + "-" + i;
    const entry = {};
    for (const k of ENV_COPY_KEYS) if (parent[k] !== undefined) entry[k] = JSON.parse(JSON.stringify(parent[k]));
    entry.type = "http";
    entry.url = url;
    // Environments never share a credential: every input the copied keys name
    // is copied under <id>-<slug>.
    const inputs = arr(out.inputs);
    const byId = new Map(inputs.filter(isObj).map((i) => [i.id, i]));
    const ids = new Set(byId.keys());
    const refMap = new Map();
    const collect = (v) => {
      if (typeof v === "string") { v.replace(/\$\{input:([^}]+)\}/g, (m, id) => { if (byId.has(id) && !refMap.has(id)) refMap.set(id, null); return m; }); }
      else if (Array.isArray(v)) v.forEach(collect);
      else if (isObj(v)) Object.keys(v).forEach((k) => collect(v[k]));
    };
    collect(entry);
    const fresh = [];
    for (const id of refMap.keys()) {
      const nid = uniqueName(id + "-" + slug, ids);
      ids.add(nid);
      refMap.set(id, nid);
      fresh.push(Object.assign(JSON.parse(JSON.stringify(byId.get(id))), { id: nid }));
    }
    if (fresh.length) out.inputs = inputs.concat(fresh);
    entry.environment = { of: connector, label };
    servers[server] = rewriteRefs(entry, refMap);
    return { doc: out, server };
  }

  function renameEnvironment(doc, server, label) {
    const out = JSON.parse(JSON.stringify(doc || {}));
    const s = out.servers && out.servers[server];
    if (!isObj(s)) throw new Error("unknown server");
    const e = envOf(s) || {};
    const connector = e.of || server;
    const group = environmentGroups(doc).find((g) => g.name === connector);
    const bad = labelError(label, group, server);
    if (bad) throw new Error("label:" + bad);
    s.environment = Object.assign({}, e, { label: String(label).trim() });
    return out;
  }

  // setDefaultEnvironment makes server (or none, when null) the connector's only default.
  function setDefaultEnvironment(doc, connector, server) {
    const out = JSON.parse(JSON.stringify(doc || {}));
    const group = environmentGroups(doc).find((g) => g.name === connector);
    if (!group) throw new Error("unknown connector");
    for (const e of group.environments) {
      const s = out.servers[e.server];
      const env = Object.assign({}, envOf(s) || {});
      if (e.server === server) env.default = true;
      else delete env.default;
      if (!env.label) env.label = e.label;
      s.environment = env;
    }
    return out;
  }

  // removeEnvironment returns a copy of doc without environment server (never
  // the parent). The inputs addEnvironment created for it — ids ending
  // -<slug>[-N] that it references and no remaining server does — go too. When
  // it was the connector's last environment, the parent also loses its
  // environment key, so the server is left a plain one.
  function removeEnvironment(doc, server) {
    const out = JSON.parse(JSON.stringify(doc || {}));
    const servers = (out.servers = isObj(out.servers) ? out.servers : {});
    const s = servers[server];
    const e = envOf(s);
    if (!e || !e.of) throw new Error("not an environment");
    const connector = e.of;
    delete servers[server];
    const refs = (v, set) => {
      if (typeof v === "string") v.replace(/\$\{input:([^}]+)\}/g, (m, id) => { set.add(id); return m; });
      else if (Array.isArray(v)) v.forEach((x) => refs(x, set));
      else if (isObj(v)) Object.keys(v).forEach((k) => refs(v[k], set));
      return set;
    };
    const mine = refs(s, new Set());
    const still = refs(servers, new Set());
    const suffixes = [slugOf(e.label)];
    if (server.startsWith(connector + "-")) suffixes.push(server.slice(connector.length + 1));
    const created = (id) => suffixes.some((sfx) => new RegExp("-" + sfx.replace(/[.*+?^${}()|[\]\\]/g, "\\$&") + "(-\\d+)?$").test(id));
    if (Array.isArray(out.inputs)) {
      const kept = out.inputs.filter((i) => !(isObj(i) && mine.has(i.id) && !still.has(i.id) && created(String(i.id))));
      if (kept.length !== out.inputs.length) {
        if (kept.length) out.inputs = kept;
        else delete out.inputs;
      }
    }
    const left = Object.keys(servers).some((n) => { const x = envOf(servers[n]); return x && x.of === connector; });
    if (!left && isObj(servers[connector])) delete servers[connector].environment;
    return out;
  }

  // envBlockerText joins the reasons of a 409 {blockers} answer.
  function envBlockerText(blockers) {
    return arr(blockers).map((b) => (b && (b.reason || b.server)) || "").filter(Boolean).join(" · ");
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

  // ---- page form (the detail page's Apply) ----
  const strOf = (v) => (v == null ? "" : String(v));
  const listOf = (a) => (Array.isArray(a) ? a.map((x) => String(x)) : []);
  const pairsOf = (m) => (isObj(m) ? Object.keys(m).map((k) => [k, strOf(m[k])]) : []);
  const same = (a, b) => JSON.stringify(a) === JSON.stringify(b);
  function cleanListOf(arr) {
    const out = (arr || []).map((x) => strOf(x).trim()).filter(Boolean);
    return out.length ? out : undefined;
  }
  function cleanMapOf(pairs) {
    const out = {};
    let n = 0;
    for (const p of pairs || []) {
      const k = strOf(p && p[0]).trim();
      if (!k) continue;
      out[k] = strOf(p[1]);
      n++;
    }
    return n ? out : undefined;
  }

  // permissionsOf: the select value for a stored `permissions` (unknown ⇒ ask,
  // like the server).
  function permissionsOf(v) {
    if (v === undefined || v === null || v === "") return "auto";
    return v === "allow" || v === "read_only" ? v : "ask";
  }

  // mcpPageValues: the form's initial values for one MCP server.
  function mcpPageValues(server, name) {
    const s = isObj(server) ? server : {};
    const o = isObj(s.oauth) ? s.oauth : {};
    return {
      name: strOf(name),
      type: isHttp(s) ? "http" : "stdio",
      deferred: s.deferred === true ? "on" : s.deferred === false ? "off" : "auto",
      apps: s.apps === false ? "off" : "auto",
      permissions: permissionsOf(s.permissions),
      url: strOf(s.url),
      headers: pairsOf(s.headers),
      command: strOf(s.command),
      args: listOf(s.args),
      env: pairsOf(s.env),
      auth: s.auth === "oauth" ? "oauth" : "none",
      client_id: strOf(o.client_id),
      scopes: listOf(o.scopes),
      skills: s.skills === false ? "off" : "auto",
    };
  }

  // mcpPageEdit returns the server entry with the fields that differ between
  // init and values written; every other key is kept.
  function mcpPageEdit(server, init, values) {
    const ch = (k) => !same(init[k], values[k]);
    const e = {};
    if (ch("url")) e.url = strOf(values.url).trim();
    if (ch("headers")) e.headers = cleanMapOf(values.headers);
    if (ch("command")) e.command = strOf(values.command).trim();
    if (ch("args")) e.args = cleanListOf(values.args);
    if (ch("env")) e.env = cleanMapOf(values.env);
    if (ch("deferred")) e.deferred = values.deferred === "on" ? true : values.deferred === "off" ? false : undefined;
    // An environment takes its parent's permissions at load: never write one.
    const isEnv = isObj(server) && envOf(server) && envOf(server).of;
    const permsChanged = ch("permissions") && !isEnv;
    if (permsChanged) e.permissions = values.permissions === "auto" ? undefined : values.permissions;
    if (ch("apps")) e.apps = values.apps === "off" ? false : undefined;
    if (ch("skills")) e.skills = values.skills === "off" ? false : undefined;
    if (ch("auth")) e.auth = values.auth === "oauth" ? "oauth" : undefined;
    let out = applyEdit(server, e);
    // Automatic over a stored value: send "" (= automatic) rather than delete
    // the key, which could not undo a value a lower config layer sets.
    if (permsChanged && values.permissions === "auto" && strOf(isObj(server) ? server.permissions : "") !== "") out.permissions = "";
    if (ch("client_id") || ch("scopes")) {
      const oe = {};
      if (ch("client_id")) oe.client_id = strOf(values.client_id).trim();
      if (ch("scopes")) oe.scopes = cleanListOf(values.scopes);
      const next = applyEdit(isObj(out.oauth) ? out.oauth : {}, oe);
      if (Object.keys(next).length) out.oauth = next;
      else delete out.oauth;
    }
    if (ch("type")) {
      if (values.type === "http") out.type = "http";
      else {
        delete out.type;
        // A server with a URL and no command still reads as http: say stdio.
        if (!out.command && out.url) out.type = "stdio";
      }
    }
    return out;
  }

  // mcpPageError: "url" / "command" when the draft's transport lacks it.
  function mcpPageError(values) {
    if (values.type === "http") return strOf(values.url).trim() ? "" : "url";
    return strOf(values.command).trim() ? "" : "command";
  }

  function a2aPageValues(peer, name) {
    const p = isObj(peer) ? peer : {};
    return {
      name: strOf(name),
      url: strOf(p.url),
      description: strOf(p.description),
      squad: strOf(p.squad),
      session_name: strOf(p.session_name),
      headers: pairsOf(p.headers),
      create: p.create === true,
    };
  }

  function a2aPageEdit(peer, init, values) {
    const e = {};
    for (const k of ["url", "description", "squad", "session_name"]) {
      if (!same(init[k], values[k])) e[k] = strOf(values[k]).trim();
    }
    if (!same(init.headers, values.headers)) e.headers = cleanMapOf(values.headers);
    if (!same(init.create, values.create)) e.create = values.create ? true : undefined;
    return applyEdit(peer, e);
  }

  // signInNeeded: the saved server uses OAuth and the caller is not signed in.
  function signInNeeded(server, oauthRows, name) {
    if (!isObj(server) || server.auth !== "oauth") return false;
    const row = (oauthRows || []).find((r) => r && r.name === name);
    return !!row && row.state !== "connected";
  }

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

  const api = { connectorItems, newMcpServer, renameKey, mergeImport, connectorSearchEntries, applyMcpEdit, applyA2AEdit, isHttp, credentialsChanged, environmentGroups, addEnvironment, renameEnvironment, setDefaultEnvironment, removeEnvironment, labelError, envBlockerText, mcpPageValues, mcpPageEdit, mcpPageError, a2aPageValues, a2aPageEdit, signInNeeded };
  if (typeof module !== "undefined" && module.exports) {
    module.exports = api;
    return;
  }
  (window.OmnisSettings = window.OmnisSettings || {}).connectorsModel = api;
})();
