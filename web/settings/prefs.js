// The preference core of the web UI: the theme catalogue, applying a theme,
// and the server-backed preferences (theme, locale, desktop notifications,
// prompt suggestions). localStorage holds a synchronous cache of each; the
// durable copy is the server's preferences.json (GET/PUT /api/preferences, the
// PUT merges, so each save sends only its own key).
// The catalogue and normalizeThemeId are exported for the node tests
// (module.exports). Loaded before settings/shell.js (window.Settings.prefsReady
// comes from here).
(function () {
  "use strict";

  // Default skin when the user has never picked a theme (no localStorage entry
  // and no server-side preference) or has an empty "" value. Keep in step with
  // the inline theme bootstrap in web/index.html.
  const DEFAULT_THEME = "terracotta";
  // Theme ids renamed after release keep an alias so a choice already persisted
  // still resolves — an unknown id would paint the base dark palette. Keep in
  // step with web/index.html.
  const LEGACY_THEME_ALIASES = { "claude-light": "ivory" };

  // Theme catalogue — each id must match a [data-theme] selector in
  // css/themes/<id>.css. `tier` splits Principal (curated) from Secondary
  // (well-known community themes); `tone` groups Dark/Light in the picker.
  const THEMES = [
    // Principal
    { id: "vscode-dark",     label: "VS Code Dark",    tier: "principal", tone: "Dark",  swatch: ["#1e1e1e", "#252526", "#0e639c", "#cccccc"] },
    { id: "github-dark",     label: "GitHub Dark",     tier: "principal", tone: "Dark",  swatch: ["#0d1117", "#161b22", "#388bfd", "#e6edf3"] },
    { id: "one-dark",        label: "One Dark",        tier: "principal", tone: "Dark",  swatch: ["#282c34", "#21252b", "#61afef", "#abb2bf"] },
    { id: "vscode-light",    label: "VS Code Light",   tier: "principal", tone: "Light", swatch: ["#ffffff", "#f3f3f3", "#0e639c", "#1e1e1e"] },
    { id: "github-light",    label: "GitHub Light",    tier: "principal", tone: "Light", swatch: ["#ffffff", "#f6f8fa", "#0969da", "#24292f"] },
    { id: "ivory",           label: "Ivory",           tier: "principal", tone: "Light", swatch: ["#ffffff", "#f5f4ee", "#c15f3c", "#2b2a25"] },
    { id: "terracotta",      label: "Terracotta",      tier: "principal", tone: "Light", swatch: ["#fffefd", "#fcfbf8", "#d97757", "#3d3d3a"] },
    { id: "terracotta-dark", label: "Terracotta Dark", tier: "principal", tone: "Dark",  swatch: ["#262624", "#1f1e1d", "#d97757", "#e5e3dc"] },
    // Secondary
    { id: "dracula",         label: "Dracula",         tier: "secondary", tone: "Dark",  swatch: ["#282a36", "#21222c", "#bd93f9", "#f8f8f2"] },
    { id: "nord",            label: "Nord",            tier: "secondary", tone: "Dark",  swatch: ["#2e3440", "#3b4252", "#5e81ac", "#d8dee9"] },
    { id: "tokyo-night",     label: "Tokyo Night",     tier: "secondary", tone: "Dark",  swatch: ["#1a1b26", "#1f2335", "#7aa2f7", "#c0caf5"] },
    { id: "solarized-dark",  label: "Solarized Dark",  tier: "secondary", tone: "Dark",  swatch: ["#002b36", "#073642", "#268bd2", "#93a1a1"] },
    { id: "monokai",         label: "Monokai",         tier: "secondary", tone: "Dark",  swatch: ["#272822", "#1e1f1c", "#66d9ef", "#f8f8f2"] },
    { id: "gruvbox-dark",    label: "Gruvbox Dark",    tier: "secondary", tone: "Dark",  swatch: ["#282828", "#1d2021", "#fe8019", "#ebdbb2"] },
    { id: "solarized-light", label: "Solarized Light", tier: "secondary", tone: "Light", swatch: ["#fdf6e3", "#eee8d5", "#268bd2", "#586e75"] },
    { id: "subtle-grey",     label: "subtle Grey",     tier: "secondary", tone: "Light", swatch: ["#f8f9fa", "#ffffff", "#4a5d5e", "#212529"] },
  ];
  const TIERS = [
    { id: "principal", label: "Principal themes" },
    { id: "secondary", label: "Secondary themes" },
  ];

  // normalizeThemeId maps a legacy id to its current one and an empty/absent
  // value to the default skin.
  function normalizeThemeId(id) { return LEGACY_THEME_ALIASES[id] || id || DEFAULT_THEME; }

  const catalogue = { THEMES, TIERS, DEFAULT_THEME, LEGACY_THEME_ALIASES, normalizeThemeId };
  if (typeof module !== "undefined" && module.exports) {
    module.exports = catalogue;
    return;
  }

  const THEME_STORAGE_KEY = "agent_toolkit_theme";
  // Cache of the unified desktop-notification choice, read by app.js's
  // synchronous fire path.
  const NOTIFY_STORAGE_KEY = "agent_toolkit_os_notify";
  const SUGGEST_STORAGE_KEY = "agent_toolkit_prompt_suggestions"; // shared with app.js

  const apiURL = (path) => (window.BASE_PATH || "") + path;
  const headers = (extra) => (typeof authHeaders === "function" ? authHeaders(extra) : (extra || {}));

  function putPreference(body) {
    return fetch(apiURL("/api/preferences"), {
      method: "PUT",
      headers: headers({ "Content-Type": "application/json" }),
      body: JSON.stringify(body),
    }).catch(() => { /* offline / unauthenticated — the local cache wins */ });
  }

  // getActiveTheme: null (never chosen) or "" (legacy empty value) → the default.
  function getActiveTheme() {
    let v = null;
    try { v = localStorage.getItem(THEME_STORAGE_KEY); } catch (_) { /* ignore */ }
    return normalizeThemeId(v);
  }

  // applyTheme paints a theme at once, caches the concrete id (self-healing a
  // stale persisted one) and saves it on the server unless opts.persist is
  // false (a value that just came from the server).
  // edits counts the user's own changes (theme, suggestions, notifications), so
  // a server sync that started before one never overwrites it.
  let edits = 0;
  const editCount = () => edits;

  function applyTheme(id, opts) {
    const eff = normalizeThemeId(id);
    if (!opts || opts.persist !== false) edits++;
    document.documentElement.setAttribute("data-theme", eff);
    try { localStorage.setItem(THEME_STORAGE_KEY, eff); } catch (_) { /* ignore */ }
    if (!opts || opts.persist !== false) putPreference({ theme: eff });
  }

  function notificationsEnabled() {
    try { return localStorage.getItem(NOTIFY_STORAGE_KEY) === "1"; } catch (_) { return false; }
  }
  function promptSuggestionsEnabled() {
    try { return localStorage.getItem(SUGGEST_STORAGE_KEY) !== "0"; } catch (_) { return true; }
  }

  // saveNotifications records the desktop-notification choice: the cache the
  // fire path reads plus the server file. Returns the PUT promise.
  function saveNotifications(enabled) {
    edits++;
    try { localStorage.setItem(NOTIFY_STORAGE_KEY, enabled ? "1" : "0"); } catch (_) { /* ignore */ }
    return putPreference({ notifications: !!enabled });
  }

  // savePromptSuggestions records the composer-suggestion choice (the server
  // value also stops the server from generating) and applies it to open panes.
  function savePromptSuggestions(enabled) {
    edits++;
    try { localStorage.setItem(SUGGEST_STORAGE_KEY, enabled ? "1" : "0"); } catch (_) { /* ignore */ }
    if (typeof window.setPromptSuggestionsEnabled === "function") window.setPromptSuggestionsEnabled(!!enabled);
    return putPreference({ prompt_suggestions: !!enabled });
  }

  // prefsReady resolves once the boot sync has loaded the server preferences
  // (or to null on failure, so awaiters never hang). app.js's first-run
  // notification and locale prompts await it.
  let resolvePrefs;
  const prefsReady = new Promise((resolve) => { resolvePrefs = resolve; });

  // syncThemeFromServer pulls the server preferences and reconciles the local
  // caches; it resolves to the preferences (null on failure). Called at boot
  // and whenever the Preferences page opens, so a change made in another
  // browser shows up. A local change made while the request was in flight wins:
  // the reconcile is skipped (that change's own PUT updates the server).
  async function syncThemeFromServer() {
    let prefs = null;
    const editsBefore = edits;
    try {
      const r = await fetch(apiURL("/api/preferences"), { headers: headers() });
      if (r.ok) prefs = await r.json();
      if (prefs && edits === editsBefore) {
        // An explicit server theme wins; "" means "no real choice" (the
        // default skin). Absent (first run) keeps what index.html applied.
        if (prefs && typeof prefs.theme === "string" && normalizeThemeId(prefs.theme) !== getActiveTheme()) {
          applyTheme(prefs.theme, { persist: false });
        }
        // Absent notification choice (first run) stays absent so the opt-in fires.
        if (prefs && typeof prefs.notifications === "boolean") {
          try { localStorage.setItem(NOTIFY_STORAGE_KEY, prefs.notifications ? "1" : "0"); } catch (_) { /* ignore */ }
        }
        if (prefs && typeof prefs.prompt_suggestions === "boolean") {
          try { localStorage.setItem(SUGGEST_STORAGE_KEY, prefs.prompt_suggestions ? "1" : "0"); } catch (_) { /* ignore */ }
        }
        // A different server locale is adopted with one guarded reload, so a
        // second browser converges to the saved language.
        if (prefs && typeof prefs.locale === "string" && window.I18N) {
          window.I18N.reconcileServerLocale(prefs.locale);
        }
      }
    } catch (_) { /* ignore */ }
    resolvePrefs(prefs);
    return prefs;
  }

  document.addEventListener("DOMContentLoaded", () => { syncThemeFromServer(); });

  const OS = (window.OmnisSettings = window.OmnisSettings || {});
  OS.prefs = Object.assign({}, catalogue, {
    getActiveTheme, applyTheme, saveNotifications, savePromptSuggestions, editCount,
    notificationsEnabled, promptSuggestionsEnabled, syncThemeFromServer, prefsReady,
  });
})();
