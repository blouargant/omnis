import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const { bindingOptions, changedBindings, envRowText } = require("../collection-env.js");

const conn = {
  name: "iaparc",
  environments: [
    { server: "iaparc", label: "Prod", default: false },
    { server: "iaparc-lab", label: "Lab", default: true },
  ],
};
const t = (k, v) => (v ? `${k}:${JSON.stringify(v)}` : k);

test("options: default first, environments, None last", () => {
  const o = bindingOptions(conn, "", t);
  assert.deepEqual(o.map((x) => x.value), ["", "iaparc", "iaparc-lab", "none"]);
  assert.equal(o[0].label, 'collections.env.default:{"label":"Lab"}');
  assert.equal(o[1].label, "Prod");
  assert.equal(o[3].label, "collections.env.none");
  assert.deepEqual(o.map((x) => x.selected), [true, false, false, false]);
});

test("current value is marked", () => {
  const o = bindingOptions(conn, "iaparc-lab", t);
  assert.deepEqual(o.map((x) => x.selected), [false, false, true, false]);
  assert.equal(bindingOptions(conn, "none", t)[3].selected, true);
});

test("no default environment labels Default (none)", () => {
  const c = { name: "x", environments: [{ server: "a", label: "A", default: false }] };
  assert.equal(bindingOptions(c, "", t)[0].label, 'collections.env.default:{"label":"collections.env.noneLower"}');
});

test("a stored binding that is no longer an environment stays selected", () => {
  const o = bindingOptions(conn, "gone", t);
  assert.deepEqual(o.map((x) => x.value), ["", "iaparc", "iaparc-lab", "gone", "none"]);
  assert.equal(o[3].label, 'collections.env.missing:{"server":"gone"}');
  assert.deepEqual(o.map((x) => x.selected), [false, false, false, true, false]);
});

test("changedBindings sends only changed keys", () => {
  assert.deepEqual(changedBindings({ a: "x", b: "" }, { a: "x", b: "none", c: "" }), { b: "none" });
  assert.deepEqual(changedBindings({ a: "x" }, { a: "" }), { a: "" });
  assert.deepEqual(changedBindings({}, {}), {});
});

test("envRowText", () => {
  assert.equal(envRowText("iaparc", { label: "Lab" }, t), "iaparc: Lab");
  assert.equal(envRowText("iaparc", null, t), 'env.mcpEnv.none:{"connector":"iaparc"}');
});

test("envRowText falls back to the server name when the label is empty", () => {
  assert.equal(envRowText("iaparc", { server: "iaparc-lab", label: "" }, t), "iaparc: iaparc-lab");
  assert.equal(envRowText("iaparc", { server: "iaparc-lab" }, t), "iaparc: iaparc-lab");
});
