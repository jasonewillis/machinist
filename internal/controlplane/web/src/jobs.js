import { classifyJob } from "./job-triage.js";

// The UI speaks in job states, distinguishing waiting gates and pr_ready ("Needs you" or "Waiting for CI") from green Done.
export const stateLabels = {
  queued: "Queued",
  running: "Running",
  waiting: "Waiting",
  waiting_for_ci: "Waiting for CI",
  needs_you: "Needs you",
  done: "Done",
  failed: "Failed",
  source_closed: "Closed source",
  cancelled: "Cancelled",
};

// isWaitingForCI reports whether a pr_ready ticket is waiting on CI checks to
// auto-merge rather than held for human review. A JSON-encoded ship.Watch with
// an empty or absent hold means Machinist will merge once checks pass.
function shippingWatch(ticket) {
  if (ticket?.state !== "pr_ready" || typeof ticket.shipping !== "string" || !ticket.shipping) return null;
  try {
    const parsed = JSON.parse(ticket.shipping);
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed) ||
        (parsed.hold !== undefined && typeof parsed.hold !== "string")) return null;
    return parsed;
  } catch {
    return null;
  }
}

export function isWaitingForCI(ticket) {
  const watch = shippingWatch(ticket);
  return Boolean(watch && !watch.hold && typeof watch.since === "string" &&
    /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{1,9})?(?:Z|[+-]\d{2}:\d{2})$/.test(watch.since) &&
    Number.isFinite(Date.parse(watch.since)) &&
    !["closed", "merged"].includes(ticket.pr_state));
}

// jobState maps a ticket to its UI state. A working job is running once a
// runner holds it, and queued until then. A waiting job is paused at a human
// approval gate. A pr_ready job waiting on CI checks to auto-merge shows as
// waiting_for_ci; one waiting on a person shows as needs_you rather than green done.
export function jobState(ticket, running = false) {
  if (ticket?.state === "failed" && ["completed", "not_planned"].includes(ticket.source_closure_reason)
      && ticket.source_closed_at && Number.isFinite(Date.parse(ticket.source_closed_at))) return "source_closed";
  switch (ticket?.state) {
    case "working": return running ? "running" : "queued";
    case "waiting": return "waiting";
    case "pr_ready": return isWaitingForCI(ticket) ? "waiting_for_ci" : "needs_you";
    case "done": return "done";
    case "cancelled": return "cancelled";
    default: return "failed";
  }
}

export function isFinished(state) {
  return ["needs_you", "done", "failed", "source_closed", "cancelled"].includes(state);
}

const prStateLabels = { open: "Open", merged: "Merged", closed: "Closed" };

// prState is what Machinist last read about the job's pull request on GitHub:
// Open, Merged or Closed. A job from before Machinist tracked it says nothing.
export function prState(ticket) {
  return ticket?.pr_number ? prStateLabels[ticket.pr_state] || "" : "";
}

// prSummary is the pull request's number and state, such as "#12 · Merged".
export function prSummary(ticket) {
  if (!ticket?.pr_number) return "";
  const state = prState(ticket);
  return state ? `#${ticket.pr_number} · ${state}` : `#${ticket.pr_number}`;
}

// noPullRequest is what a job without a pull request shows in its place. One
// still going may open one yet; one that ended never will.
export function noPullRequest(state) {
  return isFinished(state) ? "None" : "None yet";
}

export function prLink(ticket) {
  return ticket?.pr_number ? `https://github.com/${ticket.repo}/pull/${ticket.pr_number}` : "";
}

// Suggestions are navigation, not permission to retry or merge. The recorded
// PR status can be stale; the row offers a separate current evidence check.
function reviewPRLink(ticket) {
  if (!/^[a-z0-9][a-z0-9-]*\/[a-z0-9_.-]+$/i.test(ticket.repo || "") ||
      /\/\.{1,2}$/.test(ticket.repo) || !Number.isSafeInteger(ticket.pr_number) || ticket.pr_number < 1) return "";
  return prLink(ticket);
}

