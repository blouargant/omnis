import { test } from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const M = require("../settings/automations-model.js");

const now = new Date("2026-12-03T12:00:00Z");
const job = (o) => ({ id: "j1", kind: "schedule", prompt: "Daily report\nmore", spec: "every 2h",
  enabled: true, runs: 0, next_run: "2026-12-03T12:05:00Z", history: [], ...o });

test("schedule whose newest run failed is attention", () => {
  const it = M.scheduleItems([job({ history: [
    { at: "2026-12-02T10:00:00Z", status: "ok" }, { at: "2026-12-03T10:00:00Z", status: "error" }] })], now)[0];
  assert.equal(it.state, "attention");
  assert.equal(it.reason, "lastRunFailed");
  assert.equal(it.id, "schedule:j1");
  assert.equal(it.name, "Daily report");
});

test("older failure with newer success is active", () => {
  const it = M.scheduleItems([job({ history: [
    { at: "2026-12-01T10:00:00Z", status: "error" }, { at: "2026-12-02T10:00:00Z", status: "ok" }] })], now)[0];
  assert.equal(it.state, "active");
});

test("disabled schedule is inactive; max_runs in meta", () => {
  const it = M.scheduleItems([job({ enabled: false, max_runs: 5, runs: 2 })], now)[0];
  assert.equal(it.state, "inactive");
  assert.match(it.meta, /2\/5 runs/);
  assert.match(it.meta, /^every 2h · next /);
});

test("loop gets loop: id and names the session", () => {
  const it = M.loopItems([job({ kind: "loop", session_id: "s-1" }), job({ id: "x" })], now);
  assert.equal(it.length, 1);
  assert.equal(it[0].id, "loop:j1");
  assert.match(it[0].meta, /s-1/);
});

test("subscription states", () => {
  const base = { id: "a", server: "srv", event: "ev", kind: "standing" };
  const [s1, s2, s3, s4] = M.subscriptionItems([
    { ...base, status: "needs_sign_in", last_error: "sign in" },
    { ...base, id: "b", status: "paused" },
    { ...base, id: "c", status: "unsupported" },
    { ...base, id: "d", status: "active", kind: "chat" },
  ], now);
  assert.equal(s1.state, "attention");
  assert.equal(s1.reason, "needs_sign_in");
  assert.equal(s1.error, "sign in");
  assert.equal(s1.id, "event:a");
  assert.equal(s2.state, "inactive");
  assert.equal(s3.state, "inactive");
  assert.equal(s4.state, "active");
  assert.equal(s4.subKind, "chat");
  assert.equal(s1.name, "srv · ev");
});

test("deleteChoices", () => {
  const runs = [{ session_id: "r1" }];
  assert.equal(M.deleteChoices(job({ session_id: "fixed", history: [{ session_id: "fixed" }] })).canDeleteRuns, false);
  assert.equal(M.deleteChoices(job({ history: runs })).canDeleteRuns, true);
  assert.equal(M.deleteChoices(job({ history: [{}] })).canDeleteRuns, false);
  assert.equal(M.deleteChoices(job({ kind: "loop", history: runs })).canDeleteRuns, false);
  assert.equal(M.deleteChoices(job({ session_id: "fixed", history: [{ session_id: "fixed" }, { session_id: "fresh" }] })).canDeleteRuns, true);
});

test("runDeletesSession", () => {
  const r = { session_id: "r1" };
  assert.equal(M.runDeletesSession(job(), r), true);
  assert.equal(M.runDeletesSession(job({ session_id: "r1" }), r), false);
  assert.equal(M.runDeletesSession(job({ kind: "loop", session_id: "c" }), r), false);
  assert.equal(M.runDeletesSession(job(), {}), false);
});

test("runsNewestFirst", () => {
  const h = [{ id: "a", at: "2026-12-01T00:00:00Z" }, { id: "b", at: "2026-12-03T00:00:00Z" },
    { id: "c", at: "2026-12-02T00:00:00Z" }, null];
  assert.deepEqual(M.runsNewestFirst(job({ history: h })).map((r) => r.id), ["b", "c", "a"]);
  assert.deepEqual(M.runsNewestFirst({}), []);
});

test("relativeTime with a fixed now", () => {
  const o = { locale: "en" };
  // Local-time constructors: the calendar-day distance is the same in every zone.
  const lnow = new Date(2026, 11, 3, 12, 0);
  const at = (...a) => new Date(...a).toISOString();
  const five = M.relativeTime(at(2026, 11, 3, 12, 5), lnow, o);
  assert.match(five, /5/);
  assert.match(five, /min/);
  const two = M.relativeTime(at(2026, 11, 3, 10, 0), lnow, o);
  assert.match(two, /2/);
  assert.match(two, /h/);
  assert.equal(M.relativeTime("0001-01-01T00:00:00Z", lnow, o), "");
  assert.equal(M.relativeTime("", lnow, o), "");
  assert.match(M.relativeTime(at(2026, 11, 4, 15, 0), lnow, o), /^tomorrow 15:00$/);
});

test("search entries", () => {
  const items = M.scheduleItems([job()], now);
  const e = M.automationsSearchEntries(items, { schedules: "Schedules" })[0];
  assert.deepEqual(e.path, ["Schedules", "Daily report"]);
  assert.deepEqual(e.route, { section: "automations", item: "schedule:j1" });
});

test("meta labels go through opts.t, English when a key is missing", () => {
  const t = (key, v) => ({
    "set.auto.meta.next": "prochaine {when}",
    "set.auto.meta.runs": "{runs}/{max} exécutions",
    "set.auto.meta.session": "séance {id}",
  }[key] || key).replace(/\{(\w+)\}/g, (m, k) => (v && k in v ? String(v[k]) : m));
  const it = M.scheduleItems([job({ max_runs: 5, runs: 2 })], now, { t })[0];
  assert.match(it.meta, / · prochaine /);
  assert.match(it.meta, /2\/5 exécutions/);
  const loop = M.loopItems([job({ kind: "loop", session_id: "s-1" })], now, { t })[0];
  assert.match(loop.meta, /séance s-1/);
  const sub = M.subscriptionItems([{ id: "e", server: "s", event: "ev", status: "active",
    last_event_at: "2026-12-03T11:00:00Z" }], now, { t })[0];
  assert.match(sub.meta, / · last event /); // no translation given: English default
});
