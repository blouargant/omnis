// MCP Apps sandbox proxy (SEP-1865). Served on the apps origin, framed by
// omnis. It tells omnis it is ready, builds the View's iframe from the
// resource omnis sends (HTML with its CSP <meta> first in <head>), then
// forwards every other message both ways. Parent messages are accepted only
// from omnis's origin: the ?host= parameter, which must match the origin of
// document.referrer (the page that framed this one).
//
// The pure helpers are also exported for the node tests (module.exports); the
// browser part runs only where there is a window.
(function () {
  "use strict";

  var SPEC_DEFAULT = "default-src 'none'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; media-src 'self' data:; connect-src 'none';";
  var FORM_ACTION = "form-action 'none'";

  // CSP for the View: the spec's default when the resource declares none,
  // else built from its declared domains. Never 'self' in connect-src.
  function buildCSP(csp) {
    // A ready-made policy is taken only when it cannot break out of the
    // <meta> attribute; anything else falls back to the spec default.
    if (typeof csp === "string") {
      return csp && !/[\r\n<"]/.test(csp) ? csp : buildCSP(null);
    }
    if (!csp || typeof csp !== "object") {
      return SPEC_DEFAULT + " " + FORM_ACTION + ";";
    }
    function list(v) { return Array.isArray(v) ? v.filter(function (d) { return typeof d === "string" && /^https?:\/\/[^\s;,'"]+$/.test(d); }) : []; }
    var res = list(csp.resource).join(" ");
    var connect = list(csp.connect).join(" ") || "'none'";
    var frame = list(csp.frame).join(" ") || "'none'";
    var base = list(csp.base_uri).join(" ") || "'none'";
    function src(extra) { return (extra + (res ? " " + res : "")).trim(); }
    return "default-src 'none'; script-src " + src("'unsafe-inline'") +
      "; style-src " + src("'unsafe-inline'") +
      "; img-src " + src("data:") +
      "; font-src " + (res || "'none'") +
      "; media-src " + src("data:") +
      "; connect-src " + connect +
      "; frame-src " + frame +
      "; object-src 'none'; base-uri " + base + "; " + FORM_ACTION;
  }

  function escAttr(s) {
    return String(s).replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
  }

  // The meta goes at the very start (after an optional BOM, whitespace and
  // <!doctype>), never "inside <head>": a <head> inside a comment or script text
  // would otherwise let script run before the policy applies.
  function withCSP(html, csp) {
    var meta = '<meta http-equiv="Content-Security-Policy" content="' + escAttr(buildCSP(csp)) + '">';
    var pre = /^﻿?\s*(?:<!doctype[^>]*>\s*)?/i.exec(html)[0];
    return pre + meta + html.slice(pre.length);
  }

  // bindProxyRealm puts the View's policy on this proxy document itself. The
  // inner frame is same-origin with the proxy (allow-same-origin), so a View
  // could otherwise call parent.fetch() and run under the proxy's policy,
  // which has no connect-src. A CSP <meta> added later still applies to the
  // document from then on, and the srcdoc child inherits it as well.
  function bindProxyRealm(doc, csp) {
    var meta = doc.createElement("meta");
    meta.setAttribute("http-equiv", "Content-Security-Policy");
    meta.setAttribute("content", buildCSP(csp));
    doc.head.appendChild(meta);
  }

  var api = { buildCSP: buildCSP, withCSP: withCSP, bindProxyRealm: bindProxyRealm };
  if (typeof module !== "undefined" && module.exports) module.exports = api;
  if (typeof window === "undefined" || typeof document === "undefined") return;

  function originOf(u) {
    try { return new URL(u).origin; } catch (e) { return ""; }
  }

  var host = originOf(new URLSearchParams(location.search).get("host") || "");
  var referrer = originOf(document.referrer);
  if (!host || host === "null" || host !== referrer) {
    console.error("mcp-app-proxy: refusing to run: host origin does not match the framing page");
    return;
  }

  var inner = null;

  // Only clipboard writes may ever be granted to a View.
  var permissionPolicy = { clipboardWrite: "clipboard-write" };

  function build(params) {
    if (inner || !params || typeof params.html !== "string") return;
    // Bind this realm first: from here on the proxy page itself is under
    // the View's policy (it needs none of what it forbids).
    bindProxyRealm(document, params.csp);
    inner = document.createElement("iframe");
    inner.setAttribute("sandbox", "allow-scripts allow-same-origin allow-forms");
    var allow = [];
    (Array.isArray(params.permissions) ? params.permissions : []).forEach(function (p) {
      if (permissionPolicy[p]) allow.push(permissionPolicy[p]);
    });
    if (allow.length) inner.setAttribute("allow", allow.join("; "));
    inner.srcdoc = withCSP(params.html, params.csp);
    document.body.appendChild(inner);
  }

  window.addEventListener("message", function (ev) {
    if (ev.source === window.parent) {
      if (ev.origin !== host) return;
      var msg = ev.data;
      if (msg && msg.method === "ui/notifications/sandbox-resource-ready") {
        build(msg.params);
        return;
      }
      // The inner frame is same-origin with this page (allow-same-origin).
      if (inner && inner.contentWindow) inner.contentWindow.postMessage(msg, location.origin);
      return;
    }
    if (inner && ev.source === inner.contentWindow) {
      window.parent.postMessage(ev.data, host);
    }
  });

  window.parent.postMessage({ jsonrpc: "2.0", method: "ui/notifications/sandbox-proxy-ready", params: {} }, host);
})();
