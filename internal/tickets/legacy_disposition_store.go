package tickets

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// These receipts are separate from tickets/runs; creating or revoking one
// cannot alter the original attempt, merge gate, or spend.
const legacyDispositionTable = `CREATE TABLE IF NOT EXISTS legacy_dispositions (
 id TEXT PRIMARY KEY, ticket_id TEXT NOT NULL, run_id TEXT NOT NULL,
 failure_generation BIGINT NOT NULL, receipt TEXT NOT NULL,
 revoked_at TEXT, revoked_by TEXT NOT NULL DEFAULT '', revoke_reason TEXT NOT NULL DEFAULT '')`
const legacyDispositionActive = `CREATE UNIQUE INDEX IF NOT EXISTS legacy_disposition_active
 ON legacy_dispositions(ticket_id) WHERE revoked_at IS NULL`
const legacyDispositionLookup = `CREATE INDEX IF NOT EXISTS legacy_disposition_attempt
 ON legacy_dispositions(ticket_id,run_id,failure_generation)`

var ErrLegacyDisposition = errors.New("legacy disposition is unverified, changed, or already active")

type StoredLegacyDisposition struct {
	ID           string                   `json:"id"`
	Receipt      LegacyDispositionReceipt `json:"receipt"`
	RevokedAt    *time.Time               `json:"revoked_at,omitempty"`
	RevokedBy    string                   `json:"revoked_by,omitempty"`
	RevokeReason string                   `json:"revoke_reason,omitempty"`
}

