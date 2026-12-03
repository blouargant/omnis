// The "restart required" banner, the restart overlay and the draining-generation
// pill of the Settings shell. A change to the embedder (built once on
// Infrastructure, it survives hot-reload) is applied only by a server restart:
// the shell arms a sticky flag, this module shows the banner (above the chat,
// or at the top of the dialog while it is open) until a restart or a dismissal.
// Pure parts (bannerState, requireRestart, dismiss, cleanupLegacy) are
// exported for the node tests (module.exports); the rest runs in the browser.
// Loaded before settings/shell.js.
(function () {
  "use strict";

  const RESTART_REQUIRED_FLAG = "agent_toolkit_restart_required";
  const DISMISS_FLAG = "agent_toolkit_restart_dismissed";
  // Flag of the removed "reload" mode: never read, removed at boot.
  const LEGACY_FLAG = "agent_toolkit_needs_restart";

  function get(storage, k) { try { return storage ? storage.getItem(k) : null; } catch (_) { return null; } }
  function set(storage, k, v) { try { if (storage) storage.setItem(k, v); } catch (_) { /* ignore */ } }
  function del(storage, k) { try { if (storage) storage.removeItem(k); } catch (_) { /* ignore */ } }

  function bannerState(storage) {
    return { show: get(storage, RESTART_REQUIRED_FLAG) === "1" && get(storage, DISMISS_FLAG) !== "1" };
  }
  function requireRestartFlags(storage) {
    set(storage, RESTART_REQUIRED_FLAG, "1");
    del(storage, DISMISS_FLAG);
  }
  function dismissFlags(storage) { set(storage, DISMISS_FLAG, "1"); }
  function cleanupLegacy(storage) { del(storage, LEGACY_FLAG); }

  const pure = {
    RESTART_REQUIRED_FLAG, DISMISS_FLAG, bannerState, cleanupLegacy,
    requireRestart: requireRestartFlags, dismiss: dismissFlags,
  };
  if (typeof module !== "undefined" && module.exports) {
    module.exports = pure;
    return;
  }

  const OS = (window.OmnisSettings = window.OmnisSettings || {});
  const T = (key, vars) => (typeof tr === "function" ? tr(key, vars) : key);
  const esc = (s) => String(s).replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
  const storage = () => { try { return window.localStorage; } catch (_) { return null; } };
  const dialogOpen = () => !!(window.Settings && window.Settings.isOpen && window.Settings.isOpen());

  function ensureBanner() {
    let b = document.getElementById("restart-banner");
    if (b) return b;
    b = document.createElement("div");
    b.id = "restart-banner";
    b.hidden = true;
    placeBanner(b);
    return b;
  }

  // placeBanner puts the banner where the user is looking: at the top of the
  // settings page while the dialog is open (it covers the chat), else at the top
  // of #chat-area, a full-width bar above the pane row.
  function placeBanner(b) {
    b = b || document.getElementById("restart-banner");
    if (!b) return;
    const page = dialogOpen() && document.querySelector("#settings-modal .settings-modal-page");
    if (page) {
      if (page.firstChild !== b) page.insertBefore(b, page.firstChild);
      return;
    }
    const area = document.getElementById("chat-area") || document.getElementById("chat");
    if (area && (b.parentNode !== area || area.firstChild !== b)) area.insertBefore(b, area.firstChild);
  }

  function renderBanner(b) {
    b.innerHTML = `
      <span class="restart-banner-text">${esc(T("set.banner.restartText"))}</span>
      <button type="button" id="restart-banner-btn" class="reload-primary">${esc(T("set.banner.restartBtn"))}</button>
      <button type="button" id="restart-banner-dismiss" data-tip="${esc(T("set.banner.dismiss"))}">×</button>`;
    b.querySelector("#restart-banner-btn").addEventListener("click", () => restartServer());
    b.querySelector("#restart-banner-dismiss").addEventListener("click", () => {
      dismissFlags(storage());
      b.hidden = true;
    });
  }

  // refresh shows or hides the banner from the stored flags.
  function refresh() {
    const show = bannerState(storage()).show;
    if (!show) {
      const b = document.getElementById("restart-banner");
      if (b) b.hidden = true;
      return;
    }
    const b = ensureBanner();
    placeBanner(b);
    renderBanner(b);
    b.hidden = false;
  }

  function requireRestart() {
    requireRestartFlags(storage());
    refresh();
  }

  function showOverlay(msg) {
    let el = document.getElementById("restart-overlay");
    if (!el) {
      el = document.createElement("div");
      el.id = "restart-overlay";
      el.innerHTML = `<div id="restart-overlay-spinner"></div><div id="restart-overlay-msg"></div>`;
      document.body.appendChild(el);
    }
    el.querySelector("#restart-overlay-msg").textContent = msg || T("set.overlay.restarting");
    el.hidden = false;
  }
  function hideOverlay() {
    const el = document.getElementById("restart-overlay");
    if (el) el.hidden = true;
  }

  const toast = (m) => { try { if (OS.ui && OS.ui.toast) OS.ui.toast(m); } catch (_) { /* ignore */ } };

  async function restartServer() {
    const ok = await window.uiConfirm({ title: T("set.banner.restartBtn"), message: T("set.restart.confirm"), confirmText: T("set.banner.restartBtn"), danger: true });
    if (!ok) return;
    showOverlay(T("set.overlay.restartingFull"));
    try {
      const r = await window.apiFetch("/api/server/restart", { method: "POST" });
      if (!r.ok) {
        const j = await r.json().catch(() => ({}));
        throw new Error(j.error || `HTTP ${r.status}`);
      }
      const s = storage();
      del(s, RESTART_REQUIRED_FLAG);
      del(s, DISMISS_FLAG);
      const b = document.getElementById("restart-banner");
      if (b) b.hidden = true;
      // Poll /api/health until the server is back, then reload the page.
      const start = Date.now();
      const tick = async () => {
        try {
          const h = await fetch((window.BASE_PATH || "") + "/api/health");
          if (h.ok) { window.location.reload(); return; }
        } catch (_) { /* not yet up */ }
        if (Date.now() - start > 30000) {
          hideOverlay();
          toast(T("set.restart.notBack"));
          return;
        }
        setTimeout(tick, 750);
      };
      setTimeout(tick, 1000);
    } catch (e) {
      hideOverlay();
      toast(T("set.restart.failed", { error: (e && e.message) || String(e) }));
    }
  }

  // refreshGenerationPill polls /api/config/status: a header pill shows the
  // generation and the sessions still draining on older ones; hidden when none.
  let pollHandle = null;
  async function refreshGenerationPill() {
    try {
      const r = await window.apiFetch("/api/config/status");
      if (!r.ok) return;
      const body = await r.json();
      let pill = document.getElementById("generation-pill");
      if (!pill) {
        pill = document.createElement("span");
        pill.id = "generation-pill";
        pill.className = "generation-pill";
        const anchor = document.querySelector("#header-actions") || document.querySelector("header");
        if (anchor) anchor.appendChild(pill); else document.body.appendChild(pill);
      }
      const draining = body.draining_sessions || 0;
      if (draining > 0) {
        pill.textContent = T("set.pill.gen", { generation: body.generation, count: draining });
        pill.hidden = false;
        if (!pollHandle) pollHandle = setInterval(refreshGenerationPill, 5000);
      } else {
        pill.hidden = true;
        if (pollHandle) { clearInterval(pollHandle); pollHandle = null; }
      }
    } catch (_) { /* ignore */ }
  }

  OS.restart = Object.assign({}, pure, { requireRestart, refresh, placeBanner, restartServer, refreshGenerationPill });

  document.addEventListener("DOMContentLoaded", () => {
    cleanupLegacy(storage());
    refresh();
    refreshGenerationPill();
  });
})();
