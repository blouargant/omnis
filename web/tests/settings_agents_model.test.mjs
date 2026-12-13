import { test } from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const M = require("../settings/agents-model.js");

const doc = () => ({
  agents: [
    { name: "lead", enabled: true, leader: true, model_ref: "premium", tools: ["fs", "bg"], subagents: ["w"] },
    { name: "w", enabled: true, tools: [] },
    { name: "b", enabled: true, subagents: ["a"] },
    { name: "a", enabled: true },
    { name: "off", enabled: false },
  ],
  squads: [
    { name: "s1", leader: "lead", members: ["w", "a"] },
    { name: "s2", leader: "none", members: ["w"], hidden: true },
  ],
});

test("applyAgentEdit keeps [] when a list is emptied, nothing when there was none", () => {
  assert.deepEqual(M.applyAgentEdit({ name: "a", subagents: ["w"] }, { subagents: [] }), { name: "a", subagents: [] });
  assert.deepEqual(M.applyAgentEdit({ name: "a", skills: ["s"] }, { skills: undefined }), { name: "a", skills: [] });
  assert.deepEqual(M.applyAgentEdit({ name: "a", deferred_tools: ["lsp_*"] }, { deferred_tools: [] }), { name: "a", deferred_tools: [] });
  assert.deepEqual(M.applyAgentEdit({ name: "a", tools: [] }, { tools: [] }), { name: "a" });
  assert.deepEqual(M.applyAgentEdit({ name: "a" }, { subagents: [] }), { name: "a" });
});

test("applyAgentEdit deletes empties, keeps unknown keys", () => {
  assert.deepEqual(M.applyAgentEdit({ name: "a" }, { skills: [] }), { name: "a" });
  assert.deepEqual(
    M.applyAgentEdit({ name: "a", subagents: ["w"], turn_reminder: "r", x: 1 }, { description: "d" }),
    { name: "a", subagents: ["w"], turn_reminder: "r", x: 1, description: "d" });
  assert.equal(M.applyAgentEdit({ name: "a" }, { enabled: true }).enabled, true);
  assert.equal(M.applyAgentEdit({ name: "a" }, { enabled: true }).enabled, true);
  assert.equal(M.applyAgentEdit({ name: "a" }, { enabled: false }).enabled, false);
});

test("applyAgentEdit sends a default explicitly when the agent had another value", () => {
  // Shapes of the shipped web_agent and research_critic / reviewer.
  const web = { name: "web_agent", max_instances: 10, max_tool_calls_per_call: 20, tools: ["web"] };
  assert.deepEqual(M.applyAgentEdit(web, { max_instances: 1 }), { ...web, max_instances: 1 });
  const critic = { name: "research_critic", max_tool_calls: 40, max_tool_calls_per_call: 20, subagents: ["web_fetcher"] };
  assert.deepEqual(M.applyAgentEdit(critic, { max_tool_calls: 0, max_tool_calls_per_call: 0 }),
    { ...critic, max_tool_calls: 0, max_tool_calls_per_call: 0 });
  assert.deepEqual(M.applyAgentEdit({ name: "reviewer", read_only: true }, { read_only: false }), { name: "reviewer", read_only: false });
  assert.deepEqual(M.applyAgentEdit({ name: "reviewer", read_only: true }, { read_only: undefined }), { name: "reviewer", read_only: false });
  assert.deepEqual(M.applyAgentEdit({ name: "a", lessons: false }, { lessons: true }), { name: "a", lessons: true });
  assert.deepEqual(M.applyAgentEdit({ name: "a", resumable_sessions: false }, { resumable_sessions: true }), { name: "a", resumable_sessions: true });
});

test("applyAgentEdit: a default on an agent without the key stays absent", () => {
  assert.deepEqual(M.applyAgentEdit({ name: "a" }, { max_instances: 1 }), { name: "a" });
  assert.deepEqual(M.applyAgentEdit({ name: "a" }, { max_tool_calls: 0, max_tool_calls_per_call: 0 }), { name: "a" });
  assert.deepEqual(M.applyAgentEdit({ name: "a" }, { read_only: false, lessons: true, resumable_sessions: true }), { name: "a" });
  assert.deepEqual(M.applyAgentEdit({ name: "a", max_instances: 1 }, { max_instances: 1 }), { name: "a" });
  assert.deepEqual(M.applyAgentEdit({ name: "a", max_instances: 3 }, { max_instances: 5 }), { name: "a", max_instances: 5 });
});

