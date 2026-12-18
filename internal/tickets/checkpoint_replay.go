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
