# Preview merge approvals

When every PR gets a merge card, the operator has to sort out whether a
job is still waiting on checks, blocked on stale evidence, actually
needs signoff, or is already eligible. This preview counts those cases
without changing live jobs or GitHub settings. It runs locally with no
network or credentials. It is not an approval command or a merge gate.

```sh
go run ./cmd/machinist approval-preview < docs/examples/approval-preview.json
```

The sample should report 1 auto candidate, 2 batch candidates, 2 blocked,
1 separate approval, and 2 potentially avoided clicks. The estimate
compares one click per eligible PR with zero clicks per auto candidate
and one click for all batch candidates combined. It does not include
separate approvals or estimate time saved.

## Evidence contract

The input is one JSON document (see the sample) for one repository. It
is supplied locally by the operator. A future integration must obtain
these facts from authenticated sources; do not turn self-reported PR
text, arbitrary labels, agent output, or this JSON report into a merge
authorization.

- Use a versioned per-repository policy. `auto_paths` is an explicit
  allowlist of exact paths and directory prefixes ending in `/`. No
  wildcard matching. An empty list produces no auto candidates.
- Set `state` to `open_ready` only for open, non-draft PRs. Report
  `mergeability: clean` only after resolving it; unknown stays blocked.
- Supply full lowercase Git head/base SHAs. Review result `ready`
  requires a verified independent reviewer on the exact refs.
  Checks result `passed` means all authoritative required checks were
  verified against that head/base combination, not "some checks passed."
  Leave any unavailable field unset so the PR is blocked.
- `hold` is explicit: `none`, `owner` (merge signoff can be grouped),
  `separate` (e.g. spend/operations or sensitive policy decisions),
  or `blocked` (ineligible irrespective of click). Unknown blocks.
- Mark `paths_complete` only with the entire diff inventory, including
  both names of renames. Workflow and CODEOWNERS changes are never
  eligible for batch signoff, even if the allowlist covers their path.
  Other project-specific sensitive changes must be indicated as a
  separate or blocked hold by the operator. This preview does not
  inspect the contents of files or independently establish policy.

Output gives stable reason codes, refs, and counts without reproducing
changed paths, raw logs, reviewer text, or job prompts. A PR receiving a
new commit, changing base, losing a check, or acquiring a hold has to be
classified again. The command has no write or merge path and does not
change the existing PR Steward or auto-merge settings.

## Possible next step after a measured pilot

Only if a preview confirms the distinction is reliable, add a UI that
shows batchable PRs and allows unchecking any row. Persist an authorized
operator's selection as separate, repository/head/base/policy-bound
decisions. Recheck one PR at a time with fresh evidence and use only
GitHub's protected merge path. A stale row should be skipped with a
reason without holding back the rest. Leave separate approvals and
default behavior alone. That executor and UI are deliberately outside
the preview.
