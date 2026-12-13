// Collection MCP server selection helpers (collection editor).
// Loaded before app.js (window global) and by the node tests (module.exports).

const lc = (s) => String(s || "").toLowerCase();

// serverRows lists the declared servers (status entries {name}) sorted by
// name, each flagged when the collection selects it. A stored name that is no
// longer declared is not listed (the server would refuse it).
function serverRows(servers, selected) {
  const sel = new Set((selected || []).map(lc));
  return (servers || [])
    .map((s) => s.name)
    .sort((a, b) => lc(a).localeCompare(lc(b)))
    .map((name) => ({ name, checked: sel.has(lc(name)) }));
}

function selectionChanged(initial, next) {
  const a = new Set((initial || []).map(lc));
  const b = new Set((next || []).map(lc));
  if (a.size !== b.size) return true;
  for (const x of a) if (!b.has(x)) return true;
  return false;
}

// newlyAdded returns the servers of `next` absent from `initial`.
function newlyAdded(initial, next) {
  const a = new Set((initial || []).map(lc));
  return (next || []).filter((n) => !a.has(lc(n)));
}

// needsConfirm: conflicts, or a newly added server whose tools could not be
// checked. Unchanged or removed servers never prompt.
function needsConfirm(result, added) {
  if (!result) return false;
  if ((result.conflicts || []).length) return true;
  const add = new Set((added || []).map(lc));
  return (result.unchecked || []).some((s) => add.has(lc(s)));
}

function conflictText(result, added, t) {
  const lines = [];
  for (const c of (result && result.conflicts) || []) {
    if (c.kind === "url") lines.push("• " + t("collections.servers.conflictUrl", { server: c.server, with: c.with }));
    else lines.push("• " + t("collections.servers.conflictTools", { server: c.server, with: c.with, tools: (c.tools || []).join(", ") }));
  }
  const add = new Set((added || []).map(lc));
  const unchecked = ((result && result.unchecked) || []).filter((s) => add.has(lc(s)));
  if (unchecked.length) lines.push(t("collections.servers.unchecked", { servers: unchecked.join(", ") }));
  return lines.join("\n");
}

if (typeof module !== "undefined" && module.exports) {
  module.exports = { serverRows, selectionChanged, newlyAdded, needsConfirm, conflictText };
}
if (typeof window !== "undefined") {
  window.CollectionServers = { serverRows, selectionChanged, newlyAdded, needsConfirm, conflictText };
}
