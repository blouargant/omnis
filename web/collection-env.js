// MCP connector environment helpers (collection editor, environment panel).
// Loaded before app.js (window globals) and by the node tests (module.exports).

// bindingOptions lists the <select> options for one connector: the default
// first (value ""), each environment by label, then None. `current` is the
// stored binding ("", "none" or a server name); `t` is the translator.
function bindingOptions(connector, current, t) {
  const envs = (connector && connector.environments) || [];
  const def = envs.find((e) => e.default);
  const defLabel = def ? def.label : t("collections.env.noneLower");
  const cur = current || "";
  const out = [{ value: "", label: t("collections.env.default", { label: defLabel }) }];
  for (const e of envs) out.push({ value: e.server, label: e.label });
  // A stored binding naming a server that is no longer an environment stays
  // selected and visible, so an untouched Save never drops it.
  if (cur && cur !== "none" && !envs.some((e) => e.server === cur)) {
    out.push({ value: cur, label: t("collections.env.missing", { server: cur }) });
  }
  out.push({ value: "none", label: t("collections.env.none") });
  return out.map((o) => ({ ...o, selected: o.value === cur }));
}

// changedBindings returns only the keys of `next` whose value differs from
// `initial` (a missing initial reads as "").
function changedBindings(initial, next) {
  const out = {};
  for (const k of Object.keys(next || {})) {
    if ((next[k] || "") !== ((initial || {})[k] || "")) out[k] = next[k] || "";
  }
  return out;
}

// envRowText is the Environment card text for one connector: its label, else
// its server name — "no environment" only when none is resolved.
function envRowText(connector, env, t) {
  const name = env && (env.label || env.server);
  return name ? `${connector}: ${name}` : t("env.mcpEnv.none", { connector });
}

if (typeof module !== "undefined" && module.exports) {
  module.exports = { bindingOptions, changedBindings, envRowText };
}
if (typeof window !== "undefined") {
  window.CollectionEnv = { bindingOptions, changedBindings, envRowText };
}
