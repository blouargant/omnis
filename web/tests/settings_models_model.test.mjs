import { test } from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const M = require("../settings/models-model.js");

const doc = () => ({
  providers: {
    gw: { kind: "openai_compat", base_url: "https://gw.example.com/v1", api_key: "sk-secret" },
    plain: { kind: "openai" },
  },
  models: {
    premium: { provider_ref: "gw", model: "claude", context_length: 200000 },
    high: { provider_ref: "gw", model: "h" },
    emb: { provider_ref: "gw", model: "e", embedding: true, dim: 768, input_token_price_per_million: 1 },
    lone: { provider_ref: "plain", model: "l" },
  },
  embed_model_ref: "emb",
});

test("applyModelEdit leaves absent keys absent", () => {
  assert.deepEqual(M.applyModelEdit({ model: "m" }, { context_length: undefined }), { model: "m" });
});
test("applyModelEdit sends typed empties when there was a value", () => {
  assert.deepEqual(M.applyModelEdit({ max_output_tokens: 4096 }, { max_output_tokens: undefined }), { max_output_tokens: 0 });
  assert.deepEqual(M.applyModelEdit({ note: "x" }, { note: "" }), { note: "" });
});
test("picking a provider clears the model's inline connection", () => {
  const before = { provider: "openai", base_url: "https://x", api_key: "k", model: "m" };
  assert.deepEqual(
    M.applyModelEdit(before, { provider_ref: "gw", provider: "", base_url: "", api_key: "" }),
    { provider: "", base_url: "", api_key: "", model: "m", provider_ref: "gw" },
  );
  assert.deepEqual(
    M.applyModelEdit({ base_url: "https://x" }, { provider_ref: "gw", provider: "", base_url: "", api_key: "" }),
    { base_url: "", provider_ref: "gw" },
  );
});
test("vision is always explicit", () => {
  assert.deepEqual(M.applyModelEdit({ vision: true }, { vision: false }), { vision: false });
  assert.deepEqual(M.applyModelEdit({}, { vision: false }), { vision: false });
});
test("unknown keys survive", () => {
  assert.deepEqual(M.applyModelEdit({ x_unknown: 1, model: "a" }, { model: "b" }), { x_unknown: 1, model: "b" });
});
test("disable_streaming", () => {
  assert.deepEqual(M.applyModelEdit({ model: "a" }, { disable_streaming: false }), { model: "a" });
  assert.deepEqual(M.applyModelEdit({ disable_streaming: true }, { disable_streaming: false }), { disable_streaming: false });
  assert.deepEqual(M.applyModelEdit({}, { disable_streaming: true }), { disable_streaming: true });
});
test("prompt_cache vs default", () => {
  assert.equal(M.promptCacheDefault("openai_compat"), true);
  assert.equal(M.promptCacheDefault("openai"), false);
  assert.deepEqual(M.applyModelEdit({}, { prompt_cache: true }, "openai_compat"), {});
  assert.deepEqual(M.applyModelEdit({}, { prompt_cache: false }, "openai_compat"), { prompt_cache: false });
  assert.deepEqual(M.applyModelEdit({ prompt_cache: false }, { prompt_cache: true }, "openai_compat"), { prompt_cache: true });
});
test("an unchanged explicit false is kept, false is never added", () => {
  assert.deepEqual(M.applyModelEdit({ disable_streaming: false }, { disable_streaming: false }), { disable_streaming: false });
  assert.deepEqual(M.applyModelEdit({ embedding: false }, { embedding: false }), { embedding: false });
  assert.deepEqual(M.applyModelEdit({}, { embedding: false }), {});
  assert.deepEqual(M.applyModelEdit({ embedding: true }, { embedding: false }), { embedding: false });
});
test("an explicit empty the item holds stays", () => {
  assert.deepEqual(M.applyModelEdit({ max_output_tokens: 0 }, { max_output_tokens: undefined }), { max_output_tokens: 0 });
});
test("prompt_cache set back to the default keeps the explicit value when the key was there", () => {
  assert.deepEqual(M.applyModelEdit({ prompt_cache: true }, { prompt_cache: true }, "openai_compat"), { prompt_cache: true });
  assert.deepEqual(M.applyModelEdit({ prompt_cache: true }, { prompt_cache: false }, "openai"), { prompt_cache: false });
  assert.deepEqual(M.applyModelEdit({}, { prompt_cache: false }, "openai"), {});
});
test("applyProviderEdit", () => {
  assert.deepEqual(M.applyProviderEdit({ kind: "openai", base_url: "u" }, { base_url: "" }), { kind: "openai", base_url: "" });
  assert.deepEqual(M.applyProviderEdit({ kind: "openai" }, { base_url: "" }), { kind: "openai" });
});
test("embedderFingerprint", () => {
  const base = M.embedderFingerprint(doc());
  assert.equal(base, "emb|openai_compat|https://gw.example.com/v1|sk-secret|e|768");
  let d = doc(); d.models.emb.input_token_price_per_million = 9;
  assert.equal(M.embedderFingerprint(d), base);
  d = doc(); d.models.emb.dim = 1024; assert.notEqual(M.embedderFingerprint(d), base);
  d = doc(); d.models.emb.model = "z"; assert.notEqual(M.embedderFingerprint(d), base);
  d = doc(); d.embed_model_ref = "high"; assert.notEqual(M.embedderFingerprint(d), base);
  d = doc(); d.providers.gw.base_url = "https://o"; assert.notEqual(M.embedderFingerprint(d), base);
  d = doc(); delete d.embed_model_ref; assert.equal(M.embedderFingerprint(d), "");
});
test("modelItems usage and state", () => {
  const d = doc();
  d.claude_model_map = { sonnet: "high" };
  d.eval_model_ref = "lone";
  const items = M.modelItems({ doc: d, agents: [{ name: "coder", model_ref: "Premium" }], health: null });
  const by = Object.fromEntries(items.map((i) => [i.name, i]));
  assert.equal(by.premium.state, "active");
  assert.deepEqual(by.premium.usedBy, ["coder"]);
  assert.deepEqual(by.high.usedBy, ["Claude sonnet"]);
  assert.deepEqual(by.lone.usedBy, ["/goal evaluator"]);
  assert.deepEqual(by.emb.usedBy, ["embedder"]);
  assert.match(by.emb.meta, /embedding · dim 768/);
  assert.match(by.premium.meta, /200k/);
  const h = { providers: [{ ref: "plain", ok: false, error: "boom" }] };
  const items2 = M.modelItems({ doc: d, agents: [], health: h });
  assert.equal(items2.find((i) => i.name === "lone").state, "attention");
});
test("providerItems hides the key and flags unreachable", () => {
  const h = { providers: [{ ref: "plain", ok: false, error: "boom" }] };
  const items = M.providerItems({ doc: doc(), health: h });
  assert.ok(!JSON.stringify(items).includes("sk-secret"));
  const gw = items.find((i) => i.name === "gw");
  assert.equal(gw.meta, "openai_compat · gw.example.com · key set");
  assert.equal(gw.state, "active");
  const pl = items.find((i) => i.name === "plain");
  assert.equal(pl.state, "attention");
  assert.equal(pl.reason, "unreachable");
  assert.equal(pl.error, "boom");
  assert.match(pl.meta, /default endpoint · no key/);
});
test("referencers", () => {
  const d = doc();
  assert.deepEqual(M.referencers(d, [], "gw", "provider").sort(), ["emb", "high", "lone", "premium"].filter((n) => n !== "lone"));
  assert.deepEqual(M.referencers(d, [{ name: "a", model_ref: "HIGH" }], "high", "model"), ["a"]);
  assert.deepEqual(M.agentReferencers([{ name: "a", model_ref: "HIGH" }, { name: "b" }], "high"), ["a"]);
});
test("new*, search", () => {
  assert.deepEqual(M.newProvider("openai"), { kind: "openai" });
  assert.deepEqual(M.newModel("gw", "x"), { provider_ref: "gw", model: "x" });
  const e = M.modelsSearchEntries([{ id: "model:a", kind: "model", name: "a", meta: "m" }]);
  assert.equal(e[0].route.section, "models");
});
