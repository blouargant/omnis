// Session permission mode helpers (pure). Loaded before app.js (window.PermMode)
// and by the node tests (module.exports).
const MODES = ["default", "acceptEdits", "plan", "auto", "dontAsk", "bypassPermissions"];

// cycleMode is the Shift+Tab order: default → acceptEdits → plan → auto →
// (bypassPermissions when allowed) → default. dontAsk is menu-only; it and any
// unknown value fall back to default. An empty mode (follows config) is treated
// as default by the caller, who passes the effective mode.
function cycleMode(mode, bypassAllowed) {
  switch (mode) {
    case "default": return "acceptEdits";
    case "acceptEdits": return "plan";
    case "plan": return "auto";
    case "auto": return bypassAllowed ? "bypassPermissions" : "default";
    default: return "default";
  }
}

// modeLabelKey is the i18n key of a mode's one-line description (tooltip).
function modeLabelKey(mode) { return "permmode.desc." + mode; }

// modeNameKey is the i18n key of a mode's display name ("Bypass permissions").
function modeNameKey(mode) { return "permmode.name." + mode; }

// One 24×24 stroke icon per mode (trusted markup, currentColor). Unknown modes
// get the default one; "" (follow settings) gets the sliders icon.
const svg = (body) => `<svg xmlns="http://www.w3.org/2000/svg" width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${body}</svg>`;
const ICONS = {
  // shield with a question mark: ask before acting
  default: svg('<path d="M12 3l8 3v6c0 4.5-3.2 8-8 9-4.8-1-8-4.5-8-9V6z"/><path d="M10 9.5a2 2 0 1 1 2.8 1.8c-.5.3-.8.7-.8 1.2v.5"/><path d="M12 16h.01"/>'),
  // pencil: edits allowed
  acceptEdits: svg('<path d="M12 20h9"/><path d="M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4z"/>'),
  // clipboard list: plan only
  plan: svg('<rect x="8" y="2" width="8" height="4" rx="1"/><path d="M16 4h2a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2h2"/><path d="M9 12h6"/><path d="M9 16h6"/>'),
  // sparkles: a classifier decides
  auto: svg('<path d="M12 3l1.8 5.2L19 10l-5.2 1.8L12 17l-1.8-5.2L5 10l5.2-1.8z"/><path d="M19 15l.8 2.2L22 18l-2.2.8L19 21l-.8-2.2L16 18l2.2-.8z"/>'),
  // circle with a slash: anything not allowed is denied
  dontAsk: svg('<circle cx="12" cy="12" r="9"/><path d="M5.6 5.6l12.8 12.8"/>'),
  // open padlock: everything allowed
  bypassPermissions: svg('<rect x="4" y="11" width="16" height="10" rx="2"/><path d="M8 11V7a4 4 0 0 1 7.8-1.2"/>'),
  // sliders: follow settings
  "": svg('<path d="M4 6h10"/><path d="M18 6h2"/><circle cx="16" cy="6" r="2"/><path d="M4 12h4"/><path d="M12 12h8"/><circle cx="10" cy="12" r="2"/><path d="M4 18h12"/><path d="M20 18h0"/><circle cx="18" cy="18" r="2"/>'),
};
function modeIcon(mode) {
  return Object.prototype.hasOwnProperty.call(ICONS, mode) ? ICONS[mode] : ICONS.default;
}

const api = { cycleMode, modeLabelKey, modeNameKey, modeIcon, MODES };
if (typeof module !== "undefined" && module.exports) module.exports = api;
else window.PermMode = api;
