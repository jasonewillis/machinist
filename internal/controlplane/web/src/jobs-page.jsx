import { LiveDependencies } from "./live-dependencies.jsx";
import { JobEvidence } from "./job-evidence.jsx";
import { EvidencePreview } from "./evidence-preview.jsx";
import React, { useCallback, useEffect, useRef, useState } from "react";
import { ArrowDown, ArrowUp, ChevronDown, ChevronLeft, ChevronRight, CirclePause, Columns3, List, Plus, RefreshCw, Rows3 } from "lucide-react";
import { Button } from "@/components/ui/button";
import { ErrorBanner } from "@/components/ui/error-banner";
import { Select } from "@/components/ui/select";
import { AgentBadges } from "./agent-badge.jsx";
import { api, SignedOutError } from "./api.js";
import { canSelectJob } from "./bulk-rerun.js";
import { useBulkRerun } from "./use-bulk-rerun.js";
import { State, relativeTime, useNow } from "./display.jsx";
import {
  boardColumns, boardDoneLimit, boardOf, filterJobs, formatDuration, jobNextAction, jobState, listPageSize,
  mergeGateRisk, newestFirst, normalizeRepos, orderSources, paginationOf, quickCounts, quickFilters, quickKeys,
  repoFilterLabel, reposOf, runningJobs, toggleQuick, sourceLabel, sortJobsByColumns, toggleJobSort, sourcesOf, ticketsPath,
} from "./jobs.js";
import { PRChip } from "./pr-chip.jsx";
import { RetryAction } from "./retry-job.jsx";
import { RiskBadge } from "./risk-badge.jsx";
import { jobHref } from "./routes.js";
import { Source } from "./source-mark.jsx";
import { createStatusLoader } from "./status-loader.js";

const viewKey = "machinist-jobs-view";
const reposKey = "machinist-jobs-repos";
const pollMillis = 2000;

function savedView() {
  try {
    return localStorage.getItem(viewKey) === "list" ? "list" : "board";
  } catch { return "board"; }
}

function savedRepos() {
  try {
    return normalizeRepos(JSON.parse(localStorage.getItem(reposKey)));
  } catch { return []; }
}

function saveRepos(repos) {
  try { localStorage.setItem(reposKey, JSON.stringify(repos)); } catch { /* The choice lasts for this visit. */ }
}

// The source and status filters last until the person changes them, so they
// survive a reload and a visit to another page.
const sourceKey = "machinist-jobs-source";
const quickKey = "machinist-jobs-quick";

function savedSource() {
  try { return localStorage.getItem(sourceKey) || ""; } catch { return ""; }
}

function savedQuick() {
  try {
    const known = new Set(quickFilters.map(({ key }) => key));
    return quickKeys(localStorage.getItem(quickKey) || "").filter(key => known.has(key)).join(",");
  } catch { return ""; }
}

function remember(key, value) {
  try {
    if (value) localStorage.setItem(key, value); else localStorage.removeItem(key);
  } catch { /* The choice lasts for this visit. */ }
}

function JobNextStep({ ticket, running, state }) {
  const action = jobNextAction(ticket, running);
  if (!action) return <span className="job-no-action" aria-label="No action suggested">—</span>;
  const { label, url, detail } = action;
  return <>
    <a className="job-recovery-hint"
      title={url ? (state === "source_closed" ? "Verified source closure, not delivery of this attempt." : "Based on the last recorded PR status. Nothing starts automatically.") : undefined}
      href={url || jobHref(ticket.id)} target={url ? "_blank" : undefined}
      rel={url ? "noreferrer" : undefined}>{label}</a>
    {detail && <span className="job-next-reason">{detail}</span>}
    {["failed", "needs_you", "waiting_for_ci"].includes(state) && ticket.pr_number > 0
      && <JobEvidence key={`${ticket.repo}/${ticket.pr_number}/${ticket.base_branch || ""}`} ticket={ticket} />}
  </>;
}

function JobCell({ column, className, children }) {
  return <td className={className}><div className="job-cell-content" data-column={column}>{children}</div></td>;
}

function JobRow({ ticket, running, state, selectable, selected, onToggle, order }) {
  return <tr data-state={state === "failed" ? "failed" : undefined} data-selected={selected ? "true" : undefined}>
    {selectable !== undefined && <td className="job-select">
      <input type="checkbox" checked={selected} disabled={!selectable} onChange={() => {}} onClick={event => onToggle(ticket.id, { shift: event.shiftKey, order })} aria-label={`Select ${ticket.title || ticket.id}`} />
    </td>}
    <JobCell column="job" className="job-title"><a href={jobHref(ticket.id)}>{ticket.title || ticket.id}</a></JobCell>
    <JobCell column="next"><JobNextStep ticket={ticket} running={running} state={state} /></JobCell>
    <JobCell column="source" className="job-detail job-source"><Source source={ticket.source} /></JobCell>
    <JobCell column="repo" className="job-detail">{ticket.repo}</JobCell>
    <JobCell column="pipeline" className="job-detail job-preset">{ticket.pipeline || ticket.preset || ticket.agent}</JobCell>
    <JobCell column="pr" className="job-pr"><PRChip ticket={ticket} /></JobCell>
    <JobCell column="risk" className="job-risk"><RiskBadge ticket={ticket} /></JobCell>
    <JobCell column="status"><State value={jobState(ticket, running)} /></JobCell>
    <JobCell column="updated" className="job-updated"><time dateTime={ticket.updated_at}>{relativeTime(ticket.updated_at)}</time></JobCell>
  </tr>;
}

