// Settings section store: grouped writes, conflicts, Undo, serialised writes.
import { test } from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const { createStore, diffDoc } = require("../settings/store.js");

// Lets pending promise chains settle (no deps timer involved).
const settle = async () => { for (let i = 0; i < 20; i++) await new Promise((r) => setImmediate(r)); };

function fakeTimers() {
  let now = 0, seq = 0;
  const due = new Map();
  return {
    setTimeout(fn, ms) { const id = ++seq; due.set(id, { fn, at: now + ms }); return id; },
    clearTimeout(id) { due.delete(id); },
    async tick(ms) {
      now += ms;
      for (const [id, t] of [...due]) {
        if (t.at <= now) { due.delete(id); t.fn(); }
      }
      await settle();
    },
  };
}

// fetchJSON fake: GET answers the loaded doc; PUT answers from a script of
// responses (objects or functions returning a promise).
function harness({ data = { a: 1, b: [1] }, etag = "e1", origins, puts = [], confirm = async () => true, afterWrite } = {}) {
  const calls = [];
  const events = [];
  let reloads = 0;
  const timers = fakeTimers();
  const fetchJSON = async (path, opts) => {
    opts = opts || {};
    calls.push({ path, method: opts.method || "GET", headers: opts.headers || {}, body: opts.body });
    if ((opts.method || "GET") === "GET") {
      return { status: 200, body: { name: "mcp", data: JSON.parse(JSON.stringify(data)), etag, ...(origins ? { origins } : {}) }, headers: { etag } };
    }
    const next = puts.shift();
    if (typeof next === "function") return next();
    return next || { status: 200, body: { etag: "x" }, headers: {} };
  };
  const store = createStore({
    fetchJSON,
    reload: async () => { reloads++; },
    confirm,
    notify: (e) => events.push(e),
    afterWrite,
    setTimeout: timers.setTimeout,
    clearTimeout: timers.clearTimeout,
  });
  return { store, calls, events, timers, reloads: () => reloads };
}

const putsOf = (calls) => calls.filter((c) => c.method === "PUT");

test("two changes 100 ms apart are written as one group", async () => {
  const h = harness({ puts: [{ status: 200, body: { etag: "e2" }, headers: {} }] });
  const s = h.store.section("mcp");
  await s.load();
  const p1 = s.change((d) => { d.a = 2; });
  await h.timers.tick(100);
  const p2 = s.change((d) => { d.c = 3; });
  await h.timers.tick(599);
  assert.equal(putsOf(h.calls).length, 0);
  await h.timers.tick(1);
  assert.deepEqual(await p1, { ok: true });
  assert.deepEqual(await p2, { ok: true });
  const puts = putsOf(h.calls);
  assert.equal(puts.length, 1);
  assert.equal(puts[0].path, "/api/config/parsed/mcp");
  assert.equal(puts[0].headers["If-Match"], "e1");
  assert.deepEqual(puts[0].body, { data: { a: 2, b: [1], c: 3 } });
  assert.equal(h.reloads(), 1);
  const saved = h.events.filter((e) => e.type === "saved");
  assert.equal(saved.length, 1);
  assert.equal(saved[0].section, "mcp");
  assert.equal(typeof saved[0].undo, "function");
  assert.deepEqual(s.doc(), { a: 2, b: [1], c: 3 });
});

test("undo writes the pre-group doc against the write's etag", async () => {
  const h = harness({ puts: [{ status: 200, body: { etag: "e2" }, headers: {} }, { status: 200, body: { etag: "e3" }, headers: {} }] });
  const s = h.store.section("mcp");
  await s.load();
  const seen = [];
  s.onChange((d) => seen.push(d));
  const p = s.change((d) => { d.a = 2; });
  await h.timers.tick(600);
  await p;
  const res = await h.events.find((e) => e.type === "saved").undo();
  assert.deepEqual(res, { ok: true });
  const puts = putsOf(h.calls);
  assert.equal(puts.length, 2);
  assert.equal(puts[1].headers["If-Match"], "e2");
  assert.deepEqual(puts[1].body, { data: { a: 1, b: [1] } });
  assert.deepEqual(s.doc(), { a: 1, b: [1] });
  assert.equal(h.reloads(), 2);
  assert.ok(h.events.some((e) => e.type === "undone" && e.section === "mcp"));
  assert.equal(seen.length, 2);
});

