import { test } from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const M = require("../settings/connectors-model.js");

const mcp = { servers: { github: { command: "gh-mcp" }, peer: { type: "http", url: "https://x.example.com/mcp", auth: "oauth" }, solo: { command: "s" } } };
const a2a = { agents: { peer: { url: "http://peer.example:8091/" } } };
const agents = [
  { name: "a", enabled: true, tools: ["mcp"], mcp_servers: ["GitHub"], a2a_agents: ["peer"] },
  { name: "b", enabled: false, tools: ["mcp"], mcp_servers: ["solo"] },
];
const byId = (items, id) => items.find((i) => i.id === id);

test("states", () => {
  const items = M.connectorItems({ mcp, a2a, agents, status: [], oauth: [] });
  assert.equal(byId(items, "mcp:github").state, "active");
  assert.deepEqual(byId(items, "mcp:github").usedBy, ["a"]);
  assert.equal(byId(items, "mcp:solo").state, "inactive");
  assert.equal(byId(items, "a2a:peer").state, "active");
  assert.equal(byId(items, "mcp:peer").state, "inactive");
  assert.equal(byId(items, "mcp:peer").meta, "http · x.example.com · OAuth");
  assert.equal(byId(items, "mcp:github").meta, "stdio · gh-mcp");
  assert.equal(byId(items, "a2a:peer").meta, "A2A · peer.example:8091");
  assert.deepEqual(items.map((i) => i.id), ["mcp:github", "a2a:peer", "mcp:peer", "mcp:solo"]);
});
test("attention", () => {
  const items = M.connectorItems({
    mcp, a2a, agents,
    status: [{ name: "github", state: "error", error: "boom" }],
    oauth: [{ name: "peer", state: "needs_auth" }],
  });
  assert.equal(byId(items, "mcp:github").state, "attention");
  assert.equal(byId(items, "mcp:github").reason, "error");
  assert.equal(byId(items, "mcp:github").error, "boom");
  assert.equal(byId(items, "mcp:peer").reason, "needs_auth");
});
test("missing sources", () => {
  assert.deepEqual(M.connectorItems({}), []);
});
test("newMcpServer / renameKey", () => {
  assert.deepEqual(M.newMcpServer({ type: "stdio", command: "uvx" }), { command: "uvx" });
  assert.deepEqual(M.newMcpServer({ type: "http", url: "u" }), { type: "http", url: "u" });
  assert.deepEqual(Object.keys(M.renameKey({ a: 1, b: 2, c: 3 }, "b", "x")), ["a", "x", "c"]);
  assert.throws(() => M.renameKey({ a: 1, b: 2 }, "a", "b"));
});
test("mergeImport", () => {
  const doc = { servers: { a: { command: "x" } }, inputs: [{ id: "t" }] };
  const snap = JSON.stringify(doc);
  const r = M.mergeImport(doc, JSON.stringify({ mcpServers: { a: { command: "y" }, b: { command: "z" } }, inputs: [{ id: "t" }] }));
  assert.equal(JSON.stringify(doc), snap);
  assert.deepEqual(r.added, ["a-2", "b"]);
  assert.deepEqual(r.renamed, [["a", "a-2"]]);
  // R3: an identical input with the same id is reused, not renamed.
  assert.deepEqual(r.inputs, []);
  assert.deepEqual(r.reused, ["t"]);
  assert.deepEqual(r.doc.inputs, [{ id: "t" }]);
  assert.deepEqual(Object.keys(r.doc.servers), ["a", "a-2", "b"]);
  assert.throws(() => M.mergeImport(doc, "{nope"), /JSON/i);
  assert.throws(() => M.mergeImport(doc, "{}"));
});
test("malformed entries are ignored", () => {
  const items = M.connectorItems({
    mcp: { servers: { s: { command: "c" } } },
    agents: [{ name: "a", tools: "mcp", mcp_servers: "s", a2a_agents: 3 }],
  });
  assert.deepEqual(items[0].usedBy, []);
  const r = M.mergeImport({}, JSON.stringify({ servers: { ok: { command: "x" }, bad: "str", nul: null }, inputs: [{ id: 5 }, "x", { id: "i" }] }));
  assert.deepEqual(r.added, ["ok"]);
  assert.deepEqual(r.doc.inputs, [{ id: "i" }]);
});
test("enabled absent counts; sse and url-only are http", () => {
  const items = M.connectorItems({
    mcp: { servers: { s: { type: "sse", url: "http://h:1/x" }, u: { url: "http://k/y" } } },
    agents: [{ name: "a", tools: ["mcp"], mcp_servers: ["s"] }],
  });
  assert.equal(items[0].state, "active");
  assert.equal(items[0].meta, "http · h:1");
  assert.equal(items[1].meta, "http · k");
});
test("inputs-only import", () => {
  const r = M.mergeImport({}, JSON.stringify({ inputs: [{ id: "tok" }] }));
  assert.deepEqual(r.added, []);
  assert.deepEqual(r.doc.inputs, [{ id: "tok" }]);
  assert.equal("servers" in r.doc, false);
});
test("search entries", () => {
  const e = M.connectorSearchEntries(M.connectorItems({ mcp, a2a, agents }));
  assert.deepEqual(e[0].route, { section: "connectors", item: "mcp:github" });
});
test("applyMcpEdit deletes emptied keys, never adds or touches others", () => {
  assert.deepEqual(M.applyMcpEdit({ command: "x" }, { args: [] }), { command: "x" });
  assert.deepEqual(M.applyMcpEdit({ command: "x", args: ["a"] }, { args: undefined }), { command: "x" });
  assert.deepEqual(
    M.applyMcpEdit({ command: "x", deferred: false, x_unknown: 1 }, { command: "y" }),
    { command: "y", deferred: false, x_unknown: 1 },
  );
  assert.deepEqual(M.applyMcpEdit({ command: "x", env: { A: "1" } }, { env: {} }), { command: "x" });
  assert.deepEqual(M.applyMcpEdit({ command: "x" }, { url: "" }), { command: "x" });
  const src = { command: "x", args: ["a"] };
  M.applyMcpEdit(src, { args: ["b"] });
  assert.deepEqual(src, { command: "x", args: ["a"] }, "input not mutated");
  assert.deepEqual(M.applyMcpEdit({ command: "x" }, { deferred: false }), { command: "x", deferred: false });
});
test("applyA2AEdit", () => {
  assert.deepEqual(M.applyA2AEdit({ url: "u", create: true }, { description: "" }), { url: "u", create: true });
  assert.deepEqual(M.applyA2AEdit({ url: "u" }, { squad: "k", headers: { A: "b" } }), { url: "u", squad: "k", headers: { A: "b" } });
});