func dispositionRuns(ctx context.Context, q querier, id string) ([]Run, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+runColumns+` FROM runs WHERE ticket_id=? ORDER BY seq,id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var runs []Run
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	return runs, rows.Err()
}

// SaveLegacyDisposition is called only by an existing authenticated admin
// route after fresh verified GitHub evidence. Recheck ticket and full run
// identity inside the ticket transaction; no ticket/run writes.
func (s *Store) SaveLegacyDisposition(ctx context.Context, r LegacyDispositionReceipt, e LegacyDispositionEvidence) (StoredLegacyDisposition, error) {
	id, err := randomHex(16)
	if err != nil {
		return StoredLegacyDisposition{}, err
	}
	result := StoredLegacyDisposition{ID: id, Receipt: r}
	err = s.inTx(ctx, func(q querier) error {
		t, err := s.loadTicketForUpdate(ctx, q, r.TicketID)
		if err != nil {
			return err
		}
		runs, err := dispositionRuns(ctx, q, t.ID)
		if err != nil {
			return err
		}
		if (r.Kind != DispositionReplaced && r.Kind != DispositionScopeRetired) ||
			r.SourceClosureEventID < 1 || r.OldPRClosureEventID < 1 ||
			r.SourceClosureEventID != e.SourceClosureEventID || r.OldPRClosureEventID != e.OldPRClosureEventID ||
			len(r.BranchFingerprint) != 64 || r.BranchFingerprint != e.BranchFingerprint ||
			EvaluateLegacyDisposition(t, runs, r, e, s.now()) != r.Kind {
			return ErrLegacyDisposition
		}
		raw, err := json.Marshal(r)
		if err != nil {
			return err
		}
		_, err = q.ExecContext(ctx, `INSERT INTO legacy_dispositions(id,ticket_id,run_id,failure_generation,receipt) VALUES(?,?,?,?,?)`, id, t.ID, r.LatestRunID, r.FailureGeneration, string(raw))
		if isUniqueViolation(err) {
			return ErrLegacyDisposition
		}
		return err
	})
	if err != nil {
		return StoredLegacyDisposition{}, err
	}
	return result, nil
}

// RevokeLegacyDisposition permanently marks this exact receipt; revocation
// does not delete the receipt or change any existing state.
func (s *Store) RevokeLegacyDisposition(ctx context.Context, ticketID, id, actor, reason string) error {
	if ticketID == "" || id == "" || actor == "" || strings.TrimSpace(reason) == "" || len(reason) > 500 {
		return ErrLegacyDisposition
	}
	return s.inTx(ctx, func(q querier) error {
		if _, err := s.loadTicketForUpdate(ctx, q, ticketID); err != nil {
			return err
		}
		result, err := q.ExecContext(ctx, `UPDATE legacy_dispositions SET revoked_at=?,revoked_by=?,revoke_reason=? WHERE id=? AND ticket_id=? AND revoked_at IS NULL`, stamp(s.now()), actor, reason, id, ticketID)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrLegacyDisposition
		}
		return nil
	})
}

// LegacyDispositionStatuses retrieves the receipt for each current immutable
// attempt, including a revoked receipt to prevent fallback classification of
// that exact attempt. The active receipt wins; revoked rows remain audit data.
func (s *Store) LegacyDispositionStatuses(ctx context.Context, ids []string) (map[string]StoredLegacyDisposition, error) {
	ids = uniqueNonEmpty(ids)
	out := map[string]StoredLegacyDisposition{}
	for start := 0; start < len(ids); start += batchChunkSize {
		part := ids[start:min(start+batchChunkSize, len(ids))]
		args := make([]any, len(part))
		for i, id := range part {
			args[i] = id
		}
		rows, err := s.q().QueryContext(ctx, `SELECT d.id,d.ticket_id,d.run_id,d.failure_generation,d.receipt,d.revoked_at,d.revoked_by,d.revoke_reason FROM legacy_dispositions d
 JOIN tickets t ON t.id=d.ticket_id AND t.failure_generation=d.failure_generation
 WHERE d.ticket_id IN (`+inPlaceholders(len(part))+`) AND d.run_id=(SELECT id FROM runs WHERE ticket_id=t.id ORDER BY seq DESC,id DESC LIMIT 1)
 ORDER BY CASE WHEN d.revoked_at IS NULL THEN 0 ELSE 1 END,d.id`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var stored StoredLegacyDisposition
			var ticketID, runID, raw string
			var generation int64
			var revoked sql.NullString
			if err = rows.Scan(&stored.ID, &ticketID, &runID, &generation, &raw, &revoked, &stored.RevokedBy, &stored.RevokeReason); err != nil {
				rows.Close()
				return nil, err
			}
			if _, ok := out[ticketID]; ok {
				continue
			}
			if err = json.Unmarshal([]byte(raw), &stored.Receipt); err != nil || stored.Receipt.TicketID != ticketID || stored.Receipt.LatestRunID != runID || stored.Receipt.FailureGeneration != generation {
				rows.Close()
				return nil, fmt.Errorf("invalid legacy disposition receipt")
			}
			if revoked.Valid {
				at := parseTimeOrZero(revoked.String)
				if at.IsZero() {
					rows.Close()
					return nil, fmt.Errorf("invalid legacy disposition revocation")
				}
				stored.RevokedAt = &at
			}
			out[ticketID] = stored
		}
		if err = rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return out, nil
}

// LegacyDispositionProjection is read-only display evidence for a stored
// receipt; never a ticket success or merge verdict.
type LegacyDispositionProjection struct {
	ReceiptID       string    `json:"receipt_id"`
	RunID           string    `json:"-"`
	Kind            string    `json:"kind"`
	ActorID         string    `json:"actor_id"`
	AttestedAt      time.Time `json:"attested_at"`
	OriginalBase    string    `json:"original_base"`
	ReplacementBase string    `json:"replacement_base"`
	ReplacementPR   int       `json:"replacement_pr"`
	ReplacementSHA  string    `json:"replacement_sha"`
}

func (r StoredLegacyDisposition) Projection() *LegacyDispositionProjection {
	return &LegacyDispositionProjection{ReceiptID: r.ID, RunID: r.Receipt.LatestRunID, Kind: r.Receipt.Kind, ActorID: r.Receipt.ActorID, AttestedAt: r.Receipt.AttestedAt,
		OriginalBase: r.Receipt.OriginalBase, ReplacementBase: r.Receipt.ReplacementBase, ReplacementPR: r.Receipt.ReplacementPR, ReplacementSHA: r.Receipt.ReplacementSHA}
}

func (r StoredLegacyDisposition) Key() string {
	if r.RevokedAt != nil {
		return r.ID + ":revoked"
	}
	return r.ID
}

// LegacyDispositionHistory is an admin audit read, not board evidence. Revoked
// records remain visible until the job itself is explicitly deleted.
func (s *Store) LegacyDispositionHistory(ctx context.Context, ticketID string) ([]StoredLegacyDisposition, error) {
	if _, err := s.Ticket(ctx, ticketID); err != nil {
		return nil, err
	}
	rows, err := s.q().QueryContext(ctx, `SELECT id,receipt,revoked_at,revoked_by,revoke_reason FROM legacy_dispositions WHERE ticket_id=? ORDER BY id`, ticketID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StoredLegacyDisposition{}
	for rows.Next() {
		var stored StoredLegacyDisposition
		var raw string
		var revoked sql.NullString
		if err = rows.Scan(&stored.ID, &raw, &revoked, &stored.RevokedBy, &stored.RevokeReason); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(raw), &stored.Receipt); err != nil || stored.Receipt.TicketID != ticketID {
			return nil, fmt.Errorf("invalid legacy disposition receipt")
		}
		if revoked.Valid {
			at := parseTimeOrZero(revoked.String)
			if at.IsZero() {
				return nil, fmt.Errorf("invalid revocation")
			}
			stored.RevokedAt = &at
		}
		out = append(out, stored)
	}
	return out, rows.Err()
}
