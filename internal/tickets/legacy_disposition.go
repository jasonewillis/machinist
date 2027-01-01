package tickets

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

const (
	DispositionReplaced     = "replaced"
	DispositionRetired      = "retired"
	DispositionScopeRetired = "scope_retired"
)

var dispositionSHA = regexp.MustCompile("^[0-9a-f]{40}$")

// LegacyDispositionReceipt is used by the preview and durable receipt. ONLY a trusted
// control-plane admin receipt reader may supply it; its fields are not proof of
// actor authentication. Do not deserialize arbitrary requests into this helper.
type LegacyDispositionReceipt struct {
	TicketID, Repo, SourceURL, Branch, LatestRunID string
	IssueNumber, OldPR, ReplacementPR              int
	SourceClosureEventID, OldPRClosureEventID      int64
	BranchFingerprint                              string
	FailureGeneration                              int64
	Kind, ActorID, Rationale                       string
	AttestedAt, SourceClosedAt                     time.Time
	SourceState, SourceReason                      string
	ReplacementSHA, ReplacementBase, OriginalBase  string
}

// LegacyDispositionEvidence is an authenticated, complete current observation,
// not a user assertion. The control-plane reader owns repo/auth verification, source
// and PR identity checks, freshness and CAS. Unknown evidence must not be
// represented as complete.
type LegacyDispositionEvidence struct {
	Identity                                                           SourceClosureIdentity
	LatestRunID                                                        string
	ObservedAt, SourceClosedAt                                         time.Time
	Complete, NoOpenBranchPR                                           bool
	SourceState, SourceReason                                          string
	OldPRState                                                         string
	ReplacementRepo, ReplacementState, ReplacementSHA, ReplacementBase string
	ReplacementPR                                                      int
	SourceClosureEventID, OldPRClosureEventID                          int64
	BranchFingerprint                                                  string
}

// EvaluateLegacyDisposition returns only a historical display classification.
// It supports the admin preview and the verified durable board projection.
// Runs must be the full
// current store inventory, oldest first; no run time is used as failure time.
func EvaluateLegacyDisposition(t Ticket, runs []Run, r LegacyDispositionReceipt, e LegacyDispositionEvidence, now time.Time) string {
	if t.State != StateFailed || t.Source != "github" || t.Origin != "github" ||
		t.ID == "" || t.Repo == "" || t.IssueNumber < 1 || t.PRNumber < 0 || t.Shipping != "" ||
		(t.Gate != nil && (t.Gate.Decision != GateDecisionApproved || t.Gate.DecidedAt == nil)) ||
		(t.MergeGateDecision != "" && t.MergeGateDecision != "approve") ||
		(t.PRNumber > 0 && t.PRState != PRClosed) || t.FailedAt != nil || t.FailureGeneration != 0 ||
		t.SourceURL != fmt.Sprintf("https://github.com/%s/issues/%d", t.Repo, t.IssueNumber) ||
		r.TicketID != t.ID || r.Repo != t.Repo || r.SourceURL != t.SourceURL ||
		r.IssueNumber != t.IssueNumber || r.OldPR != t.PRNumber || r.Branch != t.Branch() ||
		r.FailureGeneration != t.FailureGeneration || strings.TrimSpace(r.ActorID) == "" ||
		strings.TrimSpace(r.Rationale) == "" || r.AttestedAt.IsZero() || r.AttestedAt.After(now) ||
		r.AttestedAt.Before(t.CreatedAt) || r.SourceState != e.SourceState || r.SourceReason != e.SourceReason ||
		!r.SourceClosedAt.Equal(e.SourceClosedAt) ||
		(r.SourceClosureEventID != 0 && r.SourceClosureEventID != e.SourceClosureEventID) ||
		(r.OldPRClosureEventID != 0 && r.OldPRClosureEventID != e.OldPRClosureEventID) ||
		(r.BranchFingerprint != "" && r.BranchFingerprint != e.BranchFingerprint) ||
		(e.SourceState == "closed" && (e.SourceClosedAt.IsZero() || e.SourceClosedAt.After(r.AttestedAt))) ||
		(e.SourceState == "open" && !e.SourceClosedAt.IsZero()) ||
		!e.Complete || !e.NoOpenBranchPR || !e.Identity.Matches(t) ||
		e.ObservedAt.IsZero() || e.ObservedAt.Before(r.AttestedAt) || e.ObservedAt.Before(t.UpdatedAt) || e.ObservedAt.After(now) ||
		now.Sub(e.ObservedAt) >= 5*time.Minute || len(runs) == 0 {
		return ""
	}
	for _, run := range runs {
		if run.TicketID != t.ID || run.ID == "" || run.EndedAt == nil ||
			run.EndedAt.After(r.AttestedAt) {
			return ""
		}
		switch run.Status {
		case RunSucceeded, RunFailed, RunCancelled, RunTimedOut, RunInterrupted:
		default:
			return ""
		}
	}
	latest := runs[len(runs)-1].ID
	if latest != r.LatestRunID || latest != e.LatestRunID ||
		(t.PRNumber > 0 && e.OldPRState != PRClosed) || (t.PRNumber == 0 && e.OldPRState != "") {
		return ""
	}
	switch r.Kind {
	case DispositionReplaced, DispositionScopeRetired:
		if t.PRNumber < 1 || t.BaseBranch == "" || e.SourceState != "closed" || e.SourceReason != "completed" ||
			r.ReplacementPR < 1 || r.ReplacementPR == t.PRNumber || !dispositionSHA.MatchString(r.ReplacementSHA) ||
			e.ReplacementRepo != t.Repo || r.ReplacementBase == "" ||
			e.ReplacementPR != r.ReplacementPR || e.ReplacementState != PRMerged ||
			e.ReplacementSHA != r.ReplacementSHA || e.ReplacementBase != r.ReplacementBase ||
			(r.Kind == DispositionReplaced && (r.ReplacementBase != t.BaseBranch || (r.OriginalBase != "" && r.OriginalBase != t.BaseBranch))) ||
			(r.Kind == DispositionScopeRetired && (r.OriginalBase != t.BaseBranch || r.ReplacementBase == t.BaseBranch)) {
			return ""
		}
	case DispositionRetired:
		if (e.SourceState != "open" && e.SourceState != "closed") ||
			(e.SourceState == "open" && e.SourceReason != "") ||
			(e.SourceState == "closed" && e.SourceReason != "not_planned") ||
			r.ReplacementPR != 0 || r.ReplacementSHA != "" || r.ReplacementBase != "" || r.OriginalBase != "" ||
			e.ReplacementPR != 0 || e.ReplacementRepo != "" || e.ReplacementSHA != "" ||
			e.ReplacementBase != "" || e.ReplacementState != "" {
			return ""
		}
	default:
		return ""
	}
	return r.Kind
}
