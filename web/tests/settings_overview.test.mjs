// Pure helpers of the Settings Overview page.
import { test } from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const { collectAttention, tiles } = require("../settings/overview.js");

test("collectAttention lists oauth, provider, then subscription problems", () => {
  const items = collectAttention({
    oauth: { servers: [
      { name: "aiforge", url: "https://x/mcp", state: "needs_auth" },
      { name: "gh", url: "https://y", state: "connected" },
    ] },
    health: { providers: [{ ref: "scw", ok: false, error: "timeout" }, { ref: "ok", ok: true }] },
    update: undefined,
    eventSubs: { subscriptions: [
      { id: "s1", server: "a", event: "e", status: "error", last_error: "boom" },
      { id: "s2", server: "a", event: "e", status: "active" },
    ] },
  });
  assert.deepEqual(items.map((i) => i.kind), ["oauth", "provider", "subscription"]);
  assert.equal(items[0].action, "signIn");
  assert.deepEqual(items[0].route, { section: "connectors", item: "mcp:aiforge" });
  assert.equal(items[1].detail, "timeout");
  assert.deepEqual(items[1].route, { section: "models", item: "provider:scw" });
  assert.equal(items[2].action, "retrySub");
  assert.deepEqual(items[2].route, { section: "automations", item: "event:s1" });
});

test("collectAttention covers update, skills errors, warnings and restart", () => {
  const items = collectAttention({
    update: { available: true, latest: "v2", current: "v1" },
    mcpSkills: { servers: [{ server: "a", last_error: "bad" }, { server: "b", last_error: "" }] },
    configWarnings: ["squad x dropped"],
    restartPending: true,
  });
  assert.deepEqual(items.map((i) => i.kind), ["update", "mcpSkills", "warning", "restart"]);
  assert.equal(items[0].action, "update");
  assert.equal(items[3].action, "restart");
});

test("collectAttention skips skills rows that need no action or duplicate a sign-in", () => {
  const items = collectAttention({
    oauth: { servers: [{ name: "aiforge", state: "needs_auth" }] },
    mcpSkills: { servers: [
      { server: "aiforge", last_error: "Sign in to the server to sync its skills" },
      { server: "a", last_error: "The server is not loaded yet" },
      { server: "b", last_error: "No user has a credential for this server yet" },
      { server: "c", last_error: "Skills sync failed (see the server log)" },
    ] },
  });
  assert.deepEqual(items.map((i) => [i.kind, i.server || i.detail]), [
    ["oauth", "aiforge"],
    ["mcpSkills", "Skills sync failed (see the server log)"],
  ]);
});

test("collectAttention with every source missing is empty", () => {
  assert.deepEqual(collectAttention({}), []);
  assert.deepEqual(collectAttention(undefined), []);
});

test("tiles builds only the tiles whose source is present", () => {
  const out = tiles({
    permissions: { permissions: { defaultMode: "acceptEdits" } },
    hooks: { hooks: { PreToolUse: [{ hooks: [{}, {}] }] } },
  });
  assert.equal(out.length, 1);
  assert.equal(out[0].section, "permissions");
  assert.equal(out[0].line, "Mode: acceptEdits · 2 hooks");
});

test("tiles counts agents, connectors to reconnect and unreachable providers", () => {
  const out = tiles({
    agent: { agents: [{}, {}], squads: [{}, { hidden: true }] },
    mcp: { servers: { a: {}, b: {} } },
    a2a: { agents: { c: {} } },
    oauth: { servers: [{ state: "needs_auth" }] },
    models: { models: { m: {} } },
    health: { providers: [{ ok: false }] },
  });
  const by = Object.fromEntries(out.map((t) => [t.section, t.line]));
  assert.equal(by.agents, "2 agents · 1 squad");
  assert.equal(by.connectors, "3 connectors · 1 to reconnect");
  assert.equal(by.models, "1 model · 1 provider unreachable");
});
