package tickets

import (
	"context"
	"sort"
	"strings"
	"time"
)

// SourceClosure is observed tracker disposition for an exact failed attempt.
// It never alters the stored attempt, PR, merge or statistics.
type SourceClosure struct {
	SourceClosureIdentity
	ClosedAt time.Time
	Reason   string
}

// SourceClosureIdentity binds a tracker observation to both its job attempt
// and the PR/source identity queried. UpdatedAt still invalidates metadata
// changes; it no longer decides failure chronology for new attempts.
type SourceClosureIdentity struct {
	TicketID, Repo, SourceURL string
	IssueNumber, PRNumber     int
	UpdatedAt, FailedAt       time.Time
	FailureGeneration         int64
}

func (t Ticket) SourceClosureIdentity() SourceClosureIdentity {
	i := SourceClosureIdentity{TicketID: t.ID, Repo: t.Repo, SourceURL: t.SourceURL, IssueNumber: t.IssueNumber, PRNumber: t.PRNumber, UpdatedAt: t.UpdatedAt, FailureGeneration: t.FailureGeneration}
	if t.FailedAt != nil {
		i.FailedAt = *t.FailedAt
	}
	return i
}

func (i SourceClosureIdentity) Matches(t Ticket) bool {
	j := t.SourceClosureIdentity()
	return i.TicketID == j.TicketID && i.Repo == j.Repo && i.SourceURL == j.SourceURL && i.IssueNumber == j.IssueNumber && i.PRNumber == j.PRNumber &&
		i.UpdatedAt.Equal(j.UpdatedAt) && i.FailedAt.Equal(j.FailedAt) && i.FailureGeneration == j.FailureGeneration
}

// FailureCutoff returns the recorded failure transition, or the conservative
// last-update upper bound for legacy rows. No historical transition is inferred
// from free-text entries, timestamps on a linked PR or a runner's end time.
func (i SourceClosureIdentity) FailureCutoff() time.Time {
	if !i.FailedAt.IsZero() {
		return i.FailedAt
	}
	if i.FailureGeneration != 0 {
		// A new failure without its transition timestamp is incomplete.
		return time.Time{}
	}
	return i.UpdatedAt
}

// SourceClosureCandidateLimit bounds the candidate inventory and per-repo
// observation cache used by the Jobs projection.
const SourceClosureCandidateLimit = 200

// SourceClosureCandidates is bounded independently of List pagination and
// quick filters. A failed attempt with an open or unknown linked PR remains
// actionable even if its source has closed.
func (s *Store) SourceClosureCandidates(ctx context.Context, filter TicketFilter) ([]Ticket, error) {
	// Preserve repository/source restriction, not the UI's status filter.
	where, args := ticketWhere(TicketFilter{Repo: filter.Repo, Repos: filter.Repos, Source: filter.Source})
	rows, err := s.q().QueryContext(ctx, `SELECT `+ticketColumns+` FROM tickets
 WHERE source='github' AND origin='github' AND state='failed' AND (COALESCE(pr_number,0)=0 OR pr_state='closed')
 AND (`+where+`) ORDER BY updated_at DESC,id DESC LIMIT ?`, append(args, SourceClosureCandidateLimit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanTickets(rows)
}

// sourceClosureClause binds the read-only projection to the generation that
// was observed. Re-running or updating a ticket while GitHub was consulted
// cannot make a new attempt disappear.
func sourceClosureClause(closures map[string]SourceClosure) (string, []any) {
	if len(closures) == 0 {
		return "1=0", nil
	}
	ids := make([]string, 0, len(closures))
	for id := range closures {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	parts := make([]string, 0, len(ids))
	args := make([]any, 0, len(ids)*8)
	for _, id := range ids {
		i := closures[id].SourceClosureIdentity
		if i.TicketID != id {
			continue
		}
		part := "(id=? AND updated_at=? AND failure_generation=? AND repo=? AND source_url=? AND COALESCE(issue_number,0)=? AND COALESCE(pr_number,0)=?"
		args = append(args, id, stamp(i.UpdatedAt), i.FailureGeneration, i.Repo, i.SourceURL, i.IssueNumber, i.PRNumber)
		if i.FailedAt.IsZero() {
			part += " AND failed_at IS NULL)"
		} else {
			part += " AND failed_at=?)"
			args = append(args, stamp(i.FailedAt))
		}
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		return "1=0", nil
	}
	return "(source='github' AND origin='github' AND state='failed' AND (COALESCE(pr_number,0)=0 OR pr_state='closed') AND (" +
		strings.Join(parts, " OR ") + "))", args
}

// applySourceClosures enriches a response only, not the persisted ticket.
func applySourceClosures(found []Ticket, closures map[string]SourceClosure) {
	for i := range found {
		ticket := &found[i]
		if closure, ok := closures[ticket.ID]; ok && closure.Matches(*ticket) &&
			ticket.Source == "github" && ticket.Origin == "github" && ticket.State == StateFailed && (ticket.PRNumber == 0 || ticket.PRState == PRClosed) {
			ticket.SourceClosureReason = closure.Reason
			ticket.SourceClosedAt = &closure.ClosedAt
		}
	}
}
