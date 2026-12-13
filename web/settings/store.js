// Settings section store: loads one config section (GET /api/config/parsed/<name>),
// groups the edits of a burst into one write (PUT with If-Match), serialises the
// writes, reports conflicts (409) and offers an Undo of each write.
// createStore(deps) and diffDoc are pure of the browser and node-tested; the
// default instance (OS.store.default) resolves apiFetch / uiConfirm / tr /
// OS.ui lazily, at call time.
(function () {
  "use strict";

  const clone = (v) => (v === undefined ? undefined : JSON.parse(JSON.stringify(v)));

  // diffDoc reports whether a and b differ; a key holding undefined counts as absent.
  function diffDoc(a, b) {
    if (a === b) return false;
    if (a === null || b === null || typeof a !== "object" || typeof b !== "object") return true;
    if (Array.isArray(a) !== Array.isArray(b)) return true;
    if (Array.isArray(a)) {
      if (a.length !== b.length) return true;
      for (let i = 0; i < a.length; i++) if (diffDoc(a[i], b[i])) return true;
      return false;
    }
    const keys = (o) => Object.keys(o).filter((k) => o[k] !== undefined);
    const ka = keys(a), kb = keys(b);
    if (ka.length !== kb.length) return true;
    for (const k of ka) {
      if (!Object.prototype.hasOwnProperty.call(b, k) || b[k] === undefined) return true;
      if (diffDoc(a[k], b[k])) return true;
    }
    return false;
  }

  const errMessage = (res) =>
    (res && res.body && res.body.error) || (res ? "HTTP " + res.status : "request failed");

  function createStore(deps) {
    const burstMs = deps.burstMs == null ? 600 : deps.burstMs;
    const setT = deps.setTimeout || ((f, ms) => setTimeout(f, ms));
    const clearT = deps.clearTimeout || ((id) => clearTimeout(id));
    const notify = (e) => { try { if (deps.notify) deps.notify(e); } catch (_) { /* notifier must not break a write */ } };
    const after = (name, before, next) => {
      try { if (deps.afterWrite) deps.afterWrite(name, clone(before), clone(next)); } catch (_) { /* a hook must not break a write */ }
    };
    const sections = new Map();
    // One queue per store: writes never overlap.
    let queue = Promise.resolve();
    const enqueue = (job) => {
      const p = queue.then(job);
      queue = p.catch(() => {});
      return p;
    };

    function makeSection(name) {
      const path = "/api/config/parsed/" + encodeURIComponent(name);
      let doc = null, etag = "", warnings = [], origins = null, loaded = null;
      let group = null; // {mutates, confirms, resolvers, timer}
      // writes counts the successful writes: a GET that answers after one
      // (sent before it landed) is older than the doc and is dropped.
      let writes = 0;
      const listeners = [];
      const changed = () => { for (const cb of listeners) { try { cb(clone(doc)); } catch (_) { /* ignore */ } } };

      function load(o) {
        if (loaded && !(o && o.force)) return loaded;
        const p = (async () => {
          const startedAt = writes;
          const res = await deps.fetchJSON(path, { method: "GET" });
          if (!res || res.status !== 200) {
            throw new Error(errMessage(res));
          }
          if (writes !== startedAt) return clone(doc);
          const body = res.body || {};
          doc = body.data === undefined ? null : body.data;
          etag = body.etag || (res.headers && (res.headers.etag || res.headers.ETag)) || "";
          warnings = body.warnings || [];
          origins = body.origins || {};
          return clone(doc);
        })();
        loaded = p;
        p.catch(() => { if (loaded === p) loaded = null; });
        if (o && o.force) p.then(changed, () => {});
        return p;
      }

      // A write (or Undo) answers the layers after it (permissions/hooks):
      // the GET's are stale once the doc changed.
      function takeOrigins(res) {
        if (res && res.body && res.body.origins) origins = res.body.origins;
      }

      async function put(data, ifMatch) {
        try {
          return await deps.fetchJSON(path, { method: "PUT", headers: { "If-Match": ifMatch }, body: { data } });
        } catch (e) {
          return { status: 0, body: { error: (e && e.message) || String(e) } };
        }
      }
      // reload applies the written config; true when it failed (the write itself succeeded).
      const reload = async () => {
        try { if (deps.reload) await deps.reload(); return false; } catch (_) { return true; }
      };
      // refused notifies a 409/error and re-sends the unchanged doc to the
      // listeners, so controls bound to the refused edit show the stored value.
      // A refused Undo is flagged (undo: true): the section may have changed
      // through a later write of this page, not only elsewhere.
      // quiet (o.quietError): the caller shows the error itself, so no error
      // notify. A conflict is always notified: no caller handles a 409 inline.
      function refused(res, isUndo, quiet) {
        // A 409 carrying blockers is a refusal with a reason (MCP environments),
        // not a concurrent edit: it is reported as an error with the blockers.
        if (res.status === 409 && res.body && Array.isArray(res.body.blockers)) {
          const message = res.body.blockers.map((b) => (b && (b.reason || b.server)) || "").filter(Boolean).join(" · ") || errMessage(res);
          if (!quiet) notify({ type: "error", section: name, message });
          changed();
          return { ok: false, reason: "error", message, blockers: res.body.blockers };
        }
        if (res.status === 409) {
          notify(isUndo ? { type: "conflict", section: name, undo: true } : { type: "conflict", section: name });
          changed();
          return { ok: false, reason: "conflict" };
        }
        const message = errMessage(res);
        if (!quiet) notify({ type: "error", section: name, message });
        changed();
        return { ok: false, reason: "error", message };
      }

      function undoOf(before, writeEtag, written) {
        let used = false;
        return () => {
          if (used) return Promise.resolve({ ok: false, reason: "error", message: "already undone" });
          used = true;
          return enqueue(async () => {
            const res = await put(before, writeEtag);
            if (res.status !== 200) return refused(res, true);
            doc = clone(before);
            after(name, written, before);
            writes++;
            etag = (res.body && res.body.etag) || etag;
            takeOrigins(res);
            const reloadFailed = await reload();
            notify(reloadFailed ? { type: "undone", section: name, reloadFailed } : { type: "undone", section: name });
            changed();
            return { ok: true };
          });
        };
      }

      async function write(g) {
        for (const c of g.confirms) {
          let ok = false;
          try { ok = await deps.confirm(c); } catch (_) { ok = false; }
          if (!ok) return { ok: false, reason: "cancelled" };
        }
        // A section no layer defines loads as null: edit it from an empty doc.
        const before = doc == null ? {} : clone(doc);
        const draft = clone(before);
        try {
          for (const m of g.mutates) m(draft);
        } catch (e) {
          const message = (e && e.message) || String(e);
          if (!g.quiet) notify({ type: "error", section: name, message });
          return { ok: false, reason: "error", message };
        }
        if (!diffDoc(before, draft)) return { ok: true };
        const res = await put(draft, etag);
        if (res.status !== 200) return refused(res, false, g.quiet);
        doc = draft;
        after(name, before, draft);
        writes++;
        etag = (res.body && res.body.etag) || (res.headers && res.headers.etag) || etag;
        takeOrigins(res);
        const reloadFailed = await reload();
        const ev = { type: "saved", section: name, undo: undoOf(before, etag, draft) };
        if (g.message) ev.message = g.message;
        if (reloadFailed) ev.reloadFailed = true;
        notify(ev);
        changed();
        return { ok: true };
      }

      function flush() {
        const g = group;
        if (!g) return;
        group = null;
        if (g.timer != null) clearT(g.timer);
        enqueue(async () => {
          try {
            if (!loaded) await load();
            else await loaded;
          } catch (e) {
            const message = (e && e.message) || String(e);
            if (!g.quiet) notify({ type: "error", section: name, message });
            return { ok: false, reason: "error", message };
          }
          return write(g);
        }).then(
          (r) => g.resolvers.forEach((f) => f(r)),
          (e) => {
            const r = { ok: false, reason: "error", message: (e && e.message) || String(e) };
            g.resolvers.forEach((f) => f(r));
          },
        );
      }

      function add(mutate, o, now) {
        return new Promise((resolve) => {
          // quiet: a group shares one write, so its error is shown once; it is
          // quiet only when every caller of the group shows the error itself.
          if (!group) group = { mutates: [], confirms: [], resolvers: [], timer: null, quiet: true };
          group.mutates.push(mutate);
          if (!(o && o.quietError)) group.quiet = false;
          if (o && o.confirm) group.confirms.push(o.confirm);
          // A caller's text for the Saved toast (the last one of a burst wins).
          if (o && o.message) group.message = o.message;
          group.resolvers.push(resolve);
          if (group.timer != null) clearT(group.timer);
          group.timer = null;
          if (now) flush();
          else group.timer = setT(flush, burstMs);
        });
      }

      return {
        name,
        load,
        doc: () => clone(doc),
        etag: () => etag,
        warnings: () => warnings.slice(),
        // Sidecar of the last GET or write (permissions/hooks: the layer of
        // each entry, keyed by its canonical JSON); {} before a load.
        meta: () => (origins === null ? {} : clone({ origins })),
        change: (mutate, o) => add(mutate, o, false),
        save: (mutate, o) => add(mutate, o, true),
        onChange(cb) {
          listeners.push(cb);
          return () => { const i = listeners.indexOf(cb); if (i >= 0) listeners.splice(i, 1); };
        },
      };
    }

    return {
      section(name) {
        if (!sections.has(name)) sections.set(name, makeSection(name));
        return sections.get(name);
      },
    };
  }

  // announceReload tells the rest of the app that the configuration was
  // reloaded (squad pickers, permission pastilles) and refreshes the
  // draining-generation pill. Called after every successful reload by Settings.
  function announceReload(win, restart) {
    try {
      if (win && typeof win.dispatchEvent === "function" && typeof win.CustomEvent === "function") {
        win.dispatchEvent(new win.CustomEvent("omnis:config-reloaded", { detail: {} }));
      }
    } catch (_) { /* a listener must never fail a save */ }
    try { if (restart && restart.refreshGenerationPill) restart.refreshGenerationPill(); } catch (_) { /* ignore */ }
  }

  if (typeof module !== "undefined" && module.exports) {
    module.exports = { createStore, diffDoc, announceReload };
    return;
  }

  // Default instance: browser globals resolved at call time (R2).
  const OS = (window.OmnisSettings = window.OmnisSettings || {});
  const t = (k, v) => (typeof window.tr === "function" ? window.tr(k, v) : k);
  OS.announceReload = () => announceReload(window, OS.restart);
  const toast = (msg, o) => { if (OS.ui && OS.ui.toast) OS.ui.toast(msg, o); };

  async function fetchJSON(path, opts) {
    opts = opts || {};
    const init = { method: opts.method || "GET", headers: Object.assign({}, opts.headers || {}) };
    if (opts.body !== undefined) init.body = JSON.stringify(opts.body);
    const res = await window.apiFetch(path, init);
    let body = null;
    try { body = await res.json(); } catch (_) { body = null; }
    return { status: res.status, body, headers: { etag: res.headers.get("ETag") || "" } };
  }

  // A write that changes the embedder identity needs a server restart.
  const afterWrite = (section, before, after) => {
    if (section !== "models") return;
    const mm = OS.modelsModel;
    if (!mm || !mm.embedderFingerprint) return;
    if (mm.embedderFingerprint(before) !== mm.embedderFingerprint(after) && OS.shell && OS.shell.requireRestart) OS.shell.requireRestart();
  };

  let def = null;
  def = createStore({
    fetchJSON,
    afterWrite,
    reload: async () => {
      const res = await window.apiFetch("/api/config/reload", { method: "POST" });
      if (!res.ok) throw new Error("reload failed: HTTP " + res.status);
      OS.announceReload();
    },
    confirm: (c) => (typeof window.uiConfirm === "function" ? window.uiConfirm(c) : Promise.resolve(true)),
    notify(e) {
      if (e.type === "saved") {
        if (e.reloadFailed) toast(t("set.store.notApplied"), { actionLabel: t("set.toast.undo"), onAction: () => e.undo() });
        else toast(e.message || t("set.store.saved"), { actionLabel: t("set.toast.undo"), onAction: () => e.undo() });
      } else if (e.type === "undone") {
        toast(e.reloadFailed ? t("set.store.notApplied") : t("set.store.undone"));
      } else if (e.type === "conflict") {
        toast(t(e.undo ? "set.store.undoStale" : "set.store.conflict"), {
          actionLabel: t("set.store.reloadSection"),
          onAction: () => def.section(e.section).load({ force: true }).catch(() => {}),
          timeoutMs: 15000,
        });
      } else if (e.type === "error") {
        toast(t("set.store.error", { error: e.message || "" }));
      }
    },
  });
  OS.store = { createStore, diffDoc, default: def };
})();