// Source closure is a tracker disposition, not a successful attempt or merge.
export function sourceClosureDetail(ticket) {
  const receipt = ticket?.legacy_disposition;
  if (receipt?.kind === "scope_retired") return `Original attempt failed and was retired for the wrong target (${receipt.original_base}). Admin-attested replacement #${receipt.replacement_pr} verified merged into ${receipt.replacement_base}; no shipment to the original target is asserted.`;
  if (receipt?.kind === "replaced") return `Original attempt failed; admin-attested replacement #${receipt.replacement_pr} verified merged into ${receipt.replacement_base}.`;
  return ticket?.source_closure_reason === "completed"
    ? "Attempt failed; source closed as completed. Delivery not verified."
    : "Attempt failed; source closed as not planned.";
}

export function legacyReplacementLink(ticket) {
  const receipt = ticket?.legacy_disposition;
  if (!["replaced", "scope_retired"].includes(receipt?.kind)) return "";
  return reviewPRLink({ repo: ticket.repo, pr_number: receipt.replacement_pr });
}

export function jobNextAction(ticket, running = false) {
  const state = jobState(ticket, running);
  if (state === "source_closed") return {
    label: legacyReplacementLink(ticket) ? "View replacement PR" : "View closed source",
    url: legacyReplacementLink(ticket) || sourceLink(ticket),
    detail: sourceClosureDetail(ticket),
  };
  if (state === "failed") {
    const observed = typeof ticket.pr_state === "string" ? ticket.pr_state.toUpperCase() : "";
    const plan = classifyJob({ pr: { state: observed, number: ticket.pr_number } });
    const url = prLink(ticket);
    if (url && plan.state === "verify_merged") return { label: "Check merged PR", url };
    if (url && plan.state === "open_pr") return { label: "Open existing PR", url };
    return { label: "Investigate" };
  }
  if (state === "waiting") return { label: "Decide on approval gate", detail: typeof ticket.gate?.message === "string" ? ticket.gate.message.trim() : "" };
  if (state === "waiting_for_ci") return { label: "Check CI progress", detail: "Last recorded: waiting for CI." };
  if (state === "needs_you") {
    const url = reviewPRLink(ticket);
    if (!url) return { label: "Review job", detail: "No linked PR is recorded." };
    if (ticket.pr_state === "merged") return { label: "Verify shipped change", url };
    if (ticket.pr_state === "closed") return { label: "Check why PR closed", url };
    const hold = shippingWatch(ticket)?.hold;
    if (hold === "auto-merge is off")
      return { label: "Verify PR before merging", url, detail: "Machinist recorded auto-merge as off." };
    if (hold === "the review still asks for changes")
      return { label: "Address requested changes", url, detail: "The review did not accept this change." };
    if (hold?.startsWith("the review needs a person's decision") || hold?.startsWith("merge gate requires human review"))
      return { label: "Review the hold", detail: "A human decision was recorded as required." };
    if (ticket.merge_gate_decision === "human_review")
      return { label: "Review recorded merge hold", detail: "The last merge gate required a person." };
    return { label: "Check PR blocker", url, detail: "Merge readiness isn’t verified." };
  }
  return null;
}

// The jobs a runner holds now.
export function runningTickets(runners = []) {
  return new Set(runningJobs(runners).keys());
}

// What each running job is doing, by its job ID: the step it is on, when that
// step started, and the last action its agent named.
export function runningJobs(runners = []) {
  return new Map(runners.flatMap(runner => (runner.jobs || []).map(job => [job.ticket_id, job])));
}

// The newest job first, as the run API lists them.
export function newestFirst(tickets = []) {
  return [...tickets].sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at) || (a.id < b.id ? 1 : -1));
}

