// Collection icon helpers (pure). Loaded before app.js (window.IconSearch) and
// by the node tests (module.exports). The catalogue is Lucide's tags.json
// ({name: [tags…]}), vendored under web/lucide/ by `make vendor-lucide`.
// Wrapped: classic scripts share one global scope (perm-mode.js also declares `api`).
(function () {
  // fold lowercases and drops diacritics, so "Écologie" matches "ecologie".
  function fold(s) {
    return String(s || "").normalize("NFD").replace(/\p{M}/gu, "").toLowerCase().trim();
  }

  // searchIcons ranks the catalogue against query: exact name, then name prefix,
  // then name substring, then a tag that starts with the query; ties by name.
  function searchIcons(tags, query, limit) {
    const q = fold(query);
    if (!q || !tags) return [];
    const hits = [];
    for (const name of Object.keys(tags)) {
      let tier = -1;
      if (name === q) tier = 0;
      else if (name.startsWith(q)) tier = 1;
      else if (name.includes(q)) tier = 2;
      else if ((tags[name] || []).some((t) => fold(t).startsWith(q))) tier = 3;
      if (tier >= 0) hits.push([tier, name]);
    }
    hits.sort((a, b) => a[0] - b[0] || (a[1] < b[1] ? -1 : a[1] > b[1] ? 1 : 0));
    return hits.slice(0, limit).map((h) => h[1]);
  }

  // spriteHref is the URL of one icon in the vendored sprite, under the app's
  // base path (a pathname such as "/" or "/omnis/").
  function spriteHref(base, name) {
    let b = String(base || "/");
    if (!b.endsWith("/")) b += "/";
    return `${b}assets/lucide/sprite.svg#${name}`;
  }

  function escAttr(s) {
    return String(s).replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
  }

  // iconSvg is the markup drawing one sprite icon; it inherits currentColor, so
  // the collection tint applies as for the folder glyph.
  function iconSvg(href) {
    return `<svg class="lucide-icon" width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><use href="${escAttr(href)}"/></svg>`;
  }

  const api = { searchIcons, spriteHref, iconSvg, fold };
  if (typeof module !== "undefined" && module.exports) module.exports = api;
  else window.IconSearch = api;
})();
