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
  const DEFAULTS = { lessons: true, resumable_sessions: true, max_instances: 1, max_tool_calls: 0, max_tool_calls_per_call: 0 };
  function applyEdit(entry, values) {
    const out = clone(isObj(entry) ? entry : {});
    for (const k of Object.keys(values || {})) {
      const v = values[k];
      if (isEmptyValue(v) || (k in DEFAULTS && v === DEFAULTS[k])) delete out[k];
      else out[k] = clone(v);
    }
    return out;
  }
  // An agent that HAS a non-empty list and gets it emptied keeps an explicit
  // []: deleting the key would let a lower config layer's list come back
  // (the delta writer sees no override). An agent with no list stays without.
  const applyAgentEdit = (agent, values) => {
    const out = applyEdit(agent, values);
    for (const k of Object.keys(values || {})) {
      const v = values[k];
      const had = isObj(agent) && Array.isArray(agent[k]) && agent[k].length > 0;
      if (had && (v === undefined || v === null || (Array.isArray(v) && v.length === 0))) out[k] = [];
    }
    if (values && values.enabled === true) out.enabled = true;
    return out;
  };
  // Same rule for a squad's members: emptying a shipped list keeps an explicit [].
  const applySquadEdit = (squad, values) => {
    const out = applyEdit(squad, values);
    if (values && "members" in values) {
      const v = values.members;
      const had = isObj(squad) && Array.isArray(squad.members) && squad.members.length > 0;
      if (had && (v === undefined || v === null || (Array.isArray(v) && v.length === 0))) out.members = [];
    }
    return out;
  };

  function checkName(doc, list, from, to, what) {
    if (!NAME_RE.test(String(to))) throw new Error("invalid " + what + " name: " + to);
    if (arr(doc[list]).some((e) => e && e.name === to)) throw new Error(what + " already exists: " + to);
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
          ? Object.assign({}, s, { members: s.members.filter((m) => m !== name) }) : s))
        .filter((s) => !(s && (!s.leader || s.leader === "none") && Array.isArray(s.members) && s.members.length === 0));
    }
    for (const a of arr(out.agents)) {
      if (a && Array.isArray(a.subagents) && a.subagents.includes(name)) {
        a.subagents = a.subagents.filter((n) => n !== name);
        if (!a.subagents.length) delete a.subagents;
      }
    }
    return out;
  }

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
  };
  if (typeof module !== "undefined" && module.exports) {
    module.exports = api;
    return;
  }
  (window.OmnisSettings = window.OmnisSettings || {}).agentsModel = api;
})();