const listColumns = [
  { key: "job", label: "Job" },
  { key: "next", label: "Next step" },
  { key: "source", label: "Source", className: "job-detail job-source" },
  { key: "repo", label: "Repository", className: "job-detail" },
  { key: "pipeline", label: "Pipeline", className: "job-detail job-preset" },
  { key: "pr", label: "PR", className: "job-pr" },
  { key: "risk", label: "Risk", className: "job-risk" },
  { key: "status", label: "Status" },
  { key: "updated", label: "Updated", className: "job-updated" },
];

const widthKey = "machinist-jobs-column-widths";
const minColumn = 48;
const maxColumn = 960;
const clampWidth = width => Math.min(maxColumn, Math.max(minColumn, Math.round(width)));

function savedWidths() {
  try {
    const stored = JSON.parse(localStorage.getItem(widthKey));
    return Object.fromEntries(listColumns.filter(({ key }) => Number.isFinite(stored?.[key]))
      .map(({ key }) => [key, clampWidth(stored[key])]));
  } catch { return {}; }
}

function ColumnGrip({ column, width, onResize, onAnnounce }) {
  const drag = useRef(null);
  const displayedWidth = element => {
    const header = element.closest("th");
    const style = window.getComputedStyle(header);
    return Math.max(minColumn, Math.round(header.getBoundingClientRect().width
      - parseFloat(style.paddingLeft || 0) - parseFloat(style.paddingRight || 0)));
  };
  return <button type="button" className="job-column-grip" aria-label={`Resize ${column.label} column`}
    title="Drag or use Left and Right arrows to resize. Double-click or press Home to auto-fit."
    onPointerDown={event => {
      if (event.button !== 0 || !event.isPrimary) return;
      const element = event.currentTarget;
      drag.current = { x: event.clientX, width: displayedWidth(element), id: event.pointerId };
      try { element.setPointerCapture(event.pointerId); }
      catch { drag.current = null; return; }
      event.preventDefault();
    }}
    onPointerMove={event => {
      if (drag.current?.id !== event.pointerId) return;
      const delta = event.clientX - drag.current.x;
      if (delta || drag.current.moved) {
        drag.current.moved = true;
        onResize(column.key, clampWidth(drag.current.width + delta));
      }
    }}
    onLostPointerCapture={() => { drag.current = null; }}
    onDoubleClick={() => onResize(column.key, null)}
    onKeyDown={event => {
      if (!["ArrowLeft", "ArrowRight", "Home"].includes(event.key)) return;
      event.preventDefault();
      const delta = (event.shiftKey ? 32 : 8) * (event.key === "ArrowLeft" ? -1 : 1);
      const next = event.key === "Home" ? null : clampWidth((width ?? displayedWidth(event.currentTarget)) + delta);
      onResize(column.key, next);
      onAnnounce(next === null ? `${column.label} column set to auto-fit.` : `${column.label} column: ${next} pixels.`);
    }} />;
}

// SortHeader is a List column header that sorts the jobs on this page when
// clicked. Shift-click appends a column or changes its sort direction.
function SortHeader({ column, sort, onSort, width, onResize, onAnnounce }) {
  const index = sort.findIndex(entry => entry.column === column.key);
  const active = index !== -1;
  const descending = active && sort[index].direction === "desc";
  const direction = descending ? "descending" : "ascending";
  return <th scope="col" className={column.className} aria-sort={index === 0 ? direction : "none"}>
    <div className="job-cell-content" data-column={column.key}><button type="button" className="sort-header"
      data-active={active ? "true" : "false"} title="Click to sort first. Shift-click or Ctrl+Shift-click to add or change another sort column."
      onClick={event => onSort(column.key, event.shiftKey || event.nativeEvent.pointerType === "touch")}>
      {column.label}
      {active && (descending ? <ArrowDown className="size-3" aria-hidden="true" /> : <ArrowUp className="size-3" aria-hidden="true" />)}
      {active && sort.length > 1 && <sup aria-hidden="true">{index + 1}</sup>}
      {active && sort.length > 1 && <span className="sr-only">{`Sort priority ${index + 1}, ${direction}`}</span>}
    </button></div>
    <ColumnGrip column={column} width={width} onResize={onResize} onAnnounce={onAnnounce} />
  </th>;
}

