// MCP OAuth sign-in card helpers. Loaded before app.js (window globals) and by
// the node tests (module.exports).

// oauthLinkOk accepts only a same-origin path under the app's base path, so a
// payload can never make the UI open an arbitrary URL.
function oauthLinkOk(link, basePath) {
  if (typeof link !== "string" || !link.startsWith("/") || link.startsWith("//")) return false;
  const base = (basePath || "").replace(/\/+$/, "");
  if (base && link !== base && !link.startsWith(base + "/")) return false;
  return !/[\\\s]/.test(link);
}

// mcpAuthForSave copies a server's auth settings onto the object persisted to
// mcp_config.json: `auth` only when "oauth", and `oauth` only with non-empty
// fields (unknown keys such as client_secret are kept).
function mcpAuthForSave(s, out) {
  if (s && s.auth === "oauth") out.auth = "oauth";
  if (s && s.oauth && typeof s.oauth === "object") {
    const o = {};
    for (const [k, v] of Object.entries(s.oauth)) {
      if (Array.isArray(v) ? v.length : (v !== "" && v != null)) o[k] = v;
    }
    if (Object.keys(o).length) out.oauth = o;
  }
  return out;
}

// oauthCardModel turns an ask-user payload of kind "oauth" into what the card
// shows. href is null when the link is not under the base path.
function oauthCardModel(payload, basePath) {
  const p = payload || {};
  const item = p.item && typeof p.item === "object" ? p.item : {};
  const server = item.name || "";
  return {
    server,
    href: oauthLinkOk(p.link, basePath) ? p.link : null,
    cancel: true,
  };
}

if (typeof module !== "undefined" && module.exports) module.exports = { oauthLinkOk, oauthCardModel, mcpAuthForSave };
else { window.oauthLinkOk = oauthLinkOk; window.oauthCardModel = oauthCardModel; window.mcpAuthForSave = mcpAuthForSave; }
