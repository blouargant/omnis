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

// oauthCardModel turns an ask-user payload of kind "oauth" into what the card
// shows. href is null when the link is not under the base path.
function oauthCardModel(payload, basePath) {
  const p = payload || {};
  const item = p.item && typeof p.item === "object" ? p.item : {};
  const server = item.name || "";
  return {
    server,
    title: server ? "Connect to " + server : (p.prompt || ""),
    href: oauthLinkOk(p.link, basePath) ? p.link : null,
    cancel: true,
  };
}

if (typeof module !== "undefined" && module.exports) module.exports = { oauthLinkOk, oauthCardModel };
else { window.oauthLinkOk = oauthLinkOk; window.oauthCardModel = oauthCardModel; }
