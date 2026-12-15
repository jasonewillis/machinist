# Triage jobs without restarting them

A failure is a state, not an instruction to rerun. A mixed queue can contain a
linked PR, a permission or approval hold, a recoverable timeout, and an unknown
failure. Treating those the same queues duplicate work or spends agent time
without changing the outcome.

## Operator flow

    Jobs list: filter by repository and job state
        └─ Triage: Status → Risk (highest first) → Updated (newest first)
             ├─ Failed → read the recovery plan
             │    ├─ Linked PR or known hold → work on that blocker
             │    ├─ Stored eligible timeout → explain the change, then explicitly retry
             │    └─ Unclear or exhausted → editable investigation draft, no dispatch
             └─ Needs you → inspect the existing PR or gate

Status answers **what kind of action is needed**. Risk answers **what deserves
attention first within that group**. Updated breaks ties so a new development
doesn't hide behind older items of equal risk. Unrated is not low risk, and CI
success is not approval. This helps an operator work through a queue without
switching filters or repeatedly sorting. The preset applies to the current
page, like existing header sorts; filter to narrow long queues. It is not
specific to any repository or pipeline.

The recovery plan is assembled from recorded job state and uses no model calls.
Viewing it does not queue a job. A checkpoint alone is not permission to
rerun, and the runner must still verify the saved checkout. The offline
[approval preview](approval-preview.md) similarly groups supplied evidence
without approving or merging anything. It is currently a CLI preview, not a
bulk-merge action in the Jobs screen.

### Check the linked PR now

In the Jobs List, **Check linked PR now** explicitly fetches GitHub's state,
draft flag and exact head and base revisions for one linked PR. It works
only for signed-in readers and repositories currently in
`github.repositories`. It reuses the control plane's existing GitHub
authentication and is not called by normal list polling. The result lasts
30 seconds; missing, mismatched or stale data returns unknown. It does not
update the job, dispatch work, approve or merge anything.

A fresh GitHub PR state is navigation evidence only. The control plane does
not have authenticated exact-ref evidence for the customer's independent
review decision, approval, or cross-PR dependency declarations. Existing
trigger relationships record how a job was started, not what approval or
issue must clear. This lookup leaves those signals unknown and separate
from the manual snapshot preview; it does not infer them from comments,
branch names or successful CI.
