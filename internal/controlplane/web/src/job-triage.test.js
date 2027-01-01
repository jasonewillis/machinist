import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { classifyJob, triageJobs } from "./job-triage.js";

test("classifies 18 anonymized queue cases without authorizing actions", () => {
  const fixtures = JSON.parse(readFileSync(new URL("../../../../examples/job-triage/fixture.json", import.meta.url)));
  const results = triageJobs(fixtures);
  assert.equal(results.length, 18);
  assert.deepEqual(results.map(x => x.state), fixtures.map(x => x.expected));
  assert.ok(results.every(x => x.executable === false));
});
test("does not treat stale or short-SHA approval evidence as current", () => {
  for (const [head, checkHead] of [["a".repeat(40), "b".repeat(40)], ["a123456", "a123456"]]) {
    const job = {pr:{number:2,state:"OPEN",head},check:{head:checkHead,status:"FAILURE",reason:"SPEC_PROPOSED"}};
    assert.equal(classifyJob(job).state, "open_pr");
  }
});
test("never infers retry from saved work or auto-approval from green CI", () => {
  assert.equal(classifyJob({failure_type:"TIMEOUT", checkpoint_bytes:900}).state, "diagnose_timeout");
  assert.equal(classifyJob({pr:{number:2,state:"OPEN",checks:"SUCCESS"},manual_review:true}).state, "human_review");
});

test("review queue only routes a current blocker after policy holds are ruled out", async () => {
  const { triageReviewQueue } = await import("./job-triage.js");
  const head = "a".repeat(40);
  const pr = { number: 1, state: "OPEN", draft: false, head, ownerHold: false, reviewCapReached: false, dependencyBlocked: false };
  const review = { head, result: "NOT READY" };
  assert.deepEqual(triageReviewQueue({ ...pr, review }), { pr: 1, state: "builder_fix", executable: false });
  assert.equal(triageReviewQueue({ ...pr, review: { ...review, head: "b".repeat(40) } }).state, "verify_evidence");
  assert.equal(triageReviewQueue({ ...pr, ownerHold: true, review }).state, "owner_decision");
  assert.equal(triageReviewQueue({ ...pr, reviewCapReached: true, review }).state, "owner_decision");
  assert.equal(triageReviewQueue({ ...pr, dependencyBlocked: true, review }).state, "wait_dependency");
  assert.equal(triageReviewQueue({ ...pr, ownerHold: undefined, review }).state, "verify_evidence");
  assert.equal(triageReviewQueue({ ...pr, checks: "SUCCESS" }).state, "verify_evidence");
  assert.equal(triageReviewQueue({ ...pr, approvedWorkPending: true }).state, "builder_follow_up");
});

test("exceptions preview fails closed across head, base, checks, holds, and conflict evidence", async () => {
  const { triageReviewQueue, reviewBucket } = await import("./job-triage.js");
  const head = "a".repeat(40), base = "b".repeat(40);
  const row = {
    number: 1, state: "OPEN", draft: false, head, base, lowRisk: true,
    ownerHold: false, reviewCapReached: false, dependencyBlocked: false,
    conflicting: false, policyAllowsAutoMerge: true, review: { head, result: "READY" },
    requiredChecks: { head, base, result: "PASS", allRan: true },
  };
  const results = [
    [row, "merge_candidate", "factory"],
    [{ ...row, ownerHold: true, conflicting: true }, "owner_decision", "decision"],
    [{ ...row, dependencyBlocked: true, conflicting: true }, "wait_dependency", "waiting"],
    [{ ...row, conflicting: true }, "builder_conflict", "factory"],
    [{ ...row, conflicting: undefined }, "verify_evidence", "unverified"],
    [{ ...row, base: "c".repeat(40) }, "verify_evidence", "unverified"],
    [{ ...row, review: { head: "d".repeat(40), result: "READY" } }, "verify_evidence", "unverified"],
    [{ ...row, requiredChecks: { ...row.requiredChecks, allRan: false } }, "verify_evidence", "unverified"],
    [{ ...row, requiredChecks: { ...row.requiredChecks, result: "SKIPPED" } }, "verify_evidence", "unverified"],
    [{ ...row, lowRisk: undefined }, "verify_evidence", "unverified"],
    [{ ...row, policyAllowsAutoMerge: false }, "verify_evidence", "unverified"],
    [{ ...row, state: "MERGED" }, "verify_merged", "waiting"],
  ];
  for (const [input, state, bucket] of results) {
    const result = triageReviewQueue(input);
    assert.equal(result.state, state);
    assert.equal(reviewBucket(result.state), bucket);
    assert.equal(result.executable, false);
  }
});
