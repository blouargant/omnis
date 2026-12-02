// The Settings assistant: a Helper-backed chat reached via a floating action
// button (FAB) at the bottom-right of the settings page; the FAB toggles a
// right-side drawer holding the chat (transcript + composer). It talks to ONE
// hidden, reusable Helper-squad session (server `hidden` flag) and tells the
// Helper which section is on screen so it scopes its answers and changes.
// The shell attaches it once, to the page area, so it shows on every section.
// Reuses app.js globals: apiFetch, parseSSE, renderMarkdown, isRoutingTool, tr.
// Loaded after settings/shell.js, before settings.js.
(function () {
  "use strict";

  const OS = (window.OmnisSettings = window.OmnisSettings || {});
  const T = (key, vars) => (typeof tr === "function" ? tr(key, vars) : key);
  const esc = (s) => String(s == null ? "" : s).replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));

  const SA_SESSION_KEY = "agent_toolkit_settings_session";
  // Publish the (cached) session id early so app.js's global /api/events handler
  // skips it (no pane ask-widget / OS notification / sidebar entry for it).
  try {
    const cached = localStorage.getItem(SA_SESSION_KEY);
    if (cached) window.__omnisSettingsSessionId = cached;
  } catch (_) { /* storage unavailable */ }

  const asst = {
    sessionId: null, sending: false, hooks: null,
    box: null, fab: null, transcript: null, statusLine: null, input: null, sendBtn: null,
  };
  const saAsks = new Map(); // question_id → element

  // attach builds the FAB + drawer inside `host` (once). hooks:
  //   context()   → the label of the section on screen ("" for none)
  //   hasUnsaved()→ true when refreshing the section would drop unsaved edits
  //   onChanged() → re-render the section after a settings-writing tool ran
  function attach(host, hooks) {
    asst.hooks = hooks || {};
    if (asst.box) {
      if (asst.box.parentNode !== host) { host.appendChild(asst.box); host.appendChild(asst.fab); }
      return;
    }

    const fab = document.createElement("button");
    fab.type = "button";
    fab.className = "settings-assistant-fab";
    fab.setAttribute("data-tip", T("set.assistant.open"));
    fab.setAttribute("aria-label", T("set.assistant.open"));
    fab.innerHTML = `<svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z"/></svg>`;

    const box = document.createElement("div");
    box.className = "settings-assistant-panel hidden";
    box.innerHTML = `
      <div class="sa-panel-header">
        <span class="sa-panel-title">${esc(T("set.assistant.title"))}</span>
        <button type="button" class="sa-box-close" data-tip="${esc(T("set.assistant.close"))}" aria-label="${esc(T("set.assistant.close"))}">×</button>
      </div>
      <div class="sa-transcript"></div>
      <div class="sa-box-status"></div>
      <div class="sa-composer">
        <textarea class="sa-input" rows="1" placeholder="${esc(T("set.assistant.placeholder"))}" data-i18n-placeholder="set.assistant.placeholder"></textarea>
        <button type="button" class="sa-send" data-tip="${esc(T("set.assistant.sendTip"))}" aria-label="${esc(T("set.assistant.sendTip"))}">
          <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><line x1="22" y1="2" x2="11" y2="13"/><polygon points="22 2 15 22 11 13 2 9 22 2"/></svg>
        </button>
      </div>`;
    host.appendChild(box);
    host.appendChild(fab);

    asst.fab = fab;
    asst.box = box;
    asst.transcript = box.querySelector(".sa-transcript");
    asst.statusLine = box.querySelector(".sa-box-status");
    asst.input = box.querySelector(".sa-input");
    asst.sendBtn = box.querySelector(".sa-send");

    fab.addEventListener("click", toggle);
    box.querySelector(".sa-box-close").addEventListener("click", () => hide());

    asst.input.addEventListener("input", autoGrow);
    asst.input.addEventListener("keydown", (e) => {
      if (e.key === "Enter" && !e.shiftKey) { e.preventDefault(); send(); }
    });
    asst.sendBtn.addEventListener("click", send);

    // Click outside the open drawer hides it (capture phase so app handlers that
    // stop propagation can't keep it open). Clicks inside the drawer keep it
    // open; the FAB is hidden while open (the capture handler runs before the
    // FAB's own click, and bails while the drawer is still hidden, so opening
    // is never cancelled).
    document.addEventListener("click", (e) => {
      if (!asst.box || asst.box.classList.contains("hidden")) return;
      if (asst.box.contains(e.target)) return;
      if (asst.fab && asst.fab.contains(e.target)) return;
      hide();
    }, true);
  }

  function autoGrow() {
    const ta = asst.input;
    if (!ta) return;
    ta.style.height = "auto";
    ta.style.height = Math.min(ta.scrollHeight, 120) + "px";
  }
  function show() {
    if (!asst.box) return;
    asst.box.classList.remove("hidden");
    if (asst.fab) asst.fab.classList.add("is-open");
    if (asst.input) asst.input.focus();
  }
  function hide() {
    if (!asst.box) return;
    asst.box.classList.add("hidden");
    if (asst.fab) asst.fab.classList.remove("is-open");
  }
  function toggle() {
    if (asst.box && asst.box.classList.contains("hidden")) show();
    else hide();
  }
  function isDrawerOpen() { return !!(asst.box && !asst.box.classList.contains("hidden")); }

  function contextLabel() {
    try { return (asst.hooks.context && asst.hooks.context()) || ""; } catch (_) { return ""; }
  }

  async function ensureSession() {
    if (asst.sessionId) return asst.sessionId;
    const cached = localStorage.getItem(SA_SESSION_KEY);
    if (cached) { asst.sessionId = cached; window.__omnisSettingsSessionId = cached; return cached; }
    return await createSession();
  }
  async function createSession() {
    const res = await apiFetch("/api/sessions", {
      method: "POST",
      body: JSON.stringify({ squad: "helper", hidden: true, title: "Settings assistant" }),
    });
    if (!res.ok) throw new Error("could not create settings assistant session");
    const j = await res.json();
    asst.sessionId = j.session_id;
    localStorage.setItem(SA_SESSION_KEY, asst.sessionId);
    window.__omnisSettingsSessionId = asst.sessionId;
    return asst.sessionId;
  }

  function appendUser(text) {
    const el = document.createElement("div");
    el.className = "sa-msg sa-msg-user";
    el.textContent = text;
    asst.transcript.appendChild(el);
    scrollBottom();
  }
  function newAssistantBubble() {
    const el = document.createElement("div");
    el.className = "sa-msg sa-msg-assistant";
    asst.transcript.appendChild(el);
    scrollBottom();
    return el;
  }
  function appendError(text) {
    const el = document.createElement("div");
    el.className = "sa-msg sa-msg-error";
    el.textContent = text;
    asst.transcript.appendChild(el);
    scrollBottom();
  }
  function scrollBottom() { if (asst.transcript) asst.transcript.scrollTop = asst.transcript.scrollHeight; }
  function setStatus(s) { if (asst.statusLine) asst.statusLine.textContent = s || ""; }

  async function send() {
    if (asst.sending) return;
    const text = (asst.input.value || "").trim();
    if (!text) return;
    asst.input.value = "";
    autoGrow();
    show();
    appendUser(text);
    asst.sending = true;
    asst.sendBtn.disabled = true;
    setStatus(T("set.assistant.thinking"));

    const label = contextLabel();
    const prompt = label
      ? T("set.assistant.contextPreamble", { panel: label }) + "\n\n" + text
      : text;

    // A note that outlives the turn (shown after the working status clears).
    let note = "";
    try {
      let sid = await ensureSession();
      let res = await postTurn(sid, prompt);
      if (res && res.status === 404) {
        // Session vanished (restart/GC before first turn) — recreate and retry once.
        localStorage.removeItem(SA_SESSION_KEY);
        asst.sessionId = null;
        sid = await createSession();
        res = await postTurn(sid, prompt);
      }
      if (!res || !res.ok) { appendError(T("set.assistant.error")); return; }
      const changed = await consume(res, sid);
      if (changed) note = await refreshAfterChange();
    } catch (_) {
      appendError(T("set.assistant.error"));
    } finally {
      asst.sending = false;
      asst.sendBtn.disabled = false;
      setStatus(note);
    }
  }

  function postTurn(sid, prompt) {
    return apiFetch(`/api/sessions/${sid}/messages`, {
      method: "POST",
      body: JSON.stringify({ prompt }),
    }).catch(() => null);
  }

  // consume renders the turn's stream; it resolves to true when the turn ran a
  // settings-writing tool.
  async function consume(res, sid) {
    let bubble = null, acc = "", changed = false;
    const ensure = () => { if (!bubble) { bubble = newAssistantBubble(); acc = ""; } return bubble; };
    const finalize = () => {
      if (bubble && acc) renderMarkdown(bubble, acc);
      else if (bubble && !acc) bubble.remove();
      bubble = null; acc = "";
    };
    for await (const { event, data } of parseSSE(res)) {
      switch (event) {
        case "token":
          ensure(); acc += (data.text || ""); renderMarkdown(bubble, acc); scrollBottom();
          setStatus(T("set.assistant.streaming"));
          break;
        case "message":
          if (!acc) { ensure(); acc = data.text || ""; renderMarkdown(bubble, acc); scrollBottom(); }
          break;
        case "tool_call":
          if (typeof isRoutingTool === "function" && isRoutingTool(data.name)) break;
          finalize();
          if (isSettingsWriteTool(data.name)) changed = true;
          setStatus(T("set.assistant.running", { tool: data.name || "tool" }));
          break;
        case "ask_user":
          finalize(); renderAsk(sid, data); break;
        case "ask_user_cancel":
          cancelAsk(data.question_id); break;
        case "heartbeat": {
          const secs = Math.round((data.elapsed_ms || 0) / 1000);
          setStatus(secs > 0 ? T("set.assistant.working", { secs }) : T("set.assistant.thinking"));
          break;
        }
        case "error":
          finalize(); appendError(data.message || T("set.assistant.error")); break;
        case "done":
          finalize(); return changed;
      }
    }
    finalize();
    return changed;
  }

  function isSettingsWriteTool(name) {
    switch ((name || "").toLowerCase()) {
      case "set_preference": case "set_agent": case "set_model":
      case "update_config": case "remove_config": case "rollback_settings": return true;
      default: return false;
    }
  }

  // After the assistant changes a setting, refresh the section on screen so the
  // new value shows up — but never clobber the user's unsaved edits. Returns
  // the status note to leave under the transcript ("" for none).
  async function refreshAfterChange() {
    if (!(window.Settings && window.Settings.isOpen && window.Settings.isOpen())) return "";
    // A preference the assistant changed (theme, …) applies at once, before
    // the section re-renders (Preferences marks the active theme).
    if (OS.prefs) await OS.prefs.syncThemeFromServer();
    const h = asst.hooks;
    if (h.hasUnsaved && h.hasUnsaved()) return T("set.assistant.changedDirty");
    if (h.onChanged) h.onChanged();
    return "";
  }

  // Inline ask_user (single/confirm) — the Helper's sensitive-change confirmer
  // and install prompts. Renders the choices as buttons; the answer resolves via
  // the same endpoint the pane wizard uses.
  function renderAsk(sid, q) {
    const el = document.createElement("div");
    el.className = "sa-ask";
    const prompt = document.createElement("div");
    prompt.className = "sa-ask-prompt";
    renderMarkdown(prompt, q.prompt || "");
    el.appendChild(prompt);
    const row = document.createElement("div");
    row.className = "sa-ask-actions";
    (Array.isArray(q.choices) ? q.choices : []).forEach((c) => {
      const b = document.createElement("button");
      b.type = "button";
      b.className = "sa-ask-choice";
      b.textContent = c;
      b.addEventListener("click", async () => {
        row.querySelectorAll("button").forEach(x => x.disabled = true);
        const ok = await resolveAsk(sid, q.question_id, { selected: [c] });
        if (ok) {
          el.classList.add("sa-ask-done");
          row.querySelectorAll("button").forEach(x => x.classList.toggle("sa-ask-picked", x.textContent === c));
        } else {
          row.querySelectorAll("button").forEach(x => x.disabled = false);
        }
      });
      row.appendChild(b);
    });
    el.appendChild(row);
    asst.transcript.appendChild(el);
    saAsks.set(q.question_id, el);
    scrollBottom();
  }
  function cancelAsk(qid) {
    const el = saAsks.get(qid);
    if (el) { el.classList.add("sa-ask-cancelled"); el.querySelectorAll("button").forEach(x => x.disabled = true); }
    saAsks.delete(qid);
  }
  async function resolveAsk(sid, qid, answer) {
    try {
      const res = await apiFetch(`/api/sessions/${sid}/ask-user/${qid}`, {
        method: "POST", body: JSON.stringify(answer),
      });
      return res.ok;
    } catch { return false; }
  }

  OS.assistant = { attach, hide, isDrawerOpen };
})();
