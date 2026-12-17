# Job recovery and review routing

## Outcome

A job's status is not its next action. Show what the operator can do
without restarting work that has already shipped, has a pull request, or
is waiting on a decision. Keep the queue's history intact. Everything
below applies across repositories and pipelines; repository policy and
verified repository observations supply the details.

## Three separate questions

| Question | Input | Output |
| --- | --- | --- |
| Where did it stop? | Job state and recorded run | Failed or Needs you, with reason |
| What has to happen first? | Typed prerequisites and observed state | Blocked by, sequence, immediate and partial unlocks |
| Do I have to do it? | Independent review, required checks, explicit holds, and an exact-ref match | Builder follow-up, wait, owner decision, or verify evidence |

For a failed job, a verified merged PR routes to verifying what shipped;
a verified open PR routes to continuing there. Ambiguous failures open
a bounded, editable investigation draft that proposes a verifiable
close-or-fix outcome. The draft has no model call and no dispatch action.

An operator snapshot is for dry runs. Any subsequent live evidence
integration must verify the source, PR head and base, policy, and
freshness, and must distinguish owner decisions, CI, and PR dependencies.
Unverified input never turns a hold into approval. Rechecking downstream
work refreshes readiness only, not jobs or merges.

## Exceptions preview

Keep every review visible and group by its next actor: explicit decisions,
factory follow-up, waiting/already shipped, or evidence to verify. An owner hold
or review cap takes priority; a dependency must clear before the builder acts.
Do not assign unknown evidence to the owner simply because it is missing.
A routine merge candidate appears only in the read-only preview after policy,
risk, exact-head review, exact-head-and-base checks that actually ran, and
conflict/hold evidence all agree. No scheduling, approving or merging occurs.

## Batch boundary

Approving a displayed batch is not authority for another PR, ref, or
policy. Before a future write action, re-read those selected PRs only,
verify the same refs, review, required checks, policy, and holds, and
exclude anything stale. A change should not reopen unrelated reviews.
A merge that advances a shared base may invalidate later candidates in
the same batch. The preview and snapshot rechecks in this work perform
no writes. An eventual executor needs separate authorization and must
enforce this invariant immediately at execution time.

## Rollout gate

Old client paths must not restart a failed job around the recovery
checks, and an older runner must not be assigned a checked recovery
it cannot enforce. Test current and older clients against the same
server with SQLite and PostgreSQL where applicable. Run the full suite
and review the exact candidate before requesting production approval.

## First guard: linked rerun admission and dispatch

A full, ordinary rerun cannot replace a linked open or merged PR. UI,
legacy HTTP and MCP reruns use the same bounded read and a ticket
generation check under the existing store transaction. The current linked-job recovery flow routes to the PR rather than
resuming a checkpoint. Explicit same-PR continuations such as an
authorized reply or reviewed gate resume remain distinct from a rerun;
all existing recovery and hold checks continue to apply. Unknown, closed,
repo/branch-mismatched or unreachable links are not permission to start.
Unlinked new jobs do not make this lookup. A clearly new scope is not a
generic rerun.

For any claimed agent run with a linked PR, the control plane rechecks
before handing work or credentials to the runner, including older runner
clients. A refusal withdraws only that claim, preserves prior work and
delivery state, and lets the existing PR observer record the merge; it
does not attempt to merge or synthesize a worker failure. GitHub remains
the authority for the follow-up write, and the claim check is not a
remote lock or a new approval mechanism.
