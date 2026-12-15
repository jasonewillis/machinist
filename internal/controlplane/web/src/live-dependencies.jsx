import React, { useCallback, useEffect, useRef, useState } from "react";
import { dependencyPreview } from "../../../../examples/dependency-preview/plan.mjs";
import { api } from "./api.js";
import { DependencyResults } from "./evidence-preview.jsx";

const statuses = {
  declaration_not_configured: "No operator dependency declaration is configured for this repository.",
  repository_not_configured: "This repository is no longer configured.",
};

export function LiveDependencies({ repositories }) {
  const [chosen, setChosen] = useState("");
  const [expanded, setExpanded] = useState(false);
  const repository = repositories.includes(chosen) ? chosen : "";
  if (!repositories.length) return null;
  return <details className="panel" onToggle={event => setExpanded(event.currentTarget.open)}>
    <summary>Check configured dependencies</summary>
    <p>Read an operator-defined dependency graph and check its declared PRs on GitHub. Owner approvals remain unverified; nothing will be started or merged.</p>
    <label htmlFor="dependencies-repo">Dependency repository</label>
    <select id="dependencies-repo" value={repository} onChange={e => setChosen(e.target.value)}>
      <option value="">Choose a repository</option>
      {repositories.map(repo => <option key={repo}>{repo}</option>)}
    </select>
    {repository && <DependencyLookup key={repository} repository={repository} expanded={expanded} />}
  </details>;
}

function DependencyLookup({ repository, expanded }) {
  const [shown, setShown] = useState(null);
  const [status, setStatus] = useState("");
  const [auto, setAuto] = useState(false);
  const request = useRef(null);
  useEffect(() => () => request.current?.abort(), []);
  useEffect(() => {
    if (!shown) return;
    const timeout = setTimeout(() => {
      setShown(null);
      setStatus("Observation expired. Refresh to recheck dependencies.");
    }, Math.max(0, shown.expiry - Date.now()));
    return () => clearTimeout(timeout);
  }, [shown]);

  const refresh = useCallback(async () => {
    if (request.current) return;
    const controller = new AbortController();
    request.current = controller;
    setShown(null);
    setStatus("Checking declared PRs…");
    try {
      const result = await api(`/api/v1/job-dependencies?repo=${encodeURIComponent(repository)}`, { signal: controller.signal });
      if (controller.signal.aborted) return;
      const expiry = Date.parse(result?.valid_until);
      const remaining = expiry - Date.now();
      if (result?.status === "observed" && String(result.repository || "").toLowerCase() === repository.toLowerCase() &&
          remaining > 0 && remaining <= 30_000) {
        setShown({ graph: dependencyPreview(result.rows), expiry });
        setStatus("");
      } else {
        setStatus(statuses[result?.status] || "Current dependency evidence unavailable.");
      }
    } catch {
      if (!controller.signal.aborted) setStatus("Current dependency evidence unavailable.");
    } finally {
      request.current = null;
    }
  }, [repository]);

  useEffect(() => {
    if (!auto || !expanded) return;
    const refreshIfVisible = () => {
      if (document.visibilityState !== "hidden") void refresh();
    };
    refreshIfVisible();
    const interval = window.setInterval(refreshIfVisible, 25_000);
    return () => window.clearInterval(interval);
  }, [auto, expanded, refresh]);

  return <>
    <button type="button" disabled={status === "Checking declared PRs…"} onClick={refresh}>Refresh dependency evidence</button>
    <label><input type="checkbox" checked={auto} onChange={event => setAuto(event.target.checked)} /> Refresh while this panel is open</label>
    {status && <p role="status">{status}</p>}
    {shown && <section aria-label="Configured dependency results">
      <p>GitHub observation for {repository}. Unknown or stale prerequisites cannot unblock anything.</p>
      <DependencyResults graph={shown.graph} />
    </section>}
  </>;
}
