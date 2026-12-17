# Machinist: verify before retrying

**Goal:** Don’t spend tokens recreating work that already exists or attempting a repair Machinist can’t publish. Apply the same check to a manual retry and an automatic PR Steward retry.

**Status: proposed.** The current patch tightens read-only routing and proves the existing retry admission and runner handoff holds. It does not implement workflow-path preflight, automatic Publish recovery, a new merge policy, or new agent dispatch.

## Inputs and timing
Read the job's repository, saved target branch, job branch, linked PR, and any saved clean commit. Compare them with fresh GitHub evidence. Never pick a PR by title or assume the default branch is the right target for an existing PR. Check before dispatch; if the head, target, or hold changes before publishing, stop and recheck.

## Decision rules
| Verified evidence | Next action |
|---|---|
| The matching PR merged into the expected target | Reconcile to Done; don’t rerun. Done means merged, not deployed. |
| The matching PR is open with no specific fix to make | Continue on that PR; don’t start a new build. |
| The matching PR has a conflict or a failed check | Repair only that blocker, on the same PR. Start only if its target and head match and the preflight below passes. |
| No PR, but the saved clean commit exactly matches the pushed job branch | Resume at Publish only after confirming the intended target and that no PR exists. Don’t rerun the model. |
| PR closed without merging, branch or target mismatch, GitHub status unknown, or evidence missing | Stop. Show which fact is missing or disagrees. Don’t retry or mark Done. |
| Approval or hold is outstanding | Preserve the hold. Show the exact decision and who owns it. Don’t retry around it. |

**Repair preflight:** Before invoking a model, compare the PR head with its verified base and inspect the candidate update in a disposable checkout. Check both the existing PR changes and changes the repair would bring in, relative to the remote branch being pushed. If it would add, change, rename or delete a file under `.github/workflows/` and the publisher lacks workflow permission, block the run. If the check can’t determine the changed paths or verify the required permission, stop rather than guess. Recheck the actual outgoing diff before push. Never grant permissions or push to test them.

**On the card:** Show the concrete blocker, evidence, next action and owner. Example: “No retry: job target resolves to `main`; PR #42 targets `release/example`.” On a verified permission block: “Publish blocked: this update changes a GitHub workflow; the app can’t push it. Preserve the patch for an authorized maintainer.” A missing spec approval is a separate blocker: record who approved the named amendment and link evidence the reviewer can verify.

## Acceptance tests
1. Replay #42’s target mismatch through both retry paths: **zero runner assignments, zero model calls, no push**.
2. With matching branches, a repair that would change a workflow is blocked without permission. A permitted ordinary repair can continue on the same PR. Unknown evidence blocks rather than falls through.
3. A merged PR causes no rerun; an open PR creates no duplicate; a verified pushed commit resumes Publish only. Ticket/PR identity or approvals changing mid-flight stop the action.
4. Replay the failed-card sample read-only. Report counts by outcome and wrong redirects. Track actual duplicate starts avoided and successful recoveries separately after release.
