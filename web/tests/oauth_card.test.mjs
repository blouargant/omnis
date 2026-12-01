import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const { oauthCardModel, oauthLinkOk, mcpAuthForSave } = require("../oauth-card.js");

const payload = (link) => ({ kind: "oauth", prompt: "Sign in to github", link, item: { kind: "mcp", name: "github" } });

test("card model carries title, href and cancel", () => {
  assert.deepEqual(oauthCardModel(payload("/api/mcp/oauth/start?id=abc"), ""),
    { server: "github", href: "/api/mcp/oauth/start?id=abc", cancel: true });
});

test("base path is honoured", () => {
  assert.equal(oauthCardModel(payload("/omnis/api/mcp/oauth/start?id=a"), "/omnis").href, "/omnis/api/mcp/oauth/start?id=a");
  assert.equal(oauthCardModel(payload("/api/mcp/oauth/start?id=a"), "/omnis").href, null);
  assert.equal(oauthCardModel(payload("/omnis2/x"), "/omnis").href, null);
});

test("foreign or malformed links are rejected", () => {
  for (const l of ["https://evil.example/x", "//evil.example/x", "javascript:alert(1)", "", undefined, "/a b", "/a\\b"]) {
    assert.equal(oauthLinkOk(l, ""), false, String(l));
    assert.equal(oauthCardModel(payload(l), "").href, null);
  }
});

test("mcpAuthForSave shapes auth/oauth", () => {
  const f = (s) => mcpAuthForSave(s, {});
  assert.deepEqual(f({}), {});
  assert.deepEqual(f({ auth: "none" }), {});
  assert.deepEqual(f({ auth: "oauth", oauth: {} }), { auth: "oauth" });
  assert.deepEqual(f({ auth: "oauth", oauth: { scopes: [], client_id: "" } }), { auth: "oauth" });
  assert.deepEqual(f({ auth: "oauth", oauth: { client_id: "c" } }), { auth: "oauth", oauth: { client_id: "c" } });
  assert.deepEqual(f({ auth: "oauth", oauth: { client_id: "c", client_secret: "x", scopes: ["a"] } }),
    { auth: "oauth", oauth: { client_id: "c", client_secret: "x", scopes: ["a"] } });
});

const { oauthStepAnswer, connectorRowView } = require("../oauth-card.js");

test("an answered oauth question reads as connected, a cancelled one as skipped", () => {
  assert.equal(oauthStepAnswer({ kind: "oauth" }, true).cancelled, false);
  assert.equal(oauthStepAnswer({ kind: "oauth" }, false).cancelled, true);
  // A non-oauth question cancelled server-side is always skipped.
  assert.equal(oauthStepAnswer({ kind: "text" }, true).cancelled, true);
});

test("connectors card: an oauth server's own state wins", () => {
  assert.deepEqual(connectorRowView({ state: "idle", auth: "oauth", oauth_state: "connected" }),
    { state: "connected", label: "env.mcp.connected" });
  assert.deepEqual(connectorRowView({ state: "idle", auth: "oauth", oauth_state: "needs_auth" }),
    { state: "idle", label: "mcp.oauth.needsSignIn" });
  assert.deepEqual(connectorRowView({ state: "error", auth: "oauth", oauth_state: "connected" }),
    { state: "error", label: "env.mcp.error" });
  assert.deepEqual(connectorRowView({ state: "idle" }), { state: "idle", label: "env.mcp.idle" });
});