test("mergeImport R3: identical input reused, refs untouched", () => {
  const inp = { id: "tok", type: "promptString", description: "Token", password: true };
  const doc = { servers: { a: { command: "x", env: { T: "${input:tok}" } } }, inputs: [inp] };
  const r = M.mergeImport(doc, JSON.stringify({
    servers: { b: { command: "y", env: { T: "${input:tok}" } } },
    inputs: [{ description: "Token", id: "tok", password: true, type: "promptString" }],
  }));
  assert.deepEqual(r.reused, ["tok"]);
  assert.deepEqual(r.inputs, []);
  assert.deepEqual(r.inputRenames, []);
  assert.equal(r.doc.inputs.length, 1);
  assert.equal(r.doc.servers.b.env.T, "${input:tok}");
});
test("mergeImport R3: different input renamed and refs rewritten", () => {
  const doc = { servers: { a: { command: "x", env: { T: "${input:tok}" }, headers: { H: "${input:tok}" } } },
    inputs: [{ id: "tok", type: "promptString", description: "Old" }] };
  const snap = JSON.stringify(doc);
  const r = M.mergeImport(doc, JSON.stringify({
    servers: {
      b: { command: "run ${input:tok}", args: ["--t", "${input:tok}", "${input:other}"], env: { T: "x${input:tok}y" } },
      c: { type: "http", url: "https://h/${input:tok}", headers: { Authorization: "Bearer ${input:tok}" }, nested: { deep: ["${input:tok}"] } },
    },
    inputs: [{ id: "tok", type: "promptString", description: "New" }],
  }));
  assert.equal(JSON.stringify(doc), snap);
  assert.deepEqual(r.inputs, ["tok-2"]);
  assert.deepEqual(r.inputRenames, [["tok", "tok-2"]]);
  assert.deepEqual(r.reused, []);
  assert.deepEqual(r.doc.inputs.map((i) => i.id), ["tok", "tok-2"]);
  const b = r.doc.servers.b, c = r.doc.servers.c;
  assert.equal(b.command, "run ${input:tok-2}");
  assert.deepEqual(b.args, ["--t", "${input:tok-2}", "${input:other}"]);
  assert.equal(b.env.T, "x${input:tok-2}y");
  assert.equal(c.url, "https://h/${input:tok-2}");
  assert.equal(c.headers.Authorization, "Bearer ${input:tok-2}");
  assert.deepEqual(c.nested.deep, ["${input:tok-2}"]);
  // Existing servers are never touched.
  assert.deepEqual(r.doc.servers.a, doc.servers.a);
});

