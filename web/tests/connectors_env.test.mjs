import { test } from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const M = require("../settings/connectors-model.js");

const clone = (x) => JSON.parse(JSON.stringify(x));
const base = () => ({
  servers: {
    ia: { type: "http", url: "https://prod.example/mcp", auth: "oauth", oauth: { client_id: "c" }, headers: { Authorization: "Bearer ${input:tok}" }, skills: false, apps: false, deferred: true, read_only: true },
    local: { command: "x" },
  },
  inputs: [{ id: "tok", type: "promptString", description: "Token", password: true }],
});

test("environmentGroups: a plain server is not a connector", () => {
  assert.deepEqual(M.environmentGroups(base()), []);
});

test("addEnvironment on a plain server: parent becomes default env, new entry named <connector>-<slug>", () => {
  const r = M.addEnvironment(base(), "ia", { label: "Lab Test", url: "https://lab.example/mcp", parentLabel: "Prod" });
  assert.equal(r.server, "ia-lab-test");
  const s = r.doc.servers;
  assert.deepEqual(s.ia.environment, { label: "Prod", default: true });
  assert.deepEqual(s["ia-lab-test"].environment, { of: "ia", label: "Lab Test" });
  assert.equal(s["ia-lab-test"].url, "https://lab.example/mcp");
  assert.equal(s["ia-lab-test"].auth, "oauth");
  assert.deepEqual(s["ia-lab-test"].oauth, { client_id: "c" });
  assert.equal(s["ia-lab-test"].skills, false);
  assert.equal(s["ia-lab-test"].apps, false);
  assert.equal(s["ia-lab-test"].deferred, true);
  assert.equal(s["ia-lab-test"].read_only, undefined, "read_only is connector-level");
  assert.equal(s["ia-lab-test"].type, "http");
});

test("addEnvironment defaults the parent's label to 'default'", () => {
  const r = M.addEnvironment(base(), "ia", { label: "Lab", url: "https://l/mcp" });
  assert.equal(r.doc.servers.ia.environment.label, "default");
});

test("two environments never share an input id", () => {
  const a = M.addEnvironment(base(), "ia", { label: "Lab", url: "https://l/mcp" });
  const b = M.addEnvironment(a.doc, "ia", { label: "Dev", url: "https://d/mcp" });
  assert.equal(b.doc.servers["ia-lab"].headers.Authorization, "Bearer ${input:tok-lab}");
  assert.equal(b.doc.servers["ia-dev"].headers.Authorization, "Bearer ${input:tok-dev}");
  assert.equal(b.doc.servers.ia.headers.Authorization, "Bearer ${input:tok}");
  const ids = b.doc.inputs.map((i) => i.id).sort();
  assert.deepEqual(ids, ["tok", "tok-dev", "tok-lab"]);
  assert.equal(b.doc.inputs.find((i) => i.id === "tok-lab").password, true);
  // later additions leave the parent untouched
  assert.deepEqual(b.doc.servers.ia.environment, a.doc.servers.ia.environment);
});

test("addEnvironment: name collision gets -2, never mutates the input", () => {
  const d = base();
  d.servers["ia-lab"] = { command: "y" };
  const before = clone(d);
  const r = M.addEnvironment(d, "ia", { label: "Lab", url: "https://l/mcp" });
  assert.equal(r.server, "ia-lab-2");
  assert.deepEqual(d, before);
});

test("addEnvironment rejects a stdio connector and the label none", () => {
  assert.throws(() => M.addEnvironment(base(), "local", { label: "x", url: "https://x" }));
  assert.throws(() => M.addEnvironment(base(), "ia", { label: "None", url: "https://x" }));
  assert.throws(() => M.addEnvironment(base(), "ia", { label: "", url: "https://x" }));
  assert.throws(() => M.addEnvironment(base(), "ia", { label: "Lab", url: "" }));
});

