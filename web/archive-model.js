// Archive dialog helpers (pure). Loaded before app.js (window.ArchiveModel)
// and by the node tests (module.exports).
(function () {
  // defaultRestoreCount is how many archived chats the Restore prompt offers to
  // bring back with their collection: up to ten, the most recent first.
  function defaultRestoreCount(restorable) {
    const n = Math.floor(Number(restorable));
    if (!Number.isFinite(n) || n <= 0) return 0;
    return Math.min(10, n);
  }

  // clampRestore turns a typed count into an integer in [0, restorable].
  function clampRestore(n, restorable) {
    const max = Math.floor(Number(restorable));
    if (!Number.isFinite(max) || max <= 0) return 0;
    const v = Math.floor(Number(n));
    if (!Number.isFinite(v) || v <= 0) return 0;
    return Math.min(v, max);
  }

  const STATUS_ORDER = { general: 0, active: 1, archived: 2, deleted: 3 };

  // filterOptions builds the archived-conversations collection filter from
  // GET /api/archive/session-collections: All first, then General, then the
  // active, archived and deleted collections, each group by name.
  function filterOptions(rows, t) {
    const list = (Array.isArray(rows) ? rows : []).filter((r) => r && r.name);
    const rank = (r) => (r.status in STATUS_ORDER ? STATUS_ORDER[r.status] : 4);
    list.sort((a, b) => rank(a) - rank(b) ||
      a.name.localeCompare(b.name, undefined, { sensitivity: "base" }));
    const out = [{ value: "", label: t("archive.filter.all"), status: "" }];
    for (const r of list) {
      const name = r.status === "general" ? t("collections.general") : r.name;
      const label = Number.isFinite(r.count) ? `${name} (${r.count})` : name;
      out.push({ value: r.name, label, status: r.status || "" });
    }
    return out;
  }

  // statusBadgeKey names the badge shown on an archived conversation whose
  // collection is no longer active (null for General and active collections).
  function statusBadgeKey(status) {
    if (status === "archived") return "archive.status.archived";
    if (status === "deleted") return "archive.status.deleted";
    return null;
  }

  const api = { defaultRestoreCount, clampRestore, filterOptions, statusBadgeKey };
  if (typeof module !== "undefined" && module.exports) module.exports = api;
  else window.ArchiveModel = api;
})();