// jobSortColumns are the List columns a person can sort by. Each value reads
// one job; a missing value sorts last whichever way the column runs.
const riskRank = { low: 1, medium: 2, high: 3 };
export const jobSortColumns = {
  job: ticket => (ticket?.title || ticket?.id || "").toLowerCase(),
  source: ticket => (ticket?.source || "").toLowerCase(),
  repo: ticket => (ticket?.repo || "").toLowerCase(),
  pipeline: ticket => (ticket?.pipeline || ticket?.preset || ticket?.agent || "").toLowerCase(),
  pr: ticket => (Number.isFinite(ticket?.pr_number) && ticket.pr_number > 0 ? ticket.pr_number : null),
  risk: ticket => riskRank[mergeGateRisk(ticket)?.level] ?? null,
  next: (ticket, running) => jobNextAction(ticket, running)?.label.toLowerCase() ?? null,
  status: ticket => ticket?.state || "",
  updated: ticket => {
    const at = Date.parse(ticket?.updated_at);
    return Number.isFinite(at) ? at : null;
  },
};

const statusOrder = ["failed", "needs_you", "waiting", "waiting_for_ci", "running", "queued", "done", "source_closed", "cancelled"];

export function sortJobs(tickets = [], column = "", direction = "asc") {
  return sortJobsByColumns(tickets, [{ column, direction }]);
}

// Sort the visible page in priority order. Missing values always go last.
export function sortJobsByColumns(tickets = [], order = [], running = new Set()) {
  const rules = order.filter(({ column }) => Object.hasOwn(jobSortColumns, column))
    .map(({ column, direction }) => ({
      read: column === "status" ? ticket => {
        const index = statusOrder.indexOf(jobState(ticket, running.has(ticket.id)));
        return index < 0 ? null : index;
      } : ticket => jobSortColumns[column](ticket, running.has(ticket.id)),
      sign: direction === "desc" ? -1 : 1,
    }));
  return newestFirst(tickets).sort((a, b) => {
    for (const { read, sign } of rules) {
      const x = read(a);
      const y = read(b);
      const emptyX = x === null || x === "";
      const emptyY = y === null || y === "";
      if (emptyX !== emptyY) return emptyX ? 1 : -1;
      if (!emptyX && x !== y) return x < y ? -sign : sign;
    }
    return 0;
  });
}

export function toggleJobSort(order, column, append = false) {
  const first = ["updated", "risk"].includes(column) ? "desc" : "asc";
  const second = first === "asc" ? "desc" : "asc";
  const prior = append || order.length === 1 ? order.find(entry => entry.column === column) : undefined;
  const direction = !prior ? first : prior.direction === first ? second : null;
  if (!append) return direction ? [{ column, direction }] : [];
  if (!prior) return [...order, { column, direction }];
  return direction ? order.map(entry => entry === prior ? { column, direction } : entry)
    : order.filter(entry => entry !== prior);
}

export function formatDuration(milliseconds) {
  if (!Number.isFinite(milliseconds) || milliseconds < 0) return "";
  const seconds = Math.floor(milliseconds / 1000);
  if (seconds < 60) return `${seconds}s`;
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return `${minutes}m ${seconds % 60}s`;
  return `${Math.floor(minutes / 60)}h ${minutes % 60}m`;
}

// The board's columns. Queued jobs run oldest first, so the next to run is on
// top. Running and ended jobs show the latest first. Done holds at most
// boardDoneLimit ended jobs so long history stays in the paginated List view.
export const boardDoneLimit = 20;
export const listPageSize = 50;

export const boardColumns = [
  { key: "queued", label: "Queued" },
  { key: "running", label: "Running" },
  { key: "needs_you", label: "Review" },
  { key: "failed", label: "Failed" },
  { key: "done", label: "Done" },
  { key: "source_closed", label: "Closed source" },
];

