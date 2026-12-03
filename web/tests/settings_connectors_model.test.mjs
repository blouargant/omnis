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
  assert.deepEqual(r.inputs, ["t-2"]);
  assert.deepEqual(Object.keys(r.doc.servers), ["a", "a-2", "b"]);
  assert.throws(() => M.mergeImport(doc, "{nope"), /JSON/i);
  assert.throws(() => M.mergeImport(doc, "{}"));
});
test("search entries", () => {
  const e = M.connectorSearchEntries(M.connectorItems({ mcp, a2a, agents }));
  assert.deepEqual(e[0].route, { section: "connectors", item: "mcp:github" });
});