// BulkBar explicitly restarts selected nonfailed jobs. Failed jobs must use
// the individual recovery plan and cannot be started through this control.
// Starting jobs spends agent time, so each action asks once before it runs.
function BulkBar({ count, failedIds, bulk, onRun }) {
  const started = bulk.results.filter(result => result.status === "started").length;
  const idle = count === 0 && !bulk.busy && bulk.results.length === 0;
  return <div className="bulk-bar" role="region" aria-label="Selected jobs">
    {idle
      ? <span className="bulk-count bulk-failed-note">{failedIds.length} failed</span>
      : <span className="bulk-count">{count} selected</span>}
    {bulk.pending
      ? <>
        <span className="bulk-ask">Run again {count} {count === 1 ? "job" : "jobs"}, one at a time?</span>
        <Button type="button" size="sm" onClick={onRun} disabled={bulk.busy}>Confirm</Button>
        <Button type="button" variant="outline" size="sm" onClick={bulk.cancelAsk} disabled={bulk.busy}>Cancel</Button>
      </>
      : <>
        {count > 0 && <>
          <Button type="button" variant="outline" size="sm" onClick={() => bulk.ask("full")} disabled={bulk.busy}>Run again</Button>
        </>}
        {(count > 0 || bulk.results.length > 0) && <Button type="button" variant="outline" size="sm" onClick={bulk.clear} disabled={bulk.busy}>Clear</Button>}
      </>}
    {bulk.busy && <span className="bulk-progress" role="status">Starting {bulk.progress.done} of {bulk.progress.total}</span>}
    {!bulk.busy && bulk.results.length > 0 && <div className="bulk-results" role="status">
      <span>{started} of {bulk.results.length} started.</span>
      {bulk.results.filter(result => result.status !== "started").map(result => <span key={result.id} className="bulk-problem">{result.id}: {result.message}</span>)}
    </div>}
  </div>;
}

function JobList({ jobs, running, pagination, onPrev, onNext, bulk }) {
  const showPagination = pagination && (pagination.totalPages > 1 || pagination.hasPrev || pagination.hasNext);
  const [sort, setSort] = useState([]);
  const [widths, setWidths] = useState(savedWidths);
  const [announcement, setAnnouncement] = useState("");
  useEffect(() => {
    const timer = setTimeout(() => remember(widthKey, Object.keys(widths).length ? JSON.stringify(widths) : null), 180);
    return () => clearTimeout(timer);
  }, [widths]);
  const onResize = (column, next) => setWidths(current => {
    if (current[column] === next || (next === null && !(column in current))) return current;
    const updated = { ...current };
    if (next === null) delete updated[column]; else updated[column] = next;
    return updated;
  });
  const widthStyle = Object.fromEntries(Object.entries(widths).map(([column, width]) => [`--jobs-width-${column}`, `${width}px`]));
  const onSort = (column, append) => setSort(current => toggleJobSort(current, column, append));
  const rows = sort.length > 0 ? sortJobsByColumns(jobs, sort, running) : jobs;
  const selectableIds = bulk ? rows.filter(ticket => canSelectJob(ticket, running.has(ticket.id))).map(ticket => ticket.id) : [];
  const allChosen = selectableIds.length > 0 && selectableIds.every(id => bulk.selected.has(id));
  return <>
    <span className="sr-only" aria-live="polite">{announcement}</span>
    <p className="jobs-list-sort-hint"><span className="jobs-sort-mouse">Click to sort first. Shift-click or Ctrl+Shift-click another column to add it</span>
      <span className="jobs-sort-touch">Tap column headers in order to sort</span>{showPagination && " (this page only)"}.</p>
    <div className="list-card"><table className="jobs" style={widthStyle}>
      <thead><tr>
        {bulk && <th scope="col" className="job-select"><input type="checkbox" checked={allChosen} disabled={selectableIds.length === 0 || bulk.busy} onChange={() => bulk.setAll(allChosen ? [] : selectableIds)} aria-label="Select all jobs on this page" /></th>}
        {listColumns.map(column => <SortHeader key={column.key} column={column} sort={sort} onSort={onSort} width={widths[column.key]} onResize={onResize} onAnnounce={setAnnouncement} />)}
      </tr></thead>
      <tbody>{rows.map(ticket => <JobRow key={ticket.id} ticket={ticket} running={running.has(ticket.id)} state={jobState(ticket, running.has(ticket.id))}
        selectable={bulk ? canSelectJob(ticket, running.has(ticket.id)) && !bulk.busy : undefined} selected={bulk ? bulk.selected.has(ticket.id) : false} onToggle={bulk?.toggle} order={selectableIds} />)}</tbody>
    </table></div>
    {showPagination && <nav className="pagination" aria-label="Jobs pages">
      <span className="pagination-summary">Showing {pagination.start}–{pagination.end} of {pagination.total}</span>
      <div className="pagination-controls">
        <Button type="button" variant="outline" size="sm" disabled={!pagination.hasPrev} onClick={onPrev}>
          <ChevronLeft className="size-4" aria-hidden="true" />
          Previous
        </Button>
        <span className="pagination-page">Page {pagination.page} of {pagination.totalPages}</span>
        <Button type="button" variant="outline" size="sm" disabled={!pagination.hasNext} onClick={onNext}>
          Next
          <ChevronRight className="size-4" aria-hidden="true" />
        </Button>
      </div>
    </nav>}
  </>;
}

