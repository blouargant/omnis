import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const P = require("../mcp-app-proxy.js");
const A = require("../mcp-apps.js");

const SPEC_DEFAULT = "default-src 'none'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; media-src 'self' data:; connect-src 'none';";

function fakeDoc() {
  const head = { children: [], appendChild(el) { this.children.push(el); return el; } };
  return {
    head,
    createElement(tag) {
      return { tagName: tag.toUpperCase(), attrs: {}, setAttribute(k, v) { this.attrs[k] = String(v); } };
    },
  };
}

test("proxy: loads in node without running the browser part", () => {
  assert.equal(typeof P.bindProxyRealm, "function");
  assert.equal(typeof P.buildCSP, "function");
});

test("proxy: bindProxyRealm adds the View's CSP as a meta to the proxy's own head", () => {
  const doc = fakeDoc();
  const policy = A.buildCSP({ connect: ["https://api.example.com"] }, "proxy");
  P.bindProxyRealm(doc, policy);
  assert.equal(doc.head.children.length, 1);
  const meta = doc.head.children[0];
  assert.equal(meta.tagName, "META");
  assert.equal(meta.attrs["http-equiv"], "Content-Security-Policy");
  assert.equal(meta.attrs.content, policy);
  assert.match(meta.attrs.content, /connect-src https:\/\/api\.example\.com/);
});

test("proxy: an invalid policy string binds the realm with the spec default", () => {
  for (const bad of ["", "default-src *\n", "x <script>", 'a"b', null, undefined]) {
    const doc = fakeDoc();
    P.bindProxyRealm(doc, bad);
    const c = doc.head.children[0].attrs.content;
    assert.ok(c.startsWith(SPEC_DEFAULT), JSON.stringify(bad));
    assert.match(c, /connect-src 'none'/);
  }
});

test("proxy: its own buildCSP adds form-action 'none' and keeps the spec default verbatim first", () => {
  assert.equal(P.buildCSP(null), SPEC_DEFAULT + " form-action 'none';");
  assert.match(P.buildCSP({ connect: ["https://a.example.com"] }), /; form-action 'none'$/);
});
