import { jobState } from "./jobs.js";
import { SignedOutError } from "./api.js";

export function restartBlockedByGate(ticket) {
  return ["denied", "timed_out"].includes(ticket?.gate?.decision);
}

// Linked work is resolved on its pull request, not through an ordinary rerun.
export function restartBlockedByLinkedPR(ticket) {
  return ticket?.pr_state === "merged" || Boolean(ticket?.merged_at) || ticket?.pr_number > 0;
}

// Active, failed, linked, and gate-held jobs cannot be started again from the list.
export function canSelectJob(ticket, running = false) {
  const state = jobState(ticket, running);
  return !["running", "queued", "waiting", "failed", "source_closed"].includes(state) && !restartBlockedByGate(ticket) && !restartBlockedByLinkedPR(ticket);
}

// Bulk starts nonfailed jobs only, after rechecking current state.
export async function bulkRerun(ids, mode, { api, onProgress } = {}) {
  const results = [];
  for (const id of ids) {
    const path = `/api/v1/tickets/${encodeURIComponent(id)}`;
    let result;
    try {
      const detail = await api(path);
      if (!detail?.ticket || !canSelectJob(detail.ticket)) {
        result = { id, status: "skipped", message: "Job is missing, active, failed, linked to a PR, or held at a gate; review it individually." };
      } else if (mode !== "full") {
        result = { id, status: "skipped", message: "Bulk resume is unavailable; review recovery individually." };
      } else {
        await api(`${path}/rerun`, { method: "POST", body: { bulk: true } });
        result = { id, status: "started", step: "" };
      }
    } catch (failure) {
      if (failure instanceof SignedOutError) throw failure;
      result = { id, status: "error", message: failure.message };
    }
    results.push(result);
    onProgress?.(results.length, ids.length, result);
  }
  return results;
}

// nextSelection returns the selection after a click on one job. A plain click
// flips that job. A shift-click flips every job between the last one clicked
// (the anchor) and this one, in the order they are shown, to match what this
// click does to its own box. With no usable anchor it behaves like a plain click.
export function nextSelection(current, id, { anchor = null, shift = false, order = [] } = {}) {
  const next = new Set(current);
  const turnOn = !current.has(id);
  const from = order.indexOf(anchor);
  const to = order.indexOf(id);
  if (shift && anchor !== null && anchor !== id && from >= 0 && to >= 0) {
    const [low, high] = from < to ? [from, to] : [to, from];
    for (const jobID of order.slice(low, high + 1)) {
      if (turnOn) next.add(jobID); else next.delete(jobID);
    }
  } else if (turnOn) next.add(id); else next.delete(id);
  return next;
}