// NowDoing is the step a running job is on, how long it has been on it, and
// the last thing its agent did.
function NowDoing({ job, now }) {
  const since = Date.parse(job.step_started_at || job.started_at);
  return <div className="board-card-now">
    {job.step && <span className="board-card-step">{job.step}{Number.isFinite(since) && <> · {formatDuration(now - since)}</>}</span>}
    <AgentBadges agents={job.agents} />
    {job.action && <span className="board-card-action" title={job.action}>{job.action}</span>}
  </div>;
}

function GateBadge({ ticket }) {
  const gate = ticket?.gate;
  const title = gate?.message
    ? (gate.step ? `Gate (${gate.step}): ${gate.message}` : `Gate: ${gate.message}`)
    : (gate?.step ? `Gate: ${gate.step}` : "Waiting for gate approval");
  return <span className="gate-badge" title={title}>
    <CirclePause className="size-3" aria-hidden="true" />
    <span>Gate</span>
  </span>;
}

function JobCard({ ticket, state, showState, progress, now, select, canRetry = false }) {
  const isGate = state === "waiting";
  const pipelineName = ticket.pipeline || ticket.preset || ticket.agent;
  const hasPipeline = Boolean(pipelineName);
  const hasFooter = showState || isGate || hasPipeline || Boolean(ticket.pr_number) || Boolean(mergeGateRisk(ticket));
  return <li className="board-card" data-state={state}>
    <div className="board-card-top">
      {select && <input type="checkbox" className="board-card-select" checked={select.selected} disabled={!select.selectable} onChange={() => {}} onClick={event => select.onToggle(ticket.id, { shift: event.shiftKey, order: select.order })} aria-label={`Select ${ticket.title || ticket.id}`} />}
      <span className="board-card-repo"><Source source={ticket.source} compact /><span>{ticket.repo}</span></span>
      <time dateTime={ticket.updated_at}>{relativeTime(ticket.updated_at)}</time>
    </div>
    <a className="board-card-title" href={jobHref(ticket.id)}>{ticket.title || ticket.id}</a>
    {state === "running" && progress && (progress.step || progress.action) && <NowDoing job={progress} now={now} />}
    {hasFooter && <div className="board-card-foot">
      {showState && <State value={state} />}
      {isGate && <GateBadge ticket={ticket} />}
      {hasPipeline && <span className="preset-badge" title={`Pipeline: ${pipelineName}`}>{pipelineName}</span>}
      <PRChip ticket={ticket} />
      <RiskBadge ticket={ticket} />
    </div>}
    {["failed", "needs_you", "waiting", "waiting_for_ci", "source_closed"].includes(state) && <div className="board-card-next" aria-label="Next step">
      <strong>Next step</strong>
      <JobNextStep ticket={ticket} state={state} />
    </div>}
    {canRetry && state === "failed" && <div className="board-card-actions"><RetryAction ticket={ticket} /></div>}
  </li>;
}

// JobBoard shows the same jobs as columns, so what is waiting and what is
// running can be read at a glance. Done is capped to the 20 most recent jobs.
function JobBoard({ tickets, running, progress, doneTotal, onViewList, bulk, canRetry }) {
  const board = boardOf(tickets, running, { doneLimit: boardDoneLimit });
  const totalDone = typeof doneTotal === "number" ? Math.max(doneTotal, board.done.length) : board.doneTotal;
  const cappedDone = totalDone > board.done.length;
  const boardOrder = boardColumns.flatMap(column => board[column.key].filter(job => canSelectJob(job.ticket, running.has(job.ticket.id))).map(job => job.ticket.id));
  const now = useNow(board.running.length > 0);
  return <div className="board" data-source-closed={board.source_closed.length > 0 || undefined}>
    {boardColumns.filter(column => column.key !== "source_closed" || board.source_closed.length > 0).map(column => {
      const cards = board[column.key];
      const count = column.key === "done" ? totalDone : cards.length;
      return <section key={column.key} className="board-column" aria-labelledby={`board-${column.key}`}>
        <h2 id={`board-${column.key}`} className="board-column-head"><span className="board-column-name"><span className="board-dot" data-column={column.key} aria-hidden="true" />{column.label}</span><span className="board-count">{count}</span></h2>
        {cards.length
          ? <ul className="board-cards">{cards.map(job => <JobCard key={job.ticket.id} {...job} showState={column.key === "done" || column.key === "source_closed" || job.state === "waiting_for_ci"} progress={progress.get(job.ticket.id)} now={now} canRetry={canRetry}
            select={bulk ? { selectable: canSelectJob(job.ticket, running.has(job.ticket.id)) && !bulk.busy, selected: bulk.selected.has(job.ticket.id), onToggle: bulk.toggle, order: boardOrder } : undefined} />)}</ul>
          : <p className="board-empty">None</p>}
        {column.key === "done" && cappedDone && <div className="board-column-foot">
          <span className="board-column-summary">Showing {cards.length} of {totalDone}</span>
          <button type="button" className="board-view-all" onClick={onViewList}>View all in List</button>
        </div>}
      </section>;
    })}
  </div>;
}

