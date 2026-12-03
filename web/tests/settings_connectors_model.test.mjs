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