export function boardOf(tickets = [], running = new Set(), { doneLimit = boardDoneLimit } = {}) {
  const columns = Object.fromEntries(boardColumns.map(column => [column.key, []]));
  for (const ticket of tickets) {
    const state = jobState(ticket, running.has(ticket.id));
    const bucket = state === "waiting_for_ci"
      ? "running"
      : state === "waiting" || state === "needs_you"
        ? "needs_you"
        : state === "queued" || state === "running" || state === "failed" || state === "source_closed"
          ? state
          : "done";
    columns[bucket].push({ ticket, state });
  }
  const at = (job, field) => Date.parse(job.ticket[field]) || 0;
  columns.queued.sort((a, b) => at(a, "created_at") - at(b, "created_at"));
  columns.running.sort((a, b) => at(b, "updated_at") - at(a, "updated_at"));
  columns.needs_you.sort((a, b) => at(b, "updated_at") - at(a, "updated_at"));
  columns.failed.sort((a, b) => at(b, "updated_at") - at(a, "updated_at"));
  columns.done.sort((a, b) => at(b, "updated_at") - at(a, "updated_at"));
  columns.source_closed.sort((a, b) => at(b, "source_closed_at") - at(a, "source_closed_at"));
  const doneTotal = columns.done.length;
  if (doneLimit > 0 && columns.done.length > doneLimit) {
    columns.done = columns.done.slice(0, doneLimit);
  }
  return { ...columns, doneTotal };
}

// failureReason is why a failed job stopped: the last thing Machinist said on it.
export function failureReason(entries = []) {
  return entries.findLast(entry => entry.kind === "message")?.body || "";
}

// linkParts splits text into plain runs and web links, so the links can be
// clicked. A full stop, comma or bracket at a link's end is left as text.
const linkPattern = /https?:\/\/[^\s<>"]+/g;
export function linkParts(text = "") {
  const parts = [];
  let at = 0;
  for (const match of text.matchAll(linkPattern)) {
    const href = match[0].replace(/[.,;:!?)\]}'"]+$/, "");
    if (match.index > at) parts.push({ text: text.slice(at, match.index) });
    parts.push({ href });
    at = match.index + href.length;
  }
  if (at < text.length) parts.push({ text: text.slice(at) });
  return parts;
}

// Where a job came from, as the API names it: the web app, the run API, a
// schedule, or a tracker such as Linear. A tracker added later shows its own
// name until it gets a label here.
export const sourceLabels = {
  web: "Web",
  api: "API",
  schedule: "Schedule",
  trigger: "Trigger",
  linear: "Linear",
  jira: "Jira",
  github: "GitHub",
  slack: "Slack",
};

const sourceOrder = Object.keys(sourceLabels);

export function sourceLabel(source) {
  if (!source) return "Unknown";
  return sourceLabels[source] || source.charAt(0).toUpperCase() + source.slice(1);
}

// sourceLink is the original issue or message, if the job has one. Only a web
// link is followed, so stored text can never become script.
export function sourceLink(ticket) {
  const link = ticket?.source_url || "";
  return /^https?:\/\//i.test(link) ? link : "";
}

// sourceLinkText names where a job's original lives, for its link: "Open in
// Linear", "Open in GitHub", or the site's own name.
const siteNames = { "linear.app": "Linear", "github.com": "GitHub", "atlassian.net": "Jira", "slack.com": "Slack" };
export function sourceLinkText(link) {
  let host;
  try { host = new URL(link).hostname.replace(/^www\./, ""); } catch { return "Open the original"; }
  const site = Object.keys(siteNames).find(name => host === name || host.endsWith(`.${name}`));
  return `Open in ${site ? siteNames[site] : host}`;
}

// orderSources deduplicates source names and keeps known ones first in a fixed
// order, so the filter's options do not move about as jobs arrive.
export function orderSources(sources = []) {
  const found = new Set(sources.filter(Boolean));
  const rank = source => sourceOrder.includes(source) ? sourceOrder.indexOf(source) : sourceOrder.length;
  return [...found].sort((a, b) => rank(a) - rank(b) || a.localeCompare(b));
}

// sourcesOf lists the sources the jobs came from, known ones first in a fixed
// order, so the filter's options do not move about as jobs arrive.
export function sourcesOf(tickets = []) {
  return orderSources(tickets.map(ticket => ticket.source));
}

