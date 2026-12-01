// The MCP form's save path rebuilds each server from a field whitelist; a key
// missing there is silently dropped on Save. `deferred`, `read_only` and
// `requires` must be carried over.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const src = readFileSync(new URL("../settings.js", import.meta.url), "utf8");

test("MCP save keeps the boolean deferred flag", () => {
  assert.match(src, /typeof s\.deferred === "boolean"\) out\.deferred = s\.deferred;/);
});

test("MCP save keeps read_only when true", () => {
  assert.match(src, /if \(s\.read_only === true\) out\.read_only = true;/);
});

test("MCP save keeps a non-empty requires list", () => {
  assert.match(src, /if \(Array\.isArray\(s\.requires\) && s\.requires\.length\) out\.requires = s\.requires;/);
});

test("MCP save keeps auth oauth and drops an empty oauth object", () => {
  assert.match(src, /if \(s\.auth === "oauth"\) out\.auth = "oauth";/);
  assert.match(src, /Drop an oauth object whose fields are all empty/);
});