// Replaces the old settings.js whitelist test: an MCP save keeps deferred,
// read_only and requires when another field is edited.
test("applyMcpEdit keeps deferred, read_only and requires", () => {
  const server = { command: "x", deferred: true, read_only: true, requires: [{ command: "gh", install: "brew install gh" }] };
  assert.deepEqual(M.applyMcpEdit(server, { command: "y" }), { ...server, command: "y" });
  assert.deepEqual(M.applyMcpEdit({ command: "x", deferred: true }, { deferred: false }), { command: "x", deferred: false });
});

test("credentialsChanged: env, headers and oauth.client_secret values", () => {
  const base = {
    servers: {
      gh: { command: "gh", description: "GitHub", env: { TOKEN: "GH_TOKEN" }, oauth: { client_id: "c", client_secret: "S" } },
      web: { type: "http", url: "https://x/mcp", headers: { Authorization: "Bearer a" } },
    },
    inputs: [],
  };
  const edit = (f) => { const d = JSON.parse(JSON.stringify(base)); f(d); return d; };
  assert.equal(M.credentialsChanged(base, edit(() => {})), false);
  assert.equal(M.credentialsChanged(base, edit((d) => { d.servers.gh.description = "other"; })), false);
  assert.equal(M.credentialsChanged(base, edit((d) => { d.servers.gh.oauth.client_id = "c2"; })), false);
  assert.equal(M.credentialsChanged(base, edit((d) => { d.servers.gh.env.TOKEN = "OTHER"; })), true);
  assert.equal(M.credentialsChanged(base, edit((d) => { d.servers.gh.env.NEW = "v"; })), true);
  assert.equal(M.credentialsChanged(base, edit((d) => { delete d.servers.gh.env; })), true);
  assert.equal(M.credentialsChanged(base, edit((d) => { d.servers.web.headers.Authorization = "Bearer b"; })), true);
  assert.equal(M.credentialsChanged(base, edit((d) => { d.servers.gh.oauth.client_secret = "T"; })), true);
  assert.equal(M.credentialsChanged(base, edit((d) => { d.servers.added = { command: "x", env: { K: "v" } }; })), true);
  assert.equal(M.credentialsChanged(base, edit((d) => { d.servers.added = { command: "x" }; })), false);
  assert.equal(M.credentialsChanged(base, edit((d) => { delete d.servers.web; })), true);
  const a2a = { agents: { peer: { url: "http://p/", headers: { Authorization: "Bearer a" } } } };
  assert.equal(M.credentialsChanged(a2a, { agents: { peer: { url: "http://p/", description: "d", headers: { Authorization: "Bearer a" } } } }), false);
  assert.equal(M.credentialsChanged(a2a, { agents: { peer: { url: "http://p/", headers: { Authorization: "Bearer b" } } } }), true);
  assert.equal(M.credentialsChanged(null, { servers: { a: { env: { K: "v" } } } }), true);
  assert.equal(M.credentialsChanged(null, null), false);
});