// compareRepos orders repo names by UTF-16 code units, not by locale, so the
// picker lists the same order whichever backend or browser locale is in use.
const compareRepos = (a, b) => (a < b ? -1 : a > b ? 1 : 0);

// reposOf lists the repositories the jobs belong to, sorted so the filter's
// options do not move about as jobs arrive.
export function reposOf(tickets = []) {
  return [...new Set(tickets.map(ticket => ticket.repo).filter(Boolean))].sort(compareRepos);
}

// normalizeRepos keeps the distinct, non-empty repo names from a saved or
// chosen list, sorted so the same choice always makes the same request.
export function normalizeRepos(repos) {
  if (!Array.isArray(repos)) return [];
  return [...new Set(repos.filter(repo => typeof repo === "string" && repo.trim()))].sort(compareRepos);
}

// repoFilterLabel is what the repo filter's button says for the chosen repos.
export function repoFilterLabel(repos = []) {
  if (repos.length === 0) return "All repositories";
  if (repos.length === 1) return repos[0];
  return `${repos.length} repositories`;
}

// The quick filters above the jobs. "Needs a person" covers jobs waiting at a
// human approval gate as well as jobs whose pull request waits for review.
export const quickFilters = [
  { key: "running", label: "Running" },
  { key: "done", label: "Done" },
  { key: "failed", label: "Failed" },
  { key: "source_closed", label: "Closed source" },
  { key: "needs_person", label: "Needs a person" },
  { key: "cancelled", label: "Cancelled" },
];

const quickFilterStates = {
  running: "running",
  done: "done,pr_ready",
  failed: "failed",
  source_closed: "source_closed",
  needs_person: "pr_ready,waiting",
  cancelled: "cancelled",
};

// ticketsPath builds the /api/v1/tickets query for either the capped Board
// view or a paginated List page.
export function ticketsPath({ view = "board", source = "", repos = [], quick = "", page = 0, pageSize = listPageSize, doneLimit = boardDoneLimit, reconcile = false } = {}) {
  const params = new URLSearchParams();
  if (source) params.set("source", source);
  for (const repo of repos) if (repo) params.append("repo", repo);
  const quickStates = [...new Set(quickKeys(quick).flatMap(key => (quickFilterStates[key] || "").split(",")).filter(Boolean))];
  if (quickStates.length) params.set("state", quickStates.join(","));
  if (view === "board") {
    params.set("view", "board");
    params.set("done_limit", String(doneLimit));
  } else {
    params.set("limit", String(pageSize));
    params.set("offset", String(Math.max(0, page) * pageSize));
  }
  if (reconcile) params.set("reconcile", "1");
  return `/api/v1/tickets?${params.toString()}`;
}

// paginationOf computes 1-based page numbers, item bounds, and button states
// for a paginated list response.
export function paginationOf({ total = 0, offset = 0, count = 0, pageSize = listPageSize, hasMore } = {}) {
  const safeSize = Math.max(1, pageSize);
  const safeOffset = Math.max(0, offset);
  const totalPages = Math.max(1, Math.ceil(total / safeSize));
  const page = Math.min(totalPages, Math.floor(safeOffset / safeSize) + 1);
  const start = count === 0 ? 0 : safeOffset + 1;
  const end = safeOffset + count;
  const hasPrev = safeOffset > 0;
  const hasNext = typeof hasMore === "boolean" ? hasMore : end < total;
  return { page, totalPages, start, end, total, hasPrev, hasNext };
}

// quickKeys splits the chosen quick filters. Several can be on at once; they
// are kept as one comma-separated string so the rest of the page treats the
// choice as a single value.
export function quickKeys(quick = "") {
  return String(quick || "").split(",").filter(Boolean);
}

// toggleQuick turns one quick filter on or off, keeping the others.
export function toggleQuick(quick = "", key = "") {
  const keys = quickKeys(quick);
  return (keys.includes(key) ? keys.filter(k => k !== key) : [...keys, key]).join(",");
}

