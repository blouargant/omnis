// Unlocking the password vault without going to Settings: a dialog over the chat
// that opens by itself when a scheduled task waits for a saved password, and
// from the account menu or /unlock at any time.
// After a restart, when no task waits yet but a scheduled one will need the
// vault, a card in the corner says which and when: it does not interrupt.
// Loaded before app.js; uses its helpers (apiFetch, uiModalShell…) at call time.
(function () {
  "use strict";

  // autoOpen decides whether the dialog opens by itself. dismissed: the names
  // the user already closed it for; a new request (asked) always opens it.
  function autoOpen(state, dismissed, asked) {
    const needed = (state && state.needed) || [];
    if (!state || !state.exists || state.unlocked || !needed.length) return false;
    return !!asked || needed.some((n) => !dismissed.has(n));
  }

  // lockedWithSecrets: unlocking would be of some use.
  const lockedWithSecrets = (state) =>
    !!(state && state.exists && !state.unlocked && state.secrets && state.secrets.length);

  // upcoming lists the scheduled tasks to announce: none once the vault is open,
  // when a waiting task already opens the dialog, or after "Later".
  function upcoming(state, silenced) {
    if (!state || !state.exists || state.unlocked || (state.needed || []).length) return [];
    return (state.schedules || []).filter((s) => !silenced.has(s.id));
  }

  if (typeof module !== "undefined" && module.exports) {
    module.exports = { autoOpen, lockedWithSecrets, upcoming };
    return;
  }

  let state = null;      // last GET /api/secrets
  let dialog = null;     // {close, setNeeded}
  const dismissed = new Set(); // password names the dialog was closed for
  const silenced = new Set();  // task ids the card was closed for
  let card = null;

  async function refresh() {
    try {
      const r = await apiFetch("/api/secrets", { cache: "no-store" });
      if (r.ok) state = await r.json();
      // Seen open: the next lock (a restart) is announced again.
      if (state && state.unlocked) { dismissed.clear(); silenced.clear(); }
    } catch (_) { /* offline: keep the last state */ }
    return state;
  }

  function when(iso) {
    const d = new Date(iso);
    if (isNaN(d) || d.getFullYear() < 2000) return "";
    const loc = window.I18N ? window.I18N.locale : undefined;
    return d.toLocaleString(loc, { weekday: "short", day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" });
  }

  function closeCard() {
    if (card) card.remove();
    card = null;
  }

  // paintCard shows, updates or removes the card for the tasks to come.
  function paintCard() {
    const list = dialog ? [] : upcoming(state, silenced);
    const isNew = !card;
    closeCard();
    if (!list.length) return;
    const first = list[0];
    const at = when(first.next_run);
    const text = trN("vault.upcoming", list.length) + " " +
      (at ? tr("vault.upcomingNext", { title: first.title, when: at }) : first.title);
    card = document.createElement("div");
    card.className = "vault-card";
    card.setAttribute("role", "status");
    const msg = document.createElement("div");
    msg.className = "vault-card-text";
    msg.textContent = text;
    const acts = document.createElement("div");
    acts.className = "vault-card-actions";
    const btn = (label, cls, fn) => {
      const b = document.createElement("button");
      b.type = "button";
      b.className = "btn btn-sm " + cls;
      b.textContent = label;
      b.addEventListener("click", fn);
      acts.appendChild(b);
    };
    btn(tr("vault.later"), "btn-ghost", () => { for (const s of list) silenced.add(s.id); closeCard(); });
    btn(tr("set.secrets.unlock"), "btn-primary", open);
    card.append(msg, acts);
    document.body.appendChild(card);
    if (isNew) osNotify(text);
  }

  // osNotify tells a user who is not looking at omnis, if they allowed it.
  function osNotify(body) {
    if (localStorage.getItem("agent_toolkit_os_notify") !== "1" || !("Notification" in window) ||
        Notification.permission !== "granted" || !(document.hidden || !document.hasFocus())) return;
    try {
      const n = new Notification(tr("vault.title"), { body, tag: "omnis-vault" });
      n.onclick = () => { window.focus(); n.close(); };
    } catch (_) { /* not available here */ }
  }

  function open() {
    if (dialog) return;
    closeCard();
    const overlay = uiModalShell(tr("vault.title"));
    const body = overlay.querySelector(".user-cmd-modal-body");
    const why = document.createElement("p");
    why.className = "ui-modal-message";
    const input = document.createElement("input");
    input.type = "password";
    input.autocomplete = "off";
    input.className = "input vault-pass";
    input.placeholder = tr("set.secrets.passphrase");
    input.setAttribute("aria-label", tr("set.secrets.passphrase"));
    const err = document.createElement("p");
    err.className = "vault-error";
    err.setAttribute("role", "alert");
    err.hidden = true;
    body.append(why, input, err);
    const ok = overlay.querySelector(".ui-modal-ok");
    const later = overlay.querySelector(".ui-modal-cancel");
    ok.textContent = tr("set.secrets.unlock");
    later.textContent = tr("vault.later");

    const setNeeded = () => {
      const names = (state && state.needed) || [];
      why.textContent = names.length ? tr("vault.needed", { names: names.join(", ") }) : tr("vault.intro");
    };
    const close = () => {
      if (!dialog) return;
      dialog = null;
      input.value = "";
      overlay.remove();
      document.removeEventListener("keydown", onKey, true);
    };
    const dismiss = () => {
      for (const n of (state && state.needed) || []) dismissed.add(n);
      close();
      paintCard();
    };
    const submit = async () => {
      if (!input.value || ok.disabled) return;
      ok.disabled = true;
      err.hidden = true;
      try {
        const r = await apiFetch("/api/secrets/unlock", { method: "POST", body: JSON.stringify({ passphrase: input.value }) });
        const j = await r.json().catch(() => ({}));
        if (r.ok) {
          state = j;
          dismissed.clear();
          silenced.clear();
          close();
          return;
        }
        err.textContent = r.status === 403 ? tr("set.secrets.wrong") : (j.error || "HTTP " + r.status);
      } catch (e) {
        err.textContent = (e && e.message) || String(e);
      } finally {
        ok.disabled = false;
      }
      err.hidden = false;
      input.select();
    };
    const onKey = (e) => {
      if (e.key === "Escape") { e.preventDefault(); e.stopPropagation(); dismiss(); }
      else if (e.key === "Enter" && document.activeElement === input) { e.preventDefault(); submit(); }
    };
    ok.addEventListener("click", submit);
    later.addEventListener("click", dismiss);
    overlay.querySelector(".ui-modal-close").addEventListener("click", dismiss);
    document.addEventListener("keydown", onKey, true);
    dialog = { close, setNeeded };
    setNeeded();
    // Opened while the user is typing, it must not swallow their next keys.
    const a = document.activeElement;
    if (!(a && /^(TEXTAREA|INPUT)$/.test(a.tagName) && a.value)) setTimeout(() => input.focus(), 0);
  }

  // check fetches the state and opens the dialog when a task needs it.
  async function check(asked) {
    await refresh();
    if (dialog && state) {
      if (state.unlocked) dialog.close();
      else dialog.setNeeded();
      return;
    }
    if (autoOpen(state, dismissed, asked)) open();
    paintCard();
  }

  // /unlock and the account menu: say so when there is nothing to unlock.
  async function openByUser() {
    await refresh();
    if (state && state.exists && !state.unlocked) { open(); return ""; }
    return tr(state && state.exists ? "vault.alreadyOpen" : "vault.none");
  }

  function onLocked() {
    check(true);
    osNotify(tr("vault.notify"));
  }

  // Another browser unlocked or locked it.
  async function onChanged() {
    await check(false);
    if (window.Settings && window.Settings.refreshSecrets) window.Settings.refreshSecrets();
  }

  // An event may have been missed while the tab slept.
  document.addEventListener("visibilitychange", () => { if (!document.hidden) check(false); });

  window.VaultUnlock = {
    check, openByUser, onLocked, onChanged, refresh,
    canUnlock: () => lockedWithSecrets(state),
  };
})();
