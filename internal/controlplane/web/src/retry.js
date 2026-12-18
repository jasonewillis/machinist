import { jobState } from "./jobs.js";

export function retryHref(id) {
  return `#/new?retry=${encodeURIComponent(id)}`;
}

// Only bounded identifiers, not the original request, model output or logs,
// enter an investigation draft. Step names outside the safe alphabet are omitted.
function recoveryLabel(value, fallback) {
  return typeof value === "string" && /^[a-zA-Z0-9_./-]{1,140}$/.test(value) ? value : fallback;
}
export function retryPrefill(detail, { repositories = [] } = {}) {
  const ticket = detail?.ticket;
  if (!ticket?.id) return null;
  const recovery = detail.recovery;
  if (jobState(ticket, false) !== "failed" || recovery?.action !== "investigate" || ticket.pr_number) {
    return { id: ticket.id, blocked: true };
  }
  const repo = repositories.includes(ticket.repo) ? ticket.repo : "";
  if (!repo) return { id: ticket.id, blocked: true };
  const job = recoveryLabel(ticket.id, "unknown job");
  const run = recoveryLabel(recovery.run_id, "unknown run");
  const step = recoveryLabel(recovery.step, "unknown step");
  const status = recoveryLabel(recovery.status, "unknown status");
  const failedRun = recovery.run_id && Array.isArray(detail.runs)
    ? detail.runs.find(item => item?.id === recovery.run_id)
    : null;
  const preservedRun = recoveryLabel(recovery.preserved_checkpoint_run_id, "");
  const checkpoint = preservedRun ? `prior checkpoint kept on run ${preservedRun} for inspection only; do not replay it`
    : failedRun?.checkpoint === true ? "recorded; contents and refs unverified"
    : failedRun?.checkpoint === false ? "not available on the recorded run"
    : "unknown";
  const base = recoveryLabel(ticket.base_branch, "not recorded");
  const firstCheck = status === "timed_out"
    ? "Check whether the timed-out step ever progressed and whether the runner or an external wait stopped it. A timeout alone is not a root cause."
    : "Find the first evidenced blocker. Distinguish a code failure from a policy, permission, approval, or environment hold.";
  return {
    id: ticket.id, repo, investigation: true,
    prompt: [
      `Investigate failed job ${job} in ${recoveryLabel(repo, "the selected repository")} before proposing a retry.`,
      `Recorded evidence: run ${run}; stopped at ${step}; run status ${status}. The root cause is not verified.`,
      `Recorded base branch: ${base}. Checkpoint: ${checkpoint}.`,
      "First check whether the work already shipped or has an existing PR. If neither, inspect the original job's evidence. Preserve any usable work and compare saved refs with current refs before proposing reuse.",
      firstCheck,
      "Recommend one outcome: CONTINUE EXISTING PR (give the PR and its blocker); READY TO CLOSE (show what shipped or superseded this job, and name any remainder); PROPOSE FIX (give the smallest change and the verification test); or NEEDS DECISION (name the missing evidence or approval). Cite the evidence for your choice.",
      "Investigation only: do not edit, close, publish, merge, deploy, use paid calls or restart the previous job.",
    ].join("\n\n"),
  };
}
