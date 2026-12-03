// Skills over MCP helpers (Settings → MCP → a server's Skills block). Loaded
// before the settings modules (window globals) and by the node tests (module.exports).

// English fallbacks for the i18n keys, used when no translator is given.
const MCP_SKILLS_EN = {
  "set.mcp.skillsCount.one": "{n} skill",
  "set.mcp.skillsCount.other": "{n} skills",
  "set.mcp.skillsSynced": "synced {when}",
  "set.mcp.skillsNever": "never synced",
  "set.mcp.skillsUnsupported": "not supported",
  "set.mcp.skillsError": "error: {msg}",
  "set.mcp.skillsJustNow": "just now",
  "set.mcp.skillsMinAgo": "{n} min ago",
  "set.mcp.skillsHoursAgo": "{n} h ago",
  "set.mcp.skillsDaysAgo": "{n} d ago",
};

function mcpSkillsEn(key, vars) {
  let s = MCP_SKILLS_EN[key] || key;
  for (const [k, v] of Object.entries(vars || {})) s = s.split("{" + k + "}").join(String(v));
  return s;
}

// skillsSyncTime is the sync time in ms, or 0 when never synced (absent, or
// Go's zero time "0001-01-01T00:00:00Z").
function skillsSyncTime(lastSync) {
  const t = Date.parse(lastSync || "");
  if (!Number.isFinite(t) || new Date(t).getUTCFullYear() < 2) return 0;
  return t;
}

// skillsRelativeTime: "just now", "5 min ago", "3 h ago", "2 d ago".
function skillsRelativeTime(lastSync, opts = {}) {
  const t = opts.tr || mcpSkillsEn;
  const now = opts.now == null ? Date.now() : opts.now;
  const secs = Math.max(0, Math.floor((now - skillsSyncTime(lastSync)) / 1000));
  if (secs < 60) return t("set.mcp.skillsJustNow");
  const mins = Math.floor(secs / 60);
  if (mins < 60) return t("set.mcp.skillsMinAgo", { n: mins });
  const hours = Math.floor(mins / 60);
  if (hours < 24) return t("set.mcp.skillsHoursAgo", { n: hours });
  return t("set.mcp.skillsDaysAgo", { n: Math.floor(hours / 24) });
}

// skillsStatusLine summarises one server's status from GET /api/mcp/skills in
// one line: "not supported", "error: <msg>", or "<n> skills · synced <when>".
function skillsStatusLine(status, opts = {}) {
  const st = status || {};
  const t = opts.tr || mcpSkillsEn;
  if (st.unsupported) return t("set.mcp.skillsUnsupported");
  if (st.last_error) return t("set.mcp.skillsError", { msg: st.last_error });
  const n = Array.isArray(st.skills) ? st.skills.length : 0;
  let cat = "other";
  try { cat = new Intl.PluralRules(opts.locale || "en").select(n) === "one" ? "one" : "other"; } catch (_) { cat = n === 1 ? "one" : "other"; }
  const count = t("set.mcp.skillsCount." + cat, { n });
  const when = skillsSyncTime(st.last_sync)
    ? t("set.mcp.skillsSynced", { when: skillsRelativeTime(st.last_sync, opts) })
    : t("set.mcp.skillsNever");
  return count + " · " + when;
}

if (typeof module !== "undefined" && module.exports) {
  module.exports = { skillsStatusLine, skillsRelativeTime, skillsSyncTime };
}
if (typeof window !== "undefined") {
  window.skillsStatusLine = skillsStatusLine; window.skillsRelativeTime = skillsRelativeTime;
  window.skillsSyncTime = skillsSyncTime;
}