// RepoFilter picks one, several or all repositories. The panel is a plain
// group of checkboxes, so it works with Tab and Space, and Escape closes it.
export function RepoFilter({ repos, selected, onChange }) {
  const [open, setOpen] = useState(false);
  const rootRef = useRef(null);
  const buttonRef = useRef(null);
  const panelId = "job-repo-filter-panel";

  useEffect(() => {
    if (!open) return undefined;
    const outside = event => { if (rootRef.current && !rootRef.current.contains(event.target)) setOpen(false); };
    document.addEventListener("mousedown", outside);
    return () => document.removeEventListener("mousedown", outside);
  }, [open]);

  function toggle(repo) {
    onChange(selected.includes(repo) ? selected.filter(name => name !== repo) : [...selected, repo]);
  }

  return <div
    className="job-repo-filter"
    ref={rootRef}
    onKeyDown={event => {
      if (event.key === "Escape" && open) {
        event.stopPropagation();
        setOpen(false);
        buttonRef.current?.focus();
      }
    }}
    onBlur={event => {
      // Tab out closes the panel. A null relatedTarget (a click on a checkbox
      // that Safari and Firefox on macOS do not focus) must not close it.
      const next = event.relatedTarget;
      if (open && next && !event.currentTarget.contains(next)) setOpen(false);
    }}
  >
    <button
      type="button"
      ref={buttonRef}
      className="field-control job-repo-filter-button"
      aria-haspopup="true"
      aria-expanded={open}
      aria-controls={open ? panelId : undefined}
      aria-label={`Repositories: ${repoFilterLabel(selected)}`}
      onClick={() => setOpen(!open)}
    >
      <span className="job-repo-filter-label">{repoFilterLabel(selected)}</span>
      <ChevronDown className="select-field-chevron size-4" aria-hidden="true" />
    </button>
    {open && <div className="job-repo-filter-panel" id={panelId} role="group" aria-label="Repositories">
      <div className="job-repo-filter-head">
        <span className="label">Repositories</span>
        <button type="button" className="link-button" disabled={selected.length === 0} onClick={() => onChange([])}>Clear</button>
      </div>
      {repos.length === 0
        ? <p className="job-repo-filter-empty">No repositories yet</p>
        : <ul className="job-repo-filter-list">
          {repos.map(repo => <li key={repo}>
            <label className="job-repo-filter-option">
              <input type="checkbox" checked={selected.includes(repo)} onChange={() => toggle(repo)} />
              <span>{repo}</span>
            </label>
          </li>)}
        </ul>}
    </div>}
  </div>;
}

// JobFilters are the quick filters by state and the filters by source and
// repository. Each quick filter counts the jobs it would show.
function JobFilters({ counts, sources, source, repos, selectedRepos, quick, onSource, onRepos, onQuick }) {
  const options = orderSources(source ? [...sources, source] : sources);
  return <div className="job-filters">
    <div className="quick-filters" role="group" aria-label="Show jobs that are">
      <button type="button" className="filter-chip" aria-pressed={!quick} onClick={() => onQuick("")}>All</button>
      {quickFilters.map(({ key, label }) => <button key={key} type="button" className="filter-chip" data-filter={key} aria-pressed={quickKeys(quick).includes(key)} onClick={() => onQuick(toggleQuick(quick, key))}>
        {label}<span className="filter-chip-count">{counts[key] ?? 0}</span>
      </button>)}
    </div>
    <div className="job-select-filters">
      <RepoFilter repos={repos} selected={selectedRepos} onChange={onRepos} />
      <Select className="source-filter" value={source} onChange={onSource} aria-label="Source">
        <option value="">All sources</option>
        {options.map(name => <option key={name} value={name}>{sourceLabel(name)}</option>)}
      </Select>
    </div>
  </div>;
}

const boardSkeletonCards = [
  [["92px", "86%"], ["108px", "72%"]],
  [["84px", "82%"], ["96px", "68%"]],
  [["100px", "78%"]],
  [["96px", "80%"]],
  [["88px", "84%"], ["104px", "74%"], ["92px", "66%"]],
];

const listSkeletonRows = [
  ["42%", "64px", "108px", "68px"],
  ["34%", "58px", "124px", "76px"],
  ["48%", "70px", "96px", "64px"],
  ["38%", "60px", "116px", "72px"],
  ["44%", "66px", "104px", "68px"],
  ["36%", "56px", "118px", "70px"],
];

