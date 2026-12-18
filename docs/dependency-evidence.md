# Evidence for a dependency preview

The dependency adapter is used by the authenticated, read-only Jobs view.
The adapter itself has no network, schedule, or approval authority. It returns
the typed records consumed by the [dependency preview](../examples/dependency-preview/README.md).

## Trust boundary

An integration should opt in separately for each authorized repository. Read a
versioned JSON declaration from **operator-controlled settings**, outside any
job worktree. The caller must authorize the viewer and limit the declaration
and provider lookup to that repository before parsing. Do not pass request
bodies, issue descriptions, comments, labels, agent prompts, or a PR's files
to the declaration parser, even if they look like valid JSON. Version 1 does
not support cross-repository references.

Example declaration:

```json
{
  "version": 1,
  "repository": "example/team",
  "nodes": [
    {
      "id": "pr:507",
      "match": "revision",
      "head_sha": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      "base_sha": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
      "base_ref": "refs/heads/main",
      "prerequisites": ["decision:spec-amendment"]
    },
    {
      "id": "pr:511",
      "match": "identity",
      "prerequisites": ["pr:507"]
    },
    {
      "id": "decision:spec-amendment",
      "prerequisites": []
    }
  ]
}
```

Each PR must explicitly choose either **identity** (the same numbered PR
merging is sufficient) or **revision** (the authenticated head SHA, base SHA
and canonical target branch must also match). A missing or unknown mode
never falls back to identity. IDs are repository-local, not globally unique.
The parser accepts one object, up to 64 KiB, with at most 250 nodes and 1,000
prerequisite links. Unknown fields, invalid identifiers and repeated
declarations fail validation. Missing prerequisite declarations remain
unresolved rather than being silently discarded.

## Resolving a preview

Pass the adapter observations constructed by the server after a successful
authenticated PR read. Each carries the scoped repository, PR number, provider
state, exact head and base SHAs, short target branch, and read time. The adapter
normalizes the provider short branch to a full heads ref, and an observation is
usable for at most 30 seconds. A cache timestamp, an HTML link, or checks
passing are not proof of a merge. Missing, conflicting, stale, incomplete,
unmerged, retargeted, and wrong-revision observations never clear a blocker.
An observed merged PR with an unresolved declared prerequisite also stays
unresolved. Cycles cannot clear.

A declared owner decision remains unknown in v1. The persisted ticket gate
history does not identify the exact decision instance named by the declaration
once that gate has closed; matching a generic gate or parsing a comment would
risk clearing the wrong thing. Only add a resolver for those decisions once
there is a stable, authenticated decision record to bind to.

Nothing here can approve, merge, retry, close or dispatch work. In particular,
checking all dependencies is not the same as a job being ready to execute.

### Optional Jobs integration

A control-plane operator may opt in by adding a JSON string to their
operator-owned `config.yaml` under `github.job_dependencies`. The key
must also appear in `github.repositories`. For example:

```yaml
github:
  repositories:
    - team/repo
  job_dependencies:
    team/repo: |
      {"version":1,"repository":"team/repo","nodes":[
        {"id":"pr:10","match":"identity","prerequisites":[]},
        {"id":"pr:11","match":"identity","prerequisites":["pr:10","decision:spec"]},
        {"id":"decision:spec","prerequisites":[]}
      ]}
```

After configuration reload, choose the repository in **Jobs → Check
configured dependencies** and select **Refresh dependency evidence**.
Machinist checks up to 12 explicitly declared PRs in that repository with its
already configured GitHub credential. Optionally select **Refresh while this
panel is open** to repeat the same read every 25 seconds in a visible tab.
This is off by default, not saved, and does not run headlessly. Results expire within 30 seconds. If an observation is missing, ambiguous, or
doesn't match a declared revision, it remains unknown. A PR cleared in this
display is not authority to approve, retry, or merge anything.

No provider can currently map `decision:*` to a stable, authenticated
operator decision instance, so those nodes stay unknown even if a generic
workflow gate was approved. Do not omit a real decision merely to make a PR
look ready; explicitly declare it. No repository is opted in by installation.
