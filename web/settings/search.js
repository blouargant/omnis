// Settings search: ranks search entries against a query. An entry is
// {label, path?: string[], route: {section, item?, anchor?}, keywords?: string[]}.
// Pure; loaded before shell.js (window.OmnisSettings.search) and by the node tests.
(function () {
  "use strict";

  const fold = (s) => String(s == null ? "" : s).normalize("NFD").replace(/[̀-ͯ]/g, "").toLowerCase();

  // An accent typed in the query is meaningful ("thè" means the accented word),
  // so such a query is matched accent-sensitively; a plain one ignores accents.
  const lower = (s) => String(s == null ? "" : s).normalize("NFC").toLowerCase();

  // 0 label prefix, 1 label word start, 2 label substring, 3 keyword/path
  // substring, -1 no match.
  function rank(entry, q, f) {
    const label = f(entry.label);
    if (label.startsWith(q)) return 0;
    if (label.split(/[\s\-_/.,:()]+/).some((w) => w.startsWith(q))) return 1;
    if (label.includes(q)) return 2;
    const rest = (entry.keywords || []).concat(entry.path || []);
    if (rest.some((k) => f(k).includes(q))) return 3;
    return -1;
  }

  function searchEntries(entries, query, limit) {
    const raw = lower(query).trim();
    if (!raw) return [];
    const f = fold(raw) === raw ? fold : lower;
    const q = f(raw);
    const hits = [];
    (entries || []).forEach((e, i) => {
      const r = rank(e, q, f);
      if (r >= 0) hits.push({ e, r, i });
    });
    hits.sort((a, b) => a.r - b.r || a.i - b.i);
    return hits.slice(0, limit == null ? 20 : limit).map((h) => h.e);
  }

  if (typeof module !== "undefined" && module.exports) {
    module.exports = { searchEntries };
    return;
  }
  const OS = (window.OmnisSettings = window.OmnisSettings || {});
  OS.search = { searchEntries };
})();
