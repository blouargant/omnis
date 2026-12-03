// Restart banner state of the Settings shell (pure parts, fake storage).
import { test } from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const R = require("../settings/restart.js");

function fake(init = {}) {
  const m = { ...init };
  return {
    m,
    getItem: (k) => (k in m ? m[k] : null),
    setItem: (k, v) => { m[k] = String(v); },
    removeItem: (k) => { delete m[k]; },
  };
}

test("keys are kept verbatim", () => {
  assert.equal(R.RESTART_REQUIRED_FLAG, "agent_toolkit_restart_required");
  assert.equal(R.DISMISS_FLAG, "agent_toolkit_restart_dismissed");
});

test("arm shows, dismiss hides, arming again shows", () => {
  const s = fake();
  assert.equal(R.bannerState(s).show, false);
  R.requireRestart(s);
  assert.equal(R.bannerState(s).show, true);
  R.dismiss(s);
  assert.equal(R.bannerState(s).show, false);
  R.requireRestart(s);
  assert.equal(R.bannerState(s).show, true);
});

test("the legacy reload key alone shows nothing; boot cleanup removes it", () => {
  const s = fake({ agent_toolkit_needs_restart: "1" });
  assert.equal(R.bannerState(s).show, false);
  R.cleanupLegacy(s);
  assert.equal("agent_toolkit_needs_restart" in s.m, false);
});

test("no storage does not throw", () => {
  assert.equal(R.bannerState(null).show, false);
  R.requireRestart(null);
  R.dismiss(null);
  R.cleanupLegacy(null);
});
