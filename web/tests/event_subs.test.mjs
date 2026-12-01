import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const { parseWatchCommand, subscriptionSummary, argumentFields } = require("../event-subs.js");

test("parses server, event and instructions", () => {
  assert.deepEqual(parseWatchCommand("iaparc workload.status: tell me when it fails"),
    { server: "iaparc", event: "workload.status", arguments: {}, instructions: "tell me when it fails" });
});

test("parses JSON arguments that contain colons and braces", () => {
  const r = parseWatchCommand('iaparc workload.status {"ids":["a:1"],"o":{"x":"}"}}: watch');
  assert.deepEqual(r.arguments, { ids: ["a:1"], o: { x: "}" } });
  assert.equal(r.instructions, "watch");
});

test("a colon inside the instructions is kept", () => {
  assert.equal(parseWatchCommand("s e: note: this").instructions, "note: this");
});

test("errors", () => {
  assert.equal(parseWatchCommand("").error, "usage");
  assert.equal(parseWatchCommand("onlyserver").error, "usage");
  assert.equal(parseWatchCommand("s e {bad}: x").error, "json");
  assert.equal(parseWatchCommand("s e [1]: x").error, "colon");
  assert.equal(parseWatchCommand("s e do it").error, "colon");
  assert.equal(parseWatchCommand("s e:   ").error, "instructions");
});

test("summary line", () => {
  assert.equal(subscriptionSummary({ server: "iaparc", event: "workload.status", match: { state: ["failed", "done"] }, status: "paused" }),
    "iaparc/workload.status · state=failed|done · paused");
  assert.equal(subscriptionSummary({ server: "a", event: "b", status: "active" }), "a/b · active");
});

test("argument fields from an input schema", () => {
  const f = argumentFields({
    properties: {
      kind: { enum: ["a", "b"] }, states: { type: "array", items: { enum: ["x", "y"] } },
      name: { type: "string", description: "n" }, n: { type: "integer" }, o: { type: "object" },
    }, required: ["kind"],
  });
  assert.deepEqual(f.map(x => [x.name, x.kind, x.required]),
    [["kind", "select", true], ["states", "multi", false], ["name", "text", false], ["n", "number", false], ["o", "json", false]]);
  assert.deepEqual(argumentFields(null), []);
});

test("a kept add form is reused only when built for the same servers", () => {
  const { reusableAddForm, addFormServersKey } = require("../event-subs.js");
  const node = (servers, built = "1") => ({ dataset: { built, servers: addFormServersKey(servers) } });
  assert.equal(reusableAddForm(null, ["a"]), false);
  assert.equal(reusableAddForm(node(["a"], ""), ["a"]), false);
  assert.equal(reusableAddForm(node(["a"]), ["a"]), true);
  assert.equal(reusableAddForm(node(["a"]), ["a", "b"]), false);
  assert.equal(reusableAddForm(node(["a"]), []), false);
});
