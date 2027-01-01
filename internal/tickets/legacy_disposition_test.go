package tickets

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func legacyFixture() (Ticket, []Run, LegacyDispositionReceipt, LegacyDispositionEvidence, time.Time) {
	now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	created, ended, closed, attested := now.Add(-time.Hour), now.Add(-30*time.Minute), now.Add(-20*time.Minute), now.Add(-10*time.Minute)
	ticket := Ticket{ID: "sample", Source: "github", Origin: "github", Repo: "fictional/sample", SourceURL: "https://github.com/fictional/sample/issues/5", IssueNumber: 5, PRNumber: 7, PRState: PRClosed, BaseBranch: "staging", State: StateFailed, CreatedAt: created, UpdatedAt: now.Add(-2 * time.Minute)}
	cost := 0.31
	runs := []Run{{ID: "run-one", TicketID: ticket.ID, Status: RunSucceeded, EndedAt: &ended, Cost: &cost}}
	receipt := LegacyDispositionReceipt{TicketID: ticket.ID, Repo: ticket.Repo, SourceURL: ticket.SourceURL, IssueNumber: ticket.IssueNumber, Branch: ticket.Branch(), OldPR: ticket.PRNumber, LatestRunID: runs[0].ID, Kind: DispositionReplaced, ActorID: "authenticated-admin", Rationale: "Verified replacement", AttestedAt: attested, SourceState: "closed", SourceReason: "completed", SourceClosedAt: closed, ReplacementPR: 9, ReplacementSHA: strings.Repeat("a", 40), ReplacementBase: ticket.BaseBranch}
	evidence := LegacyDispositionEvidence{Identity: ticket.SourceClosureIdentity(), LatestRunID: runs[0].ID, ObservedAt: now.Add(-time.Minute), Complete: true, NoOpenBranchPR: true, SourceState: receipt.SourceState, SourceReason: receipt.SourceReason, SourceClosedAt: receipt.SourceClosedAt, OldPRState: PRClosed, ReplacementRepo: ticket.Repo, ReplacementState: PRMerged, ReplacementPR: receipt.ReplacementPR, ReplacementSHA: receipt.ReplacementSHA, ReplacementBase: ticket.BaseBranch}
	return ticket, runs, receipt, evidence, now
}

