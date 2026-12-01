import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { readFileSync } from "node:fs";

const require = createRequire(import.meta.url);
const A = require("../mcp-apps.js");

const DEFAULT_CSP = "default-src 'none'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; media-src 'self' data:; connect-src 'none';";

function directive(policy, name) {
  const d = policy.split(";").map((s) => s.trim()).find((s) => s.startsWith(name + " "));
  return d ? d.slice(name.length + 1).split(/\s+/) : null;
}

test("CSP default is the spec's, verbatim, then form-action 'none', in both modes", () => {
  assert.equal(A.buildCSP(null, "proxy"), DEFAULT_CSP + " form-action 'none';");
  assert.equal(A.buildCSP(undefined, "sealed"), DEFAULT_CSP + " form-action 'none';");
});

test("form-action 'none' in every built policy", () => {
  for (const mode of ["sealed", "proxy"]) {
    assert.deepEqual(directive(A.buildCSP({ connect: ["https://a.example.com"] }, mode), "form-action"), ["'none'"]);
    assert.deepEqual(directive(A.buildCSP({}, mode), "form-action"), ["'none'"]);
    assert.deepEqual(directive(A.buildCSP(null, mode), "form-action"), ["'none'"]);
  }
});

test("declared domains land in the right directives", () => {
  const p = A.buildCSP({
    connect: ["https://api.example.com"], resource: ["https://cdn.example.com", "https://*.fonts.example.com"],
    frame: ["https://embed.example.com"], base_uri: ["https://base.example.com"],
  }, "proxy");
  assert.deepEqual(directive(p, "connect-src"), ["https://api.example.com"]);
  assert.deepEqual(directive(p, "frame-src"), ["https://embed.example.com"]);
  assert.deepEqual(directive(p, "base-uri"), ["https://base.example.com"]);
  for (const d of ["script-src", "style-src", "img-src", "media-src", "font-src"]) {
    assert.ok(directive(p, d).includes("https://cdn.example.com"), d);
  }
  assert.deepEqual(directive(p, "font-src"), ["https://cdn.example.com", "https://*.fonts.example.com"]);
  assert.deepEqual(directive(p, "default-src"), ["'none'"]);
  assert.deepEqual(directive(p, "object-src"), ["'none'"]);
});

test("empty declared lists close connect, frame and base-uri", () => {
  const p = A.buildCSP({}, "sealed");
  assert.deepEqual(directive(p, "connect-src"), ["'none'"]);
  assert.deepEqual(directive(p, "frame-src"), ["'none'"]);
  assert.deepEqual(directive(p, "base-uri"), ["'none'"]);
  assert.deepEqual(directive(p, "font-src"), ["'none'"]);
});

test("'self' never in connect-src; only in proxy mode elsewhere", () => {
  const csp = { connect: ["https://a.example.com"], resource: ["https://r.example.com"] };
  for (const mode of ["sealed", "proxy"]) {
    assert.ok(!directive(A.buildCSP(csp, mode), "connect-src").includes("'self'"));
    assert.ok(!directive(A.buildCSP(null, mode), "connect-src").includes("'self'"));
  }
  assert.ok(!A.buildCSP(csp, "sealed").includes("'self'"));
  const p = A.buildCSP(csp, "proxy");
  for (const d of ["script-src", "style-src", "img-src", "media-src"]) assert.ok(directive(p, d).includes("'self'"), d);
  assert.ok(!directive(p, "font-src").includes("'self'"));
});

