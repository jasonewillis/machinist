# Explicit legacy attempt disposition (draft, #17)

The closed-source projection already keeps historical failure separate from
successful delivery. It cannot infer the failure time of legacy tickets from
mutable PR metadata. For two observed cases the authenticated closure event had
no merge commit/source, and the replacement PR had no closing issue reference.
Cross-references and comment prose are not authoritative replacements.

The first slice (#18) defines the pure decision contract. The next bounded
preview slice adds a read-only admin endpoint, described below. Neither
persists a receipt, migrates a database, modifies ordinary Jobs GET views or
changes live cards. Review a durable receipt writer separately.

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
replacement kind. The explicit **scope retirement** preview receipt names the exact old wrong-target attempt, the explicitly accepted staging
target and exact merged replacement, and retain both branch identities; it
would retire the old attempt rather than claim main delivery. The same-base replacement kind intentionally refuses cross-base replacements;
only the distinct scope-retired kind allows them. A receipt cannot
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

Actual admin receipt persistence and normal shared Jobs board activation are
intentionally separate reviewable slices; neither is implemented here.


## Bounded admin-only preview slice

`POST /api/v1/tickets/{id}/disposition-preview` uses the existing full operator
scope (admin), never runner, read, or run-scoped tokens. It derives actor ID and
attestation timestamp from the authenticated principal and control plane clock,
not the caller. This is a **hypothetical, non-persisted** assertion, not approval
to write, retry, merge, release or mark Done. The body names the exact current
latest_run_id, issue_number, old_pr, original_base, source_closed_at,
replacement_pr, replacement_sha, replacement_base, rationale, and kind
(`replaced`/ `scope_retired`). Repository, source URL and job branch come
from the stored ticket; no caller-provided URL or credentials. No-PR and open
non-work retirements stay outside this preview (pure helper only).

The endpoint refuses nonlegacy ticket generations, missing runs, active runs,
existing unresolved gate/shipping holds, unknown or wrong current evidence.
It uses one bounded authenticated GitHub read group (issue closure, exact
unmerged old PR and branch, linked old PR also unmerged/closed in the
branch inventory, no open same-repo branch PR, exact merged
replacement SHA and base). Actual same-base replacement requires the persisted
original target. Different explicitly accepted target requires
`scope_retired`, with a distinct message: no shipment to the original target
is asserted. Fresh current state and auth generation are checked before and
after the existing Jobs projection. Refresh other projections before taking
the final explicit target observation; do not override a contradictory later
read. Time, source identity and latest run are
bound; no failure timestamp is inferred.

Return the actual existing read-only board and closed-source list projection
for the selected repository, using its normal reconciled closures and adding
only the verified candidate. The selected row remains failed with original
attempt, PR, runs and entries. The preview envelope explicitly distinguishes
both disposition kinds from success and names both bases and replacement SHA.
The ordinary GET board/list/detail do not retain the preview; there is no
parallel UI or persisted receipt. If the two view counts or selected current
ticket/run inventory disagree, refuse the entire preview. Other tickets are
not locked across separate read-only snapshots. Consumers must not display
this hypothetical envelope as adopted live board state.

The synthetic HTTP fixture migrates two fictional old failed attempts, one
same-base and one wrong-target, and compares real board, list and detail
projection counts while original state/spend/entries and ordinary board remain
unchanged. Negative checks cover actor spoof, scope, wrong identity/target,
reopened source/branch, contradictory merged branch PR vs closed REST PR,
unknown merge hash, contradictory merged/draft replacement, recorded gate hold,
new attempt during a delayed lookup, and mismatch. No real GitHub
queries, database or board changes, credentials or paid calls.

## Next durable slice (proposal, not approved or activated)

Use an existing full-admin-only application route that creates an explicit
receipt via the normal transactional store (never direct database edits).
Append actor/time, receipt ID, immutable attempt identity, source closure and
old PR closure event identity, both branches and exact replacement SHA; include
revocation/audit, no implicit status change. Decide permanent invalidation for
an intervening reopen/reclose using authenticated transition/version evidence
or an explicit operator reconfirmation; no inference from comments. Both
storage backends must agree. After a separate review of persistence and
revocation, normal read-only list/detail/board may consume fresh independently
verified receipts through the existing bounded #14–16 projection/cache with
run/attempt CAS. That is the activation slice; it needs tests showing counts,
history and revocation, not a live receipt or deployment implied by this draft.