func TestLegacyDispositionRequiresExactReceiptAndEvidence(t *testing.T) {
	type mutate func(*Ticket, *[]Run, *LegacyDispositionReceipt, *LegacyDispositionEvidence, time.Time)
	cases := map[string]mutate{
		"replacement has no old PR": func(ticket *Ticket, _ *[]Run, r *LegacyDispositionReceipt, e *LegacyDispositionEvidence, _ time.Time) {
			ticket.PRNumber = 0
			ticket.PRState = ""
			r.OldPR = 0
			e.OldPRState = ""
			e.Identity = ticket.SourceClosureIdentity()
		},
		"no receipt": func(_ *Ticket, _ *[]Run, r *LegacyDispositionReceipt, _ *LegacyDispositionEvidence, _ time.Time) {
			*r = LegacyDispositionReceipt{}
		},
		"actor absent": func(_ *Ticket, _ *[]Run, r *LegacyDispositionReceipt, _ *LegacyDispositionEvidence, _ time.Time) {
			r.ActorID = " "
		},
		"unknown source evidence": func(_ *Ticket, _ *[]Run, _ *LegacyDispositionReceipt, e *LegacyDispositionEvidence, _ time.Time) {
			e.Complete = false
		},
		"wrong ticket": func(_ *Ticket, _ *[]Run, r *LegacyDispositionReceipt, _ *LegacyDispositionEvidence, _ time.Time) {
			r.TicketID = "other"
		},
		"wrong issue": func(_ *Ticket, _ *[]Run, r *LegacyDispositionReceipt, _ *LegacyDispositionEvidence, _ time.Time) {
			r.IssueNumber = 8
		},
		"wrong source url": func(_ *Ticket, _ *[]Run, r *LegacyDispositionReceipt, _ *LegacyDispositionEvidence, _ time.Time) {
			r.SourceURL += "#comment"
		},
		"wrong repo": func(_ *Ticket, _ *[]Run, r *LegacyDispositionReceipt, _ *LegacyDispositionEvidence, _ time.Time) {
			r.Repo = "fictional/another"
		},
		"wrong branch": func(_ *Ticket, _ *[]Run, r *LegacyDispositionReceipt, _ *LegacyDispositionEvidence, _ time.Time) {
			r.Branch = "other"
		},
		"wrong old PR": func(_ *Ticket, _ *[]Run, r *LegacyDispositionReceipt, _ *LegacyDispositionEvidence, _ time.Time) {
			r.OldPR = 99
		},
		"new open old branch PR": func(_ *Ticket, _ *[]Run, _ *LegacyDispositionReceipt, e *LegacyDispositionEvidence, _ time.Time) {
			e.NoOpenBranchPR = false
		},
		"old PR reopened": func(_ *Ticket, _ *[]Run, _ *LegacyDispositionReceipt, e *LegacyDispositionEvidence, _ time.Time) {
			e.OldPRState = PROpen
		},
		"source reopened": func(_ *Ticket, _ *[]Run, _ *LegacyDispositionReceipt, e *LegacyDispositionEvidence, _ time.Time) {
			e.SourceState = "open"
			e.SourceReason = ""
			e.SourceClosedAt = time.Time{}
		},
		"source reclosed": func(_ *Ticket, _ *[]Run, _ *LegacyDispositionReceipt, e *LegacyDispositionEvidence, _ time.Time) {
			e.SourceClosedAt = e.SourceClosedAt.Add(time.Minute)
		},
		"wrong replacement repo": func(_ *Ticket, _ *[]Run, _ *LegacyDispositionReceipt, e *LegacyDispositionEvidence, _ time.Time) {
			e.ReplacementRepo = "fictional/another"
		},
		"wrong replacement number": func(_ *Ticket, _ *[]Run, _ *LegacyDispositionReceipt, e *LegacyDispositionEvidence, _ time.Time) {
			e.ReplacementPR++
		},
		"replacement not merged": func(_ *Ticket, _ *[]Run, _ *LegacyDispositionReceipt, e *LegacyDispositionEvidence, _ time.Time) {
			e.ReplacementState = PRClosed
		},
		"wrong merge sha": func(_ *Ticket, _ *[]Run, _ *LegacyDispositionReceipt, e *LegacyDispositionEvidence, _ time.Time) {
			e.ReplacementSHA = strings.Repeat("b", 40)
		},
		"wrong base": func(_ *Ticket, _ *[]Run, _ *LegacyDispositionReceipt, e *LegacyDispositionEvidence, _ time.Time) {
			e.ReplacementBase = "main"
		},
		"new run": func(_ *Ticket, runs *[]Run, _ *LegacyDispositionReceipt, _ *LegacyDispositionEvidence, _ time.Time) {
			r := (*runs)[0]
			r.ID = "later"
			*runs = append(*runs, r)
		},
		"active run": func(_ *Ticket, runs *[]Run, _ *LegacyDispositionReceipt, _ *LegacyDispositionEvidence, _ time.Time) {
			(*runs)[0].Status = RunRunning
		},
		"no run": func(_ *Ticket, runs *[]Run, _ *LegacyDispositionReceipt, _ *LegacyDispositionEvidence, _ time.Time) {
			*runs = nil
		},
		"wrong run ticket": func(_ *Ticket, runs *[]Run, _ *LegacyDispositionReceipt, _ *LegacyDispositionEvidence, _ time.Time) {
			(*runs)[0].TicketID = "other"
		},
		"new failure": func(ticket *Ticket, _ *[]Run, _ *LegacyDispositionReceipt, _ *LegacyDispositionEvidence, _ time.Time) {
			ticket.FailureGeneration++
		},
		"shipping": func(ticket *Ticket, _ *[]Run, _ *LegacyDispositionReceipt, _ *LegacyDispositionEvidence, _ time.Time) {
			ticket.Shipping = "waiting"
		},
		"new ticket metadata": func(ticket *Ticket, _ *[]Run, _ *LegacyDispositionReceipt, _ *LegacyDispositionEvidence, _ time.Time) {
			ticket.UpdatedAt = ticket.UpdatedAt.Add(time.Second)
		},
		"stale": func(_ *Ticket, _ *[]Run, _ *LegacyDispositionReceipt, e *LegacyDispositionEvidence, now time.Time) {
			e.ObservedAt = now.Add(-5 * time.Minute)
		},
		"future": func(_ *Ticket, _ *[]Run, _ *LegacyDispositionReceipt, e *LegacyDispositionEvidence, now time.Time) {
			e.ObservedAt = now.Add(time.Minute)
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			ticket, runs, r, e, now := legacyFixture()
			change(&ticket, &runs, &r, &e, now)
			if got := EvaluateLegacyDisposition(ticket, runs, r, e, now); got != "" {
				t.Fatalf("unsafe projection %q", got)
			}
		})
	}
}

