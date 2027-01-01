import React, { useState } from "react";
import { dependencyPreview } from "../../../../examples/dependency-preview/plan.mjs";
import sampleDependencies from "../../../../examples/dependency-preview/fixture.json";
import { reviewBucket, reviewBuckets, triageReviewQueue } from "./job-triage.js";

// Manual snapshots are never an authorization or a claim of current state.
export function EvidencePreview() {
  const [input, setInput] = useState("");
  const [result, setResult] = useState(null);
  const [error, setError] = useState("");
  function preview(raw = input) {
    setResult(null); setError("");
    try {
      if (raw.length > 100000) throw new Error("Snapshot exceeds 100,000 characters.");
      const data = JSON.parse(raw);
      if (!data || !Array.isArray(data.dependencies) || !Array.isArray(data.reviews) || data.reviews.length > 250 ||
          data.reviews.some(pr => !Number.isSafeInteger(pr?.number) || pr.number < 1) ||
          new Set(data.reviews.map(pr => pr.number)).size !== data.reviews.length)
        throw new Error("Provide dependencies and reviews arrays with distinct, valid PR numbers.");
      const graph = dependencyPreview(data.dependencies);
      setResult({ graph, reviews: data.reviews.map(pr => {
        const route = triageReviewQueue(pr);
        return { ...route, evidence: describeEvidence(pr, route.state) };
      }) });
    } catch (err) { setError(err.message); }
  }
  return <details className="panel">
    <summary>Preview dependencies and decisions</summary>
    <p>Manual, unverified snapshot — not live evidence. This preview never starts, approves, or merges work. Recheck sources before acting.</p>
    <p>Paste JSON with <code>dependencies</code> and <code>reviews</code> arrays. Missing or unknown evidence stays unresolved.</p>
    <label htmlFor="evidence-snapshot">Snapshot JSON</label>
    <textarea id="evidence-snapshot" rows="5" value={input} onChange={e => {setInput(e.target.value); setResult(null); setError("");}} />
    <div className="run-again-buttons">
      <button type="button" onClick={() => preview()}>Preview only</button>
      <button type="button" onClick={() => {
        const sample = JSON.stringify({ dependencies: sampleDependencies, reviews: [] }, null, 2);
        setInput(sample);
        preview(sample);
      }}>Try example</button>
    </div>
    {error && <p role="alert">{error}</p>}
    {result && <section aria-label="Manual preview results">
      <DependencyResults graph={result.graph} />
      <h3>Review routing</h3>
      {reviewBuckets.map(({ key, label }) => {
        const rows = result.reviews.filter(row => reviewBucket(row.state) === key);
        return <section key={key} aria-label={label}>
          <h4>{label} ({rows.length})</h4>
          {rows.length > 0 && <ul>{rows.map(row => <li key={row.pr}>PR #{row.pr}: {reviewAction(row.state)} — evidence: {row.evidence}</li>)}</ul>}
        </section>;
      })}
      <p>For the offline batch approval preview, see <code>docs/approval-preview.md</code>; it cannot merge.</p>
    </section>}
  </details>;
}
export function DependencyResults({ graph }) {
  return <>
      <h3>Sequence</h3>
      <p>{graph.bySequence.join(" → ") || "No sequence can be determined"}</p>
      <h3>Impact order</h3>
      <p>{graph.byImpact.join(", ") || "No actionable blockers in this snapshot"}</p>
      <ul>{graph.rows.map(row => <li key={row.id}>
        <strong>{row.id}</strong> — {row.state === "resolved" ? "Resolved" : row.state === "unknown" ? "Evidence unknown" : row.dependencyClear ? "Prerequisites clear" : "Blocked"}; Blocked by: {row.blockedBy.map(b => `${b.id} (${b.type}, ${b.state})`).join(", ") || "none recorded"}; sequence: {row.sequence ?? "unknown"};
        unblocks now: {row.unblocksNow.join(", ") || "none"}; helps unblock: {row.helpsUnblock.join(", ") || "none"}.
      </li>)}</ul>
  </>;
}

function describeEvidence(row, state) {
  const head = /^[a-f0-9]{40}$/.test(row.head || "") ? row.head.slice(0, 8) : "unknown head";
  if (state === "merge_candidate") return `head ${head}, base ${row.base.slice(0, 8)}; matching READY and passing required checks supplied, not verified live`;
  return `${head}; ${row.review?.head === row.head && row.review?.result === "NOT READY" ? "matching not-ready verdict supplied" : "review evidence unverified"}`;
}


function reviewAction(state) {
  return ({
    owner_decision: "Confirm the recorded decision or review cap",
    builder_conflict: "Resolve the conflict on the existing PR",
    builder_fix: "Address the exact-commit review findings",
    builder_follow_up: "Continue approved work on the existing PR",
    merge_candidate: "Merge candidate in this preview; no merge will run",
    wait_dependency: "Wait for the prerequisite",
    verify_merged: "Verify what shipped; don't rerun",
    inspect_pr: "Verify PR status",
    verify_evidence: "Verify evidence before acting",
  })[state];
}
