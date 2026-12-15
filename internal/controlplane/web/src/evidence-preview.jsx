import React, { useState } from "react";
import { dependencyPreview } from "../../../../examples/dependency-preview/plan.mjs";
import { triageReviewQueue } from "./job-triage.js";

// Manual snapshots are never an authorization or a claim of current state.
export function EvidencePreview() {
  const [input, setInput] = useState("");
  const [result, setResult] = useState(null);
  const [error, setError] = useState("");
  function preview() {
    setResult(null); setError("");
    try {
      if (input.length > 100000) throw new Error("Snapshot exceeds 100,000 characters.");
      const data = JSON.parse(input);
      if (!data || !Array.isArray(data.dependencies) || !Array.isArray(data.reviews) || data.reviews.length > 250 ||
          data.reviews.some(pr => !Number.isInteger(pr?.number) || pr.number < 1))
        throw new Error("Provide dependencies and reviews arrays with valid PR numbers.");
      const graph = dependencyPreview(data.dependencies);
      setResult({graph, reviews: data.reviews.map(triageReviewQueue)});
    } catch (err) { setError(err.message); }
  }
  return <details className="panel">
    <summary>Preview dependencies and decisions</summary>
    <p>Manual, unverified snapshot — not live evidence. This preview never starts, approves, or merges work. Recheck sources before acting.</p>
    <p>Paste JSON with <code>dependencies</code> and <code>reviews</code> arrays. Missing or unknown evidence stays unresolved.</p>
    <label htmlFor="evidence-snapshot">Snapshot JSON</label>
    <textarea id="evidence-snapshot" rows="5" value={input} onChange={e => {setInput(e.target.value); setResult(null); setError("");}} />
    <button type="button" onClick={preview}>Preview only</button>
    {error && <p role="alert">{error}</p>}
    {result && <section aria-label="Manual preview results">
      <h3>Sequence</h3>
      <p>{result.graph.bySequence.join(" → ") || "No verified sequence in this snapshot"}</p>
      <h3>Impact order</h3>
      <p>{result.graph.byImpact.join(", ") || "No actionable blockers in this snapshot"}</p>
      <ul>{result.graph.rows.map(row => <li key={row.id}>
        <strong>{row.id}</strong> — Blocked by: {row.blockedBy.map(b => `${b.id} (${b.state})`).join(", ") || "none recorded"}; sequence: {row.sequence ?? "unknown"};
        unblocks now: {row.unblocksNow.join(", ") || "none"}; helps unblock: {row.helpsUnblock.join(", ") || "none"}.
      </li>)}</ul>
      <h3>Needs You routing</h3>
      <ul>{result.reviews.map((row, index) => <li key={index}>PR #{row.pr}: {row.state.replaceAll("_", " ")} — evidence: {dataEvidence(input, index)}</li>)}</ul>
      <p>For the offline batch approval preview, see <code>docs/approval-preview.md</code>; it cannot merge.</p>
    </section>}
  </details>;
}
function dataEvidence(input, index) {
  const row = JSON.parse(input).reviews[index];
  const head = /^[a-f0-9]{40}$/.test(row.head || "") ? row.head.slice(0, 8) : "unknown head";
  return `${head}; ${row.review?.head === row.head && row.review?.result === "NOT READY" ? "matching not-ready verdict supplied" : "review evidence unverified"}`;
}
