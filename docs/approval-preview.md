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
  `batch_paths` is an explicit second allowlist for additional batchable
  paths. Anything outside both lists needs individual handling. An owner
  hold does not override these path boundaries.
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
  both names of renames. Truncated provider listings are not complete.
  All `.github/` and CODEOWNERS changes are excluded from auto and
  batch eligibility, even if the allowlist covers their path.
  Other project-specific sensitive changes must be indicated as a
  separate or blocked hold by the operator. This preview does not
  inspect the contents of files or independently establish policy.

The report marks its evidence operator-supplied and unverified. It
checks internal consistency, not current GitHub state. It shows the first
technical blocker and preserves any separate operator hold alongside it.
Output gives stable reason codes, refs, and counts without reproducing
changed paths, raw logs, reviewer text, or job prompts. A PR receiving a
new commit, changing base, losing a check, or acquiring a hold has to be
classified again. The command has no write or merge path and does not
change the existing PR Steward or auto-merge settings.

## Recheck a selected batch

```sh
go run ./cmd/machinist approval-preview recheck < docs/examples/approval-recheck.json
```

Pass one JSON object with `shown` (the snapshot the operator saw),
`current` (fresh evidence for the selected PRs), and `selected` (their
unique PR numbers). Supply the canonical target branch as `base_ref`
(e.g. `refs/heads/main`) in both snapshots. The repository, policy version
and effective allowlists must agree. The original PR must have been a
batch or auto candidate. The recheck compares head SHA, base SHA, target
branch, hold and changed-path evidence, and evaluates the latest independent
review, required checks, mergeability and policy. A new head or base is
held even if it already has fresh green checks. Each selected PR is reported
independently; missing evidence holds that PR. Unselected PRs are ignored
and can be omitted entirely from `current`.

The sample keeps #11 eligible and holds #12 because its head changed. This is
a report only, using operator-supplied evidence. It fetches nothing, reruns
nothing and neither records an approval nor merges. A future live caller
must read each selected PR from authenticated sources and revalidate again
at execution, accounting for a base change caused by an earlier merge.
