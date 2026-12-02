// The Preferences page of the Settings dialog: theme, language, prompt
// suggestions and desktop notifications. Every choice applies at once and is
// saved by settings/prefs.js. Loaded after settings/shell.js (it registers with
// the shell), before settings.js.
(function () {
  "use strict";

  const OS = (window.OmnisSettings = window.OmnisSettings || {});
  const P = OS.prefs;
  const T = (key, vars) => (typeof tr === "function" ? tr(key, vars) : key);

  function el(tag, cls, text) {
    const e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text != null) e.textContent = text;
    return e;
  }

  function block(id, title, hint) {
    const sec = el("section", "sx-block");
    sec.id = id;
    sec.appendChild(el("h3", "sx-block-title", title));
    if (hint) sec.appendChild(el("p", "settings-hint sx-prefs-hint", hint));
    return sec;
  }

  function card(cls, label, active, swatch) {
    const b = el("button", "theme-card " + cls + (active ? " active" : ""));
    b.type = "button";
    b.setAttribute("aria-pressed", active ? "true" : "false");
    if (swatch) {
      const prev = el("span", "theme-card-preview");
      for (const c of swatch) {
        const s = el("span", "theme-swatch");
        s.style.background = c;
        prev.appendChild(s);
      }
      b.appendChild(prev);
    }
    b.appendChild(el("span", "theme-card-label", label));
    const check = el("span", "theme-card-check", "✓");
    check.setAttribute("aria-hidden", "true");
    b.appendChild(check);
    return b;
  }

  function themeBlock() {
    const sec = block("prefs-theme", T("set.prefs.theme"), T("appearance.themeHint"));
    const active = P.getActiveTheme();
    for (const tier of P.TIERS) {
      const inTier = P.THEMES.filter((t) => t.tier === tier.id);
      if (!inTier.length) continue;
      sec.appendChild(el("h4", "sx-prefs-subtitle", T("theme.tier." + tier.id)));
      const byTone = {};
      for (const t of inTier) (byTone[t.tone] = byTone[t.tone] || []).push(t);
      for (const [tone, list] of Object.entries(byTone)) {
        sec.appendChild(el("div", "theme-group-label", T("theme.tone." + tone)));
        const grid = el("div", "theme-grid");
        for (const t of list) {
          const b = card("theme-pick", t.label, t.id === active, t.swatch);
          b.dataset.themeId = t.id;
          b.addEventListener("click", () => {
            P.applyTheme(t.id);
            for (const o of sec.querySelectorAll(".theme-pick")) {
              const on = o.dataset.themeId === t.id;
              o.classList.toggle("active", on);
              o.setAttribute("aria-pressed", on ? "true" : "false");
            }
          });
          grid.appendChild(b);
        }
        sec.appendChild(grid);
      }
    }
    return sec;
  }

  // The id is kept from the former Appearance page: the account menu's
  // Language item opens Settings on this anchor.
  function languageBlock() {
    const sec = block("appearance-language", T("appearance.language"), T("appearance.languageHint"));
    const I = window.I18N;
    const activeLocale = (I && I.locale) || "en";
    const grid = el("div", "theme-grid");
    for (const l of (I ? I.LOCALES : [])) {
      const b = card("lang-card", l.label, l.id === activeLocale);
      b.dataset.localeId = l.id;
      // setLocale persists the choice and reloads the page.
      b.addEventListener("click", () => { if (l.id !== activeLocale) I.setLocale(l.id); });
      grid.appendChild(b);
    }
    sec.appendChild(grid);
    return sec;
  }

  function toggleRow(id, checked, label, onChange) {
    const row = el("label", "settings-checkrow");
    const input = el("input");
    input.type = "checkbox";
    input.id = id;
    input.checked = checked;
    input.addEventListener("change", () => onChange(input));
    row.appendChild(input);
    row.appendChild(el("span", null, label));
    return row;
  }

  function suggestionsBlock() {
    const sec = block("prefs-suggestions", T("set.prefs.suggestions"));
    sec.appendChild(toggleRow("prompt-suggest-toggle", P.promptSuggestionsEnabled(),
      T("appearance.suggestionsLabel"), (input) => P.savePromptSuggestions(input.checked)));
    sec.appendChild(el("p", "settings-hint sx-prefs-hint", T("appearance.suggestionsHint")));
    return sec;
  }

  // Turning notifications on asks the browser for permission. An active
  // "Block" in the native prompt turns the choice off; a browser that already
  // blocks them keeps the choice on (it fires once unblocked) and explains how
  // to allow them — a website cannot grant the permission itself.
  async function onNotifyChange(input) {
    if (!input.checked) { P.saveNotifications(false); return; }
    if (!("Notification" in window)) {
      input.checked = false;
      P.saveNotifications(false);
      if (OS.ui) OS.ui.toast(T("set.appearance.notifyUnsupported"));
      return;
    }
    const { before, after } = typeof window.requestDesktopNotifications === "function"
      ? await window.requestDesktopNotifications()
      : { before: Notification.permission, after: Notification.permission };
    if (after === "granted") { P.saveNotifications(true); return; }
    if (before === "default" && after === "denied") {
      input.checked = false;
      P.saveNotifications(false);
      return;
    }
    P.saveNotifications(true);
    if (typeof window.showNotificationBlockedHelp === "function") window.showNotificationBlockedHelp();
    else if (OS.ui) OS.ui.toast(T("set.appearance.notifyBlockedFallback"), { timeoutMs: 12000 });
  }

  function notificationsBlock() {
    const sec = block("prefs-notifications", T("set.prefs.notifications"));
    sec.appendChild(toggleRow("os-notify-toggle", P.notificationsEnabled(),
      T("appearance.notifyLabel"), onNotifyChange));
    sec.appendChild(el("p", "settings-hint sx-prefs-hint", T("appearance.notifyHint")));
    return sec;
  }

  function paint(host) {
    host.innerHTML = "";
    const page = el("div", "sx-prefs");
    page.appendChild(themeBlock());
    page.appendChild(languageBlock());
    page.appendChild(suggestionsBlock());
    page.appendChild(notificationsBlock());
    host.appendChild(page);
  }

  const state = () => [P.getActiveTheme(), P.promptSuggestionsEnabled(), P.notificationsEnabled()].join("|");

  // render paints from the local caches and returns; the server copy (a change
  // made in another browser) is pulled in the background and the page
  // repainted only if it differs, keeping a search pick's highlight. A choice
  // the user made meanwhile wins: no repaint (prefs.js skips the reconcile too).
  function render(host) {
    paint(host);
    const before = state();
    const editsBefore = P.editCount();
    P.syncThemeFromServer().then(() => {
      if (!host.isConnected || P.editCount() !== editsBefore || state() === before) return;
      const flashed = Array.from(host.querySelectorAll(".sx-flash[id]")).map((e) => e.id);
      paint(host);
      for (const id of flashed) {
        const a = document.getElementById(id);
        if (!a) continue;
        a.classList.add("sx-flash");
        setTimeout(() => a.classList.remove("sx-flash"), 1200);
      }
    });
  }

  function search() {
    const locales = window.I18N ? window.I18N.LOCALES.map((l) => l.label) : [];
    return [
      { label: T("set.prefs.theme"), route: { anchor: "prefs-theme" },
        keywords: P.THEMES.map((t) => t.label).concat([T("theme.tone.Dark"), T("theme.tone.Light")]) },
      { label: T("appearance.language"), route: { anchor: "appearance-language" }, keywords: locales },
      { label: T("set.prefs.suggestions"), route: { anchor: "prefs-suggestions" } },
      { label: T("set.prefs.notifications"), route: { anchor: "prefs-notifications" } },
    ];
  }

  if (P && OS.shell) {
    OS.shell.registerSection("preferences", { render, search, title: () => T("settings.nav.preferences") });
  }
})();