// ---- page form edits ----
test("mcpPageValues", () => {
  const v = M.mcpPageValues({ type: "http", url: "u", auth: "oauth", oauth: { client_id: "c", scopes: ["a"] }, skills: false, deferred: true }, "s");
  assert.equal(v.name, "s");
  assert.equal(v.type, "http");
  assert.equal(v.auth, "oauth");
  assert.equal(v.client_id, "c");
  assert.deepEqual(v.scopes, ["a"]);
  assert.equal(v.skills, "off");
  assert.equal(v.deferred, "on");
  assert.equal(v.apps, "auto");
  const w = M.mcpPageValues({ command: "x", args: ["1"], env: { K: "v" } }, "t");
  assert.equal(w.type, "stdio");
  assert.deepEqual(w.args, ["1"]);
  assert.deepEqual(w.env, [["K", "v"]]);
  assert.equal(w.auth, "none");
});
test("mcpPageEdit unchanged keeps the entry", () => {
  const s = { command: "x", foo: 1 };
  const init = M.mcpPageValues(s, "a");
  assert.deepEqual(M.mcpPageEdit(s, init, { ...init }), s);
});
test("mcpPageEdit selects", () => {
  const s = { type: "http", url: "u", deferred: true };
  const init = M.mcpPageValues(s, "a");
  assert.equal(M.mcpPageEdit(s, init, { ...init, deferred: "off" }).deferred, false);
  assert.equal("deferred" in M.mcpPageEdit(s, init, { ...init, deferred: "auto" }), false);
  assert.equal(M.mcpPageEdit(s, init, { ...init, apps: "off" }).apps, false);
  assert.equal(M.mcpPageEdit(s, init, { ...init, skills: "off" }).skills, false);
  const off = { type: "http", url: "u", apps: false, skills: false };
  const i2 = M.mcpPageValues(off, "a");
  const back = M.mcpPageEdit(off, i2, { ...i2, apps: "auto", skills: "auto" });
  assert.equal("apps" in back, false);
  assert.equal("skills" in back, false);
});
test("mcpPageEdit auth and oauth", () => {
  const s = { type: "http", url: "u" };
  const init = M.mcpPageValues(s, "a");
  assert.equal(M.mcpPageEdit(s, init, { ...init, auth: "oauth" }).auth, "oauth");
  const o = { type: "http", url: "u", auth: "oauth", oauth: { client_secret: "S" } };
  const io = M.mcpPageValues(o, "a");
  const none = M.mcpPageEdit(o, io, { ...io, auth: "none" });
  assert.equal("auth" in none, false);
  assert.deepEqual(none.oauth, { client_secret: "S" });
  const set = M.mcpPageEdit(o, io, { ...io, client_id: "c", scopes: [" a ", ""] });
  assert.deepEqual(set.oauth, { client_secret: "S", client_id: "c", scopes: ["a"] });
  const o2 = { type: "http", url: "u", auth: "oauth", oauth: { client_id: "c", scopes: ["a"] } };
  const i2 = M.mcpPageValues(o2, "a");
  assert.equal("oauth" in M.mcpPageEdit(o2, i2, { ...i2, client_id: "", scopes: [] }), false);
});
test("mcpPageEdit maps and lists", () => {
  const s = { command: "x", env: { K: "v" } };
  const init = M.mcpPageValues(s, "a");
  assert.equal("env" in M.mcpPageEdit(s, init, { ...init, env: [] }), false);
  const h = { type: "http", url: "u" };
  const ih = M.mcpPageValues(h, "a");
  assert.deepEqual(M.mcpPageEdit(h, ih, { ...ih, headers: [["A", "1"], ["", ""]] }).headers, { A: "1" });
  assert.deepEqual(M.mcpPageEdit(s, init, { ...init, args: [" -v ", ""] }).args, ["-v"]);
});
test("mcpPageEdit type", () => {
  const s = { command: "x" };
  const init = M.mcpPageValues(s, "a");
  assert.equal(M.mcpPageEdit(s, init, { ...init, type: "http", url: "u" }).type, "http");
  const h = { type: "http", url: "u", command: "c" };
  const ih = M.mcpPageValues(h, "a");
  assert.equal("type" in M.mcpPageEdit(h, ih, { ...ih, type: "stdio" }), false);
  const h2 = { type: "http", url: "u" };
  const i2 = M.mcpPageValues(h2, "a");
  assert.equal(M.mcpPageEdit(h2, i2, { ...i2, type: "stdio" }).type, "stdio");
});
test("mcpPageError", () => {
  assert.equal(M.mcpPageError({ type: "http", url: " " }), "url");
  assert.equal(M.mcpPageError({ type: "stdio", command: "" }), "command");
  assert.equal(M.mcpPageError({ type: "http", url: "u" }), "");
  assert.equal(M.mcpPageError({ type: "stdio", command: "x" }), "");
});
test("a2aPageEdit", () => {
  const p = { url: "u", description: "d" };
  const init = M.a2aPageValues(p, "peer");
  assert.equal(init.create, false);
  assert.equal(M.a2aPageEdit(p, init, { ...init, create: true }).create, true);
  assert.equal("description" in M.a2aPageEdit(p, init, { ...init, description: "" }), false);
  const c = { url: "u", create: true };
  const ic = M.a2aPageValues(c, "peer");
  assert.equal("create" in M.a2aPageEdit(c, ic, { ...ic, create: false }), false);
  assert.deepEqual(M.a2aPageEdit(p, init, { ...init }), p);
});
test("signInNeeded", () => {
  assert.equal(M.signInNeeded({ auth: "oauth" }, [{ name: "s", state: "needs_auth" }], "s"), true);
  assert.equal(M.signInNeeded({ auth: "oauth" }, [{ name: "s", state: "connected" }], "s"), false);
  assert.equal(M.signInNeeded({ auth: "oauth" }, [], "s"), false);
  assert.equal(M.signInNeeded({}, [{ name: "s", state: "needs_auth" }], "s"), false);
});