test("output is one line without < or \" (proxy-compatible) and hostile domains are dropped", () => {
  const p = A.buildCSP({
    connect: ["https://ok.example.com", "https://x.com; script-src *", "https://a.com\"><script>", "javascript:alert(1)", "https://a b.com", 5],
    resource: ["http://r.example.com"],
  }, "proxy");
  assert.doesNotMatch(p, /[\r\n<"]/);
  assert.deepEqual(directive(p, "connect-src"), ["https://ok.example.com"]);
  assert.ok(!p.includes("javascript:"));
});

test("injectCSP puts the meta first in <head>", () => {
  const out = A.injectCSP("<!doctype html><html><head><title>x</title></head><body></body></html>", { connect: ["https://a.example.com"] });
  assert.ok(out.slice(out.indexOf("<!doctype html>") + "<!doctype html>".length).startsWith('<meta http-equiv="Content-Security-Policy" content="'));
  assert.match(out, /connect-src https:\/\/a\.example\.com/);
});

test("injectCSP handles head attributes, missing head, header lookalikes", () => {
  const meta = '<meta http-equiv="Content-Security-Policy"';
  let out = A.injectCSP('<html><head lang="en"><title>t</title></head></html>', null);
  assert.ok(out.indexOf(meta) < out.indexOf("<title>"));
  out = A.injectCSP("<html><body><header>h</header></body></html>", null);
  assert.ok(out.indexOf(meta) < out.indexOf("<body>"));
  out = A.injectCSP("<p>fragment</p>", null);
  assert.ok(out.startsWith(meta));
  assert.ok(out.endsWith("<p>fragment</p>"));
});

test("injectCSP accepts a ready policy string and escapes the attribute", () => {
  const out = A.injectCSP("<head></head>", "default-src 'none'");
  assert.ok(out.includes('content="default-src \'none\'"'));
  const bad = A.injectCSP("<head></head>", 'x"><script>');
  assert.ok(!bad.includes("<script>"));
});

test("validateMessage: well-formed shapes", () => {
  assert.deepEqual(A.validateMessage({ jsonrpc: "2.0", id: 1, method: "ping" }), { ok: true, kind: "request" });
  assert.deepEqual(A.validateMessage({ jsonrpc: "2.0", id: "a", method: "x", params: {} }), { ok: true, kind: "request" });
  assert.deepEqual(A.validateMessage({ jsonrpc: "2.0", method: "ui/notifications/initialized" }), { ok: true, kind: "notification" });
  assert.deepEqual(A.validateMessage({ jsonrpc: "2.0", id: 1, result: {} }), { ok: true, kind: "response" });
  assert.deepEqual(A.validateMessage({ jsonrpc: "2.0", id: 1, error: { code: -32601, message: "no" } }), { ok: true, kind: "response" });
});

test("validateMessage: malformed shapes rejected", () => {
  const bad = [
    null, undefined, 3, "x", [], {},
    { id: 1, method: "x" },
    { jsonrpc: "1.0", id: 1, method: "x" },
    { jsonrpc: "2.0" },
    { jsonrpc: "2.0", method: 5 },
    { jsonrpc: "2.0", method: "" },
    { jsonrpc: "2.0", id: null, method: "x" },
    { jsonrpc: "2.0", id: {}, method: "x" },
    { jsonrpc: "2.0", id: 1, method: "x", params: 5 },
    { jsonrpc: "2.0", id: 1 },
    { jsonrpc: "2.0", id: 1, result: {}, error: { code: 1, message: "m" } },
    { jsonrpc: "2.0", id: 1, error: { code: "1", message: "m" } },
    { jsonrpc: "2.0", id: 1, error: "boom" },
    { jsonrpc: "2.0", id: 1, method: "x", result: {} },
  ];
  for (const m of bad) {
    const r = A.validateMessage(m);
    assert.equal(r.ok, false, JSON.stringify(m));
    assert.equal(typeof r.error, "string");
  }
});

function harness(opts) {
  const sent = [];
  const timers = [];
  const o = Object.assign({
    setTimeout: (fn, ms) => { const t = { fn, ms, cleared: false }; timers.push(t); return t; },
    clearTimeout: (t) => { if (t) t.cleared = true; },
  }, opts || {});
  const lc = A.createLifecycle((m) => sent.push(m), o);
  const fire = (ms) => timers.filter((t) => t.ms === ms && !t.cleared).forEach((t) => { t.cleared = true; t.fn(); });
  const init = () => {
    lc.onMessage({ jsonrpc: "2.0", id: 1, method: "ui/initialize", params: {} });
    lc.onMessage({ jsonrpc: "2.0", method: "ui/notifications/initialized" });
  };
  return { lc, sent, fire, init };
}

test("lifecycle: nothing is sent before initialized; queued then flushed input-first", () => {
  const { lc, sent, init } = harness({ initializeResult: { protocolVersion: "2026-01-26" } });
  assert.equal(lc.state, "loading");
  lc.toolResult({ content: [] });
  lc.toolInput({ a: 1 });
  assert.equal(sent.length, 0);
  lc.onMessage({ jsonrpc: "2.0", id: 1, method: "ui/initialize", params: {} });
  // the initialize response is the only thing allowed before `initialized`
  assert.equal(sent.length, 1);
  assert.deepEqual(sent[0], { jsonrpc: "2.0", id: 1, result: { protocolVersion: "2026-01-26" } });
  assert.equal(lc.state, "loading");
  lc.onMessage({ jsonrpc: "2.0", method: "ui/notifications/initialized" });
  assert.equal(lc.state, "initialized");
  assert.deepEqual(sent.slice(1).map((m) => m.method), ["ui/notifications/tool-input", "ui/notifications/tool-result"]);
  assert.deepEqual(sent[1].params, { arguments: { a: 1 } });
  assert.deepEqual(sent[2].params, { content: [] });
  assert.ok(sent.slice(1).every((m) => m.id === undefined && m.jsonrpc === "2.0"));
  void init;
});

test("lifecycle: result before input is reordered, input at most once", () => {
  const { lc, sent, init } = harness();
  init();
  sent.length = 0;
  lc.toolResult({ content: [{ type: "text", text: "r" }] });
  assert.equal(sent.length, 0, "result held until the input is known");
  lc.toolInput({ q: 1 });
  lc.toolInput({ q: 2 });
  assert.deepEqual(sent.map((m) => m.method), ["ui/notifications/tool-input", "ui/notifications/tool-result"]);
  assert.deepEqual(sent[0].params, { arguments: { q: 1 } });
  lc.toolResult({ content: [] });
  assert.equal(sent.length, 2, "result also at most once");
});

test("lifecycle: input then result after initialized go out immediately", () => {
  const { lc, sent, init } = harness();
  init();
  sent.length = 0;
  lc.toolInput({});
  assert.equal(sent.length, 1);
  lc.toolResult({ content: [] });
  assert.equal(sent.length, 2);
});

test("lifecycle: cancel is queued, sends tool-cancelled, drops a later result", () => {
  const { lc, sent, init } = harness();
  lc.toolInput({});
  lc.cancel("user stopped");
  assert.equal(sent.length, 0);
  init();
  sent.shift(); // the initialize response
  assert.deepEqual(sent.map((m) => m.method), ["ui/notifications/tool-input", "ui/notifications/tool-cancelled"]);
  assert.deepEqual(sent[1].params, { reason: "user stopped" });
  lc.toolResult({ content: [] });
  assert.equal(sent.length, 2);
});

test("lifecycle: ping is answered, unknown requests are left to the caller", () => {
  const { lc, sent } = harness();
  assert.equal(lc.onMessage({ jsonrpc: "2.0", id: 7, method: "ping" }), true);
  assert.deepEqual(sent[0], { jsonrpc: "2.0", id: 7, result: {} });
  assert.equal(lc.onMessage({ jsonrpc: "2.0", id: 8, method: "tools/call", params: {} }), false);
  assert.equal(lc.onMessage({ jsonrpc: "2.0", method: "ui/notifications/size-changed", params: {} }), false);
});

test("teardown resolves on the View's answer", async () => {
  const { lc, sent, init } = harness();
  init();
  sent.length = 0;
  const p = lc.teardown("tab closed");
  assert.equal(sent.length, 1);
  assert.equal(sent[0].method, "ui/resource-teardown");
  assert.deepEqual(sent[0].params, { reason: "tab closed" });
  assert.notEqual(sent[0].id, undefined);
  lc.onMessage({ jsonrpc: "2.0", id: sent[0].id, result: {} });
  await p;
  assert.equal(lc.state, "closed");
  lc.toolInput({});
  assert.equal(sent.length, 1, "nothing after close");
});

test("teardown resolves after 1 s without an answer", async () => {
  const { lc, sent, fire, init } = harness();
  init();
  const p = lc.teardown("x");
  let done = false;
  p.then(() => { done = true; });
  await Promise.resolve();
  assert.equal(done, false);
  fire(1000);
  await p;
  assert.equal(lc.state, "closed");
  assert.equal(sent.at(-1).method, "ui/resource-teardown");
});

test("teardown of a View that never initialized resolves at once, sending nothing", async () => {
  const { lc, sent } = harness();
  await lc.teardown("x");
  assert.equal(sent.length, 0);
  assert.equal(lc.state, "closed");
});

test("init timeout: reports 'not started' after 10 s on a fake clock, not once initialized", () => {
  let hits = 0;
  const a = harness({ onInitTimeout: () => { hits++; } });
  assert.equal(a.lc.timedOut, false);
  a.fire(9999);
  assert.equal(hits, 0);
  a.fire(10000);
  assert.equal(hits, 1);
  assert.equal(a.lc.timedOut, true);
  assert.equal(a.lc.state, "loading");

  let hits2 = 0;
  const b = harness({ onInitTimeout: () => { hits2++; } });
  b.init();
  b.fire(10000);
  assert.equal(hits2, 0);
  assert.equal(b.lc.timedOut, false);
});

test("acceptsOnlyOwnFrame", () => {
  const mine = {}, other = {};
  assert.equal(A.acceptsOnlyOwnFrame({ source: mine }, mine), true);
  assert.equal(A.acceptsOnlyOwnFrame({ source: other }, mine), false);
  assert.equal(A.acceptsOnlyOwnFrame({ source: null }, mine), false);
  assert.equal(A.acceptsOnlyOwnFrame({ source: null }, null), false);
  assert.equal(A.acceptsOnlyOwnFrame(null, mine), false);
  assert.equal(A.acceptsOnlyOwnFrame({ source: mine, origin: "https://a" }, mine, "https://a"), true);
  assert.equal(A.acceptsOnlyOwnFrame({ source: mine, origin: "https://b" }, mine, "https://a"), false);
});

test("hostContext", () => {
  const c = A.hostContext({ theme: "dark", locale: "fr", timeZone: "Europe/Paris", displayMode: "inline", tool: { name: "t", server: "s" }, variables: { "--color-background-primary": "#fff" } });
  assert.equal(c.theme, "dark");
  assert.equal(c.locale, "fr");
  assert.equal(c.timeZone, "Europe/Paris");
  assert.equal(c.displayMode, "inline");
  assert.deepEqual(c.availableDisplayModes, ["inline", "fullscreen"]);
  assert.deepEqual(c.containerDimensions, { maxHeight: 640 });
  assert.equal(c.platform, "web");
  assert.deepEqual(c.toolInfo, { tool: { name: "t", server: "s" } });
  assert.deepEqual(c.styles, { variables: { "--color-background-primary": "#fff" } });
  const f = A.hostContext({ theme: "light", displayMode: "fullscreen" });
  assert.equal(f.containerDimensions, undefined);
  assert.equal(f.toolInfo, undefined);
  assert.equal(f.theme, "light");
  assert.deepEqual(f.styles, { variables: {} });
});

test("constants", () => {
  assert.equal(A.PROTOCOL_VERSION, "2026-01-26");
});

const META = '<meta http-equiv="Content-Security-Policy"';

function injectionCases(inject) {
  let out = inject("<!-- <head> --><html><head><title>t</title></head></html>");
  assert.ok(out.startsWith(META), "comment containing <head>");
  out = inject("<script>alert(1)</script><head></head>");
  assert.ok(out.indexOf(META) < out.indexOf("<script>"), "script before head");
  out = inject('<script>var s = "<head>";</script>');
  assert.ok(out.indexOf(META) < out.indexOf("<script>"), "<head> in a script string");
  out = inject("\uFEFF  <!DOCTYPE html>\n<html><head></head></html>");
  assert.ok(out.startsWith("\uFEFF  <!DOCTYPE html>" + META) || /^\uFEFF\s*<!DOCTYPE html>\s*<meta http-equiv/.test(out), "doctype stays first");
  assert.ok(out.indexOf("<!DOCTYPE") < out.indexOf(META));
  assert.ok(out.indexOf(META) < out.indexOf("<html>"));
}

test("injectCSP never searches for <head>: meta goes first, after an optional doctype", () => {
  injectionCases((h) => A.injectCSP(h, null));
});

test("mcp-app-proxy.js withCSP follows the same rule", () => {
  const src = readFileSync(new URL("../mcp-app-proxy.js", import.meta.url), "utf8");
  const m = /function withCSP\(html, csp\) \{[\s\S]*?\n  \}\n/.exec(src);
  assert.ok(m, "withCSP found");
  const withCSP = new Function("buildCSP", "escAttr", m[0] + "return withCSP;")(() => "default-src 'none'", (x) => x);
  injectionCases((h) => withCSP(h, null));
});

test("lifecycle: initialized before ui/initialize is ignored; a repeated initialize is an error", () => {
  const { lc, sent } = harness({ initializeResult: { protocolVersion: "2026-01-26" } });
  lc.toolInput({});
  lc.onMessage({ jsonrpc: "2.0", method: "ui/notifications/initialized" });
  assert.equal(lc.state, "loading");
  assert.equal(sent.length, 0);
  lc.onMessage({ jsonrpc: "2.0", id: 1, method: "ui/initialize", params: {} });
  lc.onMessage({ jsonrpc: "2.0", id: 2, method: "ui/initialize", params: {} });
  assert.equal(sent.length, 2);
  assert.equal(sent[1].id, 2);
  assert.equal(sent[1].error.code, -32600);
  assert.equal(lc.state, "loading");
  lc.onMessage({ jsonrpc: "2.0", method: "ui/notifications/initialized" });
  assert.equal(lc.state, "initialized");
  lc.onMessage({ jsonrpc: "2.0", id: 3, method: "ui/initialize", params: {} });
  assert.equal(sent.at(-1).error.code, -32600);
  assert.equal(lc.state, "initialized");
});

test("lifecycle: cancel before any input sends cancelled only; input never follows cancelled", () => {
  const { lc, sent, init } = harness();
  lc.cancel("failed");
  lc.toolInput({ late: true });
  init();
  sent.shift();
  assert.deepEqual(sent.map((m) => m.method), ["ui/notifications/tool-cancelled"]);
  lc.toolInput({ later: true });
  assert.equal(sent.length, 1);
});

test("lifecycle: a second teardown shares the pending one", async () => {
  const { lc, sent, init, fire } = harness();
  init();
  sent.length = 0;
  const a = lc.teardown("x");
  const b = lc.teardown("y");
  assert.equal(a, b);
  assert.equal(sent.length, 1);
  fire(1000);
  await a;
  await lc.teardown("z");
  assert.equal(sent.length, 1);
});

test("acceptsOnlyOwnFrame pins the opaque origin of a sealed frame", () => {
  const w = {};
  assert.equal(A.acceptsOnlyOwnFrame({ source: w, origin: "null" }, w, "null"), true);
  assert.equal(A.acceptsOnlyOwnFrame({ source: w, origin: "https://evil" }, w, "null"), false);
  assert.equal(A.acceptsOnlyOwnFrame({ source: w, origin: undefined }, w, "null"), false);
});

test("validateMessage: error code must be an integer", () => {
  for (const code of [1.5, NaN, Infinity]) {
    assert.equal(A.validateMessage({ jsonrpc: "2.0", id: 1, error: { code, message: "m" } }).ok, false);
  }
  assert.equal(A.validateMessage({ jsonrpc: "2.0", id: 1, error: { code: -32600, message: "m" } }).ok, true);
});

// ---- Task 5: card helpers ----

test("consentKey is per session and server", () => {
  assert.equal(A.consentKey("s1", "github"), A.consentKey("s1", "github"));
  assert.notEqual(A.consentKey("s1", "github"), A.consentKey("s2", "github"));
  assert.notEqual(A.consentKey("s1", "github"), A.consentKey("s1", "gitlab"));
  // no collision through the separator
  assert.notEqual(A.consentKey("a", "b c"), A.consentKey("a b", "c"));
});

test("appMessageText prefixes and caps at 8 KiB of UTF-8", () => {
  assert.equal(A.appMessageText("srv", "tool", "  hello  "), "[App srv/tool] hello");
  assert.equal(A.appMessageText("srv", "tool", "   "), "");
  const long = A.appMessageText("srv", "tool", "é".repeat(10000));
  assert.ok(long.startsWith("[App srv/tool] "));
  assert.ok(new TextEncoder().encode(long).length <= 8192);
  assert.ok(!long.includes("�"));
});

test("messageText joins the text parts of ui/message content", () => {
  assert.equal(A.messageText({ role: "user", content: [{ type: "text", text: "a" }, { type: "image", data: "x" }, { type: "text", text: "b" }] }), "a\nb");
  assert.equal(A.messageText({ content: { type: "text", text: "solo" } }), "solo");
  assert.equal(A.messageText(null), "");
});

test("modelContextText uses text parts, else structured JSON, capped at 8 KiB", () => {
  assert.equal(A.modelContextText({ content: [{ type: "text", text: "state: 3" }] }), "state: 3");
  assert.equal(A.modelContextText({ structuredContent: { n: 3 } }), '{"n":3}');
  assert.equal(A.modelContextText({ content: [{ type: "text", text: "t" }], structuredContent: { n: 3 } }), 't\n{"n":3}');
  assert.equal(A.modelContextText({}), "");
  const big = A.modelContextText({ content: [{ type: "text", text: "x".repeat(20000) }] });
  assert.ok(new TextEncoder().encode(big).length <= 8192);
});

test("safeLink accepts only http and https", () => {
  assert.equal(A.safeLink("https://example.com/a?b=1"), "https://example.com/a?b=1");
  assert.equal(A.safeLink("http://localhost:8080/"), "http://localhost:8080/");
  assert.equal(A.safeLink("javascript:alert(1)"), "");
  assert.equal(A.safeLink("data:text/html,x"), "");
  assert.equal(A.safeLink("file:///etc/passwd"), "");
  assert.equal(A.safeLink("not a url"), "");
  assert.equal(A.safeLink(42), "");
});

test("resultText gives the text fallback of a CallToolResult", () => {
  assert.equal(A.resultText({ content: [{ type: "text", text: "one" }, { type: "image" }, { type: "text", text: "two" }] }), "one\n\ntwo");
  assert.equal(A.resultText(null), "");
});

test("proxyFrameSrc points at the proxy page with the host origin", () => {
  assert.equal(A.proxyFrameSrc("http://127.0.0.1:8091/", "http://127.0.0.1:8080"),
    "http://127.0.0.1:8091/mcp-app-proxy.html?host=http%3A%2F%2F127.0.0.1%3A8080");
});

test("frameAllow grants only clipboard-write, only when listed", () => {
  assert.equal(A.frameAllow(["clipboardWrite"]), "clipboard-write");
  assert.equal(A.frameAllow(["camera", "microphone"]), "");
  assert.equal(A.frameAllow(null), "");
});

test("allowedDisplayMode keeps the mode only when the View declared it", () => {
  assert.equal(A.allowedDisplayMode("fullscreen", ["inline", "fullscreen"]), "fullscreen");
  assert.equal(A.allowedDisplayMode("fullscreen", ["inline"]), "inline");
  assert.equal(A.allowedDisplayMode("pip", ["inline", "pip"]), "inline");
  assert.equal(A.allowedDisplayMode("inline", undefined), "inline");
});

// ---- Fix round 1 ----

test("visibleConsentText shows bidi and zero-width characters as escapes", () => {
  assert.equal(A.visibleConsentText("pay‮evil"), "pay\\u202Eevil");
  assert.equal(A.visibleConsentText("a⁦b⁩c"), "a\\u2066b\\u2069c");
  assert.equal(A.visibleConsentText("x​y﻿z‏"), "x\\u200By\\uFEFFz\\u200F");
  assert.equal(A.visibleConsentText("plain é text"), "plain é text");
  for (const c of ["‪", "‫", "‬", "‭", "⁧", "⁨", "‌", "‍", "‎"]) {
    assert.ok(!A.visibleConsentText("a" + c + "b").includes(c), c.codePointAt(0).toString(16));
  }
});

test("rpcBody serialises within 64 KiB, else null", () => {
  assert.equal(A.rpcBody({ call: "c", text: "hi" }), '{"call":"c","text":"hi"}');
  assert.equal(A.rpcBody({ call: "c", text: "x".repeat(70000) }), null);
  assert.equal(A.rpcBody({ call: "c", text: "é".repeat(40000) }), null); // 80 KB of UTF-8
  const cyc = {}; cyc.self = cyc;
  assert.equal(A.rpcBody(cyc), null);
});

test("appMessageText replaces whitespace, / and ] in the names so the prefix stays matchable", () => {
  // Mirrors agent/mcp_apps.go appTurnRE.
  const re = /^\[App [^/\]\s]+\/[^\]\s]+\] /;
  assert.equal(A.appMessageText("my srv", "a/b]c\td", "hi"), "[App my_srv/a_b_c_d] hi");
  assert.equal(A.appMessageText("s/x]", "t", "hi"), "[App s_x_/t] hi");
  for (const [s, t] of [["a b", "c"], ["a/b", "c"], ["a]", "b"], ["s", "t u"], ["s", "t]"], ["s\nn", "t"]]) {
    assert.match(A.appMessageText(s, t, "x"), re, JSON.stringify([s, t]));
  }
});

