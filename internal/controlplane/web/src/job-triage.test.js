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
