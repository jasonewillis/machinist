package controlplane

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/owainlewis/machinist/internal/ghclient"
	"github.com/owainlewis/machinist/internal/tickets"
)

var previewSHA = regexp.MustCompile("^[0-9a-f]{40}$")

// A preview is an explicit, authenticated actor's assertion of a relationship
// plus independently read GitHub metadata; no receipt is installed or saved.
type legacyPreviewRequest struct {
	Kind            string    `json:"kind"`
	LatestRunID     string    `json:"latest_run_id"`
	OldPR           int       `json:"old_pr"`
	IssueNumber     int       `json:"issue_number"`
	OriginalBase    string    `json:"original_base"`
	SourceClosedAt  time.Time `json:"source_closed_at"`
	ReplacementPR   int       `json:"replacement_pr"`
	ReplacementSHA  string    `json:"replacement_sha"`
	ReplacementBase string    `json:"replacement_base"`
	Rationale       string    `json:"rationale"`
}

type legacyPreviewResponse struct {
	PreviewOnly     bool               `json:"preview_only"`
	Disposition     string             `json:"disposition"`
	Message         string             `json:"message"`
	ActorID         string             `json:"actor_id"`
	AttestedAt      time.Time          `json:"attested_at"`
	OriginalBase    string             `json:"original_base"`
	ReplacementBase string             `json:"replacement_base"`
	ReplacementPR   int                `json:"replacement_pr"`
	ReplacementSHA  string             `json:"replacement_sha"`
	Board           tickets.TicketPage `json:"board"`
	List            tickets.TicketPage `json:"list"`
	Ticket          tickets.Ticket     `json:"ticket"`
	Runs            []tickets.Run      `json:"runs"`
	Entries         []tickets.Entry    `json:"entries"`
}

// POST /api/v1/tickets/{id}/disposition-preview is protected by the existing
// full operator scope. It returns a single bounded hypothetical projection,
// not a mutation, new authority, persisted attestation or automatic receipt.
// Ordinary GET routes, raw history, statistics and retry/merge remain untouched.
func (s *Server) previewLegacyDisposition(w http.ResponseWriter, req *http.Request, _ string) {
	s.legacyDispositionRequest(w, req, false)
}

func (s *Server) createLegacyDisposition(w http.ResponseWriter, req *http.Request, _ string) {
	s.legacyDispositionRequest(w, req, true)
}