function JobsSkeleton({ view }) {
  return <div className="page-skeleton jobs-skeleton" data-view={view} role="status" aria-busy="true">
    <span className="sr-only">Loading jobs</span>
    <div className="job-filters" aria-hidden="true">
      <div className="quick-filters">
        {["46px", "88px", "96px", "72px", "76px", "120px"].map((width, index) => (
          <span key={index} className="skeleton skeleton-chip" style={{ width }} />
        ))}
      </div>
      <div className="job-select-filters">
        <span className="skeleton skeleton-job-repo-filter" />
        <span className="skeleton skeleton-source-filter" />
      </div>
    </div>
    {view === "board"
      ? <div className="board" aria-hidden="true">
        {boardColumns.filter(column => column.key !== "source_closed").map((column, colIndex) => <div key={column.key} className="board-column">
          <div className="board-column-head">
            <span className="board-column-name"><span className="board-dot" data-column={column.key} />{column.label}</span>
            <span className="skeleton skeleton-dot" />
          </div>
          <div className="board-cards">
            {boardSkeletonCards[colIndex].map(([repoWidth, titleWidth], cardIndex) => <div key={cardIndex} className="skeleton-board-card">
              <div className="board-card-top">
                <span className="skeleton skeleton-meta" style={{ width: repoWidth }} />
                <span className="skeleton skeleton-meta" style={{ width: "34px" }} />
              </div>
              <span className="skeleton skeleton-title" style={{ width: titleWidth }} />
              <div className="board-card-foot">
                <span className="skeleton skeleton-pill" style={{ width: "60px" }} />
                {cardIndex === 0 && <span className="skeleton skeleton-pill" style={{ width: "54px" }} />}
              </div>
            </div>)}
          </div>
        </div>)}
      </div>
      : <div className="list-card" aria-hidden="true">
        <div className="skeleton-table-head">
          <span className="skeleton skeleton-label skeleton-grow" style={{ maxWidth: "64px" }} />
          <span className="skeleton skeleton-label skeleton-hide-narrow" style={{ width: "56px" }} />
          <span className="skeleton skeleton-label skeleton-hide-narrow" style={{ width: "78px" }} />
          <span className="skeleton skeleton-label skeleton-hide-mobile" style={{ width: "56px" }} />
          <span className="skeleton skeleton-label" style={{ width: "68px" }} />
          <span className="skeleton skeleton-label" style={{ width: "52px" }} />
        </div>
        {listSkeletonRows.map(([titleWidth, sourceWidth, repoWidth, presetWidth], index) => <div key={index} className="skeleton-table-row">
          <span className="skeleton skeleton-title skeleton-grow" style={{ maxWidth: titleWidth }} />
          <span className="skeleton skeleton-meta skeleton-hide-narrow" style={{ width: sourceWidth }} />
          <span className="skeleton skeleton-meta skeleton-hide-narrow" style={{ width: repoWidth }} />
          <span className="skeleton skeleton-meta skeleton-hide-narrow" style={{ width: presetWidth }} />
          <span className="skeleton skeleton-pill skeleton-hide-mobile" style={{ width: "66px" }} />
          <span className="skeleton skeleton-pill" />
          <span className="skeleton skeleton-meta" style={{ width: "44px" }} />
        </div>)}
      </div>}
  </div>;
}

function JobsEmpty({ canRun }) {
  return <section className="panel empty-panel jobs-empty" aria-labelledby="jobs-empty-title">
    <div className="empty-panel-head">
      <Rows3 className="size-5" aria-hidden="true" />
      <h2 id="jobs-empty-title" className="chart-title">No jobs yet</h2>
    </div>
    <p className="page-note">
      {canRun
        ? <>Start a one-off job from a prompt, set up recurring runs on <a href="#/automations">Automations</a>, or trigger jobs via the API with <code>POST /machinist/run</code>.</>
        : <>Jobs started from the web app, <a href="#/automations">Automations</a>, trackers, or <code>POST /machinist/run</code> will appear here.</>}
    </p>
    {canRun && <div className="empty-panel-actions">
      <Button asChild>
        <a href="#/new">
          <Plus className="size-4" aria-hidden="true" />
          New job
        </a>
      </Button>
      <Button asChild variant="outline">
        <a href="#/automations">Automations</a>
      </Button>
    </div>}
  </section>;
}

