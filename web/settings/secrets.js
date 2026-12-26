// The Passwords page of the Settings dialog: the passwords saved in the user's
// encrypted vault, the commands each may be sent to, and unlocking the vault
// after a restart so scheduled tasks can use them. Passwords are saved from the
// chat (tool run_with_secret), never here, and no route returns one.
// Loaded after settings/shell.js (it registers with the shell).
(function () {
  "use strict";

  const OS = (window.OmnisSettings = window.OmnisSettings || {});
  const T = (key, vars) => (typeof tr === "function" ? tr(key, vars) : key);
  const enc = encodeURIComponent;

  const KEY_ICON = `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="7.5" cy="15.5" r="4.5"/><path d="M10.7 12.3L21 2"/><path d="M16 7l3 3"/></svg>`;

  function el(tag, cls, text) {
    const e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text != null) e.textContent = text;
    return e;
  }
  function button(label, cls, onClick) {
    const b = el("button", ("btn " + cls).trim(), label);
    b.type = "button";
    b.addEventListener("click", onClick);
    return b;
  }

  // call sends a request; every route answers the current list.
  async function call(method, path, body) {
    const r = await apiFetch("/api/secrets" + path, { method, body: body ? JSON.stringify(body) : undefined });
    const j = await r.json().catch(() => ({}));
    if (!r.ok) {
      const e = new Error(j.error || "HTTP " + r.status);
      e.status = r.status;
      throw e;
    }
    return j;
  }

  // change runs a request and repaints, or toasts what went wrong.
  async function change(host, method, path) {
    try {
      paint(host, await call(method, path));
    } catch (e) {
      OS.ui.toast(e.message);
      render(host);
    }
  }

  async function removeSecret(host, name) {
    const ok = await uiConfirm({
      title: T("set.secrets.deleteTitle"),
      message: T("set.secrets.deleteMsg", { name }),
      confirmText: T("common.delete"),
      cancelText: T("common.cancel"),
      danger: true,
    });
    if (ok) change(host, "DELETE", "/" + enc(name));
  }

  function unlockForm(host) {
    const form = el("form", "sx-secrets-unlock");
    const input = el("input", "sx-input");
    input.type = "password";
    input.autocomplete = "off";
    input.placeholder = T("set.secrets.passphrase");
    input.setAttribute("aria-label", T("set.secrets.passphrase"));
    const go = el("button", "btn btn-primary", T("set.secrets.unlock"));
    go.type = "submit";
    const err = el("p", "sx-conn-note is-error");
    err.hidden = true;
    err.setAttribute("role", "alert");
    form.append(input, go, err);
    form.addEventListener("submit", async (ev) => {
      ev.preventDefault();
      if (!input.value || go.disabled) return;
      go.disabled = true;
      err.hidden = true;
      try {
        paint(host, await call("POST", "/unlock", { passphrase: input.value }));
      } catch (e) {
        err.textContent = e.status === 403 ? T("set.secrets.wrong") : e.message;
        err.hidden = false;
        input.select();
      } finally {
        go.disabled = false;
      }
    });
    return form;
  }

  function secretBlock(host, s) {
    const sec = el("section", "sx-block");
    sec.id = "secret-" + s.name;
    sec.appendChild(OS.ui.rowEl({
      icon: KEY_ICON,
      name: s.name,
      meta: s.error || (s.uses ? T(s.uses.length ? "set.secrets.usesHint" : "set.secrets.noUses") : ""),
      menu: [{ label: T("common.delete"), danger: true, onClick: () => removeSecret(host, s.name) }],
    }));
    for (const u of s.uses || []) {
      const row = el("div", "sx-secrets-use");
      const what = el("div", "sx-secrets-cmd");
      what.appendChild(el("code", "", u.command));
      what.appendChild(el("div", "sx-meta", T("set.secrets.inDir", { dir: u.dir })));
      row.appendChild(what);
      row.appendChild(button(T("set.secrets.revoke"), "btn-sm",
        () => change(host, "DELETE", "/" + enc(s.name) + "/uses/" + enc(u.id))));
      sec.appendChild(row);
    }
    return sec;
  }

  function paint(host, d) {
    if (!host.isConnected) return;
    host.innerHTML = "";
    const page = el("div", "sx-detail");
    page.appendChild(el("p", "sx-detail-desc", T("set.secrets.intro")));
    if (d.exists) {
      const state = el("section", "sx-block");
      state.appendChild(el("h3", "sx-block-title", T(d.unlocked ? "set.secrets.unlocked" : "set.secrets.locked")));
      state.appendChild(el("p", "settings-hint", T(d.unlocked ? "set.secrets.unlockedHint" : "set.secrets.lockedHint")));
      state.appendChild(d.unlocked
        ? button(T("set.secrets.lock"), "", () => change(host, "POST", "/lock"))
        : unlockForm(host));
      page.appendChild(state);
    }
    if (!d.secrets.length) {
      const empty = el("div", "sx-empty-state");
      empty.appendChild(el("p", "sx-empty-text", T("set.secrets.empty")));
      page.appendChild(empty);
    }
    for (const s of d.secrets) page.appendChild(secretBlock(host, s));
    host.appendChild(page);
  }

  async function render(host) {
    try {
      paint(host, await call("GET", ""));
    } catch (e) {
      host.innerHTML = "";
      host.appendChild(el("p", "sx-detail-desc is-error", e.message));
    }
  }

  // refresh repaints for a change made elsewhere, unless a passphrase is being typed.
  let shown = null;
  function refresh() {
    const pw = shown && shown.querySelector("input[type=password]");
    if (shown && shown.isConnected && !(pw && pw.value)) return render(shown);
  }

  if (OS.shell) {
    OS.shell.registerSection("secrets", {
      render: (host) => { shown = host; return render(host); },
      refresh,
      search: () => [{ label: T("set.secrets.unlock"), keywords: [T("set.secrets.passphrase")] }],
      title: () => T("settings.nav.secrets"),
    });
  }
})();
