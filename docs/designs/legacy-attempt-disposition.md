# Explicit legacy attempt disposition (draft, #17)

The closed-source projection already keeps historical failure separate from
successful delivery. It cannot infer the failure time of legacy tickets from
mutable PR metadata. For two observed cases the authenticated closure event had
no merge commit/source, and the replacement PR had no closing issue reference.
Cross-references and comment prose are not authoritative replacements.

This first slice is an inactive, pure decision contract only. It introduces no
route, persistent receipt, database migration, GitHub read, UI state, or live
disposition. It will not move existing board cards. Review this contract before
adding a trusted receipt writer or using it in a response.

## Contract

An existing authenticated admin, using the existing RBAC boundary, must
explicitly attest to a replacement relationship for the exact failed attempt
(or explicitly retire a non-work intake). Record actor identity, time, rationale,
ticket ID, canonical repository/source issue URL and number, old branch and PR,
expected source state/reason and exact closure time, latest immutable run ID, failure generation, and kind. No authority is obtained
from a ticket, PR body, comment, caller-supplied role, or arbitrary JSON. The
future receipt writer must derive actor identity from the authenticated admin;
the pure helper accepts only receipts already verified by that boundary.

For replacement, also record exact expected replacement PR, squash/merge SHA
and base branch. The receipt's relationship assertion is from the operator,
not a claim that GitHub links the issue to the replacement. Independently read
the same repository's current issue disposition, linked old PR's exact state,
all PRs on the old job branch, and replacement's merged state/commit/base; fail
closed on mismatch, truncation, error or unknown. For replacement, a linked old PR must exist and be closed
(unmerged); a retirement with no linked old PR is permitted; the replacement must be merged; an open job-branch PR refuses.
The expected base must match the attempt's configured base. A wrong-target
legacy main attempt whose work was later accepted on staging cannot use this
replacement kind. A future, separately reviewed **scope retirement** receipt
would name the exact old wrong-target attempt, the explicitly accepted staging
target and exact merged replacement, and retain both branch identities; it
would retire the old attempt rather than claim main delivery. This helper
intentionally refuses cross-base replacements. A receipt cannot
authorize a merge or establish deployment. A retired non-work intake may have
an open source, but requires the same exact current source/branch/attempt checks
and no replacement evidence. Both require a complete current ordered run
inventory, no queued/working/unknown run, and an exact last run ID. A terminal
successful runner may still have a failed ticket after shipping failed. No-run
legacy cases stay active pending an explicit separate contract.

Bind the fresh observation to the current SourceClosureIdentity and latest
run. Observe after the receipt and no more than five minutes ago; reject
future dates. An observed current contradiction (including reopen/change), auth reload,
new run, generation or identity change invalidates projection. The helper
compares fresh current state, not permanent revocation: a source reclose
with a different recorded closure time refuses, but a closed old PR reopened
and reclosed or retired-open source closed and reopened between observations
may not be detectable. Before live integration, separately review whether
a transition/version identity is needed to revoke prior receipts permanently. The future reader must acquire authenticated
evidence through the configured repo, reuse #14–16 bounded cache and auth
generation, and ensure final attempt/run CAS when publishing the snapshot.
No reliance on mutable updated_at for historic failure chronology.

The output is only a disposition result, never a Ticket state transition.
Preserve failure/spend/run history and raw statistics. In the follow-up
integration, List, detail and Board use the same verified snapshot and
separate historical projection. Show clear provenance, actor attestation and
replacement link, not Done; stale evidence returns Failed. Do not add a
scheduler, paid call, bypass, deployment or automatic receipt writer.

## Acceptance of this slice

Synthetic table tests cover exact receipt and evidence matches, missing or
mismatched fields, stale/future observations, open/reopened source or old PR,
new branch PR, new or active run, changed generation, other repository, wrong
base or merge SHA, missing actor and retired non-work intake. Assert original
ticket/run state and spend remain unchanged. Unknown evidence stays active. A replacement with no linked old PR is refused;
non-work retirement without an old PR remains possible with complete evidence.

Actual admin receipt persistence, authenticated GitHub replacement reads,
read-only list/detail/board integration and PostgreSQL/SQLite tests are
intentionally separate reviewable slices; none is implemented here.
