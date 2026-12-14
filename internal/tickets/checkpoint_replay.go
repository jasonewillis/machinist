package tickets

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
)

// ErrStalePublishCheckpoint means the saved workspace cannot fast-forward the remote branch.

var ErrStalePublishCheckpoint = errors.New("the remote branch moved after this checkpoint; keep the saved patch and reconcile the existing pull request or start from a fresh checkout")

// Match only Machinist's push rejection and Git's rejected-ref reason, not a
// hint, job prompt, or arbitrary failure containing "fetch first".
var stalePublishRef = regexp.MustCompile(`GitHub rejected the push: ![ \t]+\[rejected\][^\r\n;]*\((fetch first|non-fast-forward)\)(?:[ \t]*[;\r\n]|[ \t]*$)`)

func checkCheckpointReplay(ctx context.Context, q querier, runID, failedStep string) error {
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
	if stalePublishRef.MatchString(failure) {
		return ErrStalePublishCheckpoint
	}
	return nil
}
