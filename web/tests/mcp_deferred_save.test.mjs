// The MCP form's save path rebuilds each server from a field whitelist; a key
// missing there is silently dropped on Save. `deferred` must be carried over.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const src = readFileSync(new URL("../settings.js", import.meta.url), "utf8");

test("MCP save keeps the boolean deferred flag", () => {
  assert.match(src, /typeof s\.deferred === "boolean"\) out\.deferred = s\.deferred;/);
});