test("frameLoad: in sealed mode a second load of the same frame window is a self-navigation", () => {
  const st = {};
  const w1 = {}, w2 = {};
  assert.equal(A.frameLoad(st, w1, "sealed"), "start");
  assert.equal(A.frameLoad(st, w1, "sealed"), "navigated");
  // a re-inserted frame is a new window: a fresh View
  assert.equal(A.frameLoad(st, w2, "sealed"), "start");
  assert.equal(A.frameLoad(st, w2, "sealed"), "navigated");
  // proxy mode: the proxy page owns its document; every load starts
  const p = {};
  assert.equal(A.frameLoad(p, w1, "proxy"), "start");
  assert.equal(A.frameLoad(p, w1, "proxy"), "start");
  assert.equal(A.frameLoad({}, null, "sealed"), "start");
});

test("lifecycle close stops every post without a teardown message", () => {
  const { lc, sent, init } = harness({ initializeResult: { protocolVersion: "2026-01-26" } });
  init();
  const n = sent.length;
  lc.close();
  assert.equal(lc.state, "closed");
  lc.toolInput({ a: 1 });
  lc.toolResult({ content: [] });
  assert.equal(lc.onMessage({ jsonrpc: "2.0", id: 9, method: "ping" }), false);
  assert.equal(sent.length, n);
});