test("409 notifies a conflict and keeps the loaded doc", async () => {
  const h = harness({ puts: [{ status: 409, body: { error: "changed elsewhere", etag: "e9" }, headers: {} }] });
  const s = h.store.section("mcp");
  await s.load();
  const p = s.change((d) => { d.a = 5; });
  await h.timers.tick(600);
  const r = await p;
  assert.equal(r.ok, false);
  assert.equal(r.reason, "conflict");
  assert.ok(h.events.some((e) => e.type === "conflict" && e.section === "mcp"));
  assert.deepEqual(s.doc(), { a: 1, b: [1] });
  assert.equal(h.reloads(), 0);
});

test("a change that leaves the doc equal sends nothing", async () => {
  const h = harness();
  const s = h.store.section("mcp");
  await s.load();
  const p = s.change((d) => { d.a = 1; d.z = undefined; });
  await h.timers.tick(600);
  assert.deepEqual(await p, { ok: true });
  assert.equal(putsOf(h.calls).length, 0);
  assert.equal(h.events.length, 0);
});

test("a refused confirmation drops the group", async () => {
  const asked = [];
  const h = harness({ confirm: async (o) => { asked.push(o); return false; } });
  const s = h.store.section("mcp");
  await s.load();
  const p = s.change((d) => { d.a = 9; }, { confirm: { title: "T", message: "M" } });
  await h.timers.tick(600);
  assert.deepEqual(await p, { ok: false, reason: "cancelled" });
  assert.equal(putsOf(h.calls).length, 0);
  assert.equal(asked.length, 1);
  assert.equal(asked[0].title, "T");
  assert.deepEqual(s.doc(), { a: 1, b: [1] });
});

test("save writes at once", async () => {
  const h = harness({ puts: [{ status: 200, body: { etag: "e2" }, headers: {} }] });
  const s = h.store.section("mcp");
  await s.load();
  const r = await s.save((d) => { d.a = 7; });
  assert.deepEqual(r, { ok: true });
  assert.equal(putsOf(h.calls).length, 1);
});

test("a second group waits for the in-flight write and uses its etag", async () => {
  let release;
  const first = () => new Promise((res) => { release = () => res({ status: 200, body: { etag: "e2" }, headers: {} }); });
  const h = harness({ puts: [first, { status: 200, body: { etag: "e3" }, headers: {} }] });
  const s = h.store.section("mcp");
  await s.load();
  const p1 = s.change((d) => { d.a = 2; });
  await h.timers.tick(600);
  assert.equal(putsOf(h.calls).length, 1);
  const p2 = s.change((d) => { d.c = 3; });
  await h.timers.tick(600);
  assert.equal(putsOf(h.calls).length, 1);
  release();
  await settle();
  await p1; await p2;
  const puts = putsOf(h.calls);
  assert.equal(puts.length, 2);
  assert.equal(puts[1].headers["If-Match"], "e2");
  assert.deepEqual(puts[1].body, { data: { a: 2, b: [1], c: 3 } });
});

test("doc() returns a copy", async () => {
  const h = harness();
  const s = h.store.section("mcp");
  await s.load();
  const d = s.doc();
  d.a = 42; d.b.push(2);
  assert.deepEqual(s.doc(), { a: 1, b: [1] });
});

test("load is cached unless forced; section handles are cached", async () => {
  const h = harness();
  const s = h.store.section("mcp");
  assert.equal(h.store.section("mcp"), s);
  await s.load();
  await s.load();
  assert.equal(h.calls.length, 1);
  await s.load({ force: true });
  assert.equal(h.calls.length, 2);
});

test("a failed reload still notifies saved, flagged reloadFailed", async () => {
  const events = [];
  const timers = fakeTimers();
  const store = createStore({
    fetchJSON: async (path, o) => (o && o.method === "PUT"
      ? { status: 200, body: { etag: "e2" }, headers: {} }
      : { status: 200, body: { data: { a: 1 }, etag: "e1" }, headers: {} }),
    reload: async () => { throw new Error("boom"); },
    confirm: async () => true,
    notify: (e) => events.push(e),
    setTimeout: timers.setTimeout,
    clearTimeout: timers.clearTimeout,
  });
  const s = store.section("mcp");
  await s.load();
  assert.deepEqual(await s.save((d) => { d.a = 2; }), { ok: true });
  const saved = events.find((e) => e.type === "saved");
  assert.ok(saved);
  assert.equal(saved.reloadFailed, true);
  assert.equal(typeof saved.undo, "function");
});

test("a successful reload does not flag reloadFailed", async () => {
  const h = harness({ puts: [{ status: 200, body: { etag: "e2" }, headers: {} }] });
  const s = h.store.section("mcp");
  await s.load();
  await s.save((d) => { d.a = 2; });
  assert.ok(!h.events.find((e) => e.type === "saved").reloadFailed);
});

