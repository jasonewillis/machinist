import React, { useEffect, useRef, useState } from "react";
import { api } from "./api.js";

const actions = {
  merged_pr: { title: "Verify the shipped change", guidance: "Check that the merged PR delivers what this job asked for. Don’t rerun it." },
  verify_merged: { title: "Verify the shipped change", guidance: "Check that the merged PR delivers what this job asked for. Don’t rerun it." },
  merge_conflict: { title: "Resolve merge conflict", guidance: "GitHub reports a conflict with the target branch. Fix it on the existing PR and recheck the new commit before merging." },
  open_pr: { title: "Open the PR’s checks", path: "/checks", guidance: "Address any failed check first. If checks pass, look for unresolved review feedback or a hold in the PR conversation." },
  draft_pr: { title: "Open the draft PR", guidance: "Check what is missing before requesting review. Continue work on that PR instead of starting a new job." },
  closed_unmerged: { title: "Read why the PR was closed", guidance: "Check whether another PR replaced it before deciding whether more work is needed." },
  target_branch_changed: { title: "Confirm the PR’s target branch", guidance: "Compare the branch shown on GitHub with the branch this job expected before continuing." },
};

function evidencePRLink(ticket) {
  const repository = /^([a-z\d][a-z\d-]*)\/([a-z\d_.-]+)$/i.exec(ticket.repo || "");
  if (!repository || [".", ".."].includes(repository[2]) || !Number.isSafeInteger(ticket.pr_number) || ticket.pr_number < 1) return "";
  return `https://github.com/${repository[1]}/${repository[2]}/pull/${ticket.pr_number}`;
}

function EvidenceNextStep({ ticket, result }) {
  const action = (Object.hasOwn(actions, result.reason) && actions[result.reason])
    || (Object.hasOwn(actions, result.next) && actions[result.next])
    || { title: "Open the PR and confirm its status", guidance: "The check didn’t establish what is blocking this job." };
  const link = evidencePRLink(ticket);
  return <div aria-label="Current GitHub observation">
    <p><strong>Next: </strong>{link ? <a href={link + (action.path || "")} target="_blank" rel="noreferrer">{action.title}</a> : action.title}</p>
    <p>{action.guidance}</p>
    <details><summary>What was checked</summary>
      <p>GitHub head <code>{result.pr.head_sha.slice(0, 8)}</code>; base <code>{result.pr.base_sha.slice(0, 8)}</code>.</p>
      {result.reason === "target_branch_changed" && <p>Expected <code>{ticket.base_branch}</code>; GitHub shows <code>{result.pr.base_ref}</code>.</p>}
      <p>Owner approval and dependencies are not verified here.</p>
    </details>
  </div>;
}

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
    {result && <EvidenceNextStep ticket={ticket} result={result} />}
  </div>;
}
