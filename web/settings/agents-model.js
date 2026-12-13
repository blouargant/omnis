// Agents model: pure helpers for the Agents & squads section. No DOM.
// window.OmnisSettings.agentsModel + module.exports.
(function () {
  "use strict";

  const arr = (v) => (Array.isArray(v) ? v : []);
  const isObj = (v) => !!v && typeof v === "object" && !Array.isArray(v);
  const clone = (v) => JSON.parse(JSON.stringify(v));
  const NAME_RE = /^[a-z0-9][a-z0-9_-]{0,63}$/i;

  const escRe = (s) => String(s).replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  function warningFor(name, warnings) {
    const re = new RegExp("(?<![\\w-])" + escRe(name) + "(?![\\w-])");
    return arr(warnings).find((w) => typeof w === "string" && re.test(w));
  }

  function agentItems(src) {
    const { doc, warnings } = src || {};
    return arr(doc && doc.agents).filter(isObj).map((a) => {
      const reason = warningFor(a.name, warnings);
      const parts = [a.model_ref || "inherits", arr(a.tools).length + " tools"];
      let meta = parts.join(" · ");
      if (a.leader) meta += " · leader";
      const it = {
        id: "agent:" + a.name, kind: "agent", name: a.name, meta,
        builtin: !!a.builtin,
        state: reason ? "attention" : a.enabled !== false ? "active" : "inactive",
      };
      if (a.plugin) it.plugin = a.plugin;
      if (reason) it.reason = reason;
      return it;
    });
  }

  function squadItems(src) {
    const { doc, warnings } = src || {};
    return arr(doc && doc.squads).filter(isObj).map((s) => {
      const reason = warningFor(s.name, warnings);
      const lead = s.leader && s.leader !== "none" ? "leader " + s.leader : "leaderless";
      const it = {
        id: "squad:" + s.name, kind: "squad", name: s.name,
        meta: lead + " · " + arr(s.members).length + " members",
        builtin: !!s.builtin,
        state: reason ? "attention" : s.hidden ? "inactive" : "active",
      };
      if (reason) it.reason = reason;
      return it;
    });
  }

  function pluginItems(plugins) {
    return arr(plugins).filter(isObj).map((p) => ({
      id: "plugin:" + p.name, kind: "plugin", name: p.name,
      meta: [p.version, arr(p.agents).length + " agents"].filter(Boolean).join(" · "),
      builtin: false,
      state: p.enabled ? "active" : "inactive",
    }));
  }

  function isEmptyValue(v) {
    if (v === undefined || v === null || v === "") return true;
    if (Array.isArray(v)) return v.length === 0;
    if (isObj(v)) return Object.keys(v).length === 0;
    return false;
  }
  // A field's default: sending it is the same as not setting it.
  const AGENT_DEFAULTS = { lessons: true, resumable_sessions: true, collection_connectors: true, max_instances: 1, max_tool_calls: 0, max_tool_calls_per_call: 0, read_only: false };
  const SQUAD_DEFAULTS = { hidden: false };
  // applyEdit: set the edited keys. A value that is empty or the default is
  // left out — unless the entry HAD a value for that key (a list with items, a
  // non-default number or boolean): then the default is sent explicitly ([],
  // 1, 0, false…). Deleting the key would let a lower config layer's value come
  // back (the delta writer sees no override), so the edit would be lost. An
  // entry without the key stays without it.
  function applyEdit(entry, values, defaults) {
    const prev = isObj(entry) ? entry : {};
    const out = clone(prev);
    for (const k of Object.keys(values || {})) {
      const v = values[k];
      const hasDef = Object.prototype.hasOwnProperty.call(defaults, k);
      const isDefault = isEmptyValue(v) || (hasDef && v === defaults[k]);
      if (!isDefault) { out[k] = clone(v); continue; }
      const had = prev[k];
      const hadValue = !isEmptyValue(had) && !(hasDef && had === defaults[k]);
      if (hadValue && hasDef) out[k] = defaults[k];
      else if (hadValue && (Array.isArray(had) || Array.isArray(v))) out[k] = [];
      else delete out[k];
    }
    return out;
  }
  const applyAgentEdit = (agent, values) => {
    const out = applyEdit(agent, values, AGENT_DEFAULTS);
    if (values && values.enabled === true) out.enabled = true;
    return out;
  };
  const applySquadEdit = (squad, values) => applyEdit(squad, values, SQUAD_DEFAULTS);

  // Names are compared without case: the resolver lower-cases squad names and
  // two agents differing only in case collide on a case-insensitive disk.
  const sameName = (a, b) => String(a).toLowerCase() === String(b).toLowerCase();
  // Agent names are path segments; squad names may hold inner spaces (shipped
  // "Skill Editor", "Session Search").
  const SQUAD_NAME_RE = /^[a-z0-9](?:[a-z0-9_ -]{0,62}[a-z0-9_-])?$/i;
  const validName = (what, name) => (what === "squad" ? SQUAD_NAME_RE : NAME_RE).test(String(name));

  function checkName(doc, list, from, to, what) {
    if (!validName(what, to)) throw new Error("invalid " + what + " name: " + to);
    if (arr(doc[list]).some((e) => e && e.name !== from && sameName(e.name, to))) throw new Error(what + " already exists: " + to);
    if (!arr(doc[list]).some((e) => e && e.name === from)) throw new Error("unknown " + what + ": " + from);
  }
  const swap = (l, from, to) => arr(l).map((n) => (n === from ? to : n));

  function renameAgent(doc, from, to) {
    checkName(doc, "agents", from, to, "agent");
    const out = clone(doc);
    for (const a of arr(out.agents)) {
      if (a.name === from) a.name = to;
      if (Array.isArray(a.subagents)) a.subagents = swap(a.subagents, from, to);
    }
    for (const s of arr(out.squads)) {
      if (s.leader === from) s.leader = to;
      if (Array.isArray(s.members)) s.members = swap(s.members, from, to);
    }
    return out;
  }
  function renameSquad(doc, from, to) {
    checkName(doc, "squads", from, to, "squad");
    const out = clone(doc);
    for (const s of arr(out.squads)) if (s.name === from) s.name = to;
    for (const k of ["router_squad", "start_squad"]) {
      if (typeof out[k] === "string" && out[k].toLowerCase() === String(from).toLowerCase()) out[k] = to;
    }
    return out;
  }

  const newAgent = (name) => ({ name, enabled: true });
  const newSquad = (name, leader) => ({ name, leader });

  function teamCandidates(doc, name) {
    const agents = arr(doc && doc.agents).filter(isObj);
    const subs = new Map(agents.map((a) => [a.name, arr(a.subagents)]));
    const dependsOn = (start) => {
      const seen = new Set();
      const stack = [start];
      while (stack.length) {
        const n = stack.pop();
        for (const s of subs.get(n) || []) {
          if (s === name) return true;
          if (!seen.has(s)) { seen.add(s); stack.push(s); }
        }
      }
      return false;
    };
    return agents
      .filter((a) => a.enabled !== false && a.name !== name && !dependsOn(a.name))
      .map((a) => a.name);
  }

  function referencers(doc, name) {
    const out = [];
    for (const s of arr(doc && doc.squads)) {
      if (s && (s.leader === name || arr(s.members).includes(name))) out.push("squad " + s.name);
    }
    for (const a of arr(doc && doc.agents)) {
      if (a && a.name !== name && arr(a.subagents).includes(name)) out.push(a.name);
    }
    return out;
  }

  // removeAgent: the doc without the agent and its references (squads it leads,
  // member entries, others' subagents; a leaderless squad left empty goes too).
  // Pure; never adds a key the doc did not have.
  function removeAgent(doc, name) {
    const out = clone(doc);
    if (Array.isArray(out.agents)) out.agents = out.agents.filter((a) => !(a && a.name === name));
    if (Array.isArray(out.squads)) {
      out.squads = out.squads
        .filter((s) => !(s && s.leader === name))
        .map((s) => (s && Array.isArray(s.members) && s.members.includes(name)
          ? applySquadEdit(s, { members: s.members.filter((m) => m !== name) }) : s))
        .filter((s) => !(s && (!s.leader || s.leader === "none") && Array.isArray(s.members) && s.members.length === 0));
    }
    return dropSubagentEdges(out, name);
  }

  // dropSubagentEdges: the doc without any agent listing name as a sub-agent.
  // A list left empty stays an explicit [] (else the shipped edge comes back).
  function dropSubagentEdges(doc, name) {
    const out = clone(doc);
    out.agents = arr(out.agents).map((a) => (a && Array.isArray(a.subagents) && a.subagents.includes(name)
      ? applyAgentEdit(a, { subagents: a.subagents.filter((n) => n !== name) }) : a));
    if (!Array.isArray(doc.agents)) delete out.agents;
    return out;
  }

  // subagentReferrers: the agents that list name as a sub-agent.
  const subagentReferrers = (doc, name) => arr(doc && doc.agents)
    .filter((a) => a && a.name !== name && arr(a.subagents).includes(name)).map((a) => a.name);

  function agentsSearchEntries(items) {
    const label = { agent: "Agents", squad: "Squads", plugin: "Plugins" };
    return arr(items).map((it) => ({
      label: it.name,
      path: ["Agents & squads", label[it.kind] || it.kind],
      keywords: [it.meta].filter(Boolean),
      route: { section: "agents", item: it.id },
    }));
  }

  const api = {
    agentItems, squadItems, pluginItems, applyAgentEdit, applySquadEdit,
    renameAgent, renameSquad, newAgent, newSquad, teamCandidates, referencers, removeAgent, agentsSearchEntries,
    dropSubagentEdges, subagentReferrers, sameName, validName,
  };
  if (typeof module !== "undefined" && module.exports) {
    module.exports = api;
    return;
  }
  (window.OmnisSettings = window.OmnisSettings || {}).agentsModel = api;
})();