test("a refused write re-notifies listeners with the unchanged doc", async () => {
  for (const resp of [{ status: 409, body: { error: "changed elsewhere" }, headers: {} }, { status: 500, body: { error: "nope" }, headers: {} }]) {
    const h = harness({ puts: [resp] });
    const s = h.store.section("mcp");
    await s.load();
    const seen = [];
    s.onChange((d) => seen.push(d));
    await s.save((d) => { d.a = 5; });
    assert.deepEqual(seen, [{ a: 1, b: [1] }]);
  }
});

test("a load failure inside a write notifies an error", async () => {
  const events = [];
  const timers = fakeTimers();
  const store = createStore({
    fetchJSON: async () => ({ status: 500, body: { error: "down" }, headers: {} }),
    reload: async () => {},
    confirm: async () => true,
    notify: (e) => events.push(e),
    setTimeout: timers.setTimeout,
    clearTimeout: timers.clearTimeout,
  });
  const r = await store.section("mcp").save((d) => { d.a = 2; });
  assert.equal(r.ok, false);
  assert.equal(r.reason, "error");
  assert.deepEqual(events, [{ type: "error", section: "mcp", message: "down" }]);
});

test("diffDoc", () => {
  assert.equal(diffDoc({ a: [1] }, { a: [1] }), false);
  assert.equal(diffDoc({ a: 1 }, { a: 1, b: undefined }), false);
  assert.equal(diffDoc({ a: 1 }, { a: 2 }), true);
  assert.equal(diffDoc({ a: [1] }, { a: [1, 2] }), true);
  assert.equal(diffDoc({ a: { x: null } }, { a: {} }), true);
});

test("a section loaded as null is edited from an empty doc", async () => {
  const h = harness({ data: null });
  const s = h.store.section("mcp");
  await s.load();
  const res = await s.save((d) => { d.servers = { a: { command: "x" } }; });
  assert.deepEqual(res, { ok: true });
  assert.deepEqual(putsOf(h.calls)[0].body.data, { servers: { a: { command: "x" } } });
});

test("a save's message reaches the saved event", async () => {
  const h = harness();
  const s = h.store.section("mcp");
  await s.load();
  await s.save((d) => { d.a = 2; }, { message: "Added: x" });
  assert.equal(h.events.find((e) => e.type === "saved").message, "Added: x");
  await s.save((d) => { d.a = 3; });
  assert.equal(h.events.filter((e) => e.type === "saved")[1].message, undefined);
});

test("an undo refused with 409 is reported as a stale undo", async () => {
  const h = harness({ puts: [{ status: 200, body: { etag: "e2" }, headers: {} }, { status: 409, body: { error: "changed elsewhere" }, headers: {} }] });
  const s = h.store.section("mcp");
  await s.load();
  const p = s.change((d) => { d.a = 2; });
  await h.timers.tick(600);
  await p;
  const res = await h.events.find((e) => e.type === "saved").undo();
  assert.equal(res.reason, "conflict");
  const c = h.events.find((e) => e.type === "conflict");
  assert.ok(c && c.undo === true);
});

test("a forced load that answers after a write does not overwrite it", async () => {
  let releaseGet = null, releasePut = null;
  let gets = 0;
  const store = createStore({
    fetchJSON: async (path, opts) => {
      if ((opts && opts.method) === "PUT") {
        await new Promise((r) => { releasePut = r; });
        return { status: 200, body: { etag: "e2" }, headers: {} };
      }
      gets++;
      if (gets > 1) await new Promise((r) => { releaseGet = r; });
      return { status: 200, body: { data: { a: 1 }, etag: "e1" }, headers: {} };
    },
    reload: async () => {},
    confirm: async () => true,
    notify: () => {},
  });
  const s = store.section("mcp");
  await s.load();
  const saved = s.save((d) => { d.a = 2; });
  await settle();
  const forced = s.load({ force: true });
  await settle();
  releasePut();
  assert.deepEqual(await saved, { ok: true });
  releaseGet();
  await forced;
  assert.deepEqual(s.doc(), { a: 2 });
  assert.equal(s.etag(), "e2");
});

test("afterWrite gets the pre and post docs once per write and once per undo", async () => {
  const seen = [];
  const h = harness({ afterWrite: (n, b, a) => seen.push([n, b, a]), puts: [{ status: 200, body: { etag: "e2" }, headers: {} }, { status: 200, body: { etag: "e3" }, headers: {} }] });
  const s = h.store.section("models");
  await s.load();
  const p = s.change((d) => { d.a = 2; });
  await h.timers.tick(600);
  await p;
  assert.deepEqual(seen, [["models", { a: 1, b: [1] }, { a: 2, b: [1] }]]);
  await h.events.find((e) => e.type === "saved").undo();
  assert.equal(seen.length, 2);
  assert.deepEqual(seen[1], ["models", { a: 2, b: [1] }, { a: 1, b: [1] }]);
});