func TestLegacyDispositionPreservesFailureAndSpend(t *testing.T) {
	ticket, runs, r, e, now := legacyFixture()
	beforeTicket, beforeRuns, _, _, _ := legacyFixture()
	if got := EvaluateLegacyDisposition(ticket, runs, r, e, now); got != DispositionReplaced {
		t.Fatalf("got %q", got)
	}
	if !reflect.DeepEqual(ticket, beforeTicket) || !reflect.DeepEqual(runs, beforeRuns) {
		t.Fatal("attempt changed")
	}
	// A receipt survives mutable historical chronology only with new exact
	// observations; the original closure preceded a recent PR metadata update.
	ticket.UpdatedAt = now.Add(-30 * time.Second)
	e.Identity = ticket.SourceClosureIdentity()
	e.ObservedAt = now
	if got := EvaluateLegacyDisposition(ticket, runs, r, e, now); got != DispositionReplaced {
		t.Fatalf("fresh metadata observation %q", got)
	}
}

func TestLegacyDispositionRetiredNonWorkIntake(t *testing.T) {
	ticket, runs, r, e, now := legacyFixture()
	r.Kind = DispositionRetired
	r.ReplacementPR = 0
	r.ReplacementSHA = ""
	r.ReplacementBase = ""
	r.SourceState = "open"
	r.SourceReason = ""
	r.SourceClosedAt = time.Time{}
	e.SourceState = r.SourceState
	e.SourceReason = r.SourceReason
	e.SourceClosedAt = r.SourceClosedAt
	e.ReplacementPR = 0
	e.ReplacementRepo = ""
	e.ReplacementState = ""
	e.ReplacementSHA = ""
	e.ReplacementBase = ""
	if got := EvaluateLegacyDisposition(ticket, runs, r, e, now); got != DispositionRetired {
		t.Fatalf("got %q", got)
	}
	ticket.PRNumber = 0
	ticket.PRState = ""
	r.OldPR = 0
	e.OldPRState = ""
	e.Identity = ticket.SourceClosureIdentity()
	if got := EvaluateLegacyDisposition(ticket, runs, r, e, now); got != DispositionRetired {
		t.Fatalf("no-PR non-work retirement %q", got)
	}

	e.NoOpenBranchPR = false
	if got := EvaluateLegacyDisposition(ticket, runs, r, e, now); got != "" {
		t.Fatalf("unsafe %q", got)
	}
	e.NoOpenBranchPR = true
	e.ReplacementState = PRMerged
	if got := EvaluateLegacyDisposition(ticket, runs, r, e, now); got != "" {
		t.Fatalf("unexpected replacement %q", got)
	}
}

func TestLegacyDispositionWrongTargetScopeRetirement(t *testing.T) {
	ticket, runs, r, e, now := legacyFixture()
	ticket.BaseBranch = "main"
	e.Identity = ticket.SourceClosureIdentity()
	r.OriginalBase = "main"
	if got := EvaluateLegacyDisposition(ticket, runs, r, e, now); got != "" {
		t.Fatalf("same-base claim for wrong target %q", got)
	}
	r.Kind = DispositionScopeRetired
	if got := EvaluateLegacyDisposition(ticket, runs, r, e, now); got != DispositionScopeRetired {
		t.Fatalf("scope retirement %q", got)
	}
	r.OriginalBase = "other"
	if got := EvaluateLegacyDisposition(ticket, runs, r, e, now); got != "" {
		t.Fatalf("wrong original base accepted %q", got)
	}
	r.OriginalBase = "main"
	r.ReplacementBase = "main"
	e.ReplacementBase = "main"
	if got := EvaluateLegacyDisposition(ticket, runs, r, e, now); got != "" {
		t.Fatalf("same-base scope retirement accepted %q", got)
	}
}