export function JobsPage({ tickets, runners = [], loaded, error, role = "admin", onSignedOut, onRetry, pageSize = listPageSize }) {
  const controlled = tickets !== undefined;
  const [view, setView] = useState(savedView);
  const [source, setSource] = useState(savedSource);
  const [repos, setRepos] = useState(savedRepos);
  const [quick, setQuick] = useState(savedQuick);
  const [page, setPage] = useState(0);
  const [fetched, setFetched] = useState({ queryKey: "", view: null, tickets: [], total: 0, offset: 0, hasMore: false, doneTotal: null, counts: null, sources: null, repos: null });
  const [fetchedLoaded, setFetchedLoaded] = useState(false);
  const [fetchedError, setFetchedError] = useState("");
  const [refreshing, setRefreshing] = useState(false);
  const [retrying, setRetrying] = useState(false);
  const onSignedOutRef = useRef(onSignedOut);
  onSignedOutRef.current = onSignedOut;
  const loaderRef = useRef(null);
  const fetchedLoadedRef = useRef(false);
  const viewCacheRef = useRef(new Map());

  const queryKey = `${view}|${source}|${JSON.stringify(repos)}|${quick}|${page}|${pageSize}`;

  const retryFetch = useCallback(async () => {
    if (!loaderRef.current) return;
    setRetrying(true);
    try {
      await loaderRef.current.refresh();
    } finally {
      setRetrying(false);
    }
  }, []);

  useEffect(() => {
    if (controlled) return undefined;
    let stopped = false;
    let timer;
    let initialDone = false;
    const path = ticketsPath({ view, source, repos, quick, page, pageSize, doneLimit: boardDoneLimit, reconcile: true });
    const cached = viewCacheRef.current.get(queryKey);
    if (cached) setFetched(cached);
    if (fetchedLoadedRef.current) setRefreshing(true);
    const loader = createStatusLoader({
      request: () => api(path),
      apply: result => {
        if (!initialDone) {
          initialDone = true;
          setRefreshing(false);
        }
        if (result.kind === "success") {
          const data = result.status || {};
          const list = Array.isArray(data.tickets) ? data.tickets : [];
          const total = typeof data.total === "number" ? data.total : list.length;
          const offset = typeof data.offset === "number" ? data.offset : (view === "list" ? page * pageSize : 0);
          if (view === "list" && page > 0 && list.length === 0 && total > 0) {
            setPage(Math.max(0, Math.ceil(total / pageSize) - 1));
            return;
          }
          const snapshot = {
            queryKey,
            view,
            tickets: list,
            total,
            offset,
            hasMore: typeof data.has_more === "boolean" ? data.has_more : offset + list.length < total,
            doneTotal: typeof data.done_total === "number" ? data.done_total : null,
            counts: data.counts || null,
            sources: Array.isArray(data.sources) ? data.sources : null,
            repos: Array.isArray(data.repos) ? data.repos : null,
          };
          viewCacheRef.current.set(queryKey, snapshot);
          fetchedLoadedRef.current = true;
          setFetched(snapshot);
          setFetchedError("");
          setFetchedLoaded(true);
        } else if (result.message === new SignedOutError().message) {
          onSignedOutRef.current?.();
        } else {
          setFetchedError(result.message);
        }
      },
    });
    loaderRef.current = loader;
    const load = async () => {
      await loader.refresh();
      if (!stopped) timer = window.setTimeout(load, pollMillis);
    };
    load();
    return () => { stopped = true; loaderRef.current = null; loader.cancel(); window.clearTimeout(timer); };
  }, [controlled, queryKey, view, source, repos, quick, page, pageSize]);

  const progress = runningJobs(runners);
  const running = new Set(progress.keys());

  function choose(next) {
    setView(next);
    setPage(0);
    try { localStorage.setItem(viewKey, next); } catch { /* The choice lasts for this visit. */ }
    if (typeof document !== "undefined") document.documentElement.scrollTop = 0;
  }

  function changeSource(next) {
    remember(sourceKey, next);
    setSource(next);
    setPage(0);
  }

  function changeRepos(next) {
    const chosen = normalizeRepos(next);
    setRepos(chosen);
    saveRepos(chosen);
    setPage(0);
  }

  function changeQuick(next) {
    remember(quickKey, next);
    setQuick(next);
    setPage(0);
  }

  function goToPage(next) {
    const maxPage = Math.max(0, pagination.totalPages - 1);
    setPage(Math.min(maxPage, Math.max(0, next)));
    if (typeof document !== "undefined") document.documentElement.scrollTop = 0;
  }

  const isLoaded = controlled ? loaded : fetchedLoaded;
  const pageError = controlled ? error : fetchedError;
  const activeFetched = controlled
    ? null
    : (fetched.queryKey === queryKey ? fetched : (viewCacheRef.current.get(queryKey) || fetched));
  const showRefreshing = !controlled && isLoaded && refreshing;

  let counts;
  let sources;
  let knownRepos;
  let boardTickets;
  let boardDoneTotal;
  let listJobs;
  let pagination;
  let hasAnyJobs;

  if (controlled) {
    const all = tickets;
    counts = quickCounts(all, source, running, repos);
    sources = sourcesOf(all);
    knownRepos = reposOf(all);
    const shown = filterJobs(all, { source, repos, quick }, running);
    boardTickets = shown;
    boardDoneTotal = undefined;
    const ordered = newestFirst(shown);
    const total = ordered.length;
    const maxPage = Math.max(0, Math.ceil(total / pageSize) - 1);
    const currentPage = Math.min(page, maxPage);
    const offset = currentPage * pageSize;
    listJobs = ordered.slice(offset, offset + pageSize);
    pagination = paginationOf({ total, offset, count: listJobs.length, pageSize });
    hasAnyJobs = all.length > 0;
  } else {
    const activeList = activeFetched.tickets;
    counts = activeFetched.counts || quickCounts(activeList, source, running);
    sources = activeFetched.sources || sourcesOf(activeList);
    knownRepos = activeFetched.repos ? normalizeRepos(activeFetched.repos) : reposOf(activeList);
    boardTickets = activeList;
    boardDoneTotal = activeFetched.view === "board" ? activeFetched.doneTotal : undefined;
    const orderedList = newestFirst(activeList);
    listJobs = activeFetched.view === "list" ? orderedList : orderedList.slice(0, pageSize);
    pagination = paginationOf({
      total: activeFetched.total,
      offset: activeFetched.view === "list" ? activeFetched.offset : 0,
      count: listJobs.length,
      pageSize,
      hasMore: activeFetched.view === "list" ? activeFetched.hasMore : activeFetched.total > listJobs.length,
    });
    const totalFromCounts = activeFetched.counts
      ? Object.values(activeFetched.counts).reduce((sum, n) => sum + (n || 0), 0)
      : 0;
    hasAnyJobs = Boolean(source || quick || repos.length) || activeFetched.total > 0 || activeList.length > 0 || totalFromCounts > 0 || sources.length > 0;
  }

  // A saved repo that no longer has jobs is dropped, so it cannot hide every job.
  const serverRepos = controlled ? (loaded ? knownRepos : null) : activeFetched.repos;
  const staleRepos = serverRepos ? repos.filter(repo => !serverRepos.includes(repo)) : [];
  useEffect(() => {
    if (staleRepos.length > 0) changeRepos(repos.filter(repo => !staleRepos.includes(repo)));
  }, [staleRepos.join("\n")]);

  const canRun = role !== "viewer";
  const snapshotPending = !controlled && (pageError === "source closure refresh pending; retry shortly" || activeFetched.queryKey !== queryKey);
  const canActOnSnapshot = canRun && !snapshotPending;
  const bulk = useBulkRerun({ api, onChanged: controlled ? onRetry : retryFetch, onSignedOut });
  useEffect(() => {
    if (snapshotPending && bulk.pending && !bulk.busy) bulk.cancelAsk();
  }, [snapshotPending, bulk.pending, bulk.busy]);
  const visible = view === "board" ? boardTickets : listJobs;
  const selectableIds = visible.filter(ticket => canSelectJob(ticket, running.has(ticket.id))).map(ticket => ticket.id);
  const failedIds = visible.filter(ticket => jobState(ticket, running.has(ticket.id)) === "failed").map(ticket => ticket.id);
  const chosen = selectableIds.filter(id => bulk.selected.has(id));
  const keyState = useRef({});
  keyState.current = { pending: bulk.pending, count: bulk.selected.size, busy: bulk.busy, cancelAsk: bulk.cancelAsk, clear: bulk.clear };
  useEffect(() => {
    // Escape backs out of the confirm question first, then clears the selection.
    const onKey = event => {
      if (event.key !== "Escape" || event.defaultPrevented) return;
      if (event.target?.closest?.("textarea, select, input:not([type=checkbox])") || document.querySelector('[role="dialog"]')) return;
      const state = keyState.current;
      if (state.busy) return;
      if (state.pending) state.cancelAsk();
      else if (state.count > 0) state.clear();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);
  const showBulkBar = canActOnSnapshot && (chosen.length > 0 || bulk.busy || bulk.results.length > 0 || failedIds.length > 0);
  const shownCount = view === "board" ? boardTickets.length : listJobs.length;
  const coldLoading = !isLoaded && !pageError;

  return <div className="page jobs-page">
    <header className="page-head">
      <div className="page-head-title">
        <h1>Jobs</h1>
        {showRefreshing && <span className="page-refresh" role="status" aria-label="Refreshing Jobs" title="Refreshing"><RefreshCw className="size-3.5 state-working" aria-hidden="true" /></span>}
      </div>
      <div className="page-actions">
        <div className="range" role="group" aria-label="Show jobs as">
          <button type="button" aria-pressed={view === "board"} onClick={() => choose("board")}><Columns3 className="size-3.5" aria-hidden="true" />Board</button>
          <button type="button" aria-pressed={view === "list"} onClick={() => choose("list")}><List className="size-3.5" aria-hidden="true" />List</button>
        </div>
        {canRun && <Button asChild><a href="#/new" title="New job (n)"><Plus className="size-4" aria-hidden="true" />New job</a></Button>}
      </div>
    </header>
    <LiveDependencies repositories={knownRepos} />
    <EvidencePreview />
    {snapshotPending && isLoaded && !pageError && <p className="page-note" role="status">Refreshing Jobs. Showing last verified counts; actions are unavailable until the refresh settles.</p>}
    {pageError && <ErrorBanner message={snapshotPending && isLoaded ? "Source closure refresh pending. Showing last verified Jobs counts; actions are unavailable until the refresh settles." : pageError} onRetry={controlled ? onRetry : retryFetch} retrying={retrying} />}
    {coldLoading && <JobsSkeleton view={view} />}
    {isLoaded && !hasAnyJobs && !pageError && <JobsEmpty canRun={canRun} />}
    {hasAnyJobs && <JobFilters counts={counts} sources={sources} source={source} repos={knownRepos} selectedRepos={repos} quick={quick} onSource={changeSource} onRepos={changeRepos} onQuick={changeQuick} />}
    {isLoaded && <div className="page-updating" data-refreshing={showRefreshing || undefined}>
      {hasAnyJobs && shownCount === 0 && <p className="empty">No jobs match these filters. <button type="button" className="link-button" onClick={() => { changeSource(""); changeRepos([]); changeQuick(""); }}>Show all jobs</button></p>}
      {showBulkBar && <BulkBar count={chosen.length} failedIds={failedIds} bulk={bulk}
        onRun={() => bulk.run(chosen)} />}
      {shownCount > 0 && (view === "board"
        ? <JobBoard tickets={boardTickets} running={running} progress={progress} doneTotal={boardDoneTotal} onViewList={() => choose("list")} bulk={canActOnSnapshot ? bulk : undefined} canRetry={canActOnSnapshot} />
        : <JobList jobs={listJobs} running={running} pagination={pagination} onPrev={() => goToPage(page - 1)} onNext={() => goToPage(page + 1)} bulk={canActOnSnapshot ? bulk : undefined} />)}
    </div>}
  </div>;
}