test("applySquadEdit keeps hidden", () => {
  const r = M.applySquadEdit({ name: "s", leader: "l", hidden: true }, { description: "d" });
  assert.deepEqual(r, { name: "s", leader: "l", hidden: true, description: "d" });
});

test("applySquadEdit keeps [] when a shipped members list is emptied", () => {
  assert.deepEqual(M.applySquadEdit({ name: "s", leader: "l", members: ["a", "b"] }, { members: [] }),
    { name: "s", leader: "l", members: [] });
  assert.deepEqual(M.applySquadEdit({ name: "s", leader: "l", members: ["a"] }, { members: undefined }),
    { name: "s", leader: "l", members: [] });
  assert.deepEqual(M.applySquadEdit({ name: "s", leader: "l" }, { members: [] }), { name: "s", leader: "l" });
  assert.deepEqual(M.applySquadEdit({ name: "s", leader: "l", members: [] }, { members: [] }), { name: "s", leader: "l" });
  assert.deepEqual(M.applySquadEdit({ name: "s", leader: "l", hidden: true, members: ["a"] }, { description: "x" }),
    { name: "s", leader: "l", hidden: true, members: ["a"], description: "x" });
  assert.deepEqual(M.applySquadEdit({ name: "s", leader: "l", hidden: true }, { hidden: undefined }), { name: "s", leader: "l", hidden: false });
  assert.deepEqual(M.applySquadEdit({ name: "s", leader: "l" }, { hidden: undefined }), { name: "s", leader: "l" });
});

test("renameAgent rewrites references and does not mutate", () => {
  const d = doc();
  const before = JSON.stringify(d);
  const r = M.renameAgent(d, "w", "worker");
  assert.equal(JSON.stringify(d), before);
  assert.ok(!/"w"/.test(JSON.stringify(r)));
  assert.deepEqual(r.agents[0].subagents, ["worker"]);
  assert.deepEqual(r.squads[0].members, ["worker", "a"]);
  const r2 = M.renameAgent(d, "lead", "boss");
  assert.equal(r2.squads[0].leader, "boss");
  assert.ok(!JSON.stringify(r2).includes('"lead"'));
});

test("renameAgent / renameSquad reject bad names", () => {
  assert.throws(() => M.renameAgent(doc(), "w", "a"));
  assert.throws(() => M.renameAgent(doc(), "w", "Bad Name"));
  assert.throws(() => M.renameSquad(doc(), "s1", "s2"));
  assert.equal(M.renameSquad(doc(), "s1", "alpha").squads[0].name, "alpha");
});

test("renameSquad rewrites router_squad and start_squad", () => {
  const d = { ...doc(), router_squad: "S1", start_squad: "s2" };
  const r = M.renameSquad(d, "s1", "alpha");
  assert.equal(r.router_squad, "alpha");
  assert.equal(r.start_squad, "s2");
  assert.equal(M.renameSquad({ ...doc(), router_squad: "omnis" }, "s1", "alpha").router_squad, "omnis");
});

test("teamCandidates excludes transitive dependents", () => {
  const c = M.teamCandidates(doc(), "a");
  assert.ok(!c.includes("b") && !c.includes("a") && !c.includes("off"));
  assert.ok(c.includes("w"));
});

test("referencers", () => {
  assert.deepEqual(M.referencers(doc(), "w").sort(), ["lead", "squad s1", "squad s2"]);
});

test("agentItems", () => {
  const items = M.agentItems({ doc: doc(), warnings: [] });
  const by = (id) => items.find((i) => i.id === id);
  assert.equal(by("agent:off").state, "inactive");
  assert.equal(by("agent:lead").state, "active");
  assert.equal(by("agent:lead").meta, "premium · 2 tools · leader");
  assert.equal(by("agent:w").meta, "inherits · 0 tools");
  const g = M.agentItems({
    doc: { agents: [{ name: "ghost", enabled: true }, { name: "ghostly", enabled: true }] },
    warnings: ['squad "x" leader "ghost" is not an enabled agent'],
  });
  assert.equal(g[0].state, "attention");
  assert.equal(g[1].state, "active");
});

test("squadItems and pluginItems", () => {
  const s = M.squadItems({ doc: doc(), warnings: [] });
  assert.equal(s[1].state, "inactive");
  assert.equal(s[1].meta, "leaderless · 1 members");
  assert.equal(s[0].meta, "leader lead · 2 members");
  const p = M.pluginItems([{ name: "iaparc", version: "1.0", enabled: false, agents: ["x", "y"] }]);
  assert.equal(p[0].id, "plugin:iaparc");
  assert.equal(p[0].state, "inactive");
  assert.equal(p[0].meta, "1.0 · 2 agents");
});

