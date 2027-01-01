import assert from "node:assert/strict";
import test from "node:test";
import { retryHref, retryPrefill } from "./retry.js";
import { redirectFor, routeFromHash } from "./routes.js";

const detail = {
  ticket: { id: "t_9", state: "failed", repo: "example/app", base_branch: "develop", pipeline: "ship", harness: "codex", model: "gpt-5", vars: { ticket: "42" } },
  entries: [
    { kind: "request", body: "Add a button" },
    { kind: "message", body: "step test: tests failed" },
  ],
  runs: [{ failed_step: "test" }],
};

test("an uncertain failure gets an investigation draft with bounded metadata, not the original request or logs", () => {
  const filled = retryPrefill({ ...detail, recovery: { action: "investigate", run_id: "run_a", status: "timed_out", step: "review" } }, { repositories: ["example/app"] });
  assert.equal(filled.repo, "example/app");
  assert.equal(filled.investigation, true);
  assert.equal(filled.pipeline, undefined);
  assert.match(filled.prompt, /run run_a; stopped at review; run status timed_out/);
  assert.match(filled.prompt, /root cause is not verified/);
  assert.match(filled.prompt, /do not edit, close, publish, merge, deploy/);
  assert.doesNotMatch(filled.prompt, /Add a button|tests failed|gpt-5/);
});
test("the fresh draft is not a bypass for linked PRs, holds, safe resumes or unknown policy", () => {
  for (const action of ["open_pr", "hold", "resume", undefined]) {
    assert.deepEqual(retryPrefill({ ...detail, recovery: { action } }, { repositories: ["example/app"] }), { id: "t_9", blocked: true });
  }
  assert.deepEqual(retryPrefill({ ...detail, ticket: { ...detail.ticket, pr_number: 42 }, recovery: { action: "investigate" } }, { repositories: ["example/app"] }), { id: "t_9", blocked: true });
  assert.deepEqual(retryPrefill({ ...detail, recovery: { action: "investigate" } }, { repositories: [] }), { id: "t_9", blocked: true });
  assert.equal(retryPrefill(null), null);
});
test("#/new?retry=<id> is a route and survives encoding", () => {
  assert.equal(retryHref("t_1"), "#/new?retry=t_1");
  assert.deepEqual(routeFromHash(retryHref("t a/b")), { view: "new", jobID: "", retryID: "t a/b" });
  assert.deepEqual(routeFromHash("#/new?retry="), { view: "new", jobID: "" });
  assert.deepEqual(routeFromHash("#/new"), { view: "new", jobID: "" });
  assert.equal(redirectFor("#/new?retry=t_1", "viewer"), "#/jobs");
  assert.equal(redirectFor("#/new?retry=t_1", "admin"), "");
});

test("drafts a close-or-fix decision from the exact run, without copying untrusted content", () => {
  const repositories = ["example/app"];
  const request = {
    ...detail,
    ticket: { ...detail.ticket, base_branch: "build/next" },
    recovery: { action: "investigate", run_id: "run_a", status: "timed_out", step: "review", reason: "DO_NOT_COPY_FOREIGN_TEXT" },
    runs: [{ id: "run_a", checkpoint: true }, { id: "run_b", checkpoint: false }],
  };
  const draft = retryPrefill(request, { repositories }).prompt;
  assert.equal(retryPrefill(request, { repositories }).prompt, draft);
  assert.match(draft, /build\/next\. Checkpoint: recorded; contents and refs unverified/);
  assert.match(draft, /A timeout alone is not a root cause/);
  assert.match(draft, /CONTINUE EXISTING PR.*READY TO CLOSE.*PROPOSE FIX.*NEEDS DECISION/);
  assert.doesNotMatch(draft, /DO_NOT_COPY_FOREIGN_TEXT/);
  request.recovery.run_id = "run_missing";
  assert.match(retryPrefill(request, { repositories }).prompt, /Checkpoint: unknown/);
});

test("a failed assisted attempt points to the prior checkpoint as evidence only", () => {
  const { prompt } = retryPrefill({
    ...detail,
    recovery: { action: "investigate", run_id: "run_attempt", status: "failed", step: "checkout", preserved_checkpoint_run_id: "run_source" },
    runs: [{ id: "run_attempt", checkpoint: false }, { id: "run_source", checkpoint: true }],
  }, { repositories: ["example/app"] });
  assert.match(prompt, /run run_attempt; stopped at checkout/);
  assert.match(prompt, /prior checkpoint kept on run run_source for inspection only; do not replay it/);
});