test("mcpPageValues/Edit permissions: written only when not automatic", () => {
  assert.equal(M.mcpPageValues({ command: "x" }, "a").permissions, "auto");
  assert.equal(M.mcpPageValues({ command: "x", permissions: "read_only" }, "a").permissions, "read_only");
  assert.equal(M.mcpPageValues({ command: "x", permissions: "bogus" }, "a").permissions, "ask");
  const s = { command: "x", foo: 1 };
  const init = M.mcpPageValues(s, "a");
  for (const v of ["allow", "read_only", "ask"]) {
    assert.equal(M.mcpPageEdit(s, init, { ...init, permissions: v }).permissions, v);
  }
  assert.equal("permissions" in M.mcpPageEdit(s, init, { ...init, permissions: "auto" }), false);
  const s2 = { command: "x", permissions: "allow" };
  const init2 = M.mcpPageValues(s2, "a");
  // A stored value is overridden by an explicit "" (= automatic): deleting the
  // key could not undo a value a lower config layer sets.
  assert.equal(M.mcpPageEdit(s2, init2, { ...init2, permissions: "auto" }).permissions, "");
  assert.deepEqual(M.mcpPageEdit(s2, init2, { ...init2 }), s2);
  // Stored "" stays "" when nothing changes; auto over an absent key writes nothing.
  const s3 = { command: "x", permissions: "" };
  const init3 = M.mcpPageValues(s3, "a");
  assert.deepEqual(M.mcpPageEdit(s3, init3, { ...init3 }), s3);
});

test("mcpPageEdit never writes permissions on an environment", () => {
  const env = { type: "http", url: "https://l/mcp", environment: { of: "ia", label: "Lab" } };
  const init = M.mcpPageValues(env, "ia-lab");
  const out = M.mcpPageEdit(env, init, { ...init, permissions: "allow" });
  assert.equal("permissions" in out, false);
  const withStale = { ...env, permissions: "allow" };
  const out2 = M.mcpPageEdit(withStale, M.mcpPageValues(withStale, "x"), { ...init, permissions: "ask" });
  assert.equal(out2.permissions, "allow");
});