export function matchesQuick(ticket, running, quick) {
  if (!quick) return true;
  const keys = quickKeys(quick);
  if (keys.length > 1) return keys.some(key => matchesQuick(ticket, running, key));
  if (quick === "needs_person") return ticket.state === "pr_ready" || ticket.state === "waiting";
  if (quick === "done") return ticket.state === "done" || ticket.state === "pr_ready";
  return jobState(ticket, running) === quick;
}

// filterJobs keeps the jobs from one source, in any of the chosen repos, in one
// quick filter. Each may be empty, which keeps every job.
export function filterJobs(tickets = [], { source = "", repos = [], quick = "" } = {}, running = new Set()) {
  return tickets.filter(ticket => (!source || ticket.source === source) && (repos.length === 0 || repos.includes(ticket.repo)) && matchesQuick(ticket, running.has(ticket.id), quick));
}

// quickCounts counts the jobs in each quick filter, within a source and the
// chosen repos.
export function quickCounts(tickets = [], source = "", running = new Set(), repos = []) {
  const counts = Object.fromEntries(quickFilters.map(({ key }) => [key, 0]));
  for (const ticket of filterJobs(tickets, { source, repos }, running)) {
    for (const { key } of quickFilters) if (matchesQuick(ticket, running.has(ticket.id), key)) counts[key]++;
  }
  return counts;
}

// prChip is what a job's pull request chip shows: its number, its state on
// GitHub, and where it links. A job without a pull request has none.
export function prChip(ticket) {
  if (!ticket?.pr_number) return null;
  const state = prStateLabels[ticket.pr_state] ? ticket.pr_state : "";
  return { number: ticket.pr_number, state, label: prState(ticket), href: prLink(ticket) };
}

const mergeGateRiskLabels = {
  low: "Low",
  medium: "Medium",
  high: "High",
};

const mergeGateDecisionLabels = {
  approve: "Approved",
  human_review: "Human review",
};

// mergeGateRisk returns the normalized risk level and display label when the
// ticket carries a known merge-gate risk ("low", "medium", or "high").
export function mergeGateRisk(ticket) {
  const level = typeof ticket?.merge_gate_risk === "string" ? ticket.merge_gate_risk.trim().toLowerCase() : "";
  if (!mergeGateRiskLabels[level]) return null;
  return { level, label: mergeGateRiskLabels[level] };
}

// mergeGateDecision returns the normalized decision value and display label
// when the ticket carries a known merge-gate decision ("approve" or "human_review").
export function mergeGateDecision(ticket) {
  const value = typeof ticket?.merge_gate_decision === "string" ? ticket.merge_gate_decision.trim().toLowerCase() : "";
  if (!mergeGateDecisionLabels[value]) return null;
  return { value, label: mergeGateDecisionLabels[value] };
}

// mergeGate returns the structured merge-gate verdict on a ticket, or null when
// no merge-gate fields are present.
export function mergeGate(ticket) {
  const decision = mergeGateDecision(ticket);
  const risk = mergeGateRisk(ticket);
  const reason = typeof ticket?.merge_gate_reason === "string" ? ticket.merge_gate_reason.trim() : "";
  if (!decision && !risk && !reason) return null;
  return { decision, risk, reason };
}

// resumableStep returns the failed step name when a failed job's latest run
// failed past checkout and persisted a workspace checkpoint.
export function resumableStep(state, latestRun, presetSteps = []) {
  if (state !== "failed" || !latestRun || !latestRun.checkpoint) return "";
  const stages = latestRun.stages || [];
  const step = latestRun.failed_step || stages.find(stage => stage.state === "failed" || stage.state === "timed_out")?.name || "";
  if (!step || step === "checkout") return "";
  const ordered = presetSteps.length
    ? presetSteps.map(entry => typeof entry === "string" ? entry : entry.name)
    : stages.map(stage => stage.name);
  if (ordered.length > 0) {
    const index = ordered.indexOf(step);
    const checkoutIndex = ordered.indexOf("checkout");
    if (index <= 0) return "";
    if (checkoutIndex >= 0 && index <= checkoutIndex) return "";
  }
  return step;
}
