package tickets

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
)

// ErrStalePublishCheckpoint means the saved workspace cannot fast-forward the remote branch.
var ErrStalePublishCheckpoint = errors.New("the remote branch moved after this checkpoint; keep the saved patch and reconcile the existing pull request or start from a fresh checkout")

// Match only Machinist's push rejection and Git's rejected-ref reason, not a
// hint, job prompt, or arbitrary failure containing "fetch first".
var stalePublishRef = regexp.MustCompile(`GitHub rejected the push: ![ \t]+\[rejected\][^\r\n;]*\((fetch first|non-fast-forward)\)(?:[ \t]*[;\r\n]|[ \t]*$)`)

// ErrWorkflowPublishDenied means GitHub requires an authorized publisher for the change.
var ErrWorkflowPublishDenied = errors.New("GitHub denied workflow-file publishing; check for an existing pull request, then have an authorized maintainer review and publish any remaining saved changes manually")

// Only GitHub's explicit workflow-file denial qualifies, not a generic 403,
// an arbitrary hook failure, or the name of a failing test.
var workflowPublishDenied = regexp.MustCompile("^(?:![ \t]+\\[remote rejected\\][^;\r\n]*\\(|remote:[ \t]*)refusing to allow a GitHub App to create or update workflow(?: `\\.github/workflows/[^`\r\n]+`)? without (?:`workflows`|workflows) permission(?:[.;)\r\n]|$)")

// Check the newest run, not the newest failed run: a newer result supersedes
// an earlier refusal. Explicit replies can start new work with revised scope.
func checkFullRerun(ctx context.Context, q querier, ticketID string) error {
	var runID, status, failedStep string
	err := q.QueryRowContext(ctx, `SELECT id,status,failed_step FROM runs WHERE ticket_id=? ORDER BY seq DESC, id DESC LIMIT 1`, ticketID).Scan(&runID, &status, &failedStep)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil || status != RunFailed {
		return err
	}
	return checkPublishRetry(ctx, q, runID, failedStep, false)
}

func checkPublishRetry(ctx context.Context, q querier, runID, failedStep string, fromCheckpoint bool) error {
	if failedStep == "" {
		return nil
	}
	var failure string
	err := q.QueryRowContext(ctx, `SELECT COALESCE(error,'') FROM run_stages WHERE run=? AND name=? AND state=? ORDER BY position LIMIT 1`,
		runID, failedStep, RunFailed).Scan(&failure)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, reason, ok := strings.Cut(failure, "GitHub rejected the push: "); ok {
		for item := range strings.SplitSeq(reason, "; ") {
			if workflowPublishDenied.MatchString(item) {
				return ErrWorkflowPublishDenied
			}
		}
	}
	if fromCheckpoint && stalePublishRef.MatchString(failure) {
		return ErrStalePublishCheckpoint
	}
	return nil
}

// Recovery describes the bounded, operator-assisted checkpoint path.
type Recovery struct {
	Eligible                 bool   `json:"eligible"`
	Action                   string `json:"action"`
	Reason                   string `json:"reason"`
	RunID                    string `json:"run_id,omitempty"`
	Step                     string `json:"step,omitempty"`
	Status                   string `json:"status,omitempty"`
	PreservedCheckpointRunID string `json:"preserved_checkpoint_run_id,omitempty"`
}

func recoveryGateHeld(ticket Ticket) bool {
	return ticket.Gate != nil && (ticket.Gate.Decision == GateDecisionDenied || ticket.Gate.Decision == GateDecisionTimedOut)
}

