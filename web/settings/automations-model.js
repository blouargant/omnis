// Automations model: pure helpers for the Automations section. No DOM.
// window.OmnisSettings.automationsModel + module.exports.
(function () {
  "use strict";

  const arr = (v) => (Array.isArray(v) ? v : []);
  const isObj = (v) => !!v && typeof v === "object" && !Array.isArray(v);

  function eventSubs() {
    if (typeof module !== "undefined" && module.exports) return require("../event-subs.js");
    return window;
  }

  // Go's zero time ("0001-01-01T00:00:00Z") or an empty value is "no time".
  function toDate(iso) {
    if (!iso) return null;
    const d = new Date(iso);
    if (isNaN(d.getTime()) || d.getUTCFullYear() <= 1) return null;
    return d;
  }

  const pad = (n) => String(n).padStart(2, "0");

  // relativeTime: "in 5 min", "2 h ago", "tomorrow 09:00". `now` and
  // opts.locale are injectable for tests.
  function relativeTime(iso, now, opts) {
    const d = toDate(iso);
    if (!d) return "";
    const n = now instanceof Date ? now : now != null ? new Date(now) : new Date();
    const locale = (opts && opts.locale) ||
      (typeof window !== "undefined" && window.I18N && window.I18N.locale) || "en";
    const rtf = new Intl.RelativeTimeFormat(locale, { numeric: "auto", style: "short" });
    const diffMs = d.getTime() - n.getTime();
    const abs = Math.abs(diffMs);
    const min = 60000, hour = 3600000, day = 86400000;
    if (abs < min) return rtf.format(Math.round(diffMs / 1000), "second");
    if (abs < hour) return rtf.format(Math.round(diffMs / min), "minute");
    if (abs < day) return rtf.format(Math.round(diffMs / hour), "hour");
    // Calendar-day distance; tomorrow/yesterday carry the clock time.
    const startOf = (x) => new Date(x.getFullYear(), x.getMonth(), x.getDate()).getTime();
    const days = Math.round((startOf(d) - startOf(n)) / day);
    if (Math.abs(days) === 1) {
      return rtf.format(days, "day") + " " + pad(d.getHours()) + ":" + pad(d.getMinutes());
    }
    return rtf.format(days, "day");
  }

  const firstLine = (s) => String(s || "").split("\n")[0].trim().slice(0, 80);

  // History is appended oldest → newest; pick the newest by time.
  function newestRun(job) {
    let best = null, bestT = -Infinity;
    for (const r of arr(job.history)) {
      if (!isObj(r)) continue;
      const t = toDate(r.at);
      const v = t ? t.getTime() : -Infinity;
      if (best === null || v >= bestT) { best = r; bestT = v; }
    }
    return best;
  }

  function jobItem(job, kind, now) {
    const next = relativeTime(job.next_run, now);
    const max = Number(job.max_runs) || 0;
    const parts = [job.spec || ""];
    if (kind === "loop" && job.session_id) parts.push("session " + job.session_id);
    let meta = parts.filter(Boolean).join(" · ");
    if (next) meta += (meta ? " · " : "") + "next " + next;
    if (max > 0) meta += " · " + (job.runs || 0) + "/" + max + " runs";
    const last = newestRun(job);
    const failed = !!last && last.status === "error";
    const item = {
      id: kind + ":" + job.id, kind, name: firstLine(job.prompt), meta,
      state: failed ? "attention" : job.enabled ? "active" : "inactive",
      runs: job.runs || 0, maxRuns: max,
    };
    if (failed) item.reason = "lastRunFailed";
    if (toDate(job.last_run)) item.lastRun = job.last_run;
    if (toDate(job.next_run)) item.nextRun = job.next_run;
    if (job.squad) item.squad = job.squad;
    if (job.session_id) item.target = job.session_id;
    return item;
  }

  const jobsOf = (jobs, kind) =>
    arr(jobs).filter((j) => isObj(j) && j.id && j.kind === kind);

  function scheduleItems(jobs, now) {
    return jobsOf(jobs, "schedule").map((j) => jobItem(j, "schedule", now));
  }
  function loopItems(jobs, now) {
    return jobsOf(jobs, "loop").map((j) => jobItem(j, "loop", now));
  }

  const ATTENTION = { needs_sign_in: 1, needs_input: 1, error: 1, expired: 1 };

  function subscriptionItems(subs, now) {
    const es = eventSubs();
    return arr(subs).filter((s) => isObj(s) && s.id).map((s) => {
      let meta = es.subscriptionSummary(s);
      const last = relativeTime(s.last_event_at, now);
      if (last) meta += " · last event " + last;
      const item = {
        id: "event:" + s.id, kind: "event", subKind: s.kind === "chat" ? "chat" : "standing",
        name: s.server + " · " + s.event, meta,
        state: ATTENTION[s.status] ? "attention"
          : s.paused || s.status === "paused" || s.status === "unsupported" ? "inactive" : "active",
      };
      if (item.state === "attention") { item.reason = s.status; item.error = s.last_error || ""; }
      return item;
    });
  }

  // A fresh-session schedule's result sessions may be deleted with it; a fixed
  // target (and a loop's bound session) is the user's and never is.
  function deleteChoices(job) {
    const j = job || {};
    const can = j.kind === "schedule" && !j.session_id &&
      arr(j.history).some((r) => isObj(r) && r.session_id);
    return { canDeleteRuns: !!can };
  }

  const TAB = { schedule: "schedules", loop: "loops", event: "events" };

  // labels: translated tab names {schedules, loops, events}.
  function automationsSearchEntries(items, labels) {
    const l = labels || {};
    return arr(items).map((it) => ({
      label: it.name,
      path: [l[TAB[it.kind]] || "", it.name].filter(Boolean),
      keywords: [it.meta].filter(Boolean),
      route: { section: "automations", item: it.id },
    }));
  }

  const api = { scheduleItems, loopItems, subscriptionItems, deleteChoices,
    relativeTime, automationsSearchEntries };
  if (typeof module !== "undefined" && module.exports) {
    module.exports = api;
    return;
  }
  (window.OmnisSettings = window.OmnisSettings || {}).automationsModel = api;
})();
