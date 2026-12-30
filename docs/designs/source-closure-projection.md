# Closed-source history in Jobs

A failed attempt and the disposition of its source task are different
facts. When a replacement PR delivers the task, or the owner explicitly
retires the task, the original failed attempt should not occupy the
operator's active Failed queue forever.

Jobs groups these attempts under **Closed source** only when authenticated
GitHub reads establish all of the following:

- The job originated from a canonical issue in its own configured repository;
  a pull request, mismatched issue, arbitrary URL or ambiguous response is
  not evidence.
- The issue is currently closed as completed or not planned, and the
  closure is at least as recent as the recorded failed attempt.
- The exact Machinist job branch has no open PR. If a linked PR was
  recorded, the branch lookup includes that same PR. A failed job with
  an open or unknown linked PR remains actionable.

The original attempt, failure, PR linkage, spend and run history do not
change. A closed-as-completed issue is the tracker disposition; it does
not establish that the original attempt succeeded, or that a particular
replacement PR shipped or deployed. Closed source has its own Board column,
List filter and count; it is never counted as Done. Unknown, expired,
refused, mismatched and reopened source evidence remains in Failed.
Review jobs, approval holds, running jobs and all underlying retry,
merge and dispatch policies are unchanged.

The Jobs API opts into the projection with `reconcile=1`. Evidence is
cached in memory for up to five minutes and failed lookups for one minute.
There is one bounded refresh at a time, at most 12 candidates per refresh,
within the existing GitHub lookup concurrency and timeout. Concurrent
reconciled requests wait up to five seconds for the active refresh; if
that wait expires or is cancelled, the API returns a pending 503 without
counts. A batch that leaves eligible candidates unobserved also returns
pending until subsequent polls settle the remaining evidence. Parent-
cancelled lookups do not populate the failure cache; auth/repository
generation changes invalidate the whole snapshot. A settled negative keeps
the exact ticket active even after its retry deadline; it is never fresh
closure evidence. Unread and expired positive observations take priority
over expired negative retries, so repeated failures cannot starve older
candidates. The cache retains up to 200 observation markers per repository
and checks ticket identity and generation on every read. Jobs retains its last verified snapshot with an explicit
pending notice and disables actions on those counts until a successful
refresh. No partially refreshed projection is published as authoritative
counts. The 200 most
recent failed GitHub candidates in the selected repository/source scope
are eligible for lookup; older or unverified attempts stay active rather
than being hidden. A newer ticket generation cannot reuse an old
observation. No issue or PR text is interpreted as evidence, and no
GitHub or database write occurs.
