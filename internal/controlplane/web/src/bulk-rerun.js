import { jobState, resumableStep } from "./jobs.js";
import { SignedOutError } from "./api.js";

// Jobs in these states are still working or waiting on a gate, so they cannot
// be started again from the list.
export function canSelectJob(ticket, running = false) {
  const state = jobState(ticket, running);
  return !["running", "queued", "waiting"].includes(state);
}

// bulkRerun starts each selected job again, one at a time, and reports what
// happened to each. mode "full" runs the pipeline from its first step. mode
// "resume" retries from the failed step and skips any job that has no saved
// workspace, so a full re-run is never started by accident.
export async function bulkRerun(ids, mode, { api, onProgress } = {}) {
  const results = [];
  for (const id of ids) {
    const path = `/api/v1/tickets/${encodeURIComponent(id)}`;
    let result;
    try {
      let step = "";
      if (mode === "resume") {
        const detail = await api(path);
        step = resumableStep(jobState(detail.ticket), (detail.runs || []).at(-1), detail.steps || []);
        if (!step) {
          result = { id, status: "skipped", message: "No saved workspace to resume from. Use Run again for this one." };
        }
      }
      if (!result) {
        await api(`${path}/rerun`, step ? { method: "POST", body: { from_step: step } } : { method: "POST" });
        result = { id, status: "started", step };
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
