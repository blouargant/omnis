// Vanilla-JS client for the omnis HTTP API.
// Uses fetch + ReadableStream to consume SSE (EventSource doesn't allow
// custom headers, so we use fetch with Authorization).

// i18n safety shim: i18n.js loads (deferred) before this file and defines tr/
// trN/I18N, but if it ever fails to load we degrade to English keys instead of
// crashing the whole UI on a module-load ReferenceError.
if (typeof window.tr !== "function") {
  window.tr = (k) => k;
  window.trN = (k) => k;
  window.I18N = { locale: "en", localeStored: true, detectedLocale: null, LOCALES: [], trIn: (l, k) => k, labelFor: (id) => id, setLocale() {}, persistLocale() {}, translateDom() {}, reconcileServerLocale() { return false; } };
}

const TOKEN_KEY = "agent_toolkit_token";

// ─── Debug instrumentation ───────────────────────────────────────────────────
// General-purpose debugging tool for the web UI. Surfaces a small fixed badge
// in the top-right corner of the page with live per-turn metrics:
//
//   [client] ttfb / chunks / chunks-per-sec / bytes / cumulative markdown parse
//   [server] same dimensions reported by the backend (sent as a `debug_timing`
//            SSE event right before `done`)
//
// Enable by appending `?debug=1` to the URL, or by setting
// `localStorage.agent_toolkit_debug = "1"` (persistent across reloads). Disable
// by removing the param / clearing the storage key.
//
// Exposed on `window.AgentDebug` so additional probes can hook in from the
// browser console without touching this file — e.g. `AgentDebug.token(42)` to
// account for an out-of-band chunk. Add new measurements by extending the
// object below and calling `_paint()` after mutating state.
// Per-session per-agent token accumulation. Declared here (before AgentDebug)
// so _paint() can reference it without a temporal dead zone, and so the
// context popup can read it independently of debug mode.
const sessionAgentTokens = new Map(); // sessionId → Map(agentName → {prompt, output, cost})

// Default per-million token prices, used only as a fallback when a turn carries
// no frozen price (legacy turns persisted before per-agent prices were saved).
const DEFAULT_IN_PRICE_PER_M  = 3.0;  // $3  / M input
const DEFAULT_OUT_PRICE_PER_M = 15.0; // $15 / M output
// usageCostUSD prices one usage delta in dollars. `prices` carries the per-million
// rates frozen on the turn (the agent's model rates at turn time): {in, out,
// cacheRead, cacheCreate}; absent (≤0) input/output fall back to the defaults and
// absent cache rates fall back to the input rate. `prompt` is the TOTAL prompt and
// includes the cache tokens, so the fresh (full-rate) input is prompt−read−create.
// Pricing each delta as it arrives — rather than summing tokens and applying one
// rate — keeps the budget correct even across a mid-session model/price change.
// Mirrors the server's TokenUsage.CostUSD (the single source of truth).
function usageCostUSD(prompt, output, cacheRead, cacheCreate, prices) {
  const p = prices || {};
  const inP  = p.in  > 0 ? p.in  : DEFAULT_IN_PRICE_PER_M;
  const outP = p.out > 0 ? p.out : DEFAULT_OUT_PRICE_PER_M;
  const crP  = p.cacheRead   > 0 ? p.cacheRead   : inP;
  const ccP  = p.cacheCreate > 0 ? p.cacheCreate : inP;
  let fresh = (prompt | 0) - (cacheRead | 0) - (cacheCreate | 0);
  if (fresh < 0) fresh = 0;
  return (fresh * inP + (cacheRead | 0) * crP + (cacheCreate | 0) * ccP + (output | 0) * outP) / 1_000_000;
}
const AgentDebug = {
  enabled: new URLSearchParams(location.search).get("debug") === "1"
        || localStorage.getItem("agent_toolkit_debug") === "1",
  badge: null,
  tStart: 0, tFirstToken: 0, tEnd: 0,
  tokens: 0, bytes: 0,
  renderMs: 0, renderCount: 0,
  server: null,
  activeSession: null,
  reset() {
    this.tStart = this.tFirstToken = this.tEnd = 0;
    this.tokens = this.bytes = 0;
    this.renderMs = 0; this.renderCount = 0;
    this.server = null;
  },
  start(sessionId) { this.reset(); this.activeSession = sessionId || null; this.tStart = performance.now(); this._paint(); },
  firstToken() { if (!this.tFirstToken) this.tFirstToken = performance.now(); },
  token(bytes) { this.tokens++; this.bytes += bytes | 0; this._paint(); },
  render(ms) { this.renderMs += ms; this.renderCount++; this._paint(); },
  serverTiming(d) { this.server = d; this._paint(); },
  end() { this.tEnd = performance.now(); this._paint(); },
  addAgentUsage(sessionId, agentName, prompt, output, cacheRead, cacheCreate, prices) {
    if (!sessionId || !agentName) return;
    let agents = sessionAgentTokens.get(sessionId);
    if (!agents) { agents = new Map(); sessionAgentTokens.set(sessionId, agents); }
    const ag = agents.get(agentName) || { prompt: 0, output: 0, cost: 0 };
    ag.prompt += prompt | 0;
    ag.output += output | 0;
    // Freeze the cost at the rate that was in effect for this delta.
    ag.cost += usageCostUSD(prompt, output, cacheRead, cacheCreate, prices);
    agents.set(agentName, ag);
  },
  _paint() {
    if (!this.enabled) return;
    if (!this.badge) {
      const b = document.createElement("div");
      b.id = "debug-badge";
      b.style.cssText = "position:fixed;top:6px;right:8px;z-index:9999;background:#111c;color:#cdf;font:11px/1.35 ui-monospace,SFMono-Regular,Menlo,monospace;padding:6px 8px;border:1px solid #345;border-radius:6px;max-width:420px;white-space:pre;pointer-events:none";
      document.body.appendChild(b);
      this.badge = b;
    }
    const now = this.tEnd || performance.now();
    const ttfb = this.tFirstToken ? (this.tFirstToken - this.tStart) : 0;
    const streamElapsed = now - (this.tFirstToken || this.tStart);
    const tps = (this.tokens && streamElapsed > 0) ? (this.tokens * 1000 / streamElapsed) : 0;
    const lines = [
      `[client] ttfb=${ttfb.toFixed(0)}ms  chunks=${this.tokens}  ${tps.toFixed(1)}/s  bytes=${this.bytes}`,
      `         render=${this.renderMs.toFixed(0)}ms across ${this.renderCount} parse(s)`,
    ];
    if (this.server) {
      lines.push(`[server] ttfb=${this.server.ttfb_ms}ms  chunks=${this.server.tokens}  ${(this.server.tok_per_sec||0).toFixed(1)}/s  total=${this.server.total_ms}ms`);
    }
    const agentMap = sessionAgentTokens.get(this.activeSession);
    if (agentMap && agentMap.size > 0) {
      const fmtTok = n => n >= 1e6 ? (n/1e6).toFixed(2)+"M" : n >= 1000 ? (n/1000).toFixed(1)+"K" : String(n);
      const fmtCost = c => "~$" + (c || 0).toFixed(4);
      const entries = [...agentMap.entries()].sort((a, b) =>
        a[0] === "leader" ? -1 : b[0] === "leader" ? 1 : (b[1].prompt + b[1].output) - (a[1].prompt + a[1].output)
      );
      const nameW = Math.min(14, Math.max(...entries.map(([n]) => n.length)));
      let totP = 0, totO = 0, totC = 0;
      lines.push("[agents]");
      for (const [name, {prompt, output, cost}] of entries) {
        totP += prompt; totO += output; totC += (cost || 0);
        lines.push(`         ${name.padEnd(nameW)}  in=${fmtTok(prompt).padStart(6)}  out=${fmtTok(output).padStart(5)}  ${fmtCost(cost)}`);
      }
      if (entries.length > 1) {
        lines.push(`         ${"─".repeat(nameW + 32)}`);
        lines.push(`         ${"total".padEnd(nameW)}  in=${fmtTok(totP).padStart(6)}  out=${fmtTok(totO).padStart(5)}  ${fmtCost(totC)}`);
      }
    }
    this.badge.textContent = lines.join("\n");
  },
};
AgentDebug.reset();
if (AgentDebug.enabled) AgentDebug._paint();
window.AgentDebug = AgentDebug;

// `els` holds only the GLOBAL, single-instance UI: the sidebar and the
// full-screen modal overlays. Per-pane chat elements (transcript, composer,
// prompt, send/cancel, status, context ring, ask-user slot, attachments, …)
// live on each panel object's `.els` map instead — see the Panels section.
const els = {
  sidebar:       document.getElementById("sidebar"),
  sidebarResize: document.getElementById("sidebar-resize"),
  sidebarToggle: document.getElementById("sidebar-toggle"),
  navScrim:      document.getElementById("nav-scrim"),
  newChat:       document.getElementById("new-chat"),
  newChatWrap:   document.getElementById("new-chat-wrap"),
  squadToggle:   document.getElementById("squad-toggle"),
  squadMenu:     document.getElementById("squad-menu"),
  tree:          document.getElementById("collection-tree"),
  pinnedSection: document.getElementById("pinned-section"),
  pinnedList:    document.getElementById("pinned-list"),
  pinnedHeader:  document.getElementById("pinned-header"),
  pinnedCount:   document.getElementById("pinned-count"),
  collectionsBtn:  document.getElementById("sidebar-collections-btn"),
  sidebarSearchBtn: document.getElementById("sidebar-search-btn"),
  sidebarImportBtn: document.getElementById("sidebar-import-btn"),
  sidebarSearchRow: document.getElementById("sidebar-search-row"),
  sidebarSearchInput: document.getElementById("sidebar-search-input"),
  treeSelectBar:   document.getElementById("tree-select-bar"),
  treeSelectCount: document.getElementById("tree-select-count"),
  treeSelectAllBtn: document.getElementById("tree-selectall-btn"),
  treeBatchBtn:    document.getElementById("tree-batch-btn"),
  treeSearchEmpty: document.getElementById("tree-search-empty"),
  foldersPanel:  document.getElementById("folders-panel"),
  foldersResize: document.getElementById("folders-resize"),
  foldersHeader: document.getElementById("folders-header"),
  foldersBody:   document.getElementById("folders-body"),
  foldersPath:   document.getElementById("folders-path"),
  foldersList:   document.getElementById("folders-list"),
  chat:          document.getElementById("chat"),
  paneTpl:       document.getElementById("chat-pane-tpl"),
  ctxBrowserOverlay:  document.getElementById("ctx-browser-overlay"),
  ctxBrowserClose:    document.getElementById("ctx-browser-close"),
  ctxBrowserPath:     document.getElementById("ctx-browser-path"),
  ctxBrowserList:     document.getElementById("ctx-browser-list"),
  ctxBrowserCount:    document.getElementById("ctx-browser-count"),
  ctxBrowserCancel:   document.getElementById("ctx-browser-cancel"),
  ctxBrowserAdd:      document.getElementById("ctx-browser-add"),
  userCmdOverlay:     document.getElementById("user-cmd-modal-overlay"),
  userCmdTitle:      document.getElementById("user-cmd-modal-title"),
  userCmdClose:      document.getElementById("user-cmd-modal-close"),
  userCmdCancel:     document.getElementById("user-cmd-modal-cancel"),
  userCmdSave:       document.getElementById("user-cmd-modal-save"),
  userCmdName:       document.getElementById("user-cmd-name"),
  userCmdDesc:       document.getElementById("user-cmd-desc"),
  userCmdArgs:       document.getElementById("user-cmd-args"),
  userCmdPrompt:     document.getElementById("user-cmd-prompt"),
  userCmdError:      document.getElementById("user-cmd-error"),
  skillNameOverlay:  document.getElementById("skill-name-modal-overlay"),
  skillNameTitle:    document.getElementById("skill-name-modal-title"),
  skillNameClose:    document.getElementById("skill-name-modal-close"),
  skillNameCancel:   document.getElementById("skill-name-modal-cancel"),
  skillNameStart:    document.getElementById("skill-name-modal-start"),
  skillNameInput:    document.getElementById("skill-name-input"),
  skillNameError:    document.getElementById("skill-name-modal-error"),
};

let token = localStorage.getItem(TOKEN_KEY) || "";
// `activeSessionId` is a compatibility shim: it mirrors the FOCUSED panel's
// session. Global actions (sidebar, modals, slash commands) act on the focused
// pane through it. Per-session display writes are routed to the right pane(s)
// via panelsForSession() regardless of focus, so background panes update too.
let activeSessionId = null;
let sendOnEnter = true;
const ctxBrowserSelected = new Map(); // path → {name, path, size}

// ─── Panels (split-screen) ───────────────────────────────────────────────────
// The chat area is a horizontal row of one-or-more independent panes. Each pane
// owns a cloned copy of the chat UI (transcript + composer + context ring + …)
// and is bound to at most one session. A session can be shown in at most one
// pane (its transcript DOM is a single node — see getContainer). `panels` is
// ordered left→right; `focusedPanelId` is the pane that sidebar clicks and the
// shared menus/modals target.

let panels = [];
let focusedPanelId = null;
let panelSeq = 0;
const PANE_MIN_W = 360;       // px; minimum width of a pane
const PANE_DIVIDER_W = 6;     // px; width of a draggable divider
const LAYOUT_KEY = "agent_toolkit_layout";

// Pending ask-user widgets for sessions not currently shown in any pane, keyed
// by sessionId → [question objects]. Flushed into a pane when the session is
// bound to it (bindSessionToPanel).
const queuedAskWidgets = new Map();

// Per-pane element ids resolved (scoped) from the cloned template. The cloned
// panes intentionally repeat these ids; we always resolve them via
// root.querySelector so duplicates never matter to JS (and #id CSS selectors
// style every pane identically).
const PANE_EL_IDS = {
  transcript: "transcript",
  composerWrap: "composer-wrap", composer: "composer", prompt: "prompt",
  editModeBtn: "edit-mode-btn", slashBtn: "slash-btn", slashMenu: "slash-menu",
  send: "send", cancel: "cancel", status: "status",
  ctxRingWrap: "ctx-ring-wrap", ctxRingSvg: "ctx-ring-svg", permModeBtn: "perm-mode-btn",
  ctxPopup: "ctx-popup", ctxPopUsed: "ctx-pop-used", ctxPopMax: "ctx-pop-max",
  ctxPopPct: "ctx-pop-pct", ctxPopBudget: "ctx-pop-budget", ctxPopAgents: "ctx-pop-agents",
  ctxCompactBtn: "ctx-compact-btn", composerResize: "composer-resize",
  fileInput: "file-input", attachBtn: "attach-btn", attachMenu: "attach-menu",
  attachComputer: "attach-computer", attachContext: "attach-context",
  attachEditMode: "attach-editmode", attachSlash: "attach-slash",
  attachments: "attachments",
};

function bindPaneEls(root) {
  const e = {};
  for (const k in PANE_EL_IDS) e[k] = root.querySelector("#" + PANE_EL_IDS[k]);
  e.promptHighlight = root.querySelector(".prompt-highlight");
  e.ctxRingFill = root.querySelector(".ctx-ring-fill");
  e.replyNav    = root.querySelector(".reply-nav-btn");
  e.askSlot     = root.querySelector("#ask-user-slot");
  e.editorWrap  = root.querySelector(".pane-editor");
  e.editorHost  = root.querySelector(".pane-editor-host");
  e.editorPath  = root.querySelector(".pane-editor-path");
  e.editorSave  = root.querySelector(".pane-editor-save");
  e.editorStale = root.querySelector(".pane-editor-stale");
  e.editorReload = root.querySelector(".pane-editor-reload");
  e.terminalWrap = root.querySelector(".pane-terminal");
  e.ptr         = root.querySelector(".ptr-indicator");
  e.termBtn     = root.querySelector(".pane-term-btn");
  e.toolbar     = root.querySelector(".pane-toolbar");
  e.splitBtn    = root.querySelector(".pane-split-btn");
  e.closeBtn    = root.querySelector(".pane-close-btn");
  e.tabbar      = root.querySelector(".pane-tabbar");
  e.tabs        = root.querySelector(".pane-tabs");
  e.newTabBtn   = root.querySelector(".pane-newtab-btn");
  e.menuBtn     = root.querySelector(".pane-menu-btn");
  e.picker      = root.querySelector(".pane-picker");
  e.pickerSquad = root.querySelector(".pane-picker-squad");
  e.pickerSquadToggle = root.querySelector(".pane-picker-squad-toggle");
  e.pickerSquadName   = root.querySelector(".pane-picker-squad-name");
  e.pickerSquadMenu   = root.querySelector(".pane-picker-squad-menu");
  e.pickerPerm = root.querySelector(".pane-picker-perm-select");
  e.pickerCollection       = root.querySelector(".pane-picker-collection:not(.pane-picker-perm)");
  e.pickerCollectionToggle = root.querySelector(".pane-picker-collection-toggle");
  e.pickerCollectionName   = root.querySelector(".pane-picker-collection-name");
  e.pickerCollectionGlyph  = root.querySelector(".pane-picker-collection-glyph");
  e.pickerCollectionMenu   = root.querySelector(".pane-picker-collection-menu");
  e.pickerDir   = root.querySelector(".pane-picker-dir");
  e.searchForm  = root.querySelector(".pane-search");
  e.searchInput = root.querySelector(".pane-search-input");
  e.searchAsk   = root.querySelector(".pane-search-ask");
  e.searchNote  = root.querySelector(".pane-search-note");
  e.searchList  = root.querySelector(".pane-search-results");
  return e;
}

// panelsForSession returns panes where `id` is the ACTIVE (visible) tab — used
// to update visible pane chrome (status, ctx ring, ask widget, scroll).
function panelsForSession(id) { return id ? panels.filter(p => p.sessionId === id) : []; }
// panelsWithTab returns panes that hold `id` as a tab at all (active or in the
// background) — used for "is it open anywhere" checks: push subscriptions,
// sidebar highlight, dedupe-on-open, and delete/archive cleanup.
function panelsWithTab(id) { return id ? panels.filter(p => p.tabs.includes(id)) : []; }

// Draft tabs are pending "New Chat" tabs with no session yet. They live in
// panel.tabs as synthetic keys so several can coexist in one pane.
let draftSeq = 0;
function isDraft(key) { return typeof key === "string" && key.startsWith("draft#"); }
function newDraftKey() { return "draft#" + (++draftSeq); }
function getPanel(pid) { return panels.find(p => p.id === pid) || null; }
function focusedPanel() { return getPanel(focusedPanelId) || panels[0] || null; }
function fp() { return focusedPanel(); }

// createPanel clones the template and registers a panel object (not yet
// inserted into the DOM — see rebuildChatDOM / layoutWidths).
function createPanel(sessionId) {
  const frag = els.paneTpl.content.cloneNode(true);
  // Translate the cloned pane's static strings (data-i18n*) before it mounts.
  if (window.I18N) I18N.translateDom(frag);
  const root = frag.querySelector(".chat-pane");
  const id = "p" + (panelSeq++);
  root.dataset.panelId = id;
  const panel = {
    // `tabs` is the ordered list of tab keys open in this pane — each key is
    // either a real sessionId or a synthetic draft key ("draft#N", a pending
    // "New Chat" tab with no session yet). `activeTab` is the visible tab key;
    // `sessionId` mirrors it but is null while a draft tab is active (kept for
    // the many call sites that read the active session directly).
    id, sessionId: sessionId || null, activeTab: sessionId || null,
    tabs: sessionId ? [sessionId] : [], root,
    els: bindPaneEls(root),
    width: 0, _stick: true, _scrollPending: false,
  };
  panels.push(panel);
  attachPaneHandlers(panel);
  renderPaneTabs(panel);
  return panel;
}

// mountInPanel swaps a session's transcript container into the pane (or clears
// it when sessionId is null).
function mountInPanel(panel, sessionId) {
  const t = panel.els.transcript;
  const next = sessionId ? getContainer(sessionId) : null;
  if (next && t.contains(next)) return;
  if (t.firstChild) teardownAppCardsIn(t, "hidden"); // best effort: the frames go now
  while (t.firstChild) t.removeChild(t.firstChild);
  if (next) t.appendChild(next);
  // Pull the session's /goal state so the chip reflects an active goal (e.g.
  // after a restart, or when first opening the session in this browser).
  if (sessionId && !sessionGoals.has(sessionId)) refreshGoal(sessionId);
  if (sessionId && !sessionSkills.has(sessionId)) refreshSkills(sessionId);
  if (sessionId && !sessionPermMode.has(sessionId)) refreshPermMode(sessionId);
}

function setFocusedPanel(pid) {
  focusedPanelId = pid;
  for (const p of panels) p.root.classList.toggle("is-focused", p.id === pid);
  const p = getPanel(pid);
  activeSessionId = p ? p.sessionId : null;
  if (AgentDebug.enabled) { AgentDebug.activeSession = activeSessionId; AgentDebug._paint(); }
  refreshSidebarActive();
  // The rail + middle list name the chat we just focused (fire-and-forget; a
  // draft/editor tab has no session, so the helper no-ops).
  revealSessionInTree(activeSessionId);
  refreshFoldersPanel();
  if (window.EnvPanel) EnvPanel.setSession(activeSessionId);
  // A "New Chat" draft has no environment to show: hide the panel while one is
  // focused (env-panel.css), giving its column back to the chat.
  const onDraft = !!(p && isDraft(p.activeTab));
  if (document.body.classList.contains("env-draft") !== onDraft) {
    document.body.classList.toggle("env-draft", onDraft);
    layoutWidths();
  }
  syncTermDock();
  syncFileDock();
  saveLayout();
}

// refreshSidebarActive highlights every session currently shown in any pane,
// and marks the focused pane's session distinctly (`.active-focused`) so the
// chat the user is actually working in stands out from those open in other
// panes.
// sessionRows lists the session rows of the sidebar: the collection tree's and
// the Pinned section's (`extra` narrows the selector, e.g. `[data-id="x"]`).
function sessionRows(extra = "") {
  const out = [];
  if (els.pinnedList) out.push(...els.pinnedList.querySelectorAll(`li[data-id]${extra}`));
  if (els.tree) out.push(...els.tree.querySelectorAll(`li[data-id]${extra}`));
  return out;
}

function refreshSidebarActive() {
  if (!els.tree) return;
  const shown = new Set(panels.flatMap(p => p.tabs));
  const focusedId = (focusedPanel() || {}).sessionId || null;
  for (const li of sessionRows()) {
    const id = li.dataset.id;
    li.classList.toggle("active", shown.has(id));
    li.classList.toggle("active-focused", !!focusedId && id === focusedId);
  }
}

// ─── Pane layout (widths + dividers) ──────────────────────────────────────────

function applyPaneWidths() {
  for (const p of panels) p.root.style.flex = `0 0 ${Math.round(p.width)}px`;
}

// layoutWidths normalizes the stored per-pane widths to fill the chat area,
// keeping each at least paneMinW, then writes them to the DOM.
function layoutWidths() {
  if (!panels.length) return;
  const total = els.chat.clientWidth || (panels.length * PANE_MIN_W);
  const dividers = Math.max(0, panels.length - 1) * PANE_DIVIDER_W;
  const mins = new Map(panels.map((p) => [p, paneMinW(p)]));
  const avail = Math.max(panels.reduce((s, p) => s + mins.get(p), 0), total - dividers);
  const share = new Map(panels.map((p) => [p, p.width > 0 ? p.width : avail / panels.length]));
  // A pane that would fall under its minimum is pinned to it and the others
  // share what is left, in proportion to their stored widths — so the row
  // still adds up to the chat width instead of overflowing it.
  const pinned = new Set();
  for (;;) {
    const free = panels.filter((p) => !pinned.has(p));
    const room = avail - [...pinned].reduce((s, p) => s + mins.get(p), 0);
    const sum = free.reduce((s, p) => s + share.get(p), 0);
    const under = free.filter((p) => share.get(p) * room / sum < mins.get(p));
    if (under.length && under.length < free.length) { for (const p of under) pinned.add(p); continue; }
    for (const p of free) p.width = Math.max(mins.get(p), share.get(p) * room / sum);
    for (const p of pinned) p.width = mins.get(p);
    break;
  }
  applyPaneWidths();
}

// paneMinW is a pane's minimum width: the pane hosting the open environment
// panel or terminal dock (placeEnvPanel) needs room for it on top of the chat.
function paneMinW(p) {
  if (!p.root.classList.contains("env-host")) return PANE_MIN_W;
  // The file preview needs no reservation: its width is capped at a share of
  // the pane (file-preview.css), so the chat always keeps the rest.
  if (fileShown()) return PANE_MIN_W;
  const side = termShown() ? termDockNode()
    : document.body.classList.contains("env-open") ? envPanelNode() : null;
  return PANE_MIN_W + (side ? side.offsetWidth : 0);
}

// placeEnvPanel docks the environment panel — and the terminal dock — in the
// rightmost pane, under its tab bar (see env-panel.css), so they read as part of
// the chat page. It stays
// put when focus moves between panes — it follows the focused session, not
// the focused pane. Small screens keep it in <body>: there it is a fixed
// drawer, and only the focused pane is shown, so a panel living in another
// pane would be hidden with it.
//
// The element is held by reference, not looked up by id: rebuildChatDOM
// detaches every pane first, and closing the host pane takes the panel out
// of the document with it until it is docked again here.
let envPanelEl = null;
function envPanelNode() { return envPanelEl || (envPanelEl = document.getElementById("env-panel")); }
function placeEnvPanel() {
  const env = envPanelNode();
  if (!env) return;
  const host = window.matchMedia("(max-width: 820px)").matches ? null : panels[panels.length - 1];
  for (const p of panels) p.root.classList.toggle("env-host", p === host);
  const parent = host ? host.root : document.body;
  // The terminal dock shares the right column (it replaces the panel while
  // shown), so it moves with it.
  for (const el of [env, termDockNode(), fileDockNode()]) {
    if (el && el.parentElement !== parent) parent.appendChild(el);
  }
}

// rebuildChatDOM re-lays the #chat row as pane / divider / pane / divider / …
function rebuildChatDOM() {
  for (const el of [...els.chat.querySelectorAll(":scope > .chat-pane, :scope > .pane-divider")]) {
    el.remove();
  }
  panels.forEach((p, i) => {
    if (i > 0) els.chat.appendChild(makeDivider(panels[i - 1], p));
    els.chat.appendChild(p.root);
  });
  els.chat.classList.toggle("solo", panels.length <= 1);
  placeEnvPanel();
  layoutWidths();
}

function makeDivider(left, right) {
  const d = document.createElement("div");
  d.className = "pane-divider";
  d.setAttribute("aria-hidden", "true");
  d.addEventListener("mousedown", (e) => {
    paneDividerDrag = {
      left, right, startX: e.clientX,
      startLeftW: left.width, startRightW: right.width,
    };
    d.classList.add("is-dragging");
    document.body.classList.add("resizing");
    document.body.style.userSelect = "none";
    e.preventDefault();
  });
  return d;
}

let paneDividerDrag = null;

// ─── Split / close ─────────────────────────────────────────────────────────

function splitPanel(after) {
  // Side-by-side panes need horizontal room a phone doesn't have; responsive.css
  // hides the split button and shows only the focused pane there.
  if (isMobileLayout()) return;
  // The new pane takes half of `after`'s width.
  const half = Math.max(PANE_MIN_W, (after.width || els.chat.clientWidth / panels.length) / 2);
  const np = createPanel(null);
  // Insert np right after `after` in the ordering.
  const idx = panels.indexOf(np); // np is at the end after createPanel
  panels.splice(idx, 1);
  const afterIdx = panels.indexOf(after);
  panels.splice(afterIdx + 1, 0, np);
  after.width = half;
  np.width = half;
  rebuildChatDOM();
  setFocusedPanel(np.id);
  newDraftTab(np); // a new pane starts with an empty "New Chat" tab
  saveLayout();
}

function closePanel(panel) {
  if (panels.length <= 1) return; // never close the last pane
  const idx = panels.indexOf(panel);
  const tabIds = panel.tabs.slice();
  panels.splice(idx, 1);
  if (focusedPanelId === panel.id) {
    const neighbor = panels[Math.min(idx, panels.length - 1)];
    focusedPanelId = neighbor ? neighbor.id : null;
  }
  // Each tab's transcript DOM stays cached in sessionContainers (no loss); drop
  // the push subscription of any session tab not still open in another pane, and
  // free any editor-tab models this pane owned.
  for (const k of tabIds) {
    if (isEditorTab(k)) { if (panelsWithTab(k).length === 0) disposeEditor(editorPathOf(k)); }
    else releaseSessionIfUnviewed(k);
  }
  if (panel._editor) { panel._editor.dispose(); panel._editor = null; }
  if (panel._composerRO) { panel._composerRO.disconnect(); panel._composerRO = null; }
  teardownAppCardsIn(panel.els.transcript, "hidden");
  rebuildChatDOM();
  setFocusedPanel(focusedPanelId);
  saveLayout();
}

// releaseSessionIfUnviewed drops a session's push subscription once no pane
// holds it as a tab anymore (and it isn't actively streaming).
function releaseSessionIfUnviewed(sessionId) {
  if (!sessionId) return;
  if (panelsWithTab(sessionId).length === 0 && !sessionSending.has(sessionId)) {
    unsubscribeSessionEvents(sessionId);
  }
}

// ─── Empty-pane session picker ────────────────────────────────────────────────

function showPanePicker(panel) {
  renderPanePicker(panel);
  if (panel.els.picker) panel.els.picker.hidden = false;
}
function hidePanePicker(panel) {
  if (panel.els.picker) panel.els.picker.hidden = true;
}

// ─── Search past sessions (in the empty-pane picker) ──────────────────────────
//
// Two searches, one box, and the difference is deliberate:
//
//   - TYPING runs the cheap search (GET /api/search/sessions): the semantic index
//     when the server has an embedder, a direct scan of the conversation files
//     when it doesn't. No model, no cost, results as you type.
//   - ENTER (or the Ask button) means "the list I can see is not good enough".
//     That hands the query to the session_search AGENT, which rephrases it,
//     re-searches, opens the candidates to verify them, and reports back only the
//     sessions it could actually confirm — each with its reason. Its report_sessions
//     tool call IS the result list rendered here.
//
// The agent runs in a hidden session pinned to the leaderless "Session Search"
// squad, so the query reaches session_search directly with no leader in between.

const SEARCH_SESSION_KEY = "agent_toolkit_search_session";
// Must match SessionSearchSquad in server/session_search.go. Hidden squad: it is
// deliberately absent from the squad picker and from the router's catalogue.
const SEARCH_SQUAD = "session search";
const SEARCH_DEBOUNCE_MS = 180;

// Publish the cached hidden-session id at boot so subscribeGlobalEvents skips its
// events from the very first frame, not only after the first search.
if (localStorage.getItem(SEARCH_SESSION_KEY)) {
  window.__omnisSearchSessionId = localStorage.getItem(SEARCH_SESSION_KEY);
}

// One index refresh per page load: the first keystroke asks the server to pick up
// sessions that are still too fresh for the idle indexer to have reached.
let searchIndexRefreshed = false;
function kickSearchIndexRefresh() {
  if (searchIndexRefreshed) return;
  searchIndexRefreshed = true;
  apiFetch("/api/search/sessions/refresh", { method: "POST" }).catch(() => {});
}

function paneSearchState(panel) {
  if (!panel._search) {
    panel._search = {
      seq: 0, timer: null, busy: false,
      abort: null,      // AbortController for the in-flight agent stream
      sid: "",          // the hidden search session the agent runs in (to cancel it)
      cancelled: false, // set by the Stop button, so the AbortError isn't read as a failure
    };
  }
  return panel._search;
}

// clearPaneSearch empties the picker's search results.
function clearPaneSearch(panel) {
  const pe = panel.els;
  const st = paneSearchState(panel);
  st.seq++; // invalidate any in-flight response
  clearTimeout(st.timer);
  if (pe.searchList) { pe.searchList.hidden = true; pe.searchList.innerHTML = ""; }
  if (pe.searchNote) { pe.searchNote.hidden = true; pe.searchNote.textContent = ""; }
}

// setSearchNote writes the one-line status under the box. `spinner` prepends the
// live spinner — the agent search runs for tens of seconds, and this line is
// where the user is looking, so a static "Searching…" reads as a hung UI.
// textContent (never innerHTML) keeps the agent's own reply text inert.
function setSearchNote(panel, text, kind, spinner) {
  const el = panel.els.searchNote;
  if (!el) return;
  el.textContent = text || "";
  if (text && spinner) {
    const sp = document.createElement("span");
    sp.className = "pane-search-spinner";
    sp.setAttribute("aria-hidden", "true");
    el.prepend(sp);
  }
  el.hidden = !text;
  el.classList.toggle("is-warn", kind === "warn");
  el.classList.toggle("is-agent", kind === "agent");
}

// searchDate renders a hit's timestamp the way the session list does: the user is
// recognising a conversation, and "when" is most of how they do it.
function searchDate(iso) {
  if (!iso) return "";
  try {
    const d = new Date(iso);
    const days = (Date.now() - d.getTime()) / 86400000;
    if (days < 1) return d.toLocaleTimeString(I18N.locale, { hour: "2-digit", minute: "2-digit" });
    if (days < 365) return d.toLocaleDateString(I18N.locale, { day: "numeric", month: "short" });
    return d.toLocaleDateString(I18N.locale, { month: "short", year: "numeric" });
  } catch (_) { return ""; }
}

// highlightTerms marks the query's words inside a snippet. Escapes first, then
// wraps — never the other way round.
function highlightTerms(text, query) {
  const safe = escHtml(text || "");
  const terms = (query || "").toLowerCase().split(/\s+/).filter(t => t.length > 1);
  if (!terms.length) return safe;
  const rx = new RegExp("(" + terms.map(t => t.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")).join("|") + ")", "gi");
  return safe.replace(rx, "<mark>$1</mark>");
}

// sessionMetaById reads the sidebar payload we already hold, so an agent result
// (which carries only a session id and a reason) still renders with its title and
// date without another round-trip.
function sessionMetaById(id) {
  return sessionMeta.get(id) || null;
}

function renderSearchResults(panel, results, opts = {}) {
  const pe = panel.els;
  if (!pe.searchList) return;
  const { query = "", agent = false } = opts;

  pe.searchList.innerHTML = "";
  pe.searchList.hidden = false;

  if (!results.length) {
    const empty = document.createElement("li");
    empty.className = "pane-picker-empty";
    empty.textContent = agent ? tr("search.agentNone") : tr("search.none");
    pe.searchList.appendChild(empty);
    return;
  }

  for (const r of results) {
    const meta = sessionMetaById(r.session_id);
    const title = r.title || (meta && meta.title) || r.session_id;
    const when = r.at || (meta && meta.last_used_at) || "";
    const archived = r.archived != null ? r.archived : !!(meta && meta.archived);

    const li = document.createElement("li");
    li.className = "pane-search-item" + (agent ? " is-agent" : "");

    const head = document.createElement("div");
    head.className = "pane-search-head";
    const t = document.createElement("span");
    t.className = "pane-search-title";
    t.textContent = title;
    head.appendChild(t);
    if (archived) {
      const badge = document.createElement("span");
      badge.className = "pane-search-badge";
      badge.textContent = tr("search.archived");
      head.appendChild(badge);
    }
    const d = document.createElement("span");
    d.className = "pane-search-date";
    d.textContent = searchDate(when);
    head.appendChild(d);
    li.appendChild(head);

    // The agent's reason is better evidence than a raw snippet — it says WHY this
    // session answers the question — so it replaces the snippet when present.
    if (agent && r.reason) {
      const reason = document.createElement("div");
      reason.className = "pane-search-reason";
      reason.textContent = r.reason;
      li.appendChild(reason);
    } else if (r.snippet) {
      const snip = document.createElement("div");
      snip.className = "pane-search-snippet";
      snip.innerHTML = highlightTerms(r.snippet, query);
      li.appendChild(snip);
    }

    li.addEventListener("click", () => openSearchResult(panel, r));
    pe.searchList.appendChild(li);
  }
}

// openSearchResult opens the session and jumps to the turn that matched — the
// point of the search is to land back IN the conversation, not merely next to it.
function openSearchResult(panel, r) {
  const id = r.session_id;
  if (!id) return;
  const existing = panelsWithTab(id)[0];
  if (existing && existing !== panel) {
    setFocusedPanel(existing.id);
    activateTab(existing, id);
  } else {
    bindSessionToPanel(panel, id);
  }
  if (Number.isInteger(r.turn_index) && r.turn_index >= 0) scrollToTurn(id, r.turn_index);
}

// scrollToTurn waits for the transcript to render (opening a session loads its
// history asynchronously), then scrolls the matching turn into view and flashes
// it. Gives up quietly rather than scrolling to the wrong place.
function scrollToTurn(sessionId, turnIndex, tries = 0) {
  const cont = getContainer(sessionId);
  const row = cont && cont.querySelector(`[data-turn-index="${turnIndex}"]`);
  if (!row) {
    if (tries < 25) setTimeout(() => scrollToTurn(sessionId, turnIndex, tries + 1), 120);
    return;
  }
  row.scrollIntoView({ block: "center", behavior: "smooth" });
  row.classList.add("turn-flash");
  setTimeout(() => row.classList.remove("turn-flash"), 1800);
}

// runLiveSearch — the as-you-type path. Last keystroke wins (stale responses are
// dropped by sequence number).
async function runLiveSearch(panel, query) {
  const st = paneSearchState(panel);
  const seq = ++st.seq;
  try {
    const res = await apiFetch(`/api/search/sessions?q=${encodeURIComponent(query)}&k=8`);
    if (!res.ok) throw new Error(String(res.status));
    const j = await res.json();
    if (seq !== st.seq) return; // a newer keystroke already answered
    const results = j.results || [];
    renderSearchResults(panel, results, { query });

    // Be honest about how the search was answered: a scan with no embedder is
    // literal (and slow on a big history), and a cold index is about to warm up.
    const bits = [];
    if (j.warning === "no_embedder") bits.push(tr("search.noEmbedder"));
    else if (j.warning === "indexing") bits.push(tr("search.indexing"));
    bits.push(results.length ? trN("search.count", results.length) : tr("search.none"));
    bits.push(tr("search.askHint"));
    setSearchNote(panel, bits.join(" · "), j.warning === "no_embedder" ? "warn" : "");
  } catch (_) {
    if (seq !== st.seq) return;
    setSearchNote(panel, tr("search.failed"), "warn");
  }
}

// ensureSearchSession returns the hidden session the search agent runs in,
// creating it on first use. One per browser profile, reused across searches.
async function ensureSearchSession() {
  const cached = localStorage.getItem(SEARCH_SESSION_KEY);
  if (cached) { window.__omnisSearchSessionId = cached; return cached; }
  const res = await apiFetch("/api/sessions", {
    method: "POST",
    body: JSON.stringify({ squad: SEARCH_SQUAD, hidden: true, title: "Session search" }),
  });
  if (!res.ok) throw new Error("cannot create the search session");
  const j = await res.json();
  localStorage.setItem(SEARCH_SESSION_KEY, j.session_id);
  window.__omnisSearchSessionId = j.session_id;
  return j.session_id;
}

// runAgentSearch — the Enter path. Every search is INDEPENDENT: the turn carries
// `reset_context`, so the server clears the hidden session's history and the
// model's context (under the run guard) before running it.
//
// This must not be done as a separate POST /rewind before the turn: that call is
// tryAcquire-and-409-if-busy while a turn QUEUES on the same guard, so a reset
// racing an in-flight turn was silently dropped and the search ran on the
// previous search's context. The agent then answered "you already asked me that,
// I already found it" and never called report_sessions again — and since the
// result list is built from that call, the user saw "found nothing" for a query
// the agent had in fact answered correctly.
async function runAgentSearch(panel) {
  const pe = panel.els;
  const st = paneSearchState(panel);

  // While a search is running the button IS the Stop button, so a second
  // activation (click or Enter) cancels rather than queueing another turn.
  if (st.busy) { cancelAgentSearch(panel); return; }

  const query = (pe.searchInput.value || "").trim();
  if (!query) return;

  const ac = new AbortController();
  st.busy = true;
  st.cancelled = false;
  st.abort = ac;
  // Claim the sequence: any in-flight live search must not overwrite the agent's
  // results, and if the box is cleared (or retyped) while we run, `mySeq` goes
  // stale and we write nothing back over what replaced us.
  const mySeq = ++st.seq;
  const stale = () => mySeq !== st.seq;
  setSearchBusy(panel, true);
  setSearchNote(panel, tr("search.agentWorking"), "agent", true /*spinner*/);

  try {
    let sid = await ensureSearchSession();
    st.sid = sid;
    let res = await sendSearchTurn(sid, query, ac.signal);
    if (res.status === 404) {
      // The hidden session was deleted (a cleaned home dir, another browser).
      localStorage.removeItem(SEARCH_SESSION_KEY);
      sid = await ensureSearchSession();
      st.sid = sid;
      res = await sendSearchTurn(sid, query, ac.signal);
    }
    if (!res.ok) throw new Error(String(res.status));

    let reported = null; // null = the agent never reported; [] = it found nothing
    let reply = "";
    let done = false;
    for await (const { event, data } of parseSSE(res)) {
      if (event === "tool_call" && data.name === "report_sessions") {
        const list = (data.args && data.args.sessions) || [];
        reported = list.filter(s => s && s.session_id);
      } else if (event === "token") {
        reply += data.text || "";
      } else if (event === "message") {
        if (data.text) reply = data.text;
      } else if (event === "reload") {
        // The server can't replay this turn's frames (its buffer was trimmed).
        // The agent is still running and will answer — we just can't see it. Say
        // so; do NOT fall through to "found nothing", which would report a
        // failure to watch as a failure to find.
        break;
      } else if (event === "error") {
        throw new Error(data.error || "search failed");
      } else if (event === "done") {
        done = true;
        break;
      }
    }

    if (stale()) return;
    if (reported) {
      renderSearchResults(panel, reported, { query, agent: true });
      setSearchNote(panel, reply.trim() || tr("search.agentDone"), "agent");
    } else if (st.cancelled) {
      setSearchNote(panel, tr("search.agentStopped"), "");
    } else if (!done) {
      // The stream ended without the agent finishing. We know nothing about what
      // it found, so claim nothing: keep the live results on screen.
      setSearchNote(panel, tr("search.agentFailed"), "warn");
    } else {
      // The agent finished and chose not to report any session. Keep whatever the
      // live search found and show what it said, rather than blanking the list.
      setSearchNote(panel, reply.trim() || tr("search.agentNone"), "agent");
    }
  } catch (e) {
    // Aborting the stream is how Stop works — it is not a failure.
    if (stale()) { /* superseded: whatever replaced us owns the box now */ }
    else if (st.cancelled || e.name === "AbortError") setSearchNote(panel, tr("search.agentStopped"), "");
    else setSearchNote(panel, tr("search.agentFailed"), "warn");
  } finally {
    st.busy = false;
    st.abort = null;
    setSearchBusy(panel, false);
  }
}

// cancelAgentSearch stops the running search: it aborts the server-side run (the
// same endpoint the chat Stop button uses — the turn outlives its HTTP request by
// design, so merely dropping the stream would leave the agent working) and then
// detaches this client's stream.
function cancelAgentSearch(panel) {
  const st = paneSearchState(panel);
  if (!st.busy) return;
  st.cancelled = true;
  if (st.sid) apiFetch(`/api/sessions/${st.sid}/cancel`, { method: "POST" }).catch(() => {});
  if (st.abort) st.abort.abort();
}

// setSearchBusy flips the Ask button into its Stop state. The button stays
// enabled — cancelling is exactly what we want the user to be able to click.
function setSearchBusy(panel, busy) {
  const btn = panel.els.searchAsk;
  if (!btn) return;
  btn.classList.toggle("is-busy", busy);
  btn.setAttribute("data-tip", tr(busy ? "search.stopTip" : "search.askTip"));
}

// sendSearchTurn posts the query as a stateless turn (see reset_context).
async function sendSearchTurn(sid, query, signal) {
  return apiFetch(`/api/sessions/${sid}/messages`, {
    method: "POST",
    signal,
    body: JSON.stringify({ prompt: query, client_id: CLIENT_ID, reset_context: true }),
  });
}

function wirePaneSearch(panel) {
  const pe = panel.els;
  if (!pe.searchForm || !pe.searchInput) return;

  pe.searchInput.addEventListener("input", () => {
    const st = paneSearchState(panel);
    const query = pe.searchInput.value.trim();
    clearTimeout(st.timer);
    if (!query) { clearPaneSearch(panel); return; }
    kickSearchIndexRefresh();
    st.timer = setTimeout(() => runLiveSearch(panel, query), SEARCH_DEBOUNCE_MS);
  });

  pe.searchInput.addEventListener("keydown", (e) => {
    if (e.key === "Escape") {
      e.stopPropagation();
      cancelAgentSearch(panel); // Escape abandons the search, agent run included
      pe.searchInput.value = "";
      clearPaneSearch(panel);
    }
  });

  // Enter (form submit) and the Ask button both escalate to the agent.
  pe.searchForm.addEventListener("submit", (e) => {
    e.preventDefault();
    runAgentSearch(panel);
  });
}

function renderPanePicker(panel) {
  renderPickerSquad(panel);
  renderPickerCollection(panel);
  renderPickerPerm(panel);
  // A draft opened from Files → "Open Chat here" starts in that folder.
  const dir = isDraft(panel.activeTab) ? draftDirs.get(panel.activeTab) : "";
  if (panel.els.pickerDir) {
    panel.els.pickerDir.hidden = !dir;
    panel.els.pickerDir.textContent = dir ? tr("picker.dir", { dir }) : "";
  }
}

// Populate the empty-pane squad selector from the loaded squads. Mirrors the
// sidebar squad menu (custom dropdown of .squad-menu-item buttons, so each item
// carries a themed `data-tip` tooltip): hidden entirely when only the default
// squad exists, and defaulted to the globally-selected squad so it matches the
// New Chat button. The per-pane choice lives on `panel._pickerSquad`.
function renderPickerSquad(panel) {
  const wrap = panel.els.pickerSquad;
  const menu = panel.els.pickerSquadMenu;
  if (!wrap || !menu) return;
  if (availableSquads.length <= 1) {
    wrap.hidden = true;
    panel._pickerSquad = null;
    return;
  }
  wrap.hidden = false;
  // Keep a prior valid choice; otherwise fall back to the global selection.
  if (!availableSquads.some(s => s.name === panel._pickerSquad)) {
    panel._pickerSquad = currentSquadChoice();
  }
  menu.innerHTML = "";
  for (const sq of availableSquads) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "squad-menu-item" + (sq.name === panel._pickerSquad ? " selected" : "");
    btn.dataset.squad = sq.name;
    btn.setAttribute("role", "menuitem");
    btn.setAttribute("data-tip", sq.description || `${sq.leader} + ${(sq.members || []).join(", ")}`);
    btn.innerHTML = squadIconSVG();
    const label = document.createElement("span");
    label.className = "squad-menu-label";
    label.textContent = sq.name;
    btn.appendChild(label);
    btn.addEventListener("click", (e) => {
      e.stopPropagation();
      panel._pickerSquad = sq.name;
      panel._pickerSquadPicked = true; // a collection's default squad no longer overrides it
      closePickerSquadMenu(panel);
      renderPickerSquad(panel);
    });
    menu.appendChild(btn);
  }
  if (panel.els.pickerSquadName) panel.els.pickerSquadName.textContent = panel._pickerSquad;
}

// resetPickerSquad puts a pane's draft Squad selector back on the default squad,
// or on `squad` when a new draft is opened for a given squad (the sidebar New
// Chat chevron). A squad set this way counts as picked, so a collection's
// default squad does not replace it. The collection selector is re-read too,
// so the next render applies that collection's default squad again.
function resetPickerSquad(panel, squad) {
  const valid = squad && availableSquads.some((s) => s.name === squad);
  panel._pickerSquad = valid ? squad : null;
  panel._pickerSquadPicked = !!valid;
  panel._pickerSquadAuto = false;
  panel._pickerCollection = null;
}

function openPickerSquadMenu(panel) {
  const menu = panel.els.pickerSquadMenu;
  const toggle = panel.els.pickerSquadToggle;
  if (!menu || !toggle) return;
  menu.hidden = false;
  toggle.setAttribute("aria-expanded", "true");
}
function closePickerSquadMenu(panel) {
  const menu = panel.els.pickerSquadMenu;
  const toggle = panel.els.pickerSquadToggle;
  if (!menu || !toggle) return;
  menu.hidden = true;
  toggle.setAttribute("aria-expanded", "false");
}

// ─── Draft collection selector ───────────────────────────────────────────────
// A new chat's collection is explicit: a group's ＋ files it directly, every
// other path (sidebar New Chat, a pane's + tab, Files → "Open Chat here") opens
// a draft whose picker carries this selector. It starts on the collection last
// chosen in a draft (DRAFT_COLLECTION_KEY; General the first time). Picking a
// collection whose profile names a default squad shows that squad in the Squad
// selector, unless the user picked a squad on this draft.
const DRAFT_COLLECTION_KEY = "agent_draft_collection";
const draftDirs = new Map(); // draft tab key → folder pinned by "Open Chat here"

function draftDefaultCollection() {
  let stored = "";
  try { stored = localStorage.getItem(DRAFT_COLLECTION_KEY) || ""; } catch {}
  const hit = collectionsData.find((c) => c.name.toLowerCase() === stored.toLowerCase());
  return hit ? hit.name : GENERAL_COLLECTION;
}

// collectionGlyph is a collection's glyph: its Lucide icon when it has one,
// else the folder (General: the star). The icon inherits currentColor, so the
// collection tint applies to both.
function collectionGlyph(c) {
  if (c && c.general) return lucideGlyph("messages-circle");
  if (c && c.icon) return lucideGlyph(c.icon);
  return ICON_FOLDER;
}

// lucideGlyph draws one icon of the vendored Lucide sprite (folder when the
// helper script is missing).
function lucideGlyph(name) {
  if (!window.IconSearch) return ICON_FOLDER;
  return IconSearch.iconSvg(IconSearch.spriteHref(new URL(document.baseURI).pathname, name));
}

// collectionGlyphByName looks a collection up by name (General when unknown).
function collectionGlyphByName(name) {
  const c = collectionsData.find((x) => x.name.toLowerCase() === String(name || "").toLowerCase());
  return collectionGlyph(c || { general: true });
}

// applyCollectionSquad shows the collection's default squad in the draft's Squad
// selector when the user has not picked one on this draft, and puts the usual
// squad back when the next collection has no default.
function applyCollectionSquad(panel, c) {
  if (panel._pickerSquadPicked) return;
  if (c && c.squad && availableSquads.some((s) => s.name === c.squad)) {
    panel._pickerSquad = c.squad;
    panel._pickerSquadAuto = true; // set by the collection, not by the user
    renderPickerSquad(panel);
    return;
  }
  // Switching to a collection without a default undoes the previous one's.
  if (panel._pickerSquadAuto) {
    panel._pickerSquad = currentSquadChoice();
    panel._pickerSquadAuto = false;
    renderPickerSquad(panel);
  }
}

function renderPickerCollection(panel) {
  const pe = panel.els;
  if (!pe.pickerCollection || !pe.pickerCollectionMenu) return;
  const find = (n) => collectionsData.find((c) => c.name.toLowerCase() === String(n || "").toLowerCase());
  if (!panel._pickerCollection || (collectionsData.length && !find(panel._pickerCollection))) {
    panel._pickerCollection = draftDefaultCollection();
    applyCollectionSquad(panel, find(panel._pickerCollection));
  }
  const current = find(panel._pickerCollection) || { name: GENERAL_COLLECTION, general: true };
  pe.pickerCollectionMenu.innerHTML = "";
  for (const c of (collectionsData.length ? collectionsData : [current])) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "squad-menu-item" + (c.name === current.name ? " selected" : "");
    btn.setAttribute("role", "menuitem");
    const accent = collectionAccentVar(c.color);
    if (accent) btn.style.setProperty("--col-accent", accent);
    btn.innerHTML = `<span class="pane-picker-collection-glyph">${collectionGlyph(c)}</span>`;
    const label = document.createElement("span");
    label.className = "squad-menu-label";
    label.textContent = collectionLabel(c.name);
    btn.appendChild(label);
    btn.addEventListener("click", (e) => {
      e.stopPropagation();
      panel._pickerCollection = c.name;
      try { localStorage.setItem(DRAFT_COLLECTION_KEY, c.name); } catch {}
      applyCollectionSquad(panel, c);
      closePickerCollectionMenu(panel);
      renderPickerCollection(panel);
    });
    pe.pickerCollectionMenu.appendChild(btn);
  }
  const accent = collectionAccentVar(current.color);
  if (accent) pe.pickerCollection.style.setProperty("--col-accent", accent);
  else pe.pickerCollection.style.removeProperty("--col-accent");
  pe.pickerCollectionGlyph.innerHTML = collectionGlyph(current);
  pe.pickerCollectionName.textContent = collectionLabel(current.name);
}

function openPickerCollectionMenu(panel) {
  const { pickerCollectionMenu: menu, pickerCollectionToggle: toggle } = panel.els;
  if (!menu || !toggle) return;
  menu.hidden = false;
  toggle.setAttribute("aria-expanded", "true");
}
function closePickerCollectionMenu(panel) {
  const { pickerCollectionMenu: menu, pickerCollectionToggle: toggle } = panel.els;
  if (!menu || !toggle) return;
  menu.hidden = true;
  toggle.setAttribute("aria-expanded", "false");
}

// openNewChatDraft opens a draft tab in the focused pane (creating a pane when
// there is none) — the sidebar New Chat button and Files → "Open Chat here".
function openNewChatDraft(opts = {}) {
  closeNav(); // "New Chat" lives in the drawer; dismiss it so the draft is visible.
  let panel = fp();
  if (!panel) { panel = createPanel(null); rebuildChatDOM(); setFocusedPanel(panel.id); }
  newDraftTab(panel, opts);
  autoGrowPrompt(panel);
  if (panel.els.prompt) panel.els.prompt.focus();
}

// ─── Per-pane event handlers ──────────────────────────────────────────────────

function attachPaneHandlers(panel) {
  const pe = panel.els;

  // Focus tracking: any pointer/focus inside the pane makes it the target of
  // sidebar clicks and shared menus. The environment panel and terminal dock
  // docked in this pane (placeEnvPanel) are not part of it: they show the
  // focused pane's session, so using them must not move the focus.
  const inEnvPanel = (e) => !!(e.target.closest && e.target.closest("#env-panel, #term-dock"));
  panel.root.addEventListener("mousedown", (e) => {
    if (inEnvPanel(e)) return;
    if (focusedPanelId !== panel.id) setFocusedPanel(panel.id);
  }, true);
  panel.root.addEventListener("focusin", (e) => {
    if (inEnvPanel(e)) return;
    if (focusedPanelId !== panel.id) setFocusedPanel(panel.id);
  });

  // Model-connection warning banners (above the composer + above the new-chat
  // picker button). Clicking either opens the fix-connection popup; their
  // visibility is driven by the latest provider-health probe.
  for (const b of panel.root.querySelectorAll(".provider-warn-banner")) {
    b.addEventListener("click", (e) => { e.stopPropagation(); openProviderHealthModal(); });
  }
  applyProviderWarning(panel);

  // Goal chip — clicking it stops the active /goal (the autonomous loop).
  const goalChip = panel.root.querySelector(".goal-chip");
  if (goalChip) goalChip.addEventListener("click", async (e) => {
    e.stopPropagation();
    const sid = panel.sessionId;
    if (!sid) return;
    try { await apiFetch(`/api/sessions/${sid}/goal`, { method: "DELETE" }); } catch (_) {}
    refreshGoal(sid);
  });
  renderGoalChip(panel);

  // Skills dock — folded by default; the head toggles the list.
  const skillsHead = panel.root.querySelector(".skills-dock-head");
  if (skillsHead) skillsHead.addEventListener("click", (e) => {
    e.stopPropagation();
    panel._skillsOpen = !panel._skillsOpen;
    renderSkillsDock(panel);
  });
  renderSkillsDock(panel);

  // Small-screen drawer trigger (hidden on desktop by responsive.css).
  if (pe.menuBtn) pe.menuBtn.addEventListener("click", (e) => { e.stopPropagation(); toggleNav(); });

  wirePullToRefresh(panel);

  // Toolbar: terminal / split / close.
  const envBtn = panel.root.querySelector(".pane-env-btn");
  if (envBtn) {
    envBtn.classList.toggle("active", !!(window.EnvPanel && EnvPanel.isOpen()));
    // While the terminal fills the right column, this brings the panel back.
    envBtn.addEventListener("click", (e) => {
      e.stopPropagation();
      if (fileShown()) { closeFilePreview(); EnvPanel.setOpen(true); }
      else if (termShown()) { hideTermDock(); EnvPanel.setOpen(true); } else EnvPanel.toggle();
    });
  }
  if (pe.termBtn) {
    pe.termBtn.classList.toggle("active", termShown());
    pe.termBtn.addEventListener("click", (e) => { e.stopPropagation(); toggleTermDock(); });
  }
  if (pe.splitBtn) pe.splitBtn.addEventListener("click", (e) => { e.stopPropagation(); splitPanel(panel); });
  if (pe.closeBtn) pe.closeBtn.addEventListener("click", (e) => { e.stopPropagation(); closePanel(panel); });

  // Editor Save button (Monaco editor tabs).
  if (pe.editorSave) pe.editorSave.addEventListener("click", (e) => {
    e.stopPropagation();
    if (isEditorTab(panel.activeTab)) saveEditor(panel, editorPathOf(panel.activeTab));
  });

  // "Reload from disk" on the stale banner — discard unsaved edits and load the
  // agent's on-disk version.
  if (pe.editorReload) pe.editorReload.addEventListener("click", (e) => {
    e.stopPropagation();
    if (isEditorTab(panel.activeTab)) reloadEditorFromDisk(editorPathOf(panel.activeTab));
  });

  // "+" always opens a fresh "New Chat" tab showing the start picker — no
  // session is created until the user clicks "Start a new chat". Several drafts
  // can coexist.
  if (pe.newTabBtn) pe.newTabBtn.addEventListener("click", (e) => { e.stopPropagation(); newDraftTab(panel); });

  // Tab drag-and-drop reordering / cross-pane move (drop zone = the tab bar).
  wireTabDrag(panel);

  // Empty-pane picker. The squad selector (when shown) overrides the global
  // choice for this new chat only.
  if (pe.pickerSquadToggle) {
    pe.pickerSquadToggle.addEventListener("click", (e) => {
      e.stopPropagation();
      if (pe.pickerSquadMenu.hidden) { closePickerCollectionMenu(panel); openPickerSquadMenu(panel); }
      else closePickerSquadMenu(panel);
    });
  }
  if (pe.pickerSquadMenu) pe.pickerSquadMenu.addEventListener("click", (e) => e.stopPropagation());
  if (pe.pickerCollectionToggle) {
    pe.pickerCollectionToggle.addEventListener("click", (e) => {
      e.stopPropagation();
      if (pe.pickerCollectionMenu.hidden) { closePickerSquadMenu(panel); openPickerCollectionMenu(panel); }
      else closePickerCollectionMenu(panel);
    });
  }
  if (pe.pickerCollectionMenu) pe.pickerCollectionMenu.addEventListener("click", (e) => e.stopPropagation());
  wirePaneSearch(panel);

  // Composer submit.
  // The round button is Send / Steer / Stop (setSendButtonMode): in Stop mode a
  // click cancels the running turn instead of submitting.
  pe.composer.addEventListener("submit", (e) => {
    e.preventDefault();
    if (e.submitter === pe.send && pe.send.dataset.mode === "stop") { pe.cancel.click(); return; }
    sendMessage(panel);
  });

  // Attach menu.
  pe.attachBtn.addEventListener("click", (e) => { e.stopPropagation(); pe.attachMenu.toggleAttribute("hidden"); });
  pe.attachMenu.addEventListener("click", (e) => e.stopPropagation());
  pe.attachComputer.addEventListener("click", () => { pe.attachMenu.setAttribute("hidden", ""); pe.fileInput.click(); });
  pe.attachContext.addEventListener("click", () => { pe.attachMenu.setAttribute("hidden", ""); openCtxBrowser(); });
  // The ＋ menu also carries the Enter-mode toggle and the slash-command menu;
  // the hidden #edit-mode-btn / #slash-btn keep the single implementation.
  pe.attachEditMode.addEventListener("click", () => { pe.attachMenu.setAttribute("hidden", ""); pe.editModeBtn.click(); });
  pe.attachSlash.addEventListener("click", () => { pe.attachMenu.setAttribute("hidden", ""); pe.slashBtn.click(); });

  pe.fileInput.addEventListener("change", () => uploadPickedFiles(panel, Array.from(pe.fileInput.files), () => { pe.fileInput.value = ""; }));

  pe.prompt.addEventListener("paste", async (e) => {
    const items = e.clipboardData?.items;
    if (!items) return;
    const imageItems = Array.from(items).filter(it => it.kind === "file" && it.type.startsWith("image/"));
    if (!imageItems.length) return;
    e.preventDefault();
    const files = imageItems.map(it => it.getAsFile()).filter(Boolean);
    uploadPickedFiles(panel, files);
  });

  // Pasting a reference copied from the Folders panel (Ctrl/Cmd+C) inserts it
  // space-padded so it stays a valid "@path" file ref. Only triggers when the
  // clipboard exactly matches the ref we last copied — all other pastes are
  // native.
  pe.prompt.addEventListener("paste", (e) => {
    if (!lastCopiedRef) return;
    const text = (e.clipboardData?.getData("text") || "").trim();
    if (text !== lastCopiedRef) return;
    e.preventDefault();
    insertRefIntoComposer(panel, lastCopiedRef);
  });

  // Drag & drop onto the composer.
  let dragCounter = 0;
  pe.composerWrap.addEventListener("dragenter", (e) => {
    if (!e.dataTransfer?.types.includes("Files")) return;
    e.preventDefault(); dragCounter++; pe.composerWrap.classList.add("drag-over");
  });
  pe.composerWrap.addEventListener("dragover", (e) => {
    if (!e.dataTransfer?.types.includes("Files")) return;
    e.preventDefault(); e.dataTransfer.dropEffect = "copy";
  });
  pe.composerWrap.addEventListener("dragleave", () => {
    dragCounter--; if (dragCounter <= 0) { dragCounter = 0; pe.composerWrap.classList.remove("drag-over"); }
  });
  pe.composerWrap.addEventListener("drop", (e) => {
    e.preventDefault(); dragCounter = 0; pe.composerWrap.classList.remove("drag-over");
    const files = Array.from(e.dataTransfer?.files || []);
    if (files.length) uploadPickedFiles(panel, files);
  });

  // Cancel streaming. The run now outlives the HTTP request, so Stop must do two
  // things: flag the intent (so the aborted fetch isn't mistaken for a network
  // drop and auto-reconnected) and tell the server to actually abort the run.
  pe.cancel.addEventListener("click", () => {
    const sid = panel.sessionId;
    if (!sid) return;
    sessionStopped.add(sid);
    apiFetch(`/api/sessions/${sid}/cancel`, { method: "POST" }).catch(() => {});
    const ctrl = sessionAbortCtrls.get(sid);
    if (ctrl) ctrl.abort();
  });

  // Enter-key mode toggle (a global preference; reflect on all panes).
  pe.editModeBtn.addEventListener("click", () => { sendOnEnter = !sendOnEnter; updateEditModeBtn(); });

  // Prompt keydown (slash-menu nav + send).
  pe.prompt.addEventListener("keydown", (e) => onPromptKeydown(e, panel));
  pe.prompt.addEventListener("input", () => {
    autoGrowPrompt(panel);
    const val = pe.prompt.value;
    const firstLine = val.split("\n")[0];
    const firstWord = firstLine.split(" ")[0];
    if (val.startsWith("/") && !firstLine.includes(" ")) renderSlashMenu(firstWord);
    else if (val.startsWith("!")) renderBangMenu(panel, firstLine);
    else if (atTokenAtCaret(pe.prompt) !== null) renderAtMenu(panel);
    else hideSlashMenu();
  });
  // Keep the "@file" highlight backdrop aligned when the textarea scrolls.
  pe.prompt.addEventListener("scroll", () => syncPromptHighlightScroll(panel));
  // The textarea text is transparent (the backdrop shows it). IME pre-edit text
  // never reaches .value, so make the textarea's own text visible during
  // composition and repaint the backdrop once the character is committed.
  pe.prompt.addEventListener("compositionstart", () => pe.composerWrap.classList.add("ime-composing"));
  pe.prompt.addEventListener("compositionend", () => { pe.composerWrap.classList.remove("ime-composing"); renderPromptHighlight(panel); });

  pe.slashBtn.addEventListener("click", () => {
    if (focusedPanelId !== panel.id) setFocusedPanel(panel.id);
    // Toggle: a second click on the button closes the open menu.
    if (!pe.slashMenu.hasAttribute("hidden")) { hideSlashMenu(); return; }
    if (!pe.prompt.value.startsWith("/")) pe.prompt.value = "/" + pe.prompt.value;
    pe.prompt.focus();
    autoGrowPrompt(panel);
    renderSlashMenu(pe.prompt.value.split("\n")[0].split(" ")[0]);
  });

  // Composer resize handle.
  pe.composerResize.addEventListener("mousedown", (e) => {
    composerDragging   = true;
    composerDragStartY = e.clientY;
    // --composer-h sizes the editor (the textarea), not the whole wrap, so start
    // the drag from the textarea's current height for a 1:1 grab.
    composerDragStartH = pe.prompt.getBoundingClientRect().height;
    pe.composerResize.classList.add("is-dragging");
    document.body.classList.add("resizing-composer");
    document.body.style.userSelect = "none";
    e.preventDefault();
  });

  // Context ring popup.
  pe.permModeBtn.addEventListener("click", (e) => { e.stopPropagation(); openPermModeMenu(panel); });
  pe.ctxRingWrap.addEventListener("click", (e) => {
    e.stopPropagation();
    if (pe.ctxPopup.hasAttribute("hidden")) openCtxPopup(panel);
    else closeCtxPopup(panel);
  });
  pe.ctxCompactBtn.addEventListener("click", (e) => onCompactClick(e, panel));

  // Sticky-bottom autoscroll + the pane's current question (Question card).
  pe.transcript.addEventListener("scroll", () => {
    updateStickOnScroll(panel);
    updatePinnedForScroll(panel);
    scheduleReplyNav(panel);
  });
  // An upward wheel/touch/key gesture releases the pin immediately — before the
  // resulting scroll event lands — so a token rendered in between cannot yank
  // the view back down (see updateStickOnScroll).
  pe.transcript.addEventListener("wheel", (e) => {
    if (e.deltaY < 0) panel._stick = false;
  }, { passive: true });
  pe.transcript.addEventListener("touchmove", () => {
    if (!isAtBottom(pe.transcript, 2)) panel._stick = false;
  }, { passive: true });
  pe.transcript.addEventListener("keydown", (e) => {
    if (["ArrowUp", "PageUp", "Home"].includes(e.key)) panel._stick = false;
  });

  // In-reply jump button (jump between the start and end of a long reply).
  if (pe.replyNav) pe.replyNav.addEventListener("click", () => jumpReplyNav(panel));

  // The composer floats over the transcript, so publish its measured height as
  // --composer-overlay-h on the pane root: #transcript's bottom padding and the
  // ask-user slot's bottom margin track it so content always clears the card.
  // Re-pin to bottom while stuck so a growing composer never hides the last line.
  // The same observer keeps --ask-card-max-h current (see updateAskCardBounds):
  // it must be recomputed whenever the composer or the pane itself changes size.
  if (window.ResizeObserver) {
    const ro = new ResizeObserver(() => {
      const h = pe.composerWrap.offsetHeight || 0;
      panel.root.style.setProperty("--composer-overlay-h", h + "px");
      updateAskCardBounds(panel);
      if (panel._stick) scrollBottom(panel);
      scheduleReplyNav(panel);
    });
    ro.observe(pe.composerWrap);
    ro.observe(panel.root);
    panel._composerRO = ro;
  }
}

// updateAskCardBounds publishes --ask-card-max-h on the pane root: the exact
// pixel height the ask-user card may occupy between the bottom of the top chrome
// (tab bar + the variable-height pinned prompt header) and the top of the
// floating composer. Measuring it — rather than the old fixed `100vh - 170px`
// guess — keeps the whole card (prompt, options AND the Submit/Skip row) visible
// regardless of the pinned prompt's height or a config banner pushing the pane
// down; only in a genuinely short window does the card cap out and scroll its
// prompt internally while the action row stays pinned. The transcript's top edge
// is anchored just below the chrome and the composer's top is anchored to the
// pane bottom, so neither moves when the card appears — no measurement feedback
// loop. A min clamp guards against transient negative values mid-layout.
function updateAskCardBounds(panel) {
  const pe = panel && panel.els;
  if (!pe || !pe.transcript || !pe.composerWrap) return;
  const top = pe.transcript.getBoundingClientRect().top;
  const bottom = pe.composerWrap.getBoundingClientRect().top;
  // The transcript is flex:1 with min-height:0, so it yields all its space to the
  // card — all but its own vertical padding, which is part of its box and can
  // never collapse. Charge that to the chrome, or the cap overshoots by exactly
  // that much and the card's bottom (the Submit/Skip row) is clipped by the slot,
  // which then scrolls it out of reach. Padding doesn't depend on the card's
  // height, so measuring it introduces no feedback loop.
  const cs = getComputedStyle(pe.transcript);
  const pad = (parseFloat(cs.paddingTop) || 0) + (parseFloat(cs.paddingBottom) || 0);
  const avail = Math.max(120, Math.round(bottom - top - 12 - pad));
  if (panel._askMaxH === avail) return;
  panel._askMaxH = avail;
  panel.root.style.setProperty("--ask-card-max-h", avail + "px");
}

// uploadPickedFiles uploads files to a pane's session (creating one if the
// pane is empty), then renders the attachment chips.
async function uploadPickedFiles(panel, files, after) {
  if (after) after();
  if (!files || !files.length) return;
  if (!panel.sessionId) { await newChat(panel); }
  if (!panel.sessionId) return;
  const sessionId = panel.sessionId;
  const form = new FormData();
  for (const f of files) form.append("files", f, f.name || `screenshot-${Date.now()}.png`);
  try {
    const res = await apiFetch(`/api/sessions/${sessionId}/files`, { method: "POST", body: form });
    if (!res.ok) { console.error("upload failed:", await res.text()); return; }
    const data = await res.json();
    for (const f of (data.files || [])) addAttachment(sessionId, f);
    renderAttachmentsUI(sessionId);
  } catch (e) { console.error("upload error:", e); }
}

// onPromptKeydown handles slash-menu navigation and send/newline for a pane.
function onPromptKeydown(e, panel) {
  const pe = panel.els;
  if (!pe.slashMenu.hasAttribute("hidden")) {
    const items = Array.from(pe.slashMenu.querySelectorAll(".slash-menu-item"));
    if (e.key === "ArrowDown") {
      e.preventDefault();
      slashMenuFocusIdx = Math.min(slashMenuFocusIdx + 1, items.length - 1);
      updateSlashMenuFocus();
      return;
    }
    if (e.key === "ArrowUp") {
      e.preventDefault();
      slashMenuFocusIdx = Math.max(slashMenuFocusIdx - 1, -1);
      updateSlashMenuFocus();
      return;
    }
    if (e.key === "Tab") {
      e.preventDefault();
      if (menuMode === "bang" || menuMode === "at") {
        const apply = menuMode === "bang" ? applyBangCompletion : applyAtCompletion;
        if (items.length === 1) apply(panel, items[0].dataset.value);
        else if (items.length > 0) { slashMenuFocusIdx = (slashMenuFocusIdx + 1) % items.length; updateSlashMenuFocus(); }
        return;
      }
      const selectable = items.filter(it => !it.classList.contains("slash-menu-add"));
      if (selectable.length === 1) {
        selectSlashCommand(selectable[0].dataset.value);
      } else if (items.length > 0) {
        slashMenuFocusIdx = (slashMenuFocusIdx + 1) % items.length;
        updateSlashMenuFocus();
      }
      return;
    }
    if (e.key === "Enter" && slashMenuFocusIdx >= 0) {
      e.preventDefault();
      const focused = items[slashMenuFocusIdx];
      if (menuMode === "bang") { applyBangCompletion(panel, focused.dataset.value); return; }
      if (menuMode === "at") { applyAtCompletion(panel, focused.dataset.value); return; }
      if (focused.classList.contains("slash-menu-add")) { hideSlashMenu(); openUserCommandModal(null); }
      else selectSlashCommand(focused.dataset.value);
      return;
    }
    if (e.key === "Escape") { hideSlashMenu(); return; }
  }
  // Tab copies the suggested next message into an empty composer. The menu block
  // above keeps priority (it returns on Tab); any other case keeps Tab's default.
  if (e.key === "Tab" && !e.shiftKey && !e.ctrlKey && !e.altKey && !e.metaKey && !e.isComposing) {
    if (acceptSuggestion(panel)) { e.preventDefault(); return; }
  }
  // Shift+Tab cycles the session's permission mode (the slash/!/@ menu block
  // above has already returned for an open menu).
  if (e.key === "Tab" && e.shiftKey && !e.ctrlKey && !e.altKey && !e.metaKey && !e.isComposing) {
    if (permModeInfo(panel)) { e.preventDefault(); cyclePermMode(panel); return; }
  }
  if (sendOnEnter) {
    if (e.key === "Enter" && !e.ctrlKey && !e.metaKey && !e.shiftKey) {
      e.preventDefault();
      sendMessage(panel);
      return;
    }
    if ((e.ctrlKey || e.metaKey) && e.key === "Enter") {
      e.preventDefault();
      const start = pe.prompt.selectionStart, end = pe.prompt.selectionEnd;
      pe.prompt.value = pe.prompt.value.substring(0, start) + "\n" + pe.prompt.value.substring(end);
      pe.prompt.selectionStart = pe.prompt.selectionEnd = start + 1;
      pe.prompt.dispatchEvent(new Event("input"));
    }
  } else {
    if ((e.ctrlKey || e.metaKey) && e.key === "Enter") { e.preventDefault(); sendMessage(panel); }
  }
}

// ─── Layout persistence ───────────────────────────────────────────────────────

let _layoutSaveTimer = null;
function saveLayout() {
  if (_layoutSaveTimer) return;
  _layoutSaveTimer = setTimeout(() => {
    _layoutSaveTimer = null;
    try {
      const rec = {
        version: 2,
        panes: panels.map(p => ({
          // Persist session + editor tabs — draft "New Chat" and terminal tabs
          // are ephemeral (a server PTY can't survive a reload).
          tabs: p.tabs.filter(k => !isDraft(k)),
          activeId: p.sessionId,     // null while a draft/editor tab is active
          activeKey: p.activeTab,    // the active tab key (session id or "file#<abs>")
          width: Math.round(p.width),
        })),
        focusedIndex: Math.max(0, panels.findIndex(p => p.id === focusedPanelId)),
      };
      localStorage.setItem(LAYOUT_KEY, JSON.stringify(rec));
    } catch (_) { /* ignore quota errors */ }
  }, 250);
}

function loadSavedLayout() {
  try {
    const raw = localStorage.getItem(LAYOUT_KEY);
    if (!raw) return null;
    const rec = JSON.parse(raw);
    if (!rec || !Array.isArray(rec.panes) || !rec.panes.length) return null;
    return rec;
  } catch (_) { return null; }
}

// ─── Per-session streaming state ─────────────────────────────────────────────
// Tracks which sessions are actively streaming so switching sessions doesn't
// carry over the disabled Send button or the "streaming…" status label.

const sessionAbortCtrls = new Map(); // sessionId → AbortController
const sessionSending    = new Set(); // sessionIds currently streaming (started by THIS browser)
// A server-initiated (background/spawned) turn in flight: this browser did not
// start it and has no local SSE stream for it, but it should still show the
// request + processing state (spinner + Steer button). Cleared on completion.
const remoteBusy        = new Map(); // sessionId → request text of the in-flight background turn
const remoteBusyBubble  = new Map(); // sessionId → optimistic user-bubble element to remove on completion
const sessionStopped    = new Set(); // sessionIds whose turn the user explicitly Stopped
const sessionStatus     = new Map(); // sessionId → status string
// sessionId → epoch ms a chat-reply OS notification last fired. A completed turn
// has two notification sources — the send-path `finally` (fires first, with the
// final-answer text) and the global `chat_reply` event (fires a moment later,
// previewing the full turn text incl. any "handing off to <sub-agent>" narration).
// This lets the first one win and suppress the redundant second for that turn.
const sessionNotifiedAt = new Map();

// CLIENT_ID identifies THIS browser (stable across reloads; per browser profile,
// so every tab shares it). It rides along on each turn POST and comes back on
// that turn's `chat_reply` event, letting a browser tell "I started this turn"
// from "another of the user's devices did". Without it every connected browser
// counts as "away" from a session it is not currently displaying, so a chat
// started on a phone raised an OS notification on the desktop — which had
// nothing to do with it.
const CLIENT_ID = (() => {
  const KEY = "agent_toolkit_client_id";
  let id = "";
  try { id = localStorage.getItem(KEY) || ""; } catch { /* storage unavailable */ }
  if (!id) {
    // crypto.randomUUID needs a secure context and omnis is routinely served over
    // plain http on a LAN, so fall back to getRandomValues, then to Math.random.
    try { id = crypto.randomUUID(); } catch { /* not available here */ }
    if (!id) {
      try {
        const b = new Uint8Array(16);
        crypto.getRandomValues(b);
        id = Array.from(b, (x) => x.toString(16).padStart(2, "0")).join("");
      } catch { id = Date.now().toString(36) + Math.random().toString(36).slice(2); }
    }
    try { localStorage.setItem(KEY, id); } catch { /* ignore */ }
  }
  return id;
})();

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const archivedSessions  = new Set(); // sessionIds in the archived (read-only) state
const sessionTitles     = new Map(); // sessionId → display title (for pane tabs)

// ─── Collections (thematic session folders) ──────────────────────────────────
// GENERAL_COLLECTION is the virtual default bucket for un-filed sessions (a
// session whose server-side Collection field is empty, or names a collection no
// longer in the list). It is pinned on top of the rail and can't be renamed or
// deleted. Mirrors internal/sessions/collections.go GeneralCollection.
const GENERAL_COLLECTION = "General";

// collectionLabel is the name shown for a collection: General (the virtual
// bucket, whose stored name stays "General") reads as its translated label
// ("Miscellaneous" / "Divers"); any other collection shows its own name.
function collectionLabel(name) {
  return String(name || "").toLowerCase() === GENERAL_COLLECTION.toLowerCase()
    ? tr("collections.general")
    : name;
}
let collectionsData  = [];                 // [{name,count,general}] from GET /api/collections
// sessionMeta is a lazily-grown id → session-meta cache. GET /api/sessions is now
// paginated, so we no longer hold the whole list; every row we fetch (a page, a
// prefix reload, a single open) is remembered here so colour lookups, the pane
// picker, and sessionMetaById still resolve a session we've already seen without
// holding the entire list in memory.
const sessionMeta = new Map();
// Ids the server could not resolve to a row (hidden, deleted). Remembered so an
// unresolvable session costs one lookup, not one per focus change.
const sessionMetaMisses = new Set();
let sessionDrag      = null;               // sessionId currently being dragged onto the rail

// ─── Session-pane pagination (server-side windowing) ─────────────────────────
// The middle list and the archived panel each page GET /api/sessions: an initial
// PAGE_INITIAL, then PAGE_MORE each time an IntersectionObserver sentinel nears
// the list end (~5 rows early). resetActiveView loads page 1 (collection/search/
// sort change); loadMoreActive appends the next page; reloadActivePrefix re-fetches
// the loaded prefix in place, preserving scroll (the live-push refresh). See
// docs/superpowers/specs/2026-07-19-session-list-pagination-design.md.
const PAGE_INITIAL = 50;
const PAGE_MORE = 5;
function newSessionView() {
  // seq is a per-view monotonic token: every reset / prefix-reload bumps it so a
  // slower in-flight page response for a superseded view is dropped instead of
  // appending stale rows (active and archived carry independent seqs).
  return { loaded: 0, total: 0, loading: false, exhausted: false, lastGroupKey: null, seq: 0 };
}
const activeView = newSessionView();
const archivedView = newSessionView();

// ─── Session-pane toolbar state (search / sort / bulk-select) ─────────────────
const SESSION_SORT_KEY = "agent_session_sort";
let sessionSearch = "";                    // server-side title filter (q=) for the list
let sessionSort   = localStorage.getItem(SESSION_SORT_KEY) || "recent"; // recent | created | az
let selectMode    = false;                 // bulk multi-select mode toggle
const selectedSessions = new Set();        // ids ticked in select mode
let currentViewIds = [];                   // LOADED active ids (post filter) — for Select all

// ─── Per-session push event subscriptions ────────────────────────────────────
// Each open session has a persistent SSE connection to /api/sessions/:id/events
// so background mailbox-push turns are reflected in real time.

const sessionTurnCounts  = new Map(); // sessionId → number of turns rendered
const sessionTodos       = new Map(); // sessionId → [{ task, status }] live plan view
const sessionTodoBlock   = new Map(); // sessionId → latest .todo-block (older ones auto-collapse)
const sessionGoals       = new Map(); // sessionId → goal status {active,achieved,condition,turns,...} for the chip
const sessionSkills      = new Map(); // sessionId → loaded skills [{name,kind,agent,description,instructions,count,...}] for the composer skills dock

// ─── Per-session file attachments ────────────────────────────────────────────
// Pending uploads are stored per session so switching sessions preserves them.

const sessionAttachments = new Map(); // sessionId → [{name, path, size}]

function getAttachments(sessionId) {
  return sessionAttachments.get(sessionId) || [];
}

function addAttachment(sessionId, file) {
  const list = sessionAttachments.get(sessionId) || [];
  list.push(file);
  sessionAttachments.set(sessionId, list);
}

function removeAttachment(sessionId, path) {
  const list = sessionAttachments.get(sessionId) || [];
  sessionAttachments.set(sessionId, list.filter(f => f.path !== path));
}

function clearAttachments(sessionId) {
  sessionAttachments.delete(sessionId);
}

// Composer text is held per tab, so switching tabs/sessions inside a pane never
// clobbers a half-typed message: leaving a tab snapshots its composer text and
// returning restores it. Keyed by tab key (a sessionId for chat tabs, a
// "draft#N" key for empty draft tabs); editor tabs have no composer and
// are skipped. In-memory only (like sessionAttachments) — a page reload starts
// fresh. The composer is only typeable on a session tab (the opaque pane-picker
// covers it on a draft tab), but keying by tab key keeps this correct regardless.
const composerDrafts = new Map(); // tabKey → string

function isChatTab(key) {
  return typeof key === "string" && !isEditorTab(key);
}

// saveComposerDraft snapshots a pane's current composer text under the tab it is
// showing (panel.activeTab), so the text returns when that tab is reselected.
// Empty text drops any stored draft, so a sent/cleared composer leaves nothing
// stale behind. No-op for editor tabs (they have no composer).
function saveComposerDraft(panel) {
  if (!panel || !panel.els || !panel.els.prompt) return;
  const key = panel.activeTab;
  if (!isChatTab(key)) return;
  const val = panel.els.prompt.value;
  if (val) composerDrafts.set(key, val);
  else composerDrafts.delete(key);
}

// restoreComposerDraft loads the stored composer text for `key` into the pane's
// composer (empty when there is none — which also clears a previous tab's text),
// then refreshes auto-grow + the transparent "@file" highlight backdrop (without
// firing an input event, so a restored "/…" or "!…" never pops the slash/bang
// menu).
function restoreComposerDraft(panel, key) {
  if (!panel || !panel.els || !panel.els.prompt) return;
  panel.els.prompt.value = isChatTab(key) ? (composerDrafts.get(key) || "") : "";
  autoGrowPrompt(panel); // also repaints the @file highlight backdrop
}

// renderAttachmentsUI renders the pending-upload chips into whichever pane
// currently shows the session (0 or 1 pane).
function renderAttachmentsUI(sessionId) {
  for (const panel of panelsForSession(sessionId)) {
    const slot = panel.els.attachments;
    if (!slot) continue;
    const files = getAttachments(sessionId);
    if (files.length === 0) { slot.hidden = true; slot.innerHTML = ""; continue; }
    slot.hidden = false;
    slot.innerHTML = "";
    for (const f of files) {
      const chip = document.createElement("div");
      chip.className = "attachment-chip";
      chip.setAttribute("data-tip", f.path);
      const name = document.createElement("span");
      name.className = "attachment-chip-name";
      name.textContent = f.name;
      const remove = document.createElement("button");
      remove.type = "button";
      remove.className = "attachment-chip-remove";
      remove.setAttribute("aria-label", `Remove ${f.name}`);
      remove.textContent = "×";
      remove.addEventListener("click", () => {
        removeAttachment(sessionId, f.path);
        renderAttachmentsUI(sessionId);
      });
      chip.appendChild(name);
      chip.appendChild(remove);
      slot.appendChild(chip);
    }
  }
}

function setSessionStatus(sessionId, s) {
  sessionStatus.set(sessionId, s);
  for (const p of panelsForSession(sessionId)) setStatus(p, s);
}

// applySessionUI reflects a session's streaming/archived state on every pane
// that currently shows it.
function applySessionUI(id) {
  const localActive = sessionSending.has(id);
  // A turn is "in flight" if this browser is streaming it OR a background/spawned
  // turn is running server-side (remoteBusy) — both show the spinner + Steer.
  const busy = localActive || remoteBusy.has(id);
  const archived = archivedSessions.has(id);
  for (const p of panelsForSession(id)) {
    // While a turn is in flight the send button stays enabled but becomes a
    // "Steer" button — clicking it (or Enter) submits the composer text as a
    // mid-turn steering note (sendMessage routes to steerMessage when busy).
    setSendButtonMode(p);
    // Only a locally-streamed turn can be Stopped from here (a background turn
    // has no client-side AbortController / liveTurn to cancel).
    p.els.cancel.disabled = !localActive;
    setStatus(p, sessionStatus.get(id) || "");
    setComposerReadOnly(p, archived);
    setCtxRingSpinning(p, busy);
    renderCtxRing(p);
    renderGoalChip(p);
    renderSkillsDock(p);
    renderSubtleAsk(p);
    renderPermPastille(p);
  }
  // Refresh tab chrome (busy dot) on every pane holding this session as a tab,
  // including background tabs whose session is streaming.
  for (const p of panelsWithTab(id)) renderPaneTabs(p);
}

// renderGoalChip paints the per-pane "◎ goal active" indicator above the
// composer from sessionGoals. Active → shows turn count + condition preview and
// is clickable to clear; achieved/none → hidden. Mirrors the provider-warn
// banner's per-pane class-selector pattern.
function renderGoalChip(panel) {
  if (!panel || !panel.root) return;
  const chip = panel.root.querySelector(".goal-chip");
  if (!chip) return;
  const g = panel.sessionId ? sessionGoals.get(panel.sessionId) : null;
  if (!g || !g.active) { chip.hidden = true; return; }
  chip.hidden = false;
  const txt = chip.querySelector(".goal-chip-text");
  if (txt) {
    const cond = (g.condition || "").replace(/\s+/g, " ").trim();
    const short = cond.length > 80 ? cond.slice(0, 80) + "…" : cond;
    txt.textContent = tr("goal.chipActive", { turns: g.turns || 0 }) + " — " + short;
  }
}

// refreshGoal fetches the session's goal status and repaints the chip in every
// pane showing it. Called after /goal set|clear and on the goal_* SSE events.
async function refreshGoal(sessionId) {
  if (!sessionId) return;
  try {
    const res = await apiFetch(`/api/sessions/${sessionId}/goal`);
    if (!res.ok) return;
    sessionGoals.set(sessionId, await res.json());
  } catch (_) { return; }
  for (const p of panelsForSession(sessionId)) renderGoalChip(p);
}

// ─── Subtle ask-user indicator ───────────────────────────────────────────────
// An optional question (AskUserQuestion with subtle=true — e.g. an optional
// check) is not shown as the ask-user card: a small "?" disc pulses in the
// composer toolbar, and clicking it opens a popover to answer or skip. The disc
// goes away when the question is answered, skipped, or resolved server-side
// (its timeout, Stop, archive — all arrive as ask_user_cancel).

// sessionId → the pending subtle question.
const subtleAsks = new Map();
// The single open popover: { el, sessionId, questionId, anchor }.
let subtleAskPop = null;

// isSubtleAskCall matches the AskUserQuestion tool call behind a subtle question.
function isSubtleAskCall(name, args) {
  if (name !== "AskUserQuestion" || !args) return false;
  return args.subtle === true || args.subtle === "true";
}

function showSubtleAsk(sessionId, q) {
  subtleAsks.set(sessionId, q);
  for (const p of panelsForSession(sessionId)) renderSubtleAsk(p);
}

// clearSubtleAskByQuestion drops the subtle question with this id, if any.
// Returns false when the id is not a subtle question (so the caller handles it).
function clearSubtleAskByQuestion(questionId) {
  for (const [sid, q] of subtleAsks) {
    if (q.question_id !== questionId) continue;
    subtleAsks.delete(sid);
    if (subtleAskPop && subtleAskPop.questionId === questionId) closeSubtleAskPop();
    for (const p of panelsForSession(sid)) renderSubtleAsk(p);
    return true;
  }
  return false;
}

function renderSubtleAsk(panel) {
  const btn = panel && panel.root && panel.root.querySelector(".subtle-ask-btn");
  if (!btn) return;
  const q = panel.sessionId ? subtleAsks.get(panel.sessionId) : null;
  btn.hidden = !q;
  if (!q) return;
  btn.setAttribute("data-tip", q.prompt || tr("app.subtleAsk.aria"));
  if (!btn._wired) {
    btn._wired = true;
    btn.addEventListener("click", (e) => {
      e.preventDefault();
      e.stopPropagation();
      const sid = panel.sessionId;
      const cur = sid ? subtleAsks.get(sid) : null;
      if (!cur) return;
      if (subtleAskPop && subtleAskPop.questionId === cur.question_id) { closeSubtleAskPop(); return; }
      openSubtleAskPop(btn, sid, cur);
    });
  }
}

function closeSubtleAskPop() {
  if (!subtleAskPop) return;
  subtleAskPop.el.remove();
  document.removeEventListener("mousedown", onSubtleAskOutside, true);
  window.removeEventListener("resize", positionSubtleAskPop);
  subtleAskPop = null;
}

function onSubtleAskOutside(e) {
  if (!subtleAskPop) return;
  if (subtleAskPop.el.contains(e.target) || subtleAskPop.anchor.contains(e.target)) return;
  closeSubtleAskPop();
}

// positionSubtleAskPop anchors the popover above the disc, clamped to the viewport.
function positionSubtleAskPop() {
  if (!subtleAskPop) return;
  const { el, anchor } = subtleAskPop;
  const r = anchor.getBoundingClientRect();
  const w = el.offsetWidth;
  const left = Math.max(8, Math.min(r.left + r.width / 2 - w / 2, window.innerWidth - w - 8));
  el.style.left = left + "px";
  el.style.bottom = (window.innerHeight - r.top + 10) + "px";
}

function openSubtleAskPop(anchor, sessionId, q) {
  closeSubtleAskPop();
  const el = document.createElement("div");
  el.className = "subtle-ask-pop";
  el.setAttribute("role", "dialog");
  const prompt = document.createElement("div");
  prompt.className = "subtle-ask-prompt";
  prompt.textContent = q.prompt || "";
  const input = document.createElement("input");
  input.type = "text";
  input.className = "subtle-ask-input";
  input.placeholder = tr("app.subtleAsk.placeholder");
  const actions = document.createElement("div");
  actions.className = "subtle-ask-actions";
  const skip = document.createElement("button");
  skip.type = "button";
  skip.textContent = tr("app.subtleAsk.skip");
  const send = document.createElement("button");
  send.type = "button";
  send.className = "subtle-ask-send";
  send.textContent = tr("app.subtleAsk.send");
  actions.append(skip, send);
  el.append(prompt, input, actions);
  document.body.appendChild(el);
  subtleAskPop = { el, sessionId, questionId: q.question_id, anchor };
  positionSubtleAskPop();
  document.addEventListener("mousedown", onSubtleAskOutside, true);
  window.addEventListener("resize", positionSubtleAskPop);

  const submit = async (answer) => {
    send.disabled = skip.disabled = input.disabled = true;
    const { ok, gone } = await resolveQuestion(sessionId, q.question_id, answer);
    if (ok || gone) { clearSubtleAskByQuestion(q.question_id); return; }
    send.disabled = skip.disabled = input.disabled = false; // transient failure — retry
  };
  send.addEventListener("click", () => {
    const text = input.value.trim();
    if (!text) { submit({ selected: [], text: "", cancelled: true }); return; }
    submit({ selected: [], text, cancelled: false });
  });
  skip.addEventListener("click", () => submit({ selected: [], text: "", cancelled: true }));
  input.addEventListener("keydown", (e) => {
    if (e.key === "Enter" && !e.isComposing) { e.preventDefault(); send.click(); }
    else if (e.key === "Escape") { e.preventDefault(); closeSubtleAskPop(); anchor.focus(); }
  });
  input.focus();
}

// ─── Composer skills dock ────────────────────────────────────────────────────
// Skill loads (load_skill) are not rendered in the
// transcript: they are listed in a collapsible dock above the composer, folded
// by default to "⚡ N skills". The list is persisted server-side
// (GET /api/sessions/:id/skills) and refreshed on the `skills_changed` event.

// isSkillLoadTool covers the skill tools kept out of the transcript: the loads
// (listed in the dock), the list_skills discovery call and the
// load_skill_resource reads (pure bookkeeping —
// shown nowhere unless they fail).
function isSkillLoadTool(name) {
  return /^((load|list)_skills?|load_skill_resource)$/.test((name || "").toLowerCase());
}

// skillLoadFailed reports a skill-tool call that must still be shown in the
// transcript as a normal (error) tool block so the failure stays visible: a
// load carrying no instructions, or any call returning an error.
function skillLoadFailed(resp, name) {
  if (!resp || (typeof resp === "object" && resp.error)) return true;
  const n = (name || "").toLowerCase();
  if (/^list_/.test(n)) return false;
  if (/_resource$/.test(n)) return typeof resp.content !== "string";
  return typeof resp.instructions !== "string" || !resp.instructions.trim();
}

// ─── Collection memory ───────────────────────────────────────────────────────
// The agent's memory_save / memory_delete calls show as a compact chip in the
// transcript (memory-ui.js decides the label); clicking it opens a small view of
// the memory (edit / delete). The environment panel's Memory card lists the
// focused session's collection memories. Both stay in sync on `memory_changed`.

const memoriesCache = new Map(); // collection key → Promise<[{name,description,type,updated,body}]>
let memoryDialog = null;         // the open memory view: {collection, name, refresh}

// memoryCollectionKey folds "" / any case of General onto General, so one cache
// entry serves both spellings.
function memoryCollectionKey(collection) {
  const c = (collection || "").trim();
  return !c || c.toLowerCase() === GENERAL_COLLECTION.toLowerCase() ? GENERAL_COLLECTION : c;
}

// memoryCollectionOf resolves the collection a session's memories live in. The
// session metadata cache only holds sessions whose group page was loaded (a tab
// restored at boot often is not), so a miss fetches the session's metadata
// rather than guessing General.
async function memoryCollectionOf(sessionId) {
  if (!sessionId) return GENERAL_COLLECTION;
  const meta = sessionMetaById(sessionId) || await fetchSessionMeta(sessionId);
  return meta ? effectiveCollection(meta) : GENERAL_COLLECTION;
}

// loadMemories returns the collection's memories, cached per collection until a
// memory_changed event drops the entry. "" or "General" ⇒ General.
async function loadMemories(collection) {
  const key = memoryCollectionKey(collection);
  if (!memoriesCache.has(key)) {
    const p = (async () => {
      const res = await apiFetch(`/api/collections/${encodeURIComponent(key)}/memories`, { cache: "no-store" });
      if (!res.ok) throw new Error(`memories ${res.status}`);
      return (await res.json()).memories || [];
    })();
    memoriesCache.set(key, p);
    p.catch(() => { if (memoriesCache.get(key) === p) memoriesCache.delete(key); });
  }
  return memoriesCache.get(key);
}

// onMemoryChanged handles a memory_changed event: drop that collection's cache,
// re-render the Memory card and any open memory view of that collection.
function onMemoryChanged(data) {
  const key = memoryCollectionKey(data && data.collection);
  memoriesCache.delete(key);
  if (window.EnvPanel) EnvPanel.refresh("memory");
  if (memoryDialog && memoryCollectionKey(memoryDialog.collection) === key) memoryDialog.refresh();
  for (const v of memoryListViews) if (memoryCollectionKey(v.collection) === key) v.refresh();
}

// appendMemoryChip renders the transcript chip for a successful save / delete.
// The chip is bound to the session, and the collection is resolved when it is
// clicked. Accepted limit: the tool result does not name the collection, so a
// chip in a session moved to another collection since opens the NEW one.
function appendMemoryChip(label, sessionId, container) {
  const row = document.createElement("div");
  row.className = "tool-row";
  const chip = document.createElement("button");
  chip.type = "button";
  chip.className = "memory-chip";
  chip.innerHTML = `<span class="memory-chip-icon" aria-hidden="true">✎</span>` +
    `<span class="memory-chip-label">${escHtml(tr(label.key, label.vars))}</span>`;
  chip.addEventListener("click", async () => openMemoryView(await memoryCollectionOf(sessionId), label.vars.name));
  row.appendChild(chip);
  (container || fpTranscript()).appendChild(row);
}

// renderMemoryCall renders a finished memory tool call (live or replayed): the
// chip for a successful save / delete, nothing for a read, and the normal tool
// block for a failure so it stays visible.
function renderMemoryCall(name, args, response, durationMs, sessionId, container) {
  response = memoryResult(response);
  if (memoryToolFailed(name, response)) {
    const b = appendToolCall(name, args, container);
    resolveToolCall(b, response, durationMs);
    refreshToolGroup(b.closest(".tool-group"));
    return;
  }
  const label = memoryChipLabel(name, response);
  if (label) appendMemoryChip(label, sessionId, container);
}

function memoryTypeLabel(type) {
  return ["feedback", "user", "project", "reference"].includes(type) ? tr("memory.type." + type) : (type || "");
}

// memoryDate formats a stored YYYY-MM-DD date in the UI locale.
function memoryDate(d) {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(d || "")) return d || "";
  const [y, m, day] = d.split("-").map(Number);
  return new Date(y, m - 1, day).toLocaleDateString(I18N.locale, { year: "numeric", month: "short", day: "numeric" });
}

// memoryDatesText: "Saved …[ · updated …][ · restated N× (last …)]".
function memoryDatesText(m) {
  const parts = [tr("memory.savedOn", { date: memoryDate(m.created || m.updated) })];
  if (m.updated && m.updated !== (m.created || m.updated)) parts.push(tr("memory.updatedOn", { date: memoryDate(m.updated) }));
  if (m.confirmations > 0) parts.push(trN("memory.restated", m.confirmations, { date: memoryDate(m.last_confirmed) }));
  return parts.join(" · ");
}

// openMemoryView opens a small dialog showing one memory (type, description,
// body) with Edit / Delete. It follows memory_changed while open; a memory that
// no longer exists shows a note instead.
function openMemoryView(collection, name) {
  if (memoryDialog) memoryDialog.close();
  const overlay = uiModalShell(name);
  overlay.querySelector(".ui-modal").classList.add("memory-modal");
  const body = overlay.querySelector(".user-cmd-modal-body");
  const footer = overlay.querySelector(".user-cmd-modal-footer");
  const cancel = overlay.querySelector(".ui-modal-cancel");
  const ok = overlay.querySelector(".ui-modal-ok");
  const del = document.createElement("button");
  del.type = "button";
  del.className = "danger memory-modal-delete";
  del.textContent = tr("memory.delete");
  footer.insertBefore(del, cancel);

  let editing = false;
  let current = null;
  const close = () => {
    overlay.remove();
    document.removeEventListener("keydown", onKey, true);
    if (memoryDialog === dlg) memoryDialog = null;
  };
  // Escape closes this view only when it is the topmost dialog (not while the
  // delete confirmation sits on top of it).
  const onKey = (e) => {
    const all = document.querySelectorAll(".ui-modal-overlay");
    if (e.key === "Escape" && all[all.length - 1] === overlay) { e.preventDefault(); close(); }
  };
  document.addEventListener("keydown", onKey, true);
  overlay.querySelector(".ui-modal-close").addEventListener("click", close);
  overlay.addEventListener("mousedown", (e) => { if (e.target === overlay) close(); });

  const showView = () => {
    editing = false;
    cancel.textContent = tr("common.close");
    ok.textContent = tr("memory.edit");
    if (!current) {
      body.innerHTML = `<div class="memory-modal-gone">${escHtml(tr("memory.gone"))}</div>`;
      ok.hidden = true; del.hidden = true;
      return;
    }
    ok.hidden = false; del.hidden = false;
    body.innerHTML = `<div class="memory-modal-meta"><span class="memory-modal-type"></span><span class="memory-modal-desc"></span></div>` +
      `<div class="memory-modal-dates"></div>` +
      `<div class="memory-modal-body bubble-assistant rendered"></div>`;
    body.querySelector(".memory-modal-type").textContent = memoryTypeLabel(current.type);
    body.querySelector(".memory-modal-desc").textContent = current.description || "";
    const dates = body.querySelector(".memory-modal-dates");
    dates.textContent = memoryDatesText(current);
    if (memoryIsStale(current)) {
      const st = document.createElement("span");
      st.className = "memory-stale";
      st.textContent = tr("memory.stale");
      st.setAttribute("data-tip", tr("memory.staleTip", { days: 90 }));
      dates.appendChild(st);
    }
    renderMarkdown(body.querySelector(".memory-modal-body"), current.body || "");
  };
  const showEdit = () => {
    editing = true;
    cancel.textContent = tr("common.cancel");
    ok.textContent = tr("common.save");
    del.hidden = true;
    const types = ["feedback", "user", "project", "reference"];
    body.innerHTML =
      `<label class="user-cmd-field"><span class="user-cmd-field-label">${escHtml(tr("memory.typeLabel"))}</span>` +
        `<select class="memory-edit-type">${types.map(t => `<option value="${t}">${escHtml(memoryTypeLabel(t))}</option>`).join("")}</select></label>` +
      `<label class="user-cmd-field"><span class="user-cmd-field-label">${escHtml(tr("common.description"))}</span>` +
        `<input type="text" class="memory-edit-desc" autocomplete="off" /></label>` +
      `<label class="user-cmd-field"><span class="user-cmd-field-label">${escHtml(tr("memory.bodyLabel"))}</span>` +
        `<textarea class="memory-edit-body" rows="8" spellcheck="false"></textarea></label>`;
    body.querySelector(".memory-edit-type").value = types.includes(current.type) ? current.type : "project";
    body.querySelector(".memory-edit-desc").value = current.description || "";
    body.querySelector(".memory-edit-body").value = current.body || "";
    body.querySelector(".memory-edit-desc").focus();
  };
  const load = async () => {
    try {
      const list = await loadMemories(collection);
      current = list.find(m => m.name === name) || null;
    } catch (e) {
      console.error("load memories failed:", e);
      current = null;
    }
    if (!editing && overlay.isConnected) showView();
  };

  cancel.addEventListener("click", () => { if (editing) showView(); else close(); });
  ok.addEventListener("click", async () => {
    if (!editing) { if (current) showEdit(); return; }
    const payload = {
      type: body.querySelector(".memory-edit-type").value,
      description: body.querySelector(".memory-edit-desc").value.trim(),
      body: body.querySelector(".memory-edit-body").value,
    };
    ok.disabled = true;
    try {
      const res = await apiFetch(`/api/collections/${encodeURIComponent(memoryCollectionKey(collection))}/memories/${encodeURIComponent(name)}`, {
        method: "PUT", headers: { "Content-Type": "application/json" }, body: JSON.stringify(payload),
      });
      if (!res.ok) throw new Error((await res.json().catch(() => ({}))).error || res.status);
      current = (await res.json()).memory || { ...current, ...payload };
      onMemoryChanged({ collection });
      showView();
    } catch (e) {
      showToast(tr("common.error") + ": " + e.message, "err");
    } finally {
      ok.disabled = false;
    }
  });
  del.addEventListener("click", async () => {
    const yes = await uiConfirm({ title: tr("memory.delete"), message: tr("memory.deleteConfirm", { name }), confirmText: tr("memory.delete"), danger: true });
    if (!yes) return;
    try {
      const res = await apiFetch(`/api/collections/${encodeURIComponent(memoryCollectionKey(collection))}/memories/${encodeURIComponent(name)}`, { method: "DELETE" });
      if (!res.ok) throw new Error((await res.json().catch(() => ({}))).error || res.status);
      onMemoryChanged({ collection });
      close();
    } catch (e) {
      showToast(tr("common.error") + ": " + e.message, "err");
    }
  });

  const dlg = { collection, name, refresh: load, close };
  memoryDialog = dlg;
  body.innerHTML = "";
  load();
}

function renderSkillsDock(panel) {
  if (!panel || !panel.root) return;
  if (panel === fp() && window.EnvPanel) EnvPanel.refresh("skills");
  const dock = panel.root.querySelector(".skills-dock");
  if (!dock) return;
  const sid = panel.sessionId;
  const skills = sid ? (sessionSkills.get(sid) || []) : [];
  if (!skills.length) { dock.hidden = true; panel._skillsCount = 0; return; }
  dock.hidden = false;
  const open = !!panel._skillsOpen;
  const head = dock.querySelector(".skills-dock-head");
  head.setAttribute("aria-expanded", open ? "true" : "false");
  dock.classList.toggle("is-open", open);
  dock.querySelector(".skills-dock-count").textContent = trN("skillsDock.count", skills.length);
  // Pulse when a new skill arrives for the session this pane already shows.
  if (panel._skillsSid === sid && skills.length > (panel._skillsCount || 0)) {
    head.classList.remove("pulse");
    void head.offsetWidth; // restart the animation
    head.classList.add("pulse");
  }
  panel._skillsSid = sid;
  panel._skillsCount = skills.length;

  const list = dock.querySelector(".skills-dock-list");
  list.hidden = !open;
  if (!open) return;
  if (!panel._skillsExpanded) panel._skillsExpanded = new Set();
  list.innerHTML = "";
  for (const s of skills) {
    const key = `${s.kind}:${s.name}:${s.agent || ""}`;
    const li = document.createElement("li");
    li.className = "skills-dock-item";
    const row = document.createElement("button");
    row.type = "button";
    row.className = "skills-dock-row";
    row.innerHTML = `<span class="skills-dock-kind">${escHtml(tr("skillsDock.skill"))}</span>
      <span class="skills-dock-name">${escHtml(s.name)}</span>
      ${s.count > 1 ? `<span class="skills-dock-times">×${s.count}</span>` : ""}
      <span class="skills-dock-agent">${escHtml(s.agent || "")}</span>`;
    if (s.description) row.setAttribute("data-tip", s.description);
    li.appendChild(row);
    if (s.dependency_status) {
      const note = document.createElement("div");
      note.className = "skills-dock-note";
      note.textContent = s.dependency_status;
      li.appendChild(note);
    }
    if (panel._skillsExpanded.has(key) && s.instructions) {
      const md = document.createElement("div");
      md.className = "skills-dock-body tool-md";
      if (typeof marked !== "undefined" && typeof marked.parse === "function") md.innerHTML = marked.parse(s.instructions);
      else md.textContent = s.instructions;
      li.appendChild(md);
      li.classList.add("expanded");
    }
    row.addEventListener("click", (e) => {
      e.stopPropagation();
      if (panel._skillsExpanded.has(key)) panel._skillsExpanded.delete(key);
      else panel._skillsExpanded.add(key);
      renderSkillsDock(panel);
    });
    list.appendChild(li);
  }
}

// refreshSkills fetches the session's loaded skills and repaints the dock in
// every pane showing it.
async function refreshSkills(sessionId) {
  if (!sessionId) return;
  try {
    const res = await apiFetch(`/api/sessions/${sessionId}/skills`);
    if (!res.ok) return;
    const body = await res.json();
    sessionSkills.set(sessionId, Array.isArray(body.skills) ? body.skills : []);
  } catch (_) { return; }
  for (const p of panelsForSession(sessionId)) renderSkillsDock(p);
}

// setSendButtonMode sets the composer's single round button from the turn state
// (composerButtonMode, composer-state.js): Send (arrow), Steer (a mid-turn note,
// when the composer has text) or Stop (empty composer during a turn this browser
// streams; shown but inert for a background turn it cannot cancel).
const ICON_SEND = `<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 19V5M5 12l7-7 7 7"/></svg>`;
const ICON_STOP = `<svg width="12" height="12" viewBox="0 0 24 24" aria-hidden="true"><rect x="4" y="4" width="16" height="16" rx="3" fill="currentColor"/></svg>`;
const ICON_STEER = `<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M5 19c0-7 4-11 12-11"/><path d="M13 4l4 4-4 4"/></svg>`;
function setSendButtonMode(panel) {
  const btn = panel.els.send;
  if (!btn) return;
  const id = panel.sessionId;
  const localActive = !!id && sessionSending.has(id);
  const busy = localActive || (!!id && remoteBusy.has(id));
  const archived = !!id && archivedSessions.has(id);
  const hasText = panel.els.prompt.value.trim() !== "";
  const mode = composerButtonMode({ hasText, localActive, busy, archived });
  if (btn.dataset.mode !== mode || !btn.firstChild) {
    btn.dataset.mode = mode;
    btn.innerHTML = mode === "send" ? ICON_SEND : mode === "steer" ? ICON_STEER : ICON_STOP;
  }
  btn.disabled = archived || mode === "stop-disabled";
  const label = mode === "steer" ? tr("composer.steer")
    : mode === "send" ? tr("composer.sendAria") : tr("composer.stopAria");
  btn.setAttribute("aria-label", label);
  if (mode === "steer") btn.setAttribute("data-tip", tr("composer.steerTip"));
  else btn.setAttribute("data-tip", label);
}

// paneTabTitle resolves a tab's label: the session's title (falling back to id).
function paneTabTitle(sessionId) {
  if (!sessionId) return tr("newchat.label");
  return sessionTitles.get(sessionId) || sessionId;
}

const ICON_TAB_CLOSE = `<svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><line x1="18" y1="6" x2="6" y2="18"/><line x1="6" y1="6" x2="18" y2="18"/></svg>`;

// renderPaneTabs rebuilds a pane's tab strip — one button per open tab (session
// or pending "New Chat" draft), the active one highlighted, each with a close
// affordance. A busy dot marks session tabs whose session is streaming (so
// background tabs show activity too).
function renderPaneTabs(panel) {
  const strip = panel.els.tabs;
  if (!strip) return;
  renderPermPastille(panel);
  strip.innerHTML = "";
  for (const key of panel.tabs) {
    const draft = isDraft(key);
    const editor = isEditorTab(key);
    const abs = editor ? editorPathOf(key) : null;
    const label = draft ? tr("newchat.label") : editor ? baseName(abs) : paneTabTitle(key);
    const tab = document.createElement("div");
    tab.className = "pane-tab"
      + (draft ? " pane-tab-draft" : "")
      + (editor ? " pane-tab-editor" : "")
      + (editor && editorDirty.get(abs) ? " is-dirty" : "")
      + (key === panel.activeTab ? " active" : "");
    tab.setAttribute("role", "tab");
    tab.dataset.tab = key;
    tab.setAttribute("data-tip", draft ? tr("newchat.label") : editor ? abs : label);
    // Session tabs wear their collection's colour as the top accent line (CSS
    // .pane-tab.active), so an open chat's collection is recognisable at a glance.
    if (!draft && !editor) {
      const accent = collectionAccentVar(sessionCollectionColor(key));
      if (accent) tab.style.setProperty("--col-accent", accent);
    }

    if (editor) {
      const glyph = document.createElement("span");
      glyph.className = "pane-tab-glyph";
      glyph.innerHTML = fileIconSvg(baseName(abs));
      tab.appendChild(glyph);
    } else {
      const dot = document.createElement("span");
      dot.className = "pane-tab-busy";
      tab.appendChild(dot);
    }

    const name = document.createElement("span");
    name.className = "pane-tab-name";
    name.textContent = label;
    tab.appendChild(name);

    // Dirty editor tabs show a dot that becomes the close button on hover.
    if (editor) {
      const dirty = document.createElement("span");
      dirty.className = "pane-tab-dirty";
      tab.appendChild(dirty);
    }

    const close = document.createElement("button");
    close.type = "button";
    close.className = "pane-tab-close";
    close.setAttribute("aria-label", "Close tab");
    close.innerHTML = ICON_TAB_CLOSE;
    close.addEventListener("click", (e) => { e.stopPropagation(); closeTab(panel, key); });
    tab.appendChild(close);

    tab.classList.toggle("is-busy", !draft && !editor && (sessionSending.has(key) || remoteBusy.has(key)));
    tab.addEventListener("mousedown", (e) => {
      // Middle-click closes the tab, like a browser.
      if (e.button === 1) { e.preventDefault(); closeTab(panel, key); return; }
    });
    tab.addEventListener("click", (e) => {
      if (e.target.closest(".pane-tab-close")) return;
      activateTab(panel, key);
    });

    // Drag-and-drop reordering: a tab can be dragged to a new slot in its own
    // pane, or into another pane's tab strip. dragover/drop live on the tab bar
    // (see attachPaneHandlers), which survives these per-tab re-renders.
    tab.draggable = true;
    tab.addEventListener("dragstart", (e) => onTabDragStart(e, panel, key, tab));
    tab.addEventListener("dragend", onTabDragEnd);
    strip.appendChild(tab);
  }
  scrollActiveTabIntoView(panel);
}

// The tab strip is an overflow-x scroller, and renderPaneTabs rebuilds it from
// scratch (innerHTML = ""), which resets scrollLeft to 0 — so a newly created or
// activated tab sitting past the visible width was simply never shown. Nothing
// scrolled it back. Barely noticeable on a wide desktop strip; on a phone the
// strip is only ~200px, so a new chat's tab landed off-screen (or half-cut).
//
// Called at the end of every render, which is also the only place scrollLeft is
// reset — so this never fights a manual scroll (that scroll is already gone).
// Measured with rects rather than offsetLeft, which would be relative to the
// nearest positioned ancestor (.pane-tabbar), not the scroller.
function scrollActiveTabIntoView(panel) {
  const strip = panel.els.tabs;
  if (!strip) return;
  const el = strip.querySelector(".pane-tab.active");
  if (!el) return;
  const sr = strip.getBoundingClientRect();
  const tr = el.getBoundingClientRect();
  if (!sr.width || !tr.width) return; // pane not laid out yet (hidden/detached)
  const pad = 8; // don't leave the tab flush against the strip's edge
  if (tr.left < sr.left) strip.scrollLeft -= sr.left - tr.left + pad;
  else if (tr.right > sr.right) strip.scrollLeft += tr.right - sr.right + pad;
}

// ─── Tab drag-and-drop (reorder within a pane / move between panes) ───────────
// Native HTML5 drag-and-drop. State lives in `tabDrag` for the duration of a
// drag; the payload mime type lets dragover ignore unrelated drags (OS files).

let tabDrag = null; // { key, fromPanelId } during an active tab drag

const TAB_DND_MIME = "application/x-omnis-tab";

function onTabDragStart(e, panel, key, tab) {
  tabDrag = { key, fromPanelId: panel.id };
  if (e.dataTransfer) {
    e.dataTransfer.effectAllowed = "move";
    try { e.dataTransfer.setData(TAB_DND_MIME, key); } catch (_) {}
  }
  // Defer the dim so the browser snapshots the tab at full opacity for the ghost.
  setTimeout(() => tab.classList.add("dragging"), 0);
}

function onTabDragEnd() {
  tabDrag = null;
  clearTabDropIndicators();
  for (const el of document.querySelectorAll(".pane-tab.dragging")) el.classList.remove("dragging");
}

function clearTabDropIndicators() {
  for (const el of document.querySelectorAll(".pane-tab.drag-over-left, .pane-tab.drag-over-right"))
    el.classList.remove("drag-over-left", "drag-over-right");
}

// tabDropInfo finds the insertion point for the pointer x within a pane's strip:
// the target index in panel.tabs, plus which tab (and side) to mark visually.
function tabDropInfo(panel, x) {
  const tabs = [...panel.els.tabs.querySelectorAll(".pane-tab")];
  if (!tabs.length) return { index: 0, tab: null, side: "before" };
  for (let i = 0; i < tabs.length; i++) {
    const r = tabs[i].getBoundingClientRect();
    if (x < r.left + r.width / 2) return { index: i, tab: tabs[i], side: "before" };
  }
  return { index: tabs.length, tab: tabs[tabs.length - 1], side: "after" };
}

// wireTabDrag attaches the drop-zone handlers to a pane's tab bar (stable across
// renderPaneTabs, so wired once per pane in attachPaneHandlers).
function wireTabDrag(panel) {
  const bar = panel.els.tabbar;
  if (!bar) return;
  bar.addEventListener("dragover", (e) => {
    if (!tabDrag) return; // not a tab drag (e.g. an OS file drag) — ignore
    e.preventDefault();
    if (e.dataTransfer) e.dataTransfer.dropEffect = "move";
    const info = tabDropInfo(panel, e.clientX);
    clearTabDropIndicators();
    if (info.tab) info.tab.classList.add(info.side === "before" ? "drag-over-left" : "drag-over-right");
  });
  bar.addEventListener("dragleave", (e) => {
    // Only clear when the pointer truly leaves this tab bar (not on child hops).
    if (!bar.contains(e.relatedTarget)) clearTabDropIndicators();
  });
  bar.addEventListener("drop", (e) => {
    if (!tabDrag) return;
    e.preventDefault();
    const info = tabDropInfo(panel, e.clientX);
    const drag = tabDrag;
    clearTabDropIndicators();
    const fromPanel = getPanel(drag.fromPanelId);
    if (fromPanel) moveTab(fromPanel, drag.key, panel, info.index);
  });
}

// moveTab relocates a tab key to `toIndex` in `toPanel` — a same-pane reorder or
// a cross-pane move. On a cross-pane move the source pane re-picks its active tab
// (or closes if it empties), and the moved tab becomes active in its new pane.
function moveTab(fromPanel, key, toPanel, toIndex) {
  const fi = fromPanel.tabs.indexOf(key);
  if (fi === -1) return;

  if (fromPanel === toPanel) {
    fromPanel.tabs.splice(fi, 1);
    let idx = toIndex > fi ? toIndex - 1 : toIndex; // account for the removed slot
    idx = Math.max(0, Math.min(idx, fromPanel.tabs.length));
    if (idx === fi) { fromPanel.tabs.splice(fi, 0, key); return; } // no move
    fromPanel.tabs.splice(idx, 0, key);
    renderPaneTabs(fromPanel);
    saveLayout();
    return;
  }

  // Cross-pane move — a distinct toPanel implies ≥2 panes exist.
  const wasActive = fromPanel.activeTab === key;
  fromPanel.tabs.splice(fi, 1);
  toIndex = Math.max(0, Math.min(toIndex, toPanel.tabs.length));
  toPanel.tabs.splice(toIndex, 0, key);

  if (!fromPanel.tabs.length) {
    // The moved key is already out of fromPanel.tabs, so closePanel won't release
    // it (no push-drop / editor-dispose for the tab we're keeping alive).
    closePanel(fromPanel);
  } else if (wasActive) {
    activateTab(fromPanel, fromPanel.tabs[Math.min(fi, fromPanel.tabs.length - 1)]);
  } else {
    renderPaneTabs(fromPanel);
  }

  setFocusedPanel(toPanel.id);
  activateTab(toPanel, key); // mounts the moved tab in its new pane + saveLayout
  saveLayout();
}

// newDraftTab always appends a fresh pending "New Chat" tab and activates it —
// even when the active tab is already a draft (so several can coexist).
// newDraftTab opens a fresh draft tab; `opts.dir` pins the folder the chat will
// start in (Files → "Open Chat here").
function newDraftTab(panel, opts = {}) {
  const key = newDraftKey();
  if (opts.dir) draftDirs.set(key, opts.dir);
  resetPickerSquad(panel, opts.squad);
  panel.tabs.push(key);
  activateTab(panel, key);
}

// updatePaneTabsForSession refreshes tabs on every pane holding a session
// (used when a title changes after a turn / rename).
function updatePaneTabsForSession(sessionId) {
  for (const p of panelsWithTab(sessionId)) renderPaneTabs(p);
}

// updatePaneTabsForSession refreshes tabs on every pane holding a session
// (used when a title changes after a turn / rename).
function updatePaneTabsForSession(sessionId) {
  for (const p of panelsWithTab(sessionId)) renderPaneTabs(p);
}

// setComposerReadOnly disables a pane's composer when viewing an archived session.
// Archived sessions are view-only; the user must unarchive to chat again.
function setComposerReadOnly(panel, readonly) {
  if (panel.els.composerWrap) panel.els.composerWrap.classList.toggle("archived-readonly", readonly);
  if (panel.els.prompt) {
    panel.els.prompt.disabled = readonly;
    applyComposerPlaceholder(panel);
  }
}

// ─── Context ring ────────────────────────────────────────────────────────────

const CTX_RING_CIRCUMFERENCE = 56.55; // 2π × r(9)
const sessionCtxUsage  = new Map(); // sessionId → {tokens_used, soft_limit, hard_limit, window_tokens}
// sessionTokenAccum keeps a session-wide token total only for the legacy budget
// fallback (a session whose turns persisted no per-agent usage). The live budget
// and per-agent rows are driven by sessionAgentTokens (frozen per-agent cost).
const sessionTokenAccum = new Map(); // sessionId → {prompt: number, output: number}

function setCtxRingSpinning(panel, spinning) {
  if (panel.els.ctxRingSvg) panel.els.ctxRingSvg.classList.toggle("spinning", spinning);
}

// renderCtxRing renders the context-usage ring for a pane, reading the usage of
// the session that pane currently shows.
function renderCtxRing(panel) {
  const e = panel.els;
  if (!e.ctxRingFill || !e.ctxRingSvg || !e.ctxRingWrap) return;
  const usage = sessionCtxUsage.get(panel.sessionId);
  if (!usage || !usage.window_tokens) {
    e.ctxRingFill.style.strokeDashoffset = CTX_RING_CIRCUMFERENCE;
    e.ctxRingSvg.dataset.zone = "ok";
    e.ctxRingWrap.classList.remove("has-data");
    e.ctxRingWrap.dataset.tip = "Context window — click for details";
    return;
  }
  const { tokens_used, soft_limit, hard_limit, window_tokens } = usage;
  const ratio = Math.min(tokens_used / window_tokens, 1);
  const pct = Math.round(ratio * 100);
  e.ctxRingFill.style.strokeDashoffset = CTX_RING_CIRCUMFERENCE * (1 - ratio);
  e.ctxRingSvg.dataset.zone = tokens_used >= hard_limit ? "danger"
    : tokens_used >= soft_limit ? "warn" : "ok";
  e.ctxRingWrap.classList.add("has-data");
  e.ctxRingWrap.dataset.tip = `Context: ${pct}% used — click for more information`;
  if (panel === fp() && window.EnvPanel) EnvPanel.refresh("context");
}

// ctxUsageInfo summarises a session's context use and spend for the context
// popup and the environment panel's Contexte card: null when no usage is known.
function ctxUsageInfo(sessionId) {
  const usage = sessionCtxUsage.get(sessionId);
  if (!usage || !usage.window_tokens) return null;
  const { tokens_used, soft_limit, hard_limit, window_tokens } = usage;
  const ratio = Math.min(tokens_used / window_tokens, 1);
  const agentMap = sessionAgentTokens.get(sessionId);
  let cost = 0;
  if (agentMap && agentMap.size) {
    for (const u of agentMap.values()) cost += (u.cost || 0);
  } else {
    const acc = sessionTokenAccum.get(sessionId) || { prompt: 0, output: 0 };
    cost = usageCostUSD(acc.prompt, acc.output, 0, 0, null);
  }
  const agents = agentMap ? [...agentMap.entries()].sort((a, b) =>
    a[0] === "leader" ? -1 : b[0] === "leader" ? 1 : (b[1].prompt + b[1].output) - (a[1].prompt + a[1].output)
  ) : [];
  return {
    used: tokens_used, max: window_tokens, ratio, pct: Math.round(ratio * 100), cost, agents,
    zone: tokens_used >= hard_limit ? "danger" : tokens_used >= soft_limit ? "warn" : "ok",
  };
}

function renderCtxPopup(panel) {
  const e = panel.els;
  if (!e.ctxPopup) return;
  const sessionId = panel.sessionId;
  const usage = sessionCtxUsage.get(sessionId);
  if (!usage || !usage.window_tokens) {
    e.ctxPopUsed.textContent   = "—";
    e.ctxPopMax.textContent    = "—";
    e.ctxPopPct.textContent    = "—";
    e.ctxPopBudget.textContent = "—";
    if (e.ctxPopAgents) e.ctxPopAgents.hidden = true;
    return;
  }
  const { tokens_used, window_tokens } = usage;
  const ratio = Math.min(tokens_used / window_tokens, 1);
  const pct   = Math.round(ratio * 100);
  e.ctxPopUsed.textContent = tokens_used.toLocaleString();
  e.ctxPopMax.textContent  = window_tokens.toLocaleString();
  e.ctxPopPct.textContent  = `${pct}%`;

  // Budget = sum of the per-agent frozen costs, so the total always equals the
  // sum of the rows below. Each agent's cost was priced at its model's rate at
  // turn time. Only when no per-agent usage exists (fully-legacy session) do we
  // fall back to pricing the rolling-context text estimate at the default rate.
  const agentMap = sessionAgentTokens.get(sessionId);
  let cost = 0;
  if (agentMap && agentMap.size) {
    for (const u of agentMap.values()) cost += (u.cost || 0);
  } else {
    const acc = sessionTokenAccum.get(sessionId) || { prompt: 0, output: 0 };
    cost = usageCostUSD(acc.prompt, acc.output, 0, 0, null);
  }
  e.ctxPopBudget.textContent = cost > 0 ? `$${cost.toFixed(4)}` : "—";

  // Per-agent breakdown
  const agentsEl = e.ctxPopAgents;
  if (agentsEl) {
    if (!agentMap || agentMap.size === 0) {
      agentsEl.hidden = true;
    } else {
      agentsEl.hidden = false;
      agentsEl.innerHTML = "";
      const entries = [...agentMap.entries()].sort((a, b) =>
        a[0] === "leader" ? -1 : b[0] === "leader" ? 1 : (b[1].prompt + b[1].output) - (a[1].prompt + a[1].output)
      );
      for (const [name, u] of entries) {
        const row = document.createElement("div");
        row.className = "ctx-pop-agent-row";
        const nameEl = document.createElement("span");
        nameEl.className = "ctx-pop-agent-name";
        nameEl.textContent = name;
        const costEl = document.createElement("span");
        costEl.className = "ctx-pop-agent-cost";
        costEl.textContent = `$${(u.cost || 0).toFixed(4)}`;
        row.appendChild(nameEl);
        row.appendChild(costEl);
        agentsEl.appendChild(row);
      }
    }
  }
}

// fetchUsageEstimate fetches a server-side token/cost estimate for a cold
// session (no real-time SSE data yet) and seeds the ring + popup.
async function fetchUsageEstimate(sessionId) {
  try {
    const res = await apiFetch(`/api/sessions/${sessionId}/usage-estimate`);
    if (!res.ok) return;
    const data = await res.json();
    if (!data.tokens_used && !data.prompt_total) return;
    // Only seed if real-time events haven't already populated the maps.
    if (!sessionCtxUsage.has(sessionId)) {
      sessionCtxUsage.set(sessionId, {
        tokens_used:   data.tokens_used   || 0,
        window_tokens: data.window_tokens || 0,
        soft_limit:    data.soft_limit    || 0,
        hard_limit:    data.hard_limit    || 0,
      });
    }
    if (!sessionTokenAccum.has(sessionId)) {
      sessionTokenAccum.set(sessionId, {
        prompt: data.prompt_total || 0,
        output: data.output_total || 0,
      });
    }
    // Restore the per-agent cost breakdown (lost on reload otherwise, since it
    // is built only from live turn_usage events). The server replays the
    // persisted per-turn usage here, including the frozen cost (priced at each
    // turn's own rate), so the restored budget matches what was billed.
    if (data.agents && !sessionAgentTokens.has(sessionId)) {
      const m = new Map();
      for (const [name, u] of Object.entries(data.agents)) {
        m.set(name, { prompt: u.prompt || 0, output: u.output || 0, cost: u.cost || 0 });
      }
      if (m.size > 0) sessionAgentTokens.set(sessionId, m);
    }
    for (const p of panelsForSession(sessionId)) {
      renderCtxRing(p);
      if (p.els.ctxPopup && !p.els.ctxPopup.hasAttribute("hidden")) renderCtxPopup(p); if (p === fp() && window.EnvPanel) EnvPanel.refresh("context");
    }
  } catch (e) {
    console.error("failed to fetch usage estimate:", e);
  }
}

function openCtxPopup(panel) {
  panel = panel || fp();
  if (!panel || !panel.els.ctxPopup) return;
  renderCtxPopup(panel);
  panel.els.ctxPopup.removeAttribute("hidden");
}

function closeCtxPopup(panel) {
  panel = panel || fp();
  if (!panel || !panel.els.ctxPopup) return;
  panel.els.ctxPopup.setAttribute("hidden", "");
}

// ─── Per-session transcript containers ──────────────────────────────────────
// Each session owns a detached <div style="display:contents"> that holds its
// transcript DOM. Only one is mounted inside els.transcript at a time. This
// preserves in-progress streaming DOM when the user switches sessions.

const sessionContainers = new Map();

function getContainer(sessionId) {
  if (!sessionContainers.has(sessionId)) {
    const div = document.createElement("div");
    div.style.display = "contents";
    sessionContainers.set(sessionId, div);
  }
  return sessionContainers.get(sessionId);
}

// ─── Monaco editor tabs ───────────────────────────────────────────────────────
// A third pane-tab kind ("file#<abs>") opens a file in an embedded Monaco
// editor next to chat-session tabs. One editor instance is lazily created per
// pane (panel._editor); a per-file model (editorModels) holds the content and
// edit history, so switching tabs preserves unsaved edits. Files are saved to
// disk via PUT /api/file (Ctrl+S or the Save button).

const EDITOR_TAB_PREFIX = "file#";
function isEditorTab(key) { return typeof key === "string" && key.startsWith(EDITOR_TAB_PREFIX); }
function editorPathOf(key) { return key.slice(EDITOR_TAB_PREFIX.length); }
function editorKey(abs) { return EDITOR_TAB_PREFIX + abs; }
function baseName(p) { const s = String(p).replace(/\/+$/, ""); const i = s.lastIndexOf("/"); return i >= 0 ? s.slice(i + 1) : s; }
function dirOf(p) { const s = String(p).replace(/\/+$/, ""); const i = s.lastIndexOf("/"); return i > 0 ? s.slice(0, i) : (i === 0 ? "/" : ""); }

const editorModels = new Map(); // absPath → monaco.ITextModel
const editorDirty  = new Map(); // absPath → bool (unsaved changes)
const editorStale  = new Map(); // absPath → bool (agent changed file on disk while we held unsaved edits)
const editorRoots  = new Map(); // absPath → the Folders-panel ROOT dir the file was opened from
const editorApplyingExternal = new Set(); // absPaths currently being refreshed from disk (suppress dirty marking)

// extension → Monaco language id (best-effort; unknown → plaintext).
const EDITOR_LANGS = {
  go: "go", js: "javascript", mjs: "javascript", cjs: "javascript", jsx: "javascript",
  ts: "typescript", tsx: "typescript", html: "html", htm: "html", css: "css",
  scss: "scss", sass: "scss", less: "less", json: "json", jsonc: "json",
  md: "markdown", markdown: "markdown", py: "python", rs: "rust", rb: "ruby",
  java: "java", c: "c", h: "c", cpp: "cpp", cc: "cpp", hpp: "cpp", cs: "csharp",
  php: "php", swift: "swift", kt: "kotlin", sh: "shell", bash: "shell", zsh: "shell",
  yml: "yaml", yaml: "yaml", toml: "ini", ini: "ini", cfg: "ini", conf: "ini",
  sql: "sql", xml: "xml", svg: "xml", proto: "proto", lua: "lua", r: "r",
  dockerfile: "dockerfile", makefile: "makefile", txt: "plaintext", log: "plaintext",
};
function langForPath(abs) {
  const name = baseName(abs).toLowerCase();
  if (name === "dockerfile" || name.startsWith("dockerfile.")) return "dockerfile";
  if (name === "makefile") return "makefile";
  if (name === "go.mod" || name === "go.sum") return "plaintext";
  const dot = name.lastIndexOf(".");
  if (dot <= 0) return "plaintext";
  return EDITOR_LANGS[name.slice(dot + 1)] || "plaintext";
}

// Map the active app theme to a Monaco theme — from its declared color-scheme
// (themeIsLight), not its name: the default light theme is called "terracotta".
function monacoTheme() {
  return themeIsLight() ? "vs" : "vs-dark";
}

// ensureMonaco lazily injects the vendored AMD loader and resolves once
// window.monaco is ready. Cached so it loads at most once.
let _monacoPromise = null;
function ensureMonaco() {
  if (_monacoPromise) return _monacoPromise;
  _monacoPromise = new Promise((resolve, reject) => {
    if (window.monaco && window.monaco.editor) { resolve(window.monaco); return; }
    const vsBase = new URL("assets/monaco/vs", document.baseURI).href.replace(/\/$/, "");
    // Monaco ≥ 0.54 resolves its language workers itself (the hashed
    // `vs/assets/<label>.worker-<hash>.js` files) via the AMD loader's `toUrl`,
    // relative to the configured `vs` base below — already absolute + same-origin,
    // so it works under a BasePath without the old blob-worker indirection.
    // We must therefore NOT define a custom `MonacoEnvironment.getWorkerUrl`
    // (the pre-0.54 `base/worker/workerMain.js` it pointed at no longer exists,
    // and overriding it would break every language worker). Leave it undefined.
    const loader = document.createElement("script");
    loader.src = vsBase + "/loader.js";
    loader.onload = () => {
      try {
        window.require.config({ paths: { vs: vsBase } });
        window.require(["vs/editor/editor.main"], () => resolve(window.monaco));
      } catch (e) { reject(e); }
    };
    loader.onerror = () => reject(new Error("failed to load Monaco loader.js"));
    document.head.appendChild(loader);
  });
  return _monacoPromise;
}

// ensureEditorModel fetches a file's content (once) and returns its Monaco model.
async function ensureEditorModel(monaco, abs) {
  if (editorModels.has(abs)) return editorModels.get(abs);
  const res = await apiFetch(`/api/file?path=${encodeURIComponent(abs)}&session=${encodeURIComponent(activeSessionId || "")}`);
  const text = res.ok ? await res.text() : "";
  const model = monaco.editor.createModel(text, langForPath(abs), monaco.Uri.file(abs));
  editorModels.set(abs, model);
  editorDirty.set(abs, false);
  model.onDidChangeContent(() => {
    if (editorApplyingExternal.has(abs)) return; // disk refresh, not a user edit
    if (!editorDirty.get(abs)) {
      editorDirty.set(abs, true);
      for (const p of panelsWithTab(editorKey(abs))) renderPaneTabs(p);
    }
  });
  return model;
}

// mountEditor shows the file `abs` in `panel`'s Monaco editor, creating the
// per-pane editor instance on first use.
async function mountEditor(panel, abs) {
  const monaco = await ensureMonaco();
  // The tab may have been switched away while Monaco/content loaded.
  if (panel.activeTab !== editorKey(abs)) return;
  if (!panel._editor) {
    panel._editor = monaco.editor.create(panel.els.editorHost, {
      automaticLayout: true,
      theme: monacoTheme(),
      fontSize: 13,
      minimap: { enabled: true },
      scrollBeyondLastLine: false,
    });
    panel._editor.addCommand(monaco.KeyMod.CtrlCmd | monaco.KeyCode.KeyS, () => {
      const key = panel.activeTab;
      if (isEditorTab(key)) saveEditor(panel, editorPathOf(key));
    });
  }
  const model = await ensureEditorModel(monaco, abs);
  if (panel.activeTab !== editorKey(abs)) return;
  panel._editor.setModel(model);
  panel._editor.layout();
  if (panel.els.editorPath) {
    panel.els.editorPath.textContent = abs;
    panel.els.editorPath.setAttribute("data-tip", abs);
  }
  updateEditorStaleUI(panel);
  panel._editor.focus();
  // Anchor the Folders panel to the ROOT this file was opened from. The editor
  // tab carries no chat session,
  // so without this the panel would fall back to the global root. Fall back to
  // the file's own directory when the open-time root is unknown (layout restore).
  if (focusedPanelId === panel.id && !foldersCollapsed()) {
    const root = editorRoots.get(abs) || dirOf(abs);
    if (root && root !== foldersDir) loadFolder(root);
  }
}

// saveEditor writes the model's current content to disk via PUT /api/file.
async function saveEditor(panel, abs) {
  const model = editorModels.get(abs);
  if (!model) return;
  if (panel.els.editorSave) panel.els.editorSave.classList.add("saving");
  try {
    const res = await apiFetch(`/api/file`, {
      method: "PUT",
      body: JSON.stringify({ path: abs, content: model.getValue(), session: activeSessionId || "" }),
    });
    if (!res.ok) {
      const body = await res.json().catch(() => ({}));
      setStatus(panel, tr("app.editor.saveFailed", { error: (body.error || res.status) }));
      return;
    }
    editorDirty.set(abs, false);
    editorStale.delete(abs);
    for (const p of panelsWithTab(editorKey(abs))) { renderPaneTabs(p); updateEditorStaleUI(p); }
    setStatus(panel, tr("app.editor.saved", { name: baseName(abs) }));
    setTimeout(() => { if ((sessionStatus.get(panel.sessionId) || "") === "") setStatus(panel, ""); }, 1500);
  } catch (e) {
    setStatus(panel, tr("app.editor.saveFailed", { error: e }));
  } finally {
    if (panel.els.editorSave) panel.els.editorSave.classList.remove("saving");
  }
}

// disposeEditor drops a closed file's model + dirty flag (called from closeTab).
function disposeEditor(abs) {
  const model = editorModels.get(abs);
  if (model) model.dispose();
  editorModels.delete(abs);
  editorDirty.delete(abs);
  editorStale.delete(abs);
  editorRoots.delete(abs);
}

// paneShowingEditor returns the pane whose Monaco instance currently displays
// the file `abs` (its editor tab is active), or null when no pane shows it
// (the tab may be open but backgrounded, or not open at all).
function paneShowingEditor(abs) {
  const key = editorKey(abs);
  return panels.find(p => p._editor && p.activeTab === key) || null;
}

// reloadEditorFromDisk replaces an open editor model's content with the current
// on-disk version, preserving cursor/scroll and *without* marking the tab dirty.
// Used both for the silent auto-refresh and the manual "Reload" of a stale tab.
async function reloadEditorFromDisk(abs) {
  const model = editorModels.get(abs);
  if (!model) return;
  const res = await apiFetch(`/api/file?path=${encodeURIComponent(abs)}&session=${encodeURIComponent(activeSessionId || "")}`);
  const text = res.ok ? await res.text() : "";
  if (text === model.getValue()) { // no real change — just clear any stale flag
    editorStale.delete(abs);
    editorDirty.set(abs, false);
    for (const p of panelsWithTab(editorKey(abs))) renderPaneTabs(p);
    return;
  }
  const pane = paneShowingEditor(abs);
  const view = pane && pane._editor ? pane._editor.saveViewState() : null;
  editorApplyingExternal.add(abs);
  try {
    // Full-range replace keeps the model identity (and undo stack) rather than
    // setValue's hard reset, so the editor reflows in place.
    model.pushEditOperations([], [{ range: model.getFullModelRange(), text }], () => null);
  } finally {
    editorApplyingExternal.delete(abs);
  }
  if (pane && pane._editor && view) pane._editor.restoreViewState(view);
  editorDirty.set(abs, false);
  editorStale.delete(abs);
  for (const p of panelsWithTab(editorKey(abs))) { renderPaneTabs(p); updateEditorStaleUI(p); }
}

// onAgentFileChanged reacts to a `file_changed` SSE event (the agent wrote to a
// file on disk). If we have that file open in an editor tab: refresh it live
// when there are no unsaved edits, otherwise flag it stale so the user can
// reload (or keep their edits) without us silently clobbering their work.
function onAgentFileChanged(abs) {
  if (abs) refreshFilePreviewFor(abs);
  if (!abs || !editorModels.has(abs)) return;
  if (editorDirty.get(abs)) {
    editorStale.set(abs, true);
    for (const p of panelsWithTab(editorKey(abs))) updateEditorStaleUI(p);
    return;
  }
  reloadEditorFromDisk(abs);
}

// updateEditorStaleUI toggles the "changed on disk" banner for a pane whose
// active editor tab has been flagged stale (unsaved-edits collision case).
function updateEditorStaleUI(panel) {
  const bar = panel.els.editorStale;
  if (!bar) return;
  const key = panel.activeTab;
  const stale = isEditorTab(key) && editorStale.get(editorPathOf(key));
  bar.hidden = !stale;
}

// openFileInEditor opens a Folders-panel file (relative to foldersDir) as an
// editor tab. If already open anywhere it focuses that tab; otherwise it opens
// in the focused pane (replacing an active draft slot when present).
// absForRel resolves a Folders-panel entry path (relative to the panel's
// current dir) to an absolute host path.
function absForRel(rel) {
  if (String(rel).startsWith("/")) return rel; // already absolute (e.g. from the Modifications card)
  const root = (foldersDir || "").replace(/\/+$/, "");
  return root ? root + "/" + rel : "/" + rel;
}

function openFileInEditor(rel) {
  const abs = absForRel(rel);
  const key = editorKey(abs);
  // Remember the Folders-panel ROOT this file was opened from, so when the
  // (sessionless) editor tab is activated the panel stays anchored to that dir
  // instead of snapping back to the global "no session" root (where omnis-server
  // was started). Only set on first open — a later refocus keeps the original.
  if (!editorRoots.has(abs)) editorRoots.set(abs, foldersDir || "");
  const existing = panelsWithTab(key)[0];
  if (existing) { setFocusedPanel(existing.id); activateTab(existing, key); return; }
  const panel = focusedPanel() || panels[0];
  if (!panel) return;
  if (!panel.tabs.includes(key)) {
    const ai = panel.tabs.indexOf(panel.activeTab);
    if (isDraft(panel.activeTab) && ai !== -1) panel.tabs[ai] = key;
    else panel.tabs.push(key);
  }
  activateTab(panel, key);
}

// Keep open editors' (and terminals') theme in sync with the app theme
// (settings/prefs.js toggles the <html> data-theme attribute).
new MutationObserver(() => {
  if (window.monaco && window.monaco.editor) window.monaco.editor.setTheme(monacoTheme());
  const theme = xtermTheme();
  for (const entry of termTabs.values()) { try { entry.term.options.theme = theme; } catch (_) {} }
}).observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme"] });

// ─── Terminal dock (xterm.js + PTY WebSocket) ─────────────────────────────────
// Terminals are part of the chat view (Claude Desktop style): each chat session
// owns its terminals, shown in #term-dock — the chat's right column, docked with
// the environment panel by placeEnvPanel and replacing it while shown. The dock
// shows the focused session's terminals; another session's keep running in the
// background. Drafts and editor tabs (no session) share the "" context. Each is
// a real interactive shell over a WebSocket to /api/terminal/ws (PTY-backed on
// the server), so none survives a page reload; a session's are closed when it is
// deleted or archived.

let termSeq = 0;
const termTabs = new Map(); // term key → { term, fit, ws, host, opened, cwd }
const termOpts = new Map(); // term key → { sid, cwd, label } resolved at open time
const termCtxs = new Map(); // context (session id, "" with none) → { keys, active, open, seq }
const TERM_DOCK_W_KEY = "agent_term_dock_w";

function termContext() { return activeSessionId || ""; }
function termCtx(ctx) {
  let c = termCtxs.get(ctx);
  if (!c) { c = { keys: [], active: null, open: false, seq: 0 }; termCtxs.set(ctx, c); }
  return c;
}
function termShown() { return document.body.classList.contains("term-shown"); }

let termDockEl = null;
function termDockNode() { return termDockEl || (termDockEl = document.getElementById("term-dock")); }

// themeIsLight reports whether the active theme is a light one, from the
// color-scheme every theme declares (features/common.css defaults to dark).
function themeIsLight() {
  return (getComputedStyle(document.documentElement).colorScheme || "").trim().split(/\s+/)[0] === "light";
}

// cssHex resolves a CSS colour expression (a var(--token) chain included) to
// #rrggbb through a probe element's computed colour.
function cssHex(expr, fallback) {
  const probe = document.createElement("span");
  probe.style.display = "none";
  probe.style.color = expr;
  document.body.appendChild(probe);
  const m = getComputedStyle(probe).color.match(/\d+(\.\d+)?/g);
  probe.remove();
  if (!m || m.length < 3) return fallback;
  return "#" + m.slice(0, 3).map((v) => Math.round(+v).toString(16).padStart(2, "0")).join("");
}

// ANSI palette for a light background (VS Code's light terminal colours): the
// xterm.js defaults are tuned for a dark one, where yellow and white all but
// vanish on white.
const XTERM_LIGHT_ANSI = {
  black: "#000000", red: "#cd3131", green: "#107c10", yellow: "#949800",
  blue: "#0451a5", magenta: "#bc05bc", cyan: "#0598bc", white: "#555555",
  brightBlack: "#666666", brightRed: "#cd3131", brightGreen: "#14ce14", brightYellow: "#b5ba00",
  brightBlue: "#0451a5", brightMagenta: "#bc05bc", brightCyan: "#0598bc", brightWhite: "#a5a5a5",
};

// xtermTheme builds the terminal's colours from the active app theme: the chat's
// background and text, an accent-tinted selection, and a light or dark palette.
function xtermTheme() {
  const light = themeIsLight();
  const bg = cssHex("var(--bg)", light ? "#ffffff" : "#1e1e1e");
  const fg = cssHex("var(--text)", light ? "#1e1e1e" : "#e6e6e6");
  const accent = cssHex("var(--accent)", "#4a9eff");
  return {
    background: bg, foreground: fg, cursor: fg, cursorAccent: bg,
    selectionBackground: accent + (light ? "40" : "66"),
    ...(light ? XTERM_LIGHT_ANSI : {}),
  };
}

// ensureXterm lazily injects the vendored xterm.js + fit addon + stylesheet
// (served at assets/xterm/… like the vendored Monaco). Cached so it loads once.
let _xtermPromise = null;
function ensureXterm() {
  if (_xtermPromise) return _xtermPromise;
  _xtermPromise = new Promise((resolve, reject) => {
    if (window.Terminal && window.FitAddon) { resolve(); return; }
    const base = new URL("assets/xterm", document.baseURI).href.replace(/\/$/, "");
    const css = document.createElement("link");
    css.rel = "stylesheet";
    css.href = base + "/xterm.css";
    document.head.appendChild(css);
    const load = (src) => new Promise((res, rej) => {
      const s = document.createElement("script");
      s.src = src; s.onload = res; s.onerror = () => rej(new Error("failed to load " + src));
      document.head.appendChild(s);
    });
    load(base + "/xterm.js")
      .then(() => load(base + "/xterm-addon-fit.js"))
      .then(resolve)
      .catch(reject);
  });
  return _xtermPromise;
}

function termWsUrl(opts, wsToken) {
  const u = new URL("api/terminal/ws", document.baseURI);
  u.protocol = location.protocol === "https:" ? "wss:" : "ws:";
  if (opts && opts.sid) u.searchParams.set("session", opts.sid);
  if (opts && opts.cwd) u.searchParams.set("cwd", opts.cwd);
  // Only a short-lived, single-use terminal token rides in the URL — never the
  // long-lived master token (which would leak via history / proxy logs).
  if (wsToken) u.searchParams.set("token", wsToken);
  return u.href;
}

// mintTerminalToken exchanges the master bearer token (sent in the POST's auth
// header) for a short-lived, single-use terminal token safe to put in the WS URL.
// Returns "" in unauthenticated mode (empty server token) or on failure, in which
// case the handshake proceeds tokenless (accepted only when the server also has
// no token).
async function mintTerminalToken() {
  try {
    const r = await apiFetch("/api/terminal/token", { method: "POST" });
    if (!r.ok) return "";
    const j = await r.json();
    return j.token || "";
  } catch {
    return "";
  }
}

function sendTermResize(entry) {
  if (!entry || !entry.ws || entry.ws.readyState !== WebSocket.OPEN) return;
  const t = entry.term;
  if (t.cols > 0 && t.rows > 0) entry.ws.send(JSON.stringify({ cols: t.cols, rows: t.rows }));
}

function fitTerm(entry) {
  try { entry.fit.fit(); } catch (_) {}
  sendTermResize(entry);
}

// createTerminal builds the xterm instance + WebSocket for a terminal (once).
async function createTerminal(key) {
  await ensureXterm();
  if (termTabs.has(key)) return termTabs.get(key);
  const opts = termOpts.get(key) || {};
  const host = document.createElement("div");
  host.className = "term-instance";
  const term = new window.Terminal({
    cursorBlink: true,
    fontSize: 13,
    fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Consolas, "Liberation Mono", monospace',
    theme: xtermTheme(),
    scrollback: 5000,
  });
  const fit = new window.FitAddon.FitAddon();
  term.loadAddon(fit);
  // NOTE: do NOT term.open(host) here — the host is still detached, and xterm
  // initialised on a 0×0 element renders nothing (a blank pane where even the
  // shell prompt and error text are invisible). open() happens in
  // mountDockTerminal once the host is attached to the visible dock.

  const wsToken = await mintTerminalToken();
  const ws = new WebSocket(termWsUrl(opts, wsToken));
  ws.binaryType = "arraybuffer";
  const entry = { term, fit, ws, host, opened: false, cwd: "" };
  termTabs.set(key, entry);

  const enc = new TextEncoder();
  ws.onopen = () => sendTermResize(entry);
  ws.onmessage = (ev) => {
    // Binary frames are raw PTY output; text frames are control JSON (the
    // shell's cwd, remembered on the entry).
    if (ev.data instanceof ArrayBuffer) { term.write(new Uint8Array(ev.data)); return; }
    try {
      const m = JSON.parse(ev.data);
      if (m && typeof m.cwd === "string") { entry.cwd = m.cwd; return; }
    } catch (_) { /* not control JSON — fall through to write as text */ }
    term.write(ev.data);
  };
  ws.onclose = () => term.write("\r\n\x1b[2m[terminal session ended]\x1b[0m\r\n");
  ws.onerror = () => term.write("\r\n\x1b[31m[terminal connection error]\x1b[0m\r\n");
  term.onData((d) => { if (ws.readyState === WebSocket.OPEN) ws.send(enc.encode(d)); });
  term.onResize(() => sendTermResize(entry));
  return entry;
}

// mountDockTerminal shows terminal `key` in the dock, creating it on first use.
async function mountDockTerminal(key, focus) {
  let entry;
  try { entry = await createTerminal(key); }
  catch (e) { const p = fp(); if (p) setStatus(p, tr("app.terminal.loadFailed", { error: e })); return; }
  const c = termCtxs.get(termContext());
  if (!c || c.active !== key || !termShown()) return; // switched away while xterm loaded
  const host = termDockNode().querySelector(".term-dock-host");
  if (entry.host.parentNode !== host) host.replaceChildren(entry.host);
  // Open xterm only once, and only now that the host is attached + visible so
  // the renderer measures real dimensions (see the NOTE in createTerminal).
  if (!entry.opened) { entry.term.open(entry.host); entry.opened = true; }
  requestAnimationFrame(() => {
    fitTerm(entry);
    if (focus) entry.term.focus();
  });
}

// renderTermDockTabs draws the dock's terminal tabs for context `c`.
function renderTermDockTabs(c) {
  const strip = termDockNode().querySelector(".term-dock-tabs");
  strip.replaceChildren();
  if (!c) return;
  for (const key of c.keys) {
    const tab = document.createElement("div");
    tab.className = "term-dock-tab" + (key === c.active ? " active" : "");
    tab.setAttribute("role", "tab");
    tab.setAttribute("aria-selected", String(key === c.active));
    const name = document.createElement("span");
    name.textContent = (termOpts.get(key) || {}).label || tr("term.label");
    const close = document.createElement("button");
    close.type = "button";
    close.className = "term-dock-tab-close";
    close.setAttribute("aria-label", tr("term.close"));
    close.setAttribute("data-tip", tr("term.close"));
    close.innerHTML = `<svg width="10" height="10" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.6" stroke-linecap="round" aria-hidden="true"><path d="M6 6l12 12M18 6L6 18"/></svg>`;
    close.addEventListener("click", (e) => { e.stopPropagation(); closeDockTerminal(key); });
    tab.addEventListener("click", () => { c.active = key; syncTermDock({ focus: true }); });
    tab.append(name, close);
    strip.appendChild(tab);
  }
}

// syncTermDock shows the focused session's terminals when it has the dock open,
// else the environment panel (or nothing) takes the right column back. Called
// whenever the focused session changes (setFocusedPanel) and after any change.
function syncTermDock({ focus = false } = {}) {
  const dock = termDockNode();
  if (!dock) return;
  const c = termCtxs.get(termContext());
  const show = !!(c && c.open && c.keys.length);
  const was = termShown();
  document.body.classList.toggle("term-shown", show);
  for (const b of document.querySelectorAll(".pane-term-btn")) b.classList.toggle("active", show);
  const envOpen = !!(window.EnvPanel && EnvPanel.isOpen());
  for (const b of document.querySelectorAll(".pane-env-btn")) b.classList.toggle("active", !show && envOpen);
  renderTermDockTabs(show ? c : null);
  if (show) mountDockTerminal(c.active, focus);
  else dock.querySelector(".term-dock-host").replaceChildren();
  if (show !== was) layoutWidths();
}

// openDockTerminal adds a terminal to the focused session and shows the dock.
// `opts.cwd` starts it in that folder (Files → Open Terminal here); otherwise it
// starts in the session's working folder.
function openDockTerminal(opts) {
  hideFilePreviewState();
  const ctx = termContext();
  const c = termCtx(ctx);
  const key = "term#" + (++termSeq);
  c.seq += 1;
  termOpts.set(key, {
    ...(opts && opts.cwd ? { cwd: opts.cwd } : { sid: ctx }),
    label: c.seq === 1 ? tr("term.label") : tr("term.labelN", { n: c.seq }),
  });
  c.keys.push(key);
  c.active = key;
  c.open = true;
  syncTermDock({ focus: true });
}

// toggleTermDock is the pane toolbar's terminal button: hide the dock, or show
// the session's terminals (opening the first one).
function toggleTermDock() {
  const c = termCtx(termContext());
  if (c.open && c.keys.length) { c.open = false; syncTermDock(); return; }
  if (!c.keys.length) { openDockTerminal(); return; }
  hideFilePreviewState();
  c.open = true;
  syncTermDock({ focus: true });
}

function hideTermDock() {
  const c = termCtxs.get(termContext());
  if (c) c.open = false;
  syncTermDock();
}

function disposeTerminal(key) {
  const entry = termTabs.get(key);
  termOpts.delete(key);
  if (!entry) return;
  try { entry.ws.close(); } catch (_) {}
  try { entry.term.dispose(); } catch (_) {}
  if (entry.host && entry.host.parentNode) entry.host.parentNode.removeChild(entry.host);
  termTabs.delete(key);
}

// closeDockTerminal ends one terminal; the dock hides with the last one.
function closeDockTerminal(key) {
  for (const c of termCtxs.values()) {
    const i = c.keys.indexOf(key);
    if (i === -1) continue;
    c.keys.splice(i, 1);
    if (c.active === key) c.active = c.keys[Math.min(i, c.keys.length - 1)] || null;
    if (!c.keys.length) { c.open = false; c.seq = 0; }
  }
  disposeTerminal(key);
  syncTermDock({ focus: true });
}

// disposeSessionTerminals ends a session's terminals (deleted or archived).
function disposeSessionTerminals(sid) {
  const c = termCtxs.get(sid);
  if (!c) return;
  termCtxs.delete(sid);
  for (const key of c.keys) disposeTerminal(key);
  syncTermDock();
}

// refitVisibleTerminals re-fits the shown terminal's grid (after a pane, window
// or dock resize) and pushes the new size to the PTY so programs re-wrap.
function refitVisibleTerminals() {
  if (!termShown()) return;
  const c = termCtxs.get(termContext());
  const entry = c && termTabs.get(c.active);
  if (entry && entry.opened) fitTerm(entry);
}

// wireTermDock binds the dock's header buttons and its resize handle (the left
// edge; the width persists per browser).
function wireTermDock() {
  const dock = termDockNode();
  if (!dock) return;
  const saved = localStorage.getItem(TERM_DOCK_W_KEY);
  if (saved) document.documentElement.style.setProperty("--term-dock-w", saved);
  dock.querySelector(".term-dock-new").addEventListener("click", () => openDockTerminal());
  dock.querySelector(".term-dock-close").addEventListener("click", hideTermDock);
  const grip = dock.querySelector(".term-dock-resize");
  grip.addEventListener("mousedown", (e) => {
    e.preventDefault();
    const pane = dock.parentElement;
    const right = dock.getBoundingClientRect().right;
    let frame = 0;
    const move = (ev) => {
      const max = Math.max(320, pane.getBoundingClientRect().width - PANE_MIN_W);
      const w = Math.round(Math.min(max, Math.max(320, right - ev.clientX)));
      document.documentElement.style.setProperty("--term-dock-w", w + "px");
      if (!frame) frame = requestAnimationFrame(() => { frame = 0; refitVisibleTerminals(); });
    };
    const up = () => {
      document.removeEventListener("mousemove", move);
      document.removeEventListener("mouseup", up);
      grip.classList.remove("is-dragging");
      document.body.classList.remove("resizing");
      document.body.style.userSelect = "";
      const w = getComputedStyle(document.documentElement).getPropertyValue("--term-dock-w").trim();
      if (w) localStorage.setItem(TERM_DOCK_W_KEY, w);
      refitVisibleTerminals();
    };
    grip.classList.add("is-dragging");
    document.body.classList.add("resizing");
    document.body.style.userSelect = "none";
    document.addEventListener("mousemove", move);
    document.addEventListener("mouseup", up);
  });
}

// ─── File preview dock ──────────────────────────────────────────────────────
// A file the conversation produced (a Markdown report, an image, a PDF, a
// script…) opens in the chat's right column, Claude Desktop style: docked with
// the environment panel by placeEnvPanel and replacing it — and the terminal —
// while shown. One file per session (previewCtxs: session id → {path, open,
// source}); switching sessions shows that session's preview, if any. The
// content is read through GET /api/file (the same host-file route as @file
// links), so it follows the file on disk: a `file_changed` event for the shown
// path re-renders it.
const FILE_DOCK_W_KEY = "agent_file_dock_w";
const PREVIEW_TEXT_MAX = 2 * 1024 * 1024; // larger text files: download only
const PREVIEW_IMAGE_EXT = new Set(["png", "jpg", "jpeg", "gif", "webp", "svg", "bmp", "ico", "avif"]);
const PREVIEW_MD_EXT = new Set(["md", "markdown", "mdown", "mkd"]);
const PREVIEW_HTML_EXT = new Set(["html", "htm"]);
// Binary formats there is no in-browser preview for: offered as a download.
const PREVIEW_BINARY_EXT = new Set(["docx", "doc", "xlsx", "xls", "pptx", "ppt", "odt", "ods", "odp",
  "zip", "gz", "tgz", "tar", "bz2", "xz", "7z", "rar", "jar", "exe", "bin", "so", "dll", "dylib",
  "mp3", "mp4", "wav", "ogg", "webm", "mov", "avi", "woff", "woff2", "ttf", "otf", "sqlite", "db", "epub"]);
const previewCtxs = new Map();
let previewSeq = 0;
let previewBlobUrl = null;

let fileDockEl = null;
function fileDockNode() { return fileDockEl || (fileDockEl = document.getElementById("file-dock")); }
function fileShown() { return document.body.classList.contains("file-shown"); }
function previewContext() { return activeSessionId || ""; }

// previewKind decides how a file is shown, from its extension.
function previewKind(path) {
  const name = baseName(path).toLowerCase();
  const dot = name.lastIndexOf(".");
  const ext = dot > 0 ? name.slice(dot + 1) : "";
  if (ext === "pdf") return "pdf";
  if (PREVIEW_IMAGE_EXT.has(ext)) return "image";
  if (PREVIEW_MD_EXT.has(ext)) return "markdown";
  if (PREVIEW_HTML_EXT.has(ext)) return "html";
  if (PREVIEW_BINARY_EXT.has(ext)) return "binary";
  return "text";
}

// previewFile shows `path` (absolute, or relative to the session's folder) in
// the dock for the focused session. The terminal, if open, gives way.
function previewFile(path, sessionId) {
  if (!path) return;
  if (isMobileLayout()) closeNav();
  const sid = sessionId !== undefined ? sessionId : previewContext();
  // Only the focused session's dock is on screen: a preview asked from another
  // session's content (a background tab) opens for the focused one.
  const ctx = sid === previewContext() ? sid : previewContext();
  const c = termCtxs.get(termContext());
  if (c && c.open) { c.open = false; syncTermDock(); }
  previewCtxs.set(ctx, { path, open: true, source: false });
  syncFileDock();
}

// hideFilePreviewState closes the focused session's preview without
// re-rendering (the caller shows something else in the column).
function hideFilePreviewState() {
  const p = previewCtxs.get(previewContext());
  if (p && p.open) { p.open = false; syncFileDock(); }
}

function closeFilePreview() {
  previewCtxs.delete(previewContext());
  syncFileDock();
}

// syncFileDock shows the focused session's preview (or gives the column back).
function syncFileDock() {
  const dock = fileDockNode();
  if (!dock) return;
  const p = previewCtxs.get(previewContext());
  const show = !!(p && p.open);
  const was = fileShown();
  document.body.classList.toggle("file-shown", show);
  if (show) {
    for (const b of document.querySelectorAll(".pane-env-btn")) b.classList.remove("active");
    if (dock.dataset.path !== p.path || dock.dataset.source !== String(!!p.source) || !was) renderFilePreview(p);
  } else {
    dock.dataset.path = "";
    dock.querySelector(".file-dock-body").replaceChildren();
    if (previewBlobUrl) { URL.revokeObjectURL(previewBlobUrl); previewBlobUrl = null; }
    const envOpen = !!(window.EnvPanel && EnvPanel.isOpen());
    for (const b of document.querySelectorAll(".pane-env-btn")) b.classList.toggle("active", !termShown() && envOpen);
  }
  if (show !== was) layoutWidths();
}

// refreshFilePreviewFor re-renders the preview when the agent changed its file.
function refreshFilePreviewFor(abs) {
  const p = previewCtxs.get(previewContext());
  if (!p || !p.open || !fileShown()) return;
  if (p.path === abs) renderFilePreview(p, { keepScroll: true });
}

function previewNote(text, withDownload) {
  const box = document.createElement("div");
  box.className = "file-dock-note";
  const msg = document.createElement("p");
  msg.textContent = text;
  box.appendChild(msg);
  if (withDownload) {
    const b = document.createElement("button");
    b.type = "button";
    b.className = "file-dock-note-btn";
    b.textContent = tr("menu.download");
    b.addEventListener("click", () => fileDockNode().querySelector(".file-dock-download").click());
    box.appendChild(b);
  }
  return box;
}

// renderFilePreview fetches the file and renders it by kind.
async function renderFilePreview(p, { keepScroll = false } = {}) {
  const dock = fileDockNode();
  const body = dock.querySelector(".file-dock-body");
  const mySeq = ++previewSeq;
  const sid = previewContext();
  const name = baseName(p.path) || p.path;
  const kind = previewKind(p.path);
  dock.dataset.path = p.path;
  dock.dataset.source = String(!!p.source);
  dock.dataset.kind = kind;
  dock.querySelector(".file-dock-icon").innerHTML = fileIconSvg(name);
  const nameEl = dock.querySelector(".file-dock-name");
  nameEl.textContent = name;
  nameEl.setAttribute("data-tip", p.path);
  const srcBtn = dock.querySelector(".file-dock-source");
  const canSource = kind === "markdown" || kind === "html" || (kind === "image" && /\.svg$/i.test(name));
  srcBtn.hidden = !canSource;
  srcBtn.classList.toggle("active", !!p.source);
  const label = tr(p.source ? "preview.rendered" : "preview.source");
  srcBtn.setAttribute("data-tip", label);
  srcBtn.setAttribute("aria-label", label);
  const textual = kind === "markdown" || kind === "html" || kind === "text" || (kind === "image" && /\.svg$/i.test(name));
  dock.querySelector(".file-dock-copy").hidden = !textual;
  dock.querySelector(".file-dock-edit").hidden = !textual;
  const scrollTop = keepScroll ? body.scrollTop : 0;
  if (!keepScroll) body.replaceChildren(Object.assign(document.createElement("div"), { className: "file-dock-loading", textContent: tr("preview.loading") }));

  if (kind === "binary") {
    body.replaceChildren(previewNote(tr("preview.noPreview"), true));
    return;
  }
  let res;
  try {
    res = await apiFetch(`/api/file?path=${encodeURIComponent(p.path)}&session=${encodeURIComponent(sid)}`, { cache: "no-store" });
  } catch (_) { res = null; }
  if (mySeq !== previewSeq) return;
  if (!res || !res.ok) {
    body.replaceChildren(previewNote(tr("preview.missing", { path: p.path }), false));
    return;
  }
  const blob = await res.blob();
  if (mySeq !== previewSeq) return;
  if (previewBlobUrl) { URL.revokeObjectURL(previewBlobUrl); previewBlobUrl = null; }

  const view = document.createElement("div");
  view.className = "file-dock-view file-dock-" + kind;
  if ((kind === "image" && !p.source) || kind === "pdf") {
    const type = kind === "pdf" ? "application/pdf" : (/\.svg$/i.test(name) ? "image/svg+xml" : blob.type);
    previewBlobUrl = URL.createObjectURL(type ? blob.slice(0, blob.size, type) : blob);
    if (kind === "pdf") {
      const frame = document.createElement("iframe");
      frame.src = previewBlobUrl;
      frame.title = name;
      view.appendChild(frame);
    } else {
      const img = document.createElement("img");
      img.src = previewBlobUrl;
      img.alt = name;
      view.appendChild(img);
    }
  } else {
    if (blob.size > PREVIEW_TEXT_MAX) {
      body.replaceChildren(previewNote(tr("preview.tooLarge"), true));
      return;
    }
    const text = await blob.text();
    if (mySeq !== previewSeq) return;
    if (text.indexOf("\u0000") !== -1) {
      body.replaceChildren(previewNote(tr("preview.noPreview"), true));
      return;
    }
    dock._text = text;
    if (kind === "markdown" && !p.source) {
      const md = document.createElement("div");
      md.className = "bubble-assistant file-dock-md";
      view.appendChild(md);
      renderMarkdown(md, text);
    } else if (kind === "html" && !p.source) {
      // Sandboxed with no permissions: no scripts, no same-origin access.
      const frame = document.createElement("iframe");
      frame.setAttribute("sandbox", "");
      frame.srcdoc = text;
      frame.title = name;
      view.appendChild(frame);
    } else {
      const pre = document.createElement("pre");
      pre.className = "file-dock-code";
      const lines = text.split("\n");
      if (lines.length > 1 && lines[lines.length - 1] === "") lines.pop();
      const gutter = document.createElement("span");
      gutter.className = "file-dock-gutter";
      gutter.setAttribute("aria-hidden", "true");
      gutter.textContent = lines.map((_, i) => i + 1).join("\n");
      const code = document.createElement("code");
      code.textContent = lines.join("\n");
      pre.append(gutter, code);
      view.appendChild(pre);
    }
  }
  body.replaceChildren(view);
  body.scrollTop = scrollTop;
}

// wireFileDock binds the dock's header buttons and its resize handle.
function wireFileDock() {
  const dock = fileDockNode();
  if (!dock) return;
  const saved = localStorage.getItem(FILE_DOCK_W_KEY);
  if (saved) document.documentElement.style.setProperty("--file-dock-w", saved);
  const cur = () => previewCtxs.get(previewContext());
  dock.querySelector(".file-dock-close").addEventListener("click", closeFilePreview);
  dock.querySelector(".file-dock-source").addEventListener("click", () => {
    const p = cur();
    if (!p) return;
    p.source = !p.source;
    syncFileDock();
  });
  dock.querySelector(".file-dock-download").addEventListener("click", () => {
    const p = cur();
    if (p) downloadHostFile(p.path, baseName(p.path), previewContext() || undefined);
  });
  dock.querySelector(".file-dock-copy").addEventListener("click", () => {
    if (typeof dock._text === "string") { writeClipboard(dock._text); showToast(tr("preview.copied"), "ok"); }
  });
  dock.querySelector(".file-dock-edit").addEventListener("click", () => {
    const p = cur();
    if (p && p.path.startsWith("/")) openFileInEditor(p.path);
  });
  const grip = dock.querySelector(".file-dock-resize");
  grip.addEventListener("mousedown", (e) => {
    e.preventDefault();
    const pane = dock.parentElement;
    const right = dock.getBoundingClientRect().right;
    const move = (ev) => {
      const max = Math.max(320, pane.getBoundingClientRect().width - PANE_MIN_W);
      const w = Math.round(Math.min(max, Math.max(320, right - ev.clientX)));
      document.documentElement.style.setProperty("--file-dock-w", w + "px");
    };
    const up = () => {
      document.removeEventListener("mousemove", move);
      document.removeEventListener("mouseup", up);
      grip.classList.remove("is-dragging");
      document.body.classList.remove("resizing");
      document.body.style.userSelect = "";
      const w = getComputedStyle(document.documentElement).getPropertyValue("--file-dock-w").trim();
      if (w) localStorage.setItem(FILE_DOCK_W_KEY, w);
      layoutWidths();
    };
    grip.classList.add("is-dragging");
    document.body.classList.add("resizing");
    document.body.style.userSelect = "none";
    document.addEventListener("mousemove", move);
    document.addEventListener("mouseup", up);
  });
}

// ─── Helpers ────────────────────────────────────────────────────────────────

// ─── Session permission mode (pastille + menu) ───────────────────────────────

const sessionPermMode = new Map(); // sid → {mode, effective, config_mode, bypass_disabled}
const draftPermModes = new Map();  // draft tab key → chosen mode ("" = follow settings)
let lastPermConfig = { config_mode: "default", bypass_disabled: false };

async function refreshPermMode(sid) {
  try {
    const res = await apiFetch(`/api/sessions/${encodeURIComponent(sid)}/permission-mode`);
    if (!res.ok) return;
    const d = await res.json();
    sessionPermMode.set(sid, d);
    lastPermConfig = { config_mode: d.config_mode || "default", bypass_disabled: !!d.bypass_disabled };
    for (const p of panelsForSession(sid)) renderPermPastille(p);
  } catch (_) { /* pastille stays hidden/stale */ }
}

// permModeInfo returns the pane's active tab's mode state, or null when the tab
// carries no pastille (editor tabs, empty panes).
function permModeInfo(panel) {
  if (!panel) return null;
  const key = panel.activeTab;
  if (key && isDraft(key)) {
    const mode = draftPermModes.get(key) || "";
    return { mode, effective: mode || lastPermConfig.config_mode, config_mode: lastPermConfig.config_mode,
             bypass_disabled: lastPermConfig.bypass_disabled, draft: true };
  }
  if (panel.sessionId && sessionPermMode.has(panel.sessionId)) return sessionPermMode.get(panel.sessionId);
  return null;
}

// renderPickerPerm fills the draft picker's Permissions selector; it reads and
// writes draftPermModes[draftKey] (sent by newChat).
function renderPickerPerm(panel) {
  const sel = panel.els.pickerPerm;
  if (!sel) return;
  const key = panel.activeTab;
  if (!key || !isDraft(key)) return;
  const PM = window.PermMode;
  const cur = draftPermModes.get(key) || "";
  sel.innerHTML = "";
  const add = (value, text) => {
    const o = document.createElement("option");
    o.value = value; o.textContent = text; o.selected = value === cur;
    sel.appendChild(o);
  };
  add("", tr("permmode.follow", { mode: permModeName(lastPermConfig.config_mode) }));
  for (const m of PM.MODES) {
    if (m === "bypassPermissions" && lastPermConfig.bypass_disabled) continue;
    add(m, permModeName(m));
  }
  const tipFor = (v) => v ? tr(PM.modeLabelKey(v))
    : tr("permmode.followDesc", { mode: permModeName(lastPermConfig.config_mode) });
  sel.setAttribute("data-tip", tipFor(cur));
  sel.onchange = () => {
    if (sel.value) draftPermModes.set(key, sel.value); else draftPermModes.delete(key);
    sel.setAttribute("data-tip", tipFor(sel.value));
    renderPermPastille(panel);
  };
}

// refreshPermConfig seeds lastPermConfig (config default + bypass policy) with
// no session, so drafts show the right defaults before any session loads.
async function refreshPermConfig() {
  try {
    const res = await apiFetch("/api/permission-mode");
    if (!res.ok) return;
    const d = await res.json();
    lastPermConfig = { config_mode: d.config_mode || "default", bypass_disabled: !!d.bypass_disabled };
    for (const p of panels) { renderPermPastille(p); if (p.activeTab && isDraft(p.activeTab)) renderPickerPerm(p); }
  } catch (_) { /* keep defaults */ }
}
// After a reload the configured mode may have changed: refetch every cached
// session so pastilles of sessions without an override show the new one.
window.addEventListener("omnis:config-reloaded", () => {
  refreshPermConfig();
  for (const sid of Array.from(sessionPermMode.keys())) refreshPermMode(sid);
});

// permModeName is a mode's display name ("Bypass permissions"); an unknown
// value is shown as is.
function permModeName(mode) {
  const key = window.PermMode.modeNameKey(mode);
  const s = tr(key);
  return s && s !== key ? s : mode;
}

function renderPermPastille(panel) {
  const btn = panel && panel.els.permModeBtn;
  if (!btn) return;
  const info = permModeInfo(panel);
  btn.hidden = !info;
  if (!info) return;
  btn.dataset.mode = info.effective;
  btn.classList.toggle("is-override", !!info.mode);
  const icon = btn.querySelector(".perm-mode-icon");
  if (icon && icon.dataset.mode !== info.effective) {
    icon.innerHTML = window.PermMode.modeIcon(info.effective);
    icon.dataset.mode = info.effective;
  }
  const name = permModeName(info.effective);
  btn.setAttribute("data-tip", tr("permmode.tip", { mode: name }));
  btn.setAttribute("aria-label", tr("permmode.set", { mode: name }));
}

// setPermMode applies a mode ("" = follow settings) to the pane's session, or
// to its draft. Returns true on success.
async function setPermMode(panel, mode) {
  const key = panel.activeTab;
  if (key && isDraft(key)) {
    if (mode) draftPermModes.set(key, mode); else draftPermModes.delete(key);
    renderPermPastille(panel);
    return true;
  }
  const sid = panel.sessionId;
  if (!sid) return false;
  try {
    const res = await apiFetch(`/api/sessions/${encodeURIComponent(sid)}/permission-mode`, {
      method: "PUT", body: JSON.stringify({ mode }),
    });
    const d = await res.json().catch(() => ({}));
    if (!res.ok) {
      const msg = tr("permmode.failed", { reason: d.error || res.statusText });
      appendCommandBubble(msg, true, panel);
      return false;
    }
    sessionPermMode.set(sid, d);
    for (const p of panelsForSession(sid)) renderPermPastille(p);
    return true;
  } catch (e) {
    showToast(tr("permmode.failed", { reason: String(e) }), "err");
    return false;
  }
}

function cyclePermMode(panel) {
  const info = permModeInfo(panel);
  if (!info) return;
  setPermMode(panel, window.PermMode.cycleMode(info.effective, !info.bypass_disabled));
}

function openPermModeMenu(panel) {
  const info = permModeInfo(panel);
  const btn = panel.els.permModeBtn;
  if (!info || !btn) return;
  const PM = window.PermMode;
  const items = [[
    tr("permmode.followName"),
    () => setPermMode(panel, ""),
    { icon: PM.modeIcon(""), checked: info.mode === "",
      tip: tr("permmode.followDesc", { mode: permModeName(info.config_mode) }) },
  ], SEP];
  for (const m of PM.MODES) {
    if (m === "bypassPermissions" && info.bypass_disabled) continue;
    items.push([permModeName(m), () => setPermMode(panel, m),
      { icon: PM.modeIcon(m), checked: info.mode === m, tip: tr(PM.modeLabelKey(m)) }]);
  }
  const r = btn.getBoundingClientRect();
  showFolderCtxMenu({ preventDefault() {}, stopPropagation() {}, clientX: r.left, clientY: r.top }, items);
  const m = ensureFolderCtxMenu();
  m.style.top = Math.max(4, r.top - m.offsetHeight - 6) + "px";
}

function setStatus(panel, s) {
  if (!panel || !panel.els.status) return;
  panel.els.status.textContent = s;
  panel.els.status.classList.toggle("active", s !== "");
}

// fpTranscript returns the focused pane's transcript element (fallback target
// for append helpers that are normally handed an explicit container).
function fpTranscript() {
  const p = fp();
  return p ? p.els.transcript : null;
}

// paneOfNode resolves the panel a DOM node currently lives in (or null when the
// node belongs to a session not mounted in any pane). Used by append helpers to
// scroll the right pane regardless of focus.
// sessionIdOfNode maps a DOM node back to the session whose (possibly detached,
// background-tab) container holds it. Used when paneOfNode can't resolve it.
function sessionIdOfNode(node) {
  if (!node) return null;
  for (const [sid, c] of sessionContainers) {
    if (c.contains(node)) return sid;
  }
  return null;
}

function paneOfNode(node) {
  const root = node && node.closest ? node.closest(".chat-pane") : null;
  return root ? getPanel(root.dataset.panelId) : null;
}

function authHeaders(extra = {}) {
  if (!token) return { ...extra };
  return { ...extra, "Authorization": `Bearer ${token}` };
}

function escHtml(s) {
  return String(s)
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;");
}

// Sticky-bottom autoscroll. The user is "pinned" to the bottom as long as
// their scroll position is within STICK_THRESHOLD_PX of the end. While
// pinned, streaming output keeps the view at the bottom. As soon as they
// scroll up to read earlier content, we stop yanking them back — new tokens
// keep arriving below their viewport without disturbing their position.
// User-initiated actions (send, switch session, load history) call
// scrollBottom(true) to re-pin unconditionally.
const STICK_THRESHOLD_PX = 80;

function isAtBottom(el, threshold = STICK_THRESHOLD_PX) {
  return (el.scrollHeight - el.scrollTop - el.clientHeight) <= threshold;
}

// updateStickOnScroll decides, on every scroll event, whether the pane follows
// new output. The direction of the move is what matters, not just the distance
// to the bottom: a single wheel notch up (often < STICK_THRESHOLD_PX) used to
// leave the pane "at the bottom", so the next streamed token dragged the reader
// straight back down and the start of a long reply was unreachable mid-stream.
//   - at the very bottom            → follow
//   - moved up                      → stop following (the user is reading)
//   - moved down to near the bottom → follow again
// Programmatic pins only ever move down, and content shrinking while pinned
// leaves the view at the very bottom, so neither is mistaken for the user.
function updateStickOnScroll(panel) {
  const tr = panel.els.transcript;
  const top = tr.scrollTop;
  const last = panel._lastScrollTop ?? top;
  panel._lastScrollTop = top;
  if (isAtBottom(tr, 2)) panel._stick = true;
  else if (top < last) panel._stick = false;
  else if (top > last && isAtBottom(tr)) panel._stick = true;
}

// scrollBottom keeps a pane pinned to the bottom while it is "stuck" (see the
// per-pane scroll listener in attachPaneHandlers). Stickiness is per-pane so
// streaming in one pane never yanks another pane's scroll position.
function scrollBottom(panel, force = false) {
  if (!panel || !panel.els.transcript) return;
  if (!force && !panel._stick) return;
  if (force) panel._scrollForce = true;
  if (panel._scrollPending) return;
  panel._scrollPending = true;
  requestAnimationFrame(() => {
    panel._scrollPending = false;
    const forced = panel._scrollForce;
    panel._scrollForce = false;
    // Re-check: the user may have scrolled up between the request and this
    // frame — a queued follow-scroll must not override that.
    if (!forced && !panel._stick) return;
    const tr = panel.els.transcript;
    tr.scrollTop = tr.scrollHeight;
    panel._lastScrollTop = tr.scrollTop;
    panel._stick = true;
  });
}

// revealReplyStart positions the view at the BEGINNING of the reply's final
// message rather than its end. A turn that fans out to several agents/tools emits
// a lot of intermediate output the end user rarely needs; what matters is the
// answer to their question — the last assistant message. Streaming keeps the pane
// pinned to the bottom, so a long final answer (or a pile of tool noise before
// it) used to leave the user at the end. Once the turn is done we bring the top
// of that last message (`el`) to the top of the transcript, clamped to the
// natural bottom so a short final message stays fully visible without opening
// blank space below it. Geometry is scroll-independent (content coordinates) so
// it's robust regardless of any pending sticky-scroll rAF from the last token.
function revealReplyStart(panel, el) {
  const tr = panel && panel.els && panel.els.transcript;
  if (!tr || !el || !tr.contains(el)) { if (panel) scrollBottom(panel); return; }
  requestAnimationFrame(() => {
    if (!tr.contains(el)) return;
    const PAD = 12;
    const anchor = el.closest(".msg-row") || el;
    const elTop = anchor.getBoundingClientRect().top - tr.getBoundingClientRect().top + tr.scrollTop;
    const maxScroll = Math.max(0, tr.scrollHeight - tr.clientHeight);
    const target = Math.max(0, Math.min(elTop - PAD, maxScroll));
    tr.scrollTop = target;
    panel._stick = target >= maxScroll - 1; // short final message clamped to the bottom stays sticky
    updatePinnedForScroll(panel);
    scheduleReplyNav(panel);
  });
}

// ─── In-reply navigation button ──────────────────────────────────────────────
//
// A long assistant reply that overflows the viewport gets a small floating
// button (bottom-right, above the composer) to jump between its two ends: while
// the beginning is on screen it offers "jump to end"; once you've scrolled past
// the start it offers "back to start". It targets the overflowing assistant
// reply that occupies most of the viewport, so it follows whichever long reply
// you are reading. All geometry is in scroll-content coordinates (like
// revealReplyStart) so it's robust to any pending sticky-scroll rAF.
const REPLYNAV_FADE_PX = 52;   // matches #transcript bottom padding fade (messages.css)
const REPLYNAV_PAD_PX = 12;    // breathing room at the anchored edge
const REPLYNAV_THRESH_PX = 24; // hysteresis so a hair of over/underscroll doesn't flip the button
const REPLYNAV_MIN_OVERFLOW_PX = 24; // ignore replies that all-but fit the readable area

// replyNavGeometry measures the transcript's readable viewport (excluding the
// area masked by the floating composer + fade) and picks the overflowing
// assistant reply with the greatest overlap, returning null when none needs it.
function replyNavGeometry(panel) {
  const tr = panel && panel.els && panel.els.transcript;
  if (!tr || !tr.clientHeight) return null;
  const overlayH = panel.els.composerWrap ? panel.els.composerWrap.offsetHeight : 0;
  const bottomClear = REPLYNAV_FADE_PX + overlayH;
  const viewTop = tr.scrollTop;
  const readableH = tr.clientHeight - bottomClear;
  if (readableH <= 0) return null;
  const viewBottom = viewTop + readableH;
  const trTop = tr.getBoundingClientRect().top;
  let best = null, bestOverlap = 0;
  for (const row of tr.querySelectorAll(".msg-row.assistant")) {
    const h = row.offsetHeight;
    if (h <= readableH + REPLYNAV_MIN_OVERFLOW_PX) continue; // fits — no nav needed
    const top = row.getBoundingClientRect().top - trTop + viewTop;
    const bottom = top + h;
    const overlap = Math.min(bottom, viewBottom) - Math.max(top, viewTop);
    if (overlap > bestOverlap) { bestOverlap = overlap; best = { row, top, bottom }; }
  }
  if (!best || bestOverlap <= 0) return null;
  best.viewTop = viewTop;
  best.viewBottom = viewBottom;
  best.bottomClear = bottomClear;
  best.maxScroll = Math.max(0, tr.scrollHeight - tr.clientHeight);
  return best;
}

// scheduleReplyNav coalesces updateReplyNav to one call per frame — cheap enough
// to drive from the scroll listener and resize observer without churn.
function scheduleReplyNav(panel) {
  if (!panel || panel._replyNavPending) return;
  panel._replyNavPending = true;
  requestAnimationFrame(() => { panel._replyNavPending = false; updateReplyNav(panel); });
}

function updateReplyNav(panel) {
  const btn = panel && panel.els && panel.els.replyNav;
  if (!btn) return;
  const g = replyNavGeometry(panel);
  if (!g) { hideReplyNav(panel); return; }
  const startAbove = g.top < g.viewTop - REPLYNAV_THRESH_PX;    // beginning scrolled off the top
  const endBelow   = g.bottom > g.viewBottom + REPLYNAV_THRESH_PX; // end still below the readable area
  let dir;
  if (startAbove) dir = "up";        // reached/passed the start → offer "back to start"
  else if (endBelow) dir = "down";   // sitting at the start, more below → offer "jump to end"
  else { hideReplyNav(panel); return; } // whole reply already visible
  panel._replyNavTarget = g.row;
  panel._replyNavDir = dir;
  btn.classList.toggle("down", dir === "down");
  btn.setAttribute("data-tip", tr(dir === "down" ? "reply.navToEnd" : "reply.navToStart"));
  if (btn.hasAttribute("hidden")) { btn.hidden = false; btn.removeAttribute("aria-hidden"); }
}

function hideReplyNav(panel) {
  const btn = panel && panel.els && panel.els.replyNav;
  if (!btn || btn.hasAttribute("hidden")) return;
  btn.hidden = true;
  btn.setAttribute("aria-hidden", "true");
  panel._replyNavTarget = null;
  panel._replyNavDir = null;
}

// jumpReplyNav scrolls the current target reply to the requested edge. "up"
// puts its top near the transcript top (like revealReplyStart); "down" puts its
// bottom just above the composer fade. It then re-evaluates so the button flips.
function jumpReplyNav(panel) {
  const tr = panel && panel.els && panel.els.transcript;
  const row = panel && panel._replyNavTarget;
  if (!tr || !row || !tr.contains(row)) { hideReplyNav(panel); return; }
  const trTop = tr.getBoundingClientRect().top;
  const top = row.getBoundingClientRect().top - trTop + tr.scrollTop;
  const bottom = top + row.offsetHeight;
  const maxScroll = Math.max(0, tr.scrollHeight - tr.clientHeight);
  const overlayH = panel.els.composerWrap ? panel.els.composerWrap.offsetHeight : 0;
  let target;
  if (panel._replyNavDir === "down") {
    target = bottom - tr.clientHeight + REPLYNAV_FADE_PX + overlayH + REPLYNAV_PAD_PX;
  } else {
    target = top - REPLYNAV_PAD_PX;
  }
  tr.scrollTop = Math.max(0, Math.min(target, maxScroll));
  panel._stick = tr.scrollTop >= maxScroll - 1;
  updatePinnedForScroll(panel);
  scheduleReplyNav(panel);
}

// ─── Tool results ───────────────────────────────────────────────────────────

function extractResponse(response) {
  if (typeof response === "string") return response;
  if (!response || typeof response !== "object") return JSON.stringify(response, null, 2);
  // Skills: parse XML into a readable list
  if (typeof response.skills === "string") return formatSkillsList(response.skills);
  // Common single-key wrappers the tool functions return
  for (const k of ["output", "content", "matches", "result", "results", "markdown", "text", "plan"]) {
    if (typeof response[k] === "string") return response[k];
  }
  return JSON.stringify(response, null, 2);
}

function formatSkillsList(xml) {
  const txt = xml
    .replace(/&#34;/g, '"').replace(/&quot;/g, '"')
    .replace(/&#39;/g, "'").replace(/&amp;/g, "&")
    .replace(/&lt;/g, "<").replace(/&gt;/g, ">");
  const skills = [];
  const re = /<skill>\s*<name>([\s\S]*?)<\/name>\s*<description>([\s\S]*?)<\/description>\s*<\/skill>/g;
  let m;
  while ((m = re.exec(txt)) !== null) {
    skills.push({ name: m[1].trim(), description: m[2].trim() });
  }
  if (!skills.length) return txt;
  return skills.map(s => `${s.name}\n  ${s.description}`).join("\n\n");
}

// ─── Markdown ────────────────────────────────────────────────────────────────

// Escape raw HTML blocks so agent output cannot inject scripts via markdown.
// Also require ~~double~~ tildes for strikethrough: GFM's `del` rule accepts a
// single ~, so a reply using ~ for "approximately" ("(~2 GB) … (~23 GB)") struck
// out everything between the two. Returning undefined (never false, which marked
// treats as "fall back to the built-in tokenizer") leaves a lone ~ as text.
if (typeof marked !== "undefined") {
  marked.use({
    renderer: { html(token) { return escHtml(token.raw); } },
    tokenizer: {
      del(src) {
        const m = /^~~(?=[^\s~])([\s\S]*?[^\s~])~~(?=[^~]|$)/.exec(src);
        if (!m) return undefined;
        return { type: "del", raw: m[0], text: m[1], tokens: this.lexer.inlineTokens(m[1]) };
      },
    },
  });
}

function renderMarkdown(el, text) {
  if (typeof marked === "undefined") {
    el.textContent = text;
    return;
  }
  const t0 = AgentDebug.enabled ? performance.now() : 0;
  el._rawText = text || "";
  el.innerHTML = marked.parse(text || "");
  el.classList.add("rendered");
  if (el._stream) el._stream = null;
  if (AgentDebug.enabled) AgentDebug.render(performance.now() - t0);
  rewriteLocalImages(el);
  linkifyFilePaths(el);
  decorateCodeBlocks(el);
}

// ─── Code-block copy button ──────────────────────────────────────────────────
// Every fenced code block in a rendered reply gets a hover-revealed copy button.
// The <pre> is itself an overflow-x scroller, so the button cannot live inside
// it (a long line would scroll it out of view): each <pre> is wrapped in a
// positioned .code-block div that hosts the button instead. Idempotent — an
// already-wrapped block is skipped — so it is safe to re-run on a re-render and
// on each mid-stream block flush.
function decorateCodeBlocks(rootEl) {
  if (!rootEl) return;
  rootEl.querySelectorAll("pre").forEach((pre) => {
    if (pre.parentElement && pre.parentElement.classList.contains("code-block")) return;
    const wrap = document.createElement("div");
    wrap.className = "code-block";
    pre.parentNode.insertBefore(wrap, pre);
    wrap.appendChild(pre);

    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "code-copy-btn";
    btn.dataset.tip = tr("app.copy.code");
    btn.setAttribute("aria-label", tr("app.copy.code"));
    btn.innerHTML = ICON_COPY;
    btn.addEventListener("click", () => copyCodeBlock(pre, btn));
    wrap.appendChild(btn);
  });
}

function copyCodeBlock(pre, btn) {
  const code = pre.querySelector("code");
  copyTextToClipboard((code || pre).textContent || "").then((ok) => {
    if (!ok) { showToast(tr("app.copy.failed"), "err"); return; }
    btn.classList.add("copied");
    btn.innerHTML = ICON_CHECK;
    btn.dataset.tip = tr("app.copy.codeCopied");
    setTimeout(() => {
      btn.classList.remove("copied");
      btn.innerHTML = ICON_COPY;
      btn.dataset.tip = tr("app.copy.code");
    }, 1500);
  });
}

// ─── Local image rendering ───────────────────────────────────────────────────
// The agent may reference image files generated on disk (e.g. by the
// image_generator sub-agent or an MCP tool). Markdown like `![](path)` parses
// to <img src="path">, but the browser can't load that path directly: the
// server enforces auth and the path may live in /tmp. We rewrite each local
// <img> to a blob URL by fetching the bytes through the authenticated
// /api/sessions/<id>/media endpoint, so the token never leaks into URLs.

const mediaBlobCache = new Map(); // key = sessionId|path → object URL

function isRemoteOrInlineSrc(src) {
  return /^(https?:|data:|blob:|\/api\/|\/assets\/)/i.test(src);
}

// Recognised on-disk image extensions (mirrors imageMIME in server/media.go).
const LOCAL_IMG_EXT_RE = /\.(png|jpe?g|gif|webp)$/i;

// A markdown <img> src is fetched through the authenticated media proxy only
// when it really looks like a local image file: not a remote/inline/own-route
// URL, not protocol-relative, no query string or fragment, and a recognised
// image extension. This is what keeps fetched web-page images — notably
// Next.js's site-relative `/_next/image?url=…&w=640&q=75` — from being sprayed
// at /api/sessions/<id>/media (where they 403/404, since they are not files on
// disk). Agent-generated images (e.g. /tmp/omnis-images/abc.png, whether given
// as an absolute or relative path) still pass and are proxied as before.
function looksLikeLocalImagePath(src) {
  if (!src) return false;
  if (isRemoteOrInlineSrc(src)) return false;
  const path = src.replace(/^file:\/\//, "");
  if (path.startsWith("//")) return false;            // protocol-relative remote URL
  if (path.includes("?") || path.includes("#")) return false; // query/fragment ⇒ web URL
  return LOCAL_IMG_EXT_RE.test(path);
}

async function fetchMediaBlobURL(sessionId, path) {
  const key = sessionId + "|" + path;
  if (mediaBlobCache.has(key)) {
    const cached = mediaBlobCache.get(key);
    if (cached === null) throw new Error("not available");
    return cached;
  }
  const url = `/api/sessions/${encodeURIComponent(sessionId)}/media?path=${encodeURIComponent(path)}`;
  const res = await apiFetch(url);
  if (!res.ok) {
    let detail = `${res.status}`;
    try { const j = await res.json(); if (j && j.error) detail = j.error; } catch (_) {}
    mediaBlobCache.set(key, null); // cache failures to avoid repeated requests
    throw new Error(detail);
  }
  const blob = await res.blob();
  const objURL = URL.createObjectURL(blob);
  mediaBlobCache.set(key, objURL);
  return objURL;
}

function rewriteLocalImages(rootEl) {
  if (!rootEl) return;
  // Resolve the session that owns this DOM so media fetches use the right
  // session. A background tab's container is detached from every pane, so fall
  // back to the session-container map before the focused-session shim.
  const ownerPanel = paneOfNode(rootEl);
  const sessionId = (ownerPanel && ownerPanel.sessionId) || sessionIdOfNode(rootEl) || activeSessionId;
  const imgs = rootEl.querySelectorAll("img");
  imgs.forEach(img => {
    let src = img.getAttribute("src") || "";
    if (isRemoteOrInlineSrc(src)) return; // remote/inline — the browser loads it directly
    if (!looksLikeLocalImagePath(src)) {
      // Neither a remote URL the browser can load nor a file we can proxy —
      // i.e. an unresolvable site-relative URL from a fetched web page (e.g.
      // /_next/image?url=…). Left in place it would fire a doomed direct
      // request (404 here) and show a broken-image icon. Running synchronously
      // right after innerHTML is set, removing it now means the browser never
      // requests the original src at all.
      img.remove();
      return;
    }
    if (!sessionId) return;
    src = src.replace(/^file:\/\//, "");
    img.classList.add("local-media");
    fetchMediaBlobURL(sessionId, src).then(url => {
      img.src = url;
    }).catch(err => {
      img.classList.add("local-media-error");
      const msg = String(err && err.message ? err.message : err);
      img.replaceWith(Object.assign(document.createElement("span"), {
        className: "local-media-error-msg",
        textContent: `[image unavailable: ${src} — ${msg}]`,
      }));
    });
  });
}

// ─── Downloadable file paths in assistant replies ───────────────────────────
// When the agent produces a deliverable that it did NOT create with the Write
// tool — e.g. a .docx/.pdf/.zip exported via pandoc/zip in a Bash command, which
// fires no `file_changed` event — there is no download card. But the agent
// almost always *names* the produced file in its reply, either as an inline-code
// path (``Fichier produit : `/tmp/report.docx` ``) or in prose ("Fichier :
// /tmp/report.docx (≈ 12 Ko)"). We scan both, and for any path that points at a
// real file on disk add a small download button right after it. Runs on both the
// live finalize and history replay (renderMarkdown), so unlike the Write card
// these survive a reload.

// Small download glyph (down-arrow into a tray), inherits currentColor.
const DOWNLOAD_ICON_SVG =
  `<svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" ` +
  `stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">` +
  `<path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/>` +
  `<polyline points="7 10 12 15 17 10"/><line x1="12" y1="15" x2="12" y2="3"/></svg>`;

// An ABSOLUTE filesystem path ending in a file extension. Relative paths are
// deliberately excluded so we don't decorate every source file mentioned in a
// coding chat (src/main.go, package.json, …) — generated deliverables almost
// always land at an absolute path (/tmp/…, an export dir, a Windows drive).
// `ABS_FILE_PATH_RE` matches a whole inline-code span; `EMBED_FILE_PATH_RE` (the
// global form) extracts such paths embedded in prose text.
const ABS_FILE_PATH_RE = /^(?:[A-Za-z]:[\\/]|\/)[^\s'"<>()[\]]+\.[A-Za-z0-9]{1,12}$/;
const EMBED_FILE_PATH_RE = /(?:[A-Za-z]:[\\/]|\/)[^\s'"<>()[\]]+\.[A-Za-z0-9]{1,12}/g;
// A RELATIVE path in an inline-code span (`report.md`, `out/summary.md`). These
// are decorated only when they name a file the session produced (the Résultats
// list), so a coding chat's `src/main.go` mentions stay plain text.
const REL_FILE_PATH_RE = /^(?:\.\/)?[\w.-]+(?:\/[\w.-]+)*\.[A-Za-z0-9]{1,12}$/;

// sessionProduced caches each session's produced files (GET …/produced) for
// matching relative names; dropped on produced_changed.
const producedCache = new Map(); // session id → Promise<[{path, exists}]>
function sessionProduced(sessionId) {
  if (!producedCache.has(sessionId)) {
    producedCache.set(sessionId, apiFetch(`/api/sessions/${encodeURIComponent(sessionId)}/produced`)
      .then((r) => (r.ok ? r.json() : { files: [] }))
      .then((d) => d.files || [])
      .catch(() => { producedCache.delete(sessionId); return []; }));
  }
  return producedCache.get(sessionId);
}

// matchProduced finds the produced file a relative name designates: the same
// path ending (`out/summary.md` matches `/home/x/out/summary.md`).
function matchProduced(files, rel) {
  const r = rel.replace(/^\.\//, "");
  const hits = files.filter((f) => f.exists && (f.path === r || f.path.endsWith("/" + r)));
  return hits.length ? hits[hits.length - 1].path : null; // latest write wins
}

// makeInlineDlBtn builds the small download button placed after a produced-file
// path; clicking it downloads the file through the session's folder route.
function makeInlineDlBtn(path, sessionId) {
  const name = path.split("/").filter(Boolean).pop() || path;
  const btn = document.createElement("button");
  btn.type = "button";
  btn.className = "inline-dl-btn";
  btn.setAttribute("data-tip", `${tr("menu.download")} — ${name}`);
  btn.setAttribute("aria-label", `${tr("menu.download")} ${name}`);
  btn.innerHTML = DOWNLOAD_ICON_SVG;
  btn.addEventListener("click", () => downloadHostFile(path, name, sessionId));
  return btn;
}

// makePathPreviewable turns a produced-file path into a link that shows the
// file in the preview column (the download button beside it stays).
function makePathPreviewable(el, path, sessionId) {
  el.classList.add("dl-path-preview");
  el.setAttribute("role", "button");
  el.tabIndex = 0;
  el.setAttribute("data-tip", `${tr("preview.open")} — ${path}`);
  const open = (e) => { e.preventDefault(); previewFile(path, sessionId); };
  el.addEventListener("click", open);
  el.addEventListener("keydown", (e) => { if (e.key === "Enter" || e.key === " ") open(e); });
}

function linkifyFilePaths(rootEl) {
  if (!rootEl) return;
  // Resolve the session that owns this DOM (mirrors rewriteLocalImages) so the
  // resolve + download routes use the right working directory.
  const ownerPanel = paneOfNode(rootEl);
  const sessionId = (ownerPanel && ownerPanel.sessionId) || sessionIdOfNode(rootEl) || activeSessionId;
  if (!sessionId) return;

  // Pass 1 — inline code spans whose entire text is an absolute file path, or a
  // relative one (checked against the session's produced files below).
  const codeTargets = [];
  const relTargets = [];
  rootEl.querySelectorAll("code").forEach(code => {
    if (code.closest("pre")) return;        // skip fenced code blocks (snippets)
    if (code.dataset.dlChecked) return;     // idempotent across repeat calls
    const p = (code.textContent || "").trim();
    if (ABS_FILE_PATH_RE.test(p)) {
      code.dataset.dlChecked = "1";
      codeTargets.push({ code, path: p });
    } else if (REL_FILE_PATH_RE.test(p)) {
      code.dataset.dlChecked = "1";
      relTargets.push({ code, rel: p });
    }
  });
  if (relTargets.length) {
    sessionProduced(sessionId).then((files) => {
      for (const { code, rel } of relTargets) {
        const abs = matchProduced(files, rel);
        if (!abs || !code.parentNode) continue;
        code.classList.add("dl-path");
        makePathPreviewable(code, abs, sessionId);
        code.insertAdjacentElement("afterend", makeInlineDlBtn(abs, sessionId));
      }
    });
  }

  // Pass 2 — absolute paths embedded in prose text nodes (not inside code/pre/
  // links/already-decorated paths). Snapshot the matches now; mutate after the
  // async resolve so the live TreeWalker isn't invalidated mid-walk.
  const textTargets = []; // { node, matches: [{path, start, end}] }
  const walker = document.createTreeWalker(rootEl, NodeFilter.SHOW_TEXT, {
    acceptNode(n) {
      if (!n.nodeValue || n.nodeValue.indexOf("/") === -1) return NodeFilter.FILTER_REJECT;
      if (n.parentElement && n.parentElement.closest("code, pre, a, .dl-path, .inline-dl-btn")) {
        return NodeFilter.FILTER_REJECT;
      }
      return NodeFilter.FILTER_ACCEPT;
    },
  });
  for (let n = walker.nextNode(); n; n = walker.nextNode()) {
    const text = n.nodeValue;
    EMBED_FILE_PATH_RE.lastIndex = 0;
    const matches = [];
    let m;
    while ((m = EMBED_FILE_PATH_RE.exec(text)) !== null) {
      // A genuine path mention starts at a boundary (start, whitespace, or an
      // opening delimiter). This rejects mid-token matches — the "/main.go" tail
      // of a relative "src/main.go", the "s://" of "https://…", a "./out/a.pdf"
      // — and protocol-relative "//host/…" URLs.
      const before = m.index > 0 ? text[m.index - 1] : "";
      const atBoundary = before === "" || /[\s([{<"'=]/.test(before);
      if (!atBoundary || m[0].startsWith("//")) continue;
      matches.push({ path: m[0], start: m.index, end: m.index + m[0].length });
    }
    if (matches.length) textTargets.push({ node: n, matches });
  }

  const allPaths = [...new Set([
    ...codeTargets.map(t => t.path),
    ...textTargets.flatMap(t => t.matches.map(mm => mm.path)),
  ])];
  if (!allPaths.length) return;

  apiFetch("/api/fileref/resolve", {
    method: "POST",
    body: JSON.stringify({ paths: allPaths, session: sessionId }),
  }).then(r => r.json()).then(data => {
    const kinds = (data && data.kinds) || {};
    const isFile = p => kinds[p] === "file";
    // A file under the session's working folder is shown by its relative path
    // (the full path stays in the tooltip); the message's copy keeps the text
    // the agent wrote.
    const cwd = String((data && data.cwd) || "").replace(/\/+$/, "");
    const shown = (p) => (cwd && p.startsWith(cwd + "/") ? p.slice(cwd.length + 1) : p);

    // Apply: inline-code spans.
    codeTargets.forEach(({ code, path }) => {
      if (!isFile(path) || !code.parentNode) return;
      const sib = code.nextElementSibling;
      if (sib && sib.classList && sib.classList.contains("inline-dl-btn")) return;
      code.classList.add("dl-path");
      code.textContent = shown(path);
      makePathPreviewable(code, path, sessionId);
      code.insertAdjacentElement("afterend", makeInlineDlBtn(path, sessionId));
    });

    // Apply: prose text nodes — rebuild each into [text][span.dl-path][btn][text].
    textTargets.forEach(({ node, matches }) => {
      const hits = matches.filter(mm => isFile(mm.path));
      if (!hits.length || !node.parentNode) return;
      const text = node.nodeValue;
      const frag = document.createDocumentFragment();
      let last = 0;
      hits.forEach(({ path, start, end }) => {
        if (start < last) return; // defensive: ignore overlaps
        frag.appendChild(document.createTextNode(text.slice(last, start)));
        const span = document.createElement("span");
        span.className = "dl-path";
        span.textContent = shown(text.slice(start, end));
        makePathPreviewable(span, path, sessionId);
        frag.appendChild(span);
        frag.appendChild(makeInlineDlBtn(path, sessionId));
        last = end;
      });
      frag.appendChild(document.createTextNode(text.slice(last)));
      node.parentNode.replaceChild(frag, node);
    });
  }).catch(() => {});
}

// Heuristic extractor: returns local-filesystem paths referenced anywhere in
// a tool-result payload, restricted to known image extensions. Used to surface
// thumbnails directly in the tool-result chip even when the leader hasn't yet
// included markdown image syntax in its reply.
//
// Two extraction modes per visited string:
//   1. The whole string IS a path (no whitespace, ends in image extension).
//      e.g. response.image_path = "/tmp/omnis-images/abc.png".
//   2. The string is a sentence that EMBEDS a path. We pull each substring
//      that starts with "/" (or a Windows drive) and ends in an image
//      extension. e.g. "Generated image saved to /tmp/omnis-images/abc.png".
function collectImagePathsFromResponse(response) {
  if (!response || typeof response !== "object") return [];
  const found = new Set();
  // Bare-path: the entire string is the path.
  const isBarePath = s => /^[^\s'"<>()\[\]]+\.(png|jpe?g|gif|webp)(\?[^\s]*)?$/i.test(s);
  // Embedded-path: extract paths that begin at "/" (POSIX) or "X:\" (Windows).
  const embeddedRe = /(?:[A-Za-z]:[\\/]|\/)[^\s'"<>()\[\]]+\.(?:png|jpe?g|gif|webp)(?:\?[^\s'"<>()\[\]]*)?/gi;
  const visit = node => {
    if (!node) return;
    if (typeof node === "string") {
      if (isBarePath(node)) {
        found.add(node);
      } else {
        const matches = node.match(embeddedRe);
        if (matches) matches.forEach(m => found.add(m));
      }
      return;
    }
    if (Array.isArray(node)) { node.forEach(visit); return; }
    if (typeof node === "object") {
      for (const v of Object.values(node)) visit(v);
    }
  };
  visit(response);
  return Array.from(found);
}

// ─── Incremental markdown streaming ──────────────────────────────────────────
// Strategy: keep already-closed blocks rendered as HTML, append new tokens to
// a single trailing "tail" node (Text or <pre><code>). When a block boundary
// (blank line outside a fence) or a closing fence appears, parse just that
// block with marked.parse and insert the result before the tail. Each parse
// is O(block-size) instead of O(message²), so cost stays bounded as the
// response grows. The tail keeps streaming at wire speed between flushes.

// Inline-only markdown for one line of the streaming tail: emphasis + inline
// code. Inline code is first swapped for private-use sentinels (\uE000<n>\uE001
// — they survive escaping and never occur in real text) so emphasis can still
// match across a code span (e.g. **`x`** -> bold wrapping code, like marked),
// then restored verbatim afterwards. Only CLOSED markers render — a half-typed
// "**bo" stays literal until its closer arrives — mirroring marked (GFM) so the
// preview doesn't reflow when the real parser flushes the block.
function lightInline(s) {
  const code = [];
  let t = String(s).replace(/`([^`\n]+)`/g, (_, c) => "\uE000" + (code.push(c) - 1) + "\uE001");
  t = escHtml(t);
  t = t.replace(/\*\*([^*\n]+)\*\*/g, "<strong>$1</strong>");
  t = t.replace(/__([^_\n]+)__/g, "<strong>$1</strong>");
  t = t.replace(/(^|[^*])\*([^*\n]+)\*/g, "$1<em>$2</em>");
  t = t.replace(/(^|[^_\w])_([^_\n]+)_/g, "$1<em>$2</em>");
  t = t.replace(/~~([^~\n]+)~~/g, "<del>$1</del>");
  return t.replace(/\uE000(\d+)\uE001/g, (_, i) => "<code>" + escHtml(code[+i]) + "</code>");
}
// Lightweight block+inline renderer for the prose tail (the still-open block).
// It runs on every token, so by design it only ever touches the current block
// — never the whole message — which keeps it bounded (O(block)) and cheap; the
// heavy marked.parse is still reserved for block flush/finalize. It makes the
// in-flight preview readable instead of showing raw syntax: blank-line runs
// collapse (a single blank flushes upstream; extras pile up here), and the
// common block constructs render — ATX headings, unordered/ordered lists,
// horizontal rules, blockquotes — with inline emphasis inside. The HTML mirrors
// marked's tight-list/heading output so the preview doesn't reflow on flush.
function lightStreamMd(text) {
  let html = "";
  let para = [];        // buffered consecutive paragraph lines
  let quote = [];       // buffered consecutive blockquote lines
  let items = [];       // buffered consecutive list items
  let listTag = null;   // "ul" | "ol" for the open list
  const flushPara = () => {
    if (para.length) { html += "<p>" + para.map(lightInline).join("<br>") + "</p>"; para = []; }
  };
  const flushQuote = () => {
    if (quote.length) { html += "<blockquote><p>" + quote.map(lightInline).join("<br>") + "</p></blockquote>"; quote = []; }
  };
  const flushList = () => {
    if (items.length) {
      html += "<" + listTag + ">" + items.map(it => "<li>" + lightInline(it) + "</li>").join("") + "</" + listTag + ">";
      items = []; listTag = null;
    }
  };
  const flushAll = () => { flushPara(); flushQuote(); flushList(); };
  // Within a tail block, content-separating blank lines have already triggered
  // an upstream flush, so the only blanks here are leading/accumulated ones.
  for (const line of String(text || "").split("\n")) {
    if (line.trim() === "") continue;
    let m;
    if ((m = /^(#{1,6})\s+(.*)$/.exec(line))) {
      flushAll();
      const lvl = m[1].length;
      html += "<h" + lvl + ">" + lightInline(m[2]) + "</h" + lvl + ">";
    } else if (/^\s*(?:-{3,}|\*{3,}|_{3,})\s*$/.test(line)) {
      flushAll();
      html += "<hr>";
    } else if ((m = /^\s*[-*+]\s+(.*)$/.exec(line))) {
      flushPara(); flushQuote();
      if (listTag && listTag !== "ul") flushList();
      listTag = "ul"; items.push(m[1]);
    } else if ((m = /^\s*\d+[.)]\s+(.*)$/.exec(line))) {
      flushPara(); flushQuote();
      if (listTag && listTag !== "ol") flushList();
      listTag = "ol"; items.push(m[1]);
    } else if ((m = /^>\s?(.*)$/.exec(line))) {
      flushPara(); flushList();
      quote.push(m[1]);
    } else {
      flushQuote(); flushList();
      para.push(line);
    }
  }
  flushAll();
  return html;
}
function streamMdInit(bubble) {
  bubble.textContent = "";
  const tail = document.createElement("span");
  tail.className = "md-stream-tail";
  bubble.appendChild(tail);
  bubble._stream = {
    scanIdx: 0,         // chars of segAcc scanned for line boundaries
    blockStart: 0,      // start of the current unfinished block in segAcc
    inFence: false,
    fenceCodeStart: 0,  // start of fenced code body (after opening fence line)
    tailEl: tail,       // outer DOM node holding the streaming text
    tailTextNode: null, // raw Text node for code tails (appendData target)
    tailKind: "text",
    tailSyncedTo: 0,    // segAcc index up to which a code tail mirrors
  };
}

function streamMdReplaceTail(bubble, kind, lang) {
  const s = bubble._stream;
  s.tailEl.remove();
  let newTail, textNode = null;
  if (kind === "code") {
    newTail = document.createElement("pre");
    const code = document.createElement("code");
    if (lang) code.className = "language-" + lang;
    textNode = document.createTextNode("");
    code.appendChild(textNode);
    newTail.appendChild(code);
  } else {
    newTail = document.createElement("span");
    newTail.className = "md-stream-tail";
  }
  bubble.appendChild(newTail);
  s.tailEl = newTail;
  s.tailTextNode = textNode;
  s.tailKind = kind;
  s.tailSyncedTo = kind === "code" ? s.fenceCodeStart : s.blockStart;
}

function streamMdFlushBlock(bubble, text) {
  if (!text || !text.trim()) return;
  const s = bubble._stream;
  const t0 = AgentDebug.enabled ? performance.now() : 0;
  const wrap = document.createElement("div");
  wrap.innerHTML = marked.parse(text);
  rewriteLocalImages(wrap);
  decorateCodeBlocks(wrap);
  while (wrap.firstChild) bubble.insertBefore(wrap.firstChild, s.tailEl);
  if (AgentDebug.enabled) AgentDebug.render(performance.now() - t0);
}

function streamMdAdvance(bubble, fullText) {
  if (!bubble._stream) streamMdInit(bubble);
  const s = bubble._stream;
  // Process newly-completed lines for state transitions.
  while (true) {
    const nl = fullText.indexOf("\n", s.scanIdx);
    if (nl === -1) break;
    const lineStart = s.scanIdx;
    const line = fullText.slice(lineStart, nl);
    s.scanIdx = nl + 1;
    const fence = /^```([\w+-]*)\s*$/.exec(line);
    if (fence) {
      if (s.inFence) {
        // Closing fence — flush the whole fenced block (incl. opener/closer).
        streamMdFlushBlock(bubble, fullText.slice(s.blockStart, nl + 1));
        s.inFence = false;
        s.blockStart = s.scanIdx;
        streamMdReplaceTail(bubble, "text");
      } else {
        // Opening fence — flush any preceding prose, then switch to code mode.
        if (lineStart > s.blockStart) {
          streamMdFlushBlock(bubble, fullText.slice(s.blockStart, lineStart));
        }
        s.blockStart = lineStart;
        s.inFence = true;
        s.fenceCodeStart = s.scanIdx;
        streamMdReplaceTail(bubble, "code", fence[1]);
      }
    } else if (!s.inFence && line.trim() === "" && lineStart > s.blockStart) {
      // Blank line outside a fence — promote the block before it and reset
      // the tail node so its previous content doesn't duplicate the new HTML.
      streamMdFlushBlock(bubble, fullText.slice(s.blockStart, lineStart));
      s.blockStart = s.scanIdx;
      streamMdReplaceTail(bubble, "text");
    }
  }
  // Update the live tail. Code tails append the raw delta to their Text node
  // at wire speed (code must stay verbatim). Prose tails re-render the current
  // block — bounded, since everything before s.blockStart is already flushed —
  // through the lightweight inline renderer so emphasis/code show and blank
  // lines collapse during the stream instead of waiting for the block flush.
  if (s.tailKind === "code") {
    const delta = fullText.slice(s.tailSyncedTo);
    if (delta) s.tailTextNode.appendData(delta);
    s.tailSyncedTo = fullText.length;
  } else {
    s.tailEl.innerHTML = lightStreamMd(fullText.slice(s.blockStart));
  }
}

function streamMdFinalize(bubble, fullText) {
  bubble._rawText = fullText;
  if (!bubble._stream) {
    renderMarkdown(bubble, fullText);
    return;
  }
  // Drain any remaining unprocessed text via streamMdAdvance, then flush
  // whatever is still buffered in the tail (possibly an unclosed fence).
  streamMdAdvance(bubble, fullText);
  const s = bubble._stream;
  let trailing = fullText.slice(s.blockStart);
  if (s.inFence && !/```\s*$/.test(trailing)) trailing += "\n```";
  streamMdFlushBlock(bubble, trailing);
  s.tailEl.remove();
  bubble._stream = null;
  bubble.classList.add("rendered");
  linkifyFilePaths(bubble);
}

// ─── Current question (environment panel) ────────────────────────────────────

// Return the full prompt text for the Question card; CSS clamps its lines.
function pinnedPromptLabel(text) {
  const s = String(text || "");
  return s.length > 1000 ? s.slice(0, 1000) + "…" : s;
}

// setPinnedPrompt records the pane's current question ({text, turn, bubble};
// `turn` = {index, text} gives the card the same ⋮ copy/fork/rewind control as
// the inline bubble it stands in for, absent for a synthetic echo with no
// persisted index) and refreshes the environment panel's Question card when
// it belongs to the focused pane.
function setPinnedPrompt(panel, pin) {
  const cur = panel._pinned;
  // Called on every scroll tick — only a different question is worth a render.
  if (cur && cur.bubble === pin.bubble && cur.text === pin.text &&
      (cur.turn && cur.turn.text) === (pin.turn && pin.turn.text)) return;
  panel._pinned = pin;
  if (panel === fp() && window.EnvPanel) EnvPanel.refresh("question");
}

// Trailing punctuation stripped from an "@" reference token — mirrors
// fileref.TrailingTrim on the server so highlighting lines up with inlining.
const FILE_REF_TRAILING_RE = /[.,;:!?)\]}>"']+$/;

// renderUserText fills textEl with the user message, rendering "@path" file
// references (at start or after whitespace, so emails are excluded) as
// tentative links. Validity is resolved server-side; valid files/dirs become
// openable links and the rest are downgraded to plain text.
function renderUserText(textEl, text, sessionId) {
  textEl.textContent = "";
  const re = /(^|\s)@(\S+)/g;
  let last = 0, m;
  const refs = [];
  while ((m = re.exec(text)) !== null) {
    let token = m[2];
    const tm = token.match(FILE_REF_TRAILING_RE);
    const trailing = tm ? tm[0] : "";
    if (trailing) token = token.slice(0, token.length - trailing.length);
    if (!token) continue;
    const atIdx = m.index + m[1].length; // index of the "@"
    textEl.appendChild(document.createTextNode(text.slice(last, atIdx)));
    const a = document.createElement("a");
    a.className = "file-ref file-ref-pending";
    a.href = "#";
    a.textContent = "@" + token;
    refs.push({ anchor: a, token });
    textEl.appendChild(a);
    if (trailing) textEl.appendChild(document.createTextNode(trailing));
    last = atIdx + 1 + token.length + trailing.length;
  }
  textEl.appendChild(document.createTextNode(text.slice(last)));
  if (refs.length) resolveFileRefs(refs, sessionId);
}

// resolveFileRefs asks the server to classify the referenced paths, then turns
// valid files/dirs into openable links and replaces invalid ones with plain text.
async function resolveFileRefs(refs, sessionId) {
  const paths = [...new Set(refs.map(r => r.token))];
  let kinds = {};
  try {
    const res = await apiFetch("/api/fileref/resolve", {
      method: "POST",
      body: JSON.stringify({ paths, session: sessionId || "" }),
    });
    kinds = (await res.json()).kinds || {};
  } catch { return; }
  for (const { anchor, token } of refs) {
    const kind = kinds[token];
    anchor.classList.remove("file-ref-pending");
    if (kind === "file" || kind === "dir") {
      if (kind === "dir") anchor.classList.add("file-ref-dir");
      anchor.setAttribute("data-tip", token);
      // A file opens in the preview column; a directory still opens its
      // listing in a browser tab.
      anchor.addEventListener("click", e => {
        e.preventDefault();
        if (kind === "file") previewFile(token, sessionId); else openFileRef(token, sessionId);
      });
    } else {
      anchor.replaceWith(document.createTextNode(anchor.textContent));
    }
  }
}

// openFileRef fetches a referenced file/dir (with auth) and opens it in a new tab.
async function openFileRef(token, sessionId) {
  const q = new URLSearchParams({ path: token });
  if (sessionId) q.set("session", sessionId);
  try {
    const res = await apiFetch(`/api/file?${q.toString()}`);
    if (!res.ok) return;
    const blob = await res.blob();
    window.open(URL.createObjectURL(blob), "_blank", "noopener");
  } catch { /* ignore */ }
}

// Insert a user message bubble at the current end of the transcript (before streaming).
function appendUserBubble(text, container, files, turnIndex) {
  if (typeof text === "string" && text.startsWith("[mailbox]")) {
    appendMailboxBlock(text, container);
    return;
  }
  // A finished spawned session delivers its result back into this session as a
  // synthetic "user" turn (server formatSpawnResultNotice). Render it as a
  // collapsible sub-agent-style block, not a raw user bubble; the leader's
  // reaction to it renders as the assistant bubble that follows.
  if (typeof text === "string" && text.startsWith("[Spawned session ")) {
    appendSpawnResultBlock(text, container);
    return;
  }
  // Background-task / monitor completions are injected as a synthetic "user"
  // turn so the model reacts to them, but the "[Background …]" / "[Monitor …]"
  // prompt is an internal message — don't render it as a user bubble. The
  // assistant's reply that follows is the user-facing content.
  if (typeof text === "string" && (text.startsWith("[Background ") || text.startsWith("[Monitor "))) {
    return;
  }
  const sessionId = sessionIdOfNode(container) || (fp() && fp().sessionId) || activeSessionId;
  const row = document.createElement("div");
  row.className = "msg-row msg-row-user";
  const bubble = document.createElement("div");
  bubble.className = "bubble-user";
  bubble.dataset.text = text || "";
  // Mid-turn steering the model folded into this turn is persisted in the prompt
  // as a "[Sent while working]" block; split it back out so the question renders
  // as text and the notes render as chips (matching the live in-flight view).
  const { base, notes } = splitSteerText(text);
  if (base) {
    const textEl = document.createElement("div");
    textEl.className = "bubble-user-text";
    renderUserText(textEl, base, sessionId);
    bubble.appendChild(textEl);
  }
  if (files && files.length > 0) {
    const chips = document.createElement("div");
    chips.className = "bubble-attachments";
    for (const f of files) {
      const chip = document.createElement("span");
      chip.className = "attachment-chip attachment-chip-sent";
      chip.textContent = f.name;
      chip.setAttribute("data-tip", f.path || f.name);
      chips.appendChild(chip);
    }
    bubble.appendChild(chips);
  }
  if (notes.length) {
    bubble.dataset.textOriginal = base;
    bubble._steerNotes = notes.slice();
    renderSteerChips(bubble, notes);
  }
  row.appendChild(bubble);
  // A real (persisted) turn carries its index, so the per-turn fork/rewind
  // control can name an exact cut point. Synthetic echoes (`!` shell, mailbox,
  // background) pass no index and get no control. The index is the turn's
  // position in the conversation file; each render site stamps the true value.
  if (sessionId && Number.isInteger(turnIndex) && turnIndex >= 0) {
    row.dataset.turnIndex = String(turnIndex);
    addTurnActions(row, sessionId, turnIndex, text || "");
  }
  (container || fpTranscript()).appendChild(row);
  // After layout, decide whether the message overflows three lines and, if so,
  // mark it truncated and add a click-to-expand affordance.
  requestAnimationFrame(() => applyUserBubbleTruncation(bubble));
}

// ICON_TURN_MENU is the per-turn control's "more" icon (⋮), the same kebab
// as the session rows' menu button.
const ICON_TURN_MENU =
  '<svg viewBox="0 0 24 24" width="14" height="14" fill="currentColor" aria-hidden="true">' +
  '<circle cx="12" cy="5" r="1.7"/><circle cx="12" cy="12" r="1.7"/><circle cx="12" cy="19" r="1.7"/></svg>';

// addTurnActions attaches the hover ⋮ menu button to a user turn's host element —
// the inline row, or the environment panel's Question card standing in for it
// once the row has scrolled away. Both hosts are `position: relative`, which the
// button's absolute placement anchors to. Clicking it opens the copy/fork/rewind
// menu anchored to the button.
function addTurnActions(row, sessionId, turnIndex, userText) {
  const btn = document.createElement("button");
  btn.type = "button";
  btn.className = "turn-action-btn";
  btn.setAttribute("data-tip", "Copy, fork or rewind from here");
  btn.setAttribute("aria-label", "Copy, fork or rewind from here");
  btn.innerHTML = ICON_TURN_MENU;
  btn.addEventListener("click", (e) => {
    e.preventDefault();
    e.stopPropagation();
    openTurnMenu(btn, sessionId, turnIndex, userText);
  });
  row.appendChild(btn);
}

// ─── Per-turn fork / rewind menu ─────────────────────────────────────────────
// A small body-appended popup anchored to a turn's ⋮ button, offering the two
// conversation-branch actions. Dismissed on outside click / Escape / scroll /
// resize (capture-phase so a stopPropagation'd app click can't keep it open).
let _turnMenuEl = null;
function closeTurnMenu() {
  if (_turnMenuEl) { _turnMenuEl.remove(); _turnMenuEl = null; }
  document.removeEventListener("click", _turnMenuDismiss, true);
  document.removeEventListener("contextmenu", _turnMenuDismiss, true);
  document.removeEventListener("keydown", _turnMenuKey, true);
  window.removeEventListener("scroll", closeTurnMenu, true);
  window.removeEventListener("resize", closeTurnMenu, true);
}
function _turnMenuDismiss(e) { if (_turnMenuEl && !_turnMenuEl.contains(e.target)) closeTurnMenu(); }
function _turnMenuKey(e) { if (e.key === "Escape") closeTurnMenu(); }

function openTurnMenu(anchor, sessionId, turnIndex, userText) {
  closeTurnMenu();
  const menu = document.createElement("div");
  menu.className = "turn-menu";
  const items = [
    [tr("menu.copyMessage"), () => copyUserMessage(userText)],
    [tr("menu.fork"), () => forkConversation(sessionId, turnIndex, userText)],
    [tr("menu.rewind"), () => rewindConversation(sessionId, turnIndex, userText)],
  ];
  for (const [label, action] of items) {
    const b = document.createElement("button");
    b.type = "button";
    b.className = "turn-menu-item";
    b.textContent = label;
    b.addEventListener("click", (e) => { e.stopPropagation(); closeTurnMenu(); action(); });
    menu.appendChild(b);
  }
  document.body.appendChild(menu);
  // Position below the button, right-aligned to it, clamped to the viewport.
  const r = anchor.getBoundingClientRect();
  const mw = menu.offsetWidth, mh = menu.offsetHeight;
  let left = Math.max(8, Math.min(r.right - mw, window.innerWidth - mw - 8));
  let top = r.bottom + 4;
  if (top + mh > window.innerHeight - 8) top = Math.max(8, r.top - mh - 4);
  menu.style.left = left + "px";
  menu.style.top = top + "px";
  _turnMenuEl = menu;
  setTimeout(() => {
    document.addEventListener("click", _turnMenuDismiss, true);
    document.addEventListener("contextmenu", _turnMenuDismiss, true);
    document.addEventListener("keydown", _turnMenuKey, true);
    window.addEventListener("scroll", closeTurnMenu, true);
    window.addEventListener("resize", closeTurnMenu, true);
  }, 0);
}

// copyUserMessage copies a sent (user) turn's text to the clipboard. The
// persisted prompt may carry a "[Sent while working]" steer fold; strip it back
// out so what lands on the clipboard is exactly what the user typed (the base
// question, plus any mid-turn steering notes each on their own line).
function copyUserMessage(userText) {
  const { base, notes } = splitSteerText(userText || "");
  const text = [base.replace(/\s+$/, ""), ...notes].filter(Boolean).join("\n");
  copyTextToClipboard(text).then((ok) => {
    showToast(ok ? tr("app.copy.messageCopied") : tr("app.copy.failed"), ok ? "ok" : "err");
  });
}

// prefillComposer drops `text` into a pane's composer (only when it is empty, so
// a half-typed message is never clobbered) and focuses it — used after rewind /
// fork so the dropped user message is ready to edit & resend.
function prefillComposer(panel, text) {
  if (!panel || !panel.els || !panel.els.prompt || !text) return;
  const el = panel.els.prompt;
  if (el.value.trim()) { el.focus(); return; }
  el.value = text;
  el.focus();
  el.setSelectionRange(el.value.length, el.value.length);
  el.dispatchEvent(new Event("input")); // refresh ref highlight + auto-grow
}

// rewindConversation truncates the live session to before `turnIndex` (dropping
// that turn and everything after), reseeds the model context server-side, then
// re-renders the transcript and pre-fills the composer with the dropped message.
async function rewindConversation(sessionId, turnIndex, userText) {
  const ok = await uiConfirm({
    title: tr("app.rewind.title"),
    message: tr("app.rewind.message"),
    confirmText: tr("app.rewind.confirm"),
    danger: true,
  });
  if (!ok) return;
  try {
    const res = await apiFetch(`/api/sessions/${sessionId}/rewind`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ turn_index: turnIndex }),
    });
    if (!res.ok) {
      const err = await res.json().catch(() => ({}));
      showToast(err.error || "Rewind failed", "err");
      return;
    }
    await rerenderSessionFromHistory(sessionId);
    for (const p of panelsForSession(sessionId)) prefillComposer(p, userText);
    refreshSessionsFor(sessionId); // refresh the sidebar row
  } catch (e) {
    console.error("rewind failed:", e);
    showToast("Rewind failed", "err");
  }
}

// forkConversation branches a new session from before `turnIndex`, opens it in
// the focused pane, and pre-fills its composer with the dropped message so the
// user can try a different continuation. The source session is left untouched.
// Pass `opts.full` (the `/fork` command) to copy the ENTIRE conversation instead
// — the new session then inherits the source's complete context and nothing is
// dropped, so there is no prefill.
async function forkConversation(sessionId, turnIndex, userText, opts) {
  opts = opts || {};
  const body = opts.full ? { full: true } : { turn_index: turnIndex };
  try {
    const res = await apiFetch(`/api/sessions/${sessionId}/fork`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    });
    if (!res.ok) {
      const err = await res.json().catch(() => ({}));
      showToast(err.error || "Fork failed", "err");
      return;
    }
    const data = await res.json();
    await loadSessions();
    await selectSession(data.session_id);
    const p = panelsWithTab(data.session_id)[0];
    if (p) prefillComposer(p, data.dropped_user_text || userText || "");
    showToast("Forked conversation", "info");
  } catch (e) {
    console.error("fork failed:", e);
    showToast("Fork failed", "err");
  }
}

// applyUserBubbleTruncation clamps long user messages to ~3 lines and adds a
// "Show more / Show less" affordance. Toggling is wired on the indicator only,
// so users can still select text inside the bubble without expanding it.
function applyUserBubbleTruncation(bubble) {
  const textEl = bubble.querySelector(".bubble-user-text");
  if (!textEl) return;
  // Trigger clamp via class so we can measure overflow.
  textEl.classList.add("clamped");
  const overflows = textEl.scrollHeight - textEl.clientHeight > 1;
  if (!overflows) {
    textEl.classList.remove("clamped");
    return;
  }
  bubble.classList.add("bubble-user-truncated");
  const toggle = document.createElement("button");
  toggle.type = "button";
  toggle.className = "bubble-user-toggle";
  toggle.textContent = tr("app.msg.showMore");
  toggle.addEventListener("click", (e) => {
    e.stopPropagation();
    const expanded = bubble.classList.toggle("bubble-user-expanded");
    textEl.classList.toggle("clamped", !expanded);
    toggle.textContent = expanded ? tr("app.msg.showLess") : tr("app.msg.showMore");
  });
  bubble.appendChild(toggle);
}

// Parse a mailbox user_text into { from, body }.
// Format: "[mailbox] Cross-session message received:\nFrom: <sender>\nBody: <body>"
function parseMailboxText(text) {
  const fromMatch = text.match(/^From:\s*(.+)$/m);
  const bodyMatch = text.match(/^Body:\s*([\s\S]*)$/m);
  return {
    from: fromMatch ? fromMatch[1].trim() : "unknown",
    body: bodyMatch ? bodyMatch[1].trim() : text,
  };
}

// Render a mailbox push event as a collapsible block, like a tool call.
function appendMailboxBlock(text, container) {
  const { from, body } = parseMailboxText(text);

  const row = document.createElement("div");
  row.className = "tool-row";

  const block = document.createElement("div");
  block.className = "tool-block border-sky";

  const header = document.createElement("div");
  header.className = "tool-header";
  header.innerHTML = `
    <span class="tool-badge badge-sky">Inbox</span>
    <span class="tool-desc">from ${escHtml(from)}</span>
    <span class="tool-chevron">▶</span>
  `;
  header.addEventListener("click", () => block.classList.toggle("expanded"));

  const bodyEl = document.createElement("div");
  bodyEl.className = "tool-body";
  bodyEl.innerHTML = `
    <div class="tool-section">
      <div class="tool-section-label label-in">FROM: ${escHtml(from)}</div>
      <pre class="tool-pre output">${escHtml(body)}</pre>
    </div>
  `;

  block.appendChild(header);
  block.appendChild(bodyEl);
  row.appendChild(block);
  (container || fpTranscript()).appendChild(row);
}

// Parse the spawn-result notice produced by the server (formatSpawnResultNotice
// in server/spawn.go) into { label, task, result }. Format:
//   [Spawned session "<label>" finished the task you delegated to it.]
//   Task: <task>                        (optional line)
//
//   Result:
//   <reply…>
//
//   (This result was produced by a separate session you spawned; …)
// The trailing parenthetical is an instruction for the leader, not display text,
// so it is stripped from the shown result.
function parseSpawnResultText(text) {
  let label = "";
  const head = text.match(/^\[Spawned session (.+?) finished the task you delegated to it\.\]/);
  if (head) label = head[1].trim().replace(/^"([\s\S]*)"$/, "$1"); // strip Go %q quotes
  const taskM = text.match(/^Task:\s*(.+)$/m);
  const task = taskM ? taskM[1].trim() : "";
  let result = "";
  const marker = "\nResult:\n";
  const ri = text.indexOf(marker);
  if (ri >= 0) {
    result = text.slice(ri + marker.length);
    const tail = result.lastIndexOf("\n\n(This result was produced by a separate session");
    if (tail >= 0) result = result.slice(0, tail);
  } else {
    result = text; // unrecognised shape — show the whole thing rather than nothing
  }
  return { label: label || tr("chat.spawnGenericLabel"), task, result: result.trim() };
}

// Render a delivered spawn-session result as a compact, clickable **chip** with
// the full result folded away underneath — not a raw user bubble and not a
// heavy tool-block bar. The chip names the spawned session; clicking it reveals
// the optional task line + the result rendered as markdown. Collapsed by
// default. Both the live push path and the reload path route through
// appendUserBubble, so this covers both.
function appendSpawnResultBlock(text, container) {
  const { label, task, result } = parseSpawnResultText(text);

  const row = document.createElement("div");
  row.className = "tool-row";

  const wrap = document.createElement("div");
  wrap.className = "spawn-result";

  const chip = document.createElement("button");
  chip.type = "button";
  chip.className = "spawn-chip";
  chip.innerHTML = `
    <span class="spawn-chip-icon" aria-hidden="true">⎇</span>
    <span class="spawn-chip-label">${escHtml(tr("chat.spawnChip", { label }))}</span>
    <span class="spawn-chip-chev" aria-hidden="true">▸</span>
  `;
  chip.addEventListener("click", () => wrap.classList.toggle("expanded"));

  const body = document.createElement("div");
  body.className = "spawn-result-body";

  if (task) {
    const t = document.createElement("div");
    t.className = "spawn-result-task";
    t.textContent = tr("chat.spawnTask") + ": " + task;
    body.appendChild(t);
  }
  const md = document.createElement("div");
  md.className = "bubble-assistant rendered spawn-result-md";
  renderMarkdown(md, result);
  body.appendChild(md);

  wrap.appendChild(chip);
  wrap.appendChild(body);
  row.appendChild(wrap);
  (container || fpTranscript()).appendChild(row);
}

// updatePinnedForScroll keeps the pane's current question: the one whose reply
// is at the top of the transcript, shown as the environment panel's first card.
// A question is pinned only once its bubble has scrolled *completely* above the
// transcript top — while any of it is on screen the card would just repeat it —
// and it is released once the next question reaches the top, i.e. its reply has
// scrolled away — within PIN_RELEASE_PX (about a line), so the gap a jump to a
// question leaves above it (scrollToPinnedQuestion) does not keep the previous
// question pinned.
const PIN_RELEASE_PX = 24;
function updatePinnedForScroll(panel) {
  const t = panel.els.transcript;
  const top = t.getBoundingClientRect().top;
  let active = null;
  let next = null;
  for (const bubble of t.querySelectorAll(".bubble-user")) {
    if (bubble.parentElement.getBoundingClientRect().bottom < top) { active = bubble; next = null; }
    else if (active && !next) next = bubble;
  }
  if (active && next && next.parentElement.getBoundingClientRect().top <= top + PIN_RELEASE_PX) active = null;
  if (!active) { clearPinnedPrompt(panel); return; }
  // Pin the question only — steering notes show as chips on the inline bubble.
  // The turn's own control acts on the *persisted* prompt (steer fold included),
  // exactly like the inline bubble's — so it carries dataset.text.
  const idx = Number(active.parentElement.dataset.turnIndex);
  setPinnedPrompt(panel, {
    text: active.dataset.textOriginal ?? active.dataset.text ?? "",
    turn: Number.isInteger(idx) && idx >= 0 ? { index: idx, text: active.dataset.text ?? "" } : null,
    bubble: active,
  });
}

function clearPinnedPrompt(panel) {
  panel = panel || fp();
  if (!panel || !panel._pinned) return;
  panel._pinned = null;
  if (panel === fp() && window.EnvPanel) EnvPanel.refresh("question");
}

// scrollToPinnedQuestion brings the pane's current question back to the top
// of its transcript (a click on the Question card).
function scrollToPinnedQuestion(panel) {
  const pin = panel && panel._pinned;
  const row = pin && pin.bubble.parentElement;
  if (!row || !row.isConnected) return;
  const tr = panel.els.transcript;
  const top = row.getBoundingClientRect().top - tr.getBoundingClientRect().top + tr.scrollTop;
  panel._stick = false;
  tr.scrollTo({ top: Math.max(0, top - 12), behavior: "smooth" });
}

// Copy text to the clipboard. The async Clipboard API is only available in
// secure contexts (HTTPS or localhost); when the web UI is served over plain
// HTTP on a LAN address `navigator.clipboard` is undefined, so we fall back to
// the legacy execCommand("copy") via a hidden textarea. Resolves to true on
// success, false otherwise.
function copyTextToClipboard(text) {
  if (navigator.clipboard && window.isSecureContext) {
    return navigator.clipboard.writeText(text).then(() => true).catch(() => fallbackCopy(text));
  }
  return Promise.resolve(fallbackCopy(text));
}

function fallbackCopy(text) {
  try {
    const ta = document.createElement("textarea");
    ta.value = text;
    ta.setAttribute("readonly", "");
    ta.style.position = "fixed";
    ta.style.top = "-9999px";
    ta.style.left = "-9999px";
    document.body.appendChild(ta);
    ta.select();
    const ok = document.execCommand("copy");
    document.body.removeChild(ta);
    return ok;
  } catch (_) {
    return false;
  }
}

// ─── Reply export formats ────────────────────────────────────────────────────
// The assistant-reply copy control can export the reply in several "flavors".
// Standard markdown (what the model emits) is GitHub-Flavored and pastes fine
// into GitHub/GitLab/Reddit/Obsidian, but renders as literal symbols in Slack,
// Jira, Outlook/Word, etc. We convert by walking the `marked` token tree.

// COPY_FORMATS drives both the default button (markdown) and the caret menu.
const COPY_FORMATS = [
  ["markdown", "Markdown (default)"],
  ["slack", "Slack"],
  ["jira", "Jira"],
  ["html", "Rich text (HTML)"],
  ["plain", "Plain text"],
];

// Decode the handful of HTML entities `marked` escapes in token text, so the
// plain/Slack/Jira output carries literal characters rather than `&amp;` etc.
function unescapeHtml(s) {
  if (!s) return s || "";
  return s
    .replace(/&lt;/g, "<")
    .replace(/&gt;/g, ">")
    .replace(/&quot;/g, '"')
    .replace(/&#0?39;|&#x27;/gi, "'")
    .replace(/&amp;/g, "&");
}

// lexBlocks tokenizes markdown into `marked`'s block-token tree, tolerating both
// the modern (`marked.lexer`) and legacy (`new marked.Lexer().lex`) APIs.
function lexBlocks(src) {
  try {
    if (typeof marked === "undefined") return null;
    if (typeof marked.lexer === "function") return marked.lexer(src || "");
    if (marked.Lexer) return new marked.Lexer().lex(src || "");
  } catch (_) {}
  return null;
}

// walkInline renders a list of inline tokens using a per-format `rules` object
// (strong/em/del/codespan/link/image). It recurses through nested emphasis.
function walkInline(tokens, rules) {
  if (!tokens) return "";
  let out = "";
  for (const t of tokens) {
    switch (t.type) {
      case "text": out += t.tokens ? walkInline(t.tokens, rules) : unescapeHtml(t.text); break;
      case "escape": out += t.text; break;
      case "strong": out += rules.strong(walkInline(t.tokens, rules)); break;
      case "em": out += rules.em(walkInline(t.tokens, rules)); break;
      case "del": out += rules.del(walkInline(t.tokens, rules)); break;
      case "codespan": out += rules.codespan(unescapeHtml(t.text)); break;
      case "br": out += "\n"; break;
      case "link": out += rules.link(walkInline(t.tokens, rules) || unescapeHtml(t.text), t.href); break;
      case "image": out += rules.image(t.text || "", t.href); break;
      case "html": out += unescapeHtml(t.text || t.raw || ""); break; // keep literal, like the chat renderer
      default: out += t.tokens ? walkInline(t.tokens, rules) : unescapeHtml(t.text || "");
    }
  }
  return out;
}

// cellText renders one table cell, tolerating both modern ({tokens}) and legacy
// (string) table-cell shapes.
function cellText(c, f) {
  if (c == null) return "";
  if (typeof c === "string") return unescapeHtml(c);
  if (c.tokens) return walkInline(c.tokens, f.inline);
  return unescapeHtml(c.text || "");
}

function renderItem(item, f, depth, ordered, idx) {
  const parts = [];
  const nested = [];
  for (const child of item.tokens || []) {
    if (child.type === "list") nested.push(renderList(child, f, depth + 1));
    else if (child.tokens) parts.push(walkInline(child.tokens, f.inline));
    else if (child.text != null) parts.push(unescapeHtml(child.text));
  }
  const lead = parts.join(" ").trim();
  const line = ordered ? f.ordered(depth, idx, lead) : f.bullet(depth, lead);
  return nested.length ? line + "\n" + nested.join("\n") : line;
}

function renderList(list, f, depth) {
  const lines = [];
  let n = (list.ordered && Number.isInteger(list.start)) ? list.start : 1;
  for (const item of list.items || []) {
    lines.push(renderItem(item, f, depth, !!list.ordered, n));
    if (list.ordered) n++;
  }
  return lines.join("\n");
}

// renderBlocks turns a block-token list into flavored text via the format `f`.
function renderBlocks(tokens, f, depth) {
  const out = [];
  for (const t of tokens || []) {
    switch (t.type) {
      case "space": break;
      case "heading": out.push(f.heading(t.depth, walkInline(t.tokens, f.inline))); break;
      case "paragraph": out.push(f.paragraph(walkInline(t.tokens, f.inline))); break;
      case "text": out.push(f.paragraph(t.tokens ? walkInline(t.tokens, f.inline) : unescapeHtml(t.text))); break;
      case "code": out.push(f.code(t.text || "", t.lang || "")); break;
      case "blockquote": out.push(f.quote(renderBlocks(t.tokens, f, depth))); break;
      case "list": out.push(renderList(t, f, depth)); break;
      case "hr": out.push(f.hr()); break;
      case "table": out.push(f.table(
        (t.header || []).map((c) => cellText(c, f)),
        (t.rows || t.cells || []).map((r) => r.map((c) => cellText(c, f))),
      )); break;
      case "html": out.push(unescapeHtml(t.text || t.raw || "")); break; // keep literal, like the chat renderer
      default:
        if (t.tokens) out.push(walkInline(t.tokens, f.inline));
        else if (t.text) out.push(unescapeHtml(t.text));
    }
  }
  return out.filter((s) => s != null && s !== "").join("\n\n");
}

// Tab-separated table for flavors without table markup (Slack, Plain).
function tabTable(header, rows) {
  const lines = [];
  if (header && header.length) lines.push(header.join("\t"));
  for (const r of rows) lines.push(r.join("\t"));
  return lines.join("\n");
}

// Slack "mrkdwn": *bold*, _italic_, ~strike~, `code`, <url|text> links.
const SLACK = {
  inline: {
    strong: (s) => "*" + s + "*",
    em: (s) => "_" + s + "_",
    del: (s) => "~" + s + "~",
    codespan: (s) => "`" + s + "`",
    link: (text, href) => (!text || text === href) ? "<" + href + ">" : "<" + href + "|" + text + ">",
    image: (alt, href) => alt ? "<" + href + "|" + alt + ">" : "<" + href + ">",
  },
  heading: (_lvl, text) => "*" + text + "*",
  paragraph: (text) => text,
  bullet: (depth, text) => "    ".repeat(depth) + "• " + text,
  ordered: (depth, n, text) => "    ".repeat(depth) + n + ". " + text,
  code: (text) => "```\n" + text + "\n```",
  quote: (inner) => inner.split("\n").map((l) => "> " + l).join("\n"),
  hr: () => "──────────",
  table: tabTable,
};

// Jira wiki markup: hN. headings, *bold*, _italic_, {{code}}, {code} blocks.
const JIRA = {
  inline: {
    strong: (s) => "*" + s + "*",
    em: (s) => "_" + s + "_",
    del: (s) => "-" + s + "-",
    codespan: (s) => "{{" + s + "}}",
    link: (text, href) => (!text || text === href) ? "[" + href + "]" : "[" + text + "|" + href + "]",
    image: (_alt, href) => "!" + href + "!",
  },
  heading: (lvl, text) => "h" + Math.min(Math.max(lvl, 1), 6) + ". " + text,
  paragraph: (text) => text,
  bullet: (depth, text) => "*".repeat(depth + 1) + " " + text,
  ordered: (depth, _n, text) => "#".repeat(depth + 1) + " " + text,
  code: (text, lang) => "{code" + (lang ? ":" + lang : "") + "}\n" + text + "\n{code}",
  quote: (inner) => "{quote}\n" + inner + "\n{quote}",
  hr: () => "----",
  table: (header, rows) => {
    const lines = [];
    if (header && header.length) lines.push("||" + header.join("||") + "||");
    for (const r of rows) lines.push("|" + (r.length ? r.join("|") : " ") + "|");
    return lines.join("\n");
  },
};

// Plain text: strip all markup, keep structure (bullets, numbers, line breaks).
const PLAIN = {
  inline: {
    strong: (s) => s,
    em: (s) => s,
    del: (s) => s,
    codespan: (s) => s,
    link: (text, href) => (!text || text === href) ? href : text,
    image: (alt, href) => alt || href,
  },
  heading: (_lvl, text) => text,
  paragraph: (text) => text,
  bullet: (depth, text) => "  ".repeat(depth) + "- " + text,
  ordered: (depth, n, text) => "  ".repeat(depth) + n + ". " + text,
  code: (text) => text,
  quote: (inner) => inner.split("\n").map((l) => "> " + l).join("\n"),
  hr: () => "----------",
  table: tabTable,
};

const COPY_FLAVORS = { slack: SLACK, jira: JIRA, plain: PLAIN };

// convertReply renders the raw reply markdown into the named flavor. Markdown is
// a passthrough; anything we can't tokenize falls back to the raw source.
function convertReply(src, fmtKey) {
  if (fmtKey === "markdown") return src || "";
  const f = COPY_FLAVORS[fmtKey];
  const toks = f ? lexBlocks(src) : null;
  if (!f || !toks) return src || "";
  return renderBlocks(toks, f, 0).replace(/\n{3,}/g, "\n\n").trim();
}

// copyRichText puts HTML on the clipboard as text/html (so pasting into
// Outlook/Word/Gmail/Docs yields formatted text), with a plain-text alternative.
// Falls back to a hidden contenteditable + execCommand("copy"), which preserves
// rich text on paste in most browsers and works in insecure (LAN-HTTP) contexts.
async function copyRichText(html, plain) {
  try {
    if (navigator.clipboard && window.ClipboardItem && window.isSecureContext) {
      const item = new ClipboardItem({
        "text/html": new Blob([html], { type: "text/html" }),
        "text/plain": new Blob([plain || ""], { type: "text/plain" }),
      });
      await navigator.clipboard.write([item]);
      return true;
    }
  } catch (_) { /* fall through */ }
  return fallbackCopyHtml(html);
}

function fallbackCopyHtml(html) {
  try {
    const div = document.createElement("div");
    div.contentEditable = "true";
    div.innerHTML = html;
    div.style.position = "fixed";
    div.style.left = "-9999px";
    div.style.top = "0";
    document.body.appendChild(div);
    const range = document.createRange();
    range.selectNodeContents(div);
    const sel = window.getSelection();
    sel.removeAllRanges();
    sel.addRange(range);
    const ok = document.execCommand("copy");
    sel.removeAllRanges();
    document.body.removeChild(div);
    return ok;
  } catch (_) {
    return false;
  }
}

// Short, friendly labels for the confirmation toast (the menu labels are more
// verbose, e.g. "Markdown (default)").
const COPY_FORMAT_LABELS = { markdown: "Markdown", slack: "Slack", jira: "Jira", html: tr("app.copy.richText"), plain: tr("app.copy.plainText") };

// copyReplyAs copies an assistant reply in the requested flavor, flashes the
// `.copied` state on the anchor button, and pops a confirmation toast so it's
// clear which format was copied (especially for the caret-menu choices).
function copyReplyAs(bubble, fmtKey, anchorBtn) {
  const src = (bubble && (bubble._rawText || bubble.textContent)) || "";
  const done = (ok) => {
    if (ok && anchorBtn) {
      anchorBtn.classList.add("copied");
      setTimeout(() => anchorBtn.classList.remove("copied"), 1500);
    }
    showToast(ok ? ("Copied as " + (COPY_FORMAT_LABELS[fmtKey] || "text")) : "Copy failed", ok ? "ok" : "err");
  };
  if (fmtKey === "html") {
    const html = (typeof marked !== "undefined") ? marked.parse(src) : escHtml(src);
    copyRichText(html, convertReply(src, "plain")).then(done);
    return;
  }
  copyTextToClipboard(convertReply(src, fmtKey)).then(done);
}

// ─── DOM builders ───────────────────────────────────────────────────────────

// formatDuration renders a millisecond duration as a short human label:
// "740ms", "1.2s", "9.8s", "42s", "1m 5s".
function formatDuration(ms) {
  ms = Math.max(0, Math.round(ms || 0));
  if (ms < 1000) return ms + "ms";
  const s = ms / 1000;
  if (s < 10) return s.toFixed(1) + "s";
  if (s < 60) return Math.round(s) + "s";
  const m = Math.floor(s / 60);
  return m + "m " + Math.round(s % 60) + "s";
}

// setReplyTime fills the per-reply timing chip next to an assistant bubble's
// copy button. No-op when the bubble has no chip or no duration was reported.
function setReplyTime(bubble, ms) {
  if (!bubble || !bubble._timeEl || ms == null) return;
  const label = formatDuration(ms);
  bubble._timeEl.textContent = label;
  bubble._timeEl.setAttribute("data-tip", "Reply generated in " + label);
}

// setToolTime fills a tool block's header timing chip (its own header only, not
// a nested child's). Used for both top-level tools — including sub-agent
// invocations — and the sub-agent's own nested tool calls.
function setToolTime(block, ms) {
  if (!block || ms == null) return;
  const el = block.querySelector(":scope > .tool-header > .tool-time");
  if (el) {
    el.textContent = formatDuration(ms);
    el.setAttribute("data-tip", "Took " + formatDuration(ms));
  }
  block.dataset.durMs = String(ms);
  refreshToolGroup(block.closest(".tool-group"));
}

// lastAssistantBubbleIn returns the last rendered assistant bubble in a
// transcript container (fallback target for a turn that ended on a tool block
// with no trailing text segment).
function lastAssistantBubbleIn(container) {
  const rows = (container || document).querySelectorAll(".msg-row.assistant");
  const row = rows[rows.length - 1];
  return row ? row.querySelector(".bubble-assistant") : null;
}

function appendAssistantBubble(container) {
  const row = document.createElement("div");
  row.className = "msg-row assistant";
  const bubble = document.createElement("div");
  bubble.className = "bubble-assistant";

  // Split button: the main icon copies the reply as Markdown (one click); the
  // caret opens a menu to copy it in another flavor (Slack / Jira / HTML / …).
  const copyGroup = document.createElement("div");
  copyGroup.className = "copy-msg-group";

  const copyBtn = document.createElement("button");
  copyBtn.className = "copy-msg-btn";
  copyBtn.dataset.tip = "Copy as Markdown";
  copyBtn.innerHTML = `<svg xmlns="http://www.w3.org/2000/svg" width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="9" y="2" width="13" height="13" rx="2"/><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"/></svg>`;
  copyBtn.addEventListener("click", () => copyReplyAs(bubble, "markdown", copyBtn));

  const caretBtn = document.createElement("button");
  caretBtn.className = "copy-msg-caret";
  caretBtn.dataset.tip = "Copy as…";
  caretBtn.innerHTML = `<svg xmlns="http://www.w3.org/2000/svg" width="10" height="10" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3" stroke-linecap="round" stroke-linejoin="round"><polyline points="6 9 12 15 18 9"/></svg>`;
  caretBtn.addEventListener("click", (ev) => {
    const items = [];
    COPY_FORMATS.forEach(([key, label], i) => {
      if (i === 1) items.push(SEP); // separate the default (Markdown) from the rest
      items.push([label, () => copyReplyAs(bubble, key, copyBtn)]);
    });
    showFolderCtxMenu(ev, items);
  });

  copyGroup.appendChild(copyBtn);
  copyGroup.appendChild(caretBtn);

  // Bottom-right action cluster: the (always-visible) reply-time chip sits to
  // the left of the (hover-revealed) copy split-button.
  const actions = document.createElement("div");
  actions.className = "msg-actions";
  const timeEl = document.createElement("span");
  timeEl.className = "reply-time";
  actions.appendChild(timeEl);
  actions.appendChild(copyGroup);
  bubble._timeEl = timeEl;

  row.appendChild(bubble);
  row.appendChild(actions);
  (container || fpTranscript()).appendChild(row);
  scrollBottom(paneOfNode(row));
  return bubble;
}

function appendErrorBubble(text, container) {
  const row = document.createElement("div");
  row.className = "msg-row error";
  const bubble = document.createElement("div");
  bubble.className = "bubble-error";
  bubble.textContent = text;
  row.appendChild(bubble);
  (container || fpTranscript()).appendChild(row);
  scrollBottom(paneOfNode(row));
}

// appendRoutingChip drops a centred "→ routed to <squad>" note into the
// transcript when the Omnis router hands control to another squad mid-turn.
function appendRoutingChip(container, to, reason) {
  const row = document.createElement("div");
  row.className = "msg-row routing";
  const chip = document.createElement("div");
  chip.className = "routing-chip";
  chip.textContent = tr("app.routing.routedTo", { squad: (to || "?") });
  if (reason) chip.setAttribute("data-tip", reason);
  row.appendChild(chip);
  (container || fpTranscript()).appendChild(row);
  scrollBottom(paneOfNode(row));
}

// appendGoalDivider renders a compact between-turns marker for the /goal loop:
// "progress" (still working, with the evaluator reason), "achieved" (condition
// met), or "stopped" (turn cap / eval failure). Live-only chrome, like the
// routing chip — a reload rebuilds turns from history instead.
function appendGoalDivider(container, kind, data) {
  data = data || {};
  const row = document.createElement("div");
  row.className = "msg-row goal-divider goal-" + kind;
  let label;
  if (kind === "achieved") label = tr("goal.divAchieved", { turns: data.turns || 0 });
  else if (kind === "stopped") label = tr("goal.divStopped");
  else label = tr("goal.divProgress", { turns: data.turns || 0, max: data.max_turns || 0 });
  const reason = (data.reason || "").trim();
  const chip = document.createElement("div");
  chip.className = "goal-divider-chip";
  chip.innerHTML = `<span class="goal-divider-icon" aria-hidden="true">◎</span> <span class="goal-divider-label"></span>`;
  chip.querySelector(".goal-divider-label").textContent = label;
  if (reason) chip.setAttribute("data-tip", reason);
  row.appendChild(chip);
  (container || fpTranscript()).appendChild(row);
  scrollBottom(paneOfNode(row));
}

// buildToolBlock creates the shared DOM structure for both top-level and nested
// tool call blocks. Returns the block element; the caller appends it.
// toolRowTitle is a call's plain-language title in an unfolded tool run
// ("Ran a command", "Edited main.go", "Delegated to web_agent").
function toolRowTitle(name, args, kind) {
  const a = (args && typeof args === "object") ? args : {};
  const base = (p) => String(p || "").split("/").filter(Boolean).pop() || String(p || "");
  let target = "";
  switch (kind) {
    case "read": case "write": case "edit":
      target = base(a.file_path || a.path || a.name || ""); break;
    case "search":
      target = String(a.pattern || a.query || a.q || a.name || ""); break;
    case "web":
      target = String(a.url || a.query || a.q || ""); break;
    case "skill":
      target = String(a.name || a.skill_name || ""); break;
    case "mcp":
      target = String(name || "").split("__").pop(); break;
    case "delegate": case "other":
      target = String(name || ""); break;
  }
  if (target.length > 60) target = target.slice(0, 60) + "…";
  return tr("tool.row." + kind + (target ? "" : "Bare"), { target });
}

// formatToolArgs renders a call's arguments as "key: value" lines (keys in
// muted monospace), long values cut so an unfolded row stays readable.
function formatToolArgs(args) {
  if (!args || typeof args !== "object") return "";
  const lines = [];
  for (const [k, v] of Object.entries(args)) {
    let val = typeof v === "string" ? v : JSON.stringify(v);
    if (val === undefined) continue;
    if (val.length > 600) val = val.slice(0, 600) + "…";
    lines.push(`<div class="tool-arg"><span class="tool-arg-key">${escHtml(k)}:</span> <span class="tool-arg-val">${escHtml(val)}</span></div>`);
  }
  return lines.join("");
}

// buildToolBlock builds one call's row inside a tool run card: a title line
// (status dot, plain-language title, short detail, time, chevron) that unfolds
// to the arguments, any nested sub-agent calls, then the result.
function buildToolBlock(name, args) {
  const kind = toolKind(name);
  const block = document.createElement("div");
  block.className = "tool-block";
  block.dataset.toolName = (name || "").toLowerCase();
  block.dataset.toolRawName = name || "";
  block.dataset.kind = kind;

  const header = document.createElement("div");
  header.className = "tool-header";
  header.innerHTML = `
    <span class="tool-dot pending"></span>
    <span class="tool-title">${escHtml(toolRowTitle(name, args, kind))}</span>
    <span class="tool-time"></span>
    <span class="tool-chevron" aria-hidden="true">›</span>
  `;
  header.addEventListener("click", () => block.classList.toggle("expanded"));

  const body = document.createElement("div");
  body.className = "tool-body";
  const argsHtml = formatToolArgs(args);
  body.innerHTML = (argsHtml ? `<div class="tool-args">${argsHtml}</div>` : "") + `<div class="tool-out-slot"></div>`;

  block.appendChild(header);
  block.appendChild(body);
  return block;
}

// appendToolCall adds a top-level call to the transcript. Consecutive calls
// (nothing else rendered between them) share one .tool-group, shown as ONE
// quiet summary line ("Ran 1 command, used 2 tools ›", Claude Desktop style)
// that unfolds into a card listing each call.
function appendToolCall(name, args, container) {
  const target = container || fpTranscript();
  let group = target.lastElementChild;
  if (!group || !group.classList.contains("tool-group")) {
    group = buildToolGroup();
    target.appendChild(group);
  }
  const block = buildToolBlock(name, args);
  const row = document.createElement("div");
  row.className = "tool-row";
  row.appendChild(block);
  group.querySelector(".tool-group-body").appendChild(row);
  refreshToolGroup(group);
  scrollBottom(paneOfNode(row));
  return block;
}

function buildToolGroup() {
  const group = document.createElement("div");
  group.className = "tool-group";
  const line = document.createElement("button");
  line.type = "button";
  line.className = "tool-summary-line";
  line.innerHTML = `<span class="tool-summary-text"></span><span class="tool-summary-chevron" aria-hidden="true">›</span>`;
  line.addEventListener("click", () => {
    group.classList.toggle("expanded");
    line.setAttribute("aria-expanded", group.classList.contains("expanded") ? "true" : "false");
  });
  const body = document.createElement("div");
  body.className = "tool-group-body";
  group.appendChild(line);
  group.appendChild(body);
  return group;
}

// toolSummaryT adapts the i18n runtime to toolSummary's t(key, count).
function toolSummaryT(key, n) {
  return key.startsWith("tool.run.") ? tr(key) : trN(key, n);
}

// refreshToolGroup recomputes a run's summary line from its current calls.
// Derived from the DOM each time because a resolved call can remove its own
// row (empty teammate output).
function refreshToolGroup(group) {
  if (!group) return;
  const blocks = group.querySelectorAll(":scope > .tool-group-body > .tool-row > .tool-block");
  if (blocks.length === 0) { group.remove(); return; }
  const calls = [];
  for (const b of blocks) {
    const dot = b.querySelector(":scope > .tool-header > .tool-dot");
    const status = dot && dot.classList.contains("pending") ? "pending"
      : dot && dot.classList.contains("error") ? "error" : "done";
    calls.push({ kind: b.dataset.kind || "other", status });
  }
  const text = toolSummary(calls, toolSummaryT);
  group.classList.toggle("is-running", calls.some(c => c.status === "pending"));
  group.classList.toggle("has-error", calls.some(c => c.status === "error"));
  group.querySelector(".tool-summary-text").textContent = text.charAt(0).toUpperCase() + text.slice(1);
}

// downloadHostFile downloads a host file via the folder download route and saves
// it via an object URL. A `sessionId` (when given) targets that session's route
// so a relative path resolves against the session's working dir (matching the
// fileref resolve); otherwise the global route is used (absolute paths resolve
// as-is on either route).
async function downloadHostFile(abs, name, sessionId) {
  try {
    const base = sessionId
      ? `/api/sessions/${encodeURIComponent(sessionId)}/folder/download`
      : folderOpBase("download");
    const res = await apiFetch(`${base}?path=${encodeURIComponent(abs)}`);
    if (!res.ok) { console.warn("download failed", abs); return; }
    const blob = await res.blob();
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = name || (abs.split("/").filter(Boolean).pop() || "download");
    document.body.appendChild(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  } catch {
    console.warn("download failed", abs);
  }
}

// appendNestedToolCall adds an inner tool block inside a parent sub-agent block.
// The parent is auto-expanded so the user can see activity in real time.
function appendNestedToolCall(parentBlock, name, args) {
  // A call that runs its own tool calls is a sub-agent delegation: retitle it
  // ("Delegated to web_agent") and recount the run's summary line.
  if (parentBlock.dataset.kind !== "delegate") {
    parentBlock.dataset.kind = "delegate";
    const title = parentBlock.querySelector(":scope > .tool-header > .tool-title");
    if (title) title.textContent = toolRowTitle(parentBlock.dataset.toolRawName, null, "delegate");
    refreshToolGroup(parentBlock.closest(".tool-group"));
  }
  let nested = parentBlock.querySelector(".tool-nested");
  if (!nested) {
    const slot = parentBlock.querySelector(".tool-out-slot");
    nested = document.createElement("div");
    nested.className = "tool-nested";
    slot.parentNode.insertBefore(nested, slot);
  }
  const block = buildToolBlock(name, args);
  block.classList.add("tool-nested-item");
  nested.appendChild(block);
  scrollBottom(paneOfNode(block));
  return block;
}

// ─── Todo plan widget ────────────────────────────────────────────────────────
// The todo_* tools drive a live plan. Rather than render each call as an
// opaque, collapsed tool block, we keep a per-session view of the plan and
// render an always-expanded checklist on every change so users can follow
// execution at a glance (done = struck through, in_progress = spinner).

const TODO_STATUS_ICON = {
  done:        "✓",
  failed:      "✕",
  in_progress: "✳",
  pending:     "",
};

function isTodoTool(name) {
  return /^todo_/.test((name || "").toLowerCase());
}

// isRoutingTool reports whether a tool is part of the Omnis router's internal
// control flow (squad routing, hand-back, and the hidden capability probe).
// These never render as tool blocks in the transcript — the routing transition
// shows as a `routing` chip instead, and the probe negotiation stays hidden.
function isRoutingTool(name) {
  switch ((name || "").toLowerCase()) {
    case "route_to_squad":
    case "handoff_to_router":
    case "ask_squad":
      return true;
    default:
      return false;
  }
}

// applyTodoEvent folds a todo tool call into the session's plan state and
// returns the resulting list, or null when the call carries nothing renderable
// (e.g. an update before any write was observed this page-session).
function applyTodoEvent(sessionId, name, args) {
  const n = (name || "").toLowerCase();
  let list = sessionTodos.get(sessionId);
  if (n === "todo_write") {
    const tasks = Array.isArray(args && args.tasks) ? args.tasks : [];
    list = tasks.map(t => ({ task: String(t), status: "pending" }));
    sessionTodos.set(sessionId, list);
    return list;
  }
  if (!list) return null;
  if (n === "todo_update") {
    const idx = Number(args && args.index);
    const status = String((args && args.status) || "").trim();
    if (Number.isInteger(idx) && idx >= 0 && idx < list.length && status) {
      list[idx] = { ...list[idx], status };
    }
  }
  // todo_read (and any other todo_*) just re-renders the known state.
  return list;
}

// appendTodoBlock renders the checklist for the current plan. Only the latest
// snapshot per session stays expanded; appending a new one collapses the
// previous block down to its header (still click-to-toggle).
function appendTodoBlock(sessionId, list, container) {
  // Collapse the previous snapshot for this session, if any.
  const prev = sessionTodoBlock.get(sessionId);
  if (prev && prev.isConnected) prev.classList.add("collapsed");

  const row = document.createElement("div");
  row.className = "tool-row";

  const block = document.createElement("div");
  block.className = "todo-block";

  const done = list.filter(t => t.status === "done" || t.status === "failed").length;

  const header = document.createElement("div");
  header.className = "todo-header";
  header.innerHTML =
    `<span class="todo-bullet"></span>` +
    `<span class="todo-title">Update Todos</span>` +
    `<span class="todo-progress">${done}/${list.length}</span>` +
    `<span class="todo-chevron">▶</span>`;
  header.addEventListener("click", () => block.classList.toggle("collapsed"));
  block.appendChild(header);

  const items = document.createElement("div");
  items.className = "todo-items";
  for (const item of list) {
    const st = item.status || "pending";
    const li = document.createElement("div");
    li.className = `todo-item status-${st}`;
    const box = document.createElement("span");
    box.className = "todo-check";
    box.textContent = TODO_STATUS_ICON[st] || "";
    const txt = document.createElement("span");
    txt.className = "todo-text";
    txt.textContent = item.task;
    li.appendChild(box);
    li.appendChild(txt);
    items.appendChild(li);
  }
  block.appendChild(items);

  row.appendChild(block);
  (container || fpTranscript()).appendChild(row);
  sessionTodoBlock.set(sessionId, block);
  scrollBottom(paneOfNode(row));
  return block;
}

// ─── Ask-user wizard ─────────────────────────────────────────────────────────
// Multiple pending ask_user questions for a session are presented as a single
// multi-step "wizard" card in the pane's #ask-user-slot: a clickable step rail
// at the top, one question body shown at a time, Back/Next navigation, and
// auto-advance to the next unanswered step after each answer. A burst of
// install-permission prompts (questions sharing a `group` tag) folds in as a
// single step that applies one shared Allow/Deny scope to every member question.
//
// Each step is resolved server-side as soon as it is answered (so a long wizard
// never lets early questions hit the 5-minute timeout); revisiting a resolved
// step via the rail shows a read-only summary.

// questionId → { sessionId } so a server-side ask_user_cancel can locate the
// owning wizard + step.
const pendingAskWidgets = new Map();
// sessionId → wizard state { sessionId, row, card, steps, current, busy }.
// Each step is either { type:"single", q, resolved, answer } or
// { type:"group", group, questions:[], scopeIdx, resolved, cancelled }.
const askWizards = new Map();

// renderAskUserWidget routes a freshly-arrived question into its session's
// wizard, creating the wizard card on first arrival.
function renderAskUserWidget(sessionId, q) {
  if (q && q.subtle) { showSubtleAsk(sessionId, q); return; }
  const panel = panelsForSession(sessionId)[0];
  if (!panel) {
    // No pane currently shows this session — queue it; bindSessionToPanel /
    // activateTab flush the queue when the session is opened in a pane. Record it
    // in pendingAskWidgets too (questionId → session), so a server-side
    // ask_user_cancel that arrives while the session is still hidden can find and
    // purge the queued question — otherwise it lingers and later renders a card
    // whose Submit/Skip 404s (the question is already resolved server-side).
    const list = queuedAskWidgets.get(sessionId) || [];
    if (!list.some(x => x.question_id === q.question_id)) list.push(q);
    queuedAskWidgets.set(sessionId, list);
    pendingAskWidgets.set(q.question_id, { sessionId });
    return;
  }
  const slot = panel.els.askSlot;
  if (!slot) return;

  const wiz = ensureWizard(sessionId, slot);
  const firstRender = wiz.steps.length === 0;
  addQuestionToWizard(wiz, q);
  pendingAskWidgets.set(q.question_id, { sessionId });
  // Park the view on the first unanswered step. Don't yank the user off a step
  // they're mid-answer on, so only re-home when the current step is unset or
  // already resolved.
  const curResolved = wiz.current == null || wiz.steps[wiz.current]?.resolved;
  if (curResolved) {
    const i = firstUnansweredStep(wiz);
    if (i >= 0) wiz.current = i;
  }
  // When the active step is an unresolved single question already on screen,
  // refresh only the rail so the user's in-progress input survives the arrival
  // of a sibling question. Otherwise (first render, re-homed, or a group step
  // whose item list changed) rebuild the card.
  const cur = wiz.steps[wiz.current];
  if (!firstRender && !curResolved && cur && !cur.resolved && cur.type === "single") {
    refreshWizardRail(wiz);
  } else {
    renderWizard(wiz);
  }
  // Size the card to the real space above the composer now, so its bottom (the
  // Submit/Skip row) is never clipped on the first paint before the observer fires.
  updateAskCardBounds(panel);
  scrollBottom(panel);
}

// ensureWizard returns the session's wizard, creating its row/card in the slot
// on first use.
function ensureWizard(sessionId, slot) {
  let wiz = askWizards.get(sessionId);
  if (wiz && wiz.row.isConnected) return wiz;
  const row = document.createElement("div");
  row.className = "ask-user-row";
  row.setAttribute("data-session-id", sessionId);
  const card = document.createElement("div");
  card.className = "ask-user-card ask-wizard-card";
  row.appendChild(card);
  slot.appendChild(row);
  wiz = { sessionId, row, card, steps: [], current: null, busy: false, collapsed: false, _submit: null };
  row._askWizard = wiz; // so a tab switch can requeue unanswered questions
  // Enter activates the current step's primary action (submit, or advance on a
  // resolved step). Wired once; the handler reads wiz._submit, which each render
  // keeps pointed at the live action. Ignored inside a textarea / when Shift.
  card.addEventListener("keydown", e => {
    if (e.key !== "Enter" || e.shiftKey) return;
    if (e.target && e.target.tagName === "TEXTAREA") return;
    // The title line is itself a button: let Enter on it toggle the fold rather
    // than submit the step hidden behind it. Same for a folded card, whose inputs
    // aren't on screen — Enter there must never answer unseen.
    if (e.target && e.target.closest && e.target.closest(".ask-wizard-head")) return;
    if (wiz.collapsed) return;
    e.preventDefault();
    if (wiz._submit) wiz._submit();
  });
  askWizards.set(sessionId, wiz);
  return wiz;
}

// addQuestionToWizard appends a question as a new step, or merges it into an
// existing group step when it carries a matching group tag.
function addQuestionToWizard(wiz, q) {
  if (q.group) {
    let step = wiz.steps.find(s => s.type === "group" && s.group === q.group);
    if (!step) {
      step = { type: "group", group: q.group, questions: [], scopeIdx: 1, resolved: false, cancelled: false };
      wiz.steps.push(step);
    }
    if (!step.questions.some(x => x.question_id === q.question_id)) step.questions.push(q);
    return;
  }
  if (wiz.steps.some(s => s.type === "single" && s.q.question_id === q.question_id)) return;
  wiz.steps.push({ type: "single", q, resolved: false, answer: null });
}

function firstUnansweredStep(wiz) {
  return wiz.steps.findIndex(s => !s.resolved);
}

// stepWasSkipped reports whether a resolved step was cancelled/skipped (vs
// answered), for the rail glyph and summary icon.
function stepWasSkipped(step) {
  if (step.type === "group") return !!step.cancelled;
  return !!(step.answer && step.answer.cancelled);
}

// renderWizard rebuilds the wizard card: an optional step rail plus the active
// step's body and navigation. The card element persists across renders (only
// its children are replaced), so listeners wired in ensureWizard survive.
function renderWizard(wiz) {
  const { card, steps } = wiz;
  while (card.lastChild) card.removeChild(card.lastChild);
  if (steps.length === 0) return;
  if (wiz.current == null || wiz.current < 0 || wiz.current >= steps.length) {
    const i = firstUnansweredStep(wiz);
    wiz.current = i >= 0 ? i : 0;
  }

  card.appendChild(buildWizardHead(wiz));
  card.classList.toggle("is-collapsed", !!wiz.collapsed);

  const rail = buildWizardRail(wiz);
  if (rail) card.appendChild(rail);

  const step = steps[wiz.current];
  if (step.type === "group") renderGroupStepBody(wiz, step);
  else renderSingleStepBody(wiz, step);
}

// buildWizardHead returns the card's title line: a chevron, the current step's
// title, and a step counter when there are several. The line doubles as the
// fold toggle, so the card can be collapsed to just this line to read the
// transcript underneath it, then reopened to answer.
function buildWizardHead(wiz) {
  const head = document.createElement("button");
  head.type = "button";
  head.className = "ask-wizard-head";
  const chev = document.createElement("span");
  chev.className = "ask-wizard-head-chev";
  chev.textContent = "\u25B6";
  head.appendChild(chev);
  const title = document.createElement("span");
  title.className = "ask-wizard-head-title";
  head.appendChild(title); // filled by paintWizardHead (it depends on the fold)
  if (wiz.steps.length > 1) {
    const count = document.createElement("span");
    count.className = "ask-wizard-head-count";
    count.textContent = (wiz.current + 1) + "/" + wiz.steps.length;
    head.appendChild(count);
  }
  paintWizardHead(wiz, head);
  head.addEventListener("click", () => setWizardCollapsed(wiz, !wiz.collapsed));
  return head;
}

// paintWizardHead syncs the toggle's label + affordances (the chevron itself is
// rotated by CSS off the card's .is-collapsed class). Folded, the line IS the
// card, so it carries the step's title; unfolded, the prompt is right below it
// and repeating it there would only be noise — so it names the action instead.
function paintWizardHead(wiz, head) {
  const title = head.querySelector(".ask-wizard-head-title");
  if (title) {
    title.textContent = wiz.collapsed ? stepTitle(wiz.steps[wiz.current]) : tr("app.askwizard.collapse");
    title.classList.toggle("is-action", !wiz.collapsed);
  }
  head.setAttribute("aria-expanded", wiz.collapsed ? "false" : "true");
  head.setAttribute("data-tip", tr(wiz.collapsed ? "app.askwizard.expand" : "app.askwizard.collapse"));
}

// setWizardCollapsed folds the card to its title line (or unfolds it). It only
// toggles a class — no re-render — so a half-typed answer or a picked choice
// survives a fold; the folded card keeps its place above the composer, and the
// transcript reclaims the freed height.
function setWizardCollapsed(wiz, collapsed) {
  wiz.collapsed = !!collapsed;
  wiz.card.classList.toggle("is-collapsed", wiz.collapsed);
  const head = wiz.card.querySelector(":scope > .ask-wizard-head");
  if (head) paintWizardHead(wiz, head);
  // scrollBottom is a no-op unless the pane was already following the bottom, so
  // a user reading further up is never yanked down by a fold.
  const panel = panelsForSession(wiz.sessionId)[0];
  if (panel) scrollBottom(panel);
}

// buildWizardRail returns the clickable step rail element, or null when there
// is only one step (a lone question reads like the old single card).
function buildWizardRail(wiz) {
  const { steps } = wiz;
  if (steps.length <= 1) return null;
  const rail = document.createElement("div");
  rail.className = "ask-wizard-rail";
  steps.forEach((s, i) => {
    const chip = document.createElement("button");
    chip.type = "button";
    chip.className = "ask-wizard-step";
    if (i === wiz.current) chip.classList.add("is-current");
    if (s.resolved) chip.classList.add("is-done");
    chip.textContent = s.resolved ? (stepWasSkipped(s) ? "✗" : "✓") : String(i + 1);
    chip.setAttribute("data-tip", stepTitle(s));
    chip.addEventListener("click", () => { if (!wiz.busy) { wiz.current = i; renderWizard(wiz); } });
    rail.appendChild(chip);
  });
  const count = document.createElement("span");
  count.className = "ask-wizard-count";
  const done = steps.filter(s => s.resolved).length;
  count.textContent = done
    ? tr("app.askwizard.stepDone", { current: wiz.current + 1, total: steps.length, done })
    : tr("app.askwizard.step", { current: wiz.current + 1, total: steps.length });
  rail.appendChild(count);
  return rail;
}

// refreshWizardRail swaps just the rail in place, leaving the active step body
// untouched — used when a new question lands while the user may be mid-answer
// on the current step, so their typed input / selection survives.
function refreshWizardRail(wiz) {
  // The title line carries the step counter, which also moves when a step lands,
  // and it holds no user input — so swap it wholesale alongside the rail. It must
  // stay the card's first child (the fold hides everything after it).
  const oldHead = wiz.card.querySelector(":scope > .ask-wizard-head");
  const head = buildWizardHead(wiz);
  if (oldHead) wiz.card.replaceChild(head, oldHead);
  else wiz.card.insertBefore(head, wiz.card.firstChild);
  const existing = wiz.card.querySelector(":scope > .ask-wizard-rail");
  const rail = buildWizardRail(wiz);
  if (existing) {
    if (rail) wiz.card.replaceChild(rail, existing);
    else existing.remove();
  } else if (rail) {
    wiz.card.insertBefore(rail, head.nextSibling);
  }
}

// buildAskInput builds the per-kind input controls for a single question and
// returns the fragment plus an answer getter and a preferred focus element.
function buildAskInput(q) {
  const kind = q.kind;
  const choices = Array.isArray(q.choices) ? q.choices : [];
  const el = document.createDocumentFragment();
  let getAnswer, focusEl = null;

  if (kind === "single" || kind === "confirm") {
    const choicesDiv = document.createElement("div");
    choicesDiv.className = "ask-user-choices";
    // Pre-select the suggested default (when valid) so the user can just
    // press Enter / click Submit to accept it.
    let selectedValue = (q.default && choices.includes(q.default)) ? q.default : null;
    const labels = [];
    const paint = () => labels.forEach(l =>
      l.classList.toggle("is-selected", l.dataset.choice === selectedValue));
    choices.forEach(ch => {
      const label = document.createElement("label");
      label.className = "ask-user-choice";
      label.dataset.choice = ch;
      const radio = document.createElement("input");
      radio.type = "radio";
      radio.name = "ask_" + q.question_id;
      radio.value = ch;
      if (ch === selectedValue) { radio.checked = true; focusEl = radio; }
      radio.addEventListener("change", () => { selectedValue = ch; paint(); });
      label.appendChild(radio);
      label.appendChild(document.createTextNode(ch));
      choicesDiv.appendChild(label);
      labels.push(label);
    });
    paint();
    // The choices are numbered: pressing a digit while they have focus picks
    // that choice (Enter then submits, as for a click).
    choicesDiv.addEventListener("keydown", (e) => {
      if (e.ctrlKey || e.metaKey || e.altKey || !/^[1-9]$/.test(e.key)) return;
      const label = labels[Number(e.key) - 1];
      if (!label) return;
      e.preventDefault();
      const radio = label.querySelector("input");
      radio.checked = true;
      radio.focus();
      selectedValue = label.dataset.choice;
      paint();
    });
    el.appendChild(choicesDiv);
    getAnswer = () => selectedValue ? { selected: [selectedValue], text: "", cancelled: false } : null;
  } else if (kind === "multi") {
    const choicesDiv = document.createElement("div");
    choicesDiv.className = "ask-user-choices";
    const checkboxes = [];
    choices.forEach(ch => {
      const label = document.createElement("label");
      label.className = "ask-user-choice";
      const cb = document.createElement("input");
      cb.type = "checkbox";
      cb.value = ch;
      checkboxes.push(cb);
      label.appendChild(cb);
      label.appendChild(document.createTextNode(ch));
      choicesDiv.appendChild(label);
    });
    el.appendChild(choicesDiv);
    let textArea = null;
    if (q.allow_text) {
      textArea = document.createElement("textarea");
      textArea.className = "ask-user-text-input";
      textArea.placeholder = tr("app.askuser.notesPlaceholder");
      el.appendChild(textArea);
    }
    getAnswer = () => {
      const sel = checkboxes.filter(c => c.checked).map(c => c.value);
      return { selected: sel, text: textArea ? textArea.value.trim() : "", cancelled: false };
    };
  } else {
    // text — a password-typed question gets a single-line masked input;
    // everything else gets the regular multi-line textarea.
    let inputEl;
    if (q.password) {
      inputEl = document.createElement("input");
      inputEl.type = "password";
      inputEl.autocomplete = "off";
      inputEl.spellcheck = false;
    } else {
      inputEl = document.createElement("textarea");
    }
    inputEl.className = "ask-user-text-input";
    inputEl.placeholder = tr("app.askuser.answerPlaceholder");
    el.appendChild(inputEl);
    focusEl = inputEl;
    getAnswer = () => ({ selected: [], text: q.password ? inputEl.value : inputEl.value.trim(), cancelled: false });
  }
  return { el, getAnswer, focusEl };
}

// renderSingleStepBody renders one ordinary question step (its prompt + inputs,
// or a read-only summary when already resolved) into the wizard card.
function renderSingleStepBody(wiz, step) {
  const { card } = wiz;
  const q = step.q;
  if (q.kind === "oauth" && !step.resolved) { renderOAuthStepBody(wiz, step); return; }

  const promptEl = document.createElement("div");
  promptEl.className = "ask-user-prompt";
  if (typeof marked !== "undefined" && typeof marked.parse === "function") {
    promptEl.innerHTML = marked.parse(q.prompt || "");
  } else {
    promptEl.textContent = q.prompt;
  }
  if (q.resumed) {
    const note = document.createElement("div");
    note.className = "ask-user-resumed";
    note.textContent = tr("app.askwizard.resumed");
    card.appendChild(note);
  }
  card.appendChild(promptEl);

  if (step.resolved) {
    appendStepSummary(card, step);
    appendWizardNav(wiz, { canSubmit: false });
    return;
  }

  const input = buildAskInput(q);
  card.appendChild(input.el);

  const nav = appendWizardNav(wiz, {
    canSubmit: true,
    skipLabel: tr("common.skip"),
    onSkip: () => submitSingleStep(wiz, step, { selected: [], text: "", cancelled: true }),
    onSubmit: () => {
      const answer = input.getAnswer();
      if (answer) submitSingleStep(wiz, step, answer);
    },
  });

  // Focus the selected radio / text input (or the primary button) so Enter
  // works without a prior click — only when this pane is focused.
  const panel = panelsForSession(wiz.sessionId)[0];
  if (panel && focusedPanelId === panel.id && !wiz.collapsed) {
    (input.focusEl || nav.submitBtn || card).focus();
  }
}

// renderOAuthStepBody renders an MCP sign-in question: the server, a button that
// opens the sign-in page in a new tab, and Cancel. There is no Submit: the server
// resolves the question itself when the sign-in completes, which closes the card.
function renderOAuthStepBody(wiz, step) {
  const { card } = wiz;
  const m = oauthCardModel(step.q, window.BASE_PATH || "");
  const promptEl = document.createElement("div");
  promptEl.className = "ask-user-prompt";
  promptEl.textContent = m.server ? tr("mcp.oauth.connect", { server: m.server }) : (step.q.prompt || "");
  card.appendChild(promptEl);
  const src = step.q.item && step.q.item.source;
  if (src) {
    const note = document.createElement("div");
    note.className = "ask-oauth-source";
    note.textContent = src;
    card.appendChild(note);
  }
  const actions = document.createElement("div");
  actions.className = "ask-user-actions";
  const cancel = document.createElement("button");
  cancel.type = "button";
  cancel.className = "ask-user-cancel-btn";
  cancel.textContent = tr("mcp.oauth.cancel");
  cancel.addEventListener("click", () => {
    if (!wiz.busy) submitSingleStep(wiz, step, { selected: [], text: "", cancelled: true });
  });
  actions.appendChild(cancel);
  const go = document.createElement("button");
  go.type = "button";
  go.className = "ask-user-submit";
  go.textContent = tr("mcp.oauth.connect", { server: m.server });
  go.disabled = !m.href;
  const waiting = document.createElement("div");
  waiting.className = "ask-oauth-waiting";
  waiting.hidden = !step._oauthOpened;
  waiting.textContent = tr("mcp.oauth.waiting");
  const open = () => {
    if (!m.href || step._oauthOpened) return;
    window.open(m.href, "_blank", "noopener");
    step._oauthOpened = true;
    waiting.hidden = false;
  };
  go.addEventListener("click", () => { if (!wiz.busy) { step._oauthOpened = false; open(); } });
  wiz._submit = () => { if (!wiz.busy) open(); };
  actions.appendChild(go);
  card.appendChild(waiting);
  card.appendChild(actions);
}

// ─── Wizard: group step (install bursts) ─────────────────────────────────────
// Friendly plural labels per item kind for the grouped install step.
const ASK_GROUP_KIND_LABELS = {
  skill: tr("askkind.skill"), agent: tr("askkind.agent"), mcp: tr("askkind.mcp"), squad: tr("askkind.squad"),
  a2a: tr("askkind.a2a"), command: tr("askkind.command"), permission: tr("askkind.permission"),
  item: tr("askkind.item"),
};

// The five permission scopes, positional in every grouped question's `choices`
// array ([Deny, allow-once, allow-tool-session, allow-project, allow-always]).
// A grouped step picks one index and applies it to every member question.
const ASK_GROUP_SCOPES = [
  { idx: 0, label: tr("askscope.denyAll") },
  { idx: 1, label: tr("askscope.allowOnce") },
  { idx: 2, label: tr("askscope.allowSession") },
  { idx: 3, label: tr("askscope.allowProject") },
  { idx: 4, label: tr("askscope.allowAlways") },
];

// renderGroupStepBody renders an install-burst step: a "what will be installed"
// list grouped by kind plus one shared set of scope choices (or a read-only
// summary when already resolved).
function renderGroupStepBody(wiz, step) {
  const { card } = wiz;
  const questions = step.questions;

  const title = document.createElement("div");
  title.className = "ask-user-prompt";
  const strong = document.createElement("strong");
  const n = questions.length;
  strong.textContent = trN("app.askuser.installItems", n);
  title.appendChild(strong);
  card.appendChild(title);

  if (step.resolved) {
    appendStepSummary(card, step);
    appendWizardNav(wiz, { canSubmit: false });
    return;
  }

  // Group by kind, preserving first-seen order.
  const byKind = new Map();
  for (const q of questions) {
    const kind = (q.item && q.item.kind) || "item";
    if (!byKind.has(kind)) byKind.set(kind, []);
    byKind.get(kind).push(q);
  }
  const itemsWrap = document.createElement("div");
  itemsWrap.className = "ask-group-items";
  for (const [kind, qs] of byKind) {
    const section = document.createElement("div");
    section.className = "ask-group-section";
    const h = document.createElement("div");
    h.className = "ask-group-kind";
    h.textContent = (ASK_GROUP_KIND_LABELS[kind] || kind) + " (" + qs.length + ")";
    section.appendChild(h);
    for (const q of qs) {
      const it = document.createElement("div");
      it.className = "ask-group-item";
      const nameEl = document.createElement("span");
      nameEl.className = "ask-group-item-name";
      nameEl.textContent = (q.item && q.item.name) || tr("app.askuser.unnamed");
      it.appendChild(nameEl);
      const src = q.item && q.item.source;
      if (src) {
        const srcEl = document.createElement("span");
        srcEl.className = "ask-group-item-src";
        srcEl.textContent = tr("app.askuser.from", { src });
        it.appendChild(srcEl);
      }
      section.appendChild(it);
    }
    itemsWrap.appendChild(section);
  }
  card.appendChild(itemsWrap);

  const choicesDiv = document.createElement("div");
  choicesDiv.className = "ask-user-choices";
  const labels = [];
  const paint = () => labels.forEach(l =>
    l.classList.toggle("is-selected", Number(l.dataset.idx) === step.scopeIdx));
  ASK_GROUP_SCOPES.forEach(s => {
    const label = document.createElement("label");
    label.className = "ask-user-choice";
    label.dataset.idx = String(s.idx);
    const radio = document.createElement("input");
    radio.type = "radio";
    radio.name = "askgrp_" + wiz.sessionId + "_" + step.group;
    radio.value = String(s.idx);
    if (s.idx === step.scopeIdx) radio.checked = true;
    radio.addEventListener("change", () => { step.scopeIdx = s.idx; paint(); });
    label.appendChild(radio);
    label.appendChild(document.createTextNode(s.label));
    choicesDiv.appendChild(label);
    labels.push(label);
  });
  paint();
  card.appendChild(choicesDiv);

  appendWizardNav(wiz, {
    canSubmit: true,
    skipLabel: "Skip all",
    onSkip: () => submitGroupStep(wiz, step, true),
    onSubmit: () => submitGroupStep(wiz, step, false),
  });
}

// ─── Wizard: navigation, submission, finalization ────────────────────────────

// appendWizardNav appends the Back / Skip / Next-or-Submit action row for the
// current step. For an already-resolved step (canSubmit:false) it offers only
// Back / Next navigation. Returns { submitBtn } for focus.
function appendWizardNav(wiz, opts) {
  const { steps, current: i } = wiz;
  const actions = document.createElement("div");
  actions.className = "ask-user-actions";

  if (i > 0) {
    const back = document.createElement("button");
    back.type = "button";
    back.className = "ask-user-cancel-btn ask-wizard-back";
    back.textContent = tr("common.back");
    back.addEventListener("click", () => { if (!wiz.busy) { wiz.current = i - 1; renderWizard(wiz); } });
    actions.appendChild(back);
  }

  let submitBtn = null;
  if (opts.canSubmit) {
    const skip = document.createElement("button");
    skip.type = "button";
    skip.className = "ask-user-cancel-btn";
    skip.textContent = opts.skipLabel || tr("common.skip");
    skip.addEventListener("click", () => { if (!wiz.busy) opts.onSkip(); });
    actions.appendChild(skip);

    submitBtn = document.createElement("button");
    submitBtn.type = "button";
    submitBtn.className = "ask-user-submit";
    // "Next →" while any other step is still unanswered, otherwise "Submit".
    const moreUnanswered = steps.some((s, j) => j !== i && !s.resolved);
    submitBtn.textContent = moreUnanswered ? tr("common.next") : tr("common.submit");
    submitBtn.addEventListener("click", () => { if (!wiz.busy) opts.onSubmit(); });
    actions.appendChild(submitBtn);
    wiz._submit = () => { if (!wiz.busy && !submitBtn.disabled) opts.onSubmit(); };
  } else if (i < steps.length - 1) {
    const next = document.createElement("button");
    next.type = "button";
    next.className = "ask-user-submit";
    next.textContent = tr("common.next");
    next.addEventListener("click", () => { if (!wiz.busy) { wiz.current = i + 1; renderWizard(wiz); } });
    actions.appendChild(next);
    wiz._submit = () => { if (!wiz.busy) { wiz.current = i + 1; renderWizard(wiz); } };
  } else {
    wiz._submit = null;
  }

  wiz.card.appendChild(actions);
  return { submitBtn };
}

// resolveQuestion POSTs one answer. Returns { ok, gone }: ok on success, and
// gone when the server answers 404 — the question is no longer pending (already
// answered, cancelled, or its session ended). Callers dismiss a `gone` card
// instead of leaving Submit/Skip silently 404-ing, which would strand the user
// behind a dead panel masking the session.
async function resolveQuestion(sessionId, questionId, answer) {
  try {
    const res = await apiFetch(`/api/sessions/${sessionId}/ask-user/${questionId}`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(answer),
    });
    return { ok: res.ok, gone: res.status === 404 };
  } catch { return { ok: false, gone: false }; }
}

// setWizardBusy disables/enables every button in the card during an in-flight POST.
function setWizardBusy(wiz, busy) {
  wiz.busy = busy;
  wiz.card.querySelectorAll("button").forEach(b => { b.disabled = busy; });
}

// submitSingleStep resolves an ordinary step's question, then advances.
async function submitSingleStep(wiz, step, answer) {
  if (wiz.busy) return;
  setWizardBusy(wiz, true);
  const { ok, gone } = await resolveQuestion(wiz.sessionId, step.q.question_id, answer);
  setWizardBusy(wiz, false);
  if (!ok && !gone) return; // transient failure — leave the step editable to retry
  // Answered (ok), or already resolved server-side (gone): resolve this step and
  // advance either way. Dismissing on `gone` is what lets a stale card self-heal
  // instead of trapping the user behind Submit/Skip that do nothing.
  pendingAskWidgets.delete(step.q.question_id);
  step.resolved = true;
  step.answer = gone && !ok ? { selected: [], text: "", cancelled: true } : answer;
  afterStepResolved(wiz);
}

// submitGroupStep resolves every member of a group step with the shared scope
// (or cancels them all), then advances. Members whose POST fails are kept.
async function submitGroupStep(wiz, step, cancelled) {
  if (wiz.busy) return;
  setWizardBusy(wiz, true);
  const qs = step.questions.slice();
  const results = await Promise.all(qs.map(q => {
    let answer;
    if (cancelled) {
      answer = { selected: [], text: "", cancelled: true };
    } else {
      const choices = Array.isArray(q.choices) ? q.choices : [];
      const choice = choices[step.scopeIdx];
      if (!choice) return Promise.resolve({ q, ok: false, gone: false });
      answer = { selected: [choice], text: "", cancelled: false };
    }
    return resolveQuestion(wiz.sessionId, q.question_id, answer).then(r => ({ q, ...r }));
  }));
  setWizardBusy(wiz, false);
  // A member that is `gone` (already resolved server-side) is done too — drop it
  // rather than keep retrying a 404, so a stale group step can't get stuck.
  for (const r of results) if (r.ok || r.gone) pendingAskWidgets.delete(r.q.question_id);
  const failed = results.filter(r => !r.ok && !r.gone).map(r => r.q);
  if (failed.length === 0) {
    step.resolved = true;
    step.cancelled = cancelled;
    step.resolvedCount = qs.length;
    afterStepResolved(wiz);
  } else {
    step.questions = failed;
    renderWizard(wiz);
  }
}

// afterStepResolved moves to the next unanswered step, or finalizes the wizard
// when every step is resolved.
function afterStepResolved(wiz) {
  const next = firstUnansweredStep(wiz);
  if (next < 0) { finalizeWizard(wiz); return; }
  wiz.current = next;
  renderWizard(wiz);
  const panel = panelsForSession(wiz.sessionId)[0];
  if (panel) scrollBottom(panel);
}

// appendStepSummary appends a resolved step's one-line summary.
function appendStepSummary(card, step) {
  const resolved = document.createElement("div");
  resolved.className = "ask-user-resolved-text";
  resolved.textContent = stepSummaryText(step);
  card.appendChild(resolved);
}

// stepSummaryText renders the read-only summary line for a resolved step.
function stepSummaryText(step) {
  if (step.type === "group") {
    const count = step.resolvedCount != null ? step.resolvedCount : step.questions.length;
    const noun = "install" + (count === 1 ? "" : "s");
    if (step.cancelled) return "✗ skipped " + count + " " + noun;
    const scope = ASK_GROUP_SCOPES.find(s => s.idx === step.scopeIdx);
    return "✓ " + (scope ? scope.label : "submitted") + " — " + count + " " + noun;
  }
  const q = step.q, a = step.answer || {};
  // Never echo a password answer back to the transcript.
  const maskText = t => q.password && t ? "••••••••" : t;
  if (a.cancelled) return "✗ skipped";
  if (q.kind === "oauth") return "✓ " + tr("mcp.oauth.connected");
  let summary;
  if (a.selected && a.selected.length) {
    summary = a.selected.join(", ");
    if (a.text) summary += " — " + maskText(a.text);
  } else {
    summary = maskText(a.text) || "(empty)";
  }
  return "✓ " + summary;
}

// stepTitle is the rail-chip tooltip AND the fold header's title (the only thing
// a collapsed card shows), so it is localised: the question prompt (plain-ish,
// truncated) or a label for a group step.
function stepTitle(step) {
  if (step.type === "group") return trN("app.askuser.installItems", step.questions.length);
  if (step.q.kind === "oauth" && step.q.item && step.q.item.name) return tr("mcp.oauth.connect", { server: step.q.item.name });
  const t = (step.q.prompt || "").replace(/[#*_`>\n]+/g, " ").replace(/\s+/g, " ").trim();
  if (!t) return tr("app.askwizard.question");
  return t.length > 80 ? t.slice(0, 80) + "…" : t;
}

// finalizeWizard collapses a fully-resolved wizard to a stacked per-step summary
// and moves it into the transcript so it scrolls as history.
function finalizeWizard(wiz) {
  askWizards.delete(wiz.sessionId);
  for (const step of wiz.steps) {
    if (step.type === "group") { for (const q of step.questions) pendingAskWidgets.delete(q.question_id); }
    else pendingAskWidgets.delete(step.q.question_id);
  }
  const { row, card, sessionId } = wiz;
  card.classList.remove("is-collapsed");
  card.classList.add("resolved");
  row.classList.add("resolved");
  while (card.lastChild) card.removeChild(card.lastChild);
  for (const step of wiz.steps) {
    const line = document.createElement("div");
    line.className = "ask-user-resolved-text";
    line.textContent = stepSummaryText(step);
    card.appendChild(line);
  }
  const container = getContainer(sessionId);
  if (container) container.appendChild(row);
  const panel = panelsForSession(sessionId)[0];
  if (panel) scrollBottom(panel);
}

// cancelAskUserWidget handles a server-side ask_user_cancel: it marks the owning
// step resolved/skipped and either re-renders or finalizes the wizard. answered
// is the server's "answered" flag (true when the question was answered rather
// than cancelled — e.g. an OAuth sign-in that finished).
function cancelAskUserWidget(questionId, answered) {
  if (clearSubtleAskByQuestion(questionId)) return;
  const entry = pendingAskWidgets.get(questionId);
  pendingAskWidgets.delete(questionId);
  // Resolve the owning session. pendingAskWidgets now covers both rendered and
  // queued questions; fall back to scanning the per-session queues in case one
  // was parked before that map was populated.
  let sessionId = entry ? entry.sessionId : null;
  if (!sessionId) {
    for (const [sid, list] of queuedAskWidgets) {
      if (list.some(x => x.question_id === questionId)) { sessionId = sid; break; }
    }
  }
  if (!sessionId) return;
  // Drop the cancelled question from the session's queue, so re-opening the
  // session never re-renders a card for a question the server already resolved.
  // Without this, a question cancelled while its session was hidden/background
  // (never rendered, or requeued out of the slot by a tab switch) stayed queued
  // and later rendered a dead card whose Submit/Skip 404 — masking the session
  // with unclickable buttons.
  const queued = queuedAskWidgets.get(sessionId);
  if (queued) {
    const rest = queued.filter(x => x.question_id !== questionId);
    if (rest.length) queuedAskWidgets.set(sessionId, rest);
    else queuedAskWidgets.delete(sessionId);
  }
  const wiz = askWizards.get(sessionId);
  if (!wiz) return;
  for (const step of wiz.steps) {
    if (step.resolved) continue;
    if (step.type === "single" && step.q.question_id === questionId) {
      step.resolved = true;
      // A finished sign-in resolves its card through ask_user_cancel with
      // answered=true; a Stop or timeout carries answered=false.
      step.answer = oauthStepAnswer(step.q, answered === true);
      afterServerCancel(wiz);
      return;
    }
    if (step.type === "group") {
      const idx = step.questions.findIndex(q => q.question_id === questionId);
      if (idx >= 0) {
        step.questions.splice(idx, 1);
        if (step.questions.length === 0) {
          step.resolved = true;
          step.cancelled = true;
          step.resolvedCount = 0;
        }
        afterServerCancel(wiz);
        return;
      }
    }
  }
}

// afterServerCancel re-homes the view onto the first unanswered step (or
// finalizes when none remain) without clobbering an in-flight submit.
function afterServerCancel(wiz) {
  if (firstUnansweredStep(wiz) < 0) { finalizeWizard(wiz); return; }
  if (wiz.steps[wiz.current]?.resolved) {
    const i = firstUnansweredStep(wiz);
    if (i >= 0) wiz.current = i;
  }
  if (!wiz.busy) renderWizard(wiz);
}

// formatTeammateResponse returns a human-readable string for a teammate tool
// response, or null to signal "suppress this output entirely".
function formatTeammateResponse(response) {
  if (!response || typeof response !== "object") return String(response || "");

  // teammate_check: empty mailbox → suppress
  if (response.message === "(none)") return null;

  // teammate_check: message with [Sender] prefix → show structured
  if (typeof response.message === "string") {
    const m = response.message.match(/^\[(.+?)\]\s*([\s\S]*)$/);
    if (m) return `From: ${m[1]}\n\n${m[2].trim()}`;
    return response.message;
  }

  // teammate_ask: {"reply": "..."}
  if (typeof response.reply === "string") {
    const m = response.reply.match(/^\[(.+?)\]\s*([\s\S]*)$/);
    if (m) return `From: ${m[1]}\n\n${m[2].trim()}`;
    return response.reply;
  }

  // teammate_tell: {"result": "delivered"}
  if (typeof response.result === "string") return response.result;

  // teammate_list: {"sessions": {"name": "addr", ...}}
  if (response.sessions && typeof response.sessions === "object") {
    const names = Object.keys(response.sessions);
    return names.length === 0 ? "(no sessions available)" : names.join("\n");
  }

  return JSON.stringify(response, null, 2);
}

function resolveToolCall(block, response, durationMs) {
  const isError = response && typeof response === "object" && typeof response.error === "string";
  const toolName = block.dataset.toolName || "";
  const isTeammate = /^teammate/.test(toolName);

  const dot = block.querySelector(".tool-dot");
  if (dot) { dot.classList.remove("pending"); dot.classList.add(isError ? "error" : "done"); }
  setToolTime(block, durationMs);

  const slot = block.querySelector(".tool-out-slot");
  if (!slot) return;

  if (isTeammate && !isError) {
    const formatted = formatTeammateResponse(response);
    if (formatted === null) {
      // Empty teammate output (e.g. teammate_check on empty mailbox):
      // remove the whole chip so it doesn't clutter the transcript.
      const row = block.closest(".tool-row");
      const parentNested = block.parentElement && block.parentElement.classList.contains("tool-nested")
        ? block.parentElement
        : null;
      block.remove();
      if (parentNested && parentNested.children.length === 0) parentNested.remove();
      if (row && row.children.length === 0) row.remove();
      return;
    }
    const outDiv = document.createElement("div");
    outDiv.className = "tool-section";
    outDiv.innerHTML = `<div class="tool-section-label label-out">OUT</div>
       <pre class="tool-pre output">${escHtml(formatted)}</pre>`;
    slot.replaceWith(outDiv);
    return;
  }

  // load_skill returns the skill's SKILL.md body in `instructions` (markdown)
  // alongside its `frontmatter`/`skill_name`. Render that body as markdown
  // rather than dumping the whole JSON object as a <pre>.
  const isSkillLoad = /^load_skill/.test(toolName);
  if (isSkillLoad && !isError && response && typeof response === "object"
      && typeof response.instructions === "string") {
    const outDiv = document.createElement("div");
    outDiv.className = "tool-section";
    const label = document.createElement("div");
    label.className = "tool-section-label label-out";
    label.textContent = "SKILL";
    outDiv.appendChild(label);

    // Surface the dependency gate's notice (e.g. a missing/declined install)
    // so the user sees why a skill may be running in its fallback mode.
    if (typeof response.dependency_status === "string" && response.dependency_status.trim()) {
      const note = document.createElement("div");
      note.className = "tool-skill-note";
      note.textContent = response.dependency_status.trim();
      outDiv.appendChild(note);
    }

    const md = document.createElement("div");
    md.className = "tool-md";
    if (typeof marked !== "undefined" && typeof marked.parse === "function") {
      md.innerHTML = marked.parse(response.instructions);
    } else {
      md.textContent = response.instructions;
    }
    outDiv.appendChild(md);
    slot.replaceWith(outDiv);
    return;
  }

  const text = isError ? response.error : extractResponse(response);
  const outDiv = document.createElement("div");
  outDiv.className = "tool-section";
  outDiv.innerHTML = isError
    ? `<div class="tool-section-label label-error">ERROR</div>
       <pre class="tool-pre tool-error">${escHtml(text)}</pre>`
    : `<div class="tool-section-label label-out">OUT</div>
       <pre class="tool-pre output">${escHtml(text)}</pre>`;

  // If the tool returned references to image files (image_generator,
  // MCP image tools, etc.), render thumbnails alongside the textual output.
  if (!isError) {
    // MCP tools list their images/audio under `media`; those are served by
    // the session media route and shown below, so their paths are left out
    // of the path-sniffing gallery.
    const media = toolMediaRefs(response);
    const mediaPaths = new Set(media.map(m => m.path));
    const sniffed = media.length && response && typeof response === "object"
      ? Object.fromEntries(Object.entries(response).filter(([k]) => k !== "media"))
      : response;
    const imagePaths = collectImagePathsFromResponse(sniffed).filter(p => !mediaPaths.has(p));
    if (media.length) outDiv.appendChild(buildToolMediaGallery(media, sessionIdOfNode(block)));
    if (imagePaths.length > 0) {
      const gallery = document.createElement("div");
      gallery.className = "tool-image-gallery";
      imagePaths.forEach(p => {
        const img = document.createElement("img");
        img.setAttribute("src", p);
        img.alt = p;
        img.loading = "lazy";
        gallery.appendChild(img);
      });
      outDiv.appendChild(gallery);
      rewriteLocalImages(gallery);
    }
  }
  slot.replaceWith(outDiv);
  // An MCP App tool result: its card shows after the run.
  if (!isError) maybeAppendAppCard(block, response);
}

// ─── MCP tool media (images / audio) ──────────────────────────────────────────
// An MCP tool result lists the images and audio it returned under `media`
// (core/toolmedia.MediaRef: kind, mime, file, path, bytes, index). The files
// are served by GET /api/sessions/:id/media/:file and fetched with the auth
// header as blob URLs.

const TOOL_MEDIA_FILE_RE = /^[A-Za-z0-9._-]+$/;
const toolMediaBlobCache = new Map(); // sid|file → Promise<objectURL>

function toolMediaRefs(response) {
  if (!response || typeof response !== "object" || !Array.isArray(response.media)) return [];
  return response.media.filter(m => m && typeof m === "object"
    && (m.kind === "image" || m.kind === "audio")
    && typeof m.file === "string" && TOOL_MEDIA_FILE_RE.test(m.file));
}

function fetchToolMediaURL(sessionId, file) {
  const key = sessionId + "|" + file;
  if (!toolMediaBlobCache.has(key)) {
    const p = apiFetch(`/api/sessions/${encodeURIComponent(sessionId)}/media/${encodeURIComponent(file)}`)
      .then(res => {
        if (!res.ok) throw new Error(String(res.status));
        return res.blob();
      })
      .then(blob => URL.createObjectURL(blob));
    p.catch(() => toolMediaBlobCache.delete(key)); // retry on the next render
    toolMediaBlobCache.set(key, p);
  }
  return toolMediaBlobCache.get(key);
}

function buildToolMediaGallery(refs, sessionId) {
  const gallery = document.createElement("div");
  gallery.className = "tool-media-gallery";
  for (const ref of refs) {
    const isImage = ref.kind === "image";
    const item = document.createElement("div");
    item.className = "tool-media-item tool-media-" + ref.kind;
    const label = tr(isImage ? "chat.toolMedia.image" : "chat.toolMedia.audio", { n: ref.index || 1 });
    let el;
    if (isImage) {
      el = document.createElement("button");
      el.type = "button";
      el.className = "tool-media-thumb";
      el.setAttribute("data-tip", tr("chat.toolMedia.open"));
      el.setAttribute("aria-label", label);
      const img = document.createElement("img");
      img.alt = label;
      el.appendChild(img);
      el.addEventListener("click", () => previewFile(ref.path, sessionId));
    } else {
      el = document.createElement("audio");
      el.controls = true;
      el.preload = "metadata";
      el.setAttribute("aria-label", label);
    }
    item.appendChild(el);
    gallery.appendChild(item);
    if (!sessionId) { item.classList.add("is-unavailable"); continue; }
    fetchToolMediaURL(sessionId, ref.file).then(url => {
      if (isImage) el.querySelector("img").src = url; else el.src = url;
    }).catch(() => {
      item.classList.add("is-unavailable");
      item.textContent = tr("chat.toolMedia.unavailable", { label });
    });
  }
  return gallery;
}

// ─── MCP app cards (MCP Apps, SEP-1865) ───────────────────────────────────────
// A tool result carrying `ui` ({server, resource_uri, tool, call_id, file})
// renders an app card after its tool run: header (server · tool, sandbox badge,
// fullscreen, close), the app's frame, the text result folded below. The frame
// talks JSON-RPC over postMessage; window.MCPApps (mcp-apps.js) holds the
// policy and lifecycle logic, this section the DOM and the server routes.
// Sealed mode: an opaque-origin srcdoc iframe. Proxy mode: the sandbox proxy
// page on apps_origin, which builds the View's frame from what we send.

const APP_UI_FILE_RE = /^[A-Za-z0-9_-]+$/;
const appCards = new Set();    // live card records (see buildAppCard)
const appConsents = new Set(); // MCPApps.consentKey(session, server): "Allow for this app"
let appsModePromise = null;

// appsMode reads GET /api/mcp/apps once: {mode:"proxy", origin} or {mode:"sealed"}.
function appsMode() {
  if (!appsModePromise) {
    appsModePromise = apiFetch("/api/mcp/apps")
      .then(r => (r.ok ? r.json() : {}))
      .catch(() => ({}))
      .then(d => (d && d.mode === "proxy" && typeof d.apps_origin === "string" && d.apps_origin
        ? { mode: "proxy", origin: d.apps_origin.replace(/\/+$/, "") }
        : { mode: "sealed" }));
  }
  return appsModePromise;
}

// toolUIRef returns a tool response's view reference, or null.
function toolUIRef(response) {
  const ui = response && typeof response === "object" ? response.ui : null;
  if (!ui || typeof ui !== "object") return null;
  if (typeof ui.server !== "string" || !ui.server || typeof ui.tool !== "string"
      || typeof ui.file !== "string" || !APP_UI_FILE_RE.test(ui.file)) return null;
  return ui;
}

// maybeAppendAppCard adds the app card of a resolved tool block, after its run
// (and after any card already following it, so cards keep call order).
function maybeAppendAppCard(block, response) {
  if (!window.MCPApps) return;
  const ref = toolUIRef(response);
  const sid = sessionIdOfNode(block);
  if (!ref || !sid) return;
  const group = block.closest(".tool-group");
  if (!group || !group.parentNode) return;
  let after = group;
  while (after.nextElementSibling && after.nextElementSibling.classList.contains("mcp-app-card")) after = after.nextElementSibling;
  if (group.parentNode.querySelector(`:scope > .mcp-app-card[data-call="${ref.file}"]`)) return;
  const rec = buildAppCard(ref, sid, response);
  after.after(rec.card);
  scrollBottom(paneOfNode(rec.card));
}

function appResourceCSP(csp) {
  if (!csp || typeof csp !== "object") return null;
  const any = ["connect", "resource", "frame", "base_uri"].some(k => Array.isArray(csp[k]) && csp[k].length);
  return any ? csp : null; // nothing declared: the spec's default policy
}

function appDeclaredDomains(csp) {
  if (!csp) return [];
  const out = [];
  for (const k of ["connect", "resource", "frame", "base_uri"]) {
    for (const d of (Array.isArray(csp[k]) ? csp[k] : [])) if (!out.includes(d)) out.push(d);
  }
  return out;
}

function buildAppCard(ref, sid, response) {
  const card = document.createElement("div");
  card.className = "mcp-app-card";
  card.dataset.call = ref.file;
  card.innerHTML = `
    <div class="mcp-app-head">
      <span class="mcp-app-title"></span>
      <span class="mcp-app-badge"></span>
      <span class="mcp-app-spacer"></span>
      <button type="button" class="mcp-app-btn mcp-app-fs" hidden></button>
      <button type="button" class="mcp-app-btn mcp-app-close"></button>
    </div>
    <div class="mcp-app-body"><div class="mcp-app-status"></div></div>
    <div class="mcp-app-consent" hidden>
      <div class="mcp-app-consent-label"></div>
      <div class="mcp-app-consent-text"></div>
      <div class="mcp-app-consent-actions">
        <button type="button" class="mcp-app-deny"></button>
        <button type="button" class="mcp-app-allow"></button>
        <button type="button" class="mcp-app-allow-app"></button>
      </div>
    </div>
    <details class="mcp-app-fallback"><summary></summary><pre class="tool-pre output"></pre></details>`;
  card.querySelector(".mcp-app-title").textContent = `${ref.server} · ${ref.tool}`;
  const fs = card.querySelector(".mcp-app-fs");
  fs.textContent = "⤢";
  fs.setAttribute("data-tip", tr("chat.app.fullscreen"));
  fs.setAttribute("aria-label", tr("chat.app.fullscreen"));
  const close = card.querySelector(".mcp-app-close");
  close.textContent = "×";
  close.setAttribute("data-tip", tr("chat.app.close"));
  close.setAttribute("aria-label", tr("chat.app.close"));
  card.querySelector(".mcp-app-consent-label").textContent = tr("chat.app.consent");
  card.querySelector(".mcp-app-allow").textContent = tr("chat.app.allow");
  card.querySelector(".mcp-app-allow-app").textContent = tr("chat.app.allowApp");
  card.querySelector(".mcp-app-deny").textContent = tr("chat.app.deny");
  card.querySelector(".mcp-app-fallback summary").textContent = tr("chat.app.textResult");
  card.querySelector(".mcp-app-status").textContent = tr("chat.app.loading");

  const rec = {
    card, ref, sid, iframe: null, mode: "sealed", origin: "", res: null, data: null,
    lc: null, lcWindow: null, declaredModes: null, displayMode: "inline", closed: false,
    consent: null, messageBusy: false, height: 320,
  };
  appCards.add(rec);
  setAppFallback(rec, response);
  fs.addEventListener("click", () => setAppDisplayMode(rec, rec.displayMode === "fullscreen" ? "inline" : "fullscreen"));
  close.addEventListener("click", () => closeAppCard(rec));
  loadAppCard(rec);
  return rec;
}

function setAppFallback(rec, response) {
  let text = rec.data ? MCPApps.resultText(rec.data.result) : "";
  if (!text && response && typeof response === "object") {
    const rest = Object.fromEntries(Object.entries(response).filter(([k]) => k !== "ui"));
    text = extractResponse(rest);
  }
  rec.card.querySelector(".mcp-app-fallback pre").textContent = text || "";
  rec.card.querySelector(".mcp-app-fallback").hidden = !text;
}

function setAppStatus(rec, text, isError) {
  const st = rec.card.querySelector(".mcp-app-status");
  st.textContent = text || "";
  st.hidden = !text;
  st.classList.toggle("is-error", !!isError);
}

async function loadAppCard(rec) {
  const base = `/api/sessions/${encodeURIComponent(rec.sid)}/apps`;
  const q = `?call=${encodeURIComponent(rec.ref.file)}`;
  const getJSON = async (url) => {
    const r = await apiFetch(url);
    if (!r.ok) throw new Error(String(r.status));
    return r.json();
  };
  let mode, res, data;
  try {
    [mode, res, data] = await Promise.all([appsMode(), getJSON(base + "/resource" + q), getJSON(base + "/result" + q)]);
  } catch (e) {
    console.warn("mcp app: could not load", rec.ref.server, rec.ref.tool, e);
    setAppStatus(rec, tr("chat.app.loadFailed"), true);
    rec.card.querySelector(".mcp-app-fallback").open = true;
    return;
  }
  if (rec.closed) return;
  rec.mode = mode.mode;
  rec.origin = mode.origin || "";
  rec.res = res;
  rec.data = data;
  setAppFallback(rec, null);
  const csp = appResourceCSP(res.csp);
  const badge = rec.card.querySelector(".mcp-app-badge");
  badge.textContent = tr(rec.mode === "proxy" ? "chat.app.isolated" : "chat.app.sandboxed");
  const doms = appDeclaredDomains(csp);
  badge.setAttribute("data-tip", doms.length ? tr("chat.app.domains", { domains: doms.join(", ") }) : tr("chat.app.noDomains"));
  rec.card.querySelector(".mcp-app-fs").hidden = false;
  if (res.prefers_border === false) rec.card.classList.add("no-border");

  const iframe = document.createElement("iframe");
  iframe.className = "mcp-app-frame";
  iframe.setAttribute("aria-label", `${rec.ref.server} ${rec.ref.tool}`);
  const allow = MCPApps.frameAllow(res.permissions);
  if (allow) iframe.setAttribute("allow", allow);
  iframe.style.height = rec.height + "px";
  if (rec.mode === "proxy") {
    iframe.setAttribute("sandbox", "allow-scripts allow-same-origin allow-forms");
    iframe.src = MCPApps.proxyFrameSrc(rec.origin, location.origin);
  } else {
    iframe.setAttribute("sandbox", "allow-scripts allow-forms");
    iframe.srcdoc = MCPApps.injectCSP(String(res.html || ""), MCPApps.buildCSP(csp, "sealed"));
  }
  // A frame re-inserted into the page (session switched back, panes rebuilt)
  // is a new View: ensureAppLifecycle starts a fresh lifecycle for it.
  // A second load of the same window in sealed mode is the View navigating its
  // own frame: that page runs without our CSP, so the bridge stops.
  iframe.addEventListener("load", () => onAppFrameLoad(rec));
  rec.iframe = iframe;
  rec.card.querySelector(".mcp-app-body").appendChild(iframe);
  ensureAppLifecycle(rec);
}

function onAppFrameLoad(rec) {
  if (rec.closed || !rec.iframe) return;
  if (MCPApps.frameLoad(rec, rec.iframe.contentWindow, rec.mode) === "navigated") {
    rec.navigated = true;
    if (rec.lc) rec.lc.close();
    setAppStatus(rec, tr("chat.app.navigated"), true);
    rec.card.querySelector(".mcp-app-fallback").open = true;
    return;
  }
  rec.navigated = false;
  ensureAppLifecycle(rec);
}

// ensureAppLifecycle binds a lifecycle to the frame's current window, starting
// a new one when the window changed (a reloaded View) or the last one closed.
function ensureAppLifecycle(rec) {
  if (rec.closed || rec.disposing || rec.navigated || !rec.iframe || !rec.data) return;
  const w = rec.iframe.contentWindow;
  if (!w) return;
  if (rec.lc && rec.lcWindow === w && rec.lc.state !== "closed") return;
  rec.lcWindow = w;
  rec.declaredModes = null;
  if (!rec.card.querySelector(".mcp-app-status").classList.contains("is-error")) setAppStatus(rec, tr("chat.app.loading"));
  rec.lc = MCPApps.createLifecycle(msg => postToApp(rec, msg), {
    initializeResult: params => appInitializeResult(rec, params),
    onInitTimeout: () => {
      if (!rec.card.isConnected) return;
      setAppStatus(rec, tr("chat.app.notStarted"), true);
      rec.card.querySelector(".mcp-app-fallback").open = true;
    },
  });
  rec.lc.toolInput(rec.data.arguments || {});
  if (rec.data.result) rec.lc.toolResult(rec.data.result);
}

function postToApp(rec, msg) {
  if (rec.navigated) return;
  const w = rec.iframe && rec.iframe.contentWindow;
  if (!w) return;
  w.postMessage(msg, rec.mode === "proxy" ? rec.origin : "*");
}

function appStyleVariables() {
  const v = (name, fb) => cssHex(`var(${name})`, fb);
  const font = getComputedStyle(document.documentElement).getPropertyValue("--font-ui").trim();
  const out = {
    "--color-background-primary": v("--bg", "#ffffff"),
    "--color-background-secondary": v("--bg-panel", "#f5f5f5"),
    "--color-text-primary": v("--text", "#000000"),
    "--color-text-secondary": v("--text-muted", "#555555"),
    "--color-border-primary": v("--border", "#cccccc"),
    "--color-ring-primary": v("--accent", "#c96442"),
  };
  if (font) out["--font-sans"] = font;
  return out;
}

function appHostContext(rec) {
  let timeZone;
  try { timeZone = Intl.DateTimeFormat().resolvedOptions().timeZone; } catch (_) { /* unknown */ }
  return MCPApps.hostContext({
    theme: themeIsLight() ? "light" : "dark",
    locale: (window.I18N && I18N.locale) || "en",
    timeZone,
    displayMode: rec.displayMode,
    tool: { name: rec.ref.tool },
    variables: appStyleVariables(),
  });
}

function appInitializeResult(rec, params) {
  const caps = params && params.appCapabilities;
  rec.declaredModes = caps && Array.isArray(caps.availableDisplayModes) ? caps.availableDisplayModes : null;
  const st = updateStatus;
  return {
    protocolVersion: MCPApps.PROTOCOL_VERSION,
    hostCapabilities: { openLinks: {}, serverTools: {}, serverResources: {}, logging: {}, sandbox: {} },
    hostInfo: { name: "omnis", version: (st && st.current) || "dev" },
    hostContext: appHostContext(rec),
  };
}

function appContextChanged(rec) {
  if (rec.lc && rec.lc.state === "initialized") {
    postToApp(rec, { jsonrpc: "2.0", method: "ui/notifications/host-context-changed", params: appHostContext(rec) });
  }
}

function setAppDisplayMode(rec, mode) {
  const changed = rec.displayMode !== mode;
  rec.displayMode = mode;
  layoutAppCard(rec);
  if (changed) appContextChanged(rec);
}

// layoutAppCard places a fullscreen card over its chat pane (fixed to the
// pane's rect; nothing moves in the DOM, so the frame keeps its state).
function layoutAppCard(rec) {
  const full = rec.displayMode === "fullscreen";
  rec.card.classList.toggle("is-fullscreen", full);
  const fs = rec.card.querySelector(".mcp-app-fs");
  const label = tr(full ? "chat.app.exitFullscreen" : "chat.app.fullscreen");
  fs.setAttribute("data-tip", label);
  fs.setAttribute("aria-label", label);
  if (full) {
    const pane = rec.card.closest(".chat-pane");
    const r = (pane || document.body).getBoundingClientRect();
    Object.assign(rec.card.style, { top: r.top + "px", left: r.left + "px", width: r.width + "px", height: r.height + "px" });
    if (rec.iframe) rec.iframe.style.height = "";
  } else {
    rec.card.style.top = rec.card.style.left = rec.card.style.width = rec.card.style.height = "";
    if (rec.iframe) rec.iframe.style.height = rec.height + "px";
  }
}

// teardownAppCardsIn asks the Views of the cards under root to tear down
// (each waits ≤ 1 s); dispose also forgets the cards (they will not come back).
function teardownAppCardsIn(root, reason, dispose) {
  const waits = [];
  for (const rec of [...appCards]) {
    if (!root || !root.contains(rec.card)) continue;
    if (rec.displayMode === "fullscreen") { rec.displayMode = "inline"; layoutAppCard(rec); }
    if (rec.consent) answerAppConsent(rec, "deny");
    const done = rec.lc ? rec.lc.teardown(reason || "host") : Promise.resolve();
    // A disposed card stays routable until its View answered the teardown.
    if (dispose) { rec.disposing = true; waits.push(done.then(() => { rec.closed = true; appCards.delete(rec); })); }
    else waits.push(done);
  }
  return Promise.all(waits);
}

async function closeAppCard(rec) {
  if (rec.consent) answerAppConsent(rec, "deny");
  if (rec.lc) await rec.lc.teardown("closed");
  rec.closed = true;
  appCards.delete(rec);
  rec.displayMode = "inline";
  layoutAppCard(rec);
  if (rec.iframe) { rec.iframe.remove(); rec.iframe = null; }
  rec.card.classList.add("is-closed");
  rec.card.querySelector(".mcp-app-fs").hidden = true;
  rec.card.querySelector(".mcp-app-close").hidden = true;
  setAppStatus(rec, tr("chat.app.closed"));
}

function replyApp(rec, id, result) {
  if (!rec.closed && rec.lc && rec.lc.state !== "closed") postToApp(rec, { jsonrpc: "2.0", id, result });
}
function replyAppError(rec, id, code, message) {
  if (!rec.closed && rec.lc && rec.lc.state !== "closed") postToApp(rec, { jsonrpc: "2.0", id, error: { code, message } });
}

window.addEventListener("message", (ev) => {
  for (const rec of appCards) {
    if (!rec.iframe || rec.closed) continue;
    const w = rec.iframe.contentWindow;
    if (rec.navigated && ev.source === w) return; // a navigated View is no longer heard
    if (!MCPApps.acceptsOnlyOwnFrame(ev, w, rec.mode === "proxy" ? rec.origin : "null")) continue;
    onAppMessage(rec, ev.data);
    return;
  }
});

function onAppMessage(rec, msg) {
  if (rec.mode === "proxy" && !rec.disposing && msg && msg.method === "ui/notifications/sandbox-proxy-ready") {
    ensureAppLifecycle(rec);
    if (!rec.lc || rec.lc.proxyReadySeen) return; // once per lifecycle (per View window)
    rec.lc.proxyReadySeen = true;
    postToApp(rec, {
      jsonrpc: "2.0", method: "ui/notifications/sandbox-resource-ready",
      params: {
        html: String(rec.res.html || ""),
        csp: MCPApps.buildCSP(appResourceCSP(rec.res.csp), "proxy"),
        permissions: Array.isArray(rec.res.permissions) ? rec.res.permissions : [],
      },
    });
    return;
  }
  const v = MCPApps.validateMessage(msg);
  if (!v.ok) { console.warn(`mcp app ${rec.ref.server}/${rec.ref.tool}: rejected message: ${v.error}`); return; }
  if (rec.disposing && v.kind !== "response") return;
  ensureAppLifecycle(rec);
  if (!rec.lc) return;
  if (rec.lc.onMessage(msg)) {
    if (msg.method === "ui/notifications/initialized" && rec.lc.state === "initialized") setAppStatus(rec, "");
    return;
  }
  if (v.kind === "response") return;
  if (v.kind === "notification") {
    const p = msg.params || {};
    if (msg.method === "ui/notifications/size-changed") {
      const h = Number(p.height);
      if (isFinite(h) && h > 0) {
        rec.height = Math.min(Math.ceil(h), MCPApps.INLINE_MAX_HEIGHT);
        if (rec.displayMode === "inline" && rec.iframe) rec.iframe.style.height = rec.height + "px";
      }
    } else if (msg.method === "notifications/message") {
      console.log(`[app ${rec.ref.server}/${rec.ref.tool}]`, p.level || "info", p.data);
    }
    return;
  }
  if (rec.lc.state !== "initialized") { replyAppError(rec, msg.id, -32600, "not initialized"); return; }
  const p = msg.params || {};
  switch (msg.method) {
    case "tools/call":
    case "resources/read":
      appRPC(rec, msg.id, msg.method, p);
      return;
    case "ui/open-link": {
      const url = MCPApps.safeLink(p.url);
      if (!url) { replyAppError(rec, msg.id, -32602, "only http and https links can be opened"); return; }
      window.open(url, "_blank", "noopener,noreferrer");
      replyApp(rec, msg.id, {});
      return;
    }
    case "ui/request-display-mode": {
      const mode = MCPApps.allowedDisplayMode(p.mode, rec.declaredModes);
      setAppDisplayMode(rec, mode);
      replyApp(rec, msg.id, { mode });
      return;
    }
    case "ui/update-model-context":
      appModelContext(rec, msg.id, p);
      return;
    case "ui/message":
      appMessage(rec, msg.id, p);
      return;
    default:
      replyAppError(rec, msg.id, -32601, "Method not found");
  }
}

async function appRPC(rec, id, method, params) {
  try {
    const body0 = MCPApps.rpcBody({ call: rec.ref.file, method, params });
    if (body0 === null) { replyAppError(rec, id, -32600, "request too large"); return; }
    const r = await apiFetch(`/api/sessions/${encodeURIComponent(rec.sid)}/apps/rpc`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: body0,
    });
    const body = await r.json().catch(() => ({}));
    if (!r.ok) { replyAppError(rec, id, r.status === 429 ? -32000 : -32603, body.error || `HTTP ${r.status}`); return; }
    if (body.error) { replyAppError(rec, id, body.error.code || -32603, body.error.message || "error"); return; }
    replyApp(rec, id, body.result === undefined ? {} : body.result);
  } catch (e) {
    replyAppError(rec, id, -32603, "request failed");
  }
}

async function appModelContext(rec, id, params) {
  try {
    const body0 = MCPApps.rpcBody({ call: rec.ref.file, text: MCPApps.modelContextText(params) });
    if (body0 === null) { replyAppError(rec, id, -32600, "request too large"); return; }
    const r = await apiFetch(`/api/sessions/${encodeURIComponent(rec.sid)}/apps/context`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: body0,
    });
    if (!r.ok) { const b = await r.json().catch(() => ({})); replyAppError(rec, id, -32603, b.error || `HTTP ${r.status}`); return; }
    replyApp(rec, id, {});
  } catch (e) {
    replyAppError(rec, id, -32603, "request failed");
  }
}

// appMessage handles ui/message: nothing is sent without the user's click in
// the card (or an earlier "Allow for this app" for this server in this session).
// One ui/message per card at a time (awaiting consent or being sent): the
// strip sits below the frame (showing it never moves the frame under the
// pointer) and its buttons ignore clicks for APP_CONSENT_ARM_MS, Deny focused.
const APP_CONSENT_ARM_MS = 500;
function appMessage(rec, id, params) {
  if (rec.messageBusy) { replyAppError(rec, id, -32000, "busy"); return; }
  const text = MCPApps.appMessageText(rec.ref.server, rec.ref.tool, MCPApps.messageText(params));
  if (!text) { replyAppError(rec, id, -32602, "the message has no text"); return; }
  rec.messageBusy = true;
  if (appConsents.has(MCPApps.consentKey(rec.sid, rec.ref.server))) { sendAppMessage(rec, id, text); return; }
  rec.consent = { id, text };
  const box = rec.card.querySelector(".mcp-app-consent");
  box.querySelector(".mcp-app-consent-text").textContent = MCPApps.visibleConsentText(text);
  const actions = box.querySelector(".mcp-app-consent-actions");
  const btns = {
    allow: box.querySelector(".mcp-app-allow"),
    app: box.querySelector(".mcp-app-allow-app"),
    deny: box.querySelector(".mcp-app-deny"),
  };
  const armed = { at: Date.now() + APP_CONSENT_ARM_MS };
  rec.consent.armed = armed;
  actions.classList.add("is-arming");
  for (const b of Object.values(btns)) b.disabled = true;
  const click = (answer) => () => { if (Date.now() >= armed.at && rec.consent && rec.consent.armed === armed) answerAppConsent(rec, answer); };
  btns.allow.onclick = click("allow");
  btns.app.onclick = click("app");
  btns.deny.onclick = click("deny");
  box.hidden = false;
  btns.deny.disabled = false; // focusable at once; its click still waits for the timer
  btns.deny.focus({ preventScroll: true });
  setTimeout(() => {
    if (!rec.consent || rec.consent.armed !== armed) return;
    actions.classList.remove("is-arming");
    for (const b of Object.values(btns)) b.disabled = false;
  }, APP_CONSENT_ARM_MS);
}

function answerAppConsent(rec, answer) {
  const c = rec.consent;
  if (!c) return;
  rec.consent = null;
  rec.card.querySelector(".mcp-app-consent").hidden = true;
  if (answer === "deny") { rec.messageBusy = false; replyAppError(rec, c.id, -32000, "The user declined to send the message"); return; }
  if (answer === "app") appConsents.add(MCPApps.consentKey(rec.sid, rec.ref.server));
  sendAppMessage(rec, c.id, c.text);
}

// sendAppMessage sends through the normal send path (a steering note when a
// turn is running), from a pane showing the session.
function sendAppMessage(rec, id, text) {
  const panel = panelsForSession(rec.sid)[0];
  if (!panel) { rec.messageBusy = false; replyAppError(rec, id, -32000, "the conversation is not open"); return; }
  if (archivedSessions.has(rec.sid)) { rec.messageBusy = false; replyAppError(rec, id, -32000, "the conversation is archived"); return; }
  sendMessage(panel, { text })
    .catch(e => console.error("mcp app message failed:", e))
    .finally(() => { rec.messageBusy = false; });
  replyApp(rec, id, {});
}

// Theme changes reach every running View.
new MutationObserver(() => {
  for (const rec of appCards) appContextChanged(rec);
}).observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme"] });

window.addEventListener("resize", () => {
  for (const rec of appCards) if (rec.displayMode === "fullscreen") layoutAppCard(rec);
});

// Capture phase on window: Escape leaving an app's full screen must not also
// reach the page's other Escape handlers (closing dialogs, panels…).
window.addEventListener("keydown", (e) => {
  if (e.key !== "Escape") return;
  for (const rec of appCards) {
    if (rec.displayMode === "fullscreen") { setAppDisplayMode(rec, "inline"); e.preventDefault(); e.stopPropagation(); }
  }
}, true);

// ─── API helpers ─────────────────────────────────────────────────────────────

// mcpOAuthConnect starts a sign-in for an MCP server and opens it in a new tab;
// mcpOAuthSignOut drops the caller's connection.
async function mcpOAuthConnect(server, sessionId) {
  // Open the tab synchronously on the click so popup blockers allow it, then
  // point it at the sign-in page once the start route answers.
  const w = window.open("about:blank", "_blank");
  if (w) w.opener = null;
  const fail = () => { if (w) w.close(); showToast(tr("mcp.oauth.startFailed", { server }), "err"); return false; };
  try {
    const res = await apiFetch(`/api/mcp/oauth/${encodeURIComponent(server)}/start`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(sessionId ? { session: sessionId } : {}),
    });
    if (!res.ok) return fail();
    const { url } = await res.json();
    if (!oauthLinkOk(url, window.BASE_PATH || "")) return fail();
    if (!w) { window.open(url, "_blank", "noopener"); return true; }
    w.location.href = url;
    return true;
  } catch (_) { return fail(); }
}
async function mcpOAuthSignOut(server) {
  try {
    const res = await apiFetch(`/api/mcp/oauth/${encodeURIComponent(server)}`, { method: "DELETE" });
    return res.ok;
  } catch (_) { return false; }
}
window.mcpOAuthConnect = mcpOAuthConnect;
window.mcpOAuthSignOut = mcpOAuthSignOut;

async function apiFetch(path, opts = {}) {
  const headers = authHeaders(opts.headers || {});
  if (opts.body && !(opts.body instanceof FormData) && !headers["Content-Type"]) headers["Content-Type"] = "application/json";
  const res = await fetch((window.BASE_PATH || "") + path, { ...opts, headers });
  if (res.status === 401) {
    let loginURL = "";
    try { loginURL = (await res.clone().json()).login_url || ""; } catch (_) { /* not JSON */ }
    if (loginURL) {
      // Shared (cookie-identity) server: the platform session is missing or
      // expired — go log in there and come back here.
      window.top.location.href = loginURL.replace("{return}", encodeURIComponent(window.location.href));
      throw new Error("unauthorized");
    }
    promptForToken();
    throw new Error("unauthorized");
  }
  return res;
}

function promptForToken() {
  const t = window.prompt("Enter API bearer token (OMNIS_SERVER_TOKEN):", token || "");
  if (t !== null) {
    token = t.trim();
    localStorage.setItem(TOKEN_KEY, token);
  }
}

// ─── Sessions ────────────────────────────────────────────────────────────────

// loadSessions is the full "refresh the sidebar" entry point: it refreshes the
// collection list + counts, re-fetches the loaded rows of every open group in
// place (preserving scroll) and the Archived panel. Each group's own monotonic
// seq drops any stale in-flight page, so overlapping refreshes can't clobber
// each other.
async function loadSessions() {
  // Groups already fetched (rows loaded, or known to be empty) get their loaded
  // prefix re-fetched; groups the collection refresh shows for the first time
  // load their own page 1 inside loadCollections (so they are not fetched twice).
  const loadedBefore = [...groupViews.entries()].filter(([, v]) => v.loaded > 0 || v.exhausted).map(([k]) => k);
  await loadCollections();
  const reloads = [];
  for (const c of collectionsData) {
    const k = c.name.toLowerCase();
    if (loadedBefore.includes(k) && isGroupOpen(c.name) && groupViews.has(k)) reloads.push(reloadGroupPrefix(c.name));
  }
  reloads.push(loadPinned());
  await Promise.all(reloads);
  if (sessionSearch) await runTreeSearch();
  await reloadArchivedPrefix();
}

// ─── Targeted live refresh ───────────────────────────────────────────────────
// Session events (a turn ending, a routing hop, a pushed turn, a rename, a
// create/delete elsewhere) used to call loadSessions(), which with the tree
// would re-fetch EVERY open group — a burst per event, per browser, while turns
// stream. These re-fetch only the affected group(s), plus one /api/collections
// for the counts, coalesced into one pass per REFRESH_COALESCE_MS window.
// loadSessions() stays the full refresh for rare, broad changes (import, fork,
// batch actions, archive/unarchive, collection create/rename/delete).
const REFRESH_COALESCE_MS = 250;
const pendingRefresh = { groups: new Set(), archived: false, pinned: false, timer: null };

// groupOf names the collection group a session is listed under (General when
// the session has never been seen here).
function groupOf(sessionId) {
  const meta = sessionMetaById(sessionId);
  return meta ? effectiveCollection(meta) : GENERAL_COLLECTION;
}

// refreshGroups queues a refresh of the named groups (and of the Archived panel
// when `archived`).
function refreshGroups(names, { archived = false, pinned = false } = {}) {
  for (const n of names) if (n) pendingRefresh.groups.add(String(n).toLowerCase());
  if (archived) pendingRefresh.archived = true;
  if (pinned) pendingRefresh.pinned = true;
  if (!pendingRefresh.timer) pendingRefresh.timer = setTimeout(flushRefresh, REFRESH_COALESCE_MS);
}

async function flushRefresh() {
  const keys = [...pendingRefresh.groups];
  const archived = pendingRefresh.archived;
  // The Pinned section is one small request: reload it whenever it lists
  // anything (a pinned session's title, busy state or deletion) or a pin changed.
  const pinned = pendingRefresh.pinned || pinnedIds.size > 0;
  pendingRefresh.groups.clear();
  pendingRefresh.archived = false;
  pendingRefresh.pinned = false;
  pendingRefresh.timer = null;
  await loadCollections(); // counts (and any group created meanwhile)
  if (pinned) await loadPinned();
  if (sessionSearch) {
    await runTreeSearch();
  } else {
    await Promise.all(keys.map((k) => {
      const c = collectionsData.find((x) => x.name.toLowerCase() === k);
      const v = groupViews.get(k);
      // Only groups that are open and were already fetched: a closed group loads
      // when opened, an unfetched open one is loading its first page already.
      if (!c || !v || !isGroupOpen(c.name) || !(v.loaded > 0 || v.exhausted)) return null;
      return reloadGroupPrefix(c.name);
    }));
  }
  if (archived) await reloadArchivedPrefix();
}

// refreshSessionsFor refreshes the group listing `sessionId`. A session never
// seen here (created in another browser) is looked up first, so its own group —
// not General by default — is the one refreshed.
function refreshSessionsFor(sessionId) {
  const meta = sessionMetaById(sessionId);
  if (meta) {
    refreshGroups([effectiveCollection(meta)], { archived: !!meta.archived });
    return;
  }
  fetchSessionMeta(sessionId).then((m) => {
    refreshGroups([m ? effectiveCollection(m) : GENERAL_COLLECTION], { archived: !!(m && m.archived) });
  });
}

// Three-dots "kebab" trigger that opens each session row's actions menu.
const ICON_DOTS = `<svg width="16" height="16" viewBox="0 0 24 24" fill="currentColor"><circle cx="12" cy="5" r="1.7"/><circle cx="12" cy="12" r="1.7"/><circle cx="12" cy="19" r="1.7"/></svg>`;
// Icons shown beside the session actions-menu entries.
const ICON_DUPLICATE = `<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="8" y="8" width="13" height="13" rx="2"/><path d="M4 16V5a1 1 0 011-1h11"/><line x1="14.5" y1="11.5" x2="14.5" y2="17.5"/><line x1="11.5" y1="14.5" x2="17.5" y2="14.5"/></svg>`;
const ICON_COPY = `<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="9" y="9" width="13" height="13" rx="2" ry="2"/><path d="M5 15H4a2 2 0 01-2-2V4a2 2 0 012-2h9a2 2 0 012 2v1"/></svg>`;
const ICON_RENAME = `<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M11 4H4a2 2 0 00-2 2v14a2 2 0 002 2h14a2 2 0 002-2v-7"/><path d="M18.5 2.5a2.121 2.121 0 013 3L12 15l-4 1 1-4 9.5-9.5z"/></svg>`;
const ICON_KEY = `<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="7.5" cy="15.5" r="4.5"/><path d="M10.7 12.3L21 2"/><path d="M16 7l3 3"/></svg>`;
const ICON_ARCHIVE = `<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polyline points="21 8 21 21 3 21 3 8"/><rect x="1" y="3" width="22" height="5"/><line x1="10" y1="12" x2="14" y2="12"/></svg>`;
const ICON_UNARCHIVE = `<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polyline points="21 8 21 21 3 21 3 8"/><rect x="1" y="3" width="22" height="5"/><path d="M12 16V9"/><polyline points="9 12 12 9 15 12"/></svg>`;
const ICON_LIST_CHATS = `<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z"/><path d="M8 9h8"/><path d="M8 13h5"/></svg>`;
const ICON_DELETE = `<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polyline points="3 6 5 6 21 6"/><path d="M19 6l-1 14a2 2 0 01-2 2H8a2 2 0 01-2-2L5 6"/><path d="M10 11v6M14 11v6"/><path d="M9 6V4a1 1 0 011-1h4a1 1 0 011 1v2"/></svg>`;
const ICON_EXPORT = `<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M21 15v4a2 2 0 01-2 2H5a2 2 0 01-2-2v-4"/><polyline points="7 9 12 4 17 9"/><line x1="12" y1="4" x2="12" y2="16"/></svg>`;
const ICON_PIN = `<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 17v5"/><path d="M9 10.76V6h6v4.76a2 2 0 0 0 1.11 1.79l1.78.9A2 2 0 0 1 19 15.24V17H5v-1.76a2 2 0 0 1 1.11-1.79l1.78-.9A2 2 0 0 0 9 10.76z"/><path d="M8 2h8"/></svg>`;
const ICON_UNPIN = `<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 17v5"/><path d="M15 9.34V6h1a2 2 0 0 0 0-4H7.89"/><path d="M2 2l20 20"/><path d="M9 9v1.76a2 2 0 0 1-1.11 1.79l-1.78.9A2 2 0 0 0 5 15.24V17h12"/></svg>`;
// Tick shown inside a session row's select-mode checkbox.
const ICON_CHECK = `<svg width="11" height="11" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M5 12l5 5L20 6"/></svg>`;

// buildSessionRow renders one session <li>. A single ⋮ "kebab" button opens a
// menu grouping the row's actions: Copy name + Rename (active rows only), a
// thin separator, then Archive/Unarchive + Delete. Archived rows route a click
// to a read-only view.
// showCollection (the Pinned section) puts the session's collection glyph, in
// the collection's colour, before the title: a pinned row is listed outside its
// collection's group, so the glyph is what still says where it is filed.
function buildSessionRow(s, { archived, showCollection = false }) {
  const li = document.createElement("li");
  li.dataset.id = s.id;
  if (s.parent_id) li.dataset.parent = s.parent_id;
  // Wear the session's collection colour so the selected (focused) row's left
  // rail matches its collection. Harmless on non-selected rows (CSS only uses it
  // on .active-focused). General/uncoloured leaves --col-accent unset.
  const accent = collectionAccentVar(collectionColorByName(effectiveCollection(s)));
  if (accent) li.style.setProperty("--col-accent", accent);
  if (panelsWithTab(s.id).length) li.classList.add("active");
  const displayName = s.title || s.id;
  // Two-letter glyph shown when the sidebar is collapsed to a rail
  // (e.g. "alive-sole" → "al"). First two alphanumerics, lowercased.
  const abbr = (displayName.match(/[a-zA-Z0-9]/g) || []).slice(0, 2).join("").toLowerCase()
    || displayName.trim().slice(0, 2).toLowerCase();

  if (!archived && (sessionSending.has(s.id) || remoteBusy.has(s.id))) li.classList.add("session-busy");
  // One line per row: the turn count, last activity and a non-default squad live
  // in the hover tooltip instead of a second line.
  const when = new Date(s.last_used_at);
  const tipParts = [displayName, `${s.turns} turn${s.turns === 1 ? "" : "s"}`];
  if (!isNaN(when.getTime())) tipParts.push(when.toLocaleString(I18N.locale, { dateStyle: "short", timeStyle: "short" }));
  if (s.squad && s.squad !== defaultSquadName) tipParts.push(`Squad: ${s.squad}`);
  const tip = tipParts.join(" · ");
  if (selectMode && selectedSessions.has(s.id)) li.classList.add("row-selected");
  const colName = effectiveCollection(s);
  const colGlyph = showCollection
    ? `<span class="session-col-glyph" data-tip="${escHtml(collectionLabel(colName))}" aria-hidden="true">${collectionGlyphByName(colName)}</span>`
    : "";
  li.innerHTML = `
    <span class="session-check" aria-hidden="true">${ICON_CHECK}</span>
    <span class="session-abbr" data-tip="${escHtml(displayName)}" aria-hidden="true">${escHtml(abbr)}</span>
    <div class="session-name-row">
      <span class="session-fork-line" aria-hidden="true"></span>
      <span class="session-busy-dot"></span>
      ${colGlyph}
      <div class="session-name" data-tip="${escHtml(tip)}">${escHtml(displayName)}</div>
      <div class="session-actions">
        <button class="session-action-btn session-menu-btn" data-tip="Actions" tabindex="-1" aria-label="Session actions">${ICON_DOTS}</button>
        <button class="session-action-btn session-delete-btn" data-tip="${escHtml(tr("menu.delete"))}" tabindex="-1" aria-label="${escHtml(tr("menu.delete"))}">${ICON_DELETE}</button>
      </div>
    </div>
  `;

  li.addEventListener("click", (e) => {
    // In bulk-select mode a row click toggles its checkbox instead of opening it.
    if (selectMode && !archived) { toggleSessionSelect(s.id, li); return; }
    if (e.target.closest(".session-actions")) return;
    selectSession(s.id);
  });
  // Drag a session row onto a collection group to file it there (disabled
  // while selecting so a click-drag doesn't fight the checkbox toggle).
  li.draggable = !selectMode;
  li.addEventListener("dragstart", (e) => {
    sessionDrag = s.id;
    li.classList.add("dragging");
    if (e.dataTransfer) { e.dataTransfer.effectAllowed = "move"; e.dataTransfer.setData("text/plain", s.id); }
  });
  li.addEventListener("dragend", () => { sessionDrag = null; li.classList.remove("dragging"); });
  li.querySelector(".session-menu-btn").addEventListener("click", (e) => {
    e.stopPropagation();
    openSessionCtxMenu(e, s, archived, li);
  });
  // Right-click on the row opens the same menu — except in bulk-select mode
  // and inside the rename field, which keep the browser's own menu.
  li.addEventListener("contextmenu", (e) => {
    if (selectMode || e.target.closest("input, textarea")) return;
    openSessionCtxMenu(e, s, archived, li);
  });
  li.querySelector(".session-delete-btn").addEventListener("click", async (e) => {
    e.stopPropagation();
    const ok = await uiConfirm({
      title: tr("app.session.deleteTitle"),
      message: tr("app.session.deleteMsg", { name: displayName }),
      confirmText: tr("common.delete"),
      cancelText: tr("common.cancel"),
      danger: true,
    });
    if (ok) deleteSession(s.id, li);
  });
  return li;
}

// openSessionCtxMenu builds a session row's actions menu, reusing the themed
// context-menu renderer shared with the Folders panel. A thin separator (SEP)
// splits the benign Copy/Rename actions from the Archive/Delete ones.
function openSessionCtxMenu(ev, s, archived, li) {
  const displayName = s.title || s.id;
  const items = [[tr("menu.copyName"), () => writeClipboard(displayName), { icon: ICON_COPY }]];
  if (!archived) items.push([tr("menu.rename"), () => startRename(li, s.id, s.title || ""), { icon: ICON_RENAME }]);
  // Duplicate = a full fork (the whole conversation), shown nested under this
  // one in the tree. Allowed on archived rows too: forking never touches the source.
  items.push([tr("menu.duplicate"), () => forkConversation(s.id, 0, "", { full: true }), { icon: ICON_DUPLICATE }]);
  if (!archived) {
    const pinned = !!(sessionMetaById(s.id) || s).pinned;
    items.push(pinned
      ? [tr("menu.unpin"), () => setSessionPinned(s.id, false), { icon: ICON_UNPIN }]
      : [tr("menu.pin"), () => setSessionPinned(s.id, true), { icon: ICON_PIN }]);
  }
  // Move-to: one "Move to ▸" item opening a submenu of collections. The
  // session's current collection is shown disabled so the target set is
  // unambiguous. General is always offered.
  const cur = effectiveCollection(s);
  const targets = [GENERAL_COLLECTION, ...collectionsData.filter(c => !c.general).map(c => c.name)];
  if (targets.length > 1) {
    items.push(SEP);
    const sub = targets.map((name) => [collectionLabel(name), () => moveSessionToCollection(s.id, name),
      { icon: collectionGlyphByName(name), disabled: name.toLowerCase() === cur.toLowerCase() }]);
    items.push([tr("collections.moveTo"), null, { icon: ICON_FOLDER, submenu: sub }]);
  }
  items.push(SEP);
  items.push([tr("menu.export"), () => exportSession(s.id), { icon: ICON_EXPORT }]);
  items.push(archived
    ? [tr("menu.unarchive"), () => unarchiveSession(s.id), { icon: ICON_UNARCHIVE }]
    : [tr("menu.archive"), () => archiveSession(s.id), { icon: ICON_ARCHIVE }]);
  items.push([tr("menu.delete"), () => deleteSession(s.id, li), { icon: ICON_DELETE }]);
  showFolderCtxMenu(ev, items);
}

// exportSession downloads a session's whole conversation as a portable JSON file
// (title + squad + collection + turns) so it can be re-imported into another
// Omnis instance via importSessionPrompt / POST /api/import/session. The fetch
// carries the auth header (a plain <a href> download can't), then triggers a
// client-side blob download — the same pattern as downloadHostFile.
async function exportSession(id) {
  try {
    const res = await apiFetch(`/api/sessions/${encodeURIComponent(id)}/export`, { cache: "no-store" });
    if (!res.ok) { showToast(tr("app.export.failed"), "err"); return; }
    const blob = await res.blob();
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = `omnis-session-${id}.json`;
    document.body.appendChild(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  } catch { showToast(tr("app.export.failed"), "err"); }
}

// importSessionPrompt asks for an exported session JSON file, validates it is
// parseable, POSTs it to /api/import/session (which mints a fresh session seeded
// from the transcript), then refreshes the sidebar and opens the new chat.
function importSessionPrompt() {
  const input = document.createElement("input");
  input.type = "file";
  input.accept = "application/json,.json";
  input.style.display = "none";
  input.addEventListener("change", async () => {
    const file = input.files && input.files[0];
    input.remove();
    if (!file) return;
    let text;
    try { text = await file.text(); JSON.parse(text); }
    catch { showToast(tr("app.import.badFile"), "err"); return; }
    try {
      const res = await apiFetch("/api/import/session", { method: "POST", body: text });
      if (!res.ok) {
        let msg = tr("app.import.failed");
        try { const e = await res.json(); if (e && e.error) msg = e.error; } catch {}
        showToast(msg, "err");
        return;
      }
      const data = await res.json();
      await loadCollections();
      await loadSessions();
      if (data.session_id) selectSession(data.session_id);
      showToast(tr("app.import.done"), "ok");
    } catch { showToast(tr("app.import.failed"), "err"); }
  });
  document.body.appendChild(input);
  input.click();
}

// knownUserCollections returns the lowercased set of user-created collection
// names currently in the tree (General excluded). Used to fold a session that
// references a deleted/unknown collection back into General.
function knownUserCollections() {
  const set = new Set();
  for (const c of collectionsData) if (!c.general) set.add(c.name.toLowerCase());
  return set;
}

// effectiveCollection resolves which collection a session is shown under: its
// stored Collection, or General when that is empty / names a collection no
// longer in the list. Mirrors the server's collectionCounts folding.
function effectiveCollection(sess, known) {
  const raw = (sess.collection || "").trim();
  if (!raw || raw.toLowerCase() === GENERAL_COLLECTION.toLowerCase()) return GENERAL_COLLECTION;
  known = known || knownUserCollections();
  return known.has(raw.toLowerCase()) ? raw : GENERAL_COLLECTION;
}

// rememberSessionMeta caches a fetched session by id so colour lookups, the pane
// picker, sessionMetaById, and the archived read-only guard resolve a seen
// session without holding the whole (now paginated) list. It also keeps the
// archived-id index + the title map current for any session we have loaded.
function rememberSessionMeta(s) {
  if (!s || !s.id) return;
  sessionMeta.set(s.id, s);
  sessionTitles.set(s.id, s.title || s.id);
  if (s.archived) archivedSessions.add(s.id);
  else archivedSessions.delete(s.id);
}

// sessionsQuery builds a paginated GET /api/sessions URL: the tree's search
// over active sessions of every collection (current sort), or the Archive
// dialog's conversations (its own search and collection filter, recent order).
function sessionsQuery(archived, offset, limit) {
  const p = new URLSearchParams();
  p.set("archived", archived ? "true" : "false");
  const q = (archived ? archivedSearch : sessionSearch).trim();
  if (q) p.set("q", q);
  if (archived && archivedFilter) p.set("collection", archivedFilter);
  p.set("sort", archived ? "recent" : sessionSort);
  p.set("offset", String(offset));
  p.set("limit", String(limit));
  return "/api/sessions?" + p.toString();
}

// syncPanesAfterRender re-applies the sidebar highlight + pane chrome after the
// list changes (the tail of the old renderSessions).
function syncPanesAfterRender() {
  refreshSidebarActive();
  for (const p of panels) {
    renderPaneTabs(p);
    if (p.sessionId) applySessionUI(p.sessionId);
    else if (p.els.picker && !p.els.picker.hidden) renderPanePicker(p);
  }
}

// ─── Collection tree (sidebar) ───────────────────────────────────────────────
// Every collection is a foldable group listing its own (non-archived) sessions
// under its header. A group pages its rows itself — GROUP_PAGE_INITIAL first,
// then GROUP_PAGE_MORE per "Show more" — and fetches nothing while closed. The
// open/closed state is remembered per browser (COLLECTION_OPEN_KEY, default
// open). See docs/superpowers/specs/2026-10-27-sidebar-tree-settings-modal-design.md.
const GROUP_PAGE_INITIAL = 10;
const GROUP_PAGE_MORE = 20;
const COLLECTION_OPEN_KEY = "agent_collection_open";
const groupViews = new Map(); // lowercased collection name → group view state
let collectionOpenState = (() => {
  try { return JSON.parse(localStorage.getItem(COLLECTION_OPEN_KEY) || "{}") || {}; }
  catch { return {}; }
})();

function saveCollectionOpenState() {
  try { localStorage.setItem(COLLECTION_OPEN_KEY, JSON.stringify(collectionOpenState)); } catch {}
}

function isGroupOpen(name) {
  const v = collectionOpenState[String(name).toLowerCase()];
  return v === undefined ? true : !!v;
}

// setGroupOpen opens/closes a group (persisted) and loads its first page the
// first time it is opened.
function setGroupOpen(name, open) {
  collectionOpenState[String(name).toLowerCase()] = !!open;
  saveCollectionOpenState();
  const g = groupEl(name);
  if (!g) return;
  g.classList.toggle("is-open", !!open);
  const head = g.querySelector(".collection-row");
  if (head) head.setAttribute("aria-expanded", String(!!open));
  if (open) {
    const v = groupView(name);
    if (v.loaded === 0 && !v.exhausted) return loadGroupMore(name);
  }
}

// renameGroupKey carries a group's open state over a rename, and forgetGroupKey
// drops it when the collection is deleted.
function renameGroupKey(oldName, newName) {
  const k = oldName.toLowerCase();
  if (k in collectionOpenState) {
    collectionOpenState[newName.toLowerCase()] = collectionOpenState[k];
    delete collectionOpenState[k];
    saveCollectionOpenState();
  }
}
function forgetGroupKey(name) {
  delete collectionOpenState[name.toLowerCase()];
  saveCollectionOpenState();
  groupViews.delete(name.toLowerCase());
}

function newGroupView() {
  // seq is a per-group monotonic token: every reset / prefix-reload bumps it so a
  // slower in-flight page for a superseded view is dropped instead of appending
  // stale rows. revealedId is a focused session shown after the loaded rows until
  // a page contains it (see revealSessionInTree).
  return { loaded: 0, total: 0, loading: false, exhausted: false, seq: 0, revealedId: null };
}
function groupView(name) {
  const k = String(name).toLowerCase();
  if (!groupViews.has(k)) groupViews.set(k, newGroupView());
  return groupViews.get(k);
}
function groupEl(name) {
  return els.tree.querySelector(`li.collection-group[data-key="${CSS.escape(String(name).toLowerCase())}"]`);
}
function groupList(name) {
  const g = groupEl(name);
  return g ? g.querySelector(".collection-sessions") : null;
}

// groupQuery builds the paginated GET /api/sessions URL for one group (the
// server folds blank/unknown collections into General, like the counts).
function groupQuery(name, offset, limit) {
  const p = new URLSearchParams();
  p.set("collection", name);
  p.set("archived", "false");
  p.set("pinned", "false"); // pinned sessions are listed in the Pinned section
  p.set("sort", sessionSort);
  p.set("offset", String(offset));
  p.set("limit", String(limit));
  return "/api/sessions?" + p.toString();
}

// appendGroupRows renders session rows into a group (`reset` clears it first)
// and keeps the pinned row — a focused session not yet among the loaded rows —
// last, dropping it once a page contains it.
function appendGroupRows(name, rows, { reset } = {}) {
  const ul = groupList(name);
  if (!ul) return;
  const v = groupView(name);
  if (reset) ul.innerHTML = "";
  else ul.querySelector("li.revealed")?.remove();
  for (const s of rows) {
    rememberSessionMeta(s);
    if (s.id === v.revealedId) v.revealedId = null;
    ul.appendChild(buildSessionRow(s, { archived: false }));
  }
  if (v.revealedId) {
    let meta = sessionMetaById(v.revealedId);
    // A pin that was archived or moved elsewhere since no longer belongs here.
    if (meta && (meta.archived || meta.pinned || effectiveCollection(meta).toLowerCase() !== String(name).toLowerCase())) {
      v.revealedId = null;
      meta = null;
    }
    if (meta && !ul.querySelector(`li[data-id="${CSS.escape(v.revealedId)}"]`)) {
      const li = buildSessionRow(meta, { archived: false });
      li.classList.add("revealed");
      ul.appendChild(li);
    } else if (!meta) {
      v.revealedId = null;
    }
  }
  nestForkRows(ul);
  // Prune ticks for rows no longer present (deleted elsewhere) so a batch action
  // never targets a gone session.
  if (selectMode) {
    const present = new Set(sessionRows().map((li) => li.dataset.id));
    for (const id of [...selectedSessions]) if (!present.has(id)) selectedSessions.delete(id);
  }
}

// ─── Forks nested under their parent ─────────────────────────────────────────
// A forked session (parent_id set by POST /sessions/:id/fork) is shown right
// under the conversation it was copied from, indented with a "└" connector,
// like Claude Desktop. The parent gets a chevron that folds its forks; the fold
// state is remembered per browser. A fork whose parent is not among the rows of
// the same list (another collection, archived, deleted, not loaded yet) stays a
// top-level row. nestForkRows reorders the list in place and is re-run after
// every render of it, so a later page that brings in a parent re-nests.
const FORK_OPEN_KEY = "agent_fork_open";
let forkOpenState = (() => {
  try { return JSON.parse(localStorage.getItem(FORK_OPEN_KEY) || "{}") || {}; } catch { return {}; }
})();
function isForkOpen(id) { return forkOpenState[id] !== false; }
function setForkOpen(id, open) {
  if (open) delete forkOpenState[id]; else forkOpenState[id] = false;
  try { localStorage.setItem(FORK_OPEN_KEY, JSON.stringify(forkOpenState)); } catch { /* ignore */ }
}

function nestForkRows(ul) {
  if (!ul) return;
  const rows = [...ul.querySelectorAll(":scope > li[data-id]")];
  const byId = new Map(rows.map((li) => [li.dataset.id, li]));
  const kids = new Map();
  const roots = [];
  for (const li of rows) {
    li.classList.remove("session-child", "has-forks", "fork-hidden");
    li.style.removeProperty("--fork-depth");
    li.querySelector(".session-fork-toggle")?.remove();
    const p = li.dataset.parent;
    // Walk the ancestry to refuse a cycle (never expected, but a bad file must
    // not make rows vanish).
    let ok = !!(p && byId.has(p) && p !== li.dataset.id);
    for (let cur = p, hops = 0; ok && cur && hops <= rows.length; hops++) {
      if (cur === li.dataset.id) ok = false;
      cur = byId.get(cur)?.dataset.parent;
    }
    if (ok) {
      if (!kids.has(p)) kids.set(p, []);
      kids.get(p).push(li);
    } else roots.push(li);
  }
  if (!kids.size) return;
  const ordered = [];
  const walk = (li, depth, hidden) => {
    ordered.push(li);
    if (depth > 0) {
      li.classList.add("session-child");
      li.style.setProperty("--fork-depth", String(depth));
    }
    if (hidden) li.classList.add("fork-hidden");
    const children = kids.get(li.dataset.id);
    if (!children) return;
    const open = isForkOpen(li.dataset.id);
    li.classList.add("has-forks");
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "session-fork-toggle" + (open ? " open" : "");
    btn.tabIndex = -1;
    const label = tr(open ? "tree.hideForks" : "tree.showForks", { count: children.length });
    btn.setAttribute("aria-label", label);
    btn.setAttribute("aria-expanded", String(open));
    btn.dataset.tip = label;
    btn.innerHTML = ICON_CHEVRON_DOWN_SMALL;
    btn.addEventListener("click", (e) => {
      e.stopPropagation();
      setForkOpen(li.dataset.id, !open);
      nestForkRows(ul);
    });
    li.querySelector(".session-name")?.after(btn);
    for (const c of children) walk(c, depth + 1, hidden || !open);
  };
  for (const li of roots) walk(li, 0, false);
  // Roots keep their order (the pinned row, a root appended last, stays last);
  // a pinned fork of a loaded parent simply shows under it.
  for (const li of ordered) ul.appendChild(li);
}
const ICON_CHEVRON_DOWN_SMALL = `<svg width="11" height="11" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><polyline points="6 9 12 15 18 9"/></svg>`;

// dropRevealedRow drops a pinned row for `id` from every group (the session was
// deleted, archived or moved), so a refresh can't rebuild it from stale meta.
function dropRevealedRow(id) {
  for (const v of groupViews.values()) if (v.revealedId === id) v.revealedId = null;
  for (const li of els.tree.querySelectorAll(`li.revealed[data-id="${CSS.escape(id)}"]`)) li.remove();
}

// updateGroupMore shows "Show more (N)" while the group has unloaded rows.
function updateGroupMore(name) {
  const g = groupEl(name);
  const btn = g && g.querySelector(".group-more");
  if (!btn) return;
  const v = groupView(name);
  const left = Math.max(0, v.total - v.loaded);
  btn.hidden = v.exhausted || left === 0;
  btn.textContent = tr("tree.showMore", { count: left });
  const empty = g.querySelector(".group-empty");
  if (empty) empty.hidden = !(v.exhausted && v.loaded === 0 && !v.revealedId);
}

// loadGroupMore fetches + appends a group's next page (GROUP_PAGE_INITIAL first,
// then GROUP_PAGE_MORE). Guarded against re-entry and stale responses.
async function loadGroupMore(name) {
  const v = groupView(name);
  if (v.loading || v.exhausted || sessionSearch) return; // search owns the rows
  v.loading = true;
  const mySeq = v.seq;
  const first = v.loaded === 0;
  try {
    const res = await apiFetch(groupQuery(name, v.loaded, first ? GROUP_PAGE_INITIAL : GROUP_PAGE_MORE), { cache: "no-store" });
    const data = await res.json();
    if (mySeq !== v.seq) return; // superseded by a reset / prefix reload
    const rows = data.sessions || [];
    appendGroupRows(name, rows, { reset: first });
    v.loaded += rows.length;
    v.total = Number.isFinite(data.total) ? data.total : v.loaded;
    v.exhausted = v.loaded >= v.total || rows.length === 0;
    syncPanesAfterRender();
  } catch (e) { console.error("loadGroupMore:", e); }
  finally { if (mySeq === v.seq) { v.loading = false; updateGroupMore(name); } }
}

// reloadGroupPrefix re-fetches a group's loaded rows (offset 0 .. max(initial,
// loaded)) and re-renders them in place, preserving the tree's scroll — the
// live-push refresh path.
async function reloadGroupPrefix(name) {
  if (sessionSearch) return; // search owns the rows (loadSessions re-runs it)
  const v = groupView(name);
  v.seq++;
  const mySeq = v.seq;
  v.loading = true;
  const want = Math.max(GROUP_PAGE_INITIAL, v.loaded);
  try {
    const res = await apiFetch(groupQuery(name, 0, want), { cache: "no-store" });
    const data = await res.json();
    if (mySeq !== v.seq) return;
    const rows = data.sessions || [];
    const scrollTop = els.tree.scrollTop;
    appendGroupRows(name, rows, { reset: true });
    els.tree.scrollTop = scrollTop;
    v.loaded = rows.length;
    v.total = Number.isFinite(data.total) ? data.total : rows.length;
    v.exhausted = v.loaded >= v.total;
    syncPanesAfterRender();
  } catch (e) { console.error("reloadGroupPrefix:", e); }
  finally { if (mySeq === v.seq) { v.loading = false; updateGroupMore(name); } }
}

// resetGroup drops a group's rows and, when it is open, loads page 1 again (a
// sort change).
function resetGroup(name) {
  const v = groupView(name);
  v.seq++; v.loading = false; v.loaded = 0; v.total = 0; v.exhausted = false;
  const ul = groupList(name);
  if (ul) ul.innerHTML = "";
  updateGroupMore(name);
  if (isGroupOpen(name)) return loadGroupMore(name);
}

// ─── Pinned sessions ──────────────────────────────────────────────────────────
// A pinned session is listed in a "Pinned" section above the Collections header
// instead of in its collection's group (the server leaves it out of a group's
// pages and counts). The section is hidden while nothing is pinned, and during a
// search (which shows every match under its collection).
const PINNED_LIMIT = 200;
let pinnedIds = new Set();
let pinnedSeq = 0;

// The section folds from its header; the open state is remembered per browser
// (agent_pinned_open, default open).
const PINNED_OPEN_KEY = "agent_pinned_open";
function isPinnedOpen() {
  try { return localStorage.getItem(PINNED_OPEN_KEY) !== "0"; } catch { return true; }
}
function setPinnedOpen(open) {
  try { localStorage.setItem(PINNED_OPEN_KEY, open ? "1" : "0"); } catch {}
  updatePinnedSection();
}

function updatePinnedSection() {
  if (!els.pinnedSection) return;
  els.pinnedSection.hidden = pinnedIds.size === 0 || !!sessionSearch;
  const open = isPinnedOpen();
  els.pinnedSection.classList.toggle("is-folded", !open);
  els.pinnedHeader?.setAttribute("aria-expanded", String(open));
  if (els.pinnedCount) els.pinnedCount.textContent = pinnedIds.size ? String(pinnedIds.size) : "";
}
els.pinnedHeader?.addEventListener("click", () => setPinnedOpen(!isPinnedOpen()));

async function loadPinned() {
  if (!els.pinnedList) return;
  const mySeq = ++pinnedSeq;
  const p = new URLSearchParams({
    archived: "false", pinned: "true", sort: sessionSort, offset: "0", limit: String(PINNED_LIMIT),
  });
  try {
    const res = await apiFetch("/api/sessions?" + p.toString(), { cache: "no-store" });
    if (!res.ok) return;
    const rows = (await res.json()).sessions || [];
    if (mySeq !== pinnedSeq) return;
    const scrollTop = els.pinnedList.scrollTop;
    els.pinnedList.innerHTML = "";
    for (const s of rows) {
      rememberSessionMeta(s);
      els.pinnedList.appendChild(buildSessionRow(s, { archived: false, showCollection: true }));
    }
    nestForkRows(els.pinnedList);
    els.pinnedList.scrollTop = scrollTop;
    pinnedIds = new Set(rows.map((s) => s.id));
    updatePinnedSection();
    syncPanesAfterRender();
  } catch (e) { console.error("loadPinned:", e); }
}

// setSessionPinned pins/unpins a session, then refreshes the Pinned section and
// the session's collection group (which gains or loses its row).
async function setSessionPinned(id, pinned) {
  try {
    const res = await apiFetch(`/api/sessions/${encodeURIComponent(id)}/pin`, {
      method: "POST",
      body: JSON.stringify({ pinned: !!pinned }),
    });
    if (!res.ok) { showToast(tr("pinned.failed"), "err"); return; }
    const meta = await res.json().catch(() => null);
    if (meta && meta.id) rememberSessionMeta(meta);
    else { const m = sessionMetaById(id); if (m) m.pinned = !!pinned; }
    dropRevealedRow(id);
    refreshGroups([groupOf(id)], { pinned: true });
  } catch (e) { console.error(e); showToast(tr("pinned.failed"), "err"); }
}

// Dropping a dragged session row on the Pinned section pins it.
if (els.pinnedSection) {
  els.pinnedSection.addEventListener("dragover", (ev) => {
    if (!sessionDrag || pinnedIds.has(sessionDrag)) return;
    ev.preventDefault();
    ev.dataTransfer.dropEffect = "move";
    els.pinnedSection.classList.add("drag-over");
  });
  els.pinnedSection.addEventListener("dragleave", (ev) => {
    if (!els.pinnedSection.contains(ev.relatedTarget)) els.pinnedSection.classList.remove("drag-over");
  });
  els.pinnedSection.addEventListener("drop", (ev) => {
    els.pinnedSection.classList.remove("drag-over");
    if (!sessionDrag) return;
    ev.preventDefault();
    setSessionPinned(sessionDrag, true);
  });
}

// ─── Archived sessions dialog ─────────────────────────────────────────────────
// Archived sessions are listed in a dialog opened from the account menu. It
// pages through archivedView — an IntersectionObserver sentinel at the end of
// the list loads the next page — with its own search. loadSessions keeps the
// first page (and the count the menu shows) current even while it is closed,
// so archivedSessions knows those ids for the read-only guard.
let archivedListEl = null;      // the open dialog's <ul>; null while closed
let archivedSearch = "";        // the dialog's search query (q=)
let archivedFilter = "";        // the dialog's collection filter (collection=, raw name)
let archiveDialog = null;       // the open dialog's { showSessions(filter), refresh() }
let archivedCount = 0;          // unfiltered archived total (account menu)
let archivedDialogClose = null; // closes the open dialog

function appendArchivedRows(rows, { reset } = {}) {
  if (reset && archivedListEl) archivedListEl.innerHTML = "";
  for (const s of rows) {
    rememberSessionMeta(s);
    if (archivedListEl) archivedListEl.appendChild(buildArchivedRow(s));
  }
}

// updateArchivedChrome records the archived total for the account menu and
// shows the open dialog's empty state.
function updateArchivedChrome() {
  const narrowed = !!archivedSearch.trim() || !!archivedFilter;
  if (!narrowed) archivedCount = archivedView.total;
  if (!archivedListEl) return;
  const empty = archivedListEl.nextElementSibling;
  empty.hidden = archivedView.total > 0;
  empty.textContent = narrowed ? tr("archived.noMatch") : tr("archived.empty");
}

let archivedSentinel = null, archivedObserver = null;
function ensureArchivedSentinel() {
  const list = archivedListEl;
  if (!list) return;
  if (!archivedSentinel) {
    archivedSentinel = document.createElement("li");
    archivedSentinel.className = "session-sentinel";
    archivedSentinel.setAttribute("aria-hidden", "true");
  }
  list.appendChild(archivedSentinel);
  archivedSentinel.style.display = archivedView.exhausted ? "none" : "";
  if (!archivedObserver) {
    archivedObserver = new IntersectionObserver((es) => {
      if (es.some((e) => e.isIntersecting)) loadMoreArchived();
    }, { root: list, rootMargin: "0px 0px 200px 0px" });
  }
  archivedObserver.unobserve(archivedSentinel);
  if (!archivedView.exhausted) archivedObserver.observe(archivedSentinel);
}

async function loadMoreArchived() {
  const v = archivedView;
  if (v.loading || v.exhausted) return;
  v.loading = true;
  const mySeq = v.seq;
  const first = v.loaded === 0;
  try {
    const res = await apiFetch(sessionsQuery(true, v.loaded, first ? PAGE_INITIAL : PAGE_MORE), { cache: "no-store" });
    const data = await res.json();
    if (mySeq !== v.seq) return;
    const rows = data.sessions || [];
    appendArchivedRows(rows, { reset: false });
    v.loaded += rows.length;
    v.total = Number.isFinite(data.total) ? data.total : v.loaded;
    v.exhausted = v.loaded >= v.total || rows.length === 0;
    updateArchivedChrome();
    syncPanesAfterRender();
  } catch (e) { console.error("loadMoreArchived:", e); }
  finally { if (mySeq === v.seq) { v.loading = false; ensureArchivedSentinel(); } }
}

function resetArchivedView() {
  const v = archivedView;
  v.seq++; v.loading = false; v.loaded = 0; v.total = 0; v.exhausted = false;
  if (archivedListEl) archivedListEl.innerHTML = "";
  loadMoreArchived();
}

async function reloadArchivedPrefix() {
  const v = archivedView;
  v.seq++;
  const mySeq = v.seq;
  v.loading = true;
  const want = Math.max(PAGE_INITIAL, v.loaded);
  const scrollTop = archivedListEl ? archivedListEl.scrollTop : 0;
  try {
    const res = await apiFetch(sessionsQuery(true, 0, want), { cache: "no-store" });
    const data = await res.json();
    if (mySeq !== v.seq) return;
    const rows = data.sessions || [];
    appendArchivedRows(rows, { reset: true });
    v.loaded = rows.length;
    v.total = Number.isFinite(data.total) ? data.total : rows.length;
    v.exhausted = v.loaded >= v.total;
    if (archivedListEl) archivedListEl.scrollTop = scrollTop;
    updateArchivedChrome();
    syncPanesAfterRender();
  } catch (e) { console.error("reloadArchivedPrefix:", e); }
  finally { if (mySeq === v.seq) { v.loading = false; ensureArchivedSentinel(); } }
}

// buildArchivedRow renders one archived session in the dialog: its title opens
// it read-only (and closes the dialog); Restore unarchives it back into its
// collection; Export and Delete as on any session.
function buildArchivedRow(s) {
  const li = document.createElement("li");
  li.className = "archived-row";
  li.dataset.id = s.id;
  const name = s.title || s.id;
  // The collection the session came from, as stored: it may be archived or
  // deleted since (badge), so it is not folded into General like the tree does.
  const meta = [collectionLabel(String(s.collection || "").trim() || GENERAL_COLLECTION)];
  const when = new Date(s.last_used_at);
  if (!isNaN(when.getTime())) meta.push(when.toLocaleString(I18N.locale, { dateStyle: "medium", timeStyle: "short" }));
  meta.push(trN("archived.turns", s.turns || 0));
  li.innerHTML = `
    <button type="button" class="archived-row-open">
      <span class="archived-row-title"></span>
      <span class="archived-row-meta"></span>
    </button>
    <div class="archived-row-actions">
      <button type="button" class="archived-restore">${ICON_UNARCHIVE}<span></span></button>
      <button type="button" class="archived-icon-btn archived-export">${ICON_EXPORT}</button>
      <button type="button" class="archived-icon-btn archived-delete">${ICON_DELETE}</button>
    </div>`;
  li.querySelector(".archived-row-title").textContent = name;
  const metaEl = li.querySelector(".archived-row-meta");
  metaEl.textContent = meta.join(" · ");
  const badgeKey = window.ArchiveModel ? ArchiveModel.statusBadgeKey(s.collection_status) : null;
  if (badgeKey) {
    const badge = document.createElement("span");
    badge.className = "archived-badge" + (s.collection_status === "deleted" ? " is-deleted" : "");
    badge.textContent = tr(badgeKey);
    metaEl.prepend(badge);
  }
  const open = li.querySelector(".archived-row-open");
  open.setAttribute("data-tip", tr("archived.openTip"));
  open.addEventListener("click", () => {
    if (archivedDialogClose) archivedDialogClose();
    selectSession(s.id);
  });
  const restore = li.querySelector(".archived-restore");
  restore.querySelector("span").textContent = tr("archived.restore");
  restore.setAttribute("data-tip", tr("archived.restoreTip"));
  restore.addEventListener("click", async () => {
    restore.disabled = true;
    const done = await unarchiveSession(s.id);
    if (done === true) {
      showToast(tr("archived.restored", { name }));
      if (archiveDialog) archiveDialog.refresh();
    } else {
      restore.disabled = false;
      if (done === false) showToast(tr("archived.restoreFailed"), "err");
    }
  });
  const exp = li.querySelector(".archived-export");
  exp.setAttribute("data-tip", tr("menu.export"));
  exp.setAttribute("aria-label", tr("menu.export"));
  exp.addEventListener("click", () => exportSession(s.id));
  const del = li.querySelector(".archived-delete");
  del.setAttribute("data-tip", tr("menu.delete"));
  del.setAttribute("aria-label", tr("menu.delete"));
  del.addEventListener("click", async () => {
    const ok = await uiConfirm({
      title: tr("app.session.deleteTitle"),
      message: tr("app.session.deleteMsg", { name }),
      confirmText: tr("common.delete"),
      cancelText: tr("common.cancel"),
      danger: true,
    });
    if (ok) deleteSession(s.id, li);
  });
  return li;
}

// openArchivedDialog shows the Archive (account menu): a Conversations tab
// (archived sessions, with a search and a collection filter) and a Collections
// tab (archived collections: restore, show their conversations, delete).
function openArchivedDialog() {
  if (archivedDialogClose) return;
  const overlay = uiModalShell(tr("archive.title"));
  overlay.querySelector(".ui-modal").classList.add("archived-modal");
  const body = overlay.querySelector(".user-cmd-modal-body");
  body.innerHTML =
    `<div class="archive-tabs" role="tablist">` +
      `<button type="button" class="archive-tab" role="tab" data-tab="sessions"></button>` +
      `<button type="button" class="archive-tab" role="tab" data-tab="collections"></button>` +
    `</div>` +
    `<div class="archive-pane" data-pane="sessions">` +
      `<div class="archive-toolbar">` +
        `<input type="search" class="archived-search" autocomplete="off" spellcheck="false" />` +
        `<select class="select archive-filter"></select>` +
      `</div>` +
      `<ul class="archived-modal-list"></ul>` +
      `<div class="archived-modal-empty" hidden></div>` +
    `</div>` +
    `<div class="archive-pane" data-pane="collections" hidden>` +
      `<ul class="archive-coll-list"></ul>` +
      `<div class="archived-modal-empty archive-coll-empty" hidden></div>` +
    `</div>`;
  const tabs = body.querySelectorAll(".archive-tab");
  tabs[0].textContent = tr("archive.tab.conversations");
  tabs[1].textContent = tr("archive.tab.collections");
  const search = body.querySelector(".archived-search");
  search.placeholder = tr("archived.search");
  search.setAttribute("aria-label", tr("archived.search"));
  const filter = body.querySelector(".archive-filter");
  filter.setAttribute("aria-label", tr("archive.filter.label"));
  body.querySelector(".archived-modal-list").setAttribute("aria-label", tr("archive.tab.conversations"));
  const collList = body.querySelector(".archive-coll-list");
  collList.setAttribute("aria-label", tr("archive.tab.collections"));
  const collEmpty = body.querySelector(".archive-coll-empty");
  overlay.querySelector(".ui-modal-cancel").hidden = true;
  const ok = overlay.querySelector(".ui-modal-ok");
  ok.textContent = tr("common.close");

  archivedListEl = body.querySelector(".archived-modal-list");
  archivedSearch = "";
  archivedFilter = "";
  resetArchivedView();

  let tab = "sessions";
  const showTab = (name) => {
    tab = name;
    for (const b of tabs) {
      const on = b.dataset.tab === name;
      b.classList.toggle("active", on);
      b.setAttribute("aria-selected", on ? "true" : "false");
    }
    for (const pane of body.querySelectorAll(".archive-pane")) pane.hidden = pane.dataset.pane !== name;
    if (name === "collections") loadCollectionsTab();
    else setTimeout(() => search.focus(), 0);
  };
  for (const b of tabs) b.addEventListener("click", () => showTab(b.dataset.tab));

  // The filter lists every collection an archived conversation came from.
  const loadFilter = async () => {
    let rows = [];
    try {
      const res = await apiFetch("/api/archive/session-collections", { cache: "no-store" });
      if (res.ok) rows = (await res.json()).collections || [];
    } catch (e) { console.error("archive filter:", e); }
    if (archivedDialogClose !== close) return;
    const opts = ArchiveModel.filterOptions(rows, tr);
    if (archivedFilter && !opts.some((o) => o.value.toLowerCase() === archivedFilter.toLowerCase())) {
      opts.push({ value: archivedFilter, label: archivedFilter, status: "" });
    }
    filter.innerHTML = "";
    for (const o of opts) {
      const opt = document.createElement("option");
      opt.value = o.value;
      const badge = ArchiveModel.statusBadgeKey(o.status);
      opt.textContent = badge ? `${o.label} — ${tr(badge)}` : o.label;
      filter.appendChild(opt);
    }
    const hit = opts.find((o) => o.value.toLowerCase() === archivedFilter.toLowerCase());
    filter.value = hit ? hit.value : "";
  };
  filter.addEventListener("change", () => { archivedFilter = filter.value; resetArchivedView(); });

  // The Collections tab: one row per archived collection.
  let collSeq = 0;
  const loadCollectionsTab = async () => {
    const mySeq = ++collSeq;
    let rows = [];
    try {
      const res = await apiFetch("/api/archive/collections", { cache: "no-store" });
      if (res.ok) rows = (await res.json()).collections || [];
    } catch (e) { console.error("archived collections:", e); }
    if (mySeq !== collSeq || archivedDialogClose !== close) return;
    collList.innerHTML = "";
    for (const c of rows) collList.appendChild(buildArchivedCollectionRow(c));
    collEmpty.hidden = rows.length > 0;
    collEmpty.textContent = tr("archive.collectionsEmpty");
  };

  let timer = null;
  search.addEventListener("input", () => {
    clearTimeout(timer);
    timer = setTimeout(() => { archivedSearch = search.value; resetArchivedView(); }, 150);
  });

  const close = () => {
    if (archivedDialogClose !== close) return;
    archivedDialogClose = null;
    archiveDialog = null;
    clearTimeout(timer);
    overlay.remove();
    document.removeEventListener("keydown", onKey, true);
    if (archivedObserver) { archivedObserver.disconnect(); archivedObserver = null; }
    archivedSentinel = null;
    archivedListEl = null;
    // A search or a filter narrowed archivedView: reload it unfiltered so the
    // count holds.
    if (archivedSearch.trim() || archivedFilter) { archivedSearch = ""; archivedFilter = ""; reloadArchivedPrefix(); }
  };
  archivedDialogClose = close;
  archiveDialog = {
    // showSessions opens the Conversations tab filtered on one collection.
    showSessions(name) {
      archivedFilter = name || "";
      search.value = "";
      archivedSearch = "";
      loadFilter();
      resetArchivedView();
      showTab("sessions");
    },
    // refresh re-reads what an archive/restore/delete may have changed (the
    // conversation rows are reloaded by loadSessions).
    refresh() {
      loadFilter();
      if (tab === "collections") loadCollectionsTab();
    },
  };
  // Escape closes the dialog unless a confirm opened over it (Delete) — that
  // one handles its own keys.
  const onKey = (e) => {
    if (e.key !== "Escape") return;
    const overlays = document.querySelectorAll(".ui-modal-overlay");
    if (overlays[overlays.length - 1] !== overlay) return;
    e.preventDefault();
    close();
  };
  ok.addEventListener("click", close);
  overlay.querySelector(".ui-modal-close").addEventListener("click", close);
  overlay.addEventListener("mousedown", (e) => { if (e.target === overlay) close(); });
  document.addEventListener("keydown", onKey, true);
  showTab("sessions");
  loadFilter();
}

// buildArchivedCollectionRow renders one archived collection in the Archive
// dialog: Restore (with some of its chats), Show conversations, Delete.
function buildArchivedCollectionRow(c) {
  const li = document.createElement("li");
  li.className = "archived-row archive-coll-row";
  const accent = collectionAccentVar(c.color);
  if (accent) li.style.setProperty("--col-accent", accent);
  li.innerHTML = `
    <span class="archive-coll-glyph${c.color ? " tinted" : ""}" aria-hidden="true">${collectionGlyph(c)}</span>
    <div class="archive-coll-info">
      <span class="archived-row-title"></span>
      <span class="archived-row-meta"></span>
    </div>
    <div class="archived-row-actions">
      <button type="button" class="archived-restore">${ICON_UNARCHIVE}<span></span></button>
      <button type="button" class="archived-icon-btn archive-coll-show">${ICON_LIST_CHATS}</button>
      <button type="button" class="archived-icon-btn archived-delete">${ICON_DELETE}</button>
    </div>`;
  li.querySelector(".archived-row-title").textContent = c.name;
  const meta = [];
  const when = new Date(c.archived_at);
  if (!isNaN(when.getTime()) && when.getFullYear() > 1) {
    meta.push(tr("archive.archivedOn", { date: when.toLocaleDateString(I18N.locale, { dateStyle: "medium" }) }));
  }
  meta.push(trN("archive.sessions", c.archived_sessions || 0));
  li.querySelector(".archived-row-meta").textContent = meta.join(" · ");
  const restore = li.querySelector(".archived-restore");
  restore.querySelector("span").textContent = tr("archived.restore");
  restore.setAttribute("data-tip", tr("archive.restoreTip"));
  restore.addEventListener("click", async () => {
    const n = await promptRestoreCount(c);
    if (n == null) return;
    restore.disabled = true;
    try {
      const res = await apiFetch(`/api/archive/collections/${encodeURIComponent(c.name)}/restore`, {
        method: "POST",
        body: JSON.stringify({ sessions: n }),
      });
      const b = await res.json().catch(() => ({}));
      if (!res.ok) {
        restore.disabled = false;
        showToast(b.error || tr("archive.restoreFailed"), "err");
        return;
      }
      showToast(trN("archive.restored", b.restored || 0, { name: c.name }));
      await afterArchiveChange();
      for (const id of b.session_ids || []) reviveRestoredSession(id);
    } catch (e) {
      console.error(e);
      restore.disabled = false;
      showToast(tr("archive.restoreFailed"), "err");
    }
  });
  const show = li.querySelector(".archive-coll-show");
  show.setAttribute("data-tip", tr("archive.showConversations"));
  show.setAttribute("aria-label", tr("archive.showConversations"));
  show.addEventListener("click", () => { if (archiveDialog) archiveDialog.showSessions(c.name); });
  const del = li.querySelector(".archived-delete");
  del.setAttribute("data-tip", tr("menu.delete"));
  del.setAttribute("aria-label", tr("menu.delete"));
  del.addEventListener("click", async () => {
    const ok = await uiConfirm({
      title: tr("archive.deleteTitle"),
      message: tr("archive.deleteMsg", { name: c.name }),
      confirmText: tr("common.delete"),
      cancelText: tr("common.cancel"),
      danger: true,
    });
    if (!ok) return;
    try {
      const res = await apiFetch(`/api/archive/collections/${encodeURIComponent(c.name)}`, { method: "DELETE" });
      if (!res.ok) {
        const b = await res.json().catch(() => ({}));
        showToast(b.error || tr("archive.deleteFailed"), "err");
        return;
      }
      showToast(tr("archive.deleted", { name: c.name }));
      await afterArchiveChange();
    } catch (e) {
      console.error(e);
      showToast(tr("archive.deleteFailed"), "err");
    }
  });
  return li;
}

// promptRestoreCount asks how many of an archived collection's chats come back
// with it (the most recent first). Resolves the count, or null when cancelled.
function promptRestoreCount(c) {
  const restorable = Math.max(0, Number(c.restorable) || 0);
  return new Promise((resolve) => {
    const overlay = uiModalShell(tr("archive.restoreTitle", { name: c.name }));
    const body = overlay.querySelector(".user-cmd-modal-body");
    body.innerHTML = `<div class="ui-modal-message"></div>` +
      `<label class="user-cmd-field"><span class="user-cmd-field-label"></span><input type="number" min="0" step="1" /></label>`;
    body.querySelector(".ui-modal-message").textContent = restorable > 0
      ? trN("archive.restorePrompt", restorable, { name: c.name })
      : tr("archive.restoreNone", { name: c.name });
    const field = body.querySelector(".user-cmd-field");
    field.querySelector(".user-cmd-field-label").textContent = tr("archive.restoreCount");
    const input = field.querySelector("input");
    input.max = String(restorable);
    input.value = String(ArchiveModel.defaultRestoreCount(restorable));
    field.hidden = restorable === 0;
    const ok = overlay.querySelector(".ui-modal-ok");
    ok.textContent = tr("archived.restore");
    overlay.querySelector(".ui-modal-cancel").textContent = tr("common.cancel");
    let done = false;
    const close = (val) => { if (done) return; done = true; overlay.remove(); document.removeEventListener("keydown", onKey, true); resolve(val); };
    const submit = () => close(ArchiveModel.clampRestore(input.value, restorable));
    ok.addEventListener("click", submit);
    overlay.querySelector(".ui-modal-cancel").addEventListener("click", () => close(null));
    overlay.querySelector(".ui-modal-close").addEventListener("click", () => close(null));
    overlay.addEventListener("mousedown", (e) => { if (e.target === overlay) close(null); });
    const onKey = (e) => {
      if (e.key === "Escape") { e.preventDefault(); close(null); }
      else if (e.key === "Enter") { e.preventDefault(); submit(); }
    };
    document.addEventListener("keydown", onKey, true);
    setTimeout(() => { if (restorable > 0) { input.focus(); input.select(); } else ok.focus(); }, 0);
  });
}

// afterArchiveChange refreshes the tree, the archived conversations and the
// open Archive dialog after a collection was archived, restored or deleted.
async function afterArchiveChange() {
  await loadSessions();
  if (archiveDialog) archiveDialog.refresh();
}

// archiveCollection archives a collection with its chats (collection menu,
// Manage collections). A chat still running a turn, waiting on a question or
// running a background task blocks it: the server names them.
async function archiveCollection(c) {
  // No exact client-side count of its non-archived chats (pinned ones are
  // counted apart), so the message names none.
  const ok = await uiConfirm({
    title: tr("archive.archiveTitle"),
    message: tr("archive.archiveMsg", { name: c.name }),
    confirmText: tr("archive.archiveConfirm"),
    cancelText: tr("common.cancel"),
  });
  if (!ok) return;
  try {
    const res = await apiFetch(`/api/collections/${encodeURIComponent(c.name)}/archive`, { method: "POST" });
    const b = await res.json().catch(() => ({}));
    if (res.status === 409 && Array.isArray(b.busy)) {
      const names = b.busy.map((x) => x.title || x.id).join(", ");
      showToast(tr("archive.busy", { names }), "err");
      return;
    }
    if (!res.ok) {
      showToast(b.error || tr("archive.archiveFailed"), "err");
      return;
    }
    for (const id of b.session_ids || []) setAsideArchivedSession(id);
    forgetGroupKey(c.name);
    showToast(trN("archive.archived", b.archived_sessions || 0, { name: c.name }));
    await afterArchiveChange();
    saveLayout();
  } catch (e) { console.error(e); }
}

function setSessionBusy(sessionId, busy) {
  for (const li of sessionRows(`[data-id="${CSS.escape(sessionId)}"]`)) {
    li.classList.toggle("session-busy", busy);
  }
}

// ─── Collections rail ────────────────────────────────────────────────────────

const ICON_FOLDER = `<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/></svg>`;
const ICON_CHECK_SQUARE = `<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="3" y="3" width="18" height="18" rx="3"/><path d="M8 12l3 3 5-6"/></svg>`;
const ICON_SWATCH = `<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="13.5" cy="6.5" r="2.5"/><circle cx="17.5" cy="10.5" r="2.5"/><circle cx="8.5" cy="7.5" r="2.5"/><circle cx="6.5" cy="12.5" r="2.5"/><path d="M12 22a10 10 0 0 1 0-20c5.5 0 10 4.5 10 10a4 4 0 0 1-4 4h-1.8a2 2 0 0 0-1.4 3.4A2 2 0 0 1 12 22z"/></svg>`;

// COLLECTION_COLORS is the palette of predefined collection colours, in swatch /
// proposal order. Each key maps to a --collection-<key> theme token defined in
// web/css/features/common.css — keep the two lists in sync.
const COLLECTION_COLORS = [
  "blue", "indigo", "purple", "pink", "red",
  "orange", "amber", "green", "teal", "cyan",
];

// collectionAccentVar turns a palette key into the CSS custom-property value used
// for --col-accent (a var() reference so it retheme-follows), or "" for no colour.
function collectionAccentVar(color) {
  return color && COLLECTION_COLORS.includes(color) ? `var(--collection-${color})` : "";
}

// collectionInitials returns the 1–2 letter glyph shown on the colour pastille
// in the collapsed sidebar rail: the initials of the first two words, else the
// first two characters of a single-word name, uppercased (e.g. "Work Projects"
// → "WP", "Research" → "RE").
function collectionInitials(name) {
  const words = String(name || "").trim().split(/[\s_\-/]+/).filter(Boolean);
  const s = words.length >= 2 ? words[0][0] + words[1][0] : (words[0] || "?").slice(0, 2);
  return s.toUpperCase();
}

// collectionColorByName returns the palette key assigned to a collection (by
// name, case-insensitive), or "" when unknown / uncoloured / General.
function collectionColorByName(name) {
  if (!name) return "";
  const lc = name.toLowerCase();
  const c = collectionsData.find((x) => x.name.toLowerCase() === lc);
  return c && c.color ? c.color : "";
}

// sessionCollectionColor resolves the palette key for a session's collection, so
// its row / tab can wear the collection colour. Empty for General/uncoloured.
function sessionCollectionColor(id) {
  const s = sessionMeta.get(id);
  if (!s) return "";
  return collectionColorByName(effectiveCollection(s));
}

// proposeCollectionColor picks a default colour for a new collection: the first
// palette colour not already in use, else cycling by the collection count so two
// new collections don't collide.
function proposeCollectionColor() {
  const used = new Set(collectionsData.filter((c) => !c.general && c.color).map((c) => c.color));
  for (const k of COLLECTION_COLORS) if (!used.has(k)) return k;
  const n = collectionsData.filter((c) => !c.general).length;
  return COLLECTION_COLORS[n % COLLECTION_COLORS.length];
}

// loadCollections fetches the collection list (General + user collections with
// live counts) and repaints the rail. Cheap and idempotent — called at boot and
// on every collections_changed / session_moved push.
async function loadCollections() {
  try {
    const res = await apiFetch("/api/collections", { cache: "no-store" });
    const data = await res.json();
    await renderCollections(data.collections || []);
  } catch (e) { console.error("loadCollections:", e); }
}

// renderCollections stores the collection list and (re)builds the tree; it
// resolves once the first page of every newly shown open group has loaded.
function renderCollections(list) {
  collectionsData = Array.isArray(list) ? list : [];
  // Open drafts list the collections too.
  for (const p of panels) if (p.els.picker && !p.els.picker.hidden) renderPickerCollection(p);
  if (manageCollectionsRefresh) manageCollectionsRefresh();
  return renderCollectionTree();
}

const ICON_CHEVRON_RIGHT = `<svg width="11" height="11" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><polyline points="9 18 15 12 9 6"/></svg>`;
const ICON_PLUS_SMALL = `<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" aria-hidden="true"><path d="M12 5v14M5 12h14"/></svg>`;

// renderCollectionTree builds one group per collection, in collectionsData order.
// A group already in the DOM is reused (its loaded rows stay put); a new one
// starts with a fresh view and loads page 1 when open. Returns a promise for
// those first loads.
function renderCollectionTree() {
  const keep = new Set(collectionsData.map((c) => c.name.toLowerCase()));
  for (const g of [...els.tree.querySelectorAll(":scope > li.collection-group")]) {
    if (!keep.has(g.dataset.key)) { groupViews.delete(g.dataset.key); g.remove(); }
  }
  const loads = [];
  let prev = null;
  for (const c of collectionsData) {
    let g = groupEl(c.name);
    if (!g) {
      g = buildGroup(c);
      groupViews.set(c.name.toLowerCase(), newGroupView());
      if (isGroupOpen(c.name)) loads.push(loadGroupMore(c.name));
    }
    updateGroupHeader(g, c);
    // Keep the DOM order in step with the list order (General first).
    const want = prev ? prev.nextSibling : els.tree.firstChild;
    if (g !== want) els.tree.insertBefore(g, want);
    prev = g;
    updateGroupMore(c.name);
  }
  return Promise.all(loads);
}

// buildGroup creates a collection's group: a header (chevron, glyph, name,
// active count — swapped for ＋ / ⋯ on hover), its session list, an empty note
// and the "Show more" button.
function buildGroup(c) {
  const li = document.createElement("li");
  li.className = "collection-group";
  li.dataset.key = c.name.toLowerCase();
  const icon = c.general
    ? `<span class="collection-star">${collectionGlyph(c)}</span>`
    : `<span class="collection-icon">${collectionGlyph(c)}</span><span class="collection-badge" aria-hidden="true"></span>`;
  li.innerHTML = `
    <div class="collection-row" role="button" tabindex="0">
      <span class="group-chevron" aria-hidden="true">${ICON_CHEVRON_RIGHT}</span>
      ${icon}
      <span class="collection-name"></span>
      <span class="collection-count"></span>
      <span class="group-actions">
        <button type="button" class="group-new">${ICON_PLUS_SMALL}</button>
        <button type="button" class="group-menu">${ICON_DOTS}</button>
      </span>
    </div>
    <ul class="collection-sessions"></ul>
    <div class="group-empty" hidden></div>
    <button type="button" class="group-more" hidden></button>`;
  li.querySelector(".group-empty").textContent = tr("tree.empty");
  const head = li.querySelector(".collection-row");
  const name = () => li.dataset.name;
  // While searching every group with a hit is shown open, so a header click
  // does nothing then.
  const toggle = () => { if (!sessionSearch) setGroupOpen(name(), !isGroupOpen(name())); };
  head.addEventListener("click", (e) => {
    if (e.target.closest(".group-actions")) return;
    // Collapsed to the icon rail, a header is just a pastille: clicking it
    // expands the sidebar on that collection, opened and scrolled into view.
    if (els.sidebar.classList.contains("collapsed")) { revealGroupFromRail(name()); return; }
    toggle();
  });
  head.addEventListener("keydown", (e) => {
    if (e.target !== head) return; // Enter/Space on the ＋ / ⋯ buttons is theirs
    if (e.key === "Enter" || e.key === " ") { e.preventDefault(); toggle(); }
  });
  li.querySelector(".group-new").addEventListener("click", (e) => {
    e.stopPropagation();
    newChat(fp(), undefined, undefined, name());
  });
  li.querySelector(".group-menu").addEventListener("click", (e) => {
    e.stopPropagation();
    const c2 = collectionsData.find((x) => x.name.toLowerCase() === li.dataset.key);
    if (c2) openCollectionCtxMenu(e, c2);
  });
  // Right-click → the collection menu (General's only offers Select).
  head.addEventListener("contextmenu", (e) => {
    const c2 = collectionsData.find((x) => x.name.toLowerCase() === li.dataset.key);
    if (c2) openCollectionCtxMenu(e, c2);
  });
  li.querySelector(".group-more").addEventListener("click", () => loadGroupMore(name()));
  // Drop target: dragging a session row onto a group (header or rows) files it there.
  li.addEventListener("dragover", (ev) => {
    if (!sessionDrag) return;
    ev.preventDefault();
    ev.dataTransfer.dropEffect = "move";
    li.classList.add("drag-over");
  });
  li.addEventListener("dragleave", (ev) => {
    if (!li.contains(ev.relatedTarget)) li.classList.remove("drag-over");
  });
  li.addEventListener("drop", (ev) => {
    li.classList.remove("drag-over");
    if (!sessionDrag) return;
    ev.preventDefault();
    moveSessionToCollection(sessionDrag, name());
  });
  return li;
}

// updateGroupHeader (re)applies a collection's name, colour, count and open
// state to its group header (also after a rename/recolour on reuse).
function updateGroupHeader(li, c) {
  li.dataset.name = c.name;
  const accent = collectionAccentVar(c.color);
  if (accent) li.style.setProperty("--col-accent", accent);
  else li.style.removeProperty("--col-accent");
  const open = isGroupOpen(c.name);
  li.classList.toggle("is-open", open);
  const head = li.querySelector(".collection-row");
  head.setAttribute("aria-expanded", String(open));
  // The full name is always a hover tooltip, so a truncated (expanded) or
  // initials-only (collapsed rail) header stays identifiable.
  head.setAttribute("data-tip", collectionLabel(c.name));
  li.querySelector(".collection-name").textContent = collectionLabel(c.name);
  const active = Number.isFinite(c.active) ? c.active : c.count;
  li.querySelector(".collection-count").textContent = active > 0 ? String(active) : "";
  const badge = li.querySelector(".collection-badge");
  if (badge) badge.textContent = collectionInitials(collectionLabel(c.name));
  const glyph = li.querySelector(".collection-icon");
  if (glyph && glyph.dataset.icon !== (c.icon || "")) {
    glyph.innerHTML = collectionGlyph(c);
    glyph.dataset.icon = c.icon || "";
  }
  const add = li.querySelector(".group-new");
  add.setAttribute("data-tip", tr("collections.newChatIn", { name: collectionLabel(c.name) }));
  add.setAttribute("aria-label", tr("collections.newChatIn", { name: collectionLabel(c.name) }));
  const menu = li.querySelector(".group-menu");
  menu.setAttribute("data-tip", tr("sessionbar.actions"));
  menu.setAttribute("aria-label", tr("sessionbar.actions"));
}

// revealGroupFromRail expands the collapsed sidebar on one collection: the group
// is opened (and loaded) and scrolled into view once the expand animation ends.
function revealGroupFromRail(name) {
  expandSidebar();
  setGroupOpen(name, true);
  setTimeout(() => groupEl(name)?.scrollIntoView({ block: "start", behavior: "smooth" }), 200);
}

// revealSessionInTree follows the focused chat into its own collection: it opens
// that group (remembered), makes sure the session's row is shown — pinned after
// the loaded rows when no loaded page contains it yet — and scrolls it into view.
// Driven from setFocusedPanel, the one place that already decides "this is the
// chat the user is in".
//
// Callers do NOT await it: a session already in the cache resolves without ever
// reaching an `await`, so the common case stays synchronous and focus changes
// stay instant; only a session the cache has never seen defers behind a lookup.
async function revealSessionInTree(id) {
  if (!id) return;
  let meta = sessionMetaById(id);
  if (!meta) {
    meta = await fetchSessionMeta(id);
    // That was a round-trip and focus moves on a click — only the chat that is
    // STILL focused may move the tree, or a slow lookup would yank it to a
    // session the user has already left.
    if (activeSessionId !== id) return;
  }
  if (!meta || meta.archived) return; // unresolvable or archived — leave the tree alone
  if (meta.pinned || pinnedIds.has(id)) {
    // Listed in the Pinned section, never in its collection's group.
    refreshSidebarActive();
    els.pinnedList?.querySelector(`li[data-id="${CSS.escape(id)}"]`)?.scrollIntoView({ block: "nearest" });
    return;
  }
  const name = effectiveCollection(meta);
  const g = groupEl(name);
  if (!g) return;
  const v = groupView(name);
  if (!g.querySelector(`.collection-sessions li[data-id="${CSS.escape(id)}"]`)) {
    v.revealedId = id;
    if (v.loaded > 0) appendGroupRows(name, [], { reset: false });
  }
  if (!isGroupOpen(name)) {
    // A group never opened has no rows yet: wait for its first page (which
    // brings the row, or pins it) before scrolling — unless focus moved on.
    await setGroupOpen(name, true);
    if (activeSessionId !== id) return;
  }
  refreshSidebarActive();
  const row = g.querySelector(`.collection-sessions li[data-id="${CSS.escape(id)}"]`);
  if (row) row.scrollIntoView({ block: "nearest" });
}

// fetchSessionMeta resolves one session's row when the cache has never seen it —
// a tab restored at boot commonly lives in a collection the middle list never
// fetched, so no page ever carried its meta. The query is deliberately
// collection-less (a blank `collection` means "no filter" server-side) and tries
// the active list then the archived one. `q` matches title OR id, so the id is
// re-checked before the row is trusted.
async function fetchSessionMeta(id) {
  if (sessionMetaMisses.has(id)) return null;
  for (const archived of [false, true]) {
    const p = new URLSearchParams({ q: id, limit: "20", offset: "0", sort: "recent" });
    if (archived) p.set("archived", "true");
    try {
      const res = await apiFetch("/api/sessions?" + p.toString(), { cache: "no-store" });
      if (!res.ok) continue;
      const data = await res.json();
      const hit = (data.sessions || []).find(s => s.id === id);
      if (hit) { rememberSessionMeta(hit); return hit; }
    } catch (e) { return null; } // offline/transient — retry on the next activation
  }
  sessionMetaMisses.add(id);
  return null;
}

// openCollectionCtxMenu offers Edit / Rename / Change colour / Archive /
// Delete for a user collection, reusing the themed context-menu renderer shared with
// the Folders/session menus. General offers its memories and Select.
function openCollectionCtxMenu(ev, c) {
  // "Select" enters bulk select on this group; it is unavailable while searching
  // (search and select are mutually exclusive). General is fixed: it has no
  // context to edit, only its memories.
  const select = [tr("sessionbar.select"), () => enterSelectMode(c.name), { icon: ICON_CHECK_SQUARE, disabled: !!sessionSearch }];
  if (c.general) {
    showFolderCtxMenu(ev, [[tr("collections.memoryMenu"), () => openCollectionMemory(GENERAL_COLLECTION), { icon: ICON_FOLDER }], SEP, select]);
    return;
  }
  showFolderCtxMenu(ev, [
    [tr("collections.edit"), () => editCollectionContext(c), { icon: ICON_FOLDER }],
    [tr("common.rename"), () => renameCollection(c.name), { icon: ICON_RENAME }],
    [tr("collections.changeIconColor"), () => changeCollectionColor(c), { icon: ICON_SWATCH }],
    SEP,
    select,
    SEP,
    [tr("archive.archiveMenu"), () => archiveCollection(c), { icon: ICON_ARCHIVE }],
    [tr("common.delete"), () => deleteCollection(c.name), { icon: ICON_DELETE }],
  ]);
}

// editCollectionContext loads a collection's snapshot (name, colour, icon,
// per-session defaults, instructions) and opens the collection editor. Saving
// splits the write: name/colour/icon/squad/cwd via one PATCH (only the name,
// colour and icon that changed are sent, so a failed snapshot load never wipes
// them), instructions via PUT …/context under the (possibly new) name. The
// memories are saved one by one from the dialog's memory list, not by Save.
// opts.focusMemory scrolls the dialog to its memory section.
async function editCollectionContext(c, opts = {}) {
  let snap = {};
  try {
    const res = await apiFetch(`/api/collections/${encodeURIComponent(c.name)}/context`);
    if (res.ok) snap = await res.json();
  } catch (e) { console.error(e); }
  const initial = {
    color: snap.color ?? c.color ?? "",
    icon: snap.icon ?? c.icon ?? "",
  };
  const chosen = await collectionContextDialog(c.name, { ...snap, ...initial }, opts);
  if (chosen == null) return;
  const patch = { squad: chosen.squad, cwd: chosen.cwd };
  if (Object.keys(chosen.mcp_environments || {}).length) patch.mcp_environments = chosen.mcp_environments;
  if (chosen.mcp_servers) patch.mcp_servers = chosen.mcp_servers;
  if (chosen.name && chosen.name !== c.name) patch.name = chosen.name;
  if (chosen.color !== initial.color) patch.color = chosen.color;
  if (chosen.icon !== initial.icon) patch.icon = chosen.icon;
  try {
    const p = await apiFetch(`/api/collections/${encodeURIComponent(c.name)}`, {
      method: "PATCH",
      body: JSON.stringify(patch),
    });
    const pb = await p.json().catch(() => ({}));
    if (!p.ok) {
      showToast(pb.error || tr("collections.contextFailed"), "err");
      return;
    }
    const current = pb.name || patch.name || c.name;
    if (current !== c.name) renameGroupKey(c.name, current);
    const q = await apiFetch(`/api/collections/${encodeURIComponent(current)}/context`, {
      method: "PUT",
      body: JSON.stringify({ instructions: chosen.instructions }),
    });
    if (!q.ok) {
      const b = await q.json().catch(() => ({}));
      showToast(b.error || tr("collections.contextFailed"), "err");
      if (current !== c.name) { await loadCollections(); await loadSessions(); }
      return;
    }
    showToast(tr("collections.contextSaved"), "ok");
    await loadCollections();
    if (current !== c.name) await loadSessions(); // member sessions now carry the new name
  } catch (e) { console.error(e); }
}

// openCollectionMemory opens a collection's context dialog on its memory
// section. General has no instructions or profile, so its dialog shows the
// memory list only. Used by /memory and by General's ⋯ menu.
// openMemoryReview asks the server for clean-up proposals on a collection's
// memories (merges, rewrites, deletions, plus a check for each project fact or
// reference untouched for 90 days) and lets the user approve them one by one.
// Nothing is written until "Apply"; an operation on a memory that changed in
// the meantime is skipped server-side.
async function openMemoryReview(collection) {
  const key = memoryCollectionKey(collection);
  const label = key;
  const overlay = uiModalShell(tr("memory.reviewTitle", { name: label }));
  overlay.querySelector(".ui-modal").classList.add("memory-review-modal");
  const body = overlay.querySelector(".user-cmd-modal-body");
  const ok = overlay.querySelector(".ui-modal-ok");
  const cancel = overlay.querySelector(".ui-modal-cancel");
  ok.textContent = tr("memory.reviewApply");
  ok.disabled = true;
  cancel.textContent = tr("common.cancel");
  const close = () => { overlay.remove(); document.removeEventListener("keydown", onKey, true); };
  const onKey = (e) => {
    const all = document.querySelectorAll(".ui-modal-overlay");
    if (e.key === "Escape" && all[all.length - 1] === overlay) { e.preventDefault(); close(); }
  };
  document.addEventListener("keydown", onKey, true);
  overlay.querySelector(".ui-modal-close").addEventListener("click", close);
  cancel.addEventListener("click", close);
  body.innerHTML = `<div class="mr-loading">${escHtml(tr("memory.reviewLoading"))}</div>`;

  const base = `/api/collections/${encodeURIComponent(key)}/memories`;
  let ops = [], mems = [], err = "";
  try {
    const [res, list] = await Promise.all([apiFetch(`${base}/review`, { method: "POST" }), loadMemories(collection)]);
    const b = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(b.error || res.statusText);
    ops = Array.isArray(b.ops) ? b.ops : [];
    err = b.error || "";
    mems = list || [];
  } catch (e) {
    err = String(e.message || e);
  }
  if (!overlay.isConnected) return;
  const byName = new Map(mems.map(m => [m.name, m]));
  body.innerHTML = "";
  if (err) {
    const note = document.createElement("div");
    note.className = "mr-error";
    note.textContent = tr("memory.reviewFailed", { error: err });
    body.appendChild(note);
  }
  if (!ops.length) {
    const none = document.createElement("div");
    none.className = "mr-empty";
    none.textContent = tr("memory.reviewNothing");
    body.appendChild(none);
    cancel.textContent = tr("common.close");
    ok.hidden = true;
    return;
  }
  const intro = document.createElement("div");
  intro.className = "mr-intro";
  intro.textContent = tr("memory.reviewIntro");
  body.appendChild(intro);

  const rows = [];
  const memBlock = (m) => {
    const d = document.createElement("div");
    d.className = "mr-mem";
    if (!m) return d;
    d.innerHTML = `<div class="mr-mem-head"><span class="mr-mem-name"></span><span class="mr-mem-dates"></span></div><div class="mr-mem-body"></div>`;
    d.querySelector(".mr-mem-name").textContent = `${m.name} · ${memoryTypeLabel(m.type)}`;
    d.querySelector(".mr-mem-dates").textContent = memoryDatesText(m);
    d.querySelector(".mr-mem-body").textContent = m.body || "";
    return d;
  };
  for (const op of ops) {
    const card = document.createElement("div");
    card.className = "mr-op mr-op-" + op.op;
    const head = document.createElement("label");
    head.className = "mr-op-head";
    let control;
    if (op.op === "check") {
      control = document.createElement("select");
      control.className = "mr-check";
      for (const [v, k] of [["", "memory.reviewLeave"], ["keep", "memory.reviewKeep"], ["delete", "memory.reviewDelete"]]) {
        const o = document.createElement("option");
        o.value = v; o.textContent = tr(k);
        control.appendChild(o);
      }
    } else {
      control = document.createElement("input");
      control.type = "checkbox";
      control.checked = true;
    }
    const title = document.createElement("span");
    title.className = "mr-op-title";
    const names = op.names.join(", ");
    title.textContent = op.op === "merge" ? tr("memory.reviewMerge", { names, into: op.into.name })
      : op.op === "update" ? tr("memory.reviewUpdate", { name: names })
      : op.op === "delete" ? tr("memory.reviewDeleteOp", { names })
      : tr("memory.reviewCheck", { name: names });
    head.append(control, title);
    card.appendChild(head);
    if (op.reason) {
      const r = document.createElement("div");
      r.className = "mr-op-reason";
      r.textContent = op.reason;
      card.appendChild(r);
    } else if (op.op === "check") {
      const r = document.createElement("div");
      r.className = "mr-op-reason";
      r.textContent = tr("memory.reviewCheckWhy", { days: 90 });
      card.appendChild(r);
    }
    if (op.into) {
      const after = document.createElement("div");
      after.className = "mr-after";
      after.innerHTML = `<div class="mr-after-label"></div><div class="mr-after-desc"></div><div class="mr-mem-body"></div>`;
      after.querySelector(".mr-after-label").textContent = tr("memory.reviewResult");
      after.querySelector(".mr-after-desc").textContent = op.into.description || "";
      after.querySelector(".mr-mem-body").textContent = op.into.content || "";
      card.appendChild(after);
      const det = document.createElement("details");
      det.className = "mr-before";
      det.innerHTML = `<summary></summary>`;
      det.querySelector("summary").textContent = tr("memory.reviewBefore");
      for (const n of op.names) det.appendChild(memBlock(byName.get(n)));
      card.appendChild(det);
    } else {
      for (const n of op.names) card.appendChild(memBlock(byName.get(n)));
    }
    body.appendChild(card);
    rows.push({ op, control });
  }
  const refreshOk = () => {
    ok.disabled = !rows.some(r => r.op.op === "check" ? r.control.value : r.control.checked);
  };
  for (const r of rows) r.control.addEventListener("change", refreshOk);
  refreshOk();

  ok.addEventListener("click", async () => {
    const chosen = rows.filter(r => r.op.op === "check" ? r.control.value : r.control.checked)
      .map(r => Object.assign({}, r.op, r.op.op === "check" ? { decision: r.control.value } : {}));
    ok.disabled = true;
    try {
      const res = await apiFetch(`${base}/review/apply`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ ops: chosen }),
      });
      const b = await res.json().catch(() => ({}));
      if (!res.ok) throw new Error(b.error || res.statusText);
      const skipped = (b.skipped || []).length;
      showToast(skipped ? tr("memory.reviewDoneSkipped", { n: b.applied || 0, skipped })
        : tr("memory.reviewDone", { n: b.applied || 0 }), skipped ? "err" : undefined);
      onMemoryChanged({ collection });
      close();
    } catch (e) {
      showToast(tr("memory.reviewFailed", { error: String(e.message || e) }), "err");
      ok.disabled = false;
    }
  });
}

function openCollectionMemory(collection) {
  const key = memoryCollectionKey(collection);
  if (key === GENERAL_COLLECTION) {
    collectionContextDialog(GENERAL_COLLECTION, {}, { memoryOnly: true }).then(async (chosen) => {
      const envs = chosen && chosen.mcp_environments;
      const patch = {};
      if (envs && Object.keys(envs).length) patch.mcp_environments = envs;
      if (chosen && chosen.mcp_servers) patch.mcp_servers = chosen.mcp_servers;
      if (!Object.keys(patch).length) return;
      try {
        const p = await apiFetch(`/api/collections/${encodeURIComponent(GENERAL_COLLECTION)}`, {
          method: "PATCH", body: JSON.stringify(patch),
        });
        const pb = await p.json().catch(() => ({}));
        if (!p.ok) showToast(pb.error || tr("collections.contextFailed"), "err");
        else { showToast(tr("collections.contextSaved"), "ok"); await loadCollections(); }
      } catch (e) { console.error(e); }
    });
    return;
  }
  editCollectionContext({ name: key }, { focusMemory: true });
}

// ── Collection field help popup ─────────────────────────────────────────────
// A small "?" button before the Instructions / Memory titles opens a themed
// popup explaining what the field is for and how it differs from the other.
// Click-to-open (works on touch, unlike the hover `data-tip`), roomy enough for
// a couple of sentences. Mirrors the Settings models-panel help popup, kept
// self-contained here since that one lives in the Settings IIFE. One popup at a
// time; dismissed on outside-click, Escape, scroll or resize.
let _ccHelpPopup = null;
let _ccModalBusy = false; // true while a child modal (e.g. the memory delete confirmation) is open
function closeCcHelpPopup() {
  if (!_ccHelpPopup) return;
  const p = _ccHelpPopup;
  _ccHelpPopup = null;
  document.removeEventListener("click", p._onDoc, true);
  window.removeEventListener("resize", p._onGone, true);
  window.removeEventListener("scroll", p._onGone, true);
  p.remove();
}
function openCcHelpPopup(anchor, text) {
  // A re-click on the same anchor toggles the popup closed.
  const sameAnchor = _ccHelpPopup && _ccHelpPopup._anchor === anchor;
  closeCcHelpPopup();
  if (sameAnchor) return;

  const pop = document.createElement("div");
  pop.className = "cc-help-popup";
  pop.textContent = text;
  pop._anchor = anchor;
  document.body.appendChild(pop);

  // Position below the anchor, clamped to the viewport (flip above if needed).
  const r = anchor.getBoundingClientRect();
  const margin = 8;
  const pw = pop.offsetWidth, ph = pop.offsetHeight;
  let left = r.left;
  if (left + pw > window.innerWidth - margin) left = window.innerWidth - margin - pw;
  if (left < margin) left = margin;
  let top = r.bottom + 6;
  if (top + ph > window.innerHeight - margin) top = Math.max(margin, r.top - ph - 6);
  pop.style.left = left + "px";
  pop.style.top = top + "px";

  // The capture-phase document click was added after this opening click already
  // passed capture, so it won't self-close; the next outside click closes it.
  // (Escape is handled by the dialog's own key handler so it closes the popup
  // before the editor.)
  pop._onDoc = (e) => { if (!pop.contains(e.target) && e.target !== anchor) closeCcHelpPopup(); };
  pop._onGone = () => closeCcHelpPopup();
  document.addEventListener("click", pop._onDoc, true);
  window.addEventListener("resize", pop._onGone, true);
  window.addEventListener("scroll", pop._onGone, true);
  _ccHelpPopup = pop;
}
// ccHelpButton returns a small "?" button that pops up `text` on click. `text`
// is also the aria-label so screen-reader users get the same explanation.
function ccHelpButton(text) {
  const btn = document.createElement("button");
  btn.type = "button";
  btn.className = "cc-help-btn";
  btn.textContent = "?";
  btn.setAttribute("aria-label", text);
  btn.addEventListener("click", (e) => {
    e.preventDefault();
    e.stopPropagation();
    openCcHelpPopup(btn, text);
  });
  return btn;
}

// collectionContextDialog is the collection editor: name, colour and icon, a
// starting-squad picker + default-folder field (the seeded per-session
// defaults), the instructions textarea, and the collection's memory list (each
// memory saved or deleted on its own, see buildMemoryList). Resolves
// { name, color, icon, squad, cwd, instructions } or null. opts.memoryOnly (General) shows the memory list alone and resolves
// null; opts.focusMemory scrolls to the memory list.
function collectionContextDialog(name, snap, opts = {}) {
  return new Promise((resolve) => {
    const memoryOnly = !!opts.memoryOnly;
    const overlay = uiModalShell(tr(memoryOnly ? "collections.memoryTitle" : "collections.editTitle", { name: collectionLabel(name) }));
    overlay.querySelector(".ui-modal").classList.add("collection-ctx-modal");
    if (memoryOnly) overlay.querySelector(".ui-modal").classList.add("cc-memory-only");
    const body = overlay.querySelector(".user-cmd-modal-body");
    const squadOpts = ['<option value="">' + escHtml(tr("collections.squadRouter")) + "</option>"]
      .concat((availableSquads || []).map((s) => {
        const sel = (snap.squad || "").toLowerCase() === (s.name || "").toLowerCase() ? " selected" : "";
        return `<option value="${escHtml(s.name)}"${sel}>${escHtml(s.name)}</option>`;
      })).join("");
    const memSection = `
      <div class="user-cmd-field cc-grow-mem">
        <div class="cc-mem-head">
          <span class="user-cmd-field-label cc-label-row cc-mem-label">${escHtml(tr("collections.memory"))}</span>
          <button type="button" class="cc-mem-review" data-tip="${escHtml(tr("memory.reviewTip"))}">${escHtml(tr("memory.review"))}</button>
          <button type="button" class="cc-mem-add">${escHtml(tr("memory.add"))}</button>
        </div>
        <div class="cc-mem-list"></div>
      </div>`;
    const envSection = `
      <div class="user-cmd-field cc-env">
        <span class="user-cmd-field-label cc-label-row cc-env-label">${escHtml(tr("collections.env.title"))}</span>
        <div class="cc-srv-list"></div>
        <div class="cc-env-list"></div>
      </div>`;
    body.innerHTML = memoryOnly ? envSection + memSection : `
      <div class="cc-identity">
        <label class="user-cmd-field">
          <span class="user-cmd-field-label">${escHtml(tr("collections.name"))}</span>
          <input type="text" class="cc-name" autocomplete="off" spellcheck="false" placeholder="${escHtml(tr("collections.namePlaceholder"))}" />
        </label>
        <div class="cc-look"></div>
      </div>
      <div class="cc-defaults-row">
        <label class="user-cmd-field">
          <span class="user-cmd-field-label cc-label-row cc-squad-label">${escHtml(tr("collections.defaultSquad"))}</span>
          <select class="cc-squad">${squadOpts}</select>
        </label>
        <label class="user-cmd-field">
          <span class="user-cmd-field-label">${escHtml(tr("collections.defaultCwd"))}</span>
          <input type="text" class="cc-cwd" autocomplete="off" spellcheck="false" placeholder="${escHtml(tr("collections.defaultCwdPlaceholder"))}" />
        </label>
      </div>
      <label class="user-cmd-field cc-grow-instr">
        <span class="user-cmd-field-label cc-label-row cc-instr-label">${escHtml(tr("collections.instructions"))}</span>
        <textarea class="cc-instr" spellcheck="false" placeholder="${escHtml(tr("collections.instructionsPlaceholder"))}"></textarea>
      </label>${envSection}${memSection}`;
    // A "?" help button before each title explains what the field is for, how to
    // fill it, and how it differs from the other — so a user knows when to reach
    // for Instructions (how the agent should behave) vs Memory (durable facts).
    body.querySelector(".cc-mem-label").prepend(ccHelpButton(tr("collections.memoryHelp")));
    let look = null;
    if (!memoryOnly) {
      body.querySelector(".cc-name").value = name;
      // Name, colour and icon share one row; colour and icon open their
      // choices in a popup.
      look = buildCollectionLook(body.querySelector(".cc-look"), {
        color: snap.color || "", icon: snap.icon || "", existing: true, nameFn: () => name, compact: true,
      });
      body.querySelector(".cc-cwd").value = snap.cwd || "";
      body.querySelector(".cc-instr").value = snap.instructions || "";
      body.querySelector(".cc-squad-label").prepend(ccHelpButton(tr("collections.defaultSquadHelp")));
      body.querySelector(".cc-instr-label").prepend(ccHelpButton(tr("collections.instructionsHelp")));
    }

    body.querySelector(".cc-env-label").prepend(ccHelpButton(tr("collections.env.help")));
    const envBind = { initial: {}, selects: {} };
    const srvBind = { initial: [], boxes: {} };
    loadCollectionEnvSection(body.querySelector(".cc-env"), name, envBind);
    loadCollectionServers(body.querySelector(".cc-srv-list"), name, srvBind).then(() => {
      if (memoryOnly) { ok.hidden = false; ok.textContent = tr("common.save"); }
    });
    const memList = buildMemoryList(body.querySelector(".cc-mem-list"), name);
    body.querySelector(".cc-mem-add").addEventListener("click", () => memList.add());
    body.querySelector(".cc-mem-review").addEventListener("click", () => openMemoryReview(name));

    // Embed the drafting assistant (help write the instructions).
    if (!memoryOnly) {
      caFreshOpen = true;
      wireCollectionAssistant(overlay, name);
    }
    const ok = overlay.querySelector(".ui-modal-ok");
    const cancel = overlay.querySelector(".ui-modal-cancel");
    if (memoryOnly) {
      ok.hidden = true;
      cancel.textContent = tr("common.close");
    } else {
      ok.textContent = tr("common.save");
    }
    let done = false;
    const close = (val) => {
      if (done) return;
      done = true;
      closeCcHelpPopup();
      if (look) look.destroy();
      memList.destroy();
      overlay.remove();
      document.removeEventListener("keydown", onKey, true);
      resolve(val);
    };
    // Every way out first asks before discarding a memory being edited.
    let closing = false;
    const tryClose = async (val) => {
      if (done || closing) return;
      closing = true;
      const go = await memList.confirmDiscard();
      closing = false;
      if (go) close(typeof val === "function" ? val() : val);
    };
    let checking = false;
    const submit = async () => {
      if (checking) return;
      if (!memoryOnly && !body.querySelector(".cc-name").value.trim()) { body.querySelector(".cc-name").focus(); return; }
      const servers = collectionServersChanged(srvBind) ? collectionServersSelected(srvBind) : null;
      if (servers) {
        checking = true;
        _ccModalBusy = true;
        let go = true;
        try { go = await confirmCollectionServers(name, srvBind.initial, servers); }
        finally { _ccModalBusy = false; checking = false; }
        if (!go) return;
      }
      const srv = servers ? { mcp_servers: servers } : {};
      if (memoryOnly) { tryClose(() => ({ mcp_environments: collectionEnvChanges(envBind), ...srv })); return; }
      const nameEl = body.querySelector(".cc-name");
      tryClose(() => ({
      ...srv,
      name: nameEl.value.trim(),
      color: look.color(),
      icon: look.icon(),
      squad: body.querySelector(".cc-squad").value,
      cwd: body.querySelector(".cc-cwd").value.trim(),
      instructions: body.querySelector(".cc-instr").value,
      mcp_environments: collectionEnvChanges(envBind),
      }));
    };
    ok.addEventListener("click", submit);
    cancel.addEventListener("click", () => tryClose(null));
    overlay.querySelector(".ui-modal-close").addEventListener("click", () => tryClose(null));
    overlay.addEventListener("mousedown", (e) => { if (e.target === overlay) tryClose(null); });
    const onKey = (e) => {
      // Enter inside a textarea inserts a newline; only Escape closes. Yield to a
      // child modal (the memory delete confirmation) and to an open help popup first.
      if (e.key === "Escape") {
        if (_ccModalBusy) return; // the child uiConfirm handles this Escape
        e.preventDefault();
        if (_ccHelpPopup) { closeCcHelpPopup(); return; }
        if (look && look.pickerOpen()) { look.closePicker(); return; }
        tryClose(null);
      }
    };
    document.addEventListener("keydown", onKey, true);
    if (memoryOnly || opts.focusMemory) {
      setTimeout(() => body.querySelector(".cc-grow-mem").scrollIntoView({ block: "start" }), 0);
    } else {
      setTimeout(() => body.querySelector(".cc-instr").focus(), 0);
    }
  });
}

// loadCollectionEnvSection fills the collection editor's Connectors section:
// one select per connector that has environments (GET /api/mcp/environments),
// preset from the collection's stored bindings. The section stays hidden when
// no connector has environments. bind receives {initial, selects}; resolves
// whether the section is shown.
async function loadCollectionEnvSection(sec, name, bind) {
  let conns = [];
  let stored = {};
  try {
    const r1 = await apiFetch("/api/mcp/environments");
    if (r1.ok) conns = ((await r1.json()).connectors || []).filter((c) => (c.environments || []).length);
    const r2 = conns.length ? await apiFetch("/api/collections") : null;
    if (r2 && r2.ok) {
      const rows = (await r2.json()).collections || [];
      const row = rows.find((c) => (c.name || "").toLowerCase() === name.toLowerCase());
      stored = (row && row.mcp_environments) || {};
    }
  } catch (_) { return false; }
  if (!conns.length || !sec.isConnected) return false;
  const list = sec.querySelector(".cc-env-list");
  for (const c of conns) {
    const cur = stored[c.name.toLowerCase()] || "";
    bind.initial[c.name.toLowerCase()] = cur;
    const row = document.createElement("label");
    row.className = "cc-env-row";
    const lab = document.createElement("span");
    lab.className = "cc-env-name";
    lab.textContent = c.name;
    const sel = document.createElement("select");
    for (const o of CollectionEnv.bindingOptions(c, cur, tr)) {
      const opt = document.createElement("option");
      opt.value = o.value; opt.textContent = o.label; opt.selected = o.selected;
      sel.appendChild(opt);
    }
    bind.selects[c.name.toLowerCase()] = sel;
    row.append(lab, sel);
    list.appendChild(row);
  }
  sec.hidden = false;
  return true;
}

// loadCollectionServers fills the Connectors section's server checkboxes:
// the declared MCP servers (GET /api/mcp/status) with the collection's stored
// selection (mcp_servers of its GET /api/collections row). No declared server
// ⇒ one line and a link to Settings → Connectors. When either read fails, one
// error line and no box: the save then sends no mcp_servers, so it cannot wipe
// the stored list. bind receives {initial, boxes}.
async function loadCollectionServers(list, name, bind) {
  let servers = [];
  let stored = [];
  let statusOk = false, collectionsOk = false;
  try {
    const [r1, r2] = await Promise.all([apiFetch("/api/mcp/status"), apiFetch("/api/collections")]);
    if (r1.ok) { servers = (await r1.json()).servers || []; statusOk = true; }
    if (r2.ok) {
      const rows = (await r2.json()).collections || [];
      const row = rows.find((c) => (c.name || "").toLowerCase() === name.toLowerCase());
      stored = (row && row.mcp_servers) || [];
      collectionsOk = true;
    }
  } catch (_) { /* reported below */ }
  if (!list.isConnected) return;
  const view = CollectionServers.serversView({ statusOk, collectionsOk, servers, stored });
  if (view.kind === "error") {
    const p = document.createElement("div");
    p.className = "cc-srv-empty";
    p.textContent = tr("collections.servers.loadError");
    list.appendChild(p);
    return;
  }
  const rows = view.rows;
  bind.initial = rows.filter((r) => r.checked).map((r) => r.name);
  if (!rows.length) {
    const p = document.createElement("div");
    p.className = "cc-srv-empty";
    p.append(tr("collections.servers.none") + " ");
    const a = document.createElement("a");
    a.href = "#";
    a.textContent = tr("collections.servers.open");
    a.addEventListener("click", (e) => {
      e.preventDefault();
      if (window.Settings) window.Settings.openSection("connectors");
    });
    p.appendChild(a);
    list.appendChild(p);
    return;
  }
  const head = document.createElement("div");
  head.className = "cc-srv-head";
  head.textContent = tr("collections.servers.label");
  list.appendChild(head);
  for (const r of rows) {
    const lab = document.createElement("label");
    lab.className = "cc-srv-row";
    const cb = document.createElement("input");
    cb.type = "checkbox";
    cb.checked = r.checked;
    lab.append(cb, document.createTextNode(" " + r.name));
    bind.boxes[r.name] = cb;
    list.appendChild(lab);
  }
}

// collectionServersSelected returns the checked servers, alphabetical: the
// stored order decides which collection server wins a shared tool name.
function collectionServersSelected(bind) {
  const checked = {};
  for (const n of Object.keys(bind.boxes)) checked[n] = bind.boxes[n].checked;
  return CollectionServers.selectedNames(checked);
}

function collectionServersChanged(bind) {
  return Object.keys(bind.boxes).length > 0 &&
    CollectionServers.selectionChanged(bind.initial, collectionServersSelected(bind));
}

// confirmCollectionServers asks the server whether the new selection overlaps
// (same URL, same tool names) and, only when it does or when a newly added
// server could not be checked, asks the user to validate. Resolves false when
// the user refuses. A failed check never blocks the save.
async function confirmCollectionServers(name, initial, next) {
  let result = null;
  try {
    const res = await apiFetch(`/api/collections/${encodeURIComponent(name)}/mcp-check`, {
      method: "POST", body: JSON.stringify({ servers: next }),
    });
    if (res.ok) result = await res.json();
  } catch (_) { /* fall through: no check, no prompt */ }
  const added = CollectionServers.newlyAdded(initial, next);
  if (!CollectionServers.needsConfirm(result, added)) return true;
  const onlyUnchecked = CollectionServers.confirmKind(result, added) === "unchecked";
  return await uiConfirm({
    title: tr(onlyUnchecked ? "collections.servers.uncheckedTitle" : "collections.servers.confirmTitle"),
    message: tr(onlyUnchecked ? "collections.servers.uncheckedIntro" : "collections.servers.confirmIntro") + "\n" + CollectionServers.conflictText(result, added, tr),
    confirmText: tr("collections.servers.validate"),
    cancelText: tr("collections.servers.refuse"),
  });
}

function collectionEnvChanges(bind) {
  const next = {};
  for (const k of Object.keys(bind.selects)) next[k] = bind.selects[k].value;
  return CollectionEnv.changedBindings(bind.initial, next);
}

// ── Collection memory list (context dialog) ─────────────────────────────────
// The collection's memories, grouped by type in the store's order (feedback,
// user, project, reference). A row shows name + description and expands to an
// editor (description, type, content with a character counter) with Save and
// Delete; "Add memory" opens an empty editor with a name field. Each save or
// delete goes straight to the memory routes. The list follows memory_changed
// (onMemoryChanged → memoryListViews); an open editor with unsaved text defers
// the refresh until it is saved or closed.
const MEMORY_TYPES = ["feedback", "user", "project", "reference"];
const MEMORY_BODY_MAX = 4000;
const MEMORY_NAME_RE = /^[a-z0-9][a-z0-9-]{0,63}$/;
const memoryListViews = new Set(); // {collection, refresh}

function buildMemoryList(container, collection) {
  const base = `/api/collections/${encodeURIComponent(memoryCollectionKey(collection))}/memories`;
  let list = [];
  let openName = null;   // expanded row (a memory name), or "" for the Add editor
  let dirty = false;     // the open editor holds unsaved changes
  let pending = false;   // a refresh arrived while the editor was dirty
  let destroyed = false;
  let byAge = false;     // list the oldest first (cleanup) instead of by type

  const charCount = (s) => [...(s || "")].length;

  // confirmDiscard asks before an action throws away the open editor's unsaved
  // changes (another row, Add memory, closing the dialog). true ⇒ go ahead.
  const confirmDiscard = async () => {
    if (!dirty || destroyed) return true;
    _ccModalBusy = true;
    try {
      return !!(await uiConfirm({
        title: tr("memory.discardTitle"),
        message: tr("memory.discardConfirm"),
        confirmText: tr("memory.discard"),
        danger: true,
      }));
    } finally {
      _ccModalBusy = false;
    }
  };

  const editorHTML = (isNew) =>
    `<div class="cc-mem-editor">` +
      (isNew ? `<label class="user-cmd-field"><span class="user-cmd-field-label">${escHtml(tr("memory.nameLabel"))}</span>` +
        `<input type="text" class="cc-mem-name" autocomplete="off" spellcheck="false" placeholder="${escHtml(tr("memory.namePlaceholder"))}" /></label>` : "") +
      `<div class="cc-mem-editor-row">` +
        `<label class="user-cmd-field cc-mem-desc-field"><span class="user-cmd-field-label">${escHtml(tr("common.description"))}</span>` +
          `<input type="text" class="cc-mem-desc" autocomplete="off" /></label>` +
        `<label class="user-cmd-field"><span class="user-cmd-field-label">${escHtml(tr("memory.typeLabel"))}</span>` +
          `<select class="cc-mem-type">${MEMORY_TYPES.map(t => `<option value="${t}">${escHtml(memoryTypeLabel(t))}</option>`).join("")}</select></label>` +
      `</div>` +
      `<label class="user-cmd-field"><span class="user-cmd-field-label">${escHtml(tr("memory.bodyLabel"))}</span>` +
        `<textarea class="cc-mem-body" rows="6" spellcheck="false"></textarea></label>` +
      `<div class="cc-mem-editor-foot">` +
        `<span class="cc-mem-count"></span>` +
        `<span class="cc-mem-error" role="alert"></span>` +
        (isNew ? "" : `<button type="button" class="danger cc-mem-delete">${escHtml(tr("memory.delete"))}</button>`) +
        `<button type="button" class="cc-mem-cancel">${escHtml(tr("common.cancel"))}</button>` +
        `<button type="button" class="primary cc-mem-save">${escHtml(tr("common.save"))}</button>` +
      `</div>` +
    `</div>`;

  const closeEditor = () => {
    openName = null;
    dirty = false;
    if (pending) { pending = false; refresh(); } else render();
  };

  const wireEditor = (ed, mem) => {
    const isNew = !mem;
    const nameEl = ed.querySelector(".cc-mem-name");
    const descEl = ed.querySelector(".cc-mem-desc");
    const typeEl = ed.querySelector(".cc-mem-type");
    const bodyEl = ed.querySelector(".cc-mem-body");
    const countEl = ed.querySelector(".cc-mem-count");
    const errEl = ed.querySelector(".cc-mem-error");
    const saveBtn = ed.querySelector(".cc-mem-save");
    descEl.value = mem ? (mem.description || "") : "";
    typeEl.value = mem && MEMORY_TYPES.includes(mem.type) ? mem.type : "project";
    bodyEl.value = mem ? (mem.body || "") : "";
    const updateCount = () => {
      const n = charCount(bodyEl.value);
      countEl.textContent = tr("memory.charCount", { n, max: MEMORY_BODY_MAX });
      countEl.classList.toggle("over", n > MEMORY_BODY_MAX);
    };
    updateCount();
    const markDirty = () => { dirty = true; errEl.textContent = ""; };
    for (const el of [nameEl, descEl, typeEl, bodyEl]) if (el) el.addEventListener("input", markDirty);
    typeEl.addEventListener("change", markDirty);
    bodyEl.addEventListener("input", updateCount);
    ed.querySelector(".cc-mem-cancel").addEventListener("click", closeEditor);
    saveBtn.addEventListener("click", async () => {
      const memName = isNew ? nameEl.value.trim() : mem.name;
      if (isNew) {
        if (!MEMORY_NAME_RE.test(memName)) { errEl.textContent = tr("memory.nameInvalid"); nameEl.focus(); return; }
        if (list.some(m => m.name === memName)) { errEl.textContent = tr("memory.nameTaken", { name: memName }); nameEl.focus(); return; }
      }
      saveBtn.disabled = true;
      try {
        const res = await apiFetch(`${base}/${encodeURIComponent(memName)}`, {
          method: "PUT",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ description: descEl.value.trim(), type: typeEl.value, body: bodyEl.value }),
        });
        const b = await res.json().catch(() => ({}));
        if (!res.ok) { errEl.textContent = b.error || tr("common.error"); return; }
        openName = null;
        dirty = false;
        pending = false;
        onMemoryChanged({ collection });
      } catch (e) {
        errEl.textContent = String(e.message || e);
      } finally {
        saveBtn.disabled = false;
      }
    });
    const delBtn = ed.querySelector(".cc-mem-delete");
    if (delBtn) delBtn.addEventListener("click", async () => {
      _ccModalBusy = true;
      const yes = await uiConfirm({ title: tr("memory.delete"), message: tr("memory.deleteConfirm", { name: mem.name }), confirmText: tr("memory.delete"), danger: true });
      _ccModalBusy = false;
      if (!yes) return;
      try {
        const res = await apiFetch(`${base}/${encodeURIComponent(mem.name)}`, { method: "DELETE" });
        const b = await res.json().catch(() => ({}));
        if (!res.ok) { errEl.textContent = b.error || tr("common.error"); return; }
        openName = null;
        dirty = false;
        pending = false;
        onMemoryChanged({ collection });
      } catch (e) {
        errEl.textContent = String(e.message || e);
      }
    });
    setTimeout(() => (nameEl || descEl).focus(), 0);
  };

  const render = () => {
    if (destroyed) return;
    container.innerHTML = "";
    if (openName === "") {
      const wrap = document.createElement("div");
      wrap.className = "cc-mem-new";
      wrap.innerHTML = editorHTML(true);
      container.appendChild(wrap);
      wireEditor(wrap, null);
    }
    if (!list.length && openName !== "") {
      const empty = document.createElement("div");
      empty.className = "cc-mem-empty";
      empty.textContent = tr("memory.empty");
      container.appendChild(empty);
      return;
    }
    const sortBar = document.createElement("div");
    sortBar.className = "cc-mem-sort";
    for (const [age, key] of [[false, "memory.sortType"], [true, "memory.sortAge"]]) {
      const b = document.createElement("button");
      b.type = "button";
      b.className = "cc-mem-sort-btn" + (byAge === age ? " is-active" : "");
      b.textContent = tr(key);
      b.addEventListener("click", () => { if (byAge !== age) { byAge = age; render(); } });
      sortBar.appendChild(b);
    }
    container.appendChild(sortBar);
    const groups = byAge ? [[null, memoriesByAge(list)]]
      : MEMORY_TYPES.map(type => [type, list.filter(m => m.type === type)]);
    for (const [type, group] of groups) {
      if (!group.length) continue;
      if (type) {
        const head = document.createElement("div");
        head.className = "cc-mem-group";
        head.textContent = memoryTypeLabel(type);
        container.appendChild(head);
      }
      for (const m of group) {
        const row = document.createElement("div");
        row.className = "cc-mem-row";
        const open = openName === m.name;
        row.classList.toggle("is-open", open);
        const btn = document.createElement("button");
        btn.type = "button";
        btn.className = "cc-mem-row-head";
        btn.setAttribute("aria-expanded", open ? "true" : "false");
        btn.innerHTML = `<span class="cc-mem-row-name"></span><span class="cc-mem-row-desc"></span>` +
          `<span class="cc-mem-row-date"></span>`;
        btn.querySelector(".cc-mem-row-name").textContent = (byAge ? memoryTypeLabel(m.type) + " · " : "") + m.name;
        btn.querySelector(".cc-mem-row-desc").textContent = m.description || "";
        const dateEl = btn.querySelector(".cc-mem-row-date");
        dateEl.textContent = memoryDate(memoryLastActivity(m)) + (m.confirmations > 0 ? ` · ↻${m.confirmations}` : "");
        dateEl.setAttribute("data-tip", memoryDatesText(m));
        if (memoryIsStale(m)) row.classList.add("is-stale");
        btn.addEventListener("click", async () => {
          if (!(await confirmDiscard())) return;
          if (open) { closeEditor(); return; }
          openName = m.name;
          dirty = false;
          render();
        });
        row.appendChild(btn);
        if (open) {
          const ed = document.createElement("div");
          ed.innerHTML = editorHTML(false);
          row.appendChild(ed);
          wireEditor(ed, m);
        }
        container.appendChild(row);
      }
    }
  };

  const refresh = async () => {
    if (destroyed) return;
    if (dirty) { pending = true; return; }
    try {
      list = await loadMemories(collection);
    } catch (e) {
      console.error("load memories failed:", e);
      list = [];
    }
    if (dirty) { pending = true; return; }
    // The open memory was deleted elsewhere: close its editor.
    if (openName && !list.some(m => m.name === openName)) openName = null;
    render();
  };

  const view = { collection, refresh };
  memoryListViews.add(view);
  container.innerHTML = `<div class="cc-mem-empty">${escHtml(tr("set.loading"))}</div>`;
  refresh();
  return {
    async add() {
      if (openName === "") return;
      if (!(await confirmDiscard())) return;
      openName = "";
      dirty = false;
      render();
    },
    confirmDiscard,
    destroy() { destroyed = true; memoryListViews.delete(view); },
  };
}

// ── Collection context assistant ────────────────────────────────────────────
// A small Helper-backed chat embedded in the collection context editor that
// helps the user WRITE the instructions. Mirrors the in-Settings assistant (a
// hidden, reusable Helper session; SSE via parseSSE), but its output lands as a
// DRAFT in the editable field (propose-then-commit): the assistant proposes text
// inside a fenced ```instructions block, which the client turns into an "Apply"
// button that fills the textarea. Nothing is written to disk until the user
// reviews it and clicks the dialog's Save.
const CA_SESSION_KEY = "agent_toolkit_collection_assistant";
let caSession = null;   // cached hidden Helper session id
let caFreshOpen = true; // reset the assistant context on the first send per editor open

async function ensureCollectionAsstSession() {
  if (caSession) return caSession;
  const cached = localStorage.getItem(CA_SESSION_KEY);
  if (cached) { caSession = cached; window.__omnisCollectionAsstSessionId = cached; return cached; }
  return await createCollectionAsstSession();
}
async function createCollectionAsstSession() {
  const res = await apiFetch("/api/sessions", {
    method: "POST",
    body: JSON.stringify({ squad: "helper", hidden: true, title: "Collection assistant" }),
  });
  if (!res.ok) throw new Error("could not create collection assistant session");
  const j = await res.json();
  caSession = j.session_id;
  localStorage.setItem(CA_SESSION_KEY, caSession);
  window.__omnisCollectionAsstSessionId = caSession;
  return caSession;
}

// extractCollectionDrafts pulls ```instructions fenced blocks out of the
// assistant's markdown so the client can offer to apply them to the field.
function extractCollectionDrafts(md) {
  const out = {};
  const re = /```(instructions)[ \t]*\r?\n([\s\S]*?)```/g;
  let m;
  while ((m = re.exec(md || "")) !== null) out[m[1]] = m[2].replace(/\s+$/, "");
  return out;
}

// wireCollectionAssistant restructures the context modal into [fields | chat]
// and wires the drafting chat. Its entry point is a floating "Assistant" button
// anchored inside the instructions textarea (so the assistant's purpose reads
// off the field it sits on); "Apply" fills that textarea directly.
function wireCollectionAssistant(overlay, name) {
  const modalEl = overlay.querySelector(".ui-modal");
  const bodyEl = overlay.querySelector(".user-cmd-modal-body");
  const instr = bodyEl.querySelector(".cc-instr");

  // Lay the fields and the chat side by side: [header, split[body, aside], footer].
  const split = document.createElement("div");
  split.className = "cc-split";
  modalEl.insertBefore(split, bodyEl);
  split.appendChild(bodyEl);
  const aside = document.createElement("aside");
  aside.className = "cc-asst";
  aside.hidden = true;
  aside.innerHTML =
    `<div class="cc-asst-head">` +
    `<span class="cc-asst-title">` +
    `<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z"/></svg>` +
    `<span>${escHtml(tr("collections.assistant"))}</span></span>` +
    `<button type="button" class="cc-asst-close" data-tip="${escHtml(tr("common.close"))}" aria-label="${escHtml(tr("common.close"))}">` +
    `<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><line x1="18" y1="6" x2="6" y2="18"/><line x1="6" y1="6" x2="18" y2="18"/></svg>` +
    `</button></div>` +
    `<div class="cc-asst-transcript"></div>` +
    `<div class="cc-asst-status"></div>` +
    `<form class="cc-asst-composer">` +
    `<textarea class="cc-asst-input" rows="2" spellcheck="false" placeholder="${escHtml(tr("collections.asstPlaceholder"))}"></textarea>` +
    `<button type="submit" class="cc-asst-send" data-tip="${escHtml(tr("collections.asstSend"))}" aria-label="${escHtml(tr("collections.asstSend"))}">` +
    `<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><line x1="22" y1="2" x2="11" y2="13"/><polygon points="22 2 15 22 11 13 2 9 22 2"/></svg>` +
    `</button></form>`;
  split.appendChild(aside);

  const transcript = aside.querySelector(".cc-asst-transcript");
  const statusLine = aside.querySelector(".cc-asst-status");
  const input = aside.querySelector(".cc-asst-input");
  const sendBtn = aside.querySelector(".cc-asst-send");
  const form = aside.querySelector(".cc-asst-composer");
  const closeBtn = aside.querySelector(".cc-asst-close");
  const fieldBtns = [];
  let sending = false;
  let greeted = false;

  const scrollBottom = () => { transcript.scrollTop = transcript.scrollHeight; };
  const addUser = (t) => { const el = document.createElement("div"); el.className = "cc-asst-msg cc-asst-user"; el.textContent = t; transcript.appendChild(el); scrollBottom(); };
  const addErr = (t) => { const el = document.createElement("div"); el.className = "cc-asst-msg cc-asst-error"; el.textContent = t; transcript.appendChild(el); scrollBottom(); };
  const addBot = (t) => { const el = document.createElement("div"); el.className = "cc-asst-msg cc-asst-bot"; renderMarkdown(el, t); transcript.appendChild(el); scrollBottom(); return el; };
  const newBubble = () => { const el = document.createElement("div"); el.className = "cc-asst-msg cc-asst-bot"; transcript.appendChild(el); scrollBottom(); return el; };

  const applyBar = (drafts, bubble) => {
    const mkBtn = (labelKey, target, value) => {
      const b = document.createElement("button");
      b.type = "button";
      b.className = "cc-asst-apply-btn";
      b.textContent = tr(labelKey);
      b.addEventListener("click", () => { target.value = value; target.focus(); showToast(tr("collections.applied"), "ok"); });
      return b;
    };
    const bar = document.createElement("div");
    bar.className = "cc-asst-apply";
    if (drafts.instructions != null) bar.appendChild(mkBtn("collections.applyInstructions", instr, drafts.instructions));
    if (bar.children.length) { bubble.appendChild(bar); scrollBottom(); }
  };

  const autoGrowInput = () => { input.style.height = "auto"; input.style.height = Math.min(120, input.scrollHeight) + "px"; };

  const setOpen = (open) => {
    aside.hidden = !open;
    modalEl.classList.toggle("cc-asst-open", open);
    fieldBtns.forEach((b) => b.classList.toggle("active", open));
    if (open) {
      if (!greeted) { greeted = true; addBot(tr("collections.asstGreeting")); }
      setTimeout(() => input.focus(), 0);
    }
  };
  closeBtn.addEventListener("click", () => setOpen(false));

  // A floating "Assistant" button lives inside the field's textarea. Clicking it
  // opens the chat and points its composer PLACEHOLDER at that field — a hint, not
  // pre-filled text (which the user would have to delete before typing) — so the
  // button's purpose is unambiguous from where it sits. The textarea is wrapped so
  // the button anchors to its bottom-right (clear of the label) and scrolls with
  // neither.
  const attachFieldBtn = (ta, starterKey) => {
    if (!ta) return;
    const wrap = document.createElement("div");
    wrap.className = "cc-ta-wrap";
    ta.parentNode.insertBefore(wrap, ta);
    wrap.appendChild(ta);
    const b = document.createElement("button");
    b.type = "button";
    b.className = "cc-field-asst";
    b.setAttribute("data-tip", tr("collections.asstTip"));
    b.innerHTML =
      `<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 3l1.9 5.1L19 10l-5.1 1.9L12 17l-1.9-5.1L5 10z"/><path d="M18 15l.8 2.2L21 18l-2.2.8L18 21l-.8-2.2L15 18l2.2-.8z"/></svg>` +
      `<span>${escHtml(tr("collections.assistant"))}</span>`;
    b.addEventListener("click", () => {
      setOpen(true);
      input.placeholder = tr(starterKey);
      setTimeout(() => input.focus(), 0);
    });
    wrap.appendChild(b);
    fieldBtns.push(b);
  };
  attachFieldBtn(instr, "collections.asstStarterInstr");

  async function send() {
    if (sending) return;
    const text = (input.value || "").trim();
    if (!text) return;
    input.value = ""; autoGrowInput();
    addUser(text);
    sending = true; sendBtn.disabled = true;
    statusLine.textContent = tr("collections.asstThinking");
    const prompt =
      tr("collections.asstPreamble", { name }) + "\n\n" +
      "CURRENT INSTRUCTIONS:\n" + (instr.value.trim() || "(empty)") + "\n\n" +
      "USER REQUEST:\n" + text;
    try {
      let sid = await ensureCollectionAsstSession();
      const post = (s) => apiFetch(`/api/sessions/${s}/messages`, {
        method: "POST",
        body: JSON.stringify({ prompt, reset_context: caFreshOpen }),
      }).catch(() => null);
      let res = await post(sid);
      if (res && res.status === 404) {
        localStorage.removeItem(CA_SESSION_KEY); caSession = null;
        sid = await createCollectionAsstSession(); res = await post(sid);
      }
      caFreshOpen = false;
      if (!res || !res.ok) { addErr(tr("collections.asstError")); return; }
      let bubble = null, acc = "";
      const ensure = () => { if (!bubble) bubble = newBubble(); return bubble; };
      const finalize = () => {
        if (bubble && acc) { renderMarkdown(bubble, acc); applyBar(extractCollectionDrafts(acc), bubble); }
        else if (bubble && !acc) bubble.remove();
        bubble = null; acc = "";
      };
      for await (const { event, data } of parseSSE(res)) {
        switch (event) {
          case "token": ensure(); acc += (data.text || ""); renderMarkdown(bubble, acc); scrollBottom(); statusLine.textContent = tr("collections.asstStreaming"); break;
          case "message": if (!acc) { ensure(); acc = data.text || ""; renderMarkdown(bubble, acc); scrollBottom(); } break;
          case "tool_call": if (!(typeof isRoutingTool === "function" && isRoutingTool(data.name))) statusLine.textContent = tr("collections.asstWorking"); break;
          case "heartbeat": statusLine.textContent = tr("collections.asstThinking"); break;
          case "error": finalize(); addErr(data.message || tr("collections.asstError")); break;
          case "done": finalize(); return;
        }
      }
      finalize();
    } catch (_) {
      addErr(tr("collections.asstError"));
    } finally {
      sending = false; sendBtn.disabled = false; statusLine.textContent = "";
    }
  }

  input.addEventListener("input", autoGrowInput);
  input.addEventListener("keydown", (e) => {
    if (e.key === "Enter" && !e.shiftKey) { e.preventDefault(); send(); }
    else if (e.key === "Escape") { e.stopPropagation(); } // don't close the modal while typing
  });
  form.addEventListener("submit", (e) => { e.preventDefault(); send(); });
}

// buildCollectionLook fills host with the colour swatch grid (including a "no
// colour" chip) and the icon field (a button unfolding the icon picker). nameFn
// gives the collection's name for the picker's suggestions; existing says the
// collection is already saved under that name. compact (the collection editor)
// shows only the selected colour and the icon as two buttons, each opening its
// choices in a popup (lookPopover). Returns the current choices and the
// popup/picker state, so the dialog's Escape can fold it first.
function buildCollectionLook(host, { color = "", icon = "", nameFn = () => "", existing = false, compact = false }) {
  const swatches = [
    `<button type="button" class="collection-swatch collection-swatch-none" data-color="" data-tip="${escHtml(tr("collections.noColor"))}" aria-label="${escHtml(tr("collections.noColor"))}"></button>`,
    ...COLLECTION_COLORS.map((k) =>
      `<button type="button" class="collection-swatch" data-color="${k}" style="--sw: var(--collection-${k})" aria-label="${k}"></button>`),
  ].join("");
  host.insertAdjacentHTML("beforeend", compact ? `
    <div class="collection-color-field">
      <span class="collection-color-label">${escHtml(tr("collections.color"))}</span>
      <button type="button" class="collection-color-btn" aria-haspopup="true" aria-expanded="false" data-tip="${escHtml(tr("collections.colorChoose"))}"><span class="collection-swatch"></span></button>
    </div>
    <div class="collection-icon-field">
      <span class="collection-color-label">${escHtml(tr("collections.icon"))}</span>
      <button type="button" class="collection-icon-btn" aria-haspopup="true" aria-expanded="false"></button>
    </div>` : `
    <div class="collection-color-field">
      <span class="collection-color-label">${escHtml(tr("collections.color"))}</span>
      <div class="collection-swatches">${swatches}</div>
    </div>
    <div class="collection-icon-field">
      <span class="collection-color-label">${escHtml(tr("collections.icon"))}</span>
      <button type="button" class="collection-icon-btn" aria-expanded="false"></button>
      <div class="icon-picker" hidden></div>
    </div>`);
  let selIcon = icon || "";
  let sel = COLLECTION_COLORS.includes(color) ? color : "";
  const iconBtn = host.querySelector(".collection-icon-btn");
  const paintIcon = () => {
    iconBtn.innerHTML = `<span class="collection-icon-preview">${collectionGlyph({ icon: selIcon })}</span><span>${escHtml(selIcon || tr("collections.iconNone"))}</span>`;
    iconBtn.setAttribute("data-tip", tr("collections.iconChoose"));
  };
  paintIcon();

  // The open popup (compact mode): { el, btn }, or null.
  let pop = null;
  const closePop = () => {
    if (!pop) return;
    const { el, btn } = pop;
    pop = null;
    el.remove();
    btn.setAttribute("aria-expanded", "false");
    document.removeEventListener("mousedown", onDocDown, true);
    window.removeEventListener("resize", closePop);
  };
  const onDocDown = (e) => {
    if (pop && !pop.el.contains(e.target) && !pop.btn.contains(e.target)) closePop();
  };
  // openPop shows el in a body-level popup under btn (above when there is no
  // room below), kept inside the viewport.
  const openPop = (btn, el) => {
    closePop();
    el.classList.add("collection-look-pop");
    document.body.appendChild(el);
    pop = { el, btn };
    btn.setAttribute("aria-expanded", "true");
    const r = btn.getBoundingClientRect();
    const w = el.offsetWidth, h = el.offsetHeight;
    const left = Math.max(8, Math.min(r.right - w, window.innerWidth - w - 8));
    const below = r.bottom + 6;
    const top = below + h <= window.innerHeight - 8 ? below : Math.max(8, r.top - 6 - h);
    el.style.left = left + "px";
    el.style.top = top + "px";
    document.addEventListener("mousedown", onDocDown, true);
    window.addEventListener("resize", closePop);
  };

  let picker = null;
  let pickerEl;
  if (compact) {
    pickerEl = document.createElement("div");
    pickerEl.className = "icon-picker";
  } else {
    pickerEl = host.querySelector(".icon-picker");
  }
  const closePicker = () => {
    if (compact) { if (pop && pop.btn === iconBtn) closePop(); return; }
    pickerEl.hidden = true;
    iconBtn.setAttribute("aria-expanded", "false");
  };
  const pickerShown = () => (compact ? !!pop && pop.btn === iconBtn : !pickerEl.hidden);
  iconBtn.addEventListener("click", () => {
    if (pickerShown()) { closePicker(); return; }
    if (compact) openPop(iconBtn, pickerEl);
    else { pickerEl.hidden = false; iconBtn.setAttribute("aria-expanded", "true"); }
    const forName = nameFn();
    if (!picker || picker.forName !== forName) {
      picker = buildIconPicker(pickerEl, {
        current: selIcon,
        existing,
        name: forName,
        onPick: (ic) => { selIcon = ic; paintIcon(); closePicker(); iconBtn.focus(); },
      });
      picker.forName = forName;
    }
    picker.focus();
  });

  let swEls;
  const paint = () => swEls.forEach((el) => el.classList.toggle("selected", el.dataset.color === sel));
  if (compact) {
    const colorBtn = host.querySelector(".collection-color-btn");
    const chip = colorBtn.querySelector(".collection-swatch");
    const paintChip = () => {
      chip.classList.toggle("collection-swatch-none", !sel);
      chip.style.setProperty("--sw", sel ? `var(--collection-${sel})` : "");
      colorBtn.setAttribute("aria-label", sel || tr("collections.noColor"));
    };
    paintChip();
    const grid = document.createElement("div");
    grid.className = "collection-swatches";
    grid.innerHTML = swatches;
    swEls = [...grid.querySelectorAll(".collection-swatch")];
    swEls.forEach((el) => el.addEventListener("click", () => {
      sel = el.dataset.color; paint(); paintChip(); closePop(); colorBtn.focus();
    }));
    colorBtn.addEventListener("click", () => {
      if (pop && pop.btn === colorBtn) { closePop(); return; }
      paint();
      openPop(colorBtn, grid);
    });
  } else {
    swEls = [...host.querySelectorAll(".collection-swatch")];
    swEls.forEach((el) => el.addEventListener("click", () => { sel = el.dataset.color; paint(); }));
  }
  paint();
  return {
    color: () => sel,
    icon: () => selIcon,
    pickerEl,
    pickerOpen: () => (compact ? !!pop : !pickerEl.hidden),
    closePicker: () => {
      if (compact) { const b = pop && pop.btn; closePop(); if (b) b.focus(); return; }
      closePicker(); iconBtn.focus();
    },
    destroy: closePop,
  };
}

// collectionDialog shows a themed modal to create or recolour a collection: an
// optional name field plus the colour and icon fields (buildCollectionLook).
// Resolves { name, color, icon } (color = a palette key or "") or null.
function collectionDialog({ title, name = "", color = "", icon = "", withName = true, confirmText }) {
  return new Promise((resolve) => {
    const overlay = uiModalShell(title);
    const body = overlay.querySelector(".user-cmd-modal-body");
    body.innerHTML = withName
      ? `<label class="user-cmd-field"><span class="user-cmd-field-label">${escHtml(tr("collections.name"))}</span><input type="text" autocomplete="off" spellcheck="false" placeholder="${escHtml(tr("collections.namePlaceholder"))}" /></label>`
      : "";
    const input = body.querySelector("input");
    if (input) input.value = name;
    const look = buildCollectionLook(body, {
      color, icon, existing: !withName,
      nameFn: () => (withName ? (input ? input.value.trim() : "") : name),
    });
    const ok = overlay.querySelector(".ui-modal-ok");
    ok.textContent = confirmText || tr("common.save");
    let done = false;
    const close = (val) => { if (done) return; done = true; overlay.remove(); document.removeEventListener("keydown", onKey, true); resolve(val); };
    const submit = () => {
      const nm = input ? input.value.trim() : name;
      if (withName && !nm) { if (input) input.focus(); return; }
      close({ name: nm, color: look.color(), icon: look.icon() });
    };
    ok.addEventListener("click", submit);
    overlay.querySelector(".ui-modal-cancel").addEventListener("click", () => close(null));
    overlay.querySelector(".ui-modal-close").addEventListener("click", () => close(null));
    overlay.addEventListener("mousedown", (e) => { if (e.target === overlay) close(null); });
    const onKey = (e) => {
      if (e.key === "Escape") {
        e.preventDefault();
        // Escape closes the icon picker first, the dialog only when it is folded.
        if (look.pickerOpen()) look.closePicker(); else close(null);
      }
      // Enter inside the icon picker belongs to it (ask the AI, pick a cell).
      else if (e.key === "Enter" && !look.pickerEl.contains(e.target) && (!input || document.activeElement === input)) { e.preventDefault(); submit(); }
    };
    document.addEventListener("keydown", onKey, true);
    if (input) setTimeout(() => { input.focus(); input.select(); }, 0);
  });
}

// ─── Collection icon picker ───────────────────────────────────────────────────
// Lucide's tags (name → keywords), loaded once when a picker first opens.
let lucideTags = null;
async function loadLucideTags() {
  if (lucideTags) return lucideTags;
  const res = await fetch(new URL("assets/lucide/tags.json", document.baseURI));
  if (!res.ok) throw new Error("tags " + res.status);
  lucideTags = await res.json();
  return lucideTags;
}

const ICON_GRID_CHUNK = 120;
const ICON_FEW_RESULTS = 6;

// buildIconPicker fills host with the picker: a search box, a row of icons the
// model suggests for the collection, then the whole catalogue (or the search
// results) rendered in chunks as the grid scrolls. A short local search offers
// to ask the model (Enter). onPick(name) receives the choice ("" = no icon).
function buildIconPicker(host, { current = "", existing = false, name = "", onPick }) {
  host.innerHTML = `
    <input type="search" class="icon-picker-search" autocomplete="off" spellcheck="false" placeholder="${escHtml(tr("collections.iconSearch"))}" />
    <div class="icon-picker-scroll">
      <div class="icon-picker-row icon-picker-ai" hidden><div class="icon-picker-label"></div><div class="icon-picker-grid"></div></div>
      <div class="icon-picker-row icon-picker-suggested" hidden><div class="icon-picker-label">${escHtml(tr("collections.iconSuggested"))}</div><div class="icon-picker-grid"></div></div>
      <div class="icon-picker-hint" hidden></div>
      <div class="icon-picker-row icon-picker-all"><div class="icon-picker-grid"></div></div>
    </div>`;
  const search = host.querySelector(".icon-picker-search");
  const scroll = host.querySelector(".icon-picker-scroll");
  const sugRow = host.querySelector(".icon-picker-suggested");
  const aiRow = host.querySelector(".icon-picker-ai");
  const hint = host.querySelector(".icon-picker-hint");
  const allGrid = host.querySelector(".icon-picker-all .icon-picker-grid");
  let names = [];        // what the main grid lists (catalogue or search hits)
  let shown = 0;
  let sentinel = null;
  let observer = null;

  const cell = (ic) => {
    const b = document.createElement("button");
    b.type = "button";
    b.className = "icon-picker-cell" + (ic === current ? " selected" : "");
    b.dataset.icon = ic;
    b.setAttribute("data-tip", ic || tr("collections.iconNone"));
    b.setAttribute("aria-label", ic || tr("collections.iconNone"));
    b.innerHTML = ic ? collectionGlyph({ icon: ic }) : ICON_FOLDER;
    b.addEventListener("click", () => onPick(ic));
    return b;
  };
  const fillRow = (row, list) => {
    const grid = row.querySelector(".icon-picker-grid");
    grid.innerHTML = "";
    list.forEach((ic) => grid.appendChild(cell(ic)));
    row.hidden = list.length === 0;
  };
  const more = () => {
    const next = names.slice(shown, shown + ICON_GRID_CHUNK);
    next.forEach((ic) => allGrid.insertBefore(cell(ic), sentinel));
    shown += next.length;
    if (shown >= names.length && observer) observer.disconnect();
  };
  const renderAll = (list, withNone) => {
    if (observer) observer.disconnect();
    allGrid.innerHTML = "";
    if (withNone) allGrid.appendChild(cell(""));
    sentinel = document.createElement("span");
    sentinel.className = "icon-picker-sentinel";
    allGrid.appendChild(sentinel);
    names = list;
    shown = 0;
    more();
    if (shown < names.length) {
      observer = new IntersectionObserver((es) => { if (es.some((e) => e.isIntersecting)) more(); }, { root: scroll });
      observer.observe(sentinel);
    }
  };

  let suggested = [];
  const run = () => {
    const q = search.value.trim();
    aiRow.hidden = true;
    if (!lucideTags) return;
    if (!q) {
      hint.hidden = true;
      sugRow.hidden = suggested.length === 0;
      renderAll(Object.keys(lucideTags).sort(), true);
      return;
    }
    sugRow.hidden = true;
    const hits = IconSearch.searchIcons(lucideTags, q, 2000);
    renderAll(hits, false);
    hint.hidden = hits.length >= ICON_FEW_RESULTS;
    hint.textContent = hits.length ? tr("collections.iconAskAi") : tr("collections.iconNoResult");
  };
  const askAi = async () => {
    const q = search.value.trim();
    if (!q) return;
    hint.textContent = tr("collections.iconAsking");
    try {
      const res = await apiFetch("/api/icon-search", { method: "POST", body: JSON.stringify({ query: q }) });
      const out = res.ok ? await res.json() : { icons: [] };
      if (search.value.trim() !== q) return;
      aiRow.querySelector(".icon-picker-label").textContent = tr("collections.iconSuggestedFor", { query: q });
      fillRow(aiRow, out.icons || []);
      hint.hidden = true;
      if (!(out.icons || []).length) { hint.hidden = false; hint.textContent = tr("collections.iconNoResult"); }
    } catch (e) { console.error(e); hint.hidden = true; }
  };

  let deb = 0;
  search.addEventListener("input", () => { clearTimeout(deb); deb = setTimeout(run, 120); });
  search.addEventListener("keydown", (e) => {
    if (e.key === "Enter") {
      e.preventDefault();
      e.stopPropagation();
      if (!hint.hidden) askAi();
      else host.querySelector(".icon-picker-cell")?.click();
    } else if (e.key === "ArrowDown") {
      e.preventDefault();
      host.querySelector(".icon-picker-row:not([hidden]) .icon-picker-cell")?.focus();
    }
  });
  // Arrow keys move between cells; the row width gives the column count.
  host.addEventListener("keydown", (e) => {
    const cur = e.target.closest?.(".icon-picker-cell");
    if (!cur || !["ArrowLeft", "ArrowRight", "ArrowUp", "ArrowDown"].includes(e.key)) return;
    e.preventDefault();
    const cells = [...host.querySelectorAll(".icon-picker-row:not([hidden]) .icon-picker-cell")];
    const i = cells.indexOf(cur);
    const cols = Math.max(1, Math.round(cur.parentElement.clientWidth / (cur.offsetWidth || 1)));
    const step = { ArrowLeft: -1, ArrowRight: 1, ArrowUp: -cols, ArrowDown: cols }[e.key];
    const j = i + step;
    if (j < 0) { search.focus(); return; }
    cells[Math.min(j, cells.length - 1)]?.focus();
  });

  loadLucideTags().then(run).catch((e) => { console.error(e); hint.hidden = false; hint.textContent = tr("collections.iconLoadFailed"); });

  // Suggestions: one model call per opening (none for a collection with no name yet).
  if (name) {
    sugRow.hidden = false;
    sugRow.classList.add("loading");
    const path = existing ? encodeURIComponent(name) : "_new";
    apiFetch(`/api/collections/${path}/icon-suggestions`, {
      method: "POST",
      body: existing ? "{}" : JSON.stringify({ name }),
    }).then((r) => (r.ok ? r.json() : { icons: [] })).catch(() => ({ icons: [] })).then((out) => {
      suggested = out.icons || [];
      sugRow.classList.remove("loading");
      fillRow(sugRow, suggested);
      if (search.value.trim()) sugRow.hidden = true;
    });
  }
  return { focus: () => setTimeout(() => search.focus(), 0) };
}

async function createCollection() {
  const chosen = await collectionDialog({
    title: tr("collections.newTitle"),
    color: proposeCollectionColor(),
    confirmText: tr("common.create"),
  });
  if (chosen == null) return;
  const trimmed = chosen.name.trim();
  if (!trimmed) return;
  try {
    const res = await apiFetch("/api/collections", {
      method: "POST",
      body: JSON.stringify({ name: trimmed, color: chosen.color || "", icon: chosen.icon || "" }),
    });
    if (!res.ok) {
      const b = await res.json().catch(() => ({}));
      showToast(b.error || tr("collections.createFailed"), "err");
      return;
    }
    await loadCollections();
    groupEl(trimmed)?.scrollIntoView({ block: "nearest" });
  } catch (e) { console.error(e); }
}

// changeCollectionColor recolours an existing collection (a colour-only PATCH).
async function changeCollectionColor(c) {
  const chosen = await collectionDialog({
    title: tr("collections.colorTitle"),
    name: c.name,
    color: c.color || "",
    icon: c.icon || "",
    withName: false,
    confirmText: tr("common.save"),
  });
  if (chosen == null) return;
  try {
    const res = await apiFetch(`/api/collections/${encodeURIComponent(c.name)}`, {
      method: "PATCH",
      body: JSON.stringify({ color: chosen.color || "", icon: chosen.icon || "" }),
    });
    if (!res.ok) {
      const b = await res.json().catch(() => ({}));
      showToast(b.error || tr("collections.colorFailed"), "err");
      return;
    }
    await loadCollections();
  } catch (e) { console.error(e); }
}

async function renameCollection(oldName) {
  const name = await uiPrompt({
    title: tr("collections.renameTitle"),
    label: tr("collections.name"),
    value: oldName,
    confirmText: tr("common.rename"),
  });
  if (name == null) return;
  const trimmed = name.trim();
  if (!trimmed || trimmed === oldName) return;
  try {
    const res = await apiFetch(`/api/collections/${encodeURIComponent(oldName)}`, {
      method: "PATCH",
      body: JSON.stringify({ name: trimmed }),
    });
    if (!res.ok) {
      const b = await res.json().catch(() => ({}));
      showToast(b.error || tr("collections.renameFailed"), "err");
      return;
    }
    renameGroupKey(oldName, trimmed);
    await loadCollections();
    await loadSessions(); // member sessions now carry the new name
  } catch (e) { console.error(e); }
}

async function deleteCollection(name) {
  const ok = await uiConfirm({
    title: tr("collections.deleteTitle"),
    message: tr("collections.deleteMsg", { name }),
    confirmText: tr("common.delete"),
    cancelText: tr("common.cancel"),
    danger: true,
  });
  if (!ok) return;
  try {
    const res = await apiFetch(`/api/collections/${encodeURIComponent(name)}`, { method: "DELETE" });
    if (!res.ok) {
      const b = await res.json().catch(() => ({}));
      showToast(b.error || tr("collections.deleteFailed"), "err");
      return;
    }
    forgetGroupKey(name);
    await loadCollections();
    await loadSessions(); // members fell back to General
  } catch (e) { console.error(e); }
}

// moveSessionToCollection files a session under `target` (GENERAL_COLLECTION ⇒
// clear). Optimistically nothing — we just POST and refresh both lists.
async function moveSessionToCollection(sessionId, target) {
  const collection = target.toLowerCase() === GENERAL_COLLECTION.toLowerCase() ? "" : target;
  const from = groupOf(sessionId);
  try {
    const res = await apiFetch(`/api/sessions/${encodeURIComponent(sessionId)}/collection`, {
      method: "POST",
      body: JSON.stringify({ collection }),
    });
    if (!res.ok) {
      const b = await res.json().catch(() => ({}));
      showToast(b.error || tr("collections.moveFailed"), "err");
      return;
    }
    dropRevealedRow(sessionId);
    refreshGroups([from, target]); // counts are refreshed with them
  } catch (e) { console.error(e); }
}

// ─── Tree controls (search / sort / bulk select) ──────────────────────────────

let selectScope = null;   // collection whose rows "Select all" ticks
let preSearchLoaded = null; // lowercased group → rows loaded before searching
let treeSearchSeq = 0;    // drops a slower, superseded search response

// ── Search ──
// setTreeSearch shows every collection's matches for `query` under their group
// headers (groups without a hit hidden) and — with an empty query — leaves
// search mode and restores the regular tree (open states come from storage,
// which search never touches).
async function setTreeSearch(query) {
  const q = String(query || "").trim();
  if (q === sessionSearch.trim()) return;
  // Entering search: remember how far each group was paged ("Show more"), so
  // closing search brings back the same rows rather than page 1.
  if (q && !sessionSearch.trim()) {
    preSearchLoaded = new Map([...groupViews.entries()].map(([k, v]) => [k, v.loaded]));
  }
  sessionSearch = q;
  if (q && selectMode) exitSelectMode();
  els.tree.classList.toggle("searching", !!q);
  updatePinnedSection(); // search shows pinned sessions in their collections
  if (!q) {
    els.treeSearchEmpty.hidden = true;
    const saved = preSearchLoaded || new Map();
    preSearchLoaded = null;
    for (const g of els.tree.querySelectorAll(":scope > li.collection-group")) {
      g.classList.remove("search-hit");
      const name = g.dataset.name;
      const loaded = saved.get(g.dataset.key) || 0;
      if (isGroupOpen(name) && loaded > 0) {
        // reloadGroupPrefix re-fetches max(initial, loaded) rows in one request.
        const v = groupView(name);
        v.loaded = loaded; v.exhausted = false;
        reloadGroupPrefix(name);
      } else {
        resetGroup(name);
      }
    }
    return;
  }
  await runTreeSearch();
}

// runTreeSearch fetches the current query's matches across all collections (one
// collection-less request) and renders them into their groups.
async function runTreeSearch() {
  const mySeq = ++treeSearchSeq;
  // Invalidate in-flight page loads: their rows must not land in a search view.
  for (const v of groupViews.values()) { v.seq++; v.loading = false; v.loaded = 0; v.total = 0; v.exhausted = false; }
  let rows = [];
  try {
    const res = await apiFetch(sessionsQuery(false, 0, 50), { cache: "no-store" });
    rows = (await res.json()).sessions || [];
  } catch (e) { console.error("runTreeSearch:", e); }
  if (mySeq !== treeSearchSeq || !sessionSearch) return;
  const byGroup = new Map();
  const known = knownUserCollections();
  for (const s of rows) {
    rememberSessionMeta(s);
    const k = effectiveCollection(s, known).toLowerCase();
    if (!byGroup.has(k)) byGroup.set(k, []);
    byGroup.get(k).push(s);
  }
  for (const g of els.tree.querySelectorAll(":scope > li.collection-group")) {
    const hits = byGroup.get(g.dataset.key) || [];
    const ul = g.querySelector(".collection-sessions");
    ul.innerHTML = "";
    for (const s of hits) ul.appendChild(buildSessionRow(s, { archived: false }));
    nestForkRows(ul);
    g.classList.toggle("search-hit", hits.length > 0);
  }
  els.treeSearchEmpty.hidden = rows.length > 0;
  syncPanesAfterRender();
}

function openTreeSearch() {
  if (selectMode) exitSelectMode();
  els.sidebarSearchBtn.hidden = true;
  els.sidebarSearchRow.hidden = false;
  els.sidebarSearchInput.focus();
}
function closeTreeSearch() {
  els.sidebarSearchInput.value = "";
  els.sidebarSearchRow.hidden = true;
  els.sidebarSearchBtn.hidden = false;
  setTreeSearch("");
}

// ── Collections menu (sidebar action) ──
// openCollectionsMenu is the sidebar's "Collections" entry: New collection,
// Manage collections (dialog), and the session sort as a submenu whose active
// ordering carries a ✓.
function openCollectionsMenu(ev) {
  const opt = (key, label) => [label, () => setSessionSort(key), { checked: sessionSort === key }];
  // Anchor the menu under the button (not at the pointer), like a dropdown.
  const r = ev.currentTarget.getBoundingClientRect();
  const at = { clientX: r.left + 8, clientY: r.bottom + 2, preventDefault() { ev.preventDefault(); }, stopPropagation() { ev.stopPropagation(); } };
  showFolderCtxMenu(at, [
    [tr("collections.new"), () => createCollection(), { icon: ICON_PLUS_SMALL }],
    [tr("collections.manage"), () => openManageCollections(), { icon: ICON_FOLDER }],
    SEP,
    [tr("sessionbar.sortBy"), null, { icon: ICON_SORT, submenu: [
      opt("recent", tr("sessionbar.sortRecent")),
      opt("created", tr("sessionbar.sortCreated")),
      opt("az", tr("sessionbar.sortAz")),
    ] }],
  ]);
}

const ICON_SORT = `<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3 6h12M3 12h9M3 18h6"/><path d="M17 8l3-3 3 3M20 5v14"/></svg>`;

// manageCollectionsRefresh repaints the Manage collections dialog while it is
// open (renderCollections calls it after every collection-list reload).
let manageCollectionsRefresh = null;

// openManageCollections lists every collection (General first) with its colour,
// chat count and actions: edit context (General: memory), rename, colour,
// delete; plus New collection. Each action reuses the tree's own dialogs, which
// reload the list, so the dialog repaints through manageCollectionsRefresh.
function openManageCollections() {
  if (manageCollectionsRefresh) return;
  const overlay = uiModalShell(tr("collections.manageTitle"));
  overlay.querySelector(".ui-modal").classList.add("collections-manage-modal");
  const body = overlay.querySelector(".user-cmd-modal-body");
  body.innerHTML = `<ul class="collections-manage-list"></ul>`;
  const list = body.querySelector(".collections-manage-list");
  const cancel = overlay.querySelector(".ui-modal-cancel");
  cancel.textContent = tr("collections.new");
  cancel.classList.add("collections-manage-new");
  const ok = overlay.querySelector(".ui-modal-ok");
  ok.textContent = tr("common.close");

  const iconBtn = (icon, tip, fn) => {
    const b = document.createElement("button");
    b.type = "button";
    b.className = "collections-manage-btn";
    b.innerHTML = icon;
    b.setAttribute("data-tip", tip);
    b.setAttribute("aria-label", tip);
    b.addEventListener("click", fn);
    return b;
  };
  const paint = () => {
    list.innerHTML = "";
    for (const c of collectionsData) {
      const li = document.createElement("li");
      li.className = "collections-manage-row";
      const accent = c.general ? "" : collectionAccentVar(c.color);
      if (accent) li.style.setProperty("--col-accent", accent);
      li.innerHTML = `<span class="collections-manage-glyph${c.color ? " tinted" : ""}" aria-hidden="true">${collectionGlyph(c)}</span>` +
        `<span class="collections-manage-name"></span><span class="collections-manage-count"></span><span class="collections-manage-actions"></span>`;
      li.querySelector(".collections-manage-name").textContent = collectionLabel(c.name);
      li.querySelector(".collections-manage-count").textContent = trN("collections.chatCount", c.active ?? c.count ?? 0);
      const acts = li.querySelector(".collections-manage-actions");
      if (c.general) {
        acts.append(iconBtn(ICON_FOLDER, tr("collections.memoryMenu"), () => openCollectionMemory(GENERAL_COLLECTION)));
      } else {
        acts.append(
          iconBtn(ICON_FOLDER, tr("collections.edit"), () => editCollectionContext(c)),
          iconBtn(ICON_RENAME, tr("common.rename"), () => renameCollection(c.name)),
          iconBtn(ICON_SWATCH, tr("collections.changeIconColor"), () => changeCollectionColor(c)),
          iconBtn(ICON_ARCHIVE, tr("archive.archiveMenu"), () => archiveCollection(c)),
          iconBtn(ICON_DELETE, tr("common.delete"), () => deleteCollection(c.name)),
        );
        acts.lastChild.classList.add("danger");
      }
      list.appendChild(li);
    }
  };
  const close = () => {
    if (manageCollectionsRefresh !== paint) return;
    manageCollectionsRefresh = null;
    overlay.remove();
    document.removeEventListener("keydown", onKey, true);
  };
  // Escape closes the dialog unless another dialog opened over it.
  const onKey = (e) => {
    if (e.key !== "Escape") return;
    const overlays = document.querySelectorAll(".ui-modal-overlay");
    if (overlays[overlays.length - 1] !== overlay) return;
    e.preventDefault();
    close();
  };
  manageCollectionsRefresh = paint;
  cancel.addEventListener("click", () => createCollection());
  ok.addEventListener("click", close);
  overlay.querySelector(".ui-modal-close").addEventListener("click", close);
  overlay.addEventListener("mousedown", (e) => { if (e.target === overlay) close(); });
  document.addEventListener("keydown", onKey, true);
  paint();
  loadCollections(); // fresh counts
}
// setSessionSort applies the order inside every group (sorting is server-side,
// so each open group refetches its first page; the Archived panel stays in
// recent order).
function setSessionSort(key) {
  if (sessionSort === key) return;
  sessionSort = key;
  localStorage.setItem(SESSION_SORT_KEY, key);
  if (sessionSearch) { runTreeSearch(); return; }
  for (const c of collectionsData) resetGroup(c.name);
}

// ── Bulk select ──
// enterSelectMode shows a checkbox on every session row of the tree and the
// selection bar; "Select all" then ticks the rows of the `scopeName` group.
function enterSelectMode(scopeName) {
  if (sessionSearch) return; // search and select are mutually exclusive
  selectMode = true;
  selectScope = scopeName;
  selectedSessions.clear();
  els.sidebar.classList.add("selecting");
  els.treeSelectBar.hidden = false;
  for (const li of sessionRows()) { li.classList.remove("row-selected"); li.draggable = false; }
  updateSelectBar();
}
function exitSelectMode() {
  if (!selectMode) return;
  selectMode = false;
  selectScope = null;
  selectedSessions.clear();
  els.sidebar.classList.remove("selecting");
  els.treeSelectBar.hidden = true;
  for (const li of sessionRows()) { li.classList.remove("row-selected"); li.draggable = true; }
}

// scopeRowIds lists the loaded row ids of the group selection was entered from.
function scopeRowIds() {
  const ul = selectScope ? groupList(selectScope) : null;
  return ul ? [...ul.querySelectorAll("li[data-id]")].map((li) => li.dataset.id) : [];
}

// updateSelectBar refreshes the "n selected" label + the Select-all lit state.
function updateSelectBar() {
  if (!selectMode) return;
  els.treeSelectCount.textContent = trN("sessionbar.selected", selectedSessions.size, { count: selectedSessions.size });
  const ids = scopeRowIds();
  els.treeSelectAllBtn.classList.toggle("is-active", ids.length > 0 && ids.every((id) => selectedSessions.has(id)));
}

// toggleSessionSelect ticks/unticks one row while selecting.
function toggleSessionSelect(id, li) {
  if (selectedSessions.has(id)) selectedSessions.delete(id);
  else selectedSessions.add(id);
  li.classList.toggle("row-selected", selectedSessions.has(id));
  updateSelectBar();
}

// toggleSelectAll ticks the scope group's loaded rows, or clears them when they
// are all ticked already.
function toggleSelectAll() {
  const ids = scopeRowIds();
  const allSel = ids.length > 0 && ids.every((id) => selectedSessions.has(id));
  for (const id of ids) {
    if (allSel) selectedSessions.delete(id);
    else selectedSessions.add(id);
  }
  for (const li of sessionRows()) {
    li.classList.toggle("row-selected", selectedSessions.has(li.dataset.id));
  }
  updateSelectBar();
}

// openBatchMenu offers the batch actions for the ticked sessions: move to a
// collection, archive, delete. A no-op when nothing is selected.
function openBatchMenu(ev) {
  if (selectedSessions.size === 0) { showToast(tr("sessionbar.noneSelected"), "err"); return; }
  const targets = [GENERAL_COLLECTION, ...collectionsData.filter((c) => !c.general).map((c) => c.name)];
  const sub = targets.map((name) => [collectionLabel(name), () => batchMove(name), { icon: collectionGlyphByName(name) }]);
  const items = [[tr("collections.moveTo"), null, { icon: ICON_FOLDER, submenu: sub }]];
  items.push(SEP);
  items.push([tr("menu.archive"), () => batchArchive(), { icon: ICON_ARCHIVE }]);
  items.push([tr("menu.delete"), () => batchDelete(), { icon: ICON_DELETE }]);
  showFolderCtxMenu(ev, items);
}

// runBatch applies fn to every selected id, then leaves select mode and
// refreshes. ids are snapshotted first so the set can be cleared safely.
async function runBatch(fn) {
  const ids = [...selectedSessions];
  await Promise.all(ids.map((id) => fn(id).catch((e) => console.error("batch:", id, e))));
  // Every batch action (move / archive / delete) takes the session out of the
  // group it may be pinned in.
  for (const id of ids) dropRevealedRow(id);
  exitSelectMode();
  await loadSessions();
}
function batchMove(target) {
  const collection = target.toLowerCase() === GENERAL_COLLECTION.toLowerCase() ? "" : target;
  return runBatch((id) =>
    apiFetch(`/api/sessions/${encodeURIComponent(id)}/collection`, { method: "POST", body: JSON.stringify({ collection }) }));
}
function batchArchive() {
  return runBatch((id) => apiFetch(`/api/sessions/${encodeURIComponent(id)}/archive`, { method: "POST" }));
}
async function batchDelete() {
  const n = selectedSessions.size;
  const ok = await uiConfirm({
    title: tr("sessionbar.batchDeleteTitle"),
    message: trN("sessionbar.batchDeleteMsg", n, { count: n }),
    confirmText: tr("common.delete"),
    cancelText: tr("common.cancel"),
    danger: true,
  });
  if (!ok) return;
  const ids = [...selectedSessions];
  await runBatch((id) => apiFetch(`/api/sessions/${encodeURIComponent(id)}`, { method: "DELETE" }));
  for (const id of ids) forgetSession(id);
}

// wireTreeControls attaches the sidebar's search / import / sort / select
// listeners once at boot.
function wireTreeControls() {
  const on = (el, ev, fn, opts) => { if (el) el.addEventListener(ev, fn, opts); };
  on(els.sidebarImportBtn, "click", () => importSessionPrompt());
  on(els.sidebarSearchBtn, "click", () => {
    // From the icon rail, expand first so the search field has room.
    if (els.sidebar.classList.contains("collapsed")) expandSidebar();
    openTreeSearch();
  });
  on(document.getElementById("sidebar-search-close"), "click", () => closeTreeSearch());
  if (els.sidebarSearchInput) {
    // Search is server-side (q=), so debounce so we don't fire a request per
    // keystroke.
    let searchDebounce = null;
    els.sidebarSearchInput.addEventListener("input", () => {
      const val = els.sidebarSearchInput.value;
      clearTimeout(searchDebounce);
      searchDebounce = setTimeout(() => setTreeSearch(val), 150);
    });
    els.sidebarSearchInput.addEventListener("keydown", (e) => { if (e.key === "Escape") closeTreeSearch(); });
  }
  on(els.collectionsBtn, "click", (e) => openCollectionsMenu(e));
  // Shadow under the sidebar's top part while the tree is scrolled.
  const treeShadow = document.getElementById("tree-shadow");
  on(els.tree, "scroll", () => treeShadow?.classList.toggle("is-scrolled", els.tree.scrollTop > 0), { passive: true });
  on(els.treeSelectAllBtn, "click", () => toggleSelectAll());
  on(els.treeBatchBtn, "click", (e) => openBatchMenu(e));
  on(document.getElementById("tree-select-cancel"), "click", () => exitSelectMode());
}

// closeTabEverywhere removes `id` as a tab from every pane that holds it.
// Used when a session is deleted or archived. Snapshots the pane list first
// since closeTab may close a pane (mutating `panels`).
function closeTabEverywhere(id) {
  for (const p of panelsWithTab(id)) closeTab(p, id);
}

// forgetSession drops all client-side state for a session and closes any tab
// holding it. Shared by the local delete flow and the remote "session_deleted"
// push (another browser deleted the session).
function forgetSession(id) {
  if (previewCtxs.delete(id) && id === previewContext()) syncFileDock();
  disposeSessionTerminals(id);
  unsubscribeSessionEvents(id);
  dropRevealedRow(id);
  sessionMeta.delete(id);
  sessionPermMode.delete(id);
  sessionTurnCounts.delete(id);
  if (sessionContainers.has(id)) teardownAppCardsIn(sessionContainers.get(id), "deleted", true);
  for (const k of [...appConsents]) { try { if (JSON.parse(k)[0] === id) appConsents.delete(k); } catch (_) {} }
  sessionContainers.delete(id);
  sessionCtxUsage.delete(id);
  sessionTokenAccum.delete(id);
  sessionAgentTokens.delete(id);
  sessionTodos.delete(id);
  sessionTodoBlock.delete(id);
  sessionGoals.delete(id);
  sessionSkills.delete(id);
  subtleAsks.delete(id);
  sessionNotifiedAt.delete(id);
  remoteBusy.delete(id);
  remoteBusyBubble.delete(id);
  composerDrafts.delete(id);
  sessionSuggestion.delete(id);
  suggestSeq.delete(id);
  // Remove any pending ask_user widgets belonging to this session from every
  // pane's slot, plus the queued/ pending maps.
  for (const p of panels) {
    const slot = p.els.askSlot;
    if (!slot) continue;
    for (const row of [...slot.children]) {
      if (row.getAttribute("data-session-id") === id) row.remove();
    }
  }
  for (const [qid, entry] of pendingAskWidgets) {
    if (entry.sessionId === id) pendingAskWidgets.delete(qid);
  }
  askWizards.delete(id);
  queuedAskWidgets.delete(id);
  // Close the session's tab in every pane that held it.
  closeTabEverywhere(id);
}

async function deleteSession(id, li) {
  const group = groupOf(id);
  const wasArchived = archivedSessions.has(id);
  try {
    await apiFetch(`/api/sessions/${id}`, { method: "DELETE" });
    forgetSession(id);
    li.remove();
    refreshSidebarActive();
    saveLayout();
    // Reconcile against the server: removing the <li> directly gives instant
    // feedback, but a group reload still in flight from an earlier create/
    // delete burst could re-render and resurrect the deleted row. Issuing the
    // latest load (seq-guarded) makes the sidebar authoritative.
    refreshGroups([group], { archived: wasArchived });
  } catch (e) {
    console.error("failed to delete session:", e);
  }
}

// archiveSession sets a session aside (read-only). Its history stays viewable
// from the Archived sessions dialog; the server detaches it from its agent
// generation.
async function archiveSession(id) {
  try {
    await apiFetch(`/api/sessions/${id}/archive`, { method: "POST" });
    setAsideArchivedSession(id);
    await loadSessions();
    saveLayout();
  } catch (e) {
    console.error("failed to archive session:", e);
  }
}

// setAsideArchivedSession updates the client for a session the server just
// archived: no more push events, its terminals gone, and its tab closed in
// every pane — an archived session is set aside, so it shouldn't stay open.
// Its DOM stays cached in sessionContainers, so opening it from the Archive
// dialog re-mounts the read-only history.
function setAsideArchivedSession(id) {
  unsubscribeSessionEvents(id);
  const meta = sessionMeta.get(id);
  if (meta) meta.archived = true;
  archivedSessions.add(id);
  dropRevealedRow(id);
  disposeSessionTerminals(id);
  closeTabEverywhere(id);
}

// reviveRestoredSession makes a session the server just unarchived live again
// in any tab still showing it (push events, composer re-enabled).
function reviveRestoredSession(id) {
  const meta = sessionMeta.get(id);
  if (meta) meta.archived = false;
  archivedSessions.delete(id);
  if (panelsWithTab(id).length) {
    subscribeSessionEvents(id);
    applySessionUI(id);
  }
}

// unarchiveSession restores an archived session to active and re-enables chat.
// When its collection is archived the user chooses: restore the collection
// too, or file the session under General. Resolves true when it worked, false
// on an error, null when the user dismissed that choice.
async function unarchiveSession(id, collectionAction) {
  try {
    const opts = { method: "POST" };
    if (collectionAction) opts.body = JSON.stringify({ collection_action: collectionAction });
    const res = await apiFetch(`/api/sessions/${id}/unarchive`, opts);
    if (res.status === 409 && !collectionAction) {
      const b = await res.json().catch(() => ({}));
      if (b.collection_status === "archived") {
        const action = await askCollectionAction(b.collection || "");
        if (!action) return null;
        return unarchiveSession(id, action);
      }
      throw new Error(b.error || "HTTP 409");
    }
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    const meta = await res.json().catch(() => ({}));
    if (meta.moved_to_general) showToast(tr("archive.movedToGeneral"));
    await loadSessions();
    if (archiveDialog && collectionAction === "restore") archiveDialog.refresh();
    reviveRestoredSession(id);
    return true;
  } catch (e) {
    console.error("failed to unarchive session:", e);
    return false;
  }
}

// askCollectionAction asks what to do with a restored session whose collection
// is archived: "restore" the collection too (confirm), or "general" (the other
// button). Closing the dialog resolves null: nothing is restored.
function askCollectionAction(name) {
  return new Promise((resolve) => {
    const overlay = uiModalShell(tr("archive.collectionArchivedTitle"));
    overlay.querySelector(".user-cmd-modal-body").innerHTML = `<div class="ui-modal-message"></div>`;
    overlay.querySelector(".ui-modal-message").textContent = tr("archive.restoreCollectionToo", { name });
    const ok = overlay.querySelector(".ui-modal-ok");
    ok.textContent = tr("archive.restoreCollection");
    const general = overlay.querySelector(".ui-modal-cancel");
    general.textContent = tr("archive.moveToGeneral");
    let done = false;
    const close = (val) => { if (done) return; done = true; overlay.remove(); document.removeEventListener("keydown", onKey, true); resolve(val); };
    ok.addEventListener("click", () => close("restore"));
    general.addEventListener("click", () => close("general"));
    overlay.querySelector(".ui-modal-close").addEventListener("click", () => close(null));
    overlay.addEventListener("mousedown", (e) => { if (e.target === overlay) close(null); });
    const onKey = (e) => {
      if (e.key === "Escape") { e.preventDefault(); close(null); }
      else if (e.key === "Enter") { e.preventDefault(); close("restore"); }
    };
    document.addEventListener("keydown", onKey, true);
    setTimeout(() => ok.focus(), 0);
  });
}

function startRename(li, id, currentTitle) {
  const nameEl = li.querySelector(".session-name");
  const input = document.createElement("input");
  input.type = "text";
  input.className = "session-rename-input";
  input.value = currentTitle;
  input.placeholder = tr("app.session.namePlaceholder");

  nameEl.replaceWith(input);
  input.focus();
  input.select();

  async function commit() {
    const title = input.value.trim();
    try {
      await apiFetch(`/api/sessions/${id}`, {
        method: "PATCH",
        body: JSON.stringify({ title }),
      });
    } catch (e) {
      console.error("failed to rename session:", e);
    }
    refreshSessionsFor(id);
  }

  input.addEventListener("keydown", (e) => {
    if (e.key === "Enter") { e.preventDefault(); commit(); }
    if (e.key === "Escape") { refreshSessionsFor(id); }
  });
  input.addEventListener("blur", commit);
}

// selectSession is the sidebar-click entry point. If a pane already shows the
// session, just focus that pane; otherwise bind it into the focused pane.
async function selectSession(id) {
  if (window.Settings && window.Settings.isOpen()) window.Settings.close();
  // On a phone the drawer covers the chat it just opened — get out of the way.
  // Done up front so it applies to both exit paths below.
  closeNav();
  // Already open as a tab somewhere → focus that pane and surface the tab.
  const existing = panelsWithTab(id)[0];
  if (existing) { setFocusedPanel(existing.id); await activateTab(existing, id); return; }
  // Otherwise open it as a new tab in the focused pane.
  let panel = fp();
  if (!panel) panel = createPanel(null), rebuildChatDOM(), setFocusedPanel(panel.id);
  await bindSessionToPanel(panel, id);
}

// bindSessionToPanel opens `id` as a tab in `panel` and makes it active. If the
// pane's active tab is a pending draft, the session replaces that draft slot
// in place (rather than appending a third tab); otherwise it's appended.
async function bindSessionToPanel(panel, id) {
  if (!panel.tabs.includes(id)) {
    const ai = panel.tabs.indexOf(panel.activeTab);
    if (isDraft(panel.activeTab) && ai !== -1) panel.tabs[ai] = id;
    else panel.tabs.push(id);
  }
  await activateTab(panel, id);
}

// closeTab removes `key` (a session or draft tab) from a pane's tab strip. When
// the active tab closes the neighbour is activated; closing the last tab closes
// the pane (or, for the sole pane, leaves a fresh empty "New Chat" draft).
function closeTab(panel, key) {
  const idx = panel.tabs.indexOf(key);
  if (idx === -1) return;
  const editor = isEditorTab(key);
  if (editor) {
    const abs = editorPathOf(key);
    if (editorDirty.get(abs) && !confirm(`Discard unsaved changes to ${baseName(abs)}?`)) return;
  }
  const wasActive = panel.activeTab === key;
  panel.tabs.splice(idx, 1);
  if (isDraft(key)) { draftDirs.delete(key); draftPermModes.delete(key); }
  // Editor tabs live in at most one pane; free the model once it's gone.
  if (editor && panelsWithTab(key).length === 0) disposeEditor(editorPathOf(key));
  // Session-only cleanup (push subscription); editor keys have none.
  const releaseIfSession = () => { if (!editor) releaseSessionIfUnviewed(key); };

  if (!panel.tabs.length) {
    if (panels.length > 1) {
      closePanel(panel);            // drops the pane; releases its (now empty) tabs
      releaseIfSession();
      refreshSidebarActive();
      return;
    }
    // Sole pane: never leave it tab-less — open a fresh "New Chat" draft.
    if (focusedPanelId === panel.id) activeSessionId = null;
    newDraftTab(panel);
    releaseIfSession();
    refreshSidebarActive();
    return;
  }

  if (wasActive) {
    const nextKey = panel.tabs[Math.min(idx, panel.tabs.length - 1)];
    activateTab(panel, nextKey);    // re-renders tabs + saveLayout
  } else {
    renderPaneTabs(panel);
    saveLayout();
  }
  releaseIfSession();
  refreshSidebarActive();
}

// requeueHiddenWizards pulls any ask-user wizard belonging to a now-hidden tab
// out of the pane's shared #ask-user-slot and back into its queue (requeuing
// every still-unanswered question), then tears the wizard down so re-selecting
// the tab rebuilds a fresh one from the queue. `activeId` is the session that
// stays visible; pass null for draft/editor tabs (they own no session,
// so every wizard in the slot is hidden) — otherwise a leftover card covers the
// new tab's picker/composer.
function requeueHiddenWizards(panel, activeId) {
  const slot = panel.els.askSlot;
  if (!slot) return;
  for (const row of [...slot.children]) {
    const sid = row.getAttribute("data-session-id");
    if (!sid || sid === activeId) continue;
    if (!row._askWizard) continue;
    const wiz = row._askWizard;
    const list = queuedAskWidgets.get(sid) || [];
    for (const step of wiz.steps) {
      if (step.resolved) continue;
      const qs = step.type === "group" ? step.questions : [step.q];
      for (const q of qs) {
        if (!list.some(x => x.question_id === q.question_id)) list.push(q);
      }
    }
    queuedAskWidgets.set(sid, list);
    askWizards.delete(sid);
    row.remove();
  }
}

// activateTab makes `key` the visible tab of `panel` (key must already be in
// panel.tabs). A draft key shows the start picker with no session; a session key
// mounts its transcript, loads history if needed, subscribes to push events, and
// flushes any queued ask-user widgets.
async function activateTab(panel, key) {
  // Snapshot the outgoing tab's composer before we swap the shared textarea, so
  // a half-typed message returns when that tab is reselected.
  if (panel.activeTab !== key) saveComposerDraft(panel);

  // Editor tab — show the Monaco editor for a file, no chat session is active.
  if (isEditorTab(key)) {
    panel.activeTab = key;
    panel.sessionId = null;
    panel.root.classList.add("editing");
    hidePanePicker(panel);
    hideReplyNav(panel);
    mountInPanel(panel, null);
    clearPinnedPrompt(panel);
    setFocusedPanel(panel.id);
    renderPaneTabs(panel);
    saveLayout();
    mountEditor(panel, editorPathOf(key));
    return;
  }

  panel.root.classList.remove("editing");

  // Draft tab — show the picker, no session is active. The shared ask-user slot
  // is still visible here (unlike editor tabs, which CSS hides), so
  // requeue any prior session's wizard or its card would cover the picker.
  if (isDraft(key)) {
    panel.activeTab = key;
    panel.sessionId = null;
    hideReplyNav(panel);
    requeueHiddenWizards(panel, null);
    mountInPanel(panel, null);
    clearPinnedPrompt(panel);
    restoreComposerDraft(panel, key);
    // The composer stays visible on a draft: drop the previous tab's
    // suggestion from its placeholder (a draft has no session, so none).
    applyComposerPlaceholder(panel);
    setFocusedPanel(panel.id);
    renderPaneTabs(panel);
    showPanePicker(panel);
    saveLayout();
    return;
  }

  const id = key;
  if (panel.sessionId === id && panel.activeTab === id) {
    setFocusedPanel(panel.id);
    renderPaneTabs(panel);
    mountInPanel(panel, id);
    return;
  }

  panel.activeTab = id;
  panel.sessionId = id;
  hidePanePicker(panel);
  setFocusedPanel(panel.id); // updates activeSessionId + sidebar highlight
  clearPinnedPrompt(panel);
  renderPaneTabs(panel);
  if (AgentDebug.enabled) { AgentDebug.activeSession = id; AgentDebug._paint(); }

  applySessionUI(id);
  renderAttachmentsUI(id);
  restoreComposerDraft(panel, id);
  applyComposerPlaceholder(panel);
  fetchSuggestion(id);

  // Seed ring/popup with server-side estimates for sessions that have no
  // real-time SSE data yet (cold load or page refresh).
  if (!sessionCtxUsage.has(id)) fetchUsageEstimate(id);

  subscribeSessionEvents(id);

  // The ask-user slot is shared by the pane's tabs. Pull any widget belonging
  // to a now-hidden tab out of the slot and back into its queue, so it reappears
  // when that tab is reselected — then flush the active tab's queued widgets.
  requeueHiddenWizards(panel, id);
  const queued = queuedAskWidgets.get(id);
  if (queued) { queuedAskWidgets.delete(id); for (const q of queued) renderAskUserWidget(id, q); }

  saveLayout();

  const container = getContainer(id);

  // If the container already has content it's a live stream or a previously
  // viewed session — show it and pull any background turns that arrived since.
  if (container.childNodes.length > 0) {
    mountInPanel(panel, id);
    scrollBottom(panel, true);
    scheduleReplyNav(panel);
    await appendNewPushTurns(id);
    await syncLiveTurn(id);
    return;
  }

  mountInPanel(panel, id);

  try {
    const res = await apiFetch(`/api/sessions/${id}/messages`);
    if (!res.ok) return;
    const data = await res.json();
    const turns = data.turns || [];
    sessionTurnCounts.set(id, turns.length);
    if (turns.length === 0) {
      const row = document.createElement("div");
      row.className = "msg-row no-messages-placeholder";
      const b = document.createElement("div");
      b.className = "bubble-assistant";
      b.style.opacity = ".4";
      b.style.fontStyle = "italic";
      b.textContent = tr("app.session.noMessages");
      row.appendChild(b);
      container.appendChild(row);
      return;
    }
    for (let i = 0; i < turns.length; i++) renderHistoryTurn(turns[i], container, i);
    scrollBottom(panel, true);
    scheduleReplyNav(panel);
  } catch (e) {
    console.error("failed to load session history:", e);
  }
  await syncLiveTurn(id);
}

// syncLiveTurn re-attaches the UI to a turn that is ALREADY running when we open
// a session.
//
// A turn is persisted only when it completes, so mid-flight it is in no history
// this tab can load — and `turn_started` only reaches browsers that were already
// connected when the turn began. Without this, reopening a session mid-turn (or
// simply reloading the page) showed an idle composer with the user's question
// gone, while the agent was in fact still working: the exact failure that made a
// 39-minute research turn look like it had been lost.
//
// It hooks into the same `remoteBusy` rail that background/spawned turns use, so
// the question, the spinner and the Steer button all come for free, and the
// completing `chat_reply` renders the answer from history.
//
// Deliberately not a full re-attach to the token stream: the streaming renderer
// is bound to the send path's local state. Tokens already produced are not
// replayed — the user sees the question and a working state, then the finished
// answer. Live token replay on re-attach would need that renderer hoisted out.
async function syncLiveTurn(id) {
  if (!id) return;
  // This tab is streaming the turn itself, or is already watching it.
  if (sessionSending.has(id) || remoteBusy.has(id)) return;
  try {
    const res = await apiFetch(`/api/sessions/${id}/turn`);
    if (!res.ok) return;
    const data = await res.json();
    if (!data || !data.active) return;
    // Re-check: an await ago this tab may have started sending.
    if (sessionSending.has(id) || remoteBusy.has(id)) return;
    startRemoteBusy(id, data.prompt || "");
  } catch (e) {
    // A failed probe must never block opening the session — worst case the
    // session looks idle until the reply lands, which is the old behaviour.
    console.error("failed to probe in-flight turn:", e);
  }
}

// ─── Squads ──────────────────────────────────────────────────────────────────
// Squads group agents into named profiles (leader + members). The picker
// next to the New Chat button selects which squad each new session uses;
// the existing session's squad is recorded on the session itself and
// surfaced as a small badge on the sidebar entry. The picker hides itself
// when only the default squad is available so the UI stays empty for
// single-squad setups.

// Keys older builds used to remember the last squad picked (cleared on load).
const SQUAD_PREF_KEY = "agent_toolkit_squad";
const SQUAD_MIGRATION_KEY = "agent_toolkit_squad_reset_omnis";
const SQUAD_DEFAULT_SEEN_KEY = "agent_toolkit_squad_default_seen";
let availableSquads = [];          // [{name, description, leader, members, ...}]
let defaultSquadName = "default";

async function loadSquads() {
  try {
    const res = await apiFetch("/api/squads");
    if (!res.ok) return;
    const data = await res.json();
    availableSquads = Array.isArray(data.squads) ? data.squads : [];
    defaultSquadName = data.default || "default";

    // A squad pick applies to the one chat it starts: every new chat
    // defaults to the server's default squad (the Omnis router). Older builds
    // remembered the last squad here; drop what they left behind.
    try {
      for (const k of [SQUAD_PREF_KEY, SQUAD_MIGRATION_KEY, SQUAD_DEFAULT_SEEN_KEY]) localStorage.removeItem(k);
    } catch (_) {}
    renderSquadMenu();
    updateNewChatSubLabel();
  } catch (e) {
    // Non-fatal: an offline /api/squads just means the menu stays hidden
    // and new chats fall back to the server's default squad.
    console.error("failed to load squads:", e);
  }
}

// The "New Chat" subtitle used to show a remembered squad; a squad pick no
// longer outlives its chat, so it stays hidden.
function updateNewChatSubLabel() {
  const sub = els.newChat && els.newChat.querySelector(".new-chat-sub");
  if (!sub) return;
  sub.textContent = "";
  sub.hidden = true;
}

// SVG icon for a squad menu row. Kept generic (a small "team" glyph) so
// the menu stays consistent regardless of how the user names squads.
function squadIconSVG() {
  return '<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M17 21v-2a4 4 0 0 0-4-4H5a4 4 0 0 0-4 4v2"/><circle cx="9" cy="7" r="4"/><path d="M23 21v-2a4 4 0 0 0-3-3.87"/><path d="M16 3.13a4 4 0 0 1 0 7.75"/></svg>';
}

function renderSquadMenu() {
  const menu = els.squadMenu;
  const toggle = els.squadToggle;
  if (!menu || !toggle) return;
  menu.innerHTML = "";
  if (availableSquads.length <= 1) {
    toggle.hidden = true;
    menu.hidden = true;
    return;
  }
  toggle.hidden = false;
  for (const sq of availableSquads) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "squad-menu-item";
    btn.dataset.squad = sq.name;
    btn.setAttribute("role", "menuitem");
    btn.setAttribute("data-tip", sq.description || `${sq.leader} + ${(sq.members || []).join(", ")}`);
    btn.innerHTML = squadIconSVG();
    const label = document.createElement("span");
    label.className = "squad-menu-label";
    label.textContent = sq.name;
    btn.appendChild(label);
    btn.addEventListener("click", (e) => {
      e.stopPropagation();
      closeSquadMenu();
      openNewChatDraft({ squad: sq.name });
    });
    menu.appendChild(btn);
  }
}

function openSquadMenu() {
  if (els.squadToggle.hidden) return;
  els.squadMenu.hidden = false;
  els.squadToggle.setAttribute("aria-expanded", "true");
}

function closeSquadMenu() {
  els.squadMenu.hidden = true;
  els.squadToggle.setAttribute("aria-expanded", "false");
}

function currentSquadChoice() {
  return defaultSquadName;
}

// newChat creates a fresh session and binds it into `panel` (the focused pane
// when omitted — e.g. the sidebar "New Chat" button). `squadOverride` picks the
// squad for this session only (used by the empty-pane picker); when omitted the
// globally-selected squad applies. `dirOverride` roots the session at a chosen
// folder (the Folders panel's "Open Chat here"); when omitted it starts at the
// fixed initial root. `collectionOverride` files the session under that
// collection (a group's ＋); when omitted it goes to General. Returns the new id.
async function newChat(panel, squadOverride, dirOverride, collectionOverride) {
  if (window.Settings && window.Settings.isOpen()) window.Settings.close();
  closeNav(); // "New Chat" lives in the drawer; dismiss it so the composer is visible.
  panel = panel || fp();
  if (!panel) { panel = createPanel(null); rebuildChatDOM(); setFocusedPanel(panel.id); }
  // Preserve the outgoing tab's half-typed message (it returns when reselected);
  // the new session starts with an empty composer (restored below).
  saveComposerDraft(panel);
  // A chat started from a draft takes the draft's picker choices (collection,
  // squad, pinned folder) unless the caller passed its own; a group's ＋ passes
  // its collection and ignores the draft entirely.
  const draftKey = isDraft(panel.activeTab) && !collectionOverride ? panel.activeTab : null;
  const pickerSquadShown = panel.els.pickerSquad && !panel.els.pickerSquad.hidden;
  const squad = squadOverride || (draftKey && pickerSquadShown ? panel._pickerSquad : null) || currentSquadChoice();
  const dir = dirOverride || (draftKey ? draftDirs.get(draftKey) : "");
  try {
    const body = { squad };
    if (dir) body.dir = dir;
    const draftPerm = draftKey ? draftPermModes.get(draftKey) : "";
    if (draftPerm) body.permission_mode = draftPerm;
    // File the new chat under the requested collection (General ⇒ leave
    // un-filed). The server ignores an unknown collection.
    const collection = collectionOverride || (draftKey && panel._pickerCollection) || GENERAL_COLLECTION;
    if (collection.toLowerCase() !== GENERAL_COLLECTION.toLowerCase()) {
      body.collection = collection;
    }
    const res = await apiFetch("/api/sessions", {
      method: "POST",
      body: JSON.stringify(body),
    });
    if (!res.ok) {
      const errBody = await res.json().catch(() => ({}));
      const reason = errBody.error || res.statusText;
      console.error("new chat failed:", reason);
      // Surface it instead of silently doing nothing. The common case is a stale
      // agent generation with no squads (e.g. "unknown squad") after a bad
      // hot-reload — point the user at the recovery (Reload/Restart in Settings).
      const hint = /unknown squad/i.test(reason)
        ? tr("app.newChat.failedNoSquad")
        : tr("app.newChat.failed", { reason });
      showToast(hint, "err");
      return null;
    }
    const data = await res.json();
    const newId = data.session_id;
    // The squad picked on the draft was for this chat only: the next draft
    // starts again on the default squad.
    if (draftKey) { draftDirs.delete(draftKey); draftPermModes.delete(draftKey); resetPickerSquad(panel); }

    // Open the new session as a tab in the pane and make it active. If the
    // active tab is a pending draft, the session takes that draft's slot.
    if (!panel.tabs.includes(newId)) {
      const ai = panel.tabs.indexOf(panel.activeTab);
      if (isDraft(panel.activeTab) && ai !== -1) panel.tabs[ai] = newId;
      else panel.tabs.push(newId);
    }
    panel.activeTab = newId;
    panel.sessionId = newId;
    panel.root.classList.remove("editing");
    hidePanePicker(panel);
    setFocusedPanel(panel.id);
    clearPinnedPrompt(panel);
    renderPaneTabs(panel);
    mountInPanel(panel, newId);
    applySessionUI(newId);
    restoreComposerDraft(panel, newId); // fresh session → empty composer
    applyComposerPlaceholder(panel); // no suggestion carried over from the previous tab
    subscribeSessionEvents(newId);
    saveLayout();
    refreshGroups([collection]);
    return newId;
  } catch (e) { console.error(e); return null; }
}

// ─── Background push helpers ─────────────────────────────────────────────────

// subscribeGlobalEvents opens ONE persistent SSE connection (/api/events) that
// carries push events for every session, each tagged with its session_id. This
// replaces the old one-connection-per-session model, which exhausted the
// browser's ~6-per-host HTTP/1.1 connection limit once ~6 sessions were open —
// after that, every further request (loadSessions, message sends, …) stalled
// waiting for a free socket. With a single connection there is always headroom.
// Auto-reconnects with backoff so a dropped stream (server restart, network
// blip) re-establishes without a page reload.
let _globalEventsCtrl = null;
async function subscribeGlobalEvents() {
  if (_globalEventsCtrl) _globalEventsCtrl.abort();
  let backoff = 1000;
  let reconnected = false;
  while (true) {
    const ctrl = new AbortController();
    _globalEventsCtrl = ctrl;
    try {
      const res = await apiFetch("/api/events", { signal: ctrl.signal, cache: "no-store" });
      if (!res.ok) throw new Error("events stream " + res.status);
      backoff = 1000; // connected — reset backoff
      // Back after a drop, maybe a server restart, which locks the vault.
      if (reconnected && window.VaultUnlock) VaultUnlock.check();
      reconnected = true;
      for await (const { event, data } of parseSSE(res)) {
        const sid = data && typeof data === "object" ? data.session_id : null;
        // The in-Settings "Settings assistant", the picker's session-search
        // agent, the collection context assistant, and the agent-instruction
        // assistant each run on a hidden session that owns its own stream + UI.
        // Skip all of their session-scoped global events here so they never spawn
        // a pane ask-widget, an OS notification, or a sidebar entry.
        if (sid && (sid === window.__omnisSettingsSessionId || sid === window.__omnisSearchSessionId || sid === window.__omnisCollectionAsstSessionId || sid === window.__omnisAgentInstrAsstSessionId)) continue;
        if (event === "mailbox_push" && sid) {
          endRemoteBusy(sid);
          // Mailbox delivery injects a turn without ever broadcasting
          // turn_started, so remoteBusy was never set and the endRemoteBusy
          // above returned early (no fetchSuggestion). Refresh explicitly so
          // the composer doesn't keep offering a suggestion written for the
          // previous reply.
          clearSuggestion(sid);
          fetchSuggestion(sid);
          if (!sessionSending.has(sid)) await appendNewPushTurns(sid);
        } else if (event === "turn_started" && sid) {
          // A server-initiated (background/spawned) turn began — show its request
          // + processing state so the session doesn't look idle while it runs.
          if (!sessionSending.has(sid)) startRemoteBusy(sid, (data && data.text) || "");
        } else if (event === "context_usage" && sid && !sessionSending.has(sid)) {
          // Live context-window fill for a background/spawned turn (the interactive
          // path carries this on its own per-turn stream; this is the background
          // equivalent). Skipped when this browser is streaming the session locally
          // to avoid double-driving the ring.
          sessionCtxUsage.set(sid, data);
          for (const p of panelsForSession(sid)) renderCtxRing(p);
        } else if (event === "turn_usage" && sid && !sessionSending.has(sid)) {
          // Live per-agent budget for a background/spawned turn (mirrors the
          // per-turn stream's turn_usage handler).
          const acc = sessionTokenAccum.get(sid) || { prompt: 0, output: 0 };
          acc.prompt += (data.prompt_tokens || 0);
          acc.output += (data.output_tokens || 0);
          sessionTokenAccum.set(sid, acc);
          AgentDebug.addAgentUsage(
            sid, data.agent,
            data.prompt_tokens || 0, data.output_tokens || 0,
            data.cache_read_tokens || 0, data.cache_create_tokens || 0,
            {
              in:          data.in_price_per_m || 0,
              out:         data.out_price_per_m || 0,
              cacheRead:   data.cache_read_price_per_m || 0,
              cacheCreate: data.cache_create_price_per_m || 0,
            },
          );
          for (const p of panelsForSession(sid)) {
            if (p.els.ctxPopup && !p.els.ctxPopup.hasAttribute("hidden")) renderCtxPopup(p); if (p === fp() && window.EnvPanel) EnvPanel.refresh("context");
          }
        } else if (event === "task_notification" && sid) {
          // A background task / monitor / spawned turn produced a result. In
          // active-wake mode the server injected a synthetic turn (picked up by
          // appendNewPushTurns); in passive mode the toast is the only signal.
          endRemoteBusy(sid); // drop the optimistic request bubble before re-render
          // Background active-wake also injects a turn with no turn_started
          // broadcast in the common (never-viewed-busy) case — refresh the
          // suggestion the same way as the mailbox_push handler above.
          clearSuggestion(sid);
          fetchSuggestion(sid);
          // The task left the "running" list of the Background tasks card.
          refreshEnvTasks(sid);
          if (!sessionSending.has(sid)) await appendNewPushTurns(sid);
          notifyTaskEvent(sid);
        } else if (event === "schedule_run" && sid) {
          // A /loop or /schedule routine injected a turn into this session
          // (a loop into the current session, or a fresh scheduled-run session).
          // Append it if the session is open, and toast like a background task.
          endRemoteBusy(sid);
          // Same reasoning as mailbox_push/task_notification: a /loop or
          // /schedule run never broadcasts turn_started for an already-viewed
          // session, so the stale suggestion must be refreshed explicitly.
          clearSuggestion(sid);
          fetchSuggestion(sid);
          if (!sessionSending.has(sid)) await appendNewPushTurns(sid);
          notifyTaskEvent(sid);
          // A run also appends a result to the job's history — refresh the open
          // Automation panel so the results list updates live (this fires on the
          // persistent /api/events stream, so it lands even when the tab was
          // backgrounded, instead of only on the next navigation back).
          if (window.Settings && typeof window.Settings.refreshSchedules === "function") {
            window.Settings.refreshSchedules();
          }
        } else if (event === "event_subscriptions_changed") {
          // A subscription was created, edited, paused, removed or expired —
          // refresh the list in Settings → Automation if it is open.
          if (window.Settings && typeof window.Settings.refreshEventSubs === "function") {
            window.Settings.refreshEventSubs();
          }
        } else if (event === "event_delivered") {
          // A standing subscription is running its instructions in a new session:
          // a short toast (the session shows in the tree via session_created).
          if (sid) showToast(tr("app.toast.eventDelivered"));
          if (window.Settings && typeof window.Settings.refreshEventSubs === "function") {
            window.Settings.refreshEventSubs();
          }
        } else if (event === "schedule_changed") {
          // A loop/schedule was created, edited, or removed (here or elsewhere) —
          // refresh the Automation settings panel if it is open.
          if (window.Settings && typeof window.Settings.refreshSchedules === "function") {
            window.Settings.refreshSchedules();
          }
        } else if (event === "chat_reply" && sid) {
          // A chat turn finished. This fires for EVERY completed reply on the
          // persistent /api/events stream — the same robust channel as
          // task_notification — so an OS notification still raises even when the
          // initiating tab was backgrounded (and its per-turn stream suspended).
          // notifyChatReply self-gates on the preference + the "user is away from
          // this session" check, and the notification's tag coalesces with any
          // duplicate the initiating tab's send path raised, so at most one shows.
          //
          // Only the browser that STARTED the turn notifies: the event reaches
          // every connected browser, and one displaying some other session counts
          // as "away", so a turn started on the phone would otherwise ping the
          // desktop too. A turn with no browser origin (spawned, scheduled,
          // mailbox, A2A — or an older client that sends no client_id) carries an
          // empty client_id and still notifies everyone, which is what we want.
          const origin = (data && data.client_id) || "";
          if (!origin || origin === CLIENT_ID) notifyChatReply(sid, (data && data.text) || "");
          // If we were only WATCHING this turn (it was started elsewhere, or by
          // this browser before a reload), the reply exists solely in history —
          // nothing streamed into our transcript. Clear the watching state and
          // render the finished turn, so the answer actually appears instead of
          // the spinner running forever. A tab streaming the turn itself renders
          // it through the send path and must be left alone.
          if (!sessionSending.has(sid) && remoteBusy.has(sid)) {
            endRemoteBusy(sid);
            await appendNewPushTurns(sid);
          }
        } else if (event === "update_available") {
          // The self-update poller found a newer stable release — refresh the
          // sidebar button without waiting for a page reload.
          checkForUpdate();
        } else if (event === "produced_changed" && sid) {
          producedCache.delete(sid);
          // An agent created a file in this session — refresh the Résultats card.
          if (sid === activeSessionId && window.EnvPanel) EnvPanel.refresh("results");
        } else if (event === "mcp_auth_changed") {
          // An MCP server's OAuth state changed for this user — refresh the
          // Connectors card and an open Settings → MCP panel.
          if (window.EnvPanel) EnvPanel.refresh("connectors");
          if (window.Settings && window.Settings.refreshMcpAuth) window.Settings.refreshMcpAuth();
        } else if (event === "vault_locked") {
          // A scheduled task waits for a saved password: ask for the passphrase.
          if (window.VaultUnlock) VaultUnlock.onLocked();
        } else if (event === "vault_changed") {
          if (window.VaultUnlock) VaultUnlock.onChanged();
        } else if (event === "memory_changed") {
          // A memory was saved / updated / deleted (by an agent or from another
          // browser): drop that collection's cache, refresh the card and view.
          onMemoryChanged(data);
        } else if (event === "skills_changed" && sid) {
          // A skill was loaded in this session — refresh its dock.
          if (panelsWithTab(sid).length > 0 || sessionSkills.has(sid)) refreshSkills(sid);
        } else if ((event === "goal_set" || event === "goal_cleared") && sid) {
          // A /goal was set or cleared (here or in another browser) — resync the
          // per-pane chip from the server.
          refreshGoal(sid);
        } else if (event === "ask_user" && data && typeof data === "object" && sid) {
          renderAskUserWidget(sid, data);
        } else if (event === "ask_user_cancel" && data && data.question_id) {
          cancelAskUserWidget(data.question_id, data.answered === true);
        } else if (event === "session_created" && sid) {
          // Another browser (or this one) created a session — refresh its group
          // so the new row appears. We never auto-open it.
          refreshSessionsFor(sid);
        } else if (event === "session_deleted" && sid) {
          // Another browser deleted a session — drop all local state, close any
          // tab holding it, and re-render the sidebar. Idempotent if this
          // browser was the deleter (its own broadcast echoes back).
          const deletedFrom = groupOf(sid);
          forgetSession(sid);
          saveLayout();
          refreshGroups([deletedFrom], { archived: true });
        } else if (event === "session_renamed" && sid) {
          // Title changed elsewhere — refresh its group to pick it up.
          refreshSessionsFor(sid);
        } else if (event === "collections_changed") {
          // A collection was created/renamed/deleted (here or elsewhere) —
          // rebuild the tree and re-fetch the open groups (a rename/delete
          // cascaded onto their sessions' Collection field).
          loadSessions();
        } else if (event === "session_pinned" && sid) {
          // Pinned/unpinned here or in another browser: the row changes section.
          const m = sessionMetaById(sid);
          if (m) m.pinned = !!(data && data.pinned);
          dropRevealedRow(sid);
          refreshGroups([groupOf(sid)], { pinned: true });
        } else if (event === "session_moved" && sid) {
          // A session was filed under a different collection (here or elsewhere)
          // — refresh the group it left and the one it joined (and the counts).
          refreshGroups([groupOf(sid), (data && data.collection) || GENERAL_COLLECTION]);
          // The session's memories are its collection's: follow it to the new one.
          const moved = sessionMetaById(sid);
          if (moved) moved.collection = (data && data.collection) || "";
          if (window.EnvPanel) EnvPanel.refresh("memory");
        } else if (event === "permission_mode_changed" && sid) {
          const cur = sessionPermMode.get(sid);
          if (!cur) { refreshPermMode(sid); } else {
            sessionPermMode.set(sid, { ...cur, mode: (data && data.mode) || "", effective: (data && data.effective) || cur.effective || "default" });
            for (const p of panelsForSession(sid)) renderPermPastille(p);
          }
        } else if (event === "session_rewound" && sid) {
          clearSuggestion(sid);
          refreshSkills(sid);
          fetchSuggestion(sid);
          // The session was rewound (here or in another browser) — rebuild the
          // truncated transcript from history. Idempotent on the originator,
          // which already re-rendered after its own POST. Skip while a turn is
          // streaming locally so we don't wipe an in-progress reply.
          if (!sessionSending.has(sid) && panelsWithTab(sid).length > 0) {
            rerenderSessionFromHistory(sid);
          }
        }
      }
    } catch (e) {
      if (e.name === "AbortError") return; // intentional teardown
      console.error("global events stream error:", e);
    }
    // Stream ended or errored — wait, then reconnect (capped backoff).
    await new Promise(r => setTimeout(r, backoff));
    backoff = Math.min(backoff * 2, 15000);
  }
}

// The per-session subscribe/unsubscribe helpers are retained as no-ops so the
// many call sites keep working: a single /api/events stream now covers every
// session, so there is nothing to open or close per session.
function subscribeSessionEvents(_sessionId) { /* covered by subscribeGlobalEvents */ }
function unsubscribeSessionEvents(_sessionId) { /* covered by subscribeGlobalEvents */ }

// notifyTaskEvent surfaces a background-task / monitor notification: an in-app
// toast always, plus an optional OS notification (gated by the Settings toggle
// `agent_toolkit_os_notify`) when the tab is backgrounded.
function notifyTaskEvent(sid) {
  showTaskToast(sid);
  // Fire the OS notification when the user isn't actively looking at omnis:
  // document.hidden covers a backgrounded/minimized tab; !document.hasFocus()
  // also covers switching to another *application* (where the tab stays active
  // but the window loses focus) — document.hidden alone misses that case.
  const away = document.hidden || !document.hasFocus();
  if (localStorage.getItem("agent_toolkit_os_notify") === "1" &&
      away && "Notification" in window &&
      Notification.permission === "granted") {
    try {
      const n = new Notification(paneTabTitle(sid), {
        body: "A background task or monitor reported a result.",
        tag: "omnis-task-" + sid,
      });
      n.onclick = () => { window.focus(); selectSession(sid); n.close(); };
    } catch { /* ignore */ }
  }
}

// notifyChatReply fires a desktop notification when a chat turn finishes while
// the user is NOT looking at that session — they switched to another session,
// or the window is hidden / unfocused. Gated by the same unified preference as
// notifyTaskEvent (localStorage cache, durable choice in the server prefs file).
function notifyChatReply(sessionId, replyText) {
  if (localStorage.getItem("agent_toolkit_os_notify") !== "1") return;
  if (!("Notification" in window) || Notification.permission !== "granted") return;
  // "Away" = the finished session is not the active tab in any visible pane
  // (different session) OR the whole window is backgrounded / unfocused.
  const away = document.hidden || !document.hasFocus() ||
    panelsForSession(sessionId).length === 0;
  if (!away) return;
  // De-dupe the two sources for one completed turn (send-path `finally` and the
  // global `chat_reply` event). They fire within a moment of each other; the
  // send-path runs first and carries the better final-answer text, so whichever
  // fires first wins and the other is suppressed within a short window. Without
  // this the user gets a second, redundant notification previewing the leader's
  // "handing off to <sub-agent>" narration.
  const now = Date.now();
  if (now - (sessionNotifiedAt.get(sessionId) || 0) < 8000) return;
  sessionNotifiedAt.set(sessionId, now);
  try {
    // The chat/session name is the bold title; the first lines of the reply are
    // the multi-line body, so the user gains some knowledge of the result
    // without switching back. (The browser appends its own origin source line
    // below — web code cannot rename or suppress it.)
    const title = paneTabTitle(sessionId);
    const preview = notificationPreview(replyText);
    const n = new Notification(title, {
      body: preview || "Finished responding.",
      tag: "omnis-chat-" + sessionId,
    });
    n.onclick = () => { window.focus(); selectSession(sessionId); n.close(); };
  } catch { /* ignore */ }
}

// notificationPreview turns a reply's raw markdown into a short, plain-text
// snippet for an OS-notification body. It keeps the first few non-empty lines
// (markdown markup stripped) AS SEPARATE LINES — joined with "\n" so the OS
// renders a multi-line notification — and caps the total length.
function notificationPreview(text, maxLines = 4, maxLen = 220) {
  if (!text) return "";
  const stripped = String(text)
    .replace(/```[\s\S]*?```/g, " ")            // fenced code blocks
    .replace(/`([^`]*)`/g, "$1")                // inline code
    .replace(/!\[[^\]]*\]\([^)]*\)/g, "")       // images
    .replace(/\[([^\]]*)\]\([^)]*\)/g, "$1")    // links → link text
    .replace(/^\s{0,3}#{1,6}\s+/gm, "")         // ATX headings
    .replace(/^\s*>\s?/gm, "")                  // blockquotes
    .replace(/^\s*[-*+]\s+/gm, "• ")            // unordered list bullets
    .replace(/[*_~]/g, "");                     // emphasis markers
  const lines = stripped
    .split("\n")
    .map((s) => s.replace(/\s+/g, " ").trim())
    .filter(Boolean)
    .slice(0, maxLines);
  let out = lines.join("\n");
  if (out.length > maxLen) out = out.slice(0, maxLen - 1).trimEnd() + "…";
  return out;
}

// requestDesktopNotifications asks the browser for notification permission and
// reports the state before/after. The browser only shows its native prompt while
// permission is still "default"; once "denied" (blocked at the site level) a
// website CANNOT re-grant it — only the user can, through the browser's own
// address-bar site controls. Callers use the before/after pair to tell an active
// "Block" (default → denied) from a pre-existing block (denied → denied).
async function requestDesktopNotifications() {
  if (!("Notification" in window)) return { before: "unsupported", after: "unsupported" };
  const before = Notification.permission;
  let after = before;
  if (before === "default") {
    try { after = await Notification.requestPermission(); }
    catch { after = Notification.permission; }
  }
  return { before, after };
}

// notificationUnblockHint returns a short, browser-specific instruction for the
// address-bar site controls a user must use to unblock notifications.
function notificationUnblockHint() {
  const ua = navigator.userAgent || "";
  if (/Firefox\//.test(ua))
    return tr("app.notify.unblockFirefox");
  if (/Safari\//.test(ua) && !/Chrome|Chromium|Edg|OPR/.test(ua))
    return tr("app.notify.unblockSafari");
  // Chromium family (Chrome, Edge, Brave, Opera) and anything else.
  return tr("app.notify.unblockChromium");
}

// showNotificationBlockedHelp explains how to allow notifications in the browser
// when the site-level permission is blocking them — a website can't grant this
// itself, so this is guidance, not an action.
function showNotificationBlockedHelp() {
  return uiConfirm({
    title: tr("app.notify.allowTitle"),
    message: tr("app.notify.allowMsg", { hint: notificationUnblockHint() }),
    confirmText: tr("common.gotIt"),
  });
}

// offerNotificationGrant shows an opt-in confirm (whose click is also the user
// gesture the native permission prompt needs), requests the browser permission,
// and persists the outcome via save(). Shared by the first-run opt-in and the
// boot-time reconciliation below.
async function offerNotificationGrant({ title, message, confirmText }, save) {
  const ok = await uiConfirm({ title, message, confirmText });
  if (!ok) { save(false); return; }
  const { before, after } = await requestDesktopNotifications();
  if (after === "granted") { save(true); return; }
  // User actively clicked "Block" in the just-shown native prompt → respect it.
  if (before === "default" && after === "denied") { save(false); return; }
  // They opted in but the browser is still blocking it (pre-denied, or the
  // prompt was suppressed/dismissed). Record the intent so it fires the moment
  // they unblock it, and show how — a website can't grant the permission.
  save(true);
  await showNotificationBlockedHelp();
}

// maybePromptLocale runs once on first launch. The UI defaults to English and
// NEVER auto-switches to the browser language (a non-English user may prefer the
// English UI). Instead, when the browser prefers a supported non-English language
// and the user has made no locale choice yet (neither locally nor server-side),
// we ASK — bilingually (English + the detected language) — whether to switch.
// Either answer is persisted so it's asked at most once per home dir.
async function maybePromptLocale() {
  try {
    if (!window.I18N) return;
    const detected = I18N.detectedLocale;
    if (!detected) return;            // browser is English / unsupported → nothing to offer
    if (I18N.localeStored) return;    // user already chose locally
    const S = window.Settings;
    const prefs = await (S && S.prefsReady ? S.prefsReady : Promise.resolve(null));
    // A server-side choice exists (this or another device already decided) → respect it.
    if (prefs && typeof prefs.locale === "string") return;
    // prefs unreachable (offline/unauthenticated): still offer locally.

    const lang = I18N.labelFor(detected); // native name, e.g. "Français"
    // Build a genuinely bilingual prompt: English first, then the detected
    // language. Buttons mirror the two choices in their respective languages.
    const titleEn = tr("app.locale.offerTitle");
    const titleLoc = I18N.trIn(detected, "app.locale.offerTitle");
    const title = titleEn === titleLoc ? titleEn : titleEn + " · " + titleLoc;
    const msgEn = tr("app.locale.offerMsg", { language: lang });
    const msgLoc = I18N.trIn(detected, "app.locale.offerMsg", { language: lang });
    const message = msgEn + "\n\n" + msgLoc;
    const confirmText = I18N.trIn(detected, "app.locale.useLanguage", { language: lang });
    const cancelText = tr("app.locale.keepEnglish");

    const ok = await uiConfirm({ title, message, confirmText, cancelText });
    if (ok) {
      I18N.setLocale(detected);       // persists + reloads into the new language
    } else {
      I18N.persistLocale(I18N.DEFAULT_LOCALE); // record "keep English"; no reload needed
    }
  } catch (e) { console.error("locale opt-in failed:", e); }
}

// maybePromptNotifications runs once on launch and does two things:
//   1. First run (no recorded choice) → ask the user to opt in.
//   2. Reconcile a recorded "enabled" intent with the per-browser permission.
//      The server-side intent and the browser's Notification permission are
//      independent: clearing the site's data/permissions resets the browser
//      grant to "default" (or it can be "denied") while omnis still believes
//      notifications are on — so every notification silently no-ops with no
//      message telling the user why. When that mismatch is detected we re-offer
//      the grant at startup (once per tab session, so we don't nag).
// The answer persists to the server prefs file (shared across browsers on the
// same home dir); Settings → Appearance lets the user change it later.
async function maybePromptNotifications() {
  try {
    const S = window.Settings;
    const prefs = await (S && S.prefsReady ? S.prefsReady : Promise.resolve(null));
    const save = (v) => (S && S.saveNotifications ? S.saveNotifications(v) : undefined);
    if (!prefs) return; // prefs unreachable
    const supported = "Notification" in window;

    // A choice was already recorded.
    if (typeof prefs.notifications === "boolean") {
      // Only the "enabled" intent can be out of sync with the browser; a
      // disabled or unsupported state has nothing to reconcile.
      if (!supported || prefs.notifications !== true) return;
      if (Notification.permission === "granted") return; // intent ⇄ grant agree
      // Reconcile at most once per tab session so a dismissed re-offer (or a
      // hard browser block) doesn't re-prompt on every navigation.
      if (sessionStorage.getItem("agent_toolkit_notify_resynced") === "1") return;
      sessionStorage.setItem("agent_toolkit_notify_resynced", "1");
      if (Notification.permission === "denied") {
        // A site can't re-grant a hard block — just explain how to unblock it.
        await showNotificationBlockedHelp();
        return;
      }
      // permission === "default" (e.g. site data was cleared): re-offer the grant.
      await offerNotificationGrant({
        title: tr("app.notify.reofferTitle"),
        message: tr("app.notify.reofferMsg"),
        confirmText: tr("app.notify.reofferOk"),
      }, save);
      return;
    }

    // First run — no recorded choice yet.
    if (!supported) { save(false); return; }
    await offerNotificationGrant({
      title: tr("app.notify.offerTitle"),
      message: tr("app.notify.offerMsg"),
      confirmText: tr("app.notify.offerOk"),
    }, save);
  } catch (e) { console.error("notification opt-in failed:", e); }
}

// ─── Account button + menu (sidebar footer) ──────────────────────────────────
// loadAccountIdentity labels the footer's account button with the login this
// omnis-server serves. A multi-user deployment runs one server per user behind
// an SSO gateway (docs/multi-user-containers.md), and cookie mode serves several
// logins; a single-user install reports the default id, which names no one, so
// the button shows the name of the OS account running the server instead
// (`display_name`), and "Omnis" only when even that is unknown.
let accountLogin = ""; // shown login ("" on a single-user install)
async function loadAccountIdentity() {
  const btn = document.getElementById("account-btn");
  if (!btn) return;
  let displayName = "";
  try {
    const res = await apiFetch("/api/whoami");
    if (!res.ok) return;
    const payload = await res.json();
    const user = payload && typeof payload.user_id === "string" ? payload.user_id : "";
    const shared = payload && payload.identity_mode === "cookie";
    accountLogin = (!user || (user === "web-user" && !shared)) ? "" : user;
    if (payload && typeof payload.display_name === "string") displayName = payload.display_name.trim();
  } catch (e) { console.error("whoami failed:", e); }
  const label = accountLogin || displayName || "Omnis";
  btn.querySelector(".account-name").textContent = label;
  btn.querySelector(".account-avatar").textContent = label.charAt(0).toUpperCase();
}

const ICON_GEAR = `<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 0 1-4 0v-.09a1.65 1.65 0 0 0-1-1.51 1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 0 1 0-4h.09a1.65 1.65 0 0 0 1.51-1 1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33h0a1.65 1.65 0 0 0 1-1.51V3a2 2 0 0 1 4 0v.09a1.65 1.65 0 0 0 1 1.51h0a1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82v0a1.65 1.65 0 0 0 1.51 1H21a2 2 0 0 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z"/></svg>`;
const ICON_PALETTE = `<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="9"/><path d="M12 3a9 9 0 0 0 0 18c1.5 0 2-1 2-2 0-1.5 1-2 2-2h2a3 3 0 0 0 3-3 9 9 0 0 0-9-9z"/><circle cx="7.5" cy="10.5" r="1"/><circle cx="12" cy="7.5" r="1"/><circle cx="16.5" cy="10.5" r="1"/></svg>`;
const ICON_GLOBE = `<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="9"/><path d="M3 12h18"/><path d="M12 3a14 14 0 0 1 0 18a14 14 0 0 1 0-18z"/></svg>`;
const ICON_BOOK = `<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M2 3h6a4 4 0 0 1 4 4v14a3 3 0 0 0-3-3H2z"/><path d="M22 3h-6a4 4 0 0 0-4 4v14a3 3 0 0 1 3-3h7z"/></svg>`;
const ICON_UPDATE = `<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round"><path d="M12 19V5M5 12l7-7 7 7"/></svg>`;

function ensureAccountMenu() {
  let m = document.getElementById("account-menu");
  if (m) return m;
  m = document.createElement("div");
  m.id = "account-menu";
  m.setAttribute("role", "menu");
  m.hidden = true;
  document.body.appendChild(m);
  return m;
}

// accountMenuItem builds one menu row (icon + label [+ shortcut hint]).
function accountMenuItem(icon, label, action, kbd) {
  const btn = document.createElement("button");
  btn.type = "button";
  btn.className = "folder-ctx-item has-icon";
  btn.setAttribute("role", "menuitem");
  btn.innerHTML = `<span class="ctx-item-icon" aria-hidden="true">${icon}</span><span class="ctx-item-label"></span>`;
  btn.querySelector(".ctx-item-label").textContent = label;
  if (kbd) {
    const k = document.createElement("span");
    k.className = "account-menu-kbd";
    k.textContent = kbd;
    btn.appendChild(k);
  }
  // The account button lives in the phone drawer; dismiss the drawer too, so the
  // settings dialog / update dialog the item opens is not left behind it.
  btn.addEventListener("click", (e) => { e.stopPropagation(); closeAccountMenu(); closeNav(); action(); });
  return btn;
}

// openAccountMenu shows the account menu anchored above the footer button.
function openAccountMenu() {
  const btn = document.getElementById("account-btn");
  if (!btn) return;
  const m = ensureAccountMenu();
  m.innerHTML = "";
  if (accountLogin) {
    const id = document.createElement("div");
    id.className = "account-menu-id";
    id.textContent = accountLogin;
    m.appendChild(id);
    const sep = document.createElement("div");
    sep.className = "folder-ctx-sep";
    m.appendChild(sep);
  }
  m.appendChild(accountMenuItem(ICON_ARCHIVE, tr("archive.title"), openArchivedDialog, archivedCount ? String(archivedCount) : ""));
  // Fixed for the time the menu is open; the state is refreshed for the next one.
  if (window.VaultUnlock) {
    if (VaultUnlock.canUnlock()) m.appendChild(accountMenuItem(ICON_KEY, tr("vault.menu"), () => VaultUnlock.openByUser()));
    VaultUnlock.refresh();
  }
  const sepArchived = document.createElement("div");
  sepArchived.className = "folder-ctx-sep";
  m.appendChild(sepArchived);
  const S = window.Settings;
  const isMac = /Mac|iPhone|iPad/.test(navigator.platform || "");
  m.appendChild(accountMenuItem(ICON_GEAR, tr("settings.label"), () => S && S.open(), isMac ? "⌘," : "Ctrl+,"));
  m.appendChild(accountMenuItem(ICON_PALETTE, tr("settings.nav.preferences"), () => S && S.openSection("preferences")));
  m.appendChild(accountMenuItem(ICON_GLOBE, tr("account.language"), () => S && S.openSection("preferences", "appearance-language")));
  m.appendChild(accountMenuItem(ICON_BOOK, tr("settings.menu.documentation"), () => S && S.openSection("documentation")));
  const st = updateStatus;
  // Opened before the boot status fetch landed: fetch it, then repaint the menu
  // (only if it is still open) so the version line appears.
  if (!st) {
    checkForUpdate().then(() => {
      const open = document.getElementById("account-menu");
      if (updateStatus && open && !open.hidden) openAccountMenu();
    });
  }
  const version = st && st.current && st.current !== "dev" ? st.current : "";
  if (version || (st && st.available)) {
    const sep = document.createElement("div");
    sep.className = "folder-ctx-sep";
    m.appendChild(sep);
  }
  if (version) {
    const v = document.createElement("div");
    v.className = "account-menu-version";
    v.textContent = tr("account.version", { version });
    m.appendChild(v);
  }
  if (st && st.available) {
    m.appendChild(accountMenuItem(ICON_UPDATE, tr("account.updateTo", { version: st.latest }), () => openUpdateDialog()));
  }
  m.hidden = false;
  // Anchor above the button, left-aligned with it, clamped to the viewport.
  const r = btn.getBoundingClientRect();
  const mw = m.offsetWidth, mh = m.offsetHeight;
  m.style.left = Math.max(4, Math.min(r.left, window.innerWidth - mw - 4)) + "px";
  m.style.top = Math.max(4, r.top - mh - 6) + "px";
  btn.setAttribute("aria-expanded", "true");
}

function closeAccountMenu() {
  const m = document.getElementById("account-menu");
  if (m) m.hidden = true;
  document.getElementById("account-btn")?.setAttribute("aria-expanded", "false");
}

function wireAccountMenu() {
  const btn = document.getElementById("account-btn");
  if (!btn) return;
  btn.addEventListener("click", (e) => {
    e.stopPropagation();
    const m = document.getElementById("account-menu");
    if (m && !m.hidden) closeAccountMenu();
    else openAccountMenu();
  });
  // Outside click / Escape / resize close it. A click on the button itself is
  // left to the button's toggle (closing it here first would make the toggle
  // reopen it). Scrolling does NOT close it: the menu is anchored to the fixed
  // footer, and a streaming reply scrolls the transcript on its own.
  document.addEventListener("click", (e) => {
    const m = document.getElementById("account-menu");
    if (m && !m.hidden && !m.contains(e.target) && !btn.contains(e.target)) closeAccountMenu();
  }, true);
  document.addEventListener("keydown", (e) => { if (e.key === "Escape") closeAccountMenu(); });
  window.addEventListener("resize", closeAccountMenu);
}

// maybePromptWhatsNew runs once per upgrade. It asks the server for the feature
// feed between the version last seen (recorded in preferences.json — assumed
// 1.0.0 when none is recorded) and the running build; when the minor version
// changed, a "What's new" modal lists what's new (older versions compacted). The
// server returns show=false for a "dev" build or when already caught up, so this
// is a no-op then. The feed is marked seen the moment the modal opens, so it
// appears at most once regardless of how the user dismisses it.
async function maybePromptWhatsNew() {
  try {
    const res = await apiFetch("/api/whatsnew");
    if (!res.ok) return;
    const payload = await res.json();
    if (!payload || !payload.show || !Array.isArray(payload.sections) || !payload.sections.length) return;
    openWhatsNewModal(payload);
  } catch (e) { console.error("what's-new check failed:", e); }
}

// wnInline renders a feature bullet's minimal markdown (**bold** only) safely.
function wnInline(s) {
  return escHtml(String(s)).replace(/\*\*(.+?)\*\*/g, "<strong>$1</strong>");
}

function whatsNewSectionHtml(sec) {
  const head =
    `<div class="whatsnew-sec-head">` +
    `<span class="whatsnew-ver">v${escHtml(sec.version)}</span>` +
    (sec.summary ? `<span class="whatsnew-sum">${escHtml(sec.summary)}</span>` : "") +
    `</div>`;
  let bodyHtml = "";
  const more = sec.more || 0;
  if (sec.display === "headline") {
    if (more > 0) bodyHtml = `<div class="whatsnew-more">${escHtml(trN("app.whatsnew.updates", more, { count: more }))}</div>`;
  } else {
    const lis = (sec.items || []).map((it) => `<li>${wnInline(it)}</li>`).join("");
    bodyHtml = `<ul class="whatsnew-list">${lis}</ul>`;
    if (more > 0) bodyHtml += `<div class="whatsnew-more">${escHtml(trN("app.whatsnew.more", more, { count: more }))}</div>`;
  }
  return `<section class="whatsnew-sec whatsnew-${escHtml(sec.display)}">${head}${bodyHtml}</section>`;
}

function openWhatsNewModal(payload) {
  // Record it as seen immediately so it never re-shows, even if the user closes
  // the tab without clicking the button. Fire-and-forget.
  apiFetch("/api/whatsnew/seen", { method: "POST" }).catch(() => {});

  const overlay = uiModalShell(tr("app.whatsnew.title"));
  overlay.querySelector(".ui-modal").classList.add("whatsnew-modal");
  const body = overlay.querySelector(".user-cmd-modal-body");
  const sections = payload.sections.map(whatsNewSectionHtml).join("");
  body.innerHTML =
    `<div class="whatsnew-sub">${escHtml(tr("app.whatsnew.subtitle", { version: payload.current || "?" }))}</div>` +
    `<div class="whatsnew-body">${sections}</div>`;

  // Single primary action; no cancel for a purely informational modal.
  const cancel = overlay.querySelector(".ui-modal-cancel");
  if (cancel) cancel.hidden = true;
  const ok = overlay.querySelector(".ui-modal-ok");
  ok.textContent = tr("app.whatsnew.gotIt");

  let done = false;
  const close = () => { if (done) return; done = true; overlay.remove(); document.removeEventListener("keydown", onKey, true); };
  const onKey = (e) => { if (e.key === "Escape" || e.key === "Enter") { e.preventDefault(); close(); } };
  ok.addEventListener("click", close);
  overlay.querySelector(".ui-modal-close").addEventListener("click", close);
  overlay.addEventListener("mousedown", (e) => { if (e.target === overlay) close(); });
  document.addEventListener("keydown", onKey, true);
  setTimeout(() => ok.focus(), 0);
}

function showTaskToast(sid) {
  let layer = document.getElementById("task-toast-layer");
  if (!layer) {
    layer = document.createElement("div");
    layer.id = "task-toast-layer";
    document.body.appendChild(layer);
  }
  const el = document.createElement("button");
  el.className = "task-toast";
  el.type = "button";
  el.innerHTML = '<span class="task-toast-dot"></span>' +
    '<span class="task-toast-text"></span>';
  el.querySelector(".task-toast-text").textContent = tr("app.toast.bgTaskFinished");
  el.setAttribute("data-tip", tr("app.toast.openSession"));
  el.addEventListener("click", () => { selectSession(sid); el.remove(); });
  layer.appendChild(el);
  setTimeout(() => { el.classList.add("leaving"); }, 6000);
  setTimeout(() => { el.remove(); }, 6400);
}

// showToast pops a small, non-clickable, short-lived confirmation in the
// bottom-right corner, reusing the task-toast layer + styling. `kind` is "ok"
// (default, green check) or "err" (danger). Used e.g. to confirm a reply copy.
function showToast(text, kind) {
  let layer = document.getElementById("task-toast-layer");
  if (!layer) {
    layer = document.createElement("div");
    layer.id = "task-toast-layer";
    document.body.appendChild(layer);
  }
  const el = document.createElement("div");
  el.className = "task-toast toast-info" + (kind === "err" ? " toast-err" : "");
  el.innerHTML = '<span class="toast-glyph"></span><span class="task-toast-text"></span>';
  el.querySelector(".toast-glyph").textContent = kind === "err" ? "✕" : "✓";
  el.querySelector(".task-toast-text").textContent = text;
  layer.appendChild(el);
  setTimeout(() => { el.classList.add("leaving"); }, 2000);
  setTimeout(() => { el.remove(); }, 2400);
}

// renderHistoryTurn renders one persisted turn: the user bubble, then the
// reply split at each recorded tool run's offset, so the tool-run summary
// lines reappear between the same paragraphs as when the turn streamed. A
// legacy turn (no `tools`) renders as one reply bubble, as before.
function renderHistoryTurn(turn, container, index) {
  appendUserBubble(turn.user_text, container, null, index);
  const text = turn.assistant_text || "";
  const tools = (turn.tools || []).filter(c =>
    !isRoutingTool(c.name) && !isTodoTool(c.name) && !(isSkillLoadTool(c.name) && !c.error));
  const sessionId = sessionIdOfNode(container);
  let pos = 0;
  let bubble = null;
  for (const c of tools) {
    const off = Math.max(pos, Math.min(c.offset || 0, text.length));
    if (off > pos) {
      const seg = text.slice(pos, off);
      if (seg.trim()) { bubble = appendAssistantBubble(container); renderMarkdown(bubble, seg); }
      pos = off;
    }
    if (isMemoryTool(c.name)) {
      renderMemoryCall(c.name, c.args, toolRecordResponse(c), c.duration_ms, sessionId, container);
      continue;
    }
    const block = appendToolCall(c.name, c.args, container);
    for (const k of c.children || []) {
      if (isSkillLoadTool(k.name) && !k.error) continue;
      resolveToolCall(appendNestedToolCall(block, k.name, k.args), toolRecordResponse(k), k.duration_ms);
    }
    resolveToolCall(block, toolRecordResponse(c), c.duration_ms);
    refreshToolGroup(block.closest(".tool-group"));
  }
  const rest = text.slice(pos);
  if (rest.trim() || !bubble) { bubble = appendAssistantBubble(container); renderMarkdown(bubble, rest); }
  setReplyTime(bubble, turn.duration_ms);
}

// toolRecordResponse rebuilds the response object resolveToolCall expects.
// The record keeps a call's media apart from its (capped) result; put them
// back so the media render as they did live.
function toolRecordResponse(c) {
  if (c.error) return { error: c.error };
  let res = c.result == null ? {} : c.result;
  const extra = {};
  if (Array.isArray(c.media) && c.media.length) extra.media = c.media;
  // The MCP App view reference is kept apart too (the result may be capped).
  if (c.ui && typeof c.ui === "object") extra.ui = c.ui;
  if (!Object.keys(extra).length) return res;
  if (res && typeof res === "object" && !Array.isArray(res)) return { ...res, ...extra };
  return { output: typeof res === "string" ? res : JSON.stringify(res, null, 2), ...extra };
}

// rerenderSessionFromHistory clears a session's transcript and rebuilds it from
// the persisted history. Used as the recovery path when a reconnect can't replay
// the live stream cleanly (the server's frame buffer was trimmed) — it drops any
// partially-streamed bubbles and shows the durable turns instead.
async function rerenderSessionFromHistory(sessionId) {
  try {
    const res = await apiFetch(`/api/sessions/${sessionId}/messages`, { cache: "no-store" });
    if (!res.ok) return;
    const data = await res.json();
    const turns = data.turns || [];
    const container = getContainer(sessionId);
    await teardownAppCardsIn(container, "rerender", true);
    container.innerHTML = "";
    for (let i = 0; i < turns.length; i++) renderHistoryTurn(turns[i], container, i);
    sessionTurnCounts.set(sessionId, turns.length);
    for (const p of panelsForSession(sessionId)) requestAnimationFrame(() => { scrollBottom(p); scheduleReplyNav(p); });
  } catch (e) {
    console.error("rerenderSessionFromHistory failed:", e);
  }
}

// appendNewPushTurns fetches the full history and renders any turns that
// arrived after the last locally-known count (background turns).
async function appendNewPushTurns(sessionId) {
  try {
    const res = await apiFetch(`/api/sessions/${sessionId}/messages`);
    if (!res.ok) return;
    const data = await res.json();
    const turns = data.turns || [];
    const rendered = sessionTurnCounts.get(sessionId) ?? 0;
    if (turns.length <= rendered) return;

    const container = getContainer(sessionId);
    // Remove "No messages yet" placeholder before inserting real content.
    const placeholder = container.querySelector(".no-messages-placeholder");
    if (placeholder) placeholder.remove();

    for (let i = rendered; i < turns.length; i++) renderHistoryTurn(turns[i], container, i);
    sessionTurnCounts.set(sessionId, turns.length);

    for (const p of panelsForSession(sessionId)) {
      // Defer scroll until after the browser has reflowed the rendered markdown.
      requestAnimationFrame(() => { scrollBottom(p); scheduleReplyNav(p); });
      showPushBanner(container);
    }
    // Refresh the session's sidebar row.
    refreshSessionsFor(sessionId);
  } catch (e) {
    console.error("appendNewPushTurns failed:", e);
  }
}

// startRemoteBusy reflects a server-initiated (background/spawned) turn that this
// browser did not start: it optimistically renders the request as a user bubble
// and flips the session into its processing state (spinner + Steer button), so an
// open — or subsequently opened — spawned session doesn't look idle while the
// task runs. The optimistic bubble is removed by endRemoteBusy on completion,
// where appendNewPushTurns re-renders the real turn from history.
function startRemoteBusy(sid, text) {
  if (!sid || remoteBusy.has(sid)) return;
  remoteBusy.set(sid, text || "");
  setSessionStatus(sid, "working…");
  const t = (text || "").trim();
  if (t) {
    const container = getContainer(sid);
    const placeholder = container.querySelector(".no-messages-placeholder");
    if (placeholder) placeholder.remove();
    appendUserBubble(t, container, null, sessionTurnCounts.get(sid) ?? 0);
    remoteBusyBubble.set(sid, container.lastElementChild);
  }
  applySessionUI(sid);
  for (const p of panelsForSession(sid)) requestAnimationFrame(() => scrollBottom(p, true));
}

// endRemoteBusy clears the in-flight background-turn state and removes the
// optimistic request bubble, so the completed turn (rendered from history by
// appendNewPushTurns) is not duplicated. No-op when the session wasn't busy.
function endRemoteBusy(sid) {
  if (!remoteBusy.has(sid)) return;
  remoteBusy.delete(sid);
  const bubble = remoteBusyBubble.get(sid);
  if (bubble && bubble.parentNode) bubble.parentNode.removeChild(bubble);
  remoteBusyBubble.delete(sid);
  setSessionStatus(sid, "");
  applySessionUI(sid);
  fetchSuggestion(sid);
}

// showPushBanner inserts a temporary notice into the transcript container.
function showPushBanner(container) {
  const banner = document.createElement("div");
  banner.className = "push-banner";
  banner.textContent = tr("app.banner.bgMessage");
  container.appendChild(banner);
  setTimeout(() => banner.remove(), 4000);
}

// ─── SSE parser ──────────────────────────────────────────────────────────────

async function* parseSSE(res) {
  const reader = res.body.getReader();
  const decoder = new TextDecoder("utf-8");
  let buf = "";
  while (true) {
    const { done, value } = await reader.read();
    if (done) break;
    buf += decoder.decode(value, { stream: true });
    let idx;
    while ((idx = buf.indexOf("\n\n")) >= 0) {
      const frame = buf.slice(0, idx);
      buf = buf.slice(idx + 2);
      let event = "message", data = "", id = 0;
      for (const line of frame.split("\n")) {
        if (line.startsWith("event:")) event = line.slice(6).trim();
        else if (line.startsWith("data:")) data += line.slice(5).trim();
        else if (line.startsWith("id:")) id = parseInt(line.slice(3).trim(), 10) || 0;
      }
      let parsed = data;
      try { parsed = JSON.parse(data); } catch (_) { /* keep raw */ }
      yield { event, data: parsed, id };
    }
  }
}

// ─── Send message ────────────────────────────────────────────────────────────

// ─── Mid-turn steering ────────────────────────────────────────────────────────
// While a turn is computing, a submitted message becomes a "steering" note: it
// is queued on the server (POST /steer) so the agent picks it up at its next
// reasoning step. It is shown immediately appended to the in-flight question
// bubble it steers (a "[Sent while working]" block — the same shape the server
// persists when the model folds the note into the current turn). If the model
// never reaches the note it runs as a follow-up turn (a `steer_turn` frame),
// in which case those notes are moved out of the question bubble into their own
// user bubble so the live transcript matches the persisted/reloaded history.

// lastUserBubbleIn returns the `.bubble-user` of the most recent user-turn row
// in the container (the question currently being answered). Mailbox / background
// injected turns don't render a `.msg-row-user`, so this is the real question.
function lastUserBubbleIn(container) {
  const rows = (container || document).querySelectorAll(".msg-row-user");
  const row = rows[rows.length - 1];
  return row ? row.querySelector(".bubble-user") : null;
}

// The server folds steering the model consumed mid-turn into the persisted
// prompt with this marker. splitSteerText recovers the original prompt and the
// individual notes so both the live and reloaded transcripts can render the
// notes as chips (rather than as raw "[Sent while working]" text).
const STEER_MARKER = "\n\n[Sent while working]\n";
function splitSteerText(text) {
  const t = String(text || "");
  const idx = t.indexOf(STEER_MARKER);
  if (idx === -1) return { base: t, notes: [] };
  return {
    base: t.slice(0, idx),
    notes: t.slice(idx + STEER_MARKER.length).split("\n").filter(n => n.length > 0),
  };
}

// makeSteerChip builds one "↑"-tagged chip for a steering note (full text in the
// tooltip when truncated).
function makeSteerChip(note) {
  const chip = document.createElement("span");
  chip.className = "steer-chip";
  chip.setAttribute("data-tip", note);
  chip.innerHTML =
    `<svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 19V5"/><path d="m5 12 7-7 7 7"/></svg>` +
    `<span class="steer-chip-text"></span>`;
  chip.querySelector(".steer-chip-text").textContent =
    note.length > 120 ? note.slice(0, 120) + "…" : note;
  return chip;
}

// renderSteerChips (re)paints the steering-note chips on a user bubble, kept
// after the question text/attachments but before the truncation toggle.
function renderSteerChips(bubble, notes) {
  let wrap = bubble.querySelector(".bubble-steer");
  if (!notes || !notes.length) {
    if (wrap) wrap.remove();
    return;
  }
  if (!wrap) wrap = document.createElement("div");
  wrap.className = "bubble-steer";
  wrap.replaceChildren();
  for (const note of notes) wrap.appendChild(makeSteerChip(note));
  const toggle = bubble.querySelector(".bubble-user-toggle");
  if (toggle) bubble.insertBefore(wrap, toggle);
  else bubble.appendChild(wrap);
}

// renderUserBubbleSteer syncs a question bubble's steering chips + dataset.text
// from its `_steerNotes` (and remembered `textOriginal`). The base question text
// is untouched — steering shows as chips, not inline text.
function renderUserBubbleSteer(bubble) {
  const orig = bubble.dataset.textOriginal ?? bubble.dataset.text ?? "";
  const notes = bubble._steerNotes || [];
  bubble.dataset.text = notes.length ? orig + STEER_MARKER + notes.join("\n") : orig;
  renderSteerChips(bubble, notes);
}

// steerAppendToQuestion appends `note` to the in-flight question bubble (as a
// chip) and returns that bubble (or null). The original prompt is remembered
// once so the notes can be removed later.
function steerAppendToQuestion(sessionId, note) {
  const bubble = lastUserBubbleIn(getContainer(sessionId));
  if (!bubble) return null;
  if (bubble.dataset.textOriginal === undefined) bubble.dataset.textOriginal = bubble.dataset.text || "";
  (bubble._steerNotes || (bubble._steerNotes = [])).push(note);
  renderUserBubbleSteer(bubble);
  return bubble;
}

// steerUndoFromQuestion drops the most recently appended note (used when the
// turn had already finished and the note must be sent as a normal new turn).
function steerUndoFromQuestion(bubble) {
  if (!bubble || !bubble._steerNotes || !bubble._steerNotes.length) return;
  bubble._steerNotes.pop();
  renderUserBubbleSteer(bubble);
}

// steerExtractFromQuestion removes the suffix of appended notes that the server
// ran as a follow-up turn (its `steer_turn` text), so they can be re-rendered as
// their own user bubble. Pending notes are always a suffix of those sent (each
// model boundary drains all pending at once), so the smallest trailing run whose
// join matches `combined` is the set to move out.
function steerExtractFromQuestion(container, combined) {
  const bubble = lastUserBubbleIn(container);
  if (!bubble || !bubble._steerNotes || !bubble._steerNotes.length) return;
  const notes = bubble._steerNotes;
  for (let k = 1; k <= notes.length; k++) {
    if (notes.slice(notes.length - k).join("\n") === combined) {
      bubble._steerNotes = notes.slice(0, notes.length - k);
      renderUserBubbleSteer(bubble);
      return;
    }
  }
}

// steerMessage queues `note` on the in-flight turn. If the server reports no
// live turn (it finished in the gap between keypress and POST), it falls back to
// sending the note as an ordinary new turn.
async function steerMessage(panel, sessionId, note, keepComposer) {
  note = (note || "").trim();
  if (!sessionId || !note) return;
  // Show the note immediately, appended to the question it steers.
  const bubble = steerAppendToQuestion(sessionId, note);
  scrollBottom(panel, true);
  setSessionStatus(sessionId, tr("app.steer.queued"));
  let queued = false;
  try {
    const res = await apiFetch(`/api/sessions/${sessionId}/steer`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ text: note }),
    });
    const data = await res.json().catch(() => ({}));
    queued = !!(data && data.queued);
  } catch (_) {
    queued = false;
  }
  if (!queued) {
    // The turn had already finished — undo the append and send it normally.
    steerUndoFromQuestion(bubble);
    sessionSending.delete(sessionId);
    if (keepComposer) { await sendMessage(panel, { text: note }); return; }
    if (!panel.els.prompt.value.trim()) {
      panel.els.prompt.value = note;
      autoGrowPrompt(panel);
    }
    await sendMessage(panel);
  }
}

// sendMessage sends the composer's text (and attachments) as a turn. With
// opts.text it sends that text instead, leaving the composer and attachments
// untouched (an MCP app's ui/message, after the user's consent).
async function sendMessage(panel, opts) {
  panel = panel || fp();
  if (!panel) return;
  const override = opts && typeof opts.text === "string" ? opts.text.trim() : null;
  if (override !== null && !override) return;
  const prompt = override !== null ? override : panel.els.prompt.value.trim();
  const pendingFiles = override !== null ? [] : getAttachments(panel.sessionId);
  if (!prompt && pendingFiles.length === 0) return;
  if (override === null && prompt.startsWith("/") && pendingFiles.length === 0) {
    panel.els.prompt.value = "";
    composerDrafts.delete(panel.activeTab);
    autoGrowPrompt(panel);
    hideSlashMenu();
    await handleSlashCommand(prompt, panel);
    return;
  }
  // Bang shell-escape: "!<cmd>" runs directly on the host, bypassing the
  // agent (the hard safety floor still applies server-side).
  if (override === null && prompt.startsWith("!") && pendingFiles.length === 0) {
    panel.els.prompt.value = "";
    composerDrafts.delete(panel.activeTab);
    autoGrowPrompt(panel);
    hideSlashMenu();
    await runBangCommand(prompt.slice(1), panel);
    return;
  }
  // Hash memory: "#<text>" appends a one-line memory to the project AGENT.md
  // instead of being sent to the agent (symmetric with the "!" shell-escape).
  // Single line only: a multi-line message opening with a "# Title" heading
  // is a Markdown document for the agent (agentmd.IsMemoryShortcut).
  if (override === null && prompt.startsWith("#") && !/[\r\n]/.test(prompt) && pendingFiles.length === 0) {
    panel.els.prompt.value = "";
    composerDrafts.delete(panel.activeTab);
    autoGrowPrompt(panel);
    hideSlashMenu();
    await runHashMemory(prompt.slice(1), panel);
    return;
  }
  if (!panel.sessionId) await newChat(panel);
  if (!panel.sessionId) return;
  clearSuggestion(panel.sessionId);

  // If a turn is already in flight for this session — streamed locally OR a
  // background/spawned turn running server-side (remoteBusy) — this submission is
  // a mid-turn steering note (extra information, a remark, an insight), not a new
  // turn. Hand it to the steering path, which queues it on the server so the
  // agent can pick it up at its next reasoning step (the server accepts the note
  // for a background turn too, while its run guard is held). Attachments (if any)
  // are left in place for a normal turn once the current one finishes.
  if (sessionSending.has(panel.sessionId) || remoteBusy.has(panel.sessionId)) {
    const note = prompt;
    if (override === null) {
      panel.els.prompt.value = "";
      composerDrafts.delete(panel.activeTab);
      autoGrowPrompt(panel);
      hideSlashMenu();
    }
    await steerMessage(panel, panel.sessionId, note, override !== null);
    return;
  }

  // Capture session identity and container. The user may switch the pane's
  // session mid-stream; these captured references keep writes flowing to the
  // right DOM.
  const sessionId = panel.sessionId;
  const files = override !== null ? [] : getAttachments(sessionId);
  const container = getContainer(sessionId);
  mountInPanel(panel, sessionId);

  // Collect uploaded file paths. Images are passed as structured data so the
  // server can attach them as inline binary parts for vision-capable models.
  // Non-image files are currently ignored (the agent can still find them via
  // their on-disk paths if the user mentions them in the prompt).
  const filePaths = files.map(f => f.path);

  // Insert the user message into the transcript before streaming starts. The
  // new turn's index is the count of turns already persisted for this session.
  const newTurnIndex = sessionTurnCounts.get(sessionId) ?? 0;
  appendUserBubble(prompt, container, files.length > 0 ? files : null, newTurnIndex);
  scrollBottom(panel, true);
  if (override === null) {
    panel.els.prompt.value = "";
    composerDrafts.delete(sessionId);
    autoGrowPrompt(panel);
    clearAttachments(sessionId);
    renderAttachmentsUI(sessionId);
  }

  // Per-segment state: each burst of text between tool calls gets its own bubble.
  let segBubble = null;     // current assistant text element
  let segAcc = "";          // accumulated text for the current segment
  let segHadToken = false;  // whether we received streaming tokens this segment
  let lastReplyText = "";   // last non-empty text segment — used as the OS-notification preview
  let lastReplyBubble = null; // DOM node of the last finalized text segment — the "final message" to anchor

  function ensureSegment() {
    if (!segBubble) {
      segBubble = appendAssistantBubble(container);
      segAcc = "";
      segHadToken = false;
    }
    return segBubble;
  }

  // Stream incoming tokens via an incremental markdown renderer: completed
  // blocks (separated by a blank line outside fenced code) are promoted to
  // rendered HTML immediately; the trailing in-progress block stays as a
  // Text node (or a <pre><code> inside a fence) and keeps appending at wire
  // speed. See streamMdAdvance for the state machine.
  function scheduleRender() {
    if (!segBubble || !segAcc) return;
    streamMdAdvance(segBubble, segAcc);
  }

  // Seal the current text segment: flush any remaining in-progress block and
  // drop the streaming tail node.
  function finalizeSegment() {
    if (!segBubble) return;
    if (segAcc) {
      streamMdFinalize(segBubble, segAcc);
      lastReplyText = segAcc;
      lastReplyBubble = segBubble; // remember the final text segment as the anchor
    } else {
      segBubble.remove();
    }
    segBubble = null;
    segAcc = "";
    segHadToken = false;
  }

  // Pending tool_call blocks awaiting their tool_result. Each entry is
  // { id, block }. When events carry a call_id we match by it; otherwise we
  // fall back to FIFO order (oldest pending entry first).
  const pendingTools = [];
  // Track the currently active outer block so nested sub-agent events can be
  // appended inside it, plus a list for the nested blocks themselves.
  let activeOuterBlock = null;
  const innerPending = [];
  // Skill loads are listed in the composer skills dock, not the transcript.
  // Their calls are held here so a FAILED load can still be shown as a tool
  // block when its result arrives. call_id → { name, args }.
  const skillCalls = new Map();
  // Memory tool calls held until their result: a successful save / delete shows
  // as a chip, a read as nothing, a failure as the normal error tool block.
  const memoryCalls = new Map();

  const takePending = (queue, callID) => {
    if (callID) {
      const idx = queue.findIndex(e => e.id === callID);
      if (idx >= 0) return queue.splice(idx, 1)[0].block;
    }
    const head = queue.shift();
    return head ? head.block : null;
  };

  let ctrl = new AbortController();
  sessionAbortCtrls.set(sessionId, ctrl);
  sessionStopped.delete(sessionId);
  sessionSending.add(sessionId);
  resetLiveRecent(sessionId);
  setSessionBusy(sessionId, true);
  setSessionStatus(sessionId, "thinking…");
  applySessionUI(sessionId);

  // Highest SSE frame id processed so far. On a reconnect we ask the server to
  // replay only frames newer than this, so the transcript resumes seamlessly.
  let lastSeq = 0;
  // The finally below bumps the rendered-turn count by one (the normal case).
  // The history re-render path sets that count authoritatively, so it opts out.
  let skipTurnCount = false;

  // processStreamEvent applies one decoded SSE event to the live transcript.
  // Shared by the initial POST stream and any reconnect stream, so a dropped
  // connection resumes rendering into the same bubbles.
  function processStreamEvent(event, data) {
      switch (event) {
        case "token": {
          ensureSegment();
          if (!segHadToken) AgentDebug.firstToken();
          segHadToken = true;
          // Visible text is flowing — (re)assert the streaming label in case a
          // prior idle heartbeat flipped it to "working…".
          if ((sessionStatus.get(sessionId) || "") !== "streaming…") {
            setSessionStatus(sessionId, "streaming…");
          }
          const txt = data.text || "";
          segAcc += txt;
          AgentDebug.token(txt.length);
          scheduleRender();
          scrollBottom(panel);
          break;
        }

        case "debug_timing": {
          AgentDebug.serverTiming(data);
          break;
        }

        case "heartbeat": {
          // The turn is still alive on the server but no visible chat text has
          // arrived for a while — typically the model streaming a large
          // tool-call argument (e.g. the AGENT.md body during /init), which the
          // backend surfaces only once complete. Replace a frozen-looking
          // "streaming…"/"thinking…" with a ticking "working… (Ns)" so the turn
          // doesn't read as stuck. Leave an explicit "running <tool>…" alone.
          const cur = sessionStatus.get(sessionId) || "";
          if (cur === "streaming…" || cur === "thinking…" || cur.startsWith("working…")) {
            const secs = Math.round((data.elapsed_ms || 0) / 1000);
            setSessionStatus(sessionId, secs > 0 ? `working… (${secs}s)` : "working…");
          }
          break;
        }

        case "message": {
          // Non-streaming final text; skip if we already got streaming tokens.
          if (!segHadToken && data.text) {
            ensureSegment();
            segAcc = data.text;
            renderMarkdown(segBubble, segAcc);
            scrollBottom(panel);
          }
          break;
        }

        case "tool_call": {
          // Seal the preceding text segment before showing the tool.
          finalizeSegment();
          // Omnis routing/probe tools are internal control flow — never shown as
          // tool blocks (the `routing` chip is the visible signal; the capability
          // probe stays hidden). Their tool_result has no pending block, so it's
          // a no-op below.
          if (isRoutingTool(data.name)) {
            activeOuterBlock = null;
            setSessionStatus(sessionId, "thinking…");
            break;
          }
          // An optional (subtle) question is shown only as the composer "?"
          // disc: no tool block, and no "running AskUserQuestion…" status while
          // it waits. Its tool_result has no pending block, so it's a no-op.
          if (isSubtleAskCall(data.name, data.args)) {
            activeOuterBlock = null;
            setSessionStatus(sessionId, "");
            break;
          }
          if (isSkillLoadTool(data.name)) {
            skillCalls.set(data.call_id || "", { name: data.name, args: data.args });
            activeOuterBlock = null;
            setSessionStatus(sessionId, `running ${data.name}…`);
            break;
          }
          if (isMemoryTool(data.name)) {
            memoryCalls.set(data.call_id || "", { name: data.name, args: data.args });
            activeOuterBlock = null;
            setSessionStatus(sessionId, `running ${data.name}…`);
            break;
          }
          // The todo_* tools render as a live, always-expanded checklist
          // instead of an opaque collapsed block. Their tool_result carries
          // no extra signal, so we don't track them in pendingTools.
          if (isTodoTool(data.name)) {
            const list = applyTodoEvent(sessionId, data.name, data.args);
            if (list) {
              appendTodoBlock(sessionId, list, container);
              activeOuterBlock = null;
              setSessionStatus(sessionId, "thinking…");
              break;
            }
          }
          const block = appendToolCall(data.name, data.args, container);
          pendingTools.push({ id: data.call_id || "", block });
          startLiveAction(sessionId, data.call_id, data.name, data.args, "", block);
          activeOuterBlock = block;
          innerPending.length = 0;
          setSessionStatus(sessionId, `running ${data.name}…`);
          break;
        }

        case "tool_result": {
          if (memoryCalls.has(data.call_id || "")) {
            const mc = memoryCalls.get(data.call_id || "");
            memoryCalls.delete(data.call_id || "");
            renderMemoryCall(mc.name, mc.args, data.response, data.duration_ms, sessionId, container);
            activeOuterBlock = null;
            setSessionStatus(sessionId, "thinking…");
            break;
          }
          if (skillCalls.has(data.call_id || "")) {
            const sc = skillCalls.get(data.call_id || "");
            skillCalls.delete(data.call_id || "");
            if (skillLoadFailed(data.response, sc.name)) {
              const b = appendToolCall(sc.name, sc.args, container);
              resolveToolCall(b, data.response, data.duration_ms);
              refreshToolGroup(b.closest(".tool-group"));
            }
            activeOuterBlock = null;
            setSessionStatus(sessionId, "thinking…");
            break;
          }
          const block = takePending(pendingTools, data.call_id);
          if (block) {
            const group = block.closest(".tool-group");
            resolveToolCall(block, data.response, data.duration_ms);
            refreshToolGroup(group);
          }
          // The agent started or stopped a background task: the environment
          // panel's Background tasks card lists them.
          if (BG_TASK_TOOLS.has(data.name)) refreshEnvTasks(sessionId);
          endLiveAction(sessionId, data.call_id);
          activeOuterBlock = null;
          setSessionStatus(sessionId, "thinking…");
          break;
        }

        case "file_changed": {
          // The agent wrote to a file on disk; live-refresh any open editor tab
          // showing it (or flag it stale when it has unsaved edits), and reflect
          // a new/changed file in the Folders panel when it's in the visible dir.
          onAgentFileChanged(data.path);
          if (pathUnderFoldersDir(data.path)) scheduleFoldersRefresh();
          // A file the agent created is listed in the environment panel's
          // Résultats card (server-recorded; produced_changed refreshes it).
          // Any file change may also change the git Modifications card.
          if (sessionId === activeSessionId && window.EnvPanel) EnvPanel.refresh("changes");
          break;
        }

        case "agent_tool_call": {
          if (isSkillLoadTool(data.name)) {
            skillCalls.set(data.call_id || "", { name: data.name, args: data.args });
            break;
          }
          let innerBlock = null;
          if (activeOuterBlock) {
            innerBlock = appendNestedToolCall(activeOuterBlock, data.name, data.args);
            innerPending.push({ id: data.call_id || "", block: innerBlock });
          }
          startLiveAction(sessionId, data.call_id, data.name, data.args, data.agent || "", innerBlock);
          break;
        }

        case "agent_tool_result": {
          if (skillCalls.has(data.call_id || "")) {
            const sc = skillCalls.get(data.call_id || "");
            skillCalls.delete(data.call_id || "");
            if (skillLoadFailed(data.response, sc.name) && activeOuterBlock) {
              resolveToolCall(appendNestedToolCall(activeOuterBlock, sc.name, sc.args), data.response, data.duration_ms);
            }
            break;
          }
          const inner = takePending(innerPending, data.call_id);
          if (inner) resolveToolCall(inner, data.response, data.duration_ms);
          endLiveAction(sessionId, data.call_id);
          break;
        }

        case "agent_tool_error": {
          if (skillCalls.has(data.call_id || "")) {
            const sc = skillCalls.get(data.call_id || "");
            skillCalls.delete(data.call_id || "");
            if (activeOuterBlock) resolveToolCall(appendNestedToolCall(activeOuterBlock, sc.name, sc.args), { error: data.error });
            break;
          }
          const inner = takePending(innerPending, data.call_id);
          if (inner) resolveToolCall(inner, { error: data.error });
          endLiveAction(sessionId, data.call_id);
          break;
        }

        case "context_usage": {
          sessionCtxUsage.set(sessionId, data);
          for (const p of panelsForSession(sessionId)) renderCtxRing(p);
          break;
        }

        case "turn_usage": {
          const acc = sessionTokenAccum.get(sessionId) || { prompt: 0, output: 0 };
          acc.prompt += (data.prompt_tokens || 0);
          acc.output += (data.output_tokens || 0);
          sessionTokenAccum.set(sessionId, acc);
          // Always accumulate per-agent tokens + frozen cost (the per-million
          // prices the server stamped at turn time, including the prompt-cache
          // read/creation rates). Used by the ctx popup budget and debug badge.
          AgentDebug.addAgentUsage(
            sessionId, data.agent,
            data.prompt_tokens || 0, data.output_tokens || 0,
            data.cache_read_tokens || 0, data.cache_create_tokens || 0,
            {
              in:          data.in_price_per_m || 0,
              out:         data.out_price_per_m || 0,
              cacheRead:   data.cache_read_price_per_m || 0,
              cacheCreate: data.cache_create_price_per_m || 0,
            },
          );
          for (const p of panelsForSession(sessionId)) {
            if (p.els.ctxPopup && !p.els.ctxPopup.hasAttribute("hidden")) renderCtxPopup(p); if (p === fp() && window.EnvPanel) EnvPanel.refresh("context");
          }
          if (AgentDebug.enabled && sessionId === activeSessionId) AgentDebug._paint();
          if (sessionId === activeSessionId && window.EnvPanel) EnvPanel.refresh("context");
          break;
        }

        case "error": {
          finalizeSegment();
          appendErrorBubble(data.message || String(data), container);
          break;
        }

        case "ask_user": {
          finalizeSegment();
          renderAskUserWidget(sessionId, data);
          break;
        }

        case "ask_user_cancel": {
          cancelAskUserWidget(data.question_id, data.answered === true);
          break;
        }

        case "routing": {
          // The Omnis router handed control to another squad mid-turn. Close the
          // current text segment, drop a chip, and refresh the sidebar so the
          // session's squad badge reflects the new squad (the server already
          // persisted it before emitting this frame).
          finalizeSegment();
          appendRoutingChip(container, data.to, data.reason);
          refreshSessionsFor(sessionId);
          if (window.EnvPanel) setTimeout(() => EnvPanel.refresh("environment"), 400);
          break;
        }

        case "steer_turn": {
          // Steering the model didn't reach during the turn is run as a follow-up
          // turn. Close the current segment, move these notes out of the question
          // bubble they were provisionally appended to, render them as their own
          // user bubble, and let the follow-up reply stream into a fresh segment
          // below it.
          finalizeSegment();
          const combined = data.text || "";
          steerExtractFromQuestion(container, combined);
          appendUserBubble(combined, container, null);
          scrollBottom(panel, true);
          sessionTurnCounts.set(sessionId, (sessionTurnCounts.get(sessionId) ?? 0) + 1);
          break;
        }

        case "goal_progress": {
          // The /goal evaluator judged the condition not yet met; the agent keeps
          // working. Drop a compact divider with the reason and bump the chip.
          finalizeSegment();
          appendGoalDivider(container, "progress", data);
          sessionGoals.set(sessionId, Object.assign({}, sessionGoals.get(sessionId) || {}, {
            active: true, achieved: false, condition: data.condition,
            turns: data.turns, max_turns: data.max_turns, last_reason: data.reason,
          }));
          for (const p of panelsForSession(sessionId)) renderGoalChip(p);
          break;
        }

        case "goal_achieved": {
          finalizeSegment();
          appendGoalDivider(container, "achieved", data);
          sessionGoals.set(sessionId, { active: false, achieved: true, condition: data.condition, turns: data.turns, last_reason: data.reason });
          for (const p of panelsForSession(sessionId)) renderGoalChip(p);
          break;
        }

        case "goal_stopped": {
          // The autonomous loop stopped (turn cap or evaluation failure) but the
          // goal stays set. Show the reason; resync the chip from the server.
          finalizeSegment();
          appendGoalDivider(container, "stopped", data);
          refreshGoal(sessionId);
          break;
        }

        case "done":
          // Stamp the reply time onto the turn's final assistant bubble (next to
          // its copy button). segBubble is the live final text segment; fall back
          // to the last assistant bubble if the turn ended on a tool block.
          if (data && data.duration_ms != null) {
            const b = segBubble || lastAssistantBubbleIn(container);
            if (b) setReplyTime(b, data.duration_ms);
          }
          break;
      }
  }

  // consume drains one SSE Response, applying each event. Returns "done" when
  // the turn completed, "reload" when the server asked us to re-sync from
  // history (its replay buffer was trimmed), or "ended" when the stream closed
  // without a terminal event (a dropped connection — the caller reconnects).
  async function consume(res) {
    for await (const { event, data, id } of parseSSE(res)) {
      if (id > lastSeq) lastSeq = id;
      if (event === "reload") return "reload";
      processStreamEvent(event, data);
      if (event === "done") return "done";
    }
    return "ended";
  }

  // reconnectStream re-attaches to an in-flight turn after the connection drops,
  // replaying the frames it missed. It retries with capped backoff so a brief
  // proxy/Wi-Fi blip is invisible, until the turn finishes, the server reports it
  // already completed (204 → reload from history), the user Stops, or we give up.
  async function reconnectStream() {
    setSessionStatus(sessionId, "reconnecting…");
    let delay = 1000;
    let deadline = Date.now() + 60000; // up to ~60s of consecutive failures
    while (!sessionStopped.has(sessionId)) {
      await sleep(delay);
      if (sessionStopped.has(sessionId)) return "stopped";
      let res;
      try {
        ctrl = new AbortController();
        sessionAbortCtrls.set(sessionId, ctrl);
        res = await apiFetch(`/api/sessions/${sessionId}/messages/stream?from=${lastSeq}`, { signal: ctrl.signal });
      } catch (e) {
        if (sessionStopped.has(sessionId) || e.name === "AbortError") return "stopped";
        if (Date.now() > deadline) return "exhausted";
        delay = Math.min(delay * 2, 8000);
        continue;
      }
      if (res.status === 204) return "reload";   // turn already finished server-side
      if (!res.ok) {
        if (Date.now() > deadline) return "exhausted";
        delay = Math.min(delay * 2, 8000);
        continue;
      }
      // Reconnected — resume streaming. Reset the backoff window so a connection
      // that keeps making progress (even if flaky) is never abandoned.
      delay = 1000;
      deadline = Date.now() + 60000;
      setSessionStatus(sessionId, "streaming…");
      try {
        const out = await consume(res);
        if (out === "done" || out === "reload") return out;
        setSessionStatus(sessionId, "reconnecting…"); // "ended": dropped again
      } catch (e) {
        if (sessionStopped.has(sessionId) || e.name === "AbortError") return "stopped";
        setSessionStatus(sessionId, "reconnecting…");
      }
    }
    return "stopped";
  }

  let outcome;
  try {
    try {
      const res = await apiFetch(`/api/sessions/${sessionId}/messages`, {
        method: "POST",
        body: JSON.stringify({ prompt, client_id: CLIENT_ID, ...(filePaths.length > 0 && { files: filePaths }) }),
        signal: ctrl.signal,
      });
      if (!res.ok) {
        const txt = await res.text();
        appendErrorBubble(tr("app.error.httpStatus", { status: res.status, text: txt }), container);
        outcome = "error";
      } else {
        AgentDebug.start(sessionId);
        outcome = await consume(res);
      }
    } catch (e) {
      // An AbortError means the user hit Stop (we abort our own controller).
      // Anything else is a network/connection drop → transparently reconnect.
      if (e.name === "AbortError" || sessionStopped.has(sessionId)) outcome = "stopped";
      else outcome = await reconnectStream();
    }
    // The initial stream can also close without a terminal event (server still
    // working, connection cut mid-flight): treat it as a drop and reconnect.
    if (outcome === "ended") outcome = await reconnectStream();

    if (outcome === "reload") {
      finalizeSegment();
      skipTurnCount = true;
      await rerenderSessionFromHistory(sessionId);
    } else if (outcome === "exhausted") {
      finalizeSegment();
      appendErrorBubble(tr("app.error.lostConnection"), container);
    } else if (outcome === "stopped") {
      finalizeSegment();
      appendErrorBubble(tr("app.error.stopped"), container);
    }
  } finally {
    finalizeSegment();
    // Steering notes appended to the question bubble stay there: the ones the
    // model consumed mid-turn match the server's persisted "[Sent while working]"
    // fold, and any that ran as a follow-up were already moved out by steer_turn.
    AgentDebug.end();
    // Clean up any still-pending tool dots (e.g. on cancel).
    for (const { block: b } of [...pendingTools, ...innerPending]) {
      const dot = b.querySelector(".tool-dot");
      if (dot) dot.classList.remove("pending");
      refreshToolGroup(b.closest(".tool-group"));
    }
    clearLiveActions(sessionId);
    sessionAbortCtrls.delete(sessionId);
    sessionStopped.delete(sessionId);
    sessionSending.delete(sessionId);
    setSessionBusy(sessionId, false);
    sessionStatus.delete(sessionId);
    applySessionUI(sessionId);
    // A reply finished: ping the user if they navigated away (different session
    // or backgrounded window). "done"/"reload" mean a reply is ready; "stopped",
    // "error" and "exhausted" do not (the user was present, or there's no reply).
    if (outcome === "done" || outcome === "reload") notifyChatReply(sessionId, lastReplyText);
    if (outcome === "done" || outcome === "reload") fetchSuggestion(sessionId);
    // A finished turn may have changed files, git state or produced results.
    if (sessionId === activeSessionId && window.EnvPanel) EnvPanel.refresh();
    // Track turn count so appendNewPushTurns knows where to start. The history
    // re-render path already set it authoritatively, so skip the bump there.
    if (!skipTurnCount) sessionTurnCounts.set(sessionId, (sessionTurnCounts.get(sessionId) ?? 0) + 1);
    refreshSessionsFor(sessionId);
    // Catch any filesystem changes the turn made that didn't surface a
    // `file_changed` event (e.g. folders created/removed via the Bash tool).
    if (sessionId === activeSessionId) scheduleFoldersRefresh();
    // On a completed reply, land the user at the beginning of the final message —
    // the answer to their question — skipping any intermediate multi-agent/tool
    // output above it, rather than leaving them at the end of a long answer. Only
    // when they were still following at the bottom (panel._stick); if they scrolled
    // up mid-stream to read earlier content, leave their position untouched.
    if (outcome === "done" && panel._stick && lastReplyBubble) revealReplyStart(panel, lastReplyBubble);
    else scrollBottom(panel);
    scheduleReplyNav(panel);
  }
}

// ─── Slash commands ───────────────────────────────────────────────────────────

// Built-in commands are handled directly in handleSlashCommand below.
// User commands are loaded lazily from /api/user-commands and live in
// userSlashCommands. They expand to a prompt template that is then sent
// to the agent as a normal message (see invokeUserCommand).
// Each builtin carries a `kind` naming the slash-menu section it appears under
// (see SLASH_SECTIONS). The array order is irrelevant for display — the menu
// groups by `kind` and sorts each section (common keeps COMMON_ORDER, the rest
// are alphabetical), so just give a new command the right `kind`. The array is
// grouped by section here only for readability.
const BUILTIN_SLASH_COMMANDS = [
  // Common — most-used; rendered in the curated COMMON_ORDER, not alphabetical.
  { cmd: "/help",          args: "",           desc: "Show available commands", kind: "common", builtin: true },
  { cmd: "/compress",      args: "",           desc: "Trigger context compression before the next model call", kind: "common", builtin: true },
  { cmd: "/init",          args: "",           desc: "Analyze the repo and write a starter AGENT.md", kind: "common", builtin: true },
  { cmd: "/cost",          args: "",           desc: "Alias for /usage", kind: "common", builtin: true },
  { cmd: "/memory",        args: "[review]",   desc: tr("slash.memory"), kind: "common", builtin: true },
  { cmd: "/unlock",        args: "",           desc: tr("slash.unlock"), kind: "common", builtin: true },
  { cmd: "/rollback",      args: "[N|all]",    desc: "Undo recent settings changes (revert the last one, N of them, or all)", kind: "common", builtin: true },
  // Session — actions/info about the current conversation.
  { cmd: "/status",        args: "",           desc: "Show current session info", kind: "session", builtin: true },
  { cmd: "/usage",         args: "",           desc: "Show this session's token usage and estimated cost", kind: "session", builtin: true },
  { cmd: "/recap",         args: "",           desc: "Summarise the current session", kind: "session", builtin: true },
  { cmd: "/mode",          args: "[name]",    desc: tr("slash.mode"), kind: "session", builtin: true },
  { cmd: "/fork",          args: "",           desc: "Branch a new session inheriting this conversation's full context", kind: "session", builtin: true },
  { cmd: "/spawn",         args: "<name> [@squad]: <task>", desc: "Start a fresh session (empty context) in this folder; text after ':' is a task run in the background; omit @squad to let the router pick", kind: "session", builtin: true },
  { cmd: "/btw",           args: "<question>", desc: "Ask a quick side question — not saved to the conversation", kind: "session", builtin: true },
  { cmd: "/export",        args: "[filename]", desc: "Export the conversation as a Markdown file", kind: "session", builtin: true },
  { cmd: "/plan",          args: "[task]",     desc: "Research and propose a step-by-step plan without making changes", kind: "session", builtin: true },
  // Automation — recurring / scheduled prompts.
  { cmd: "/loop",          args: "<spec> <prompt>", desc: "Re-run a prompt in this session on a timer (/loop stop, /loop list)", kind: "automation", builtin: true },
  { cmd: "/schedule",      args: "<spec> <prompt>", desc: "Durable routine on a cron/interval (/schedule list|remove <id>|run <id>)", kind: "automation", builtin: true },
  { cmd: "/watch",         args: "<server> <event> [json]: <instructions>", desc: tr("slash.watch"), kind: "automation", builtin: true },
  { cmd: "/goal",          args: "<condition>", desc: "Keep working across turns until a condition is met (/goal shows status, /goal clear stops)", kind: "automation", builtin: true },
  // Skills — skill-playbook management.
  { cmd: "/create-skill",  args: "[name]",     desc: "Create a new skill playbook with agent guidance", kind: "skills", builtin: true },
  { cmd: "/update-skill",  args: "<name>",     desc: "Update an existing skill playbook with agent guidance", kind: "skills", builtin: true },
];
const BUILTIN_NAMES = new Set(BUILTIN_SLASH_COMMANDS.map(c => c.cmd.slice(1)));

// Slash-menu sections, rendered top-to-bottom in this order with a header per
// non-empty section. The FIRST section ("common") keeps the hand-curated
// COMMON_ORDER below; every other section (and the trailing user-commands
// section) sorts alphabetically by command name. To add a builtin command, set
// its `kind` above to one of these section keys (or add a new {key,label} here)
// — it then lands under the right header, sorted, with no change to
// renderSlashMenu. Keep this list and the docs ("/" command menu in CLAUDE.md)
// in sync.
const SLASH_SECTIONS = [
  { key: "common",     label: "Common" },
  { key: "session",    label: "Session" },
  { key: "automation", label: "Automation" },
  { key: "skills",     label: "Skills" },
];
// Fixed (non-alphabetical) order for the "common" section — most-used commands
// first. A "common" command not listed here sorts after these, alphabetically.
const COMMON_ORDER = ["/help", "/compress", "/init", "/cost", "/memory", "/unlock", "/rollback"];

// sortSlashSection orders one section's rows: the "common" section follows the
// curated COMMON_ORDER (importance, not A→Z); every other section is A→Z by cmd.
function sortSlashSection(key, rows) {
  if (key === "common") {
    return rows.slice().sort((a, b) => {
      const ia = COMMON_ORDER.indexOf(a.cmd), ib = COMMON_ORDER.indexOf(b.cmd);
      return (ia < 0 ? COMMON_ORDER.length : ia) - (ib < 0 ? COMMON_ORDER.length : ib)
          || a.cmd.localeCompare(b.cmd);
    });
  }
  return rows.slice().sort((a, b) => a.cmd.localeCompare(b.cmd));
}

// buildHelpBody renders the /help output as Markdown, using the SAME sections,
// order, and sort as the slash menu (renderSlashMenu) — generated from
// BUILTIN_SLASH_COMMANDS so the two can never drift. Each section gets a bold
// sub-heading; the "common" section follows COMMON_ORDER, every other section is
// alphabetical, and user commands trail under their own heading.
function buildHelpBody() {
  const line = item => {
    const args = item.args ? ` ${item.args}` : "";
    const desc = item.desc ? ` — ${item.desc}` : "";
    return `- \`${item.cmd}${args}\`${desc}`;
  };
  const parts = [];
  for (const sec of SLASH_SECTIONS) {
    const rows = sortSlashSection(sec.key, BUILTIN_SLASH_COMMANDS.filter(c => (c.kind || "common") === sec.key));
    if (rows.length) parts.push(`**${sec.label}**\n\n` + rows.map(line).join("\n"));
  }
  if (userSlashCommands.length) {
    const rows = userSlashCommands.map(userCommandAsMenuEntry).sort((a, b) => a.cmd.localeCompare(b.cmd));
    parts.push("**User commands**\n\n" + rows.map(line).join("\n"));
  }
  return parts.join("\n\n") +
    "\n\nTip: start a line with `#` to append a one-line memory to the project AGENT.md.";
}

let userSlashCommands = []; // { name, description, args, prompt }
let userCommandsLoaded = false;
let userCommandsListeners = [];

async function loadUserCommands() {
  try {
    const r = await apiFetch("/api/user-commands");
    if (!r.ok) { userSlashCommands = []; return; }
    const j = await r.json();
    userSlashCommands = Array.isArray(j.commands) ? j.commands : [];
  } catch (_) {
    userSlashCommands = [];
  } finally {
    userCommandsLoaded = true;
    userCommandsListeners.forEach(fn => { try { fn(userSlashCommands); } catch (_) {} });
  }
}

function getUserCommands() { return userSlashCommands.slice(); }
function onUserCommandsChanged(fn) { userCommandsListeners.push(fn); }

function userCommandAsMenuEntry(uc) {
  return {
    cmd: "/" + uc.name,
    args: uc.args || "",
    desc: uc.description || "",
    builtin: false,
  };
}

// The slash menu lives in the focused pane's composer (the user is typing
// there). All slash helpers resolve elements through fp().els.
let slashMenuFocusIdx = -1;
// The shared #slash-menu element doubles as the bang ("!") shell completion
// menu. menuMode tracks which content it currently holds so the keydown nav
// and selection logic dispatch correctly.
let menuMode = "slash"; // "slash" | "bang" | "at"
let bangReqSeq = 0;      // guards against out-of-order completion responses
let atReqSeq = 0;        // same, for "@file" reference completion
// atMenuState tracks the in-progress "@" reference so a chosen candidate
// replaces exactly its path token: { panel, tokenStart, pathLen }.
let atMenuState = null;

// appendSlashHeader adds a (non-selectable) section header row. It deliberately
// does NOT carry the .slash-menu-item class, so keyboard nav (which queries
// .slash-menu-item) skips it.
function appendSlashHeader(sm, label) {
  const h = document.createElement("div");
  h.className = "slash-menu-section";
  h.textContent = label;
  sm.appendChild(h);
}

// appendSlashRow renders one selectable command row.
function appendSlashRow(sm, item) {
  const row = document.createElement("div");
  row.className = "slash-menu-item" + (item.builtin ? "" : " is-user");
  row.dataset.value = item.cmd + (item.args ? " " : "");
  row.innerHTML =
    `<span class="slash-menu-cmd">${escHtml(item.cmd)}</span>` +
    (item.args ? `<span class="slash-menu-args">${escHtml(item.args)}</span>` : "") +
    `<span class="slash-menu-desc">${escHtml(item.desc)}</span>`;
  row.addEventListener("mousedown", e => {
    e.preventDefault(); // keep textarea focus
    selectSlashCommand(item.cmd + (item.args ? " " : ""));
  });
  sm.appendChild(row);
}

function renderSlashMenu(prefix) {
  menuMode = "slash";
  const panel = fp();
  if (!panel) return;
  const sm = panel.els.slashMenu;
  const p = prefix.toLowerCase();
  const matchPrefix = c => p === "/" || c.cmd.toLowerCase().startsWith(p);
  const builtinMatches = BUILTIN_SLASH_COMMANDS.filter(matchPrefix);
  const userMatches = userSlashCommands.map(userCommandAsMenuEntry).filter(matchPrefix);

  if (builtinMatches.length === 0 && userMatches.length === 0 && p !== "/") {
    hideSlashMenu();
    return;
  }
  sm.innerHTML = "";

  // "+ Add command" header row — always present, opens the inline modal.
  const add = document.createElement("div");
  add.className = "slash-menu-item slash-menu-add";
  add.innerHTML = `<span class="slash-menu-add-icon">+</span><span class="slash-menu-add-label">Add command</span>`;
  add.addEventListener("mousedown", e => {
    e.preventDefault();
    hideSlashMenu();
    openUserCommandModal(null);
  });
  sm.appendChild(add);

  // Builtin commands grouped by section (SLASH_SECTIONS order); "common" keeps
  // its curated order, the rest are alphabetical. Empty sections are skipped.
  for (const sec of SLASH_SECTIONS) {
    const rows = sortSlashSection(sec.key, builtinMatches.filter(c => (c.kind || "common") === sec.key));
    if (!rows.length) continue;
    appendSlashHeader(sm, sec.label);
    rows.forEach(item => appendSlashRow(sm, item));
  }

  // User commands always come last, under their own header, alphabetically.
  if (userMatches.length) {
    userMatches.sort((a, b) => a.cmd.localeCompare(b.cmd));
    appendSlashHeader(sm, "User commands");
    userMatches.forEach(item => appendSlashRow(sm, item));
  }

  slashMenuFocusIdx = -1;
  sm.removeAttribute("hidden");
  sm.scrollTop = 0; // start from the top each time the menu is shown
  panel.els.slashBtn.classList.add("active");
}

function hideSlashMenu() {
  // Hide the slash menu in every pane (only one is ever open, but the focused
  // pane may have changed between open and hide).
  for (const p of panels) {
    p.els.slashMenu.setAttribute("hidden", "");
    p.els.slashBtn.classList.remove("active");
  }
  slashMenuFocusIdx = -1;
}

function updateSlashMenuFocus() {
  const panel = fp();
  if (!panel) return;
  const items = panel.els.slashMenu.querySelectorAll(".slash-menu-item");
  items.forEach((it, i) => it.classList.toggle("focused", i === slashMenuFocusIdx));
  if (slashMenuFocusIdx >= 0 && items[slashMenuFocusIdx]) {
    items[slashMenuFocusIdx].scrollIntoView({ block: "nearest" });
  }
}

function selectSlashCommand(text) {
  const panel = fp();
  if (!panel) return;
  panel.els.prompt.value = text;
  panel.els.prompt.setSelectionRange(text.length, text.length);
  panel.els.prompt.focus();
  hideSlashMenu();
  autoGrowPrompt(panel);
}

// ─── Bang ("!") shell-escape ───────────────────────────────────────────────

// renderBangMenu fetches bash-like completions for the line typed after "!"
// and renders them into the shared slash-menu element. Stale responses (the
// user kept typing) are dropped via bangReqSeq.
async function renderBangMenu(panel, val) {
  const line = val.slice(1);
  if (line === "") { hideSlashMenu(); return; } // bare "!" — don't dump every command
  const seq = ++bangReqSeq;
  const q = new URLSearchParams({ line });
  if (panel.sessionId) q.set("session", panel.sessionId);
  let data;
  try {
    const res = await apiFetch(`/api/complete?${q.toString()}`);
    data = await res.json();
  } catch { return; }
  if (seq !== bangReqSeq) return;                  // superseded by a newer keystroke
  if (panel.els.prompt.value !== val) return;      // input changed while awaiting
  const cands = data.candidates || [];
  if (!cands.length) { hideSlashMenu(); return; }
  const prefix = "!" + line.slice(0, data.start || 0);
  const sm = panel.els.slashMenu;
  sm.innerHTML = "";
  menuMode = "bang";
  cands.forEach(c => {
    const row = document.createElement("div");
    row.className = "slash-menu-item";
    row.dataset.value = prefix + c;
    row.innerHTML = `<span class="slash-menu-cmd">${escHtml(c)}</span>`;
    row.addEventListener("mousedown", e => { e.preventDefault(); applyBangCompletion(panel, prefix + c); });
    sm.appendChild(row);
  });
  slashMenuFocusIdx = -1;
  sm.removeAttribute("hidden");
}

// applyBangCompletion splices a chosen completion into the composer and
// re-triggers completion (so e.g. completing a directory shows its contents).
function applyBangCompletion(panel, full) {
  panel.els.prompt.value = full;
  panel.els.prompt.setSelectionRange(full.length, full.length);
  panel.els.prompt.focus();
  hideSlashMenu();
  autoGrowPrompt(panel);
  if (full.endsWith("/")) renderBangMenu(panel, full);
}

// ─── "@file" reference completion ──────────────────────────────────────────

// atTokenAtCaret returns the path part of the "@" reference being typed
// immediately before the caret (start of buffer or after whitespace, so emails
// are excluded), or null when the caret is not inside such a token. The empty
// string is a valid result (caret right after a bare "@").
function atTokenAtCaret(el) {
  const upto = el.value.slice(0, el.selectionStart);
  const m = upto.match(/(?:^|\s)@(\S*)$/);
  return m ? m[1] : null;
}

// renderAtMenu fetches filesystem completions for the "@" reference at the
// caret and renders them into the shared slash-menu element.
async function renderAtMenu(panel) {
  const el = panel.els.prompt;
  const pathTok = atTokenAtCaret(el);
  if (pathTok === null) { hideSlashMenu(); return; }
  const tokenStart = el.selectionStart - pathTok.length; // index just after "@"
  const seq = ++atReqSeq;
  const q = new URLSearchParams({ path: pathTok });
  if (panel.sessionId) q.set("session", panel.sessionId);
  let data;
  try {
    const res = await apiFetch(`/api/complete-file?${q.toString()}`);
    data = await res.json();
  } catch { return; }
  if (seq !== atReqSeq) return;                 // superseded by a newer keystroke
  if (atTokenAtCaret(el) !== pathTok) return;   // input/caret changed while awaiting
  const cands = data.candidates || [];
  if (!cands.length) { hideSlashMenu(); return; }
  const sm = panel.els.slashMenu;
  sm.innerHTML = "";
  menuMode = "at";
  atMenuState = { panel, tokenStart, pathLen: pathTok.length };
  cands.forEach(c => {
    const row = document.createElement("div");
    row.className = "slash-menu-item";
    row.dataset.value = c;
    row.innerHTML = `<span class="slash-menu-cmd">@${escHtml(c)}</span>`;
    row.addEventListener("mousedown", e => { e.preventDefault(); applyAtCompletion(panel, c); });
    sm.appendChild(row);
  });
  slashMenuFocusIdx = -1;
  sm.removeAttribute("hidden");
}

// applyAtCompletion replaces the in-progress "@" reference's path token with the
// chosen candidate and re-triggers completion when a directory was picked.
function applyAtCompletion(panel, cand) {
  const st = atMenuState;
  if (!st) return;
  const el = panel.els.prompt;
  const before = el.value.slice(0, st.tokenStart);
  const after = el.value.slice(st.tokenStart + st.pathLen);
  el.value = before + cand + after;
  const caret = before.length + cand.length;
  el.setSelectionRange(caret, caret);
  el.focus();
  hideSlashMenu();
  autoGrowPrompt(panel);
  if (cand.endsWith("/")) renderAtMenu(panel); // drill into the directory
}

// runBangCommand executes a "!" shell command against a pane's session and
// renders the output as a local (non-streamed, non-persisted) bash block.
async function runBangCommand(command, panel) {
  command = command.trim();
  if (!command) return;
  if (!panel.sessionId) await newChat(panel);
  if (!panel.sessionId) return;
  const sessionId = panel.sessionId;
  const container = getContainer(sessionId);
  mountInPanel(panel, sessionId);
  appendUserBubble("!" + command, container);
  const block = appendBashBlock(container, command);
  scrollBottom(panel, true);
  try {
    const res = await apiFetch(`/api/sessions/${sessionId}/bash`, {
      method: "POST",
      body: JSON.stringify({ command }),
    });
    const data = await res.json();
    if (!res.ok) setBashBlockOutput(block, data.error || `error ${res.status}`, "");
    else {
      setBashBlockOutput(block, data.output || "", data.dir || "");
      // The command may have moved the cwd ("!cd") or created/removed files;
      // keep the Folders panel in sync either way.
      if (sessionId === activeSessionId) refreshFoldersPanel();
    }
  } catch (e) {
    setBashBlockOutput(block, "error: " + e, "");
  }
  scrollBottom(panel, true);
}

// runHashMemory appends a one-line memory ("#<text>") to the project AGENT.md
// resolved from the pane's working directory. It does not start a chat or send
// anything to the agent — symmetric with the "!" shell-escape.
async function runHashMemory(text, panel) {
  text = text.trim();
  if (!text) return;
  const base = panel.sessionId
    ? `/api/sessions/${panel.sessionId}/agentmd/append`
    : `/api/agentmd/append`;
  try {
    const res = await apiFetch(base, {
      method: "POST",
      body: JSON.stringify({ text }),
    });
    const data = await res.json();
    if (!res.ok) appendCommandBubble(data.error || `error ${res.status}`, true, panel);
    else {
      appendCommandBubble(`Saved to \`${data.path}\``, false, panel);
      refreshFoldersPanel();
    }
  } catch (e) {
    appendCommandBubble("error: " + e, true, panel);
  }
}

// appendBashBlock renders the command header + a pending output area.
function appendBashBlock(container, command) {
  const row = document.createElement("div");
  row.className = "msg-row";
  const block = document.createElement("div");
  block.className = "bash-block";
  const head = document.createElement("div");
  head.className = "bash-block-cmd";
  head.textContent = "$ " + command;
  const out = document.createElement("pre");
  out.className = "bash-block-out";
  out.textContent = "…";
  block.appendChild(head);
  block.appendChild(out);
  row.appendChild(block);
  if (container) container.appendChild(row);
  return block;
}

// setBashBlockOutput fills in a bash block's output and (optional) cwd footer.
function setBashBlockOutput(block, output, dir) {
  const out = block.querySelector(".bash-block-out");
  if (out) out.textContent = output || "(no output)";
  if (dir) {
    let foot = block.querySelector(".bash-block-cwd");
    if (!foot) {
      foot = document.createElement("div");
      foot.className = "bash-block-cwd";
      block.appendChild(foot);
    }
    foot.textContent = dir;
  }
}

// appendCommandBubble renders a local (non-streamed) reply for slash commands
// into a pane. Defaults to the focused pane when none is supplied.
function appendCommandBubble(text, isError = false, panel) {
  panel = panel || fp();
  const sessionId = panel ? panel.sessionId : null;
  const container = sessionId ? getContainer(sessionId) : (panel && panel.els.transcript);
  if (panel && sessionId) mountInPanel(panel, sessionId);
  const row = document.createElement("div");
  row.className = "msg-row";
  const bubble = document.createElement("div");
  if (isError) {
    bubble.className = "bubble-error";
    bubble.textContent = text;
  } else {
    bubble.className = "bubble-assistant rendered";
    renderMarkdown(bubble, text);
  }
  row.appendChild(bubble);
  if (container) container.appendChild(row);
  scrollBottom(panel, true);
}

// appendAsideBlock renders a labelled, live-only "aside" card (used by /btw and
// /recap) with a pending body, and returns the body element so the caller can
// fill it once the answer arrives. Asides are not persisted, so they are not
// re-rendered on reload.
function appendAsideBlock(container, label) {
  const row = document.createElement("div");
  row.className = "msg-row";
  const wrap = document.createElement("div");
  wrap.className = "aside-block";
  const head = document.createElement("div");
  head.className = "aside-head";
  head.textContent = label;
  const body = document.createElement("div");
  body.className = "aside-body bubble-assistant rendered";
  body.textContent = "…";
  wrap.appendChild(head);
  wrap.appendChild(body);
  row.appendChild(wrap);
  if (container) container.appendChild(row);
  return body;
}

// resolveAsideBlock fills an aside body with the final answer (markdown) or an
// error message.
function resolveAsideBlock(bodyEl, text, isError) {
  if (!bodyEl) return;
  if (isError) {
    bodyEl.className = "aside-body bubble-error";
    bodyEl.textContent = text;
  } else {
    bodyEl.className = "aside-body bubble-assistant rendered";
    renderMarkdown(bodyEl, text);
  }
}

// downloadTextBlob saves an in-memory string to the user's machine as a file
// (used by /export). Mirrors downloadHostFile but for client-generated content.
function downloadTextBlob(text, name, mime) {
  const blob = new Blob([text], { type: (mime || "text/plain") + ";charset=utf-8" });
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = name || "export.txt";
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

// conversationToMarkdown renders persisted turns ({user_text, assistant_text,
// at}) as a single Markdown document for /export.
function conversationToMarkdown(title, turns) {
  const lines = [`# ${title}`, ""];
  turns.forEach((t, i) => {
    let when = "";
    if (t.at) { try { when = new Date(t.at).toLocaleString(I18N && I18N.locale); } catch (_) {} }
    lines.push(`## Turn ${i + 1}${when ? " — " + when : ""}`, "");
    lines.push("**You:**", "", (t.user_text || "").trim() || "_(no text)_", "");
    lines.push("**Omnis:**", "", (t.assistant_text || "").trim() || "_(no response)_", "");
    lines.push("");
  });
  return lines.join("\n");
}

// formatUsageReport turns the /usage-estimate payload into a Markdown summary
// for /usage and /cost.
function formatUsageReport(u) {
  let nf;
  try { nf = new Intl.NumberFormat(I18N && I18N.locale); } catch (_) { nf = new Intl.NumberFormat(); }
  const used = u.tokens_used || 0;
  const win = u.window_tokens || 0;
  const pct = win ? Math.round((used / win) * 100) : 0;
  const budget = typeof u.budget === "number" ? u.budget : 0;
  const lines = [
    "**Session usage**",
    "",
    `- Context window: ${nf.format(used)} / ${nf.format(win)} tokens (${pct}%)`,
    `- Prompt tokens (cumulative): ${nf.format(u.prompt_total || 0)}`,
    `- Output tokens (cumulative): ${nf.format(u.output_total || 0)}`,
    `- Estimated cost: $${budget.toFixed(4)}`,
  ];
  const agents = u.agents || {};
  const names = Object.keys(agents);
  if (names.length) {
    names.sort((a, b) => (agents[b].cost || 0) - (agents[a].cost || 0));
    lines.push("", "**By agent**", "");
    names.forEach(n => {
      const a = agents[n] || {};
      lines.push(`- \`${n}\`: ${nf.format(a.prompt || 0)} in / ${nf.format(a.output || 0)} out — $${(a.cost || 0).toFixed(4)}`);
    });
  }
  return lines.join("\n");
}

// Substitute $1..$N positional args and $* (all args joined) in a user
// command's prompt template. When the template has no placeholders and
// the user supplied args, the args are appended on a new line so simple
// shortcuts (`/review` → "Review the diff") still pass extra context.
function applyUserCommandTemplate(promptTemplate, argText) {
  const argText_ = argText || "";
  const args = argText_ ? argText_.split(/\s+/) : [];
  const hasPlaceholder = /\$\d|\$\*/.test(promptTemplate);
  let out = promptTemplate
    .replace(/\$\*/g, argText_)
    .replace(/\$(\d+)/g, (_, n) => args[parseInt(n, 10) - 1] || "");
  if (!hasPlaceholder && argText_) out = out + "\n\n" + argText_;
  return out;
}

// splitSpecPrompt separates a schedule spec from the prompt (mirrors
// scheduler.SplitSpecPrompt in Go): the spec is a quoted string (for multi-word
// specs like "in 90m" or a cron expr) or the first whitespace token; the rest is
// the prompt.
function splitSpecPrompt(s) {
  s = (s || "").trim();
  if (!s) return ["", ""];
  const q = s[0];
  if (q === '"' || q === "'") {
    const end = s.indexOf(q, 1);
    if (end >= 0) return [s.slice(1, end), s.slice(end + 1).trim()];
    return [s.replace(/^['"]|['"]$/g, ""), ""];
  }
  const m = s.match(/\s/);
  if (m) return [s.slice(0, m.index), s.slice(m.index).trim()];
  return [s, ""];
}

// scheduleListMarkdown renders /loop and /schedule list output.
function scheduleListMarkdown(jobs, filt) {
  filt = filt || {};
  let rows = Array.isArray(jobs) ? jobs : [];
  if (filt.kind) rows = rows.filter(j => j.kind === filt.kind);
  if (filt.sessionId) rows = rows.filter(j => j.session_id === filt.sessionId);
  if (!rows.length) return tr("schedule.none");
  const lines = rows.map(j => {
    const state = j.enabled ? "on" : "off";
    const next = j.next_run ? new Date(j.next_run).toLocaleString(I18N.locale) : "—";
    let p = (j.prompt || "").split("\n").map(l => l.trim()).find(Boolean) || "";
    if (p.length > 80) p = p.slice(0, 80) + "…";
    return `- \`${j.id}\` · **${j.kind}** · \`${j.spec}\` · [${state}] · ${tr("schedule.next")} ${next}\n  ${p}`;
  });
  return `**${tr("schedule.title")}**\n\n` + lines.join("\n");
}

// handleWatchCommand implements /watch <server> <event> [json-arguments]:
// <instructions>: a standing MCP event subscription that runs the instructions
// in a new session for each batch of events. Bare /watch opens Settings →
// Automation, where the subscriptions are listed.
async function handleWatchCommand(argPart, panel) {
  if (!argPart) {
    if (window.Settings && typeof window.Settings.openSection === "function") window.Settings.openSection("automation");
    return;
  }
  const w = parseWatchCommand(argPart);
  if (w.error) {
    appendCommandBubble(tr("watch.err." + w.error), true, panel);
    return;
  }
  try {
    const res = await apiFetch("/api/event-subscriptions", {
      method: "POST",
      body: JSON.stringify({ server: w.server, event: w.event, arguments: w.arguments, instructions: w.instructions }),
    });
    const j = await res.json().catch(() => ({}));
    if (!res.ok) { appendCommandBubble(j.error || `error ${res.status}`, true, panel); return; }
    appendCommandBubble(tr("watch.created", { server: w.server, event: w.event, id: (j.subscription && j.subscription.id) || "" }), false, panel);
  } catch (err) { appendCommandBubble(String(err), true, panel); }
}

// handleSchedulerCommand implements /loop and /schedule: create, list, stop,
// remove, run. Backed by the /api/schedules routes.
async function handleSchedulerCommand(cmd, argPart, panel) {
  const first = (argPart.split(/\s+/)[0] || "").toLowerCase();

  if (argPart === "" || first === "list") {
    try {
      const res = await apiFetch("/api/schedules");
      const j = await res.json();
      const filt = cmd === "loop" ? { kind: "loop", sessionId: panel.sessionId } : {};
      appendCommandBubble(scheduleListMarkdown(j.jobs, filt), false, panel);
    } catch (err) { appendCommandBubble(String(err), true, panel); }
    return;
  }

  if (cmd === "loop" && (first === "stop" || first === "off")) {
    if (!panel.sessionId) { appendCommandBubble("No active session — start a chat first.", true, panel); return; }
    try {
      const res = await apiFetch("/api/schedules");
      const j = await res.json();
      const loops = (j.jobs || []).filter(x => x.kind === "loop" && x.session_id === panel.sessionId);
      for (const lp of loops) await apiFetch(`/api/schedules/${lp.id}`, { method: "DELETE" });
      appendCommandBubble(tr("schedule.stopped", { count: loops.length }), false, panel);
    } catch (err) { appendCommandBubble(String(err), true, panel); }
    return;
  }

  if (cmd === "schedule" && (first === "remove" || first === "run")) {
    const id = argPart.slice(first.length).trim();
    if (!id) { appendCommandBubble(`Usage: /schedule ${first} <id>`, true, panel); return; }
    try {
      if (first === "remove") {
        const res = await apiFetch(`/api/schedules/${encodeURIComponent(id)}`, { method: "DELETE" });
        appendCommandBubble(res.ok ? tr("schedule.removed", { id }) : tr("schedule.notFound", { id }), !res.ok, panel);
      } else {
        const res = await apiFetch(`/api/schedules/${encodeURIComponent(id)}/run`, { method: "POST" });
        appendCommandBubble(res.ok ? tr("schedule.running", { id }) : tr("schedule.notFound", { id }), !res.ok, panel);
      }
    } catch (err) { appendCommandBubble(String(err), true, panel); }
    return;
  }

  if (cmd === "loop" && !panel.sessionId) {
    appendCommandBubble("No active session — start a chat first.", true, panel);
    return;
  }
  const [spec, prompt] = splitSpecPrompt(argPart);
  if (!spec || !prompt) {
    appendCommandBubble(tr("schedule.usage", { cmd }), true, panel);
    return;
  }
  const body = { kind: cmd, spec, prompt };
  if (cmd === "loop") body.session_id = panel.sessionId;
  try {
    const res = await apiFetch("/api/schedules", { method: "POST", body: JSON.stringify(body) });
    const j = await res.json();
    if (!res.ok) { appendCommandBubble(j.error || `error ${res.status}`, true, panel); return; }
    const next = j.next_run ? new Date(j.next_run).toLocaleString(I18N.locale) : "—";
    appendCommandBubble(tr("schedule.created", { kind: cmd, id: j.id, next }), false, panel);
  } catch (err) { appendCommandBubble(String(err), true, panel); }
}

// Words accepted as `/goal clear` (Claude Code parity), mirroring goal.IsClearAlias.
const GOAL_CLEAR_ALIASES = new Set(["clear", "stop", "off", "reset", "none", "cancel"]);

// handleGoalCommand implements /goal: set / status / clear a session completion
// goal. Setting one records it server-side then sends the condition as a normal
// turn; the producer loop keeps working until the evaluator says it is met.
async function handleGoalCommand(argPart, panel) {
  if (!panel.sessionId) {
    appendCommandBubble(tr("goal.noSession"), true, panel);
    return;
  }
  const sid = panel.sessionId;
  const arg = argPart.trim();

  // "/goal" with no argument — show status.
  if (arg === "") {
    try {
      const res = await apiFetch(`/api/sessions/${sid}/goal`);
      const g = await res.json();
      appendCommandBubble(goalStatusMarkdown(g), false, panel);
    } catch (err) { appendCommandBubble(String(err), true, panel); }
    return;
  }

  // "/goal clear" (and aliases) — stop the goal.
  if (GOAL_CLEAR_ALIASES.has(arg.toLowerCase())) {
    try {
      const res = await apiFetch(`/api/sessions/${sid}/goal`, { method: "DELETE" });
      const j = await res.json().catch(() => ({}));
      appendCommandBubble(j.cleared ? tr("goal.cleared") : tr("goal.noneActive"), false, panel);
    } catch (err) { appendCommandBubble(String(err), true, panel); }
    refreshGoal(sid);
    return;
  }

  // "/goal <condition>" — record it, then send the condition as the first turn.
  try {
    const res = await apiFetch(`/api/sessions/${sid}/goal`, {
      method: "POST", body: JSON.stringify({ condition: arg }),
    });
    const j = await res.json().catch(() => ({}));
    if (!res.ok) { appendCommandBubble(j.error || `error ${res.status}`, true, panel); return; }
    refreshGoal(sid);
    panel.els.prompt.value = arg;
    autoGrowPrompt(panel);
    await sendMessage(panel);
  } catch (err) { appendCommandBubble(String(err), true, panel); }
}

// goalStatusMarkdown renders the `/goal` (no-arg) status reply.
function goalStatusMarkdown(g) {
  if (!g || (!g.active && !g.achieved)) {
    return tr("goal.statusNone");
  }
  const cond = g.condition || "";
  if (g.achieved) {
    return tr("goal.statusAchieved", { turns: g.turns }) +
      `\n\n- ${tr("goal.condition")}: ${cond}` +
      (g.last_reason ? `\n- ${tr("goal.evaluator")}: ${g.last_reason}` : "");
  }
  const mins = g.duration_ms ? Math.max(1, Math.round(g.duration_ms / 60000)) : 0;
  return tr("goal.statusActive", { turns: g.turns, max: g.max_turns, mins }) +
    `\n\n- ${tr("goal.condition")}: ${cond}` +
    (g.last_reason ? `\n- ${tr("goal.latest")}: ${g.last_reason}` : "");
}

async function handleSlashCommand(raw, panel) {
  panel = panel || fp();
  if (!panel) return;
  const trimmed = raw.trim();
  const spaceIdx = trimmed.indexOf(" ");
  const cmdPart = spaceIdx >= 0 ? trimmed.slice(0, spaceIdx) : trimmed;
  const argPart = spaceIdx >= 0 ? trimmed.slice(spaceIdx + 1).trim() : "";
  const cmd = cmdPart.slice(1).toLowerCase();

  // User-defined commands take precedence over the unknown-command path.
  // They cannot shadow built-ins (enforced server-side via reservedNames).
  if (!BUILTIN_NAMES.has(cmd)) {
    const uc = userSlashCommands.find(c => c.name.toLowerCase() === cmd);
    if (uc) {
      const expanded = applyUserCommandTemplate(uc.prompt, argPart).trim();
      if (!expanded) {
        appendCommandBubble(`Command \`/${cmd}\` expanded to an empty prompt.`, true, panel);
        return;
      }
      panel.els.prompt.value = expanded;
      autoGrowPrompt(panel);
      await sendMessage(panel);
      return;
    }
  }

  switch (cmd) {
    case "help": {
      appendCommandBubble(buildHelpBody(), false, panel);
      break;
    }

    case "status": {
      const sid = panel.sessionId || "none";
      appendCommandBubble(
        `**Session status**\n\n- Session: \`${sid}\``,
        false, panel
      );
      break;
    }

    case "unlock": {
      const note = window.VaultUnlock ? await VaultUnlock.openByUser() : "";
      if (note) appendCommandBubble(note, false, panel);
      break;
    }

    case "rollback": {
      // Undo recent settings changes made via chat / the Settings panel.
      // "/rollback" → last change; "/rollback N" → N changes; "/rollback all".
      const arg = argPart.trim().toLowerCase();
      let bodyObj = {};
      if (arg === "all") {
        bodyObj = { all: true };
      } else if (arg) {
        const n = parseInt(arg, 10);
        if (!isNaN(n) && n > 0) bodyObj = { steps: n };
      }
      try {
        const res = await apiFetch(`/api/settings/rollback`, {
          method: "POST",
          body: JSON.stringify(bodyObj),
        });
        const d = await res.json().catch(() => ({}));
        if (!res.ok) {
          appendCommandBubble(d.error || "Rollback failed.", true, panel);
          return;
        }
        if (!d.reverted || d.reverted.length === 0) {
          appendCommandBubble("Nothing to undo — no recent settings changes recorded.", false, panel);
          return;
        }
        const lines = d.reverted.map(r =>
          `- ${r.action === "deleted" ? "removed" : "restored"} **${r.label || r.path}**`);
        let msg = `**Reverted ${d.batches} settings change${d.batches === 1 ? "" : "s"}:**\n\n` + lines.join("\n");
        msg += `\n\n${d.remaining} change${d.remaining === 1 ? "" : "s"} still undoable.`;
        if (d.reloaded) msg += " Config reloaded.";
        appendCommandBubble(msg, false, panel);
      } catch (err) {
        appendCommandBubble(String(err), true, panel);
      }
      break;
    }

    case "create-skill": {
      openSkillNameModal("Create skill", argPart.trim(), (name) => {
        sendSkillPrompt(
          `Create a new skill called "${name}". Load the skill-creator skill and guide me through defining it interactively.`,
          panel
        );
      });
      break;
    }

    case "update-skill": {
      openSkillNameModal("Update skill", argPart.trim(), (name) => {
        sendSkillPrompt(
          `Update the skill "${name}". Load the skill-creator skill and help me revise it.`,
          panel
        );
      });
      break;
    }

    case "init": {
      let prompt;
      try {
        const res = await apiFetch("/api/agentmd/init-prompt");
        const d = await res.json();
        prompt = d.prompt;
      } catch (err) {
        appendCommandBubble(String(err), true, panel);
        return;
      }
      if (!prompt) {
        appendCommandBubble("Could not load the /init prompt.", true, panel);
        return;
      }
      appendCommandBubble("Initializing AGENT.md — the agent will analyze the repo and write the file.", false, panel);
      await sendSkillPrompt(prompt, panel);
      break;
    }

    case "compress": {
      if (!panel.sessionId) {
        appendCommandBubble("No active session — start a chat first.", true, panel);
        return;
      }
      try {
        const res = await apiFetch(`/api/sessions/${panel.sessionId}/compact`, {
          method: "POST",
        });
        if (!res.ok) {
          const d = await res.json();
          appendCommandBubble(d.error || "compress request failed", true, panel);
          return;
        }
        appendCommandBubble("Context compression queued — runs before the next model call.", false, panel);
      } catch (err) {
        appendCommandBubble(String(err), true, panel);
      }
      break;
    }

    case "btw": {
      const question = argPart.trim();
      if (!question) {
        appendCommandBubble("Usage: `/btw <question>` — ask a quick side question.", true, panel);
        return;
      }
      if (!panel.sessionId) {
        appendCommandBubble("No active session — start a chat first.", true, panel);
        return;
      }
      const sessionId = panel.sessionId;
      mountInPanel(panel, sessionId);
      const body = appendAsideBlock(getContainer(sessionId), "btw: " + question);
      scrollBottom(panel, true);
      try {
        const res = await apiFetch(`/api/sessions/${sessionId}/btw`, {
          method: "POST",
          body: JSON.stringify({ question }),
        });
        const d = await res.json();
        if (!res.ok) { resolveAsideBlock(body, d.error || `error ${res.status}`, true); return; }
        resolveAsideBlock(body, d.answer || "(no answer)", false);
      } catch (err) {
        resolveAsideBlock(body, String(err), true);
      }
      scrollBottom(panel, true);
      break;
    }

    case "recap": {
      if (!panel.sessionId) {
        appendCommandBubble("No active session — start a chat first.", true, panel);
        return;
      }
      const sessionId = panel.sessionId;
      mountInPanel(panel, sessionId);
      const body = appendAsideBlock(getContainer(sessionId), "recap");
      scrollBottom(panel, true);
      try {
        const res = await apiFetch(`/api/sessions/${sessionId}/recap`, { method: "POST" });
        const d = await res.json();
        if (!res.ok) { resolveAsideBlock(body, d.error || `error ${res.status}`, true); return; }
        resolveAsideBlock(body, d.recap || "(no recap)", false);
      } catch (err) {
        resolveAsideBlock(body, String(err), true);
      }
      scrollBottom(panel, true);
      break;
    }

    case "mode": {
      if (!permModeInfo(panel)) {
        appendCommandBubble("No active session — start a chat first.", true, panel);
        return;
      }
      if (!argPart) { openPermModeMenu(panel); break; }
      const want = argPart.toLowerCase();
      const follow = ["follow", "config", "settings", "none", "default-config"].includes(want);
      const found = window.PermMode.MODES.find(m => m.toLowerCase() === want);
      if (!follow && !found) {
        appendCommandBubble(tr("permmode.bad", { mode: argPart, modes: window.PermMode.MODES.join(", ") }), true, panel);
        break;
      }
      const ok = await setPermMode(panel, follow ? "" : found);
      if (ok) {
        const info = permModeInfo(panel);
        appendCommandBubble(tr("permmode.set", { mode: permModeName(info ? info.effective : found) }), false, panel);
      }
      break;
    }

    case "fork": {
      if (!panel.sessionId) {
        appendCommandBubble("No active session — start a chat first.", true, panel);
        return;
      }
      // Branch a brand-new session that inherits the whole current conversation,
      // then switch to it (mirrors Claude Code's /fork). The original is left
      // untouched, so you can explore a different direction without losing it.
      await forkConversation(panel.sessionId, 0, "", { full: true });
      break;
    }

    case "spawn": {
      if (!panel.sessionId) {
        appendCommandBubble("No active session — start a chat first.", true, panel);
        return;
      }
      // /spawn <name> [@squad]: <task> — create a fresh session (empty context)
      // rooted in this session's working directory. Grammar: split on the first
      // ":"; the text before it is the header (an "@word" token in it is the
      // squad, the remaining words are the multi-word name), and the text after
      // it is an optional initial task the new session runs in the background.
      // No ":" ⇒ no task (idle session). Omit "@squad" to let the Omnis router
      // pick the best-suited squad. Unlike /fork, no conversation is copied.
      const spawnUsage =
        "Usage: `/spawn <name> [@squad]: <task>` — e.g. " +
        "`/spawn parser tests @coding: add unit tests for the tokenizer`. " +
        "The name is required; `@squad` is optional (omit to let the router pick); " +
        "text after `:` is an optional starting task.";
      const rawSpawn = argPart.trim();
      if (!rawSpawn) {
        appendCommandBubble(spawnUsage, true, panel);
        return;
      }
      const spawnColon = rawSpawn.indexOf(":");
      const spawnHeader = (spawnColon >= 0 ? rawSpawn.slice(0, spawnColon) : rawSpawn).trim();
      const spawnPrompt = spawnColon >= 0 ? rawSpawn.slice(spawnColon + 1).trim() : "";
      // Pull the optional @squad out of the header; the rest is the name.
      let spawnSquad = "";
      const spawnNameToks = [];
      for (const tok of spawnHeader.split(/\s+/).filter(Boolean)) {
        if (!spawnSquad && tok.length > 1 && tok[0] === "@") {
          spawnSquad = tok.slice(1).toLowerCase();
          continue;
        }
        spawnNameToks.push(tok);
      }
      const spawnName = spawnNameToks.join(" ");
      if (!spawnName) {
        appendCommandBubble(spawnUsage, true, panel);
        return;
      }
      // A typed @squad must be a real squad — error (don't silently reroute) so
      // a typo is obvious. An unknown/offline squad list skips this (server also
      // validates); omitting @squad lets the router pick.
      if (spawnSquad && availableSquads.length &&
          !availableSquads.some(s => (s.name || "").toLowerCase() === spawnSquad)) {
        const names = availableSquads.map(s => s.name).join(", ");
        appendCommandBubble(
          `Unknown squad \`${spawnSquad}\`. Available: ${names}. Omit \`@squad\` to let the router pick.`,
          true, panel);
        return;
      }
      try {
        const res = await apiFetch(`/api/sessions/${encodeURIComponent(panel.sessionId)}/spawn`, {
          method: "POST",
          body: JSON.stringify({ name: spawnName, squad: spawnSquad, prompt: spawnPrompt }),
        });
        const d = await res.json().catch(() => ({}));
        if (!res.ok) {
          appendCommandBubble(d.error || "Could not spawn session.", true, panel);
          return;
        }
        let msg = `Spawned session **${spawnName}**`;
        if (d.routed) msg += " — the router will assign it to the best squad";
        else if (d.squad) msg += ` on the \`${d.squad}\` squad`;
        msg += spawnPrompt
          ? ". It's working on the task in the background — the result will be delivered back into this session when it's ready."
          : " — it's idle and waiting in the sidebar.";
        appendCommandBubble(msg, false, panel);
      } catch (err) {
        appendCommandBubble(String(err), true, panel);
      }
      break;
    }

    case "plan": {
      // Prompt-level plan mode: a templated message that asks the agent to
      // research and propose a plan without making changes. Sent like a normal
      // turn (mirrors a user command); it is NOT enforced by the permission
      // layer (see /plan note in the docs).
      const task = argPart.trim();
      const prompt =
        "Enter plan mode. Research the codebase and context as needed, then produce a " +
        "clear, step-by-step plan. Do NOT modify any files, run mutating commands, or make " +
        "changes yet — only investigate and propose the plan for review." +
        (task ? `\n\nTask: ${task}` : "");
      panel.els.prompt.value = prompt;
      autoGrowPrompt(panel);
      await sendMessage(panel);
      break;
    }

    case "loop":
    case "schedule": {
      await handleSchedulerCommand(cmd, argPart.trim(), panel);
      break;
    }

    case "watch": {
      await handleWatchCommand(argPart.trim(), panel);
      break;
    }

    case "goal": {
      await handleGoalCommand(argPart.trim(), panel);
      break;
    }

    case "export": {
      if (!panel.sessionId) {
        appendCommandBubble("No active session — start a chat first.", true, panel);
        return;
      }
      try {
        const res = await apiFetch(`/api/sessions/${panel.sessionId}/messages`);
        if (!res.ok) { appendCommandBubble(`export failed (${res.status})`, true, panel); return; }
        const j = await res.json();
        const turns = Array.isArray(j.turns) ? j.turns : [];
        if (!turns.length) { appendCommandBubble("Nothing to export yet.", true, panel); return; }
        let title;
        try { title = paneTabTitle(panel.sessionId); } catch (_) { title = panel.sessionId; }
        const md = conversationToMarkdown(title || panel.sessionId, turns);
        const stem = (argPart.trim() || `omnis-${panel.sessionId}`)
          .replace(/[^\w.-]+/g, "-").replace(/-+/g, "-").replace(/^-|-$/g, "") || "omnis-export";
        const name = stem.toLowerCase().endsWith(".md") ? stem : stem + ".md";
        downloadTextBlob(md, name, "text/markdown");
        appendCommandBubble(`Exported ${turns.length} turn${turns.length === 1 ? "" : "s"} to \`${name}\`.`, false, panel);
      } catch (err) {
        appendCommandBubble(String(err), true, panel);
      }
      break;
    }

    case "memory": {
      // The focused session's collection; a draft tab ⇒ the collection picked
      // in its picker; an editor tab ⇒ General. "/memory review" opens the
      // clean-up review instead of the list.
      const col = (!panel.sessionId && isDraft(panel.activeTab))
        ? (panel._pickerCollection || draftDefaultCollection() || GENERAL_COLLECTION)
        : await memoryCollectionOf(panel.sessionId);
      if (/^review$/i.test(argPart)) openMemoryReview(col);
      else openCollectionMemory(col);
      break;
    }

    case "usage":
    case "cost": {
      if (!panel.sessionId) {
        appendCommandBubble("No active session — start a chat first.", true, panel);
        return;
      }
      try {
        const res = await apiFetch(`/api/sessions/${panel.sessionId}/usage-estimate`);
        if (!res.ok) { appendCommandBubble(`usage request failed (${res.status})`, true, panel); return; }
        const u = await res.json();
        appendCommandBubble(formatUsageReport(u), false, panel);
      } catch (err) {
        appendCommandBubble(String(err), true, panel);
      }
      break;
    }

    default:
      appendCommandBubble(`Unknown command: \`/${cmd}\` — try \`/help\``, true, panel);
  }
}

// ─── User command modal ─────────────────────────────────────────────────────
// Inline modal opened from the slash menu's "+ Add command" row and from
// the Settings → User Commands section (via window.UserCommands.openModal).
// State tracks which command, if any, is being edited.

let userCmdModalState = { editing: null, onSaved: null };

function openUserCommandModal(existing, opts) {
  userCmdModalState = { editing: existing || null, onSaved: (opts && opts.onSaved) || null };
  const isEdit = !!existing;
  els.userCmdTitle.textContent = isEdit ? tr("usercmd.editTitle") : tr("usercmd.addTitle");
  els.userCmdName.value = isEdit ? existing.name : "";
  els.userCmdDesc.value = isEdit ? (existing.description || "") : "";
  els.userCmdArgs.value = isEdit ? (existing.args || "") : "";
  els.userCmdPrompt.value = isEdit ? (existing.prompt || "") : "";
  els.userCmdError.hidden = true;
  els.userCmdError.textContent = "";
  els.userCmdOverlay.removeAttribute("hidden");
  // Focus first empty field for fastest entry.
  setTimeout(() => {
    if (!els.userCmdName.value) els.userCmdName.focus();
    else els.userCmdPrompt.focus();
  }, 0);
}

function closeUserCommandModal() {
  els.userCmdOverlay.setAttribute("hidden", "");
  userCmdModalState = { editing: null, onSaved: null };
}

function showUserCmdError(msg) {
  els.userCmdError.textContent = msg;
  els.userCmdError.hidden = false;
}

async function saveUserCommandFromModal() {
  const name = els.userCmdName.value.trim();
  const description = els.userCmdDesc.value.trim();
  const args = els.userCmdArgs.value.trim();
  const prompt = els.userCmdPrompt.value;

  if (!name) { showUserCmdError("Name is required."); return; }
  if (!/^[a-zA-Z0-9_-]{1,40}$/.test(name)) {
    showUserCmdError("Name must be 1–40 chars of letters, digits, '-' or '_'.");
    return;
  }
  if (BUILTIN_NAMES.has(name.toLowerCase())) {
    showUserCmdError(`/${name} is a built-in command.`);
    return;
  }
  if (!prompt.trim()) { showUserCmdError("Prompt is required."); return; }

  const body = JSON.stringify({ name, description, args, prompt });
  const original = userCmdModalState.editing && userCmdModalState.editing.name;
  const url = original
    ? `/api/user-commands/${encodeURIComponent(original)}`
    : "/api/user-commands";
  const method = original ? "PUT" : "POST";

  els.userCmdSave.disabled = true;
  try {
    const r = await apiFetch(url, { method, body });
    if (!r.ok) {
      let msg = `Save failed (${r.status})`;
      try { const j = await r.json(); if (j.error) msg = j.error; } catch (_) {}
      showUserCmdError(msg);
      return;
    }
    const j = await r.json();
    userSlashCommands = Array.isArray(j.commands) ? j.commands : userSlashCommands;
    userCommandsListeners.forEach(fn => { try { fn(userSlashCommands); } catch (_) {} });
    const cb = userCmdModalState.onSaved;
    closeUserCommandModal();
    if (cb) try { cb(); } catch (_) {}
  } catch (err) {
    showUserCmdError(String(err));
  } finally {
    els.userCmdSave.disabled = false;
  }
}

async function deleteUserCommand(name) {
  const r = await apiFetch(`/api/user-commands/${encodeURIComponent(name)}`, { method: "DELETE" });
  if (!r.ok) {
    let msg = `Delete failed (${r.status})`;
    try { const j = await r.json(); if (j.error) msg = j.error; } catch (_) {}
    throw new Error(msg);
  }
  const j = await r.json();
  userSlashCommands = Array.isArray(j.commands) ? j.commands : userSlashCommands;
  userCommandsListeners.forEach(fn => { try { fn(userSlashCommands); } catch (_) {} });
}

// Expose a tiny façade so the Settings sections can drive the same modal and CRUD
// without duplicating fetch logic.
window.UserCommands = {
  list: getUserCommands,
  refresh: loadUserCommands,
  onChanged: onUserCommandsChanged,
  openModal: openUserCommandModal,
  remove: deleteUserCommand,
  builtins: () => BUILTIN_SLASH_COMMANDS.slice(),
};

// ─── Context browser ─────────────────────────────────────────────────────────

const _ctxFolderIcon = `<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z"/></svg>`;
const _ctxFileIcon  = `<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M13 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V9z"/><polyline points="13 2 13 9 20 9"/></svg>`;
const _ctxBackIcon  = `<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><polyline points="15 18 9 12 15 6"/></svg>`;

function _ctxFmtSize(b) {
  if (b < 1024) return b + " B";
  if (b < 1048576) return (b / 1024).toFixed(1) + " KB";
  return (b / 1048576).toFixed(1) + " MB";
}

function _ctxSyncFooter() {
  const n = ctxBrowserSelected.size;
  els.ctxBrowserCount.textContent = n === 0 ? "No files selected" : `${n} file${n === 1 ? "" : "s"} selected`;
  els.ctxBrowserAdd.disabled = n === 0;
}

async function _ctxLoad(path) {
  const url = path ? `/api/browse?path=${encodeURIComponent(path)}` : "/api/browse";
  let data;
  try {
    const res = await apiFetch(url);
    if (!res.ok) return;
    data = await res.json();
  } catch (e) {
    console.error("browse error:", e);
    return;
  }

  els.ctxBrowserPath.textContent = data.path;
  els.ctxBrowserList.innerHTML = "";

  if (data.parent) {
    const li = document.createElement("li");
    li.className = "ctx-browser-item is-dir";
    li.innerHTML = `<span class="ctx-browser-item-icon">${_ctxBackIcon}</span><span class="ctx-browser-item-name">..</span>`;
    li.addEventListener("click", () => _ctxLoad(data.parent));
    els.ctxBrowserList.appendChild(li);
  }

  for (const e of (data.entries || [])) {
    const li = document.createElement("li");
    const sel = ctxBrowserSelected.has(e.path);
    li.className = `ctx-browser-item${e.is_dir ? " is-dir" : ""}${sel ? " selected" : ""}`;

    if (e.is_dir) {
      li.innerHTML = `<span class="ctx-browser-item-icon">${_ctxFolderIcon}</span><span class="ctx-browser-item-name">${e.name}</span>`;
      li.addEventListener("click", () => _ctxLoad(e.path));
    } else {
      li.innerHTML = `<span class="ctx-browser-item-icon">${_ctxFileIcon}</span><span class="ctx-browser-item-name">${e.name}</span><span class="ctx-browser-item-size">${_ctxFmtSize(e.size)}</span>`;
      li.addEventListener("click", () => {
        if (ctxBrowserSelected.has(e.path)) {
          ctxBrowserSelected.delete(e.path);
          li.classList.remove("selected");
        } else {
          ctxBrowserSelected.set(e.path, { name: e.name, path: e.path, size: e.size });
          li.classList.add("selected");
        }
        _ctxSyncFooter();
      });
    }
    els.ctxBrowserList.appendChild(li);
  }
}

async function openCtxBrowser() {
  ctxBrowserSelected.clear();
  _ctxSyncFooter();
  els.ctxBrowserOverlay.removeAttribute("hidden");
  await _ctxLoad("");
}

function closeCtxBrowser() {
  els.ctxBrowserOverlay.setAttribute("hidden", "");
  ctxBrowserSelected.clear();
}

// ─── Event listeners ─────────────────────────────────────────────────────────

// "New Chat" in the sidebar opens a new session in the focused pane.
els.newChat.addEventListener("click", () => openNewChatDraft());

// Squad picker dropdown — chevron next to the New Chat button toggles
// a menu that picks which squad future sessions use. The menu is hidden
// outright when only the default squad exists.
els.squadToggle.addEventListener("click", (e) => {
  e.stopPropagation();
  if (els.squadMenu.hidden) openSquadMenu();
  else closeSquadMenu();
});
els.squadMenu.addEventListener("click", (e) => e.stopPropagation());
document.addEventListener("click", () => {
  closeSquadMenu();
  for (const p of panels) { closePickerSquadMenu(p); closePickerCollectionMenu(p); }
});
document.addEventListener("keydown", (e) => {
  if (e.key !== "Escape") return;
  if (!els.squadMenu.hidden) closeSquadMenu();
  for (const p of panels) { closePickerSquadMenu(p); closePickerCollectionMenu(p); }
});

// ─── Hover tooltips (data-tip) ────────────────────────────────────────────────
// A single body-appended `#tip-layer` element renders every `[data-tip]`
// tooltip. Because it is `position: fixed`, it escapes the sidebar /
// session-list `overflow` clipping and sits above every panel — fixing the
// case where an action-button tooltip was masked by the surrounding panel.
// Placement is *above* the target by default, flipping below only when the
// target sits too close to the viewport top to fit. `.model-status-dot` keeps
// its dedicated CSS pseudo tooltip, so it is excluded here.
function initTooltips() {
  const layer = document.createElement("div");
  layer.id = "tip-layer";
  document.body.appendChild(layer);

  let current = null; // the [data-tip] element the tooltip is tracking
  let pending = null; // timer of a delayed tooltip (data-tip-delay)

  function place() {
    if (!current) return;
    // Reset to the top-left BEFORE measuring. The layer is shrink-to-fit
    // (width:auto + max-width), so its width depends on the room to the right of
    // its current `left`. A stale `left` near the right edge (e.g. the bottom-
    // right assistant FAB) would squeeze the box and make the text wrap onto far
    // more lines than it should — measuring at left:0 always yields the true
    // max-width-capped width. (Synchronous style writes force layout, not paint,
    // so the box never visibly jumps.)
    layer.style.left = "0px";
    layer.style.top = "0px";
    const r = current.getBoundingClientRect();
    const tw = layer.offsetWidth;
    const th = layer.offsetHeight;
    const gap = 8;
    const vw = window.innerWidth;
    const vh = window.innerHeight;

    // Prefer above; flip below when there isn't room near the top.
    let below = false;
    let top = r.top - th - gap;
    if (top < 4) { below = true; top = r.bottom + gap; }
    if (below && top + th > vh - 4) { below = false; top = r.top - th - gap; }
    layer.classList.toggle("below", below);

    // Centre horizontally over the target, clamped to the viewport.
    const center = r.left + r.width / 2;
    let left = center - tw / 2;
    left = Math.max(4, Math.min(left, vw - tw - 4));
    layer.style.left = left + "px";
    layer.style.top = top + "px";

    // Keep the arrow pointing at the target's centre even after clamping.
    const arrowX = Math.max(8, Math.min(center - left, tw - 8));
    layer.style.setProperty("--tip-arrow-x", arrowX + "px");
  }

  function show(el) {
    clearTimeout(pending);
    pending = null;
    current = el;
    layer.textContent = el.getAttribute("data-tip") || "";
    layer.classList.remove("below");
    place();
    layer.classList.add("show");
  }
  function hide() {
    clearTimeout(pending);
    pending = null;
    current = null;
    layer.classList.remove("show");
  }

  document.addEventListener("pointerover", (e) => {
    const el = e.target.closest && e.target.closest("[data-tip]");
    if (!el || el.classList.contains("model-status-dot")) { if (current) hide(); return; }
    if (el === current) return;
    // data-tip-delay (ms): show only once the pointer has rested on the element
    // that long, so a pointer merely passing over it raises nothing. The element
    // is tracked meanwhile, so leaving it (or a scroll / click) cancels the wait.
    const delay = parseInt(el.getAttribute("data-tip-delay"), 10);
    if (delay > 0) {
      hide();
      current = el;
      pending = setTimeout(() => {
        pending = null;
        if (current === el && el.isConnected) show(el);
      }, delay);
      return;
    }
    show(el);
  });
  document.addEventListener("pointerout", (e) => {
    if (!current) return;
    const to = e.relatedTarget;
    if (to && to.closest && to.closest("[data-tip]") === current) return;
    hide();
  });
  // Any layout shift invalidates the cached rect — drop the tooltip.
  window.addEventListener("scroll", hide, true);
  window.addEventListener("resize", hide);
  document.addEventListener("click", hide, true);
}
initTooltips();

// The composer, attach menu, prompt keys, drag-and-drop, cancel, slash button,
// context ring and composer-resize listeners are wired per-pane in
// attachPaneHandlers (each pane owns its own copy of these elements). A few
// document-level fallbacks below close per-pane flyouts on an outside click.

// Clicks outside any attach menu close every open one.
document.addEventListener("click", () => {
  for (const p of panels) p.els.attachMenu.setAttribute("hidden", "");
});

// ─── Skill name modal ────────────────────────────────────────────────────────
// Lightweight single-field modal used by /create-skill and /update-skill.
// On submit it calls the provided onConfirm(name) callback.

const SKILL_NAME_RE = /^[a-z0-9][a-z0-9._-]{0,62}$/;
let skillNameModalCallback = null;

function openSkillNameModal(title, prefill, onConfirm) {
  skillNameModalCallback = onConfirm;
  els.skillNameTitle.textContent = title;
  els.skillNameInput.value = prefill || "";
  els.skillNameError.hidden = true;
  els.skillNameError.textContent = "";
  els.skillNameOverlay.removeAttribute("hidden");
  setTimeout(() => els.skillNameInput.focus(), 0);
}

function closeSkillNameModal() {
  els.skillNameOverlay.setAttribute("hidden", "");
  skillNameModalCallback = null;
}

function confirmSkillNameModal() {
  const name = els.skillNameInput.value.trim();
  if (!name) {
    els.skillNameError.textContent = tr("app.skill.nameRequired");
    els.skillNameError.hidden = false;
    return;
  }
  if (!SKILL_NAME_RE.test(name)) {
    els.skillNameError.textContent = tr("app.skill.nameInvalid");
    els.skillNameError.hidden = false;
    return;
  }
  const cb = skillNameModalCallback;
  closeSkillNameModal();
  if (cb) cb(name);
}

// Sends a pre-crafted prompt to a pane's session (creating one if needed).
async function sendSkillPrompt(prompt, panel) {
  panel = panel || fp();
  if (!panel) return;
  if (!panel.sessionId) await newChat(panel);
  if (!panel.sessionId) return;
  panel.els.prompt.value = prompt;
  autoGrowPrompt(panel);
  await sendMessage(panel);
}

els.skillNameClose.addEventListener("click", closeSkillNameModal);
els.skillNameCancel.addEventListener("click", closeSkillNameModal);
els.skillNameStart.addEventListener("click", confirmSkillNameModal);
els.skillNameOverlay.addEventListener("click", (e) => {
  if (e.target === els.skillNameOverlay) closeSkillNameModal();
});
els.skillNameInput.addEventListener("keydown", (e) => {
  if (e.key === "Enter") { e.preventDefault(); confirmSkillNameModal(); }
  if (e.key === "Escape") { e.preventDefault(); closeSkillNameModal(); }
});
document.addEventListener("keydown", (e) => {
  if (!els.skillNameOverlay.hasAttribute("hidden") && e.key === "Escape") {
    e.preventDefault();
    closeSkillNameModal();
  }
});

// User command modal handlers
els.userCmdClose.addEventListener("click", closeUserCommandModal);
els.userCmdCancel.addEventListener("click", closeUserCommandModal);
els.userCmdOverlay.addEventListener("click", (e) => {
  if (e.target === els.userCmdOverlay) closeUserCommandModal();
});
els.userCmdSave.addEventListener("click", saveUserCommandFromModal);
document.addEventListener("keydown", (e) => {
  if (!els.userCmdOverlay.hasAttribute("hidden") && e.key === "Escape") {
    e.preventDefault();
    closeUserCommandModal();
  }
});

// Context browser event handlers
els.ctxBrowserClose.addEventListener("click", closeCtxBrowser);
els.ctxBrowserCancel.addEventListener("click", closeCtxBrowser);
els.ctxBrowserOverlay.addEventListener("click", (e) => {
  if (e.target === els.ctxBrowserOverlay) closeCtxBrowser();
});
els.ctxBrowserAdd.addEventListener("click", async () => {
  if (!ctxBrowserSelected.size) return;
  const panel = fp();
  if (!panel) { closeCtxBrowser(); return; }
  if (!panel.sessionId) await newChat(panel);
  if (!panel.sessionId) { closeCtxBrowser(); return; }
  const sid = panel.sessionId;
  for (const f of ctxBrowserSelected.values()) addAttachment(sid, f);
  renderAttachmentsUI(sid);
  closeCtxBrowser();
});

// (file upload, paste, drag-and-drop and cancel are wired per-pane in
// attachPaneHandlers via uploadPickedFiles.)

function updateEditModeBtn() {
  // The Enter-key mode is a global preference; reflect it on every pane.
  for (const p of panels) {
    p.els.editModeBtn.classList.toggle("active", !sendOnEnter);
    p.els.editModeBtn.dataset.tip = sendOnEnter
      ? "Edit mode: switch to Enter=new line, Ctrl+Enter=send"
      : "Send mode: switch to Enter=send, Ctrl+Enter=new line";
    const lbl = p.els.attachEditMode?.querySelector(".attach-editmode-label");
    if (lbl) lbl.textContent = sendOnEnter ? tr("composer.enterSends") : tr("composer.enterNewline");
    applyComposerPlaceholder(p);
  }
}
// Any mousedown outside the open menu closes it — except on the slash button
// (whose own click toggles the menu) and inside the prompt textarea (so clicking
// to reposition the caret while filtering keeps it open). This also means
// clicking a sibling composer control (context ring, send, attach…) closes it.
document.addEventListener("mousedown", (e) => {
  const open = panels.find(p => !p.els.slashMenu.hasAttribute("hidden"));
  if (!open) return;
  if (open.els.slashMenu.contains(e.target)) return;
  if (open.els.slashBtn.contains(e.target)) return;
  if (open.els.prompt.contains(e.target)) return;
  hideSlashMenu();
});

// ─── Composer resize ─────────────────────────────────────────────────────────

// Minimum height of the EDITOR (textarea/prompt-stack) in manual-resize mode —
// --composer-h now sizes the editor, not the whole wrap (which auto-grows for
// attachments + actions). ~1 text lines: 1*1.5em(15px) + 20px padding + 2px
// border + 8 px padding ≈ 45px.
const COMPOSER_MIN_H  = 45;
const COMPOSER_H_KEY  = "agent_toolkit_composer_h";
const MAX_AUTO_LINES  = 10;

let composerDragging       = false;
let composerDragStartY     = 0;
let composerDragStartH     = 0;
let composerManuallyResized = false;

// Composer height is a global CSS var shared by every pane's composer.
function setComposerHeight(h) {
  const clamped = Math.max(COMPOSER_MIN_H, h);
  document.documentElement.style.setProperty("--composer-h", clamped + "px");
  localStorage.setItem(COMPOSER_H_KEY, clamped + "px");
  if (!composerManuallyResized) {
    composerManuallyResized = true;
    for (const p of panels) {
      p.els.composerWrap.classList.add("is-manual");
      p.els.prompt.style.height = "";
    }
  }
}

function autoGrowPrompt(panel) {
  panel = panel || fp();
  if (!panel) return;
  renderPromptHighlight(panel);
  // Every programmatic text change (clear after send, prefill) passes here, so
  // the Send/Steer/Stop button follows the text without an input event.
  setSendButtonMode(panel);
  if (composerManuallyResized) return;
  const el = panel.els.prompt;
  const cs = getComputedStyle(el);
  const lineH  = parseFloat(cs.lineHeight);
  const padY   = parseFloat(cs.paddingTop) + parseFloat(cs.paddingBottom);
  const maxH   = lineH * MAX_AUTO_LINES + padY;
  el.style.height = "auto";
  const natural = Math.min(el.scrollHeight, maxH);
  el.style.height = natural + "px";
  el.style.overflowY = el.scrollHeight > maxH ? "auto" : "hidden";
}

// ─── Prompt suggestions ──────────────────────────────────────────────────────
// After a reply the server predicts the user's next message
// (GET /api/sessions/:id/suggestion, cached server-side per turn count). It is
// shown as the composer's placeholder — the browser hides it on the first
// keystroke — and Tab copies it into the composer. Never sent automatically.

const SUGGEST_PREF_KEY = "agent_toolkit_prompt_suggestions";
const SUGGEST_RETRIES = 3;       // attempts while the server still reports busy
const SUGGEST_RETRY_MS = 1000;
const sessionSuggestion = new Map(); // sessionId → suggested text
const suggestSeq = new Map();        // sessionId → latest request sequence

function suggestionsEnabled() {
  try { return localStorage.getItem(SUGGEST_PREF_KEY) !== "0"; } catch (_) { return true; }
}

function isSessionBusy(id) {
  return sessionSending.has(id) || remoteBusy.has(id);
}

// activeSuggestion is the suggestion a pane may show right now, or "".
function activeSuggestion(panel) {
  const id = panel && panel.sessionId;
  if (!id || !suggestionsEnabled() || archivedSessions.has(id) || isSessionBusy(id)) return "";
  return sessionSuggestion.get(id) || "";
}

function defaultComposerPlaceholder() {
  return sendOnEnter ? tr("composer.placeholder") : tr("composer.placeholderCtrl");
}

// composerPlaceholder is the single source of truth for the composer hint.
function composerPlaceholder(panel) {
  const id = panel && panel.sessionId;
  if (id && archivedSessions.has(id)) return tr("composer.archivedPlaceholder");
  return activeSuggestion(panel) || defaultComposerPlaceholder();
}

function applyComposerPlaceholder(panel) {
  if (!panel || !panel.els || !panel.els.prompt) return;
  panel.els.prompt.placeholder = composerPlaceholder(panel);
  if (panel.els.composerWrap) panel.els.composerWrap.classList.toggle("has-suggestion", !!activeSuggestion(panel));
}

function repaintSuggestion(sessionId) {
  for (const p of panelsForSession(sessionId)) applyComposerPlaceholder(p);
}

// clearSuggestion drops a session's suggestion and invalidates any in-flight fetch.
function clearSuggestion(sessionId) {
  if (!sessionId) return;
  suggestSeq.set(sessionId, (suggestSeq.get(sessionId) || 0) + 1);
  if (sessionSuggestion.delete(sessionId)) repaintSuggestion(sessionId);
}

// fetchSuggestion asks the server for the session's suggestion when some pane
// shows it. Retries while the server still holds the turn (busy); a newer request
// or a clear supersedes a late answer.
async function fetchSuggestion(sessionId) {
  if (!sessionId || !suggestionsEnabled() || archivedSessions.has(sessionId)) return;
  if (panelsForSession(sessionId).length === 0) return;
  const seq = (suggestSeq.get(sessionId) || 0) + 1;
  suggestSeq.set(sessionId, seq);
  for (let attempt = 0; attempt < SUGGEST_RETRIES; attempt++) {
    if (attempt > 0) await new Promise(r => setTimeout(r, SUGGEST_RETRY_MS));
    if (suggestSeq.get(sessionId) !== seq) return;
    let data;
    try {
      const res = await apiFetch(`/api/sessions/${sessionId}/suggestion`);
      if (!res.ok) return;
      data = await res.json();
    } catch (_) { return; }
    if (suggestSeq.get(sessionId) !== seq) return;
    if (data && data.busy) continue;
    const text = (data && typeof data.suggestion === "string") ? data.suggestion.trim() : "";
    if (text) sessionSuggestion.set(sessionId, text); else sessionSuggestion.delete(sessionId);
    repaintSuggestion(sessionId);
    return;
  }
}

// acceptSuggestion copies the suggestion into an empty composer (Tab). Returns
// true when it did, so the caller can swallow the key.
function acceptSuggestion(panel) {
  const s = activeSuggestion(panel);
  const el = panel && panel.els && panel.els.prompt;
  if (!s || !el || el.value !== "") return false;
  el.value = s;
  el.setSelectionRange(s.length, s.length);
  el.dispatchEvent(new Event("input"));
  return true;
}

// setPromptSuggestionsEnabled is called by Settings → Preferences.
window.setPromptSuggestionsEnabled = function (on) {
  if (!on) {
    for (const id of [...sessionSuggestion.keys()]) clearSuggestion(id);
    for (const p of panels) applyComposerPlaceholder(p);
    return;
  }
  for (const p of panels) if (p.sessionId) fetchSuggestion(p.sessionId);
};

// ─── Composer "@file" reference highlighting ───────────────────────────────

// renderPromptHighlight rebuilds the backdrop layer behind the composer
// textarea so valid "@path" references show in colour while the user types.
// The textarea's own text is transparent (see CSS), so the backdrop is what
// the user sees. Validity is cached per panel and resolved server-side.
function renderPromptHighlight(panel) {
  const hl = panel.els.promptHighlight;
  if (!hl) return;
  hl.innerHTML = highlightRefsHTML(panel.els.prompt.value, panel);
  syncPromptHighlightScroll(panel);
}

// syncPromptHighlightScroll keeps the backdrop aligned with the textarea when
// its content scrolls (manual-resize mode, long prompts).
function syncPromptHighlightScroll(panel) {
  const hl = panel.els.promptHighlight, el = panel.els.prompt;
  if (!hl || !el) return;
  hl.scrollTop = el.scrollTop;
  hl.scrollLeft = el.scrollLeft;
}

// highlightRefsHTML returns escaped HTML mirroring text, with valid "@file"
// references wrapped in coloured spans. Unknown tokens render plain and are
// queued for a debounced server resolve that repaints when they come back.
function highlightRefsHTML(text, panel) {
  const cache = panel._fileRefKinds || (panel._fileRefKinds = new Map());
  const inflight = panel._fileRefInflight || (panel._fileRefInflight = new Set());
  const re = /(^|\s)@(\S+)/g;
  let out = "", last = 0, m;
  const need = [];
  while ((m = re.exec(text)) !== null) {
    let token = m[2];
    const tm = token.match(FILE_REF_TRAILING_RE);
    const trailing = tm ? tm[0] : "";
    if (trailing) token = token.slice(0, token.length - trailing.length);
    if (!token) continue;
    const atIdx = m.index + m[1].length;
    out += escHtml(text.slice(last, atIdx));
    const kind = cache.get(token);
    if (kind === "file" || kind === "dir") {
      const cls = kind === "dir" ? "file-ref file-ref-dir" : "file-ref";
      out += `<span class="${cls}">@${escHtml(token)}</span>`;
    } else {
      out += escHtml("@" + token);
      if (kind === undefined && !inflight.has(token)) need.push(token);
    }
    out += escHtml(trailing);
    last = atIdx + 1 + token.length + trailing.length;
  }
  out += escHtml(text.slice(last));
  if (text.endsWith("\n")) out += " "; // make a trailing blank line render under pre-wrap
  if (need.length) scheduleRefResolve(panel, need);
  return out;
}

// scheduleRefResolve batches+debounces classification of new "@" tokens, caches
// the result on the panel, then repaints the backdrop.
function scheduleRefResolve(panel, tokens) {
  const inflight = panel._fileRefInflight || (panel._fileRefInflight = new Set());
  const pending = panel._fileRefPending || (panel._fileRefPending = new Set());
  for (const t of tokens) { inflight.add(t); pending.add(t); }
  clearTimeout(panel._fileRefTimer);
  panel._fileRefTimer = setTimeout(async () => {
    const batch = [...pending];
    pending.clear();
    const cache = panel._fileRefKinds || (panel._fileRefKinds = new Map());
    try {
      const res = await apiFetch("/api/fileref/resolve", {
        method: "POST",
        body: JSON.stringify({ paths: batch, session: panel.sessionId || "" }),
      });
      const kinds = (await res.json()).kinds || {};
      batch.forEach(t => cache.set(t, kinds[t] || "missing"));
    } catch {
      /* leave uncached so a later keystroke retries */
    } finally {
      batch.forEach(t => inflight.delete(t));
    }
    renderPromptHighlight(panel);
  }, 150);
}

// onCompactClick backs each pane's "Compress Now" button in the ctx popup.
async function onCompactClick(e, panel) {
  e.stopPropagation();
  if (!panel.sessionId) return;
  const btn = panel.els.ctxCompactBtn;
  btn.disabled = true;
  btn.textContent = tr("app.ctx.queuing");
  try {
    const res = await apiFetch(`/api/sessions/${panel.sessionId}/compact`, { method: "POST" });
    if (!res.ok) throw new Error(await res.text());
    btn.textContent = tr("app.ctx.queued");
  } catch (err) {
    console.error("compact request failed:", err);
    btn.textContent = tr("common.error");
  }
  setTimeout(() => { btn.disabled = false; btn.textContent = tr("ctx.compressNow"); closeCtxPopup(panel); }, 1400);
}

// ─── Sidebar resize & toggle ─────────────────────────────────────────────────

// ─── Small-screen nav drawer ──────────────────────────────────
// Below this width the sidebar is lifted out of the flow into an off-canvas
// drawer and #chat-area takes the whole
// viewport — see css/features/responsive.css, which owns all the layout. This
// module only drives `body.nav-open` (drawer in/out) and suppresses the
// desktop-only affordances. Keep the query in step with the media query there.
const MOBILE_MQ = window.matchMedia("(max-width: 820px)");
function isMobileLayout() { return MOBILE_MQ.matches; }
function navOpen() { return document.body.classList.contains("nav-open"); }
function setNavOpen(open) { document.body.classList.toggle("nav-open", !!open); }
function closeNav() { setNavOpen(false); }
function toggleNav() { setNavOpen(!navOpen()); }

els.navScrim.addEventListener("click", closeNav);
// Crossing back to a wide viewport must not strand `nav-open` on the desktop
// layout (where the drawer classes mean nothing but the scrim would still eat
// clicks if it were left interactive).
MOBILE_MQ.addEventListener("change", closeNav);
// The environment panel is docked in a pane on wide screens and is a <body>
// drawer on small ones (placeEnvPanel); opening or closing it changes the
// room its host pane needs.
MOBILE_MQ.addEventListener("change", () => { placeEnvPanel(); layoutWidths(); });
document.addEventListener("envpanel:toggle", () => { layoutWidths(); refitVisibleTerminals(); });
document.addEventListener("keydown", (e) => {
  if (e.key === "Escape" && navOpen()) closeNav();
});

// ─── Pull to refresh (touch) ──────────────────────────────────
// The standard mobile idiom, done in-app rather than leaning on the browser's
// native gesture. We can't use the native one: omnis is a fixed app shell
// (`body { overflow: hidden }`), so the document never scrolls and Chrome has no
// root overscroll to hook — and iOS Safari has no pull-to-refresh at all.
//
// Owning it is also *better* here. Native PTR fires on any root overscroll, and
// in a chat UI the natural "pull down" is scrolling up through history — so
// reaching the top of a conversation and pulling a little further would reload
// the page by accident. This only arms at the very top of the transcript and
// only fires past a deliberate threshold.
//
// Reloading is safe: sessions are persisted server-side and an in-flight turn is
// re-attached by the resilient-streaming path, so nothing is lost.
const PTR_ARM_PX = 64;    // travel needed before the pull will reload
const PTR_MAX_PX = 96;    // clamp, so it can't be dragged forever
const PTR_RESIST = 0.5;   // finger→travel damping, mimicking the OS feel
const PTR_PARK_PX = -44;  // resting offset: tucked behind the (opaque) tab bar

function wirePullToRefresh(panel) {
  const el = panel.els.transcript;
  const ind = panel.els.ptr;
  if (!el || !ind) return;

  let startY = 0, startX = 0, tracking = false, travel = 0, armed = false, firing = false;

  const draw = () => {
    ind.style.transform = `translateY(${PTR_PARK_PX + travel}px)`;
    ind.style.opacity = String(Math.min(1, travel / PTR_ARM_PX));
    ind.classList.toggle("is-armed", armed);
  };
  const release = () => {
    tracking = false; travel = 0; armed = false;
    ind.classList.add("is-returning");
    ind.classList.remove("is-armed");
    ind.style.transform = "";   // back to the parked transform in CSS
    ind.style.opacity = "";
    setTimeout(() => ind.classList.remove("is-returning"), 240);
  };

  el.addEventListener("touchstart", (e) => {
    if (firing || !isMobileLayout() || e.touches.length !== 1) return;
    // Only arm at the very top — anywhere else this is an ordinary scroll.
    if (el.scrollTop > 0) return;
    startY = e.touches[0].clientY;
    startX = e.touches[0].clientX;
    tracking = true;
    travel = 0;
  }, { passive: true });

  el.addEventListener("touchmove", (e) => {
    if (!tracking || firing) return;
    const dy = e.touches[0].clientY - startY;
    const dx = e.touches[0].clientX - startX;
    // Upward, sideways, or the transcript scrolled away from the top under us →
    // this isn't a pull. Hand the gesture back rather than fighting the scroll.
    if (dy <= 0 || Math.abs(dx) > Math.abs(dy) || el.scrollTop > 0) {
      if (travel) release(); else tracking = false;
      return;
    }
    // We own the gesture now: stop the transcript scrolling under the spinner.
    // (Listener is non-passive precisely so this is allowed.)
    e.preventDefault();
    travel = Math.min(PTR_MAX_PX, dy * PTR_RESIST);
    armed = travel >= PTR_ARM_PX;
    draw();
  }, { passive: false });

  const end = () => {
    if (!tracking || firing) { tracking = false; return; }
    if (!armed) { release(); return; }
    firing = true;
    tracking = false;
    // Hold the spinner at the armed position and spin it while the page reloads.
    ind.classList.add("is-loading");
    ind.classList.add("is-returning");
    travel = PTR_ARM_PX;
    draw();
    location.reload();
  };
  el.addEventListener("touchend", end, { passive: true });
  el.addEventListener("touchcancel", () => { if (tracking && !firing) release(); }, { passive: true });
}

const SIDEBAR_MIN_W   = 140;
const SIDEBAR_MAX_W   = 500;
const SIDEBAR_W_KEY   = "agent_toolkit_sidebar_w";
const SIDEBAR_COL_KEY = "agent_toolkit_sidebar_collapsed";

let sidebarDragging = false;

function setSidebarWidth(px) {
  document.documentElement.style.setProperty("--sidebar-w", px + "px");
  localStorage.setItem(SIDEBAR_W_KEY, px + "px");
}

function collapseSidebar() {
  els.sidebar.classList.add("collapsed");
  els.sidebarToggle.setAttribute("data-tip", "Show sidebar");
  localStorage.setItem(SIDEBAR_COL_KEY, "1");
}

function expandSidebar() {
  els.sidebar.classList.remove("collapsed");
  els.sidebarToggle.setAttribute("data-tip", "Hide sidebar");
  localStorage.setItem(SIDEBAR_COL_KEY, "0");
}

els.sidebarResize.addEventListener("mousedown", (e) => {
  if (els.sidebar.classList.contains("collapsed")) {
    expandSidebar();
    return;
  }
  sidebarDragging = true;
  els.sidebarResize.classList.add("is-dragging");
  document.body.classList.add("resizing");
  document.body.style.userSelect = "none";
  e.preventDefault();
});

document.addEventListener("mousemove", (e) => {
  if (composerDragging) {
    const newH = composerDragStartH + (composerDragStartY - e.clientY);
    setComposerHeight(newH);
  }
  if (sidebarDragging) {
    const w = Math.min(SIDEBAR_MAX_W, Math.max(SIDEBAR_MIN_W, e.clientX));
    setSidebarWidth(w);
    layoutWidths(); // chat width changed live; refill panes (transition is off while dragging)
  }
  if (paneDividerDrag) {
    const d = paneDividerDrag;
    const totalPair = d.startLeftW + d.startRightW;
    const delta = e.clientX - d.startX;
    let leftW = Math.max(paneMinW(d.left), Math.min(totalPair - paneMinW(d.right), d.startLeftW + delta));
    d.left.width = leftW;
    d.right.width = totalPair - leftW;
    applyPaneWidths();
  }
});

document.addEventListener("mouseup", () => {
  if (composerDragging) {
    composerDragging = false;
    for (const p of panels) p.els.composerResize.classList.remove("is-dragging");
    document.body.classList.remove("resizing-composer");
    document.body.style.userSelect = "";
  }
  if (sidebarDragging) {
    sidebarDragging = false;
    els.sidebarResize.classList.remove("is-dragging");
    document.body.classList.remove("resizing");
    document.body.style.userSelect = "";
  }
  if (paneDividerDrag) {
    paneDividerDrag = null;
    for (const d of els.chat.querySelectorAll(".pane-divider")) d.classList.remove("is-dragging");
    document.body.classList.remove("resizing");
    document.body.style.userSelect = "";
    refitVisibleTerminals();
    saveLayout();
  }
});

els.sidebarToggle.addEventListener("click", () => {
  if (els.sidebar.classList.contains("collapsed")) expandSidebar();
  else collapseSidebar();
});

// Collapsing/expanding the sidebar animates its width (0.15s), which changes
// the chat area's available width. The panes are sized in fixed pixels, so
// they must be re-normalized to refill the chat area once the animation ends —
// otherwise the tabbar/panes keep their old widths until a reload. (A sidebar
// drag disables the transition and so won't fire this; the drag path handles
// its own width via the resize loop.)
els.sidebar.addEventListener("transitionend", (e) => {
  if (e.target === els.sidebar && e.propertyName === "width") layoutWidths();
});

// ─── Folders browser panel ────────────────────────────────────────────────────
// Browses the active session's working directory — the same process-wide cwd the
// "!cd" shell-escape mutates — so navigating here is equivalent to typing "!cd".
const FOLDERS_COL_KEY = "agent_folders_collapsed";
let foldersDir = "";          // last-rendered directory
function foldersCollapsed() { return els.foldersPanel.classList.contains("collapsed"); }
function applyFoldersCollapse(collapsed) {
  els.foldersPanel.classList.toggle("collapsed", collapsed);
  els.foldersHeader.setAttribute("aria-expanded", String(!collapsed));
}
// Default collapsed; persists the user's choice across reloads.
applyFoldersCollapse(localStorage.getItem(FOLDERS_COL_KEY) !== "0");
function toggleFoldersPanel() {
  const collapsed = !foldersCollapsed();
  applyFoldersCollapse(collapsed);
  localStorage.setItem(FOLDERS_COL_KEY, collapsed ? "1" : "0");
  if (!collapsed) loadFolder();
}
els.foldersHeader.addEventListener("click", toggleFoldersPanel);
els.foldersHeader.addEventListener("keydown", (e) => {
  if (e.key === "Enter" || e.key === " ") { e.preventDefault(); toggleFoldersPanel(); }
});

// Drag the top border of the folders panel to resize the listing's height.
// The list's max-height is overridden inline (px); the choice persists across
// reloads. Dragging up grows the list, down shrinks it.
const FOLDERS_H_KEY = "agent_folders_height";
const FOLDERS_H_MIN = 60;
// Reserve at least this much for the collection tree (~a few rows) when capping
// how tall the Files panel may grow. Files and the tree share the sidebar's
// flexible space.
const COLLECTIONS_LIST_MIN = 96;
// foldersHeightCap is the largest the folder listing may grow to. The folder
// listing and the collection tree share the sidebar's flexible space
// (everything else is fixed chrome); we leave COLLECTIONS_LIST_MIN of it for the
// tree. When the panel is collapsed or not yet laid out (clientHeight 0)
// that measurement is unreliable, so fall back to a viewport-based cap that still
// reserves the collections minimum (and the footer's room).
function foldersHeightCap() {
  const viewCap = Math.max(FOLDERS_H_MIN, window.innerHeight - 60 - COLLECTIONS_LIST_MIN);
  const flexible = els.foldersList.clientHeight + els.tree.clientHeight;
  if (flexible <= COLLECTIONS_LIST_MIN + FOLDERS_H_MIN) return viewCap; // unreliable
  return Math.max(FOLDERS_H_MIN, Math.min(viewCap, flexible - COLLECTIONS_LIST_MIN));
}
function applyFoldersHeight(px) {
  const h = Math.round(Math.min(foldersHeightCap(), Math.max(FOLDERS_H_MIN, px)));
  els.foldersList.style.maxHeight = h + "px";
  return h;
}
(function () {
  const saved = parseInt(localStorage.getItem(FOLDERS_H_KEY) || "", 10);
  if (Number.isFinite(saved)) applyFoldersHeight(saved);
})();
els.foldersResize.addEventListener("pointerdown", (e) => {
  e.preventDefault();
  const startY = e.clientY;
  const startH = els.foldersList.clientHeight;
  els.foldersResize.setPointerCapture(e.pointerId);
  document.body.style.userSelect = "none";
  const onMove = (ev) => {
    const h = applyFoldersHeight(startH + (startY - ev.clientY));
    localStorage.setItem(FOLDERS_H_KEY, String(h));
  };
  const onUp = (ev) => {
    els.foldersResize.releasePointerCapture(ev.pointerId);
    document.body.style.userSelect = "";
    els.foldersResize.removeEventListener("pointermove", onMove);
    els.foldersResize.removeEventListener("pointerup", onUp);
  };
  els.foldersResize.addEventListener("pointermove", onMove);
  els.foldersResize.addEventListener("pointerup", onUp);
});

const envGit = new Map(); // sessionId → last git status (Modifications card; branch row)
const envSkillsOpen = new Set(); // "kind:name:agent" of skills unfolded in the Skills card
const ENV_ICON = {
  squad:  `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="9" cy="8" r="3"/><circle cx="17" cy="9" r="2.5"/><path d="M3 20c0-3.3 2.7-6 6-6s6 2.7 6 6M15 15c3 0 6 2 6 5"/></svg>`,
  folder: `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/></svg>`,
  branch: `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="6" cy="5" r="2"/><circle cx="6" cy="19" r="2"/><circle cx="18" cy="8" r="2"/><path d="M6 7v10M18 10c0 4-6 3-12 7"/></svg>`,
  skill:  `<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M13 2 4 14h7l-1 8 9-12h-7z"/></svg>`,
  task:   `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linejoin="round"><path d="M12 3l9 9-9 9-9-9z"/></svg>`,
  command: `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="4" width="18" height="16" rx="2"/><path d="m7 9 3 3-3 3M13 15h4"/></svg>`,
  check:  `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M5 12.5l4.5 4.5L19 7"/></svg>`,
  web:    `<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="9"/><path d="M3 12h18M12 3c2.5 2.6 3.8 5.6 3.8 9s-1.3 6.4-3.8 9c-2.5-2.6-3.8-5.6-3.8-9S9.5 5.6 12 3z"/></svg>`,
  stop:   `<svg width="12" height="12" viewBox="0 0 24 24" aria-hidden="true"><rect x="5" y="5" width="14" height="14" rx="2" fill="currentColor"/></svg>`,
};

// ─── Background tasks card ───────────────────────────────────────────────────
// The commands and monitors the session's agent launched in the background
// (bash_background / monitor), Claude Desktop style: running ones with their
// elapsed time and a stop button, finished ones folded under a count. A click
// on a task shows its output. Refreshed when the agent starts or stops one
// (BG_TASK_TOOLS results), when one finishes (task_notification), and every
// ENV_TASKS_TICK_MS while one runs, which also moves the elapsed times on.

const BG_TASK_TOOLS = new Set(["bash_background", "monitor", "bg_cancel"]);
const ENV_TASKS_TICK_MS = 15000;
let envTasksTimer = null;
let envTasksDoneOpen = false;
const envTaskOpen = new Set(); // task ids whose output is shown

// The server list (GET …/tasks) is cached per session so the card can be
// re-rendered for a live action without a fetch; refreshEnvTasks drops the
// cached list when it may have changed.
const envTasksCache = new Map(); // sessionId → tasks

function refreshEnvTasks(sessionId) {
  if (sessionId) envTasksCache.delete(sessionId); else envTasksCache.clear();
  if (window.EnvPanel) EnvPanel.refresh("tasks");
}

// ─── Live actions ────────────────────────────────────────────────────────────
// What the agent is doing right now in a turn this browser streams, listed at
// the top of the Background tasks card: a delegation to a sub-agent, and a
// command (run by the agent or by one of its sub-agents, shown under that
// delegation). Client-side only: added on tool_call / agent_tool_call, dropped
// on the matching result, all cleared when the turn ends. A click scrolls the
// transcript to the call.
//
// Actions follow one another quickly, so the last finished one stays on the
// card (dimmed, with its duration) until the next starts, with a count of the
// actions finished in this turn — otherwise the card blinks in and out between
// two actions. Both are kept after the turn ends and reset when a new turn is
// sent from this browser.

const liveActions = new Map(); // sessionId → Map(callId → action)
const liveRecent = new Map();  // sessionId → { last: action|null, done: n }
const LIVE_COMMAND_TOOLS = new Set(["bash", "run_tests"]);
const LIVE_WEB_TOOLS = new Set(["websearch", "webfetch"]);
let liveActionSeq = 0;
let liveActionsTimer = null;

// liveDelegateArgs: a sub-agent tool takes { request } (plus resume_session
// when its sessions are resumable) — the shape no other tool has.
function liveDelegateArgs(args) {
  if (!args || typeof args !== "object" || typeof args.request !== "string") return false;
  return Object.keys(args).every((k) => k === "request" || k === "resume_session");
}

function startLiveAction(sessionId, callId, name, args, parentAgent, block) {
  const a = (args && typeof args === "object") ? args : {};
  let kind = "";
  if (liveDelegateArgs(a)) kind = "delegate";
  else if (LIVE_COMMAND_TOOLS.has(String(name || "").toLowerCase())) kind = "command";
  else if (LIVE_WEB_TOOLS.has(String(name || "").toLowerCase())) kind = "web";
  if (!kind) return;
  let text, tip;
  if (kind === "delegate") {
    text = tr("env.liveDelegate", { agent: name });
    tip = a.request;
  } else if (kind === "web") {
    const search = String(name).toLowerCase() === "websearch";
    const what = String((search ? a.query : a.url) || "").trim();
    text = tr(search ? "env.liveSearch" : "env.liveFetch", { what: what || "…" });
    tip = what || String(name);
  } else {
    const cmd = String(a.command || "").trim();
    text = cmd ? cmd.split("\n")[0] : (a.scope ? `run_tests ${a.scope}` : String(name));
    tip = cmd || text;
  }
  if (tip && tip.length > 300) tip = tip.slice(0, 300) + "…";
  let m = liveActions.get(sessionId);
  if (!m) { m = new Map(); liveActions.set(sessionId, m); }
  m.set(callId || `live#${++liveActionSeq}`, { kind, name, text, tip, parentAgent, block, started: Date.now() });
  liveActionsChanged(sessionId);
}

function recordLiveDone(sessionId, a) {
  let r = liveRecent.get(sessionId);
  if (!r) { r = { last: null, done: 0 }; liveRecent.set(sessionId, r); }
  r.done++;
  r.last = { ...a, ended: Date.now() };
}

function endLiveAction(sessionId, callId) {
  const m = liveActions.get(sessionId);
  const a = m && callId ? m.get(callId) : null;
  if (!a) return;
  m.delete(callId);
  if (!m.size) liveActions.delete(sessionId);
  recordLiveDone(sessionId, a);
  liveActionsChanged(sessionId);
}

// clearLiveActions ends the turn: what is still listed is counted as finished
// (the latest-started one becoming the last action shown).
function clearLiveActions(sessionId) {
  const m = liveActions.get(sessionId);
  if (!m) return;
  liveActions.delete(sessionId);
  for (const a of [...m.values()].sort((x, y) => x.started - y.started)) recordLiveDone(sessionId, a);
  liveActionsChanged(sessionId);
}

// resetLiveRecent forgets the previous turn's actions when a new one starts.
function resetLiveRecent(sessionId) {
  if (liveRecent.delete(sessionId) && sessionId === activeSessionId && window.EnvPanel) EnvPanel.refresh("tasks");
}

function liveActionsChanged(sessionId) {
  if (sessionId === activeSessionId && window.EnvPanel) EnvPanel.refresh("tasks");
  // Elapsed times move on in place, without re-rendering the card.
  if (!liveActionsTimer && liveActions.size) {
    liveActionsTimer = setInterval(() => {
      if (!liveActions.size) { clearInterval(liveActionsTimer); liveActionsTimer = null; return; }
      for (const el of document.querySelectorAll("#env-panel .env-live-time")) {
        el.textContent = envDuration(Date.now() - Number(el.dataset.started));
      }
    }, 1000);
  }
}

// appendLiveActionRows lists the live actions, each command run by a
// sub-agent right under that sub-agent's delegation.
function appendLiveActionRows(body, live) {
  const top = live.filter((a) => !a.parentAgent || !live.some((d) => d.kind === "delegate" && d.name === a.parentAgent));
  const add = (a, nested) => {
    body.appendChild(liveActionRow(a, nested));
    if (a.kind === "delegate") {
      for (const c of live) if (c.parentAgent === a.name) add(c, true);
    }
  };
  for (const a of top) add(a, false);
}

function liveActionRow(a, nested) {
  const finished = !!a.ended;
  const row = document.createElement("div");
  row.className = "env-row env-task-row env-live-row" + (nested ? " is-nested" : "") +
    (finished ? " is-done" : "") + (a.block ? " env-row-btn" : "");
  if (a.tip) row.setAttribute("data-tip", a.tip);
  const icon = document.createElement("span");
  icon.className = "env-row-icon env-task-icon";
  icon.innerHTML = a.kind === "delegate" ? ENV_ICON.squad : (a.kind === "web" ? ENV_ICON.web : ENV_ICON.command);
  const text = document.createElement("span");
  text.className = "env-row-text" + (a.kind === "command" ? " env-live-cmd" : "");
  text.textContent = a.text;
  const meta = document.createElement("span");
  if (finished) {
    // A finished action's duration is fixed: no env-live-time, so the ticker skips it.
    meta.className = "env-row-meta env-live-took";
    meta.textContent = envDuration(a.ended - a.started);
  } else {
    meta.className = "env-row-meta env-live-time";
    meta.dataset.started = String(a.started);
    meta.textContent = envDuration(Date.now() - a.started);
  }
  row.append(icon, text, meta);
  if (a.block) {
    row.setAttribute("role", "button");
    row.tabIndex = 0;
    const go = () => {
      const group = a.block.closest(".tool-group");
      if (group && !group.classList.contains("expanded")) {
        group.classList.add("expanded");
        const line = group.querySelector(":scope > .tool-summary-line");
        if (line) line.setAttribute("aria-expanded", "true");
      }
      // A sub-agent's command sits inside its delegation's row.
      const parent = a.block.parentElement && a.block.parentElement.closest(".tool-block");
      if (parent) parent.classList.add("expanded");
      a.block.scrollIntoView({ block: "center", behavior: "smooth" });
    };
    row.addEventListener("click", go);
    row.addEventListener("keydown", (e) => { if (e.key === "Enter" || e.key === " ") { e.preventDefault(); go(); } });
  }
  return row;
}

function scheduleEnvTasksTick(running) {
  clearTimeout(envTasksTimer);
  envTasksTimer = running ? setTimeout(() => refreshEnvTasks(), ENV_TASKS_TICK_MS) : null;
}

// envDuration renders a duration the way the card shows it: 45s, 7min, 1h05.
function envDuration(ms) {
  const s = Math.max(0, Math.round(ms / 1000));
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}min`;
  return `${Math.floor(m / 60)}h${String(m % 60).padStart(2, "0")}`;
}

function envTaskRow(t, sessionId) {
  const running = t.status === "running";
  const item = document.createElement("div");
  item.className = "env-task";
  const row = document.createElement("div");
  row.className = "env-row env-row-btn env-task-row" + (running ? "" : ` is-${t.status}`);
  row.setAttribute("role", "button");
  row.tabIndex = 0;
  if (t.command) row.setAttribute("data-tip", t.command);
  const started = Date.parse(t.started);
  const ended = t.ended && !t.ended.startsWith("0001") ? Date.parse(t.ended) : NaN;
  const took = running ? Date.now() - started : (isNaN(ended) ? 0 : ended - started);
  const icon = document.createElement("span");
  icon.className = "env-row-icon env-task-icon";
  icon.innerHTML = ENV_ICON.task;
  icon.setAttribute("data-tip", tr("env.taskStatus." + t.status));
  const text = document.createElement("span");
  text.className = "env-row-text";
  text.textContent = t.label || t.id;
  const meta = document.createElement("span");
  meta.className = "env-row-meta";
  meta.textContent = isNaN(started) ? "" : envDuration(took);
  row.append(icon, text, meta);
  if (running) {
    const stop = document.createElement("button");
    stop.type = "button";
    stop.className = "env-icon-btn env-task-stop";
    stop.setAttribute("aria-label", tr("env.taskStop"));
    stop.setAttribute("data-tip", tr("env.taskStop"));
    stop.innerHTML = ENV_ICON.stop;
    stop.addEventListener("click", async (e) => {
      e.stopPropagation();
      stop.disabled = true;
      try {
        await apiFetch(`/api/sessions/${sessionId}/tasks/${encodeURIComponent(t.id)}/cancel`, { method: "POST" });
      } catch (err) { console.error("stop task failed:", err); }
      // The stop lands within a moment (the process group is killed).
      setTimeout(() => refreshEnvTasks(sessionId), 400);
    });
    row.appendChild(stop);
  }
  const toggle = () => {
    if (envTaskOpen.has(t.id)) envTaskOpen.delete(t.id); else envTaskOpen.add(t.id);
    EnvPanel.refresh("tasks");
  };
  row.addEventListener("click", toggle);
  row.addEventListener("keydown", (e) => { if (e.key === "Enter" || e.key === " ") { e.preventDefault(); toggle(); } });
  item.appendChild(row);
  if (envTaskOpen.has(t.id)) {
    const out = document.createElement("pre");
    out.className = "env-task-output";
    out.textContent = "…";
    item.appendChild(out);
    apiFetch(`/api/sessions/${sessionId}/tasks/${encodeURIComponent(t.id)}/output`)
      .then((r) => (r.ok ? r.json() : null))
      .then((d) => {
        const lines = (d && d.output ? d.output : "").split("\n");
        out.textContent = lines.slice(-40).join("\n").trim() || tr("env.taskNoOutput");
        out.scrollTop = out.scrollHeight;
      })
      .catch(() => { out.textContent = tr("env.taskNoOutput"); });
  }
  return item;
}

// envRow builds one icon + text row of an environment card.
// envMcpEnvs: session id → {<connector>: {server,label}|null}, kept from the
// Connectors card's /api/sessions/:id/mcp fetch for the Environment card.
const envMcpEnvs = new Map();

function envRow(icon, html, tip, cls) {
  return `<div class="env-row${cls ? " " + cls : ""}"${tip ? ` data-tip="${escHtml(tip)}"` : ""}>` +
    `<span class="env-row-icon">${icon}</span><span class="env-row-text">${html}</span></div>`;
}

// registerEnvCards registers the environment panel's cards (env-panel.js),
// top to bottom. The file browser (#folders-panel) moves into the Fichiers
// card; its "collapsed" class follows the card's fold state and the panel's
// visibility, so every existing foldersCollapsed() guard keeps working.
function registerEnvCards() {
  // The question whose reply is at the top of the focused pane's transcript
  // (updatePinnedForScroll): shown only once that question has scrolled out of
  // view. A click brings it back; ⋮ gives its copy/fork/rewind menu. Docked at
  // the panel's bottom so its coming and going never moves the other cards.
  EnvPanel.register({
    id: "question",
    title: () => tr("env.question"),
    sessionOnly: true,
    dock: "bottom",
    render(body, ctx) {
      const panel = fp();
      const pin = panel && panel.sessionId === ctx.sessionId ? panel._pinned : null;
      ctx.setVisible(!!pin);
      body.innerHTML = "";
      if (!pin || !ctx.open) return;
      const q = document.createElement("div");
      q.className = "env-question";
      const text = document.createElement("span");
      text.className = "env-question-text";
      renderUserText(text, pinnedPromptLabel(pin.text), ctx.sessionId);
      q.appendChild(text);
      if (pin.turn) addTurnActions(q, ctx.sessionId, pin.turn.index, pin.turn.text);
      q.addEventListener("click", (e) => {
        if (e.target.closest("a, button")) return;
        scrollToPinnedQuestion(panel);
      });
      body.appendChild(q);
      // Another question taking the place of the one shown (a long scroll jump
      // skips the moment none is pinned) fades in rather than swapping at once.
      if (body._pinBubble && body._pinBubble !== pin.bubble && q.animate &&
          !window.matchMedia("(prefers-reduced-motion: reduce)").matches) {
        q.animate([{ opacity: 0 }, { opacity: 1 }], { duration: 180, easing: "ease-out" });
      }
      body._pinBubble = pin.bubble;
    },
  });
  EnvPanel.register({
    id: "environment",
    title: () => tr("env.environment"),
    render(body, ctx) {
      syncEnvFolder();
      const meta = ctx.sessionId ? sessionMetaById(ctx.sessionId) : null;
      const rows = [];
      if (meta) rows.push(envRow(ENV_ICON.squad, escHtml(meta.squad || tr("env.defaultSquad")), tr("env.squad")));
      if (foldersDir) rows.push(envRow(ENV_ICON.folder, escHtml(foldersDir.replace(/^\/home\/[^/]+/, "~")), tr("env.folder"), "env-folder"));
      const git = ctx.sessionId ? envGit.get(ctx.sessionId) : null;
      if (git && git.repo && git.branch) rows.push(envRow(ENV_ICON.branch, escHtml(git.branch), tr("env.branch")));
      if (meta) {
        const col = effectiveCollection(meta) || "General";
        const accent = collectionAccentVar(sessionCollectionColor(ctx.sessionId));
        rows.push(envRow(`<span class="env-col-glyph" style="${accent ? `color:${accent}` : ""}">${collectionGlyphByName(col)}</span>`, escHtml(collectionLabel(col)), tr("env.collection")));
      }
      const menv = ctx.sessionId ? envMcpEnvs.get(ctx.sessionId) : null;
      if (menv) for (const k of Object.keys(menv).sort()) {
        rows.push(envRow(ENV_ICON.command, escHtml(CollectionEnv.envRowText(k, menv[k], tr)), ""));
      }
      body.innerHTML = rows.join("");
      const f = body.querySelector(".env-folder");
      if (f) f.addEventListener("click", () => EnvPanel.openCard("files"));
    },
  });
  EnvPanel.register({
    id: "context",
    title: () => tr("env.context"),
    sessionOnly: true,
    defaultOpen: false,
    render(body, ctx) {
      const info = ctxUsageInfo(ctx.sessionId);
      if (!info) { ctx.setValue(""); body.innerHTML = `<div class="env-empty">${escHtml(tr("env.noContext"))}</div>`; return; }
      ctx.setValue(`${info.pct} % <span class="env-bar zone-${info.zone}"><i style="width:${info.pct}%"></i></span>`);
      if (!ctx.open) return;
      const agents = info.agents.map(([name, u]) =>
        `<div class="env-row"><span class="env-row-text">${escHtml(name)}</span><span class="env-row-meta">$${(u.cost || 0).toFixed(4)}</span></div>`).join("");
      body.innerHTML =
        `<div class="env-kv"><span>${escHtml(tr("ctx.tokensUsed"))}</span><span>${info.used.toLocaleString(I18N.locale)}</span>` +
        `<span>${escHtml(tr("ctx.maxContext"))}</span><span>${info.max.toLocaleString(I18N.locale)}</span>` +
        `<span>${escHtml(tr("ctx.budget"))}</span><span>${info.cost > 0 ? "$" + info.cost.toFixed(4) : "—"}</span></div>` +
        (agents ? `<div class="env-sub">${agents}</div>` : "") +
        `<button type="button" class="env-btn env-compact">${escHtml(tr("ctx.compressNow"))}</button>`;
      const btn = body.querySelector(".env-compact");
      btn.addEventListener("click", async () => {
        btn.disabled = true;
        btn.textContent = tr("app.ctx.queuing");
        try {
          const res = await apiFetch(`/api/sessions/${ctx.sessionId}/compact`, { method: "POST" });
          if (!res.ok) throw new Error(await res.text());
          btn.textContent = tr("app.ctx.queued");
        } catch (err) {
          console.error("compact request failed:", err);
          btn.textContent = tr("common.error");
        }
        setTimeout(() => { btn.disabled = false; btn.textContent = tr("ctx.compressNow"); }, 1400);
      });
    },
  });
  EnvPanel.register({
    id: "skills",
    title: () => tr("env.skills"),
    sessionOnly: true,
    render(body, ctx) {
      const skills = sessionSkills.get(ctx.sessionId) || [];
      ctx.setVisible(skills.length > 0);
      ctx.setValue(String(skills.length));
      if (!ctx.open) return;
      body.innerHTML = "";
      for (const s of skills) {
        const key = `${s.kind}:${s.name}:${s.agent || ""}`;
        const item = document.createElement("div");
        item.className = "env-skill";
        const row = document.createElement("button");
        row.type = "button";
        row.className = "env-row env-row-btn";
        row.innerHTML = `<span class="env-row-icon">${ENV_ICON.skill}</span>` +
          `<span class="env-row-text">${escHtml(s.name)}</span>` +
          `<span class="env-row-meta">${s.count > 1 ? ` ×${s.count}` : ""}</span>`;
        if (s.description) {
          row.setAttribute("data-tip", s.description);
          // A skill list is crossed on the way to other cards: only a pointer
          // that rests on a row asks for its description.
          row.setAttribute("data-tip-delay", "700");
        }
        item.appendChild(row);
        if (envSkillsOpen.has(key) && s.instructions) {
          const md = document.createElement("div");
          md.className = "env-skill-body tool-md";
          if (typeof marked !== "undefined" && typeof marked.parse === "function") md.innerHTML = marked.parse(s.instructions);
          else md.textContent = s.instructions;
          item.appendChild(md);
        }
        row.addEventListener("click", () => {
          if (envSkillsOpen.has(key)) envSkillsOpen.delete(key); else envSkillsOpen.add(key);
          EnvPanel.refresh("skills");
        });
        body.appendChild(item);
      }
    },
  });
  // The focused session's collection memories: one row per memory (type, name,
  // description on a delayed tip); a click opens the memory view. Hidden when
  // the collection has none.
  EnvPanel.register({
    id: "memory",
    title: () => tr("env.memory.title"),
    sessionOnly: true,
    async render(body, ctx) {
      const collection = await memoryCollectionOf(ctx.sessionId);
      if (ctx.stale()) return;
      let memories = [];
      try { memories = await loadMemories(collection); } catch (_) { /* keep empty */ }
      if (ctx.stale()) return;
      ctx.setVisible(memories.length > 0);
      ctx.setValue(String(memories.length));
      if (!ctx.open) return;
      body.innerHTML = "";
      for (const m of memories) {
        const row = document.createElement("button");
        row.type = "button";
        row.className = "env-row env-row-btn env-memory";
        row.innerHTML = `<span class="env-memory-type">${escHtml(memoryTypeLabel(m.type))}</span>` +
          `<span class="env-row-text">${escHtml(m.name)}</span>`;
        row.setAttribute("data-tip", (m.description ? m.description + " — " : "") + memoryDatesText(m));
        row.setAttribute("data-tip-delay", "700");
        if (memoryIsStale(m)) row.classList.add("is-stale");
        row.addEventListener("click", () => openMemoryView(collection, m.name));
        body.appendChild(row);
      }
    },
  });
  EnvPanel.register({
    id: "connectors",
    title: () => tr("env.connectors"),
    sessionOnly: true,
    defaultOpen: false,
    async render(body, ctx) {
      let servers = [];
      try {
        const res = await apiFetch(`/api/sessions/${ctx.sessionId}/mcp`);
        if (res.ok) {
          const j = await res.json();
          servers = j.servers || [];
          const had = envMcpEnvs.has(ctx.sessionId);
          const nextEnv = j.environments && Object.keys(j.environments).length ? j.environments : null;
          const changed = JSON.stringify(nextEnv) !== JSON.stringify(envMcpEnvs.get(ctx.sessionId) || null);
          if (nextEnv) envMcpEnvs.set(ctx.sessionId, nextEnv); else envMcpEnvs.delete(ctx.sessionId);
          if (changed && (had || nextEnv) && window.EnvPanel) EnvPanel.refresh("environment");
        }
      } catch (_) { /* keep empty */ }
      if (ctx.stale()) return;
      ctx.setVisible(servers.length > 0);
      const views = servers.map(connectorRowView);
      const up = views.filter(v => v.state === "connected").length;
      const bad = views.filter(v => v.state === "error").length;
      ctx.setValue(`<span class="env-dot state-connected"></span>${up}` +
        (bad ? ` <span class="env-dot state-error"></span>${bad}` : ""));
      if (!ctx.open) return;
      body.innerHTML = "";
      for (const s of servers) {
        const row = document.createElement("div");
        row.className = "env-row env-conn-row";
        if (s.error) row.setAttribute("data-tip", s.error);
        const oauth = s.auth === "oauth";
        const view = connectorRowView(s);
        const kind = "MCP" + (s.type ? " · " + (s.type === "http" ? "HTTP" : s.type) : "");
        row.innerHTML =
          `<span class="env-row-icon"><span class="env-dot state-${escHtml(view.state)}"></span></span>` +
          `<span class="env-conn-main">` +
            `<span class="env-conn-head"><span class="env-row-text">${escHtml(s.name)}</span>` +
            `<span class="env-conn-kind">${escHtml(kind)}</span></span>` +
            `<span class="env-conn-sub">` +
              (s.from === "collection" ? `<span class="env-row-badge">${escHtml(tr("env.collectionBadge"))}</span>` : "") +
              `<span class="env-row-meta">${escHtml(tr(view.label))}</span></span>` +
          `</span>`;
        // A click on the row (not on its sign-in button) opens the server's
        // page in Settings → Connectors.
        row.classList.add("is-clickable");
        row.addEventListener("click", (ev) => {
          if (ev.target.closest(".env-oauth-btn")) return;
          if (window.Settings && typeof window.Settings.openItem === "function") {
            window.Settings.openItem("connectors", "mcp:" + s.name);
          }
        });
        if (oauth) {
          const btn = document.createElement("button");
          btn.type = "button";
          btn.className = "env-oauth-btn";
          const signedIn = s.oauth_state === "connected";
          btn.textContent = signedIn ? tr("mcp.oauth.signOut") : tr("mcp.oauth.connectShort");
          btn.addEventListener("click", async () => {
            btn.disabled = true;
            try {
              if (signedIn) await mcpOAuthSignOut(s.name);
              else await mcpOAuthConnect(s.name, ctx.sessionId);
            } finally { btn.disabled = false; }
            if (window.EnvPanel) EnvPanel.refresh("connectors");
          });
          row.querySelector(".env-conn-sub").appendChild(btn);
        }
        body.appendChild(row);
        if (s.error) {
          const err = document.createElement("div");
          err.className = "env-err";
          err.textContent = s.error;
          body.appendChild(err);
        }
      }
    },
  });
  EnvPanel.register({
    id: "results",
    title: () => tr("env.results"),
    sessionOnly: true,
    async render(body, ctx) {
      let files = [];
      try {
        const res = await apiFetch(`/api/sessions/${ctx.sessionId}/produced`);
        if (res.ok) files = (await res.json()).files || [];
      } catch (_) { /* keep empty */ }
      if (ctx.stale()) return;
      ctx.setVisible(files.length > 0);
      ctx.setValue(String(files.length));
      if (!ctx.open) return;
      body.innerHTML = "";
      for (const f of files) {
        const row = document.createElement("div");
        row.className = "env-row" + (f.exists ? "" : " is-gone");
        row.setAttribute("data-tip", f.exists ? f.path : tr("env.fileGone", { path: f.path }));
        row.innerHTML = `<span class="env-row-icon">${fileIconSvg(f.name)}</span>` +
          `<span class="env-row-text">${escHtml(f.name)}</span>`;
        if (f.exists) {
          // A click shows the file in the preview column.
          row.classList.add("is-previewable");
          row.addEventListener("click", (e) => {
            if (e.target.closest("button")) return;
            previewFile(f.path, ctx.sessionId);
          });
          const btn = document.createElement("button");
          btn.type = "button";
          btn.className = "env-icon-btn";
          btn.setAttribute("aria-label", tr("menu.download"));
          btn.setAttribute("data-tip", tr("menu.download"));
          btn.innerHTML = `<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><polyline points="7 10 12 15 17 10"/><line x1="12" y1="15" x2="12" y2="3"/></svg>`;
          btn.addEventListener("click", () => downloadHostFile(f.path, f.name, ctx.sessionId));
          row.appendChild(btn);
        }
        body.appendChild(row);
      }
    },
  });
  EnvPanel.register({
    id: "tasks",
    title: () => tr("env.tasks"),
    sessionOnly: true,
    async render(body, ctx) {
      let tasks = envTasksCache.get(ctx.sessionId);
      if (!tasks) {
        tasks = [];
        try {
          const res = await apiFetch(`/api/sessions/${ctx.sessionId}/tasks`);
          if (res.ok) tasks = (await res.json()).tasks || [];
        } catch (_) { /* keep empty */ }
        if (ctx.stale()) return;
        envTasksCache.set(ctx.sessionId, tasks);
      }
      const live = [...(liveActions.get(ctx.sessionId) || new Map()).values()];
      const recent = liveRecent.get(ctx.sessionId);
      const running = tasks.filter((t) => t.status === "running");
      const done = tasks.filter((t) => t.status !== "running");
      const busy = running.length + live.length;
      ctx.setVisible(tasks.length > 0 || live.length > 0 || !!recent);
      ctx.setValue(busy ? `<span class="env-task-live"></span>${busy}` : "");
      scheduleEnvTasksTick(running.length > 0 && EnvPanel.isOpen()); // reopening the panel re-renders
      if (!ctx.open) return;
      body.innerHTML = "";
      appendLiveActionRows(body, live);
      // Between two actions, the last finished one holds its place.
      if (!live.length && recent && recent.last) body.appendChild(liveActionRow(recent.last, false));
      if (recent && recent.done) {
        const count = document.createElement("div");
        count.className = "env-row env-live-count";
        count.innerHTML = `<span class="env-row-icon">${ENV_ICON.check}</span>` +
          `<span class="env-row-text">${escHtml(trN("env.liveDoneCount", recent.done))}</span>`;
        body.appendChild(count);
      }
      for (const t of running) body.appendChild(envTaskRow(t, ctx.sessionId));
      if (done.length) {
        const head = document.createElement("button");
        head.type = "button";
        head.className = "env-row env-row-btn env-tasks-done";
        head.setAttribute("aria-expanded", String(envTasksDoneOpen));
        head.innerHTML = `<span class="env-row-icon">${ENV_ICON.task}</span>` +
          `<span class="env-row-text">${escHtml(tr("env.tasksDone", { n: done.length }))}</span>` +
          `<span class="env-row-meta env-tasks-chevron" aria-hidden="true">${envTasksDoneOpen ? "▾" : "▸"}</span>`;
        head.addEventListener("click", () => { envTasksDoneOpen = !envTasksDoneOpen; EnvPanel.refresh("tasks"); });
        body.appendChild(head);
        if (envTasksDoneOpen) {
          const list = document.createElement("div");
          list.className = "env-tasks-done-list";
          for (const t of done) list.appendChild(envTaskRow(t, ctx.sessionId));
          body.appendChild(list);
        }
      }
    },
  });
  EnvPanel.register({
    id: "changes",
    title: () => tr("env.changes"),
    sessionOnly: true,
    async render(body, ctx) {
      let st = null;
      try {
        const res = await apiFetch(`/api/sessions/${ctx.sessionId}/git`);
        if (res.ok) st = await res.json();
      } catch (_) { /* keep null */ }
      if (ctx.stale()) return;
      const hadBranch = (envGit.get(ctx.sessionId) || {}).branch;
      envGit.set(ctx.sessionId, st || { repo: false });
      if (((st && st.branch) || undefined) !== (hadBranch || undefined)) EnvPanel.refresh("environment");
      const files = st && st.repo ? (st.files || []) : [];
      ctx.setVisible(files.length > 0);
      ctx.setValue(files.length ? `<span class="env-add">+${st.added}</span> <span class="env-del">−${st.removed}</span>` : "");
      if (!ctx.open) return;
      body.innerHTML = "";
      for (const f of files) {
        const row = document.createElement(f.status === "D" ? "div" : "button");
        row.className = "env-row" + (f.status === "D" ? " is-gone" : " env-row-btn");
        row.setAttribute("data-tip", f.path);
        const name = f.path.split("/").pop();
        row.innerHTML = `<span class="env-row-icon">${fileIconSvg(name)}</span>` +
          `<span class="env-row-text">${escHtml(f.path)}</span>` +
          `<span class="env-row-meta"><span class="env-add">+${f.added}</span> <span class="env-del">−${f.removed}</span></span>`;
        if (f.status !== "D") {
          row.type = "button";
          row.addEventListener("click", () => openFileInEditor(f.abs));
        }
        body.appendChild(row);
      }
    },
  });
  EnvPanel.register({
    id: "files",
    title: () => tr("env.files"),
    defaultOpen: false,
    render(body, ctx) {
      if (!body.contains(els.foldersPanel)) body.appendChild(els.foldersPanel);
      const show = ctx.open && EnvPanel.isOpen();
      const was = !foldersCollapsed();
      applyFoldersCollapse(!show);
      if (show && !was) loadFolder();
      const name = (foldersDir || "").split("/").filter(Boolean).pop() || foldersDir || "";
      ctx.setValue(escHtml(name));
    },
  });
}

// refreshFoldersPanel reloads the listing when the panel is open. Called when the
// active session changes, after a "!cd" mutates the cwd, or when the agent
// creates/changes files or folders (see scheduleFoldersRefresh). The reload
// preserves the currently expanded subtree so an agent-driven refresh doesn't
// collapse what the user opened.
async function refreshFoldersPanel() {
  if (foldersCollapsed()) { syncEnvFolder(true); return; }
  const expanded = [];
  for (const li of els.foldersList.querySelectorAll("li.folder-dir.expanded")) {
    if (li.dataset.rel) expanded.push(li.dataset.rel);
  }
  await loadFolder();
  if (!expanded.length) return;
  // Shallowest first so a parent is expanded (and its children fetched) before
  // we try to re-expand a nested child.
  expanded.sort((a, b) => a.split("/").length - b.split("/").length);
  for (const rel of expanded) {
    const li = [...els.foldersList.querySelectorAll("li.folder-dir")].find(x => x.dataset.rel === rel);
    if (!li || li.classList.contains("expanded")) continue;
    const row = li.querySelector(".folder-entry-row");
    const children = li.querySelector(".folder-children");
    if (row && children) await toggleFolderExpand(li, row, children, rel);
  }
}

// syncEnvFolder keeps foldersDir — the working folder the Environment card
// shows — current while the Files card is folded: the listing is not loaded
// then, so fetch it for its directory. Once per session unless forced (the
// cwd moved: a "!cd"); a superseded response is dropped.
let envFolderFor = null, envFolderSeq = 0;
async function syncEnvFolder(force) {
  if (!foldersCollapsed()) return;
  const key = activeSessionId || "";
  if (!force && envFolderFor === key) return;
  envFolderFor = key;
  const mySeq = ++envFolderSeq;
  try {
    const res = await apiFetch(folderApiBase(), { cache: "no-store" });
    if (!res.ok || mySeq !== envFolderSeq) return;
    const data = await res.json();
    if (mySeq !== envFolderSeq || !foldersCollapsed()) return;
    if ((data.dir || "") === foldersDir) return;
    foldersDir = data.dir || "";
    EnvPanel.refresh("environment");
    EnvPanel.refresh("files");
  } catch (_) {}
}

// scheduleFoldersRefresh coalesces bursty refresh requests (an agent turn can
// touch many files) into a single reload shortly after activity settles.
let _foldersRefreshTimer = null;
function scheduleFoldersRefresh() {
  if (foldersCollapsed()) return;
  clearTimeout(_foldersRefreshTimer);
  _foldersRefreshTimer = setTimeout(() => { refreshFoldersPanel(); }, 250);
}

// pathUnderFoldersDir reports whether an absolute path lives inside the folder
// the panel is currently showing (so we only refresh on relevant changes).
function pathUnderFoldersDir(abs) {
  if (!abs || !foldersDir) return false;
  const root = foldersDir === "/" ? "/" : foldersDir.replace(/\/+$/, "") + "/";
  return abs.startsWith(root);
}

// folderApiBase returns the folder endpoint for the current context: the active
// session's working directory when one is active, else the global "no session"
// default environment (so browsing works while a Monaco editor / draft tab is
// active). New chat sessions start at the global root (snapshotted server-side).
function folderApiBase() {
  return activeSessionId ? `/api/sessions/${activeSessionId}/folder` : `/api/folder`;
}

// loadFolder fetches and renders the current working directory listing (active
// session's, or the global default when no session is active).
async function loadFolder(path) {
  try {
    const opts = path != null
      ? { method: "POST", body: JSON.stringify({ path }) }
      : { method: "GET" };
    const res = await apiFetch(folderApiBase(), opts);
    const data = await res.json();
    if (!res.ok) { renderFolder(null, data.error); return; }
    renderFolder(data);
  } catch {
    renderFolder(null, "failed to read folder");
  }
}

// folderUploadBase returns the upload endpoint for the current context (active
// session's working directory, else the global "no session" default).
function folderUploadBase() {
  return activeSessionId
    ? `/api/sessions/${activeSessionId}/folder/upload`
    : `/api/folder/upload`;
}

// collectDropEntries walks a DataTransfer into a flat list of {file, relPath},
// recursing into dropped directories via the webkit entries API so a dropped
// folder uploads with its structure preserved. Falls back to the flat file list
// when the entries API is unavailable.
function collectDropEntries(dt) {
  const items = dt && dt.items;
  if (items && items.length && items[0].webkitGetAsEntry) {
    const out = [];
    const walks = [];
    for (const it of items) {
      const entry = it.webkitGetAsEntry && it.webkitGetAsEntry();
      if (entry) walks.push(walkDropEntry(entry, "", out));
      else if (it.kind === "file") { const f = it.getAsFile(); if (f) out.push({ file: f, relPath: f.name }); }
    }
    return Promise.all(walks).then(() => out);
  }
  return Promise.resolve(Array.from((dt && dt.files) || []).map(f => ({ file: f, relPath: f.name })));
}

// walkDropEntry recurses one FileSystemEntry, appending {file, relPath} to out.
function walkDropEntry(entry, prefix, out) {
  if (entry.isFile) {
    return new Promise((res) => entry.file(
      (f) => { out.push({ file: f, relPath: prefix + entry.name }); res(); },
      () => res()));
  }
  if (entry.isDirectory) {
    const reader = entry.createReader();
    const dirPrefix = prefix + entry.name + "/";
    return new Promise((resolve) => {
      const pending = [];
      // readEntries returns at most ~100 entries per call; keep reading until
      // it yields an empty batch.
      const readBatch = () => reader.readEntries((ents) => {
        if (!ents.length) { Promise.all(pending).then(resolve); return; }
        for (const e of ents) pending.push(walkDropEntry(e, dirPrefix, out));
        readBatch();
      }, () => resolve());
      readBatch();
    });
  }
  return Promise.resolve();
}

// uploadEntriesToFolder POSTs the collected {file, relPath} entries to the
// host filesystem at the Folders-panel cwd (or a `dest` sub-directory of it),
// then refreshes the listing. relPath is sent as each part's filename so the
// server can recreate the folder structure.
async function uploadEntriesToFolder(entries, dest) {
  if (!entries || !entries.length) return;
  const fd = new FormData();
  if (dest) fd.append("dest", dest);
  for (const { file, relPath } of entries) fd.append("files", file, relPath || file.name);
  try {
    const res = await apiFetch(folderUploadBase(), { method: "POST", body: fd });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) { renderFolder(null, data.error || "upload failed"); return; }
    loadFolder(); // re-list the current directory to show the new files
  } catch {
    renderFolder(null, "upload failed");
  }
}

// Drag-and-drop and paste upload into the Folders panel. Dropping onto a folder
// row targets that sub-directory; dropping elsewhere targets the current dir.
(function wireFolderUpload() {
  const panel = els.foldersPanel;
  let dragCounter = 0;
  const hasFiles = (e) => e.dataTransfer && Array.from(e.dataTransfer.types || []).includes("Files");
  panel.addEventListener("dragenter", (e) => {
    if (foldersCollapsed() || !hasFiles(e)) return;
    e.preventDefault(); dragCounter++; panel.classList.add("drag-over");
  });
  panel.addEventListener("dragover", (e) => {
    if (foldersCollapsed() || !hasFiles(e)) return;
    e.preventDefault(); e.dataTransfer.dropEffect = "copy";
  });
  panel.addEventListener("dragleave", () => {
    dragCounter--; if (dragCounter <= 0) { dragCounter = 0; panel.classList.remove("drag-over"); }
  });
  panel.addEventListener("drop", async (e) => {
    if (foldersCollapsed() || !hasFiles(e)) return;
    e.preventDefault(); dragCounter = 0; panel.classList.remove("drag-over");
    // If dropped onto a folder row, upload into that sub-directory.
    const dirLi = e.target.closest && e.target.closest("li.folder-dir");
    const dest = dirLi ? (dirLi.dataset.rel || "") : "";
    const entries = await collectDropEntries(e.dataTransfer);
    uploadEntriesToFolder(entries, dest);
  });

  // Ctrl/Cmd+V while the pointer is over the panel uploads files from the
  // clipboard (e.g. files copied in the OS file manager). Only fires when the
  // clipboard actually carries files — text/ref pastes are left untouched.
  document.addEventListener("paste", (e) => {
    if (!foldersHover || foldersCollapsed()) return;
    const files = Array.from((e.clipboardData && e.clipboardData.files) || []);
    if (!files.length) return;
    e.preventDefault();
    uploadEntriesToFolder(files.map(f => ({ file: f, relPath: f.name })), "");
  });
})();

// ─── Folders panel filesystem operations ──────────────────────────────────────
// An in-app clipboard holding the host path of a file/dir picked via the
// context-menu Cut/Copy. Paste then copies (op:"copy") or moves (op:"cut") it
// server-side into a target directory.
let folderClipboard = null; // { abs, name, isDir, op } | null
function setFolderClipboard(abs, name, isDir, op) { folderClipboard = { abs, name, isDir, op }; }

// folderOpBase returns the endpoint for an op ("copy"/"move"/"delete"/"new"/
// "rename"/"download") in the current context (active session's working dir,
// else the global "no session" default).
function folderOpBase(op) {
  return activeSessionId
    ? `/api/sessions/${activeSessionId}/folder/${op}`
    : `/api/folder/${op}`;
}

// runFolderOp POSTs a JSON body to a folder op endpoint and refreshes the
// listing on success; surfaces the error in the panel otherwise.
async function runFolderOp(op, body, failMsg) {
  try {
    const res = await apiFetch(folderOpBase(op), { method: "POST", body: JSON.stringify(body) });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) { renderFolder(null, data.error || failMsg); return false; }
    loadFolder();
    return true;
  } catch {
    renderFolder(null, failMsg);
    return false;
  }
}

// folderPasteInto pastes the clipboard entry into destAbs (a host directory):
// a "cut" entry is moved (and the clipboard cleared); a "copy" entry is copied.
async function folderPasteInto(destAbs) {
  if (!folderClipboard) return;
  const move = folderClipboard.op === "cut";
  const ok = await runFolderOp(move ? "move" : "copy",
    { src: folderClipboard.abs, dest: destAbs }, move ? "move failed" : "paste failed");
  if (ok && move) folderClipboard = null; // a cut entry is consumed once moved
}

// folderDownload fetches a file (or a directory as a zip) with the auth header
// and triggers a browser "Save as" via an object URL.
async function folderDownload(abs, name, isDir) {
  try {
    const res = await apiFetch(`${folderOpBase("download")}?path=${encodeURIComponent(abs)}`);
    if (!res.ok) { const d = await res.json().catch(() => ({})); renderFolder(null, d.error || "download failed"); return; }
    const blob = await res.blob();
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = isDir ? `${name}.zip` : name;
    document.body.appendChild(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  } catch {
    renderFolder(null, "download failed");
  }
}

// folderDelete removes a file/dir after confirmation.
async function folderDelete(abs, name, isDir) {
  const ok = await uiConfirm({
    title: tr(isDir ? "app.folder.deleteFolder" : "app.folder.deleteFile"),
    message: tr(isDir ? "app.folder.deleteMsgFolder" : "app.folder.deleteMsgFile", { name }),
    confirmText: tr("common.delete"),
    danger: true,
  });
  if (!ok) return;
  runFolderOp("delete", { path: abs }, tr("app.folder.deleteFailed"));
}

// folderNewEntry prompts for a name and creates a file or folder inside dirAbs.
async function folderNewEntry(dirAbs, kind) {
  const name = await uiPrompt({
    title: tr(kind === "dir" ? "app.folder.newFolder" : "app.folder.newFile"),
    label: tr("common.name"),
    placeholder: kind === "dir" ? "my-folder" : "file.txt",
    confirmText: tr("common.create"),
  });
  if (!name) return;
  runFolderOp("new", { dir: dirAbs, name, kind }, tr("app.folder.createFailed"));
}

// folderRename prompts for a new name and renames the entry in place.
async function folderRename(abs, name) {
  const next = await uiPrompt({ title: tr("common.rename"), label: tr("app.folder.newName"), value: name, confirmText: tr("common.rename") });
  if (!next || next === name) return;
  runFolderOp("rename", { src: abs, name: next }, tr("app.folder.renameFailed"));
}

// folderMoveTo / folderCopyTo prompt for a destination directory (prefilled with
// the current dir) and move/copy the entry there.
async function folderMoveTo(abs) {
  const dest = await uiPrompt({ title: tr("app.folder.moveTo"), label: tr("app.folder.destDir"), value: foldersDir, confirmText: tr("common.move") });
  if (!dest) return;
  runFolderOp("move", { src: abs, dest }, tr("app.folder.moveFailed"));
}
async function folderCopyTo(abs) {
  const dest = await uiPrompt({ title: tr("app.folder.copyTo"), label: tr("app.folder.destDir"), value: foldersDir, confirmText: tr("common.copy") });
  if (!dest) return;
  runFolderOp("copy", { src: abs, dest }, tr("app.folder.copyFailed"));
}

// ─── Generic themed modal helpers (prompt / confirm) ──────────────────────────
// Lightweight overlays reusing the .user-cmd-modal-* classes, created on demand
// and removed on close. uiPrompt resolves to the trimmed string (or null when
// cancelled); uiConfirm resolves to a boolean.
function uiModalShell(titleText) {
  const overlay = document.createElement("div");
  overlay.className = "ui-modal-overlay";
  overlay.innerHTML = `
    <div class="ui-modal" role="dialog" aria-modal="true">
      <div class="user-cmd-modal-header">
        <span class="ui-modal-title"></span>
        <button type="button" class="ui-modal-close" aria-label="${escHtml(tr("common.close"))}">
          <svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><line x1="18" y1="6" x2="6" y2="18"/><line x1="6" y1="6" x2="18" y2="18"/></svg>
        </button>
      </div>
      <div class="user-cmd-modal-body"></div>
      <div class="user-cmd-modal-footer">
        <button type="button" class="ui-modal-cancel">${escHtml(tr("common.cancel"))}</button>
        <button type="button" class="primary ui-modal-ok"></button>
      </div>
    </div>`;
  overlay.querySelector(".ui-modal-title").textContent = titleText || "";
  document.body.appendChild(overlay);
  return overlay;
}

function uiPrompt({ title, label, value, placeholder, confirmText }) {
  return new Promise((resolve) => {
    const overlay = uiModalShell(title);
    const body = overlay.querySelector(".user-cmd-modal-body");
    body.innerHTML = `<label class="user-cmd-field"><span class="user-cmd-field-label"></span><input type="text" autocomplete="off" spellcheck="false" /></label>`;
    body.querySelector(".user-cmd-field-label").textContent = label || tr("common.name");
    const input = body.querySelector("input");
    input.value = value || "";
    input.placeholder = placeholder || "";
    const ok = overlay.querySelector(".ui-modal-ok");
    ok.textContent = confirmText || tr("common.ok");
    let done = false;
    const close = (val) => { if (done) return; done = true; overlay.remove(); document.removeEventListener("keydown", onKey, true); resolve(val); };
    const submit = () => close(input.value.trim() || null);
    overlay.querySelector(".ui-modal-ok").addEventListener("click", submit);
    overlay.querySelector(".ui-modal-cancel").addEventListener("click", () => close(null));
    overlay.querySelector(".ui-modal-close").addEventListener("click", () => close(null));
    overlay.addEventListener("mousedown", (e) => { if (e.target === overlay) close(null); });
    const onKey = (e) => {
      if (e.key === "Escape") { e.preventDefault(); close(null); }
      else if (e.key === "Enter" && document.activeElement === input) { e.preventDefault(); submit(); }
    };
    document.addEventListener("keydown", onKey, true);
    setTimeout(() => { input.focus(); input.select(); }, 0);
  });
}

// uiConfirm resolves true/false. When a `checkbox` option
// ({ label, checked? }) is passed it renders an extra toggle below the message
// and resolves an OBJECT { ok, checked } instead — so existing boolean callers
// are unaffected and only checkbox callers opt into the richer result.
function uiConfirm({ title, message, confirmText, cancelText, danger, checkbox }) {
  return new Promise((resolve) => {
    const overlay = uiModalShell(title);
    const cbHtml = checkbox
      ? `<label class="ui-modal-check"><input type="checkbox"${checkbox.checked ? " checked" : ""}> <span></span></label>`
      : "";
    overlay.querySelector(".user-cmd-modal-body").innerHTML = `<div class="ui-modal-message"></div>${cbHtml}`;
    overlay.querySelector(".ui-modal-message").textContent = message || tr("common.areYouSure");
    let cbEl = null;
    if (checkbox) {
      cbEl = overlay.querySelector(".ui-modal-check input");
      overlay.querySelector(".ui-modal-check span").textContent = checkbox.label || "";
    }
    const ok = overlay.querySelector(".ui-modal-ok");
    ok.textContent = confirmText || tr("common.ok");
    if (cancelText) overlay.querySelector(".ui-modal-cancel").textContent = cancelText;
    if (danger) ok.classList.add("danger");
    let done = false;
    const result = (val) => checkbox ? { ok: val, checked: !!(cbEl && cbEl.checked) } : val;
    const close = (val) => { if (done) return; done = true; overlay.remove(); document.removeEventListener("keydown", onKey, true); resolve(result(val)); };
    ok.addEventListener("click", () => close(true));
    overlay.querySelector(".ui-modal-cancel").addEventListener("click", () => close(false));
    overlay.querySelector(".ui-modal-close").addEventListener("click", () => close(false));
    overlay.addEventListener("mousedown", (e) => { if (e.target === overlay) close(false); });
    const onKey = (e) => {
      if (e.key === "Escape") { e.preventDefault(); close(false); }
      else if (e.key === "Enter") { e.preventDefault(); close(true); }
    };
    document.addEventListener("keydown", onKey, true);
    setTimeout(() => ok.focus(), 0);
  });
}

// ─── Self-update (new-release button + install dialog) ───────────────────────
// The server polls GitHub for a newer stable release; checkForUpdate reads the
// cached result and reveals the blue "Update" button in the sidebar header.
// Clicking it opens a dialog that installs the new package for the detected
// install method (deb/rpm prompt for a sudo password), with a manual-steps
// fallback when an automated install isn't possible or fails.
let updateStatus = null; // last { current, latest, available, method, asset_name, manual_steps, release_url }

async function checkForUpdate() {
  const btn = document.getElementById("update-btn");
  if (!btn) return;
  try {
    const res = await apiFetch("/api/update/status");
    if (!res.ok) return;
    updateStatus = await res.json();
  } catch (_) { return; /* best-effort */ }
  if (updateStatus && updateStatus.available) {
    const label = btn.querySelector(".update-btn-label");
    if (label) label.textContent = `Update → v${updateStatus.latest}`;
    btn.setAttribute("data-tip", `omnis v${updateStatus.latest} is available (you have v${updateStatus.current || "?"}) — click to update`);
    btn.hidden = false;
  } else {
    btn.hidden = true;
  }
}

function manualStepsHtml(steps) {
  if (!steps || !steps.length) return "";
  const items = steps.map(s => `<li><code>${escHtml(s)}</code></li>`).join("");
  return `<div class="update-manual"><div class="update-manual-title">Manual install steps</div><ol class="update-manual-list">${items}</ol></div>`;
}

function openUpdateDialog() {
  const st = updateStatus;
  if (!st || !st.available) return;
  const needsSudo = st.method === "deb" || st.method === "rpm";
  const overlay = uiModalShell("Update omnis");
  const body = overlay.querySelector(".user-cmd-modal-body");
  body.innerHTML = `
    <div class="update-dialog">
      <div class="update-versions">
        <span class="update-cur">v${escHtml(st.current || "?")}</span>
        <span class="update-arrow">→</span>
        <span class="update-new">v${escHtml(st.latest || "?")}</span>
      </div>
      <div class="update-method">${escHtml(tr("app.update.installMethod"))} <strong>${escHtml(st.method || "unknown")}</strong></div>
      ${needsSudo ? `<label class="user-cmd-field"><span class="user-cmd-field-label">${escHtml(tr("app.update.sudoPassword"))}</span><input type="password" class="update-pass" autocomplete="off" /></label>` : ""}
      <div class="update-result" hidden></div>
    </div>`;
  const ok = overlay.querySelector(".ui-modal-ok");
  ok.textContent = tr("app.update.install");
  const result = body.querySelector(".update-result");
  const passInput = body.querySelector(".update-pass");

  let done = false;
  const close = () => { if (done) return; done = true; overlay.remove(); document.removeEventListener("keydown", onKey, true); };
  overlay.querySelector(".ui-modal-cancel").addEventListener("click", close);
  overlay.querySelector(".ui-modal-close").addEventListener("click", close);
  overlay.addEventListener("mousedown", (e) => { if (e.target === overlay) close(); });

  const showManual = (extraMsg) => {
    result.hidden = false;
    result.innerHTML = (extraMsg ? `<div class="update-error">${escHtml(extraMsg)}</div>` : "") + manualStepsHtml(st.manual_steps);
  };

  const doInstall = async () => {
    ok.disabled = true;
    ok.textContent = tr("app.update.installing");
    result.hidden = false;
    result.innerHTML = `<div class="update-progress">${escHtml(tr("app.update.downloading"))}</div>`;
    try {
      const res = await apiFetch("/api/update/install", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ password: passInput ? passInput.value : "" }),
      });
      const j = await res.json().catch(() => ({}));
      if (res.ok && j.ok) {
        ok.textContent = tr("app.update.restartNow");
        ok.disabled = false;
        result.innerHTML = `<div class="update-success">${escHtml(tr("app.update.installedRestart", { version: st.latest }))}</div>`;
        // Re-point the primary button to restart.
        ok.replaceWith(ok.cloneNode(true));
        const restartBtn = overlay.querySelector(".ui-modal-ok");
        restartBtn.textContent = tr("app.update.restartNow");
        restartBtn.addEventListener("click", () => { close(); restartServerAndReload(); });
      } else {
        ok.disabled = false;
        ok.textContent = tr("app.update.install");
        showManual(j.error || tr("app.update.installFailed"));
      }
    } catch (e) {
      ok.disabled = false;
      ok.textContent = tr("app.update.install");
      showManual(String(e && e.message || e));
    }
  };

  // For a raw/unknown method there is no automated install — show manual steps
  // immediately and relabel the primary button.
  if (st.method === "raw" || st.method === "unknown") {
    ok.textContent = tr("app.update.showManual");
    ok.addEventListener("click", () => showManual(""));
  } else {
    ok.addEventListener("click", doInstall);
  }

  const onKey = (e) => { if (e.key === "Escape") { e.preventDefault(); close(); } };
  document.addEventListener("keydown", onKey, true);
  setTimeout(() => { (passInput || ok).focus(); }, 0);
}

// restartServerAndReload triggers the existing /api/server/restart endpoint and
// reloads the page once the server is reachable again (mirrors the Settings
// restart flow so the new binary is picked up by the re-exec).
async function restartServerAndReload() {
  try {
    const r = await apiFetch("/api/server/restart", { method: "POST" });
    if (!r.ok) throw new Error(`HTTP ${r.status}`);
  } catch (_) { /* the process may already be tearing down */ }
  const start = Date.now();
  const tick = async () => {
    try {
      const h = await fetch((window.BASE_PATH || "") + "/api/health");
      if (h.ok) { window.location.reload(); return; }
    } catch (_) { /* not back yet */ }
    if (Date.now() - start > 30000) return; // give up quietly
    setTimeout(tick, 750);
  };
  setTimeout(tick, 1000);
}

// ─── Provider connection health ──────────────────────────────────────────────
// On boot (and after a config reload) probe every configured model provider via
// GET /api/providers/health. When any provider can't connect, reveal the orange
// warning banner inside each chat pane — above the composer in an active chat,
// and above the "Start a new chat" button in an empty/draft pane. Clicking it
// opens a popup to fix the base URL / API key and reload the agent. Best-effort:
// any failure to reach the health endpoint itself leaves the banners hidden (no
// false alarm).
let providerHealthState = null; // last { ok, providers:[{ref,kind,base_url,has_api_key,ok,error}] }

async function checkProviderHealth() {
  try {
    const res = await apiFetch("/api/providers/health");
    if (!res.ok) return;
    providerHealthState = await res.json();
  } catch (_) { return; /* best-effort */ }
  renderProviderWarning();
}

// providerWarningBad returns the providers from the last probe that failed.
function providerWarningBad() {
  return (providerHealthState?.providers || []).filter(p => !p.ok);
}

// applyProviderWarning toggles a single pane's warning banners (composer + picker
// variants together — the pane-picker overlay decides which is on screen) from
// the cached health state, so a freshly created/split pane reflects it too.
function applyProviderWarning(panel) {
  if (!panel || !panel.root) return;
  const bad = providerWarningBad();
  const show = bad.length > 0;
  const tip = show
    ? `Can't reach model provider${bad.length > 1 ? "s" : ""}: ${bad.map(p => p.ref).join(", ")} — click to fix`
    : "";
  for (const b of panel.root.querySelectorAll(".provider-warn-banner")) {
    b.hidden = !show;
    if (show) b.setAttribute("data-tip", tip);
  }
}

// renderProviderWarning refreshes the warning banners across every pane.
function renderProviderWarning() {
  for (const p of panels) applyProviderWarning(p);
}

// openProviderHealthModal shows a popup listing the unreachable providers (or
// all of them when none are currently failing) with editable base URL + API key
// fields. Saving goes through the Settings store's models section (the
// authored doc, If-Match, reload, the restart flag and an Undo toast), then
// re-probes so the user sees whether the fix worked.
async function openProviderHealthModal() {
  await checkProviderHealth(); // freshest verdict before opening
  const health = providerHealthState || { providers: [] };
  const failing = (health.providers || []).filter(p => !p.ok);
  const list = failing.length ? failing : (health.providers || []);

  // The authored models.json the store holds (env-var references and the
  // fields the popup does not touch are kept); its ETag guards the save.
  const OSet = window.OmnisSettings || {};
  const models = OSet.store && OSet.store.default ? OSet.store.default.section("models") : null;
  let raw = {};
  try {
    if (models) raw = (await models.load({ force: true })) || {};
  } catch (_) { /* fall through with empty raw */ }
  if (!raw.providers || typeof raw.providers !== "object") raw.providers = {};

  const overlay = uiModalShell("Model connection");
  overlay.classList.add("provider-health-modal");
  const body = overlay.querySelector(".user-cmd-modal-body");

  const intro = document.createElement("p");
  intro.className = "provider-health-intro";
  intro.textContent = failing.length
    ? "These model providers couldn't be reached. Update the base URL and/or API key, then save to reload the agent."
    : "All providers responded. You can still update a provider's base URL or API key here.";
  body.appendChild(intro);

  // Resolve a health ref (lower-cased) back to its raw models.json provider key.
  const rawKeyFor = (ref) => {
    const lc = String(ref).toLowerCase();
    return Object.keys(raw.providers).find(k => k.toLowerCase() === lc) || ref;
  };

  const fields = [];
  for (const p of list) {
    const rk = rawKeyFor(p.ref);
    const prov = raw.providers[rk] || {};
    const card = document.createElement("div");
    card.className = "provider-health-card";
    card.innerHTML = `
      <div class="provider-health-name">${escHtml(p.ref)} <span class="provider-health-kind">${escHtml(p.kind || "")}</span></div>
      ${p.error ? `<div class="provider-health-error">${escHtml(p.error)}</div>` : ""}
      <label class="user-cmd-field"><span class="user-cmd-field-label">Base URL</span>
        <input type="text" class="ph-base" autocomplete="off" spellcheck="false" placeholder="https://api.example.com/v1" /></label>
      <label class="user-cmd-field"><span class="user-cmd-field-label">API key</span>
        <input type="password" class="ph-key" autocomplete="off" placeholder="${prov.api_key ? "leave blank to keep current" : "enter API key"}" /></label>
      <div class="provider-health-actions">
        <button type="button" class="ph-test">Test connection</button>
        <span class="ph-test-status"></span>
      </div>`;
    card.querySelector(".ph-base").value = prov.base_url || "";
    const errEl = card.querySelector(".provider-health-error");
    const testBtn = card.querySelector(".ph-test");
    const testStatus = card.querySelector(".ph-test-status");
    const f = { ref: p.ref, kind: p.kind, rk, baseEl: card.querySelector(".ph-base"), keyEl: card.querySelector(".ph-key") };
    testBtn.addEventListener("click", async () => {
      testBtn.disabled = true;
      testStatus.className = "ph-test-status";
      testStatus.textContent = tr("app.provider.testing");
      try {
        const res = await apiFetch("/api/providers/test", {
          method: "POST",
          body: JSON.stringify({ ref: f.ref, kind: f.kind, base_url: f.baseEl.value.trim(), api_key: f.keyEl.value.trim() }),
        });
        const data = await res.json().catch(() => ({}));
        if (res.ok && data.ok) {
          testStatus.className = "ph-test-status is-ok";
          testStatus.textContent = typeof data.model_count === "number"
            ? tr("app.provider.testedCount", { count: data.model_count })
            : tr("app.provider.tested");
          if (errEl) errEl.hidden = true; // stale boot-time error no longer applies
        } else {
          testStatus.className = "ph-test-status is-error";
          testStatus.textContent = data.error || `HTTP ${res.status}`;
        }
      } catch (e) {
        testStatus.className = "ph-test-status is-error";
        testStatus.textContent = e.message || tr("app.provider.testFailed");
      } finally {
        testBtn.disabled = false;
      }
    });
    body.appendChild(card);
    fields.push(f);
  }

  const status = document.createElement("div");
  status.className = "provider-health-status";
  status.hidden = true;
  body.appendChild(status);

  const ok = overlay.querySelector(".ui-modal-ok");
  ok.textContent = tr("app.provider.saveReload");

  let done = false;
  const close = () => {
    if (done) return;
    done = true;
    overlay.remove();
    document.removeEventListener("keydown", onKey, true);
  };
  const onKey = (e) => { if (e.key === "Escape") { e.preventDefault(); close(); } };
  document.addEventListener("keydown", onKey, true);
  overlay.querySelector(".ui-modal-cancel").addEventListener("click", close);
  overlay.querySelector(".ui-modal-close").addEventListener("click", close);
  overlay.addEventListener("mousedown", (e) => { if (e.target === overlay) close(); });

  const setStatus = (text, cls) => {
    status.hidden = false;
    status.className = "provider-health-status" + (cls ? " " + cls : "");
    status.textContent = text;
  };

  ok.addEventListener("click", async () => {
    if (!models) { setStatus(tr("app.provider.noStore"), "is-error"); return; }
    const edits = fields.map((f) => ({ rk: f.rk, base: f.baseEl.value.trim(), key: f.keyEl.value.trim() }));
    ok.disabled = true;
    setStatus(tr("app.provider.saving"));
    try {
      // Apply the edits onto the providers block of the doc the store holds
      // at write time. The store reloads the agent after the write.
      const res = await models.save((doc) => {
        if (!doc.providers || typeof doc.providers !== "object") doc.providers = {};
        for (const e of edits) {
          const prov = doc.providers[e.rk] || (doc.providers[e.rk] = {});
          prov.base_url = e.base;
          if (e.key) prov.api_key = e.key; // blank keeps the existing value / env ref
        }
      }, { quietError: true });
      if (!res || !res.ok) {
        ok.disabled = false;
        if (res && res.reason === "conflict") {
          // Take the new version: the next Save applies the typed values
          // (base URL, a non-blank key) over it.
          await models.load({ force: true }).catch(() => {});
          setStatus(tr("app.provider.conflictRetry"), "is-error");
        } else setStatus(tr("app.provider.failed", { error: (res && res.message) || "" }), "is-error");
        return;
      }
      // The store's reload already announced "omnis:config-reloaded".
      await checkProviderHealth();
      const stillBad = (providerHealthState?.providers || []).filter(p => !p.ok);
      if (stillBad.length) {
        ok.disabled = false;
        setStatus(tr("app.provider.stillBad", { providers: stillBad.map(p => p.ref).join(", ") }), "is-error");
      } else {
        setStatus(tr("app.provider.connected"), "is-ok");
        setTimeout(close, 1000);
      }
    } catch (e) {
      ok.disabled = false;
      setStatus(tr("app.provider.failed", { error: e.message }), "is-error");
    }
  });
}

// Entry icons for the Folders tree (module scope so the recursive entry builder
// can reuse them).
const FOLDER_SVG = `<svg class="folder-entry-icon" width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/></svg>`;
const FOLDER_FILE_SVG = `<svg class="folder-entry-icon" width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><polyline points="14 2 14 8 20 8"/></svg>`;
const FOLDER_UP_SVG = `<svg class="folder-entry-icon" width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M9 14 4 9l5-5"/><path d="M4 9h10.5a5.5 5.5 0 0 1 5.5 5.5 5.5 5.5 0 0 1-5.5 5.5H11"/></svg>`;

// File-type glyphs for the Folders tree (VS Code / Seti style): a recognised
// extension renders as a coloured document glyph with a short label, both in the
// language brand colour on a transparent background; unknown types fall back to
// the neutral (currentColor) document icon. Keyed by lower-cased extension;
// FILE_NAMES keys on whole names.
const FILE_TYPES = {
  go: { label: "GO", color: "#00add8" }, mod: { label: "GO", color: "#00add8" }, sum: { label: "GO", color: "#00add8" },
  js: { label: "JS", color: "#e8d44d" }, mjs: { label: "JS", color: "#e8d44d" }, cjs: { label: "JS", color: "#e8d44d" },
  jsx: { label: "JSX", color: "#61dafb" }, ts: { label: "TS", color: "#3178c6" }, tsx: { label: "TSX", color: "#61dafb" },
  html: { label: "<>", color: "#e34c26" }, htm: { label: "<>", color: "#e34c26" },
  css: { label: "CSS", color: "#519aba" }, scss: { label: "SCSS", color: "#c6538c" }, sass: { label: "SASS", color: "#c6538c" },
  json: { label: "{}", color: "#cbcb41" }, jsonc: { label: "{}", color: "#cbcb41" },
  md: { label: "MD", color: "#519aba" }, markdown: { label: "MD", color: "#519aba" },
  py: { label: "PY", color: "#3572a5" }, rs: { label: "RS", color: "#dea584" }, rb: { label: "RB", color: "#cc342d" },
  java: { label: "JV", color: "#cc8e34" }, c: { label: "C", color: "#7f95a3" }, h: { label: "H", color: "#7f95a3" },
  cpp: { label: "C++", color: "#f34b7d" }, cc: { label: "C++", color: "#f34b7d" }, hpp: { label: "H++", color: "#f34b7d" },
  cs: { label: "C#", color: "#37a533" }, php: { label: "PHP", color: "#6a74b3" }, swift: { label: "SW", color: "#f05138" },
  kt: { label: "KT", color: "#a97bff" }, sh: { label: "SH", color: "#89e051" }, bash: { label: "SH", color: "#89e051" }, zsh: { label: "SH", color: "#89e051" },
  yml: { label: "YML", color: "#cb6b6b" }, yaml: { label: "YML", color: "#cb6b6b" }, toml: { label: "TOM", color: "#bb7755" },
  ini: { label: "INI", color: "#8a9aa3" }, cfg: { label: "CFG", color: "#8a9aa3" }, conf: { label: "CFG", color: "#8a9aa3" }, env: { label: "ENV", color: "#67b06a" },
  sql: { label: "SQL", color: "#e0922f" }, xml: { label: "XML", color: "#e3a04c" }, svg: { label: "SVG", color: "#b073d6" },
  png: { label: "IMG", color: "#b073d6" }, jpg: { label: "IMG", color: "#b073d6" }, jpeg: { label: "IMG", color: "#b073d6" }, gif: { label: "IMG", color: "#b073d6" }, webp: { label: "IMG", color: "#b073d6" }, ico: { label: "IMG", color: "#b073d6" },
  pdf: { label: "PDF", color: "#d4564b" }, txt: { label: "TXT", color: "#8a9aa3" }, log: { label: "LOG", color: "#8a9aa3" }, lock: { label: "LCK", color: "#8a9aa3" },
  zip: { label: "ZIP", color: "#8a9aa3" }, gz: { label: "GZ", color: "#8a9aa3" }, tar: { label: "TAR", color: "#8a9aa3" },
};
const FILE_NAMES = {
  "go.mod": { label: "GO", color: "#00add8" }, "go.sum": { label: "GO", color: "#00add8" },
  "makefile": { label: "MK", color: "#8a9aa3" }, "license": { label: "LIC", color: "#8a9aa3" },
  ".gitignore": { label: "GIT", color: "#f14e32" }, ".env": { label: "ENV", color: "#67b06a" },
};

// fileTypeInfo resolves a file name to its glyph descriptor, or null (→ generic
// document icon) when the type isn't recognised.
function fileTypeInfo(name) {
  const lower = name.toLowerCase();
  if (FILE_NAMES[lower]) return FILE_NAMES[lower];
  if (lower === "dockerfile" || lower.startsWith("dockerfile.")) return { label: "DCK", color: "#3a8fc4" };
  const dot = lower.lastIndexOf(".");
  if (dot <= 0) return null; // no extension, or a dotfile we don't special-case
  return FILE_TYPES[lower.slice(dot + 1)] || null;
}

// fileIconSvg returns the coloured document glyph for a recognised file type
// (transparent background, language-coloured outline + label), else the generic
// neutral document icon.
function fileIconSvg(name) {
  const info = fileTypeInfo(name);
  if (!info) return FOLDER_FILE_SVG;
  const c = info.color;
  const fs = info.label.length >= 3 ? 7 : 9;
  return `<svg class="folder-entry-icon file-glyph" width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="${c}" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">`
    + `<path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/>`
    + `<polyline points="14 2 14 8 20 8"/>`
    + `<text x="11.5" y="18.5" text-anchor="middle" stroke="none" fill="${c}" font-family="ui-monospace,Menlo,Consolas,monospace" font-weight="700" font-size="${fs}">${escHtml(info.label)}</text>`
    + `</svg>`;
}

// wireClickDblClick distinguishes a single click from a double click on el.
// A single click is delayed briefly; a double click cancels the pending single
// and fires the double handler instead.
function wireClickDblClick(el, single, double) {
  let timer = null;
  el.addEventListener("click", () => {
    if (timer) return;
    timer = setTimeout(() => { timer = null; single(); }, 220);
  });
  el.addEventListener("dblclick", () => {
    if (timer) { clearTimeout(timer); timer = null; }
    double();
  });
}

// lastCopiedRef holds the "@path" reference most recently copied from the
// Folders panel (Ctrl/Cmd+C). The composer's paste handler uses it to recognise
// our own ref on the clipboard and insert it space-padded; everything else
// pastes natively.
let lastCopiedRef = "";

// insertRefIntoComposer inserts a ready "@path" reference (ref already includes
// the leading "@") into a pane's composer at the caret, padding with spaces so
// it stays a valid file ref.
function insertRefIntoComposer(panel, ref) {
  if (!panel || !panel.els || !panel.els.prompt) return;
  const el = panel.els.prompt;
  const start = el.selectionStart ?? el.value.length;
  const end = el.selectionEnd ?? el.value.length;
  const before = el.value.slice(0, start);
  const after = el.value.slice(end);
  const lead = before && !/\s$/.test(before) ? " " : "";
  const trail = after && !/^\s/.test(after) ? " " : (after ? "" : " ");
  const insert = lead + ref + trail;
  el.value = before + insert + after;
  const caret = before.length + insert.length;
  el.setSelectionRange(caret, caret);
  el.focus();
  el.dispatchEvent(new Event("input")); // refresh ref highlight + auto-grow
}

// insertFileRef inserts an "@rel" reference into the focused pane's composer.
function insertFileRef(rel) {
  insertRefIntoComposer(focusedPanel(), "@" + rel);
}

// copyFileRef copies an "@rel" reference to the system clipboard (with a legacy
// execCommand fallback for non-secure contexts) and remembers it in
// lastCopiedRef. The copied row keeps a persistent "copied" marker (cleared
// from any previously-copied row) so the user can see which item is armed for
// pasting; markCopiedRow re-applies it across tree re-renders.
// writeClipboard copies text to the system clipboard, with a legacy
// execCommand fallback for non-secure (plain-http) contexts.
async function writeClipboard(text) {
  try {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      await navigator.clipboard.writeText(text);
      return;
    }
  } catch { /* fall through to execCommand */ }
  try {
    const ta = document.createElement("textarea");
    ta.value = text;
    ta.style.cssText = "position:fixed;top:0;left:0;opacity:0;";
    document.body.appendChild(ta);
    ta.select();
    document.execCommand("copy");
    document.body.removeChild(ta);
  } catch { /* clipboard unavailable */ }
}

async function copyFileRef(rel, rowEl) {
  const ref = "@" + rel;
  lastCopiedRef = ref;
  await writeClipboard(ref);
  // Clear the marker from any previously-copied row, then mark this one. A brief
  // "flash" class layers a one-shot pulse on top of the persistent highlight.
  for (const r of els.foldersList.querySelectorAll(".folder-entry-row.copied")) {
    r.classList.remove("copied");
  }
  if (rowEl) {
    rowEl.classList.add("copied", "flash");
    setTimeout(() => rowEl.classList.remove("flash"), 600);
  }
}

// markCopiedRow re-applies the persistent "copied" highlight to an entry row
// when it matches the currently-armed lastCopiedRef (entries are rebuilt on
// every render / lazy expand, which would otherwise drop the class).
function markCopiedRow(row, rel) {
  if (lastCopiedRef && "@" + rel === lastCopiedRef) row.classList.add("copied");
}

// clearCopiedRef disarms the current Folders-panel selection: forgets
// lastCopiedRef and strips the persistent highlight from every row.
function clearCopiedRef() {
  lastCopiedRef = "";
  for (const r of els.foldersList.querySelectorAll(".folder-entry-row.copied")) {
    r.classList.remove("copied");
  }
}

// Escape clears the armed selection while the pointer is over the Folders panel.
let foldersHover = false;
els.foldersPanel.addEventListener("mouseenter", () => { foldersHover = true; });
els.foldersPanel.addEventListener("mouseleave", () => { foldersHover = false; });
document.addEventListener("keydown", (e) => {
  if (e.key === "Escape" && foldersHover && lastCopiedRef) {
    e.preventDefault();
    clearCopiedRef();
  }
});

// Right-clicking the path header (or empty list area) offers "Paste here" into
// the current directory — the target with no folder row to right-click (e.g. the
// root). Only shown when the in-app clipboard holds an entry.
function openFolderDirCtxMenu(ev) {
  if (!foldersDir) return;
  const items = [];
  items.push([tr("menu.openTerminalHere"), () => openDockTerminal({ cwd: foldersDir })]);
  items.push(SEP);
  items.push([tr("menu.newFile"), () => folderNewEntry(foldersDir, "file")]);
  items.push([tr("menu.newFolder"), () => folderNewEntry(foldersDir, "dir")]);
  if (folderClipboard) {
    items.push([folderClipboard.name ? tr("menu.pasteHereNamed", { name: folderClipboard.name }) : tr("menu.pasteHere"), () => folderPasteInto(foldersDir)]);
  }
  items.push(SEP);
  items.push([tr("menu.downloadFolder"), () => folderDownload(foldersDir, foldersDir.split("/").filter(Boolean).pop() || "root", true)]);
  items.push([tr("menu.copyPath"), () => writeClipboard(foldersDir)]);
  showFolderCtxMenu(ev, items);
}
els.foldersPath.addEventListener("contextmenu", openFolderDirCtxMenu);
els.foldersList.addEventListener("contextmenu", (ev) => {
  // Only the empty area of the list — entry rows + the ".." row have their own
  // handlers.
  if (ev.target.closest(".folder-entry-row") || ev.target.closest("li.folder-up")) return;
  openFolderDirCtxMenu(ev);
});

// parentDirAbs returns the absolute path of the current dir's parent (the ".."
// target); clamps at the filesystem root.
function parentDirAbs() {
  const d = (foldersDir || "").replace(/\/+$/, "");
  const idx = d.lastIndexOf("/");
  return idx <= 0 ? "/" : d.slice(0, idx);
}

// Context menu for the ".." (parent) row. ".." is a navigable directory, so the
// filesystem container actions (download / new / paste / copy-path) apply to the
// parent directory, while the entry-targeting actions (cut / copy / rename /
// move / copy-to / delete) make no sense for ".." and are shown greyed out.
// EXCEPTION: "Open Chat here" / "Open Terminal here" root at the *currently
// displayed* folder (foldersDir), not the parent — users read "here" as "the
// folder I'm looking at", and the parent surprised them by landing on the app
// root when they'd navigated just one level down.
function openFolderUpCtxMenu(ev) {
  const abs = parentDirAbs();
  const cur = foldersDir; // the folder currently shown in the panel
  const name = abs.split("/").filter(Boolean).pop() || "root";
  const D = { disabled: true };
  const items = [
    [tr("menu.openChatHere"), () => openNewChatDraft({ dir: cur })],
    [tr("menu.openTerminalHere"), () => openDockTerminal({ cwd: cur })],
    [tr("menu.download"), () => folderDownload(abs, name, true)],
    SEP,
    [tr("menu.newFile"), () => folderNewEntry(abs, "file")],
    [tr("menu.newFolder"), () => folderNewEntry(abs, "dir")],
  ];
  if (folderClipboard) {
    items.push([folderClipboard.name ? tr("menu.pasteNamed", { name: folderClipboard.name }) : tr("menu.paste"), () => folderPasteInto(abs)]);
  }
  items.push(
    SEP,
    [tr("menu.cut"), null, D],
    [tr("menu.copy"), null, D],
    [tr("menu.copyPath"), () => writeClipboard(abs)],
    SEP,
    [tr("menu.renameDots"), null, D],
    [tr("menu.moveTo"), null, D],
    [tr("menu.copyTo"), null, D],
    [tr("menu.delete"), null, D],
  );
  showFolderCtxMenu(ev, items);
}

// buildFolderEntry builds one <li> for the Folders tree. Directories carry a
// collapsible nested <ul> (lazy-loaded on first expand) and respond to a single
// click with expand/collapse, a double click with "navigate into" (mutates the
// session cwd). Files do nothing on single click and insert an "@rel" reference
// on double click. `rel` is the path of this entry relative to the session cwd.
// ─── Folders panel context menu ───────────────────────────────────────────────
// Right-clicking a folder/file row opens a small themed menu (body-appended so it
// escapes panel overflow). Items adapt to the entry kind + state:
//   folder: Open Chat here · Copy path · [Add to chat editor]
//   file:   Open · Copy path · [Add to chat editor] · [Save (when dirty)]
// (bracketed items appear conditionally).
let folderCtxMenu = null;
function ensureFolderCtxMenu() {
  if (folderCtxMenu) return folderCtxMenu;
  const m = document.createElement("div");
  m.id = "folder-ctx-menu";
  m.hidden = true;
  document.body.appendChild(m);
  folderCtxMenu = m;
  // Close on any click/right-click/scroll anywhere — in the CAPTURE phase so it
  // fires even when an app element stops propagation on its own click handler.
  // A menu item's own action still runs: the click event is already in flight to
  // the button, so hiding the menu here doesn't cancel it.
  // A click on an item that opens a submenu must not close the menu.
  document.addEventListener("click", (e) => {
    if (e.target && e.target.closest && e.target.closest(".ctx-has-submenu")) return;
    hideFolderCtxMenu();
  }, true);
  document.addEventListener("contextmenu", (e) => {
    if (!m.contains(e.target) && !(folderCtxSubmenu && folderCtxSubmenu.contains(e.target))) hideFolderCtxMenu();
  }, true);
  document.addEventListener("keydown", (e) => { if (e.key === "Escape") hideFolderCtxMenu(); });
  document.addEventListener("scroll", () => hideFolderCtxMenu(), true);
  window.addEventListener("blur", () => hideFolderCtxMenu());
  window.addEventListener("resize", () => hideFolderCtxMenu());
  return m;
}
function hideFolderCtxMenu() {
  if (folderCtxMenu) folderCtxMenu.hidden = true;
  hideFolderCtxSubmenu();
}

// The submenu is a second body-appended element styled like the menu. Only one
// level of submenu is supported.
let folderCtxSubmenu = null;
let folderCtxSubmenuOwner = null;
function ensureFolderCtxSubmenu() {
  if (folderCtxSubmenu) return folderCtxSubmenu;
  const m = document.createElement("div");
  m.id = "folder-ctx-submenu";
  m.hidden = true;
  document.body.appendChild(m);
  folderCtxSubmenu = m;
  return m;
}
function hideFolderCtxSubmenu() {
  if (folderCtxSubmenu) folderCtxSubmenu.hidden = true;
  if (folderCtxSubmenuOwner) folderCtxSubmenuOwner.classList.remove("submenu-open");
  folderCtxSubmenuOwner = null;
}
// openFolderCtxSubmenu shows items beside the owner button: to its right, or
// to its left when there is no room, clamped to the viewport.
function openFolderCtxSubmenu(owner, items) {
  if (folderCtxSubmenuOwner === owner && !folderCtxSubmenu.hidden) return;
  hideFolderCtxSubmenu();
  const m = ensureFolderCtxSubmenu();
  renderCtxItems(m, items);
  m.hidden = false;
  folderCtxSubmenuOwner = owner;
  owner.classList.add("submenu-open");
  const r = owner.getBoundingClientRect();
  const mw = m.offsetWidth, mh = m.offsetHeight;
  let x = r.right + 2;
  if (x + mw > window.innerWidth - 4) x = r.left - mw - 2;
  const y = Math.min(r.top - 4, window.innerHeight - mh - 4);
  m.style.left = Math.max(4, x) + "px";
  m.style.top = Math.max(4, y) + "px";
}

// SEP is a separator sentinel for showFolderCtxMenu — renders a horizontal rule
// that groups items like a traditional context menu.
const SEP = "---";

function openFolderCtxMenu(ev, rel, isDir, row) {
  if (row) row.focus();
  const abs = absForRel(rel);
  const name = rel.split("/").pop();
  const pasteLabel = folderClipboard
    ? (folderClipboard.name ? tr("menu.pasteNamed", { name: folderClipboard.name }) : tr("menu.paste"))
    : null;
  const items = [];
  if (isDir) {
    // Open / download
    items.push([tr("menu.openChatHere"), () => openNewChatDraft({ dir: abs })]);
    items.push([tr("menu.openTerminalHere"), () => openDockTerminal({ cwd: abs })]);
    items.push([tr("menu.download"), () => folderDownload(abs, name, true)]);
    items.push(SEP);
    // Create inside this folder
    items.push([tr("menu.newFile"), () => folderNewEntry(abs, "file")]);
    items.push([tr("menu.newFolder"), () => folderNewEntry(abs, "dir")]);
    if (pasteLabel) items.push([pasteLabel, () => folderPasteInto(abs)]);
    items.push(SEP);
    // Clipboard
    items.push([tr("menu.cut"), () => setFolderClipboard(abs, name, true, "cut")]);
    items.push([tr("menu.copy"), () => setFolderClipboard(abs, name, true, "copy")]);
    items.push([tr("menu.copyPath"), () => writeClipboard(abs)]);
    items.push(SEP);
    // Mutating ops
    items.push([tr("menu.renameDots"), () => folderRename(abs, name)]);
    items.push([tr("menu.moveTo"), () => folderMoveTo(abs)]);
    items.push([tr("menu.copyTo"), () => folderCopyTo(abs)]);
    items.push([tr("menu.delete"), () => folderDelete(abs, name, true)]);
    if (activeSessionId) { items.push(SEP); items.push([tr("menu.addToChatEditor"), () => insertFileRef(rel)]); }
  } else {
    items.push([tr("menu.open"), () => openFileInEditor(rel)]);
    items.push([tr("preview.menu"), () => previewFile(absForRel(rel))]);
    items.push([tr("menu.download"), () => folderDownload(abs, name, false)]);
    items.push(SEP);
    items.push([tr("menu.cut"), () => setFolderClipboard(abs, name, false, "cut")]);
    items.push([tr("menu.copy"), () => setFolderClipboard(abs, name, false, "copy")]);
    items.push([tr("menu.copyPath"), () => writeClipboard(abs)]);
    items.push(SEP);
    items.push([tr("menu.renameDots"), () => folderRename(abs, name)]);
    items.push([tr("menu.moveTo"), () => folderMoveTo(abs)]);
    items.push([tr("menu.copyTo"), () => folderCopyTo(abs)]);
    items.push([tr("menu.delete"), () => folderDelete(abs, name, false)]);
    const extras = [];
    if (activeSessionId) extras.push([tr("menu.addToChatEditor"), () => insertFileRef(rel)]);
    if (editorDirty.get(abs)) {
      const panel = panelsWithTab(editorKey(abs))[0];
      if (panel) extras.push([tr("menu.save"), () => saveEditor(panel, abs)]);
    }
    if (extras.length) { items.push(SEP); items.push(...extras); }
  }
  showFolderCtxMenu(ev, items);
}

// showFolderCtxMenu renders [[label, action], …] (with SEP entries as group
// separators) into the shared context menu and positions it at the event,
// clamped to the viewport. Leading/trailing/duplicate separators are dropped.
function showFolderCtxMenu(ev, items) {
  ev.preventDefault();
  ev.stopPropagation();
  const m = ensureFolderCtxMenu();
  hideFolderCtxSubmenu();
  renderCtxItems(m, items);
  m.hidden = false;
  const mw = m.offsetWidth, mh = m.offsetHeight;
  const x = Math.min(ev.clientX, window.innerWidth - mw - 4);
  const y = Math.min(ev.clientY, window.innerHeight - mh - 4);
  m.style.left = Math.max(4, x) + "px";
  m.style.top = Math.max(4, y) + "px";
}

// renderCtxItems fills a context-menu element with [[label, action, opts], …]
// (SEP entries become separators). opts.submenu (an items list) turns the item
// into a "▸" entry that opens that list beside it, on hover or click.
function renderCtxItems(m, items) {
  m.innerHTML = "";
  const isSub = m === folderCtxSubmenu;
  let lastWasSep = true; // suppress a leading separator
  for (const item of items) {
    if (item === SEP) {
      if (lastWasSep) continue;
      const hr = document.createElement("div");
      hr.className = "folder-ctx-sep";
      m.appendChild(hr);
      lastWasSep = true;
      continue;
    }
    // [label, action] or [label, action, {disabled, hidden, icon}] — `disabled`
    // greys the item (no action), `hidden` omits it, `icon` (trusted SVG markup)
    // prefixes the label. The label is always set via textContent (never the
    // icon's innerHTML path) so a user-derived label can't inject markup.
    const [label, action, opts] = item;
    if (opts && opts.hidden) continue;
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "folder-ctx-item";
    if (opts && opts.tip) { btn.setAttribute("data-tip", opts.tip); btn.setAttribute("data-tip-delay", "300"); }
    if (opts && opts.checked) { btn.classList.add("is-checked"); btn.setAttribute("aria-checked", "true"); }
    if (opts && opts.icon) {
      btn.classList.add("has-icon");
      btn.innerHTML = `<span class="ctx-item-icon" aria-hidden="true">${opts.icon}</span><span class="ctx-item-label"></span>`;
      btn.querySelector(".ctx-item-label").textContent = label;
    } else {
      btn.textContent = label;
    }
    if (opts && opts.checked) btn.insertAdjacentHTML("beforeend", `<span class="ctx-item-check" aria-hidden="true">✓</span>`);
    const submenu = !isSub && opts && opts.submenu;
    if (submenu) {
      btn.classList.add("ctx-has-submenu");
      btn.insertAdjacentHTML("beforeend", `<span class="ctx-item-arrow" aria-hidden="true">${ICON_CHEVRON_RIGHT}</span>`);
      btn.setAttribute("aria-haspopup", "menu");
      btn.addEventListener("mouseenter", () => openFolderCtxSubmenu(btn, submenu));
      btn.addEventListener("click", (e) => { e.stopPropagation(); openFolderCtxSubmenu(btn, submenu); });
    } else {
      // Hovering any other item of the main menu closes an open submenu.
      if (!isSub) btn.addEventListener("mouseenter", () => hideFolderCtxSubmenu());
      if (opts && opts.disabled) {
        btn.disabled = true;
      } else {
        btn.addEventListener("click", (e) => { e.stopPropagation(); hideFolderCtxMenu(); action(); });
      }
    }
    m.appendChild(btn);
    lastWasSep = false;
  }
  // Drop a trailing separator if present.
  while (m.lastChild && m.lastChild.classList && m.lastChild.classList.contains("folder-ctx-sep")) {
    m.removeChild(m.lastChild);
  }
}

function buildFolderEntry(e, rel) {
  const li = document.createElement("li");
  li.className = e.dir ? "folder-dir" : "folder-file";
  if (e.dir) li.dataset.rel = rel; // drop-onto-folder upload target
  const row = document.createElement("div");
  row.className = "folder-entry-row";
  row.tabIndex = -1; // focusable on click (so Ctrl/Cmd+C targets it), not in tab order
  const chevron = e.dir
    ? `<span class="folder-chevron">▸</span>`
    : `<span class="folder-chevron-spacer"></span>`;
  row.innerHTML = `${chevron}${e.dir ? FOLDER_SVG : fileIconSvg(e.name)}<span class="folder-entry-name"></span>`;
  row.querySelector(".folder-entry-name").textContent = e.name;
  markCopiedRow(row, rel); // restore the persistent "copied" highlight if armed
  // Ctrl/Cmd+C copies the entry's "@rel" reference (file or directory) to the
  // clipboard, so a Ctrl/Cmd+V in the chat editor inserts the reference.
  row.addEventListener("keydown", (ev) => {
    if ((ev.ctrlKey || ev.metaKey) && (ev.key === "c" || ev.key === "C")) {
      ev.preventDefault();
      copyFileRef(rel, row);
    }
  });
  // Right-click → contextual menu (Open / Open Chat here / Copy path / …).
  row.addEventListener("contextmenu", (ev) => openFolderCtxMenu(ev, rel, e.dir, row));
  li.appendChild(row);

  if (e.dir) {
    const children = document.createElement("ul");
    children.className = "folder-children";
    children.hidden = true;
    li.appendChild(children);
    wireClickDblClick(row,
      () => toggleFolderExpand(li, row, children, rel),
      () => loadFolder(rel));
  } else {
    wireClickDblClick(row, () => {}, () => openFileInEditor(rel));
  }
  return li;
}

// toggleFolderExpand expands or collapses a directory <li> in the Folders tree,
// lazily fetching its children (via the non-mutating ?sub= listing) on first
// open.
async function toggleFolderExpand(li, row, children, rel) {
  const expanded = li.classList.toggle("expanded");
  const chev = row.querySelector(".folder-chevron");
  if (chev) chev.textContent = expanded ? "▾" : "▸";
  if (!expanded) { children.hidden = true; return; }
  children.hidden = false;
  if (li.dataset.loaded === "1") return;
  children.innerHTML = `<li class="folder-loading">…</li>`;
  try {
    const res = await apiFetch(`${folderApiBase()}?sub=${encodeURIComponent(rel)}`);
    const data = await res.json();
    children.innerHTML = "";
    if (!res.ok) { children.innerHTML = `<li class="folder-loading">${escHtml(data.error || "error")}</li>`; return; }
    for (const ce of (data.entries || [])) {
      children.appendChild(buildFolderEntry(ce, rel + "/" + ce.name));
    }
    if (!children.children.length) children.innerHTML = `<li class="folder-loading">empty</li>`;
    li.dataset.loaded = "1";
  } catch {
    children.innerHTML = `<li class="folder-loading">error</li>`;
  }
}

// renderFolder paints the path header and the entry tree ("..", dirs, files).
// Single-click a directory to expand/collapse it in place, double-click to
// navigate into it (loadFolder mutates the cwd). Single-click a file does
// nothing; double-click opens it in the Monaco editor.
function renderFolder(data, err) {
  if (window.EnvPanel) queueMicrotask(() => { EnvPanel.refresh("files"); EnvPanel.refresh("environment"); });
  els.foldersList.innerHTML = "";
  if (!data) {
    els.foldersPath.textContent = "";
    els.foldersPath.removeAttribute("data-tip");
    const li = document.createElement("li");
    li.id = "folders-empty";
    li.textContent = err || "empty";
    els.foldersList.appendChild(li);
    return;
  }
  foldersDir = data.dir || "";
  // RTL on the element keeps the deepest path visible; wrap in LRM so the
  // leading slash isn't reordered.
  els.foldersPath.textContent = "‎" + foldersDir;
  els.foldersPath.setAttribute("data-tip", foldersDir);

  // Parent ".." unless we're at the filesystem root.
  if (foldersDir && foldersDir !== "/") {
    const up = document.createElement("li");
    up.className = "folder-up";
    up.innerHTML = `${FOLDER_UP_SVG}<span class="folder-entry-name">..</span>`;
    up.addEventListener("click", () => loadFolder(".."));
    up.addEventListener("contextmenu", openFolderUpCtxMenu);
    els.foldersList.appendChild(up);
  }

  for (const e of (data.entries || [])) {
    els.foldersList.appendChild(buildFolderEntry(e, e.name));
  }
  if (!els.foldersList.children.length) {
    const li = document.createElement("li");
    li.id = "folders-empty";
    li.textContent = tr("app.folders.empty");
    els.foldersList.appendChild(li);
  }
}

// ─── Context ring popup ───────────────────────────────────────────────────────
// The ring + popup live per-pane (wired in attachPaneHandlers). A document-level
// click closes any open popup when the click lands outside its ring wrap.
document.addEventListener("click", (e) => {
  for (const p of panels) {
    if (p.els.ctxPopup && !p.els.ctxPopup.hasAttribute("hidden") &&
        !p.els.ctxRingWrap.contains(e.target)) {
      closeCtxPopup(p);
    }
  }
});

// Re-normalize pane widths when the window resizes.
window.addEventListener("resize", () => { layoutWidths(); refitVisibleTerminals(); });

// ─── Init ─────────────────────────────────────────────────────────────────────

// restoreLayout rebuilds the pane row from a saved layout record, dropping any
// pane whose session no longer exists. Returns true if at least one pane was
// bound to a live session.
async function restoreLayout(rec, liveIds) {
  panels = [];
  const plans = [];
  for (const pane of rec.panes) {
    // v2 records carry { tabs, activeId }; v1 carried a single { sessionId }.
    const rawTabs = Array.isArray(pane.tabs)
      ? pane.tabs
      : (pane.sessionId ? [pane.sessionId] : []);
    // Keep editor tabs (file#<abs>) through the live-session filter. A null
    // liveIds means the id set couldn't be fetched — keep every tab and let
    // mounting drop a genuinely dead session on a 404.
    const tabs = rawTabs.filter(k => isEditorTab(k) || !liveIds || liveIds.has(k));
    const preferred = (pane.activeKey && tabs.includes(pane.activeKey))
      ? pane.activeKey
      : (pane.activeId && tabs.includes(pane.activeId) ? pane.activeId : null);
    let active = preferred || tabs[0] || null;
    const panel = createPanel(null);
    panel.width = pane.width > 0 ? pane.width : 0;
    plans.push({ tabs, active });
  }
  if (!panels.length) return false;
  rebuildChatDOM();
  const focusIdx = Math.min(Math.max(0, rec.focusedIndex | 0), panels.length - 1);
  setFocusedPanel((panels[focusIdx] || panels[0]).id);
  let bound = false;
  for (let i = 0; i < panels.length; i++) {
    const panel = panels[i];
    const { tabs, active } = plans[i];
    if (!tabs.length) { newDraftTab(panel); continue; }
    // Register every tab on the pane, then mount the active one (loads history /
    // editor content). Subscribe background session tabs (editor tabs have none).
    panel.tabs = tabs.slice();
    renderPaneTabs(panel);
    for (const id of tabs) if (id !== active && !isEditorTab(id)) subscribeSessionEvents(id);
    await activateTab(panel, active);
    bound = true;
  }
  // Every activateTab above focused its own pane, so the LAST one restored held
  // the focus rather than the one the user left focused. Re-assert the persisted
  // choice now that all panes are mounted, so activeSessionId, the sidebar
  // highlight and the collection rail all name the pane that was actually saved.
  setFocusedPanel((panels[focusIdx] || panels[0]).id);
  return bound;
}

(async function init() {
  if (typeof marked !== "undefined") {
    marked.setOptions({ gfm: true, breaks: true });
  }
  const savedW = localStorage.getItem(SIDEBAR_W_KEY);
  if (savedW) document.documentElement.style.setProperty("--sidebar-w", savedW);
  const savedComposerH = localStorage.getItem(COMPOSER_H_KEY);
  if (savedComposerH) {
    document.documentElement.style.setProperty("--composer-h", savedComposerH);
    composerManuallyResized = true;
  }
  if (localStorage.getItem(SIDEBAR_COL_KEY) === "1") collapseSidebar();
  await loadSquads();
  // After a hot-reload from the Settings panel, refresh the squad picker so
  // newly installed squads show up without a page refresh.
  window.addEventListener("omnis:config-reloaded", () => {
    loadSquads().then(() => {
      // Refresh any open empty-pane picker so new squads show up immediately.
      for (const p of panels) {
        if (!p.sessionId && p.els.picker && !p.els.picker.hidden) renderPickerSquad(p);
      }
    });
    checkProviderHealth(); // a reload may have fixed (or broken) a connection
  });
  loadUserCommands(); // fire-and-forget; menu re-renders when it lands
  subscribeGlobalEvents(); // single multiplexed push stream for all sessions
  // Probe model-provider connectivity and reveal the in-pane warning on failure.
  checkProviderHealth(); // fire-and-forget; renderProviderWarning paints the panes
  // Wire the self-update button and reveal it if a newer release is cached.
  const updateBtn = document.getElementById("update-btn");
  if (updateBtn) updateBtn.addEventListener("click", openUpdateDialog);
  checkForUpdate(); // fire-and-forget
  refreshPermConfig();
  // Load the collection list BEFORE sessions so the very first render already
  // knows which collection each session belongs to (no fold-to-General flash
  // for filed sessions).
  wireTreeControls();
  registerEnvCards();
  wireTermDock();
  wireFileDock();
  EnvPanel.init();
  await loadCollections();
  await loadSessions();

  // Collect live session ids for layout validation. The session list is now
  // paginated, so the loaded window is NOT the full universe — a persisted tab for
  // a session past page 1 (or in another collection) would be wrongly dropped.
  // Fetch the slim id set once (/api/session-ids) instead; on failure keep every
  // persisted tab (mount will drop a genuinely dead one on a 404).
  let liveIds = null; // null ⇒ "unknown", restoreLayout keeps all tabs
  try {
    const res = await apiFetch("/api/session-ids", { cache: "no-store" });
    const data = await res.json();
    liveIds = new Set(data.ids || []);
  } catch (e) { console.error("session-ids:", e); }

  const saved = loadSavedLayout();
  let restored = false;
  if (saved) {
    try { restored = await restoreLayout(saved, liveIds); }
    catch (e) { console.error("layout restore failed:", e); panels = []; }
  }

  // Fall back to a single pane bound to the most recent session.
  if (!panels.length) {
    const panel = createPanel(null);
    rebuildChatDOM();
    setFocusedPanel(panel.id);
  }
  if (composerManuallyResized) for (const p of panels) p.els.composerWrap.classList.add("is-manual");
  if (!restored && !panels.some(p => p.sessionId)) {
    const first = els.tree.querySelector(".collection-sessions li[data-id]");
    if (first) await bindSessionToPanel(fp(), first.dataset.id);
    else { newDraftTab(fp()); autoGrowPrompt(fp()); }
  }

  // First-run prompts (each awaits the server prefs sync; no-op once a choice is
  // recorded). The language offer runs first and may reload (switching language),
  // so chain the notification opt-in after it to avoid two stacked modals.
  (async () => {
    wireAccountMenu();
    loadAccountIdentity(); // footer account button — reads "Omnis" on a single-user install
    await maybePromptLocale(); // may location.reload() when the user switches
    await maybePromptNotifications();
    if (window.VaultUnlock) VaultUnlock.check(); // a scheduled task needs, or will need, the locked vault
    maybePromptWhatsNew(); // once per upgrade; no-op on dev builds / when caught up
  })();
})();
