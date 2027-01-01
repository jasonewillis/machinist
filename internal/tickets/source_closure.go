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
	Legacy   *LegacyDispositionProjection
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
			part += " AND failed_at IS NULL"
		} else {
			part += " AND failed_at=?"
			args = append(args, stamp(i.FailedAt))
		}
		// An explicit receipt is tied to the exact current latest run and
		// cannot be retained in a projection after revocation or a hold.
		if legacy := closures[id].Legacy; legacy != nil {
			part += " AND EXISTS (SELECT 1 FROM legacy_dispositions d WHERE d.ticket_id=tickets.id AND d.id=? AND d.revoked_at IS NULL AND d.failure_generation=tickets.failure_generation AND d.run_id=(SELECT id FROM runs WHERE ticket_id=tickets.id ORDER BY seq DESC,id DESC LIMIT 1) AND d.run_id=?)"
			part += " AND NOT EXISTS (SELECT 1 FROM runs WHERE ticket_id=tickets.id AND (ended_at IS NULL OR status NOT IN ('succeeded','failed','cancelled','timed_out','interrupted')))"
			part += " AND COALESCE(shipping,'')='' AND COALESCE(merge_gate_decision,'') IN ('','approve') AND ((COALESCE(gate_step,'')='' AND COALESCE(gate_message,'')='' AND COALESCE(gate_details,'')='' AND gate_waiting_since IS NULL AND gate_timeout_at IS NULL AND COALESCE(gate_decided_by,'')='' AND gate_decided_at IS NULL AND COALESCE(gate_decision,'')='' AND COALESCE(gate_reason,'')='') OR (gate_decision='approved' AND gate_decided_at IS NOT NULL))"
			args = append(args, legacy.ReceiptID, legacy.RunID)
		} else if i.FailureGeneration == 0 {
			// Revoked/invalid receipts must not silently fall back to old
			// chronology for that same immutable attempt.
			part += " AND NOT EXISTS (SELECT 1 FROM legacy_dispositions d WHERE d.ticket_id=tickets.id AND d.failure_generation=tickets.failure_generation AND d.run_id=(SELECT id FROM runs WHERE ticket_id=tickets.id ORDER BY seq DESC,id DESC LIMIT 1))"
		}
		parts = append(parts, part+")")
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
			ticket.LegacyDisposition = closure.Legacy
		}
	}
}

// Validate the projection against the same read snapshot used for counts and
// rows. A receipt revoked after the GitHub read cannot enrich a stale row.
func validatedSourceClosures(ctx context.Context, q querier, closures map[string]SourceClosure) (map[string]SourceClosure, error) {
	if len(closures) == 0 {
		return closures, nil
	}
	clause, args := sourceClosureClause(closures)
	rows, err := q.QueryContext(ctx, `SELECT id FROM tickets WHERE `+clause, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[string]SourceClosure)
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		result[id] = closures[id]
	}
	return result, rows.Err()
}

// ProjectSourceClosure applies exactly the same receipt/run CAS for detail.
func (s *Store) ProjectSourceClosure(ctx context.Context, t Ticket, closure SourceClosure) (Ticket, error) {
	err := s.inTxReadOnly(ctx, func(q querier) error {
		valid, err := validatedSourceClosures(ctx, q, map[string]SourceClosure{t.ID: closure})
		if err != nil {
			return err
		}
		rows := []Ticket{t}
		applySourceClosures(rows, valid)
		t = rows[0]
		return nil
	})
	return t, err
}
