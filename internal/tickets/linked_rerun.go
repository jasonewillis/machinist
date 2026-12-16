package tickets

import (
	"context"
	"errors"
)

var (
	ErrExistingPR         = errors.New("the job already has an open pull request; work on that PR instead of starting an ordinary rerun")
	ErrAlreadyShipped     = errors.New("the linked pull request already merged; this job was not restarted")
	ErrLinkedPRUnverified = errors.New("the linked pull request could not be verified; inspect it before restarting")
)

// LinkedPRVerifier is a bounded, read-only check of the exact linked work.
// It never starts or merges work. Call it outside the ticket transaction.
type LinkedPRVerifier func(context.Context, Ticket) error

func VerifyLinkedRerun(ctx context.Context, ticket Ticket, verify LinkedPRVerifier) error {
	if ticket.PRState == PRMerged || ticket.MergedAt != nil {
		return ErrAlreadyShipped
	}
	if ticket.PRNumber > 0 && verify != nil {
		return verify(ctx, ticket)
	}
	return nil
}

func sameRerunObservation(a, b Ticket) bool {
	return a.ID == b.ID && a.Repo == b.Repo && a.PRNumber == b.PRNumber &&
		a.BaseBranch == b.BaseBranch && a.State == b.State && a.PRState == b.PRState &&
		a.UpdatedAt.Equal(b.UpdatedAt) && sameTime(a.PRStateAt, b.PRStateAt)
}

// HoldLinkedDispatch withdraws a claimed attempt before any runner payload was
// sent. Keep the linked PR and saved work so the normal reconciliation loop
// can record delivery. Do not synthesize a worker failure, merge, or trigger.
func (s *Store) HoldLinkedDispatch(ctx context.Context, claim *Claim, reason string) error {
	return s.inTx(ctx, func(tx querier) error {
		ticket, err := s.loadTicketForUpdate(ctx, tx, claim.Ticket.ID)
		if err != nil {
			return err
		}
		run, err := s.loadRunForUpdate(ctx, tx, claim.Run.ID)
		if err != nil {
			return err
		}
		if run.TicketID != ticket.ID || run.Status != RunRunning || run.Runner != claim.Run.Runner ||
			!sameTime(run.StartedAt, claim.Run.StartedAt) {
			return ErrRunNotActive
		}
		now := s.now()
		if _, err := tx.ExecContext(ctx, `UPDATE runs SET status=?,ended_at=? WHERE id=?`, RunCancelled, stamp(now), run.ID); err != nil {
			return err
		}
		if run.CancelRequested || ticket.State != StateWorking || !sameRerunObservation(ticket, claim.Ticket) {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE ticket_entries SET consumed_by_run=NULL WHERE ticket_id=? AND consumed_by_run=?`, ticket.ID, run.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE tickets SET state=?,shipping=NULL,resume_from_step='',resume_checkpoint_run='',remaining_timeout_ms=NULL,updated_at=? WHERE id=?`,
			StatePRReady, stamp(now), ticket.ID); err != nil {
			return err
		}
		return insertEntry(ctx, tx, ticket.ID, EntryMessage, authorMachinist, reason, nil, now)
	})
}
