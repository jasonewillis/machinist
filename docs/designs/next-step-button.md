# Engineering Spec: One next step per job

* **Author:** Claude, for Jason Willis
* **Status:** Approved (Jason, 2026-12-17, time not recorded, question card "Approve Machinist spec" naming docs/designs/next-step-button.md; line set by Claude on his instruction)
* **Date:** 2026-12-17
* **Baseline:** Jason's fork `jasonewillis/machinist`, `main` at `ccf7f2c`

--------------------------------------------------------------------------------

## Problem

Jason runs the factory from Machinist but finishes the work on GitHub. A job in **Review** shows `Needs you`, but not what to do. The verdict (Codex's P0/P1 list) is a GitHub comment, which Machinist does not read. The control plane has Approve, Deny and Run again, but no merge route. Merging, parking and re-checking all mean opening GitHub and reading comments. Jason wants one dashboard and one interface, and every recommendation to name its next step with the shortest path to do it.

## Goals

* Every job in **Review** shows exactly one recommended next step and one button for it.
* The job card shows why: the latest verdict, open P0/P1 counts and CI state, read from stored data, not typed by hand.
* The merge button squash-merges from Machinist, so Jason never opens GitHub to merge.

## Non-goals

* No new pipeline steps, no change to the auto-merge rules, no change to who reviews.
* No P2 handling. P2 findings never block.
* No editing of PR code or comments from the UI.

## Design

### 1. Read the verdict (slice 1)

`engine.CheckPRs` already polls each watched PR every minute. It also reads PR comments from the reviewer account, finds the newest comment that starts `VERDICT:` and stores: `verdict` (`READY` | `NOT READY`), `verdict_sha`, `p0`, `p1`, `p2` (from the `COUNTS:` line), and `parked` (the comment holds `PARKED:`). A PR with no verdict comment stores none and shows `No review yet`. Parsing is code and fixed; no AI reading.

### 2. Compute the next step (slice 2)

One function, `NextStep(job)`, returns a step and a reason from stored fields, first match wins:

| Condition | Next step | Button |
| --- | --- | --- |
| Job paused at a gate | Approve or deny the gate | **Approve** / **Deny** |
| Checks failed, steward retries used | Re-run the failing step | **Run again** |
| `parked` | Decide: change approach, rewrite spec, or re-check | **Open spec question** (see 4) |
| Verdict `NOT READY`, no run in progress | Wait for the fix run | none, shows `Fix queued` |
| `verdict_sha` is not the PR head | A new review is due | none, shows `Review pending` |
| Verdict `READY` at head, `p0 = 0`, `p1 = 0`, checks pass, branch not behind | Merge | **Squash and merge** |
| Anything else | State the blocker in one line | none |

### 3. Merge route (slice 3)

`POST /machinist/jobs/{id}/merge`, scope `run`, role `admin` or `member`. It re-reads GitHub at call time and refuses (409 with the reason) unless the Merge row above is true at that moment: verdict at the current head, `p0 = 0` and `p1 = 0`, all checks passing, PR mergeable. It squash-merges through `ghclient`, then runs the same path as an observed merge (`done`, `pr_state`, `on_merge` triggers). The UI shows the button disabled with the blocker text when the route would refuse.

### 4. Park means a question (slice 4)

When a job is `parked`, the card shows the open findings and three buttons: **Change approach**, **Rewrite spec**, **Re-check at head**. The choice is recorded as a job note and, for the first two, queues a spec-question job. It never starts a third review round by itself.

## Slices

Each is its own PR under the 200 changed-line budget, with tests that fail without the change.

1. Verdict reader and stored fields.
2. `NextStep` and the card text. No buttons yet.
3. Merge route with re-check, plus the button.
4. Parked buttons.

## Decisions

| Decision | Chosen | Instead of | Cost |
| --- | --- | --- | --- |
| Merge button | Enabled only on a clean verdict at the current head | Always enabled | A job with a stale verdict cannot be merged until reviewed again |
| Verdict source | Parse the reviewer's `VERDICT:` and `COUNTS:` lines | Ask Machinist to run the review | Depends on the reviewer keeping that comment format |
| Merge method | Squash | Merge commit | Matches Jason's example |

## Acceptance

| ID | Done when | How to check |
| --- | --- | --- |
| AC-1 | A PR with a `VERDICT: NOT READY ... COUNTS: P0=2 P1=1 P2=1` comment stores `NOT READY`, 2, 1, 1, and the sha | Unit test on the parser with the real comment from jwSystematicSEO#560 |
| AC-2 | Each row of the next-step table is a test row; no job returns two steps | Table test |
| AC-3 | Merge returns 409 with a reason when the verdict sha differs from the PR head, when p0 or p1 is above 0, when a check is red, and for a `viewer` token | Route tests against `fakegh` |
| AC-4 | A successful merge moves the job to `done` and fires `on_merge` once | Route test |
| AC-5 | A parked job shows no merge button and queues no review | Engine test |

## Open decisions

* Whether `VERDICT:` and `COUNTS:` stay the permanent comment format, or the reviewer should also write a structured check run. Does not block slice 1.
