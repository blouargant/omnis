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

// newConflicts keeps the conflicts that involve a newly added server: a
// conflict between servers the collection already had was accepted before.
function newConflicts(result, added) {
  const add = new Set((added || []).map(lc));
  return ((result && result.conflicts) || []).filter((c) => add.has(lc(c.server)) || add.has(lc(c.with)));
}

// needsConfirm: a conflict involving a newly added server, or a newly added
// server whose tools could not be checked. Unchanged or removed servers never
// prompt.
function needsConfirm(result, added) {
  if (!result) return false;
  if (newConflicts(result, added).length) return true;
  const add = new Set((added || []).map(lc));
  return (result.unchecked || []).some((s) => add.has(lc(s)));
}

// confirmKind says which popup to show: "conflict" when a newly added server
// overlaps another, else "unchecked" (only tools that could not be checked).
function confirmKind(result, added) {
  return newConflicts(result, added).length ? "conflict" : "unchecked";
}

function conflictText(result, added, t) {
  const lines = [];
  for (const c of newConflicts(result, added)) {
    if (c.kind === "url") lines.push("• " + t("collections.servers.conflictUrl", { server: c.server, with: c.with }));
    else lines.push("• " + t("collections.servers.conflictTools", { server: c.server, with: c.with, tools: (c.tools || []).join(", ") }));
  }
  const add = new Set((added || []).map(lc));
  const unchecked = ((result && result.unchecked) || []).filter((s) => add.has(lc(s)));
  if (unchecked.length) lines.push(t("collections.servers.unchecked", { servers: unchecked.join(", ") }));
  return lines.join("\n");
}

// serversView decides what the Connectors section shows: "error" when the
// server list or the collection's stored list could not be read (no box, so a
// save cannot overwrite the stored list), "empty" when no server is declared,
// else the rows.
function serversView({ statusOk, collectionsOk, servers, stored }) {
  if (!statusOk || !collectionsOk) return { kind: "error", rows: [] };
  const rows = serverRows(servers, stored);
  return rows.length ? { kind: "rows", rows } : { kind: "empty", rows: [] };
}

// selectedNames returns the checked names ({name: checked}) in alphabetical
// order: the stored order, which decides which collection server wins a
// shared tool name.
function selectedNames(checked) {
  return Object.keys(checked || {})
    .filter((n) => checked[n])
    .sort((a, b) => lc(a).localeCompare(lc(b)));
}

if (typeof module !== "undefined" && module.exports) {
  module.exports = { serverRows, selectionChanged, newlyAdded, needsConfirm, conflictText, serversView, selectedNames, confirmKind };
}
if (typeof window !== "undefined") {
  window.CollectionServers = { serverRows, selectionChanged, newlyAdded, needsConfirm, conflictText, serversView, selectedNames, confirmKind };
}