test("afterWrite is not called after a 409 or an error, and may throw", async () => {
  let n = 0;
  const h = harness({ afterWrite: () => { n++; }, puts: [{ status: 409, body: {}, headers: {} }, { status: 500, body: { error: "x" }, headers: {} }] });
  const s = h.store.section("models");
  await s.load();
  await s.save((d) => { d.a = 2; });
  await s.save((d) => { d.a = 3; });
  assert.equal(n, 0);
  const h2 = harness({ afterWrite: () => { throw new Error("boom"); } });
  const s2 = h2.store.section("models");
  await s2.load();
  assert.deepEqual(await s2.save((d) => { d.a = 2; }), { ok: true });
});

test("meta() returns the origins of the last load, {} before one", async () => {
  const origins = { "permissions.allow": ["system", "user"] };
  const h = harness({ origins });
  const s = h.store.section("permissions");
  assert.deepEqual(s.meta(), {});
  await s.load();
  assert.deepEqual(s.meta(), { origins });
  s.meta().origins["permissions.allow"].push("x");
  assert.deepEqual(s.meta(), { origins });
});

test("meta() takes the origins a write and its Undo answer", async () => {
  const origins = { "permissions.deny": { '"S1"': "system", '"S2"': "system" } };
  const afterDelete = { "permissions.deny": { '"S2"': "system" } };
  const afterUndo = { "permissions.deny": { '"S1"': "system", '"S2"': "system" } };
  const h = harness({ origins, puts: [
    { status: 200, body: { etag: "e2", origins: afterDelete }, headers: {} },
    { status: 200, body: { etag: "e3", origins: afterUndo }, headers: {} },
  ] });
  const s = h.store.section("permissions");
  await s.load();
  await s.save((d) => { d.a = 2; });
  assert.deepEqual(s.meta(), { origins: afterDelete });
  const saved = h.events.find((e) => e.type === "saved");
  await saved.undo();
  assert.deepEqual(s.meta(), { origins: afterUndo });
});

test("meta() keeps the origins when a write answers none", async () => {
  const origins = { "permissions.allow": { '"Read"': "system" } };
  const h = harness({ origins });
  const s = h.store.section("permissions");
  await s.load();
  await s.save((d) => { d.a = 2; });
  assert.deepEqual(s.meta(), { origins });
});

test("meta() origins are empty when the GET carries none", async () => {
  const h = harness();
  const s = h.store.section("mcp");
  await s.load();
  assert.deepEqual(s.meta(), { origins: {} });
});

test("quietError: a refused write resolves {ok:false} without an error notify", async () => {
  const h = harness({ puts: [{ status: 400, body: { error: "bad rule" }, headers: {} }] });
  const s = h.store.section("mcp");
  await s.load();
  const r = await s.save((d) => { d.a = 9; }, { quietError: true });
  assert.deepEqual(r, { ok: false, reason: "error", message: "bad rule" });
  assert.equal(h.events.filter((e) => e.type === "error").length, 0);
});

test("quietError: a group is quiet only when every caller asked for it", async () => {
  const h = harness({ puts: [{ status: 400, body: { error: "bad" }, headers: {} }] });
  const s = h.store.section("mcp");
  await s.load();
  const p1 = s.change((d) => { d.a = 2; }, { quietError: true });
  const p2 = s.change((d) => { d.c = 3; });
  await h.timers.tick(600);
  assert.equal((await p1).reason, "error");
  assert.equal((await p2).reason, "error");
  assert.equal(h.events.filter((e) => e.type === "error").length, 1);
});

test("quietError keeps the conflict notify", async () => {
  const h = harness({ puts: [{ status: 409, body: { error: "changed elsewhere" }, headers: {} }] });
  const s = h.store.section("mcp");
  await s.load();
  const r = await s.save((d) => { d.a = 9; }, { quietError: true });
  assert.equal(r.reason, "conflict");
  assert.equal(h.events.filter((e) => e.type === "conflict").length, 1);
});

test("announceReload dispatches omnis:config-reloaded and refreshes the pill", () => {
  const { announceReload } = require("../settings/store.js");
  const seen = [];
  class CE { constructor(type, init) { this.type = type; this.detail = init && init.detail; } }
  const win = { CustomEvent: CE, dispatchEvent: (e) => seen.push(e.type) };
  let pills = 0;
  announceReload(win, { refreshGenerationPill: () => { pills++; } });
  assert.deepEqual(seen, ["omnis:config-reloaded"]);
  assert.equal(pills, 1);
  assert.doesNotThrow(() => announceReload(null, null));
});