test("environmentGroups groups parent and environments; duplicate label refused", () => {
  const a = M.addEnvironment(base(), "ia", { label: "Lab", url: "https://l/mcp" });
  const g = M.environmentGroups(a.doc);
  assert.equal(g.length, 1);
  assert.equal(g[0].name, "ia");
  assert.deepEqual(g[0].environments.map((e) => [e.server, e.label, e.default]), [["ia", "default", true], ["ia-lab", "Lab", false]]);
  assert.throws(() => M.addEnvironment(a.doc, "ia", { label: "lab", url: "https://z" }));
});

test("connectorItems hides environment rows", () => {
  const a = M.addEnvironment(base(), "ia", { label: "Lab", url: "https://l/mcp" });
  const items = M.connectorItems({ mcp: a.doc });
  assert.deepEqual(items.map((i) => i.name).sort(), ["ia", "local"]);
  assert.equal(items.find((i) => i.name === "ia").envCount, 2);
});

test("renameEnvironment changes the label only", () => {
  const a = M.addEnvironment(base(), "ia", { label: "Lab", url: "https://l/mcp" });
  const d = M.renameEnvironment(a.doc, "ia-lab", "Laboratory");
  assert.equal(d.servers["ia-lab"].environment.label, "Laboratory");
  assert.equal(d.servers["ia-lab"].environment.of, "ia");
  assert.throws(() => M.renameEnvironment(a.doc, "ia-lab", "DEFAULT"));
});

test("setDefaultEnvironment leaves exactly one default, or none", () => {
  const a = M.addEnvironment(base(), "ia", { label: "Lab", url: "https://l/mcp" });
  const d = M.setDefaultEnvironment(a.doc, "ia", "ia-lab");
  const g = M.environmentGroups(d)[0];
  assert.deepEqual(g.environments.filter((e) => e.default).map((e) => e.server), ["ia-lab"]);
  const n = M.setDefaultEnvironment(d, "ia", null);
  assert.equal(M.environmentGroups(n)[0].environments.some((e) => e.default), false);
  assert.equal("default" in n.servers["ia-lab"].environment, false);
});

test("removeEnvironment drops the inputs created for it, keeps shared ones", () => {
  let d = M.addEnvironment(base(), "ia", { label: "Lab", url: "https://lab.example/mcp" }).doc;
  d = M.addEnvironment(d, "ia", { label: "Pre", url: "https://pre.example/mcp" }).doc;
  assert.deepEqual(d.inputs.map((i) => i.id).sort(), ["tok", "tok-lab", "tok-pre"]);
  const r = M.removeEnvironment(d, "ia-lab");
  assert.equal(r.servers["ia-lab"], undefined);
  assert.deepEqual(r.inputs.map((i) => i.id).sort(), ["tok", "tok-pre"]);
  // Still a connector: the parent keeps its environment.
  assert.deepEqual(r.servers.ia.environment, { label: "default", default: true });
});

test("removeEnvironment keeps an input another server still references", () => {
  let d = M.addEnvironment(base(), "ia", { label: "Lab", url: "https://lab.example/mcp" }).doc;
  d.servers.other = { type: "http", url: "https://o.example/mcp", headers: { X: "${input:tok-lab}" } };
  const r = M.removeEnvironment(d, "ia-lab");
  assert.ok(r.inputs.some((i) => i.id === "tok-lab"));
});

test("removeEnvironment of the last environment leaves a plain server", () => {
  const d = M.addEnvironment(base(), "ia", { label: "Lab", url: "https://lab.example/mcp" }).doc;
  const r = M.removeEnvironment(d, "ia-lab");
  assert.equal(r.servers.ia.environment, undefined);
  assert.deepEqual(M.environmentGroups(r), []);
  assert.deepEqual(r.inputs.map((i) => i.id), ["tok"]);
  assert.throws(() => M.removeEnvironment(r, "ia"));
});

test("addEnvironment does not copy permissions: the runtime takes the parent's", () => {
  const b = base();
  b.servers.ia.permissions = "read_only";
  const r = M.addEnvironment(b, "ia", { label: "Lab", url: "https://l/mcp" });
  assert.equal("permissions" in r.doc.servers["ia-lab"], false);
});
