package tickets

import (
	"context"
	"errors"

	"github.com/owainlewis/machinist/internal/protocol"
)

// publishTimeoutCheckpoint distinguishes a clean, pushed-branch checkpoint
// from a genuinely empty checkpoint. It does not assert the ref is still live.
func publishTimeoutCheckpoint(ticket Ticket, status, step string, cp *protocol.Checkpoint) bool {
	return ticket.PRNumber == 0 && status == RunTimedOut && step == "publish" && cp != nil &&
		cp.FailedStep == step && cp.HeadSHA != "" && cp.HeadSHA == cp.BaseSHA &&
		cp.BaseRef == "refs/remotes/origin/"+ticket.Branch() &&
		len(cp.Patch) == 0 && len(cp.Worktree) == 0
}

// PublishTimeoutHead returns the recorded head only while the current
// recovery decision points at the pushed job branch. It never queues a run.
func (s *Store) PublishTimeoutHead(ctx context.Context, ticket Ticket) (string, error) {
	plan, err := recoveryDecision(ctx, s.q(), ticket)
	if err != nil || plan.Action != "verify_published_branch" {
		return "", err
	}
	cp, err := s.RunCheckpoint(ctx, plan.RunID)
	if errors.Is(err, ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !publishTimeoutCheckpoint(ticket, plan.Status, plan.Step, cp) {
		return "", nil
	}
	return cp.HeadSHA, nil
}
