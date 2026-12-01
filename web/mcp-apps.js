// MCP Apps host bridge logic (SEP-1865, spec 2026-01-26): CSP building, JSON-RPC
// message validation and the View lifecycle state machine. Pure — no DOM, no
// postMessage; the app card (Task 5) feeds it messages and supplies `send`.
// Loaded in the browser (window.MCPApps) and by the node tests (module.exports).
(function () {
  "use strict";

  var PROTOCOL_VERSION = "2026-01-26";
  var INIT_TIMEOUT_MS = 10000;
  var TEARDOWN_WAIT_MS = 1000;
  var INLINE_MAX_HEIGHT = 640;

  // The spec's CSP for a resource that declares none, verbatim.
  var DEFAULT_CSP = "default-src 'none'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; media-src 'self' data:; connect-src 'none';";
  // Appended to every policy: a View never submits a form anywhere (it would
  // navigate its frame, which no CSP of ours would then cover).
  var FORM_ACTION = "form-action 'none'";

  // Domains arrive validated by the server; re-checked here because the policy
  // goes into an attribute (and mcp-app-proxy.js drops any policy containing a
  // newline, '<' or '"').
  function domains(v) {
    return Array.isArray(v) ? v.filter(function (d) { return typeof d === "string" && /^https?:\/\/[^\s;,'"<>]+$/.test(d); }) : [];
  }

  // csp: {connect, resource, frame, base_uri} arrays or null. mode: "sealed"
  // (srcdoc, opaque origin: 'self' means nothing) or "proxy" (a real origin:
  // 'self' allowed for scripts/styles/images/media, as in the spec default).
  // Never 'self' in connect-src.
  function buildCSP(csp, mode) {
    if (!csp || typeof csp !== "object") return DEFAULT_CSP + " " + FORM_ACTION + ";";
    var self = mode === "proxy" ? "'self' " : "";
    var res = domains(csp.resource).join(" ");
    var connect = domains(csp.connect).join(" ") || "'none'";
    var frame = domains(csp.frame).join(" ") || "'none'";
    var base = domains(csp.base_uri).join(" ") || "'none'";
    function src(first) { return (first + (res ? " " + res : "")).trim(); }
    return "default-src 'none'; script-src " + src(self + "'unsafe-inline'") +
      "; style-src " + src(self + "'unsafe-inline'") +
      "; img-src " + src(self + "data:") +
      "; font-src " + (res || "'none'") +
      "; media-src " + src(self + "data:") +
      "; connect-src " + connect +
      "; frame-src " + frame +
      "; object-src 'none'; base-uri " + base + "; " + FORM_ACTION;
  }

  function escAttr(s) {
    return String(s).replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
  }

  // csp is a ready policy string, or the server's object (sealed mode) / null.
  // A string is trusted to come from buildCSP: it is only attribute-escaped here.
  // The meta goes at the very start of the document (after an optional BOM,
  // whitespace and <!doctype>), never "inside <head>": searching for <head> can
  // be fooled by a comment or script text, and any script before the meta would
  // run unconstrained. The HTML parser moves a leading <meta> into the head.
  function injectCSP(html, csp) {
    var policy = typeof csp === "string" ? csp : buildCSP(csp, "sealed");
    var meta = '<meta http-equiv="Content-Security-Policy" content="' + escAttr(policy) + '">';
    html = String(html);
    var pre = /^\uFEFF?\s*(?:<!doctype[^>]*>\s*)?/i.exec(html)[0];
    return pre + meta + html.slice(pre.length);
  }

  function isObj(v) { return v !== null && typeof v === "object" && !Array.isArray(v); }
  function validId(id) { return typeof id === "string" || (typeof id === "number" && isFinite(id)); }

  // JSON-RPC 2.0 shape check. -> {ok:true, kind} | {ok:false, error}
  function validateMessage(d) {
    function no(error) { return { ok: false, error: error }; }
    if (!isObj(d)) return no("message is not an object");
    if (d.jsonrpc !== "2.0") return no('jsonrpc must be "2.0"');
    var hasId = Object.prototype.hasOwnProperty.call(d, "id");
    if (hasId && !validId(d.id)) return no("id must be a string or a number");
    if (d.method !== undefined) {
      if (typeof d.method !== "string" || d.method === "") return no("method must be a non-empty string");
      if (d.result !== undefined || d.error !== undefined) return no("a call cannot carry result or error");
      if (d.params !== undefined && typeof d.params !== "object") return no("params must be an object or an array");
      if (d.params === null) return no("params must be an object or an array");
      return { ok: true, kind: hasId ? "request" : "notification" };
    }
    if (!hasId) return no("neither a method nor an id");
    var hasResult = d.result !== undefined, hasError = d.error !== undefined;
    if (hasResult === hasError) return no("a response carries exactly one of result and error");
    if (hasError && !(isObj(d.error) && Number.isInteger(d.error.code) && typeof d.error.message === "string")) {
      return no("malformed error object");
    }
    return { ok: true, kind: "response" };
  }

  // Only the card's own frame may talk to the host; expectedOrigin (proxy mode)
  // additionally pins the sender's origin.
  function acceptsOnlyOwnFrame(event, frameWindow, expectedOrigin) {
    if (!event || !frameWindow || event.source !== frameWindow) return false;
    if (expectedOrigin !== undefined && event.origin !== expectedOrigin) return false;
    return true;
  }

  // opts: {theme, locale, timeZone, displayMode, tool, variables}
  function hostContext(opts) {
    opts = opts || {};
    var c = {
      theme: opts.theme,
      styles: { variables: opts.variables || {} },
      displayMode: opts.displayMode,
      availableDisplayModes: ["inline", "fullscreen"],
      locale: opts.locale,
      timeZone: opts.timeZone,
      platform: "web",
    };
    if (opts.displayMode === "inline") c.containerDimensions = { maxHeight: INLINE_MAX_HEIGHT };
    if (opts.tool) c.toolInfo = { tool: opts.tool };
    return c;
  }

  // The View lifecycle: loading -> initialized -> closed. The host sends nothing
  // to the View before `ui/notifications/initialized` (the initialize response
  // aside); tool-input/-result/-cancelled queue until then, input always first.
  //   send(msg): delivers a JSON-RPC object to the View.
  //   opts: initializeResult (object or () => object, the ui/initialize result),
  //         onInitTimeout (called once if not initialized after 10 s),
  //         setTimeout/clearTimeout (injectable clock), initTimeoutMs, teardownMs.
  function createLifecycle(send, opts) {
    opts = opts || {};
    var setT = opts.setTimeout || function (fn, ms) { return setTimeout(fn, ms); };
    var clearT = opts.clearTimeout || function (t) { clearTimeout(t); };
    var lc = { state: "loading", timedOut: false };
    var input, hasInput = false, inputSent = false;
    var result, hasResult = false, resultSent = false;
    var cancelReason, cancelled = false, cancelSent = false;
    var nextId = 1, pendingTeardown = null, initAnswered = false, teardownPromise = null;

    var initTimer = setT(function () {
      initTimer = null;
      if (lc.state !== "loading") return;
      lc.timedOut = true;
      if (typeof opts.onInitTimeout === "function") opts.onInitTimeout();
    }, opts.initTimeoutMs || INIT_TIMEOUT_MS);

    function emit(msg) { if (lc.state !== "closed") send(msg); }

    function flush() {
      if (lc.state !== "initialized") return;
      if (hasInput && !inputSent) {
        inputSent = true;
        emit({ jsonrpc: "2.0", method: "ui/notifications/tool-input", params: { arguments: input } });
      }
      if (cancelled && !cancelSent && !resultSent) {
        cancelSent = true;
        emit({ jsonrpc: "2.0", method: "ui/notifications/tool-cancelled", params: { reason: cancelReason } });
      } else if (hasResult && inputSent && !resultSent && !cancelSent) {
        resultSent = true;
        emit({ jsonrpc: "2.0", method: "ui/notifications/tool-result", params: result });
      }
    }

    // Returns true when the message was part of the lifecycle and consumed here.
    lc.onMessage = function (msg) {
      if (lc.state === "closed" && !pendingTeardown) return false;
      var v = validateMessage(msg);
      if (!v.ok) return false;
      if (v.kind === "response") {
        if (pendingTeardown && msg.id === pendingTeardown.id) { pendingTeardown.done(); return true; }
        return false;
      }
      if (lc.state === "closed") return false;
      if (v.kind === "request") {
        if (msg.method === "ping") { emit({ jsonrpc: "2.0", id: msg.id, result: {} }); return true; }
        if (msg.method === "ui/initialize") {
          if (initAnswered) {
            emit({ jsonrpc: "2.0", id: msg.id, error: { code: -32600, message: "already initialized" } });
            return true;
          }
          initAnswered = true;
          var r = typeof opts.initializeResult === "function" ? opts.initializeResult(msg.params) : opts.initializeResult;
          emit({ jsonrpc: "2.0", id: msg.id, result: r || { protocolVersion: PROTOCOL_VERSION } });
          return true;
        }
        return false;
      }
      if (msg.method === "ui/notifications/initialized") {
        if (lc.state === "loading" && initAnswered) {
          lc.state = "initialized";
          if (initTimer) { clearT(initTimer); initTimer = null; }
          flush();
        }
        return true;
      }
      return false;
    };

    lc.toolInput = function (args) {
      if (hasInput || cancelled || lc.state === "closed") return;
      hasInput = true; input = args === undefined ? {} : args;
      flush();
    };
    lc.toolResult = function (res) {
      if (hasResult || lc.state === "closed") return;
      hasResult = true; result = res;
      flush();
    };
    // A cancel is queued like the rest. With an input already known the View gets
    // tool-input then tool-cancelled; with none yet it gets tool-cancelled only,
    // and a later toolInput is ignored (input never follows cancelled).
    lc.cancel = function (reason) {
      if (cancelled || resultSent || lc.state === "closed") return;
      cancelled = true; cancelReason = reason;
      flush();
    };

    // Asks the View to tear down and waits for its answer, at most 1 s. Always
    // resolves; the lifecycle is closed afterwards.
    lc.teardown = function (reason) {
      if (teardownPromise) return teardownPromise;
      if (lc.state === "closed") return Promise.resolve();
      if (initTimer) { clearT(initTimer); initTimer = null; }
      if (lc.state === "loading") { lc.state = "closed"; return Promise.resolve(); }
      teardownPromise = new Promise(function (resolve) {
        var timer = null, finished = false;
        function done() {
          if (finished) return;
          finished = true;
          if (timer) clearT(timer);
          pendingTeardown = null;
          lc.state = "closed";
          resolve();
        }
        pendingTeardown = { id: "teardown-" + nextId++, done: done };
        emit({ jsonrpc: "2.0", id: pendingTeardown.id, method: "ui/resource-teardown", params: { reason: reason } });
        timer = setT(done, opts.teardownMs || TEARDOWN_WAIT_MS);
      });
      return teardownPromise;
    };

    // Closes the lifecycle at once: nothing more is posted, no teardown asked
    // (the View it was bound to is gone, e.g. it navigated its frame away).
    lc.close = function () {
      if (initTimer) { clearT(initTimer); initTimer = null; }
      pendingTeardown = null;
      lc.state = "closed";
    };

    return lc;
  }

  // frameLoad classifies a frame's load event. A frame's window object stays
  // the same across navigations and is new when the frame is re-inserted, so
  // in sealed mode a second load of the same window means the View navigated
  // its own frame — the new document runs without our injected CSP. In proxy
  // mode the proxy page owns that frame and every load is a fresh start.
  function frameLoad(state, win, mode) {
    if (mode === "sealed" && win && state.loadedWindow === win) return "navigated";
    state.loadedWindow = win || null;
    return "start";
  }

  // ---- card helpers (app.js) ----

  var MESSAGE_MAX_BYTES = 8192;

  // capBytes cuts s to at most max bytes of UTF-8, never inside a character.
  function capBytes(s, max) {
    s = String(s);
    if (typeof TextEncoder === "undefined") return s.length > max / 4 ? s.slice(0, Math.floor(max / 4)) : s;
    var enc = new TextEncoder();
    if (enc.encode(s).length <= max) return s;
    var lo = 0, hi = s.length;
    while (lo < hi) {
      var mid = (lo + hi + 1) >> 1;
      if (enc.encode(s.slice(0, mid)).length <= max) lo = mid; else hi = mid - 1;
    }
    var out = s.slice(0, lo);
    // drop a lone high surrogate left at the cut
    if (/[\uD800-\uDBFF]$/.test(out)) out = out.slice(0, -1);
    return out;
  }

  // consentKey names an "Allow for this app" grant: this server in this session.
  function consentKey(session, server) {
    return JSON.stringify([String(session), String(server)]);
  }

  // appMessageText is the turn text an allowed ui/message sends: the app prefix
  // then the message, ≤ 8 KiB in all. "" when the message is empty.
  // Whitespace, "/" and "]" in a name become "_": the server matches the
  // prefix as "[App <server>/<tool>] " (agent appTurnRE).
  function appMessageText(server, tool, text) {
    var body = String(text == null ? "" : text).trim();
    if (!body) return "";
    function name(v) { return String(v).replace(/[\s\/\]]/g, "_"); }
    return capBytes("[App " + name(server) + "/" + name(tool) + "] " + body, MESSAGE_MAX_BYTES);
  }

  function textParts(content) {
    if (isObj(content)) content = [content];
    if (!Array.isArray(content)) return [];
    return content.filter(function (c) { return isObj(c) && c.type === "text" && typeof c.text === "string"; })
      .map(function (c) { return c.text; });
  }

  // messageText is the text of a ui/message request (its text content parts).
  function messageText(params) {
    return isObj(params) ? textParts(params.content).join("\n") : "";
  }

  // modelContextText is the text a ui/update-model-context stores: its text
  // parts, then the JSON of structuredContent, ≤ 8 KiB.
  function modelContextText(params) {
    if (!isObj(params)) return "";
    var parts = textParts(params.content);
    if (params.structuredContent !== undefined && params.structuredContent !== null) {
      try { parts.push(JSON.stringify(params.structuredContent)); } catch (e) { /* unserialisable */ }
    }
    return capBytes(parts.join("\n"), MESSAGE_MAX_BYTES);
  }

  // safeLink returns the URL when it is http(s), else "".
  function safeLink(u) {
    if (typeof u !== "string") return "";
    try {
      var url = new URL(u);
      return url.protocol === "http:" || url.protocol === "https:" ? url.href : "";
    } catch (e) { return ""; }
  }

  // resultText is the text fallback of a CallToolResult.
  function resultText(res) {
    return isObj(res) ? textParts(res.content).join("\n\n") : "";
  }

  function proxyFrameSrc(appsOrigin, hostOrigin) {
    return String(appsOrigin).replace(/\/+$/, "") + "/mcp-app-proxy.html?host=" + encodeURIComponent(hostOrigin);
  }

  // frameAllow is the iframe allow attribute: clipboard-write only, and only
  // when the resource asked for clipboardWrite.
  function frameAllow(perms) {
    return Array.isArray(perms) && perms.indexOf("clipboardWrite") !== -1 ? "clipboard-write" : "";
  }

  // allowedDisplayMode answers ui/request-display-mode: the mode when omnis
  // offers it and the View declared it, else inline.
  function allowedDisplayMode(mode, declared) {
    if ((mode === "inline" || mode === "fullscreen") && Array.isArray(declared) && declared.indexOf(mode) !== -1) return mode;
    return "inline";
  }

  // visibleConsentText shows bidi controls and zero-width characters as
  // \uXXXX escapes, so a consent prompt cannot hide or reorder text.
  function visibleConsentText(s) {
    return String(s).replace(/[\u200B-\u200F\u202A-\u202E\u2066-\u2069\uFEFF]/g, function (c) {
      return "\\u" + c.charCodeAt(0).toString(16).toUpperCase();
    });
  }

  var RPC_MAX_BYTES = 65536;

  // rpcBody is the JSON body of a View request to the server, or null when it
  // cannot be serialised or exceeds the server's 64 KiB cap.
  function rpcBody(obj) {
    var s;
    try { s = JSON.stringify(obj); } catch (e) { return null; }
    if (typeof s !== "string") return null;
    var n = typeof TextEncoder !== "undefined" ? new TextEncoder().encode(s).length : s.length * 3;
    return n > RPC_MAX_BYTES ? null : s;
  }

  var api = {
    PROTOCOL_VERSION: PROTOCOL_VERSION,
    visibleConsentText: visibleConsentText, rpcBody: rpcBody,
    consentKey: consentKey, appMessageText: appMessageText, messageText: messageText,
    modelContextText: modelContextText, safeLink: safeLink, resultText: resultText,
    proxyFrameSrc: proxyFrameSrc, frameAllow: frameAllow, allowedDisplayMode: allowedDisplayMode,
    INLINE_MAX_HEIGHT: INLINE_MAX_HEIGHT,
    buildCSP: buildCSP, injectCSP: injectCSP, validateMessage: validateMessage,
    createLifecycle: createLifecycle, frameLoad: frameLoad, acceptsOnlyOwnFrame: acceptsOnlyOwnFrame, hostContext: hostContext,
  };
  if (typeof module !== "undefined" && module.exports) module.exports = api;
  if (typeof window !== "undefined") window.MCPApps = api;
})();
