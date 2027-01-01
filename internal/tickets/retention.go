package tickets

import (
	"context"
	"time"
)

const (
	// DefaultBlobRetention is how long finished run_activity_events, run_patches,
	// and run_progress rows are kept for inactive tickets before pruning.
	DefaultBlobRetention = 30 * 24 * time.Hour
	// DefaultCheckpointRetention is how long run_checkpoints rows are kept for
	// finished runs of terminal/non-waiting tickets before pruning. A
	// source preserved after an assisted attempt ages from that attempt.
	DefaultCheckpointRetention = 7 * 24 * time.Hour
)

// RetentionPolicy configures retention TTLs for PruneRunBlobs. Zero or negative
// durations fall back to DefaultBlobRetention and DefaultCheckpointRetention.
type RetentionPolicy struct {
	BlobTTL       time.Duration
	CheckpointTTL time.Duration
}

// PruneResult reports how many rows PruneRunBlobs deleted from each table.
type PruneResult struct {
	ActivityEvents  int64
	Patches         int64
	Progress        int64
	Checkpoints     int64
	ScorerSnapshots int64
}

// Total returns the total number of pruned rows across all blob tables.
func (r PruneResult) Total() int64 {
	return r.ActivityEvents + r.Patches + r.Progress + r.Checkpoints + r.ScorerSnapshots
}

const expiredRunBlobSubquery = `SELECT r.id FROM runs r
  JOIN tickets t ON t.id = r.ticket_id
  WHERE r.status NOT IN (?,?)
    AND r.ended_at IS NOT NULL
    AND r.ended_at < ?
    AND t.state NOT IN (?,?,?)
    AND t.gate_waiting_since IS NULL
    AND t.gate_step = ''
    AND NOT EXISTS (
      SELECT 1 FROM runs ar WHERE ar.ticket_id = t.id AND ar.status IN (?,?)
    )`

const expiredCheckpointSubquery = `SELECT r.id FROM runs r
  JOIN tickets t ON t.id = r.ticket_id
  WHERE r.status NOT IN (?,?)
    AND r.ended_at IS NOT NULL
    AND r.ended_at < ?
    AND t.state NOT IN (?,?,?)
    AND t.gate_waiting_since IS NULL
    AND t.gate_step = ''
    AND t.resume_checkpoint_run <> r.id
    AND NOT EXISTS (
      SELECT 1 FROM runs ar WHERE ar.ticket_id = t.id AND ar.status IN (?,?)
    )
    AND NOT EXISTS (
      SELECT 1 FROM runs ar JOIN ticket_entries e ON e.ticket_id = ar.ticket_id
        AND e.source_key = 'recovery:' || r.id AND e.kind = 'recovery_instruction'
      WHERE ar.ticket_id = t.id AND ar.checkpoint_run_id = r.id
        AND ar.status IN (?,?) AND ar.ended_at >= ?
    )`

const expiredScorerSnapshotSubquery = `SELECT r.id FROM runs r
  JOIN tickets t ON t.id = r.ticket_id
  WHERE r.status NOT IN (?,?)
    AND r.ended_at IS NOT NULL
    AND r.ended_at < ?
    AND t.state NOT IN (?,?,?)
    AND t.gate_waiting_since IS NULL
    AND t.gate_step = ''
    AND NOT EXISTS (
      SELECT 1 FROM runs ar WHERE ar.ticket_id = t.id AND ar.status IN (?,?)
    )
    AND NOT EXISTS (
      SELECT 1 FROM scorer_observations so WHERE so.parent_run_id = r.id AND so.status IN (?,?)
    )`

// PruneRunBlobs deletes aged payload blobs (run_activity_events, run_patches,
// run_progress, run_checkpoints, and run_scorer_snapshots) belonging to
// finished runs of inactive tickets while preserving tickets, runs, run_stages,
// scorer_observations, and all rows belonging to active (working, waiting,
// pr_ready) tickets, tickets with an active gate checkpoint, or runs with an
// active scorer evaluation.
func (s *Store) PruneRunBlobs(ctx context.Context, policy RetentionPolicy) (PruneResult, error) {
	if policy.BlobTTL <= 0 {
		policy.BlobTTL = DefaultBlobRetention
	}
	if policy.CheckpointTTL <= 0 {
		policy.CheckpointTTL = DefaultCheckpointRetention
	}

	now := s.now().UTC()
	blobCutoff := stamp(now.Add(-policy.BlobTTL))
	checkpointCutoff := stamp(now.Add(-policy.CheckpointTTL))

	blobArgs := []any{
		RunQueued, RunRunning,
		blobCutoff,
		StateWorking, StateWaiting, StatePRReady,
		RunQueued, RunRunning,
	}
	checkpointArgs := []any{
		RunQueued, RunRunning,
		checkpointCutoff,
		StateWorking, StateWaiting, StatePRReady,
		RunQueued, RunRunning,
		RunFailed, RunTimedOut, checkpointCutoff,
	}

	var result PruneResult
	for _, target := range []struct {
		query string
		args  []any
		count *int64
	}{
		{
			query: `DELETE FROM run_activity_events WHERE run IN (` + expiredRunBlobSubquery + `)`,
			args:  blobArgs,
			count: &result.ActivityEvents,
		},
		{
			query: `DELETE FROM run_patches WHERE run IN (` + expiredRunBlobSubquery + `)`,
			args:  blobArgs,
			count: &result.Patches,
		},
		{
			query: `DELETE FROM run_progress WHERE run IN (` + expiredRunBlobSubquery + `)`,
			args:  blobArgs,
			count: &result.Progress,
		},
		{
			query: `DELETE FROM run_scorer_snapshots WHERE run_id IN (` + expiredScorerSnapshotSubquery + `)`,
			args:  append(append([]any(nil), blobArgs...), ScorerQueued, ScorerRunning),
			count: &result.ScorerSnapshots,
		},
	} {
		res, err := s.q().ExecContext(ctx, target.query, target.args...)
		if err != nil {
			return result, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return result, err
		}
		*target.count = n
	}

	var err error
	result.Checkpoints, err = s.pruneExpiredCheckpoints(ctx, checkpointArgs)
	return result, err
}

func (s *Store) pruneExpiredCheckpoints(ctx context.Context, args []any) (int64, error) {
	const deletion = `DELETE FROM run_checkpoints WHERE run IN (` + expiredCheckpointSubquery + `)`
	if s.dialect != dialectPostgres {
		// SQLite serializes this DELETE against the transaction that starts a recovery.
		res, err := s.q().ExecContext(ctx, deletion, args...)
		if err != nil {
			return 0, err
		}
		return res.RowsAffected()
	}
	// On PostgreSQL, take the same ticket lock as the recovery transaction.
	// Skip busy tickets and recheck eligibility in a fresh statement after
	// taking the lock, so a just-approved recovery does not lose its source.
	var deleted int64
	err := s.inTx(ctx, func(tx querier) error {
		rows, err := tx.QueryContext(ctx, `SELECT t.id FROM tickets t WHERE t.id IN (
			SELECT r.ticket_id FROM runs r JOIN run_checkpoints cp ON cp.run=r.id
			WHERE r.id IN (`+expiredCheckpointSubquery+`)
		) ORDER BY t.id FOR UPDATE SKIP LOCKED`, args...)
		if err != nil {
			return err
		}
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, ticketID := range ids {
			res, err := tx.ExecContext(ctx, `DELETE FROM run_checkpoints WHERE run IN (`+expiredCheckpointSubquery+` AND r.ticket_id=?)`,
				append(args, ticketID)...)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			deleted += n
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return deleted, nil
}
