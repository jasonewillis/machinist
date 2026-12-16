import test from "node:test";
import assert from "node:assert/strict";
import { bulkRerun, canSelectJob, nextSelection } from "./bulk-rerun.js";
import { SignedOutError } from "./api.js";

const failedDetail = (checkpoint, failedStep = "implement") => ({
  ticket: { id: "t", state: "failed" },
  steps: ["checkout", "spec", "implement", "review"],
  runs: [{ checkpoint, failed_step: failedStep, stages: [] }],
});

function fakeApi(details, calls) {
  return async (path, options = {}) => {
    calls.push({ path, options });
    if (path.endsWith("/rerun")) {
      if (details.__reject?.includes(path)) throw new Error("job is still working");
      return {};
    }
    return details[path.split("/").pop()];
  };
}

const doneDetail = { ticket: { id: "t", state: "done" } };
test("bulk rerun sends the guarded request for a nonfailed job only", async () => {
  const calls = [];
  const results = await bulkRerun(["a", "b", "c"], "full", { api: fakeApi({ a: doneDetail, b: failedDetail(true) }, calls) });
  assert.deepEqual(results.map(r => r.status), ["started", "skipped", "skipped"]);
  assert.deepEqual(calls.filter(c => c.path.endsWith("/rerun")), [
    { path: "/api/v1/tickets/a/rerun", options: { method: "POST", body: { bulk: true } } },
  ]);
});
test("there is no bulk resume, with or without a saved checkpoint", async () => {
  const calls = [];
  const results = await bulkRerun(["a", "b", "c"], "resume", { api: fakeApi({ a: failedDetail(true), b: failedDetail(false), c: doneDetail }, calls) });
  assert.deepEqual(results.map(r => r.status), ["skipped", "skipped", "skipped"]);
  assert.ok(calls.every(c => c.options.method !== "POST"));
});
test("one job failing does not stop the others, and each result is reported", async () => {
  const calls = [];
  const api = fakeApi({ a: doneDetail, b: doneDetail, __reject: ["/api/v1/tickets/a/rerun"] }, calls);
  const progress = [];
  const results = await bulkRerun(["a", "b"], "full", { api, onProgress: (n, total) => progress.push([n, total]) });
  assert.deepEqual(results.map(r => r.status), ["error", "started"]);
  assert.deepEqual(progress, [[1, 2], [2, 2]]);
});
test("being signed out stops the whole batch", async () => {
  const api = async () => { throw new SignedOutError(); };
  await assert.rejects(() => bulkRerun(["a", "b"], "full", { api }), SignedOutError);
});

test("running, queued and waiting jobs cannot be selected", () => {
  assert.equal(canSelectJob({ state: "failed" }), false);
  assert.equal(canSelectJob({ state: "done" }), true);
  assert.equal(canSelectJob({ state: "pr_ready", pr_number: 42, pr_state: "open" }), false);
  assert.equal(canSelectJob({ state: "done", pr_number: 42, pr_state: "merged" }), false);
  assert.equal(canSelectJob({ state: "working" }, true), false);
  assert.equal(canSelectJob({ state: "working" }, false), false);
  assert.equal(canSelectJob({ state: "waiting" }), false);
});

test("denied or expired approval gates are not selectable or sent to bulk rerun", async () => {
  const byDecision = decision => ({ ticket: { id: decision, state: "cancelled", gate: { decision } } });
  const ids = ["denied", "timed_out", "manual_cancel"];
  const details = { denied: byDecision("denied"), timed_out: byDecision("timed_out"), manual_cancel: { ticket: { state: "cancelled" } } };
  assert.deepEqual(ids.map(id => canSelectJob(details[id].ticket)), [false, false, true]);
  const calls = [];
  const results = await bulkRerun(ids, "full", { api: fakeApi(details, calls) });
  assert.deepEqual(results.map(r => r.status), ["skipped", "skipped", "started"]);
  assert.deepEqual(calls.filter(c => c.options.method === "POST").map(c => c.path), ["/api/v1/tickets/manual_cancel/rerun"]);
});

import { readFileSync } from "node:fs";
test("the checkbox column sits above the stretched row link so clicking a box selects instead of opening the job", () => {
  const css = readFileSync(new URL("./styles.css", import.meta.url), "utf8");
  assert.match(css, /\.jobs \.job-title a::after\s*\{[^}]*position:\s*absolute/);
  assert.match(css, /\.jobs \.job-select\s*\{[^}]*position:\s*relative;[^}]*z-index:\s*2/);
});

test("shift-click selects every job between the last click and this one, in either direction", () => {
  const order = ["a", "b", "c", "d", "e"];
  const first = nextSelection(new Set(), "b", { order });
  assert.deepEqual([...first], ["b"]);
  assert.deepEqual([...nextSelection(first, "e", { anchor: "b", shift: true, order })].sort(), ["b", "c", "d", "e"]);
  assert.deepEqual([...nextSelection(new Set(["d"]), "a", { anchor: "d", shift: true, order })].sort(), ["a", "b", "c", "d"]);
});

test("shift-click on a ticked job unticks the range, and without a usable anchor it acts like a plain click", () => {
  const order = ["a", "b", "c", "d"];
  const all = new Set(order);
  assert.deepEqual([...nextSelection(all, "d", { anchor: "a", shift: true, order })], []);
  assert.deepEqual([...nextSelection(new Set(), "c", { anchor: "zzz", shift: true, order })], ["c"]);
  assert.deepEqual([...nextSelection(new Set(), "c", { anchor: null, shift: true, order })], ["c"]);
});

test("several quick filters can be on at once", async () => {
  const { toggleQuick, quickKeys, matchesQuick, ticketsPath } = await import("./jobs.js");
  assert.equal(toggleQuick("", "failed"), "failed");
  assert.equal(toggleQuick("failed", "running"), "failed,running");
  assert.equal(toggleQuick("failed,running", "failed"), "running");
  assert.deepEqual(quickKeys("failed,running"), ["failed", "running"]);
  const failed = { id: "a", state: "failed" };
  const done = { id: "b", state: "done" };
  const cancelled = { id: "c", state: "cancelled" };
  assert.equal(matchesQuick(failed, false, "failed,done"), true);
  assert.equal(matchesQuick(done, false, "failed,done"), true);
  assert.equal(matchesQuick(cancelled, false, "failed,done"), false);
  assert.match(ticketsPath({ view: "list", quick: "failed,needs_person" }), /state=failed%2Cpr_ready%2Cwaiting/);
});
