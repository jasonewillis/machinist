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
	UpdatedAt time.Time
	ClosedAt  time.Time
	Reason    string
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
	args := make([]any, 0, len(ids)*2)
	for _, id := range ids {
		parts = append(parts, "(id=? AND updated_at=?)")
		args = append(args, id, stamp(closures[id].UpdatedAt))
	}
	return "(source='github' AND origin='github' AND state='failed' AND (COALESCE(pr_number,0)=0 OR pr_state='closed') AND (" +
		strings.Join(parts, " OR ") + "))", args
}

// applySourceClosures enriches a response only, not the persisted ticket.
func applySourceClosures(found []Ticket, closures map[string]SourceClosure) {
	for i := range found {
		ticket := &found[i]
		if closure, ok := closures[ticket.ID]; ok && ticket.UpdatedAt.Equal(closure.UpdatedAt) &&
			ticket.Source == "github" && ticket.Origin == "github" && ticket.State == StateFailed && (ticket.PRNumber == 0 || ticket.PRState == PRClosed) {
			ticket.SourceClosureReason = closure.Reason
			ticket.SourceClosedAt = &closure.ClosedAt
		}
	}
}
