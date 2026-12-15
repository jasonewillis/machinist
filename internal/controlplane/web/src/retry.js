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
  return {
    id: ticket.id, repo, investigation: true,
    prompt: [
      `Investigate failed job ${job} in ${recoveryLabel(repo, "the selected repository")} before proposing a retry.`,
      `Recorded evidence: run ${run}; stopped at ${step}; run status ${status}. The root cause is not verified.`,
      "Read the original job's evidence and the earliest relevant checkpoint. Compare its base and head against current refs; check for an existing PR or a policy, permission or approval hold. Preserve any usable work. Do not replay unverified work.",
      "Return the smallest next action, the evidence that supports it, and the test that would show it worked. If the evidence is insufficient, stop with notes. For ambiguous or repeated failures, flag whether an independent second opinion is warranted.",
      "Investigation only: do not edit, publish, merge, deploy, use paid calls or restart the previous job.",
    ].join("\n\n"),
  };
}
