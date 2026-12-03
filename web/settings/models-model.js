// Models model: pure helpers for the Models section. No DOM.
// window.OmnisSettings.modelsModel + module.exports.
(function () {
  "use strict";

  const arr = (v) => (Array.isArray(v) ? v : []);
  const isObj = (v) => !!v && typeof v === "object" && !Array.isArray(v);
  const clone = (v) => JSON.parse(JSON.stringify(v));
  const lc = (s) => String(s == null ? "" : s).trim().toLowerCase();
  const same = (a, b) => lc(a) !== "" && lc(a) === lc(b);
  const entries = (o) => (isObj(o) ? Object.keys(o).filter((k) => isObj(o[k])).map((k) => [k, o[k]]) : []);
  const ci = (o, key) => {
    if (!isObj(o)) return null;
    if (o[key]) return o[key];
    const hit = Object.keys(o).find((k) => lc(k) === lc(key));
    return hit ? o[hit] : null;
  };

  const promptCacheDefault = (kind) => kind === "openai_compat";

  function isEmptyValue(v) {
    if (v === undefined || v === null || v === "" || v === 0) return true;
    if (Array.isArray(v)) return v.length === 0;
    if (isObj(v)) return Object.keys(v).length === 0;
    return false;
  }
  const typedEmpty = (had) => {
    if (Array.isArray(had)) return [];
    if (isObj(had)) return {};
    if (typeof had === "number") return 0;
    if (typeof had === "boolean") return false;
    return "";
  };
  const hasValue = (v) => !isEmptyValue(v) && v !== false;
  const has = (o, k) => Object.prototype.hasOwnProperty.call(o, k);

  // Set the edited keys. An empty value deletes the key — unless the item had
  // a value, then the typed empty is sent explicitly so a lower layer's value
  // cannot come back. Keys absent from values are never touched.
  function applyEdit(entry, values, special) {
    const prev = isObj(entry) ? entry : {};
    const out = clone(prev);
    for (const k of Object.keys(values || {})) {
      const v = values[k];
      if (special && special[k]) { special[k](out, prev, v); continue; }
      if (!isEmptyValue(v) && v !== false) { out[k] = clone(v); continue; }
      // false: kept or sent when the item names the key, never added.
      if (v === false) { if (has(prev, k)) out[k] = false; else delete out[k]; continue; }
      if (hasValue(prev[k])) out[k] = typedEmpty(prev[k]);
      // An explicit empty the item already holds stays (it masks a lower layer).
      else if (!has(prev, k)) delete out[k];
    }
    return out;
  }

  const applyProviderEdit = (provider, values) => applyEdit(provider, values);

  function applyModelEdit(model, values, providerKind) {
    return applyEdit(model, values, {
      vision: (out, prev, v) => { out.vision = !!v; },
      disable_streaming: (out, prev, v) => {
        if (v) out.disable_streaming = true;
        else if (has(prev, "disable_streaming")) out.disable_streaming = false;
        else delete out.disable_streaming;
      },
      prompt_cache: (out, prev, v) => {
        const b = !!v;
        if (b !== promptCacheDefault(providerKind)) out.prompt_cache = b;
        else if (has(prev, "prompt_cache")) out.prompt_cache = b;
        else delete out.prompt_cache;
      },
    });
  }

  function embedderFingerprint(models) {
    if (!models || typeof models !== "object") return "";
    const ref = String(models.embed_model_ref || "").trim().toLowerCase();
    if (!ref) return "";
    const m = ci(models.models, ref);
    if (!m) return `ref:${ref}|<missing>`;
    const prov = ci(models.providers, String(m.provider_ref || "").trim().toLowerCase());
    const kind = String(m.provider || (prov && prov.kind) || "").trim();
    const baseURL = String(m.base_url || (prov && prov.base_url) || "").trim();
    const apiKey = String(m.api_key || (prov && prov.api_key) || "").trim();
    return [ref, kind, baseURL, apiKey, String(m.model || "").trim(), String(m.dim || "")].join("|");
  }

  const unreachable = (health, ref) =>
    arr(health && health.providers).find((p) => p && p.ok === false && same(p.ref, ref));

  function hostOf(u) {
    if (!u) return "default endpoint";
    try { return new URL(u).host || String(u); } catch (_) { return String(u); }
  }

  function providerItems(src) {
    const { doc, health } = src || {};
    const models = entries(doc && doc.models);
    return entries(doc && doc.providers).map(([name, p]) => {
      const bad = unreachable(health, name);
      const used = models.some(([, m]) => same(m.provider_ref, name));
      const it = {
        id: "provider:" + name, kind: "provider", name,
        meta: [p.kind || "?", hostOf(p.base_url), p.api_key ? "key set" : "no key"].join(" · "),
        state: bad ? "attention" : used ? "active" : "inactive",
      };
      if (bad) { it.reason = "unreachable"; if (bad.error) it.error = bad.error; }
      return it;
    });
  }

  function modelUsers(doc, agents, name) {
    const out = [];
    for (const a of arr(agents)) if (a && same(a.model_ref, name)) out.push(a.name);
    if (doc) {
      if (same(doc.eval_model_ref, name)) out.push("/goal evaluator");
      if (same(doc.embed_model_ref, name)) out.push("embedder");
      if (doc.override_model_enabled && same(doc.override_model_ref, name)) out.push("override");
      if (isObj(doc.claude_model_map)) {
        for (const alias of Object.keys(doc.claude_model_map)) {
          if (same(doc.claude_model_map[alias], name)) out.push("Claude " + alias);
        }
      }
    }
    return out;
  }

  function modelItems(src) {
    const { doc, agents, health } = src || {};
    return entries(doc && doc.models).map(([name, m]) => {
      const usedBy = modelUsers(doc, agents, name);
      const meta = [m.provider_ref || m.provider || "?", m.model || "?"];
      if (m.context_length) meta.push(Math.round(m.context_length / 1000) + "k");
      if (m.embedding) meta.push("embedding", "dim " + (m.dim || "?"));
      return {
        id: "model:" + name, kind: "model", name, meta: meta.join(" · "),
        embedding: !!m.embedding, usedBy,
        state: unreachable(health, m.provider_ref) ? "attention" : usedBy.length ? "active" : "inactive",
      };
    });
  }

  function agentReferencers(agents, name) {
    return arr(agents).filter((a) => a && same(a.model_ref, name)).map((a) => a.name);
  }

  function referencers(doc, agents, name, kind) {
    if (kind === "provider") {
      return entries(doc && doc.models).filter(([, m]) => same(m.provider_ref, name)).map(([n]) => n);
    }
    return modelUsers(doc, agents, name);
  }

  const newProvider = (kind) => ({ kind });
  const newModel = (providerRef, modelId) => ({ provider_ref: providerRef, model: modelId });

  function modelsSearchEntries(items) {
    const label = { provider: "Providers", model: "Models" };
    return arr(items).map((it) => ({
      label: it.name,
      path: ["Models", label[it.kind] || it.kind],
      keywords: [it.meta].filter(Boolean),
      route: { section: "models", item: it.id },
    }));
  }

  const api = {
    providerItems, modelItems, applyProviderEdit, applyModelEdit, promptCacheDefault,
    embedderFingerprint, referencers, agentReferencers, newProvider, newModel, modelsSearchEntries,
  };
  if (typeof module !== "undefined" && module.exports) {
    module.exports = api;
    return;
  }
  (window.OmnisSettings = window.OmnisSettings || {}).modelsModel = api;
})();