func (s *Server) legacyDispositionRequest(w http.ResponseWriter, req *http.Request, persist bool) {
	w.Header().Set("Cache-Control", "no-store")
	ctx := req.Context()
	refuse := func() {
		writeError(w, http.StatusConflict, errors.New("legacy disposition not verified; original attempt remains failed"))
	}
	var input legacyPreviewRequest
	if !decodeJSON(w, req, maxRequestBytes, &input) {
		return
	}
	p, ok := principalFromRequest(req)
	if !ok || p.Role != tickets.UserRoleAdmin {
		writeError(w, http.StatusForbidden, errors.New("full operator access required"))
		return
	}
	actor := p.UserID
	if p.Kind == "token" {
		actor = p.TokenID
	}
	t, err := s.store.Ticket(ctx, req.PathValue("id"))
	if err != nil {
		writeTicketError(w, err)
		return
	}
	runs, err := s.store.Runs(ctx, t.ID)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	if !persist {
		receipts, err := s.store.LegacyDispositionStatuses(ctx, []string{t.ID})
		if err != nil {
			writeTicketError(w, err)
			return
		}
		if receipts[t.ID].ID != "" {
			writeError(w, http.StatusConflict, errors.New("a receipt already exists for this attempt; inspect receipt history or explicitly reattest after revocation"))
			return
		}
	}
	issue, valid := closureIssue(t)
	repo := s.configuredEvidenceRepo(t.Repo)
	if !valid || repo == "" || s.client == nil || actor == "" || input.OldPR < 1 ||
		input.OldPR != t.PRNumber || input.IssueNumber != issue || input.OriginalBase != t.BaseBranch ||
		input.ReplacementPR < 1 || input.ReplacementPR == input.OldPR || input.LatestRunID == "" ||
		!previewSHA.MatchString(input.ReplacementSHA) || input.ReplacementBase == "" || t.BaseBranch == "" ||
		t.FailedAt != nil || t.FailureGeneration != 0 || t.Shipping != "" || len(runs) == 0 ||
		runs[len(runs)-1].ID != input.LatestRunID ||
		(input.Kind == tickets.DispositionReplaced && input.ReplacementBase != t.BaseBranch) ||
		(input.Kind == tickets.DispositionScopeRetired && input.ReplacementBase == t.BaseBranch) ||
		input.SourceClosedAt.IsZero() || strings.TrimSpace(input.Rationale) == "" || len(input.Rationale) > 500 ||
		(input.Kind != tickets.DispositionReplaced && input.Kind != tickets.DispositionScopeRetired) ||
		(t.Gate != nil && (t.Gate.Decision != tickets.GateDecisionApproved || t.Gate.DecidedAt == nil)) ||
		(t.MergeGateDecision != "" && t.MergeGateDecision != "approve") {
		refuse()
		return
	}
	for _, run := range runs {
		switch run.Status {
		case tickets.RunSucceeded, tickets.RunFailed, tickets.RunCancelled, tickets.RunTimedOut, tickets.RunInterrupted:
		default:
			refuse()
			return
		}
	}
	generation := s.githubCache.generation()
	attested := s.currentTime()
	r := tickets.LegacyDispositionReceipt{TicketID: t.ID, Repo: t.Repo, SourceURL: t.SourceURL, Branch: t.Branch(),
		LatestRunID: input.LatestRunID, IssueNumber: issue, OldPR: input.OldPR, Kind: input.Kind,
		FailureGeneration: t.FailureGeneration, ActorID: actor, AttestedAt: attested, Rationale: input.Rationale,
		SourceState: "closed", SourceReason: "completed", SourceClosedAt: input.SourceClosedAt,
		OriginalBase: input.OriginalBase, ReplacementPR: input.ReplacementPR, ReplacementSHA: input.ReplacementSHA, ReplacementBase: input.ReplacementBase}
	// Existing projections are shared, not replaced by a preview-only counting
	// implementation. Include other current, independently observed closures.
	filter := tickets.TicketFilter{Repo: t.Repo}
	var closures map[string]tickets.SourceClosure
	if !persist {
		closures, err = s.observedSourceClosures(ctx, filter)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, err)
			return
		}
	}
	// Take the last target observation explicitly after refreshing the other
	// projections, so no later contradictory target result is overwritten.
	e, err := s.readLegacyPreviewEvidence(ctx, repo, t, r, persist)
	if err != nil || tickets.EvaluateLegacyDisposition(t, runs, r, e, s.currentTime()) != r.Kind ||
		s.githubCache.generation() != generation {
		refuse()
		return
	}
	if persist {
		r.SourceClosureEventID, r.OldPRClosureEventID = e.SourceClosureEventID, e.OldPRClosureEventID
		r.BranchFingerprint = e.BranchFingerprint
		saved, err := s.store.SaveLegacyDisposition(ctx, r, e)
		if err != nil {
			if errors.Is(err, tickets.ErrLegacyDisposition) {
				refuse()
			} else {
				writeTicketError(w, err)
			}
			return
		}
		s.audit(req, "job.legacy_disposition.created", actor, p.Name, t.ID, "succeeded", slog.String("receipt_id", saved.ID))
		writeJSON(w, http.StatusCreated, map[string]any{"receipt_id": saved.ID, "disposition": r.Kind, "original_attempt_state": tickets.StateFailed})
		return
	}
	closures[t.ID] = tickets.SourceClosure{SourceClosureIdentity: t.SourceClosureIdentity(), ClosedAt: e.SourceClosedAt, Reason: "completed"}
	filter.SourceClosures = closures
	board, err := s.store.ListBoardTickets(ctx, filter, tickets.DefaultBoardDoneLimit)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	filter.State = "source_closed"
	list, err := s.store.ListTicketsPage(ctx, filter)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	entries, err := s.store.Entries(ctx, t.ID)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	// Both response views are deliberately read-only. Re-read exact identity
	// and full run inventory after the snapshots; contradiction discards both.
	current, err := s.store.Ticket(ctx, t.ID)
	if err != nil {
		refuse()
		return
	}
	currentRuns, err := s.store.Runs(ctx, t.ID)
	if err != nil || !reflect.DeepEqual(t, current) || !reflect.DeepEqual(runs, currentRuns) ||
		board.Counts != list.Counts || s.githubCache.generation() != generation ||
		tickets.EvaluateLegacyDisposition(current, currentRuns, r, e, s.currentTime()) != r.Kind {
		refuse()
		return
	}
	var detail tickets.Ticket
	for _, row := range board.Tickets {
		if row.ID == t.ID {
			detail = row
			break
		}
	}
	if detail.ID != t.ID || detail.State != tickets.StateFailed || detail.SourceClosureReason != "completed" {
		refuse()
		return
	}
	message := "Original attempt failed; explicitly attested replacement merged into its original target. Preview only."
	if r.Kind == tickets.DispositionScopeRetired {
		message = "Original wrong-target attempt failed and is proposed for retirement; replacement merged into a different explicitly accepted target. No shipment to the original target is asserted. Preview only."
	}
	writeJSON(w, http.StatusOK, legacyPreviewResponse{PreviewOnly: true, Disposition: r.Kind, Message: message, ActorID: actor, AttestedAt: attested,
		OriginalBase: r.OriginalBase, ReplacementBase: r.ReplacementBase, ReplacementPR: r.ReplacementPR, ReplacementSHA: r.ReplacementSHA,
		Board: board, List: list, Ticket: detail, Runs: runs, Entries: entries})
}