test("removeAgent keeps absent keys absent and never mutates", () => {
  const d = { agents: [{ name: "a" }, { name: "b" }] };
  const before = JSON.stringify(d);
  const out = M.removeAgent(d, "a");
  assert.equal(JSON.stringify(d), before);
  assert.deepEqual(out, { agents: [{ name: "b" }] });
  assert.ok(!("squads" in out));
});

test("removeAgent drops a leaderless squad left empty, keeps a led squad's other members", () => {
  const out = M.removeAgent({
    agents: [{ name: "a" }, { name: "b" }, { name: "l" }],
    squads: [
      { name: "solo", leader: "none", members: ["a"] },
      { name: "solo2", members: ["a"] },
      { name: "led", leader: "l", members: ["a", "b"] },
      { name: "ledbyA", leader: "a", members: ["b"] },
    ],
  }, "a");
  assert.deepEqual(out.squads, [{ name: "led", leader: "l", members: ["b"] }]);
});

test("removeAgent removes subagents refs; an emptied list stays an explicit []", () => {
  const out = M.removeAgent({
    agents: [{ name: "a" }, { name: "x", subagents: ["a"] }, { name: "y", subagents: ["a", "z"] }, { name: "q" }],
  }, "a");
  assert.deepEqual(out.agents[0].subagents, []);
  assert.deepEqual(out.agents[1].subagents, ["z"]);
  assert.ok(!("subagents" in out.agents[2]));
});

test("removeAgent keeps [] for a led squad whose only member it was", () => {
  const out = M.removeAgent({ agents: [{ name: "a" }, { name: "l" }], squads: [{ name: "s", leader: "l", members: ["a"] }] }, "a");
  assert.deepEqual(out.squads, [{ name: "s", leader: "l", members: [] }]);
});

test("dropSubagentEdges / subagentReferrers", () => {
  const d = { agents: [{ name: "v" }, { name: "e", subagents: ["v"] }, { name: "c", subagents: ["v", "x"] }] };
  assert.deepEqual(M.subagentReferrers(d, "v"), ["e", "c"]);
  const out = M.dropSubagentEdges(d, "v");
  assert.deepEqual(out.agents, [{ name: "v" }, { name: "e", subagents: [] }, { name: "c", subagents: ["x"] }]);
  assert.deepEqual(d.agents[1].subagents, ["v"]);
});

test("names: case-insensitive uniqueness, spaces in squad names only", () => {
  assert.throws(() => M.renameSquad(doc(), "s1", "S2"), /already exists/);
  assert.throws(() => M.renameAgent(doc(), "w", "A"), /already exists/);
  assert.equal(M.renameSquad(doc(), "s1", "S1").squads[0].name, "S1");
  assert.equal(M.renameAgent(doc(), "w", "W").agents[1].name, "W");
  assert.equal(M.renameSquad(doc(), "s1", "Skill Editor").squads[0].name, "Skill Editor");
  assert.throws(() => M.renameSquad(doc(), "s1", " lead"));
  assert.throws(() => M.renameSquad(doc(), "s1", "trail "));
  assert.throws(() => M.renameAgent(doc(), "w", "my agent"));
  assert.ok(M.validName("squad", "Session Search"));
  assert.ok(!M.validName("agent", "Session Search"));
});

test("new*, search entries", () => {
  assert.deepEqual(M.newAgent("n"), { name: "n", enabled: true });
  assert.deepEqual(M.newSquad("s", "none"), { name: "s", leader: "none" });
  const e = M.agentsSearchEntries(M.agentItems({ doc: doc(), warnings: [] }));
  assert.equal(e[0].route.section, "agents");
});

test("applyAgentEdit: collection_connectors default true deletes the key, false is sent", () => {
  assert.deepEqual(M.applyAgentEdit({ name: "a" }, { collection_connectors: false }), { name: "a", collection_connectors: false });
  assert.deepEqual(M.applyAgentEdit({ name: "a" }, { collection_connectors: true }), { name: "a" });
  assert.deepEqual(M.applyAgentEdit({ name: "a", collection_connectors: false }, { collection_connectors: true }), { name: "a", collection_connectors: true });
});
