import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const { oauthCardModel, oauthLinkOk } = require("../oauth-card.js");

const payload = (link) => ({ kind: "oauth", prompt: "Sign in to github", link, item: { kind: "mcp", name: "github" } });

test("card model carries title, href and cancel", () => {
  assert.deepEqual(oauthCardModel(payload("/api/mcp/oauth/start?id=abc"), ""),
    { server: "github", title: "Connect to github", href: "/api/mcp/oauth/start?id=abc", cancel: true });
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