func (s *Server) readLegacyPreviewEvidence(ctx context.Context, repo string, t tickets.Ticket, r tickets.LegacyDispositionReceipt, durable bool) (tickets.LegacyDispositionEvidence, error) {
	ctx, cancel := context.WithTimeout(ctx, jobEvidenceLookupTimeout)
	defer cancel()
	release, err := s.acquireGitHubSlot(ctx)
	if err != nil {
		return tickets.LegacyDispositionEvidence{}, err
	}
	defer release()
	closure, err := s.client.ReadIssueClosure(ctx, repo, r.IssueNumber)
	if err != nil || closure.Reason != "completed" {
		return tickets.LegacyDispositionEvidence{}, errors.New("source closure unverified")
	}
	old, err := s.client.ReadPullEvidence(ctx, repo, r.OldPR)
	if err != nil || old.State != ghclient.StateClosed || old.HeadRef != t.Branch() || !strings.EqualFold(old.HeadRepo, repo) || old.BaseRef != r.OriginalBase {
		return tickets.LegacyDispositionEvidence{}, errors.New("old pull request unverified")
	}
	var fingerprint string
	if durable {
		fingerprint, err = s.client.ClosedBranchFingerprint(ctx, repo, t.Branch(), r.OldPR)
		if err != nil {
			return tickets.LegacyDispositionEvidence{}, err
		}
	} else {
		noOpen, err := s.client.ConfirmClosedPRAndNoOpen(ctx, repo, t.Branch(), r.OldPR)
		if err != nil || !noOpen {
			return tickets.LegacyDispositionEvidence{}, errors.New("old branch unverified")
		}
	}
	replacement, err := s.client.ReadPullEvidence(ctx, repo, r.ReplacementPR)
	if err != nil || replacement.State != ghclient.StateMerged || replacement.Draft {
		return tickets.LegacyDispositionEvidence{}, errors.New("replacement unverified")
	}
	var sourceEvent, oldEvent int64
	if durable {
		sourceEvent, err = s.client.ReadClosureEvent(ctx, repo, r.IssueNumber, closure.ClosedAt)
		if err != nil {
			return tickets.LegacyDispositionEvidence{}, err
		}
		oldEvent, err = s.client.ReadClosureEvent(ctx, repo, r.OldPR, old.ClosedAt)
		if err != nil {
			return tickets.LegacyDispositionEvidence{}, err
		}
	}
	return tickets.LegacyDispositionEvidence{Identity: t.SourceClosureIdentity(), LatestRunID: r.LatestRunID, ObservedAt: s.currentTime(), Complete: true, NoOpenBranchPR: true,
		SourceState: "closed", SourceReason: closure.Reason, SourceClosedAt: closure.ClosedAt, OldPRState: tickets.PRClosed,
		ReplacementPR: replacement.Number, ReplacementRepo: t.Repo, ReplacementState: tickets.PRMerged, ReplacementSHA: replacement.MergeSHA, ReplacementBase: replacement.BaseRef, SourceClosureEventID: sourceEvent, OldPRClosureEventID: oldEvent, BranchFingerprint: fingerprint}, nil
}

// Revocation is an explicit action by an already-authenticated full operator.
// No ticket status, receipt body or attempt history changes.
func (s *Server) revokeLegacyDisposition(w http.ResponseWriter, req *http.Request, _ string) {
	w.Header().Set("Cache-Control", "no-store")
	p, ok := principalFromRequest(req)
	if !ok || p.Role != tickets.UserRoleAdmin {
		writeError(w, http.StatusForbidden, errors.New("full operator access required"))
		return
	}
	var input struct {
		Reason string `json:"reason"`
	}
	if !decodeJSON(w, req, maxRequestBytes, &input) {
		return
	}
	actor := p.UserID
	if p.Kind == "token" {
		actor = p.TokenID
	}
	if err := s.store.RevokeLegacyDisposition(req.Context(), req.PathValue("id"), req.PathValue("receipt"), actor, input.Reason); err != nil {
		writeError(w, http.StatusConflict, tickets.ErrLegacyDisposition)
		return
	}
	s.audit(req, "job.legacy_disposition.revoked", actor, p.Name, req.PathValue("id"), "succeeded", slog.String("receipt_id", req.PathValue("receipt")))
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) legacyDispositionHistory(w http.ResponseWriter, req *http.Request, _ string) {
	w.Header().Set("Cache-Control", "no-store")
	p, ok := principalFromRequest(req)
	if !ok || p.Role != tickets.UserRoleAdmin {
		writeError(w, http.StatusForbidden, errors.New("full operator access required"))
		return
	}
	history, err := s.store.LegacyDispositionHistory(req.Context(), req.PathValue("id"))
	if err != nil {
		writeTicketError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, history)
}
