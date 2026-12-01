import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const { skillsStatusLine, skillsRelativeTime } = require("../mcp-skills.js");

const now = Date.parse("2026-12-01T12:00:00Z");

test("count and relative sync time", () => {
  const st = { server: "a", skills: ["a-x", "a-y"], last_sync: "2026-12-01T11:55:00Z" };
  assert.equal(skillsStatusLine(st, { now }), "2 skills · synced 5 min ago");
});

test("singular, just now, hours and days", () => {
  assert.equal(skillsStatusLine({ skills: ["a-x"], last_sync: "2026-12-01T11:59:40Z" }, { now }), "1 skill · synced just now");
  assert.equal(skillsRelativeTime("2026-12-01T09:00:00Z", { now }), "3 h ago");
  assert.equal(skillsRelativeTime("2026-11-28T12:00:00Z", { now }), "3 d ago");
});

test("never synced (Go zero time or missing)", () => {
  assert.equal(skillsStatusLine({ skills: [], last_sync: "0001-01-01T00:00:00Z" }, { now }), "0 skills · never synced");
  assert.equal(skillsStatusLine({}, { now }), "0 skills · never synced");
});

test("unsupported wins", () => {
  assert.equal(skillsStatusLine({ skills: [], unsupported: true, last_error: "x" }, { now }), "not supported");
});

test("last error", () => {
  assert.equal(skillsStatusLine({ skills: ["a-x"], last_error: "Sign in to the server to sync its skills" }, { now }),
    "error: Sign in to the server to sync its skills");
});

test("translator is used when given", () => {
  const seen = [];
  const t = (key, vars) => { seen.push(key); return key + (vars ? JSON.stringify(vars) : ""); };
  skillsStatusLine({ skills: ["a"], last_sync: "2026-12-01T11:00:00Z" }, { now, tr: t });
  assert.ok(seen.includes("set.mcp.skillsCount.one"));
  assert.ok(seen.includes("set.mcp.skillsSynced"));
});

test("unverified skills show as an error", () => {
  assert.equal(skillsStatusLine({ skills: ["a-x"], last_sync: "2026-12-01T11:55:00Z", last_error: "1 skill could not be verified; previous copy kept" }, { now }),
    "error: 1 skill could not be verified; previous copy kept");
});