// recordedRecoverySource reports whether the reviewed source checkpoint still exists.
func recordedRecoverySource(ctx context.Context, q querier, ticketID, runID string) (bool, error) {
	if runID == "" {
		return false, nil
	}
	var found bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM run_checkpoints cp JOIN ticket_entries e ON e.source_key='recovery:' || cp.run
		WHERE cp.run=? AND e.ticket_id=? AND e.kind='recovery_instruction'
	)`, runID, ticketID).Scan(&found)
	return found, err
}

func recoveryDecision(ctx context.Context, q querier, ticket Ticket) (Recovery, error) {
	hold := func(reason string) (Recovery, error) { return Recovery{Action: "hold", Reason: reason}, nil }
	if ticket.PRNumber != 0 {
		return Recovery{Action: "open_pr", Reason: "A pull request is already linked; review it before taking further action."}, nil
	}
	if ticket.State != StateFailed {
		return hold("Recovery is available only for a failed job.")
	}
	if recoveryGateHeld(ticket) {
		return hold("The job stopped at an approval gate. Resolve that decision before starting more work.")
	}
	var id, status, step, resumed, source string
	err := q.QueryRowContext(ctx, `SELECT id,status,COALESCE(failed_step,''),COALESCE(resume_from_step,''),COALESCE(checkpoint_run_id,'') FROM runs WHERE ticket_id=? ORDER BY seq DESC,id DESC LIMIT 1`, ticket.ID).Scan(&id, &status, &step, &resumed, &source)
	if errors.Is(err, sql.ErrNoRows) {
		return hold("No failed run is available.")
	}
	if err != nil {
		return Recovery{}, err
	}
	investigate := func(reason string) (Recovery, error) {
		return Recovery{Action: "investigate", Reason: reason, RunID: id, Step: step, Status: status}, nil
	}
	if err := checkPublishRetry(ctx, q, id, step, true); err != nil {
		if errors.Is(err, ErrWorkflowPublishDenied) || errors.Is(err, ErrStalePublishCheckpoint) {
			return hold(err.Error())
		}
		return Recovery{}, err
	}
	cp, err := loadRunCheckpoint(ctx, q, id)
	if errors.Is(err, ErrNotFound) {
		saved, err := recordedRecoverySource(ctx, q, ticket.ID, source)
		if err != nil {
			return Recovery{}, err
		}
		if saved {
			return Recovery{
				Action: "investigate", RunID: id, Step: step, Status: status, PreservedCheckpointRunID: source,
				Reason: "This recovery attempt did not save a new checkpoint. The previous checkpoint is still available in run history for inspection, not for retry.",
			}, nil
		}
		return investigate("No saved checkpoint is available; review the job before revising it.")
	}
	if err != nil {
		return Recovery{}, err
	}
	if publishTimeoutCheckpoint(ticket, status, step, cp) {
		return Recovery{
			Action: "verify_published_branch", RunID: id, Step: step, Status: status,
			Reason: "Publish timed out after saving a commit on the job branch. Check GitHub for an existing pull request or the exact pushed commit. Do not restart the build.",
		}, nil
	}
	if step == "" || step == "checkout" || cp.FailedStep != step || cp.HeadSHA == "" || cp.BaseSHA == "" || cp.BaseRef == "" || (cp.HeadSHA == cp.BaseSHA && len(cp.Patch) == 0 && len(cp.Worktree) == 0) {
		return investigate("The checkpoint has no recoverable changes or is incomplete; review and revise the job.")
	}
	var previous int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM runs WHERE ticket_id=? AND resume_from_step=?`, ticket.ID, step).Scan(&previous); err != nil {
		return Recovery{}, err
	}
	if resumed == step || previous > 0 {
		return investigate("This step has already been resumed and failed; review the failure before further action.")
	}
	if status != RunTimedOut {
		return investigate("The failure is not a trusted timeout; investigate it before retrying.")
	}
	return Recovery{Action: "resume", Eligible: true, Reason: "The saved step timed out. Describe what changed before retrying; checkout will stop if the saved refs cannot be verified.", RunID: id, Step: step, Status: status}, nil
}

func (s *Store) Recovery(ctx context.Context, ticketID string) (Recovery, error) {
	ticket, err := s.Ticket(ctx, ticketID)
	if err != nil {
		return Recovery{}, err
	}
	return recoveryDecision(ctx, s.q(), ticket)
}

// Recover rechecks the exact checkpoint while holding the ticket transaction.
func (s *Store) Recover(ctx context.Context, ticketID, by, runID, step, note, instruction string, verify ...LinkedPRVerifier) (Ticket, error) {
	note = strings.TrimSpace(note)
	instruction = strings.TrimSpace(instruction)
	if runID == "" || step == "" || len(note) < 10 || len(note) > 2000 || strings.ContainsAny(note, "\x00\r") || instruction == "" || len(instruction) > 1000 || strings.ContainsAny(instruction, "\x00\r") {
		return Ticket{}, errors.New("provide a recovery note of 10 to 2000 bytes describing what changed")
	}
	return s.reply(ctx, ticketID, by, TouchRerun, nil, step, runID, "What changed: "+note+"\n\nRetry instruction: "+instruction, verify...)
}

// RecoveryInstruction is only loaded for the specific checkpoint being resumed.
func (s *Store) RecoveryInstruction(ctx context.Context, ticketID, runID string) (string, error) {
	if runID == "" {
		return "", nil
	}
	var body string
	err := s.q().QueryRowContext(ctx, `SELECT body FROM ticket_entries WHERE ticket_id=? AND kind='recovery_instruction' AND source_key=?`, ticketID, "recovery:"+runID).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return body, err
}
