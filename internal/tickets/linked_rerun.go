package tickets

import (
	"context"
	"database/sql"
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

// LinkedDispatchIntent permits a previously authorized continuation, not an
// ordinary rerun queued by an older client. Scope the decision to the claim.
func (s *Store) LinkedDispatchIntent(ctx context.Context, claim *Claim) error {
	ticket, run := claim.Ticket, claim.Run
	if ticket.StewardRetries > 0 || (ticket.Gate != nil && ticket.Gate.Decision == GateDecisionApproved) {
		return nil
	}
	if run.CheckpointRunID != "" {
		instruction, err := s.RecoveryInstruction(ctx, ticket.ID, run.CheckpointRunID)
		if err != nil {
			return err
		}
		if instruction != "" {
			return nil
		}
	}
	var touch string
	err := s.q().QueryRowContext(ctx, `SELECT kind FROM human_touches WHERE ticket_id=? AND at<=(SELECT queued_at FROM runs WHERE id=?) ORDER BY at DESC, CASE WHEN kind=? THEN 0 ELSE 1 END DESC LIMIT 1`,
		ticket.ID, run.ID, TouchReply).Scan(&touch)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if touch == TouchReply {
		return nil
	}
	return ErrExistingPR
}

// StillLinkedDispatch revalidates the actual claim after external reads and
// before the control plane sends any credentials to a runner.
func (s *Store) StillLinkedDispatch(ctx context.Context, claim *Claim) (bool, error) {
	var current bool
	err := s.inTx(ctx, func(tx querier) error {
		ticket, err := s.loadTicketForUpdate(ctx, tx, claim.Ticket.ID)
		if err != nil {
			return err
		}
		run, err := s.loadRunForUpdate(ctx, tx, claim.Run.ID)
		if err != nil {
			return err
		}
		current = ticket.State == StateWorking && sameRerunObservation(ticket, claim.Ticket) &&
			run.TicketID == ticket.ID && run.Status == RunRunning && !run.CancelRequested &&
			run.Runner == claim.Run.Runner && sameTime(run.StartedAt, claim.Run.StartedAt)
		return nil
	})
	return current, err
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
		sameGeneration := ticket.State == StateWorking && sameRerunObservation(ticket, claim.Ticket)
		if _, err := tx.ExecContext(ctx, `UPDATE runs SET status=?,ended_at=? WHERE id=?`, RunCancelled, stamp(now), run.ID); err != nil {
			return err
		}
		if run.CancelRequested {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE ticket_entries SET consumed_by_run=NULL WHERE ticket_id=? AND consumed_by_run=?`, ticket.ID, run.ID); err != nil {
			return err
		}
		if !sameGeneration {
			return insertEntry(ctx, tx, ticket.ID, EntryMessage, authorMachinist, "A stale runner claim was withdrawn before dispatch; the newer job state was left intact.", nil, now)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE tickets SET state=?,shipping=NULL,resume_from_step='',resume_checkpoint_run='',remaining_timeout_ms=NULL,updated_at=? WHERE id=?`,
			StatePRReady, stamp(now), ticket.ID); err != nil {
			return err
		}
		return insertEntry(ctx, tx, ticket.ID, EntryMessage, authorMachinist, reason, nil, now)
	})
}
