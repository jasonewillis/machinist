# Dependency preview

```sh
node examples/dependency-preview/report.mjs < examples/dependency-preview/fixture.json
node --test examples/dependency-preview/plan.test.mjs
```

Each record has a unique, source-scoped ID, a dependency type, its observed
state, and a complete list of prerequisites. Types include jobs, pull
requests, owner decisions, checks, and external blockers. The same input
always yields the same output. The preview does not fetch data or confer
approval. Verify an observation against the current PR revision, decision
record, or check before marking it resolved; stale data becomes unknown.

- **Sequence** places prerequisites before downstream work. Missing or
  unknown prerequisites and cycles leave the affected rows unsequenced.
- **Impact** ranks actionable prerequisites by immediate reach, then wider
  reach. **Unblocks now** counts open dependents with no other outstanding
  prerequisite. **Helps unblock** includes indirect dependents and work with
  other blockers. These are counts for the supplied graph only.
- **Dependency clear** is not merge or retry approval. A future Jobs
  integration should refresh trusted observations when a blocker changes and
  recompute the view. Comparing fresh snapshots emits only blocked-to-clear
  transitions; it never queues work.

Example: a spec decision → an existing PR → a downstream PR. Resolving the
spec decision makes the existing PR dependency-clear, not the downstream PR.
A separate job waiting on both the spec and CI still waits until both clear.
