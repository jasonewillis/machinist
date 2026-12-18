import React, { useEffect, useRef, useState } from "react";
import { api } from "./api.js";

const messages = {
  verify_merged: "GitHub reports merged. Verify the shipped result.",
  open_pr: "Review the existing PR. No new job is needed to inspect it.",
  draft_pr: "GitHub reports a draft. Check its status.",
  closed_unmerged: "GitHub reports closed without merge. Verify why.",
  target_branch_changed: "The target branch differs from the job record. Verify it before acting.",
};
const sha = /^[a-f0-9]{40}$/;

// This result is navigation evidence, never approval or dependency authority.
export function currentJobEvidence(result, ticket, now = Date.now()) {
  const validUntil = Date.parse(result?.valid_until);
  if (result?.status !== "observed" || !result.pr ||
    String(result.repository || "").toLowerCase() !== ticket.repo?.toLowerCase() ||
    result.pr.number !== ticket.pr_number || !sha.test(result.pr.head_sha) ||
    !sha.test(result.pr.base_sha) || !Number.isFinite(validUntil) ||
    validUntil <= now || validUntil - now > 30_000)
    return null;
  return result;
}

export function JobEvidence({ ticket }) {
  const [result, setResult] = useState(null);
  const [status, setStatus] = useState("");
  const request = useRef(null);
  useEffect(() => () => request.current?.abort(), []);
  useEffect(() => {
    if (!result) return;
    const timeout = setTimeout(() => {
      setResult(null);
      setStatus("Observation expired. Refresh the linked PR.");
    }, Math.max(0, Date.parse(result.valid_until) - Date.now()));
    return () => clearTimeout(timeout);
  }, [result]);

  async function refresh() {
    if (request.current) return;
    const controller = new AbortController();
    request.current = controller;
    setResult(null);
    setStatus("Checking GitHub…");
    try {
      const next = await api(`/api/v1/tickets/${encodeURIComponent(ticket.id)}/evidence`, { signal: controller.signal });
      if (controller.signal.aborted) return;
      const current = currentJobEvidence(next, ticket);
      setResult(current);
      setStatus(current ? "" : "Current PR evidence unavailable. Verify the source before acting.");
    } catch {
      if (!controller.signal.aborted) setStatus("Current PR evidence unavailable. Verify the source before acting.");
    } finally {
      request.current = null;
    }
  }

  return <div className="job-pr-evidence">
    <button type="button" className="link-button" disabled={status === "Checking GitHub…"} onClick={refresh}>Check linked PR now</button>
    <p role="status" hidden={!status}>{status}</p>
    {result && <div aria-label="Current GitHub observation">
      <p>{messages[result.reason] ?? messages[result.next] ?? "Verify the current PR before acting."}</p>
      <p>GitHub head <code>{result.pr.head_sha.slice(0, 8)}</code>; base <code>{result.pr.base_sha.slice(0, 8)}</code>.</p>
      <p>Owner approval and dependencies are not verified here.</p>
    </div>}
  </div>;
}
