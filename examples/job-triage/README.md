# Read-only job triage pilot

Run from the repository root:
`node examples/job-triage/report.mjs < examples/job-triage/fixture.json`

The fixtures are anonymized queue shapes, not live data. This is a report-only
way to verify the decision labels before they enter the Jobs UI. It does not
contact GitHub or start work, and cannot issue approvals, retries or merges.
Normalize only trusted, current facts into inputs; exact-head evidence gates
the spec-approval message. Missing evidence produces no action authorization.
