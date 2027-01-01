// Report only. Inputs come from an operator's verified snapshot, not raw logs
// or PR comment text. No calls, writes, retries, review approvals, or merges.
export function classifyJob(job) {
  const pr = job.pr;
  const check = job.check;
  const evidence = (state, reason, fields = {}) => ({
    sample: job.sample, state, reason, executable: false, ...fields,
  });
  if (pr?.state === "MERGED" && Number.isInteger(pr.number)) {
    return evidence("verify_merged", "Verify the merged result. Track any remainder separately.", { pr: pr.number });
  }
  if (pr?.state === "OPEN" && Number.isInteger(pr.number)) {
    if (/^[0-9a-f]{40}$/i.test(pr.head ?? "") && pr.head === check?.head
        && check.status === "FAILURE" && check.reason === "SPEC_PROPOSED") {
      return evidence("reconcile_spec", "The exact PR head failed its spec approval check. Reconcile the approval, don't rebuild.", {pr: pr.number});
    }
    if (job.manual_review === true) {
      return evidence("human_review", "A person must resolve the review gate; green checks don't confer approval.", {pr: pr.number});
    }
    return evidence("open_pr", "Continue on the existing PR; don't create another job.", {pr: pr.number});
  }
  if (job.diagnostic_only === true) {
    return evidence("investigate_probe", "Inspect the preflight or stop-check result; don't relaunch it as product work.");
  }
  if (job.failure_type === "TIMEOUT") {
    return evidence("diagnose_timeout", job.checkpoint_bytes > 0
      ? "Preserve the patch and diagnose the timeout; a patch alone is not a verified resume."
      : "Diagnose the timeout; no saved patch was verified for this run.");
  }
  return evidence("inspect", "The snapshot doesn't establish a safe next action.");
}

export function triageJobs(jobs) {
  if (!Array.isArray(jobs)) throw new TypeError("Expected an array of verified job snapshots");
  return jobs.map(classifyJob);
}

// Preview only. Review and hold evidence must be normalized from verified
// records by the caller. Free-form PR text and green CI do not authorize work.
export function triageReviewQueue(pr) {
  const result = state => ({ pr: pr.number, state, executable: false });
  if (pr.state === "MERGED") return result("verify_merged");
  if (pr.state !== "OPEN" || pr.draft !== false) return result("inspect_pr");
  if (pr.ownerHold === true || pr.reviewCapReached === true) return result("owner_decision");
  if (pr.dependencyBlocked === true) return result("wait_dependency");
  if (pr.ownerHold !== false || pr.reviewCapReached !== false || pr.dependencyBlocked !== false) {
    return result("verify_evidence");
  }
  if (pr.conflicting === true) return result("builder_conflict");
  const headMatches = /^[a-f0-9]{40}$/.test(pr.head ?? "") && pr.review?.head === pr.head;
  if (headMatches && pr.review.result === "NOT READY") {
    return result("builder_fix");
  }
  if (pr.approvedWorkPending === true) return result("builder_follow_up");
  // A candidate is only a suggestion in a supplied snapshot. Require the
  // approved commit and passing checks for the same head/base observation.
  const checks = pr.requiredChecks;
  if (pr.conflicting === false && pr.lowRisk === true && pr.policyAllowsAutoMerge === true &&
      headMatches && pr.review.result === "READY" && /^[a-f0-9]{40}$/.test(pr.base ?? "") &&
      checks?.head === pr.head && checks?.base === pr.base && checks.result === "PASS" &&
      checks.allRan === true) return result("merge_candidate");
  return result("verify_evidence");
}


// Exceptions are not a second queue. Partition the same preview rows once,
// keeping unresolved evidence separate from an actual owner decision.
export const reviewBuckets = [
  { key: "decision", label: "Needs your decision" },
  { key: "factory", label: "Factory can handle next" },
  { key: "waiting", label: "Waiting or already shipped" },
  { key: "unverified", label: "Evidence to verify" },
];

export function reviewBucket(state) {
  switch (state) {
    case "owner_decision": return "decision";
    case "builder_conflict":
    case "builder_fix":
    case "builder_follow_up":
    case "merge_candidate": return "factory";
    case "wait_dependency":
    case "verify_merged": return "waiting";
    default: return "unverified";
  }
}
