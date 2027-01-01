package tickets

import (
	"strings"
	"testing"
	"time"
)

// openStore uses a fresh SQLite file or a disposable PostgreSQL test schema.
// All synthetic legacy metadata setup is test-only.
func TestDurableLegacyDispositionStoreProjectionAndRevocation(t *testing.T) {
	store := openStore(t)
	ctx := t.Context()
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	now := base
	store.SetClock(func() time.Time { return now })
	ticket, _, err := store.CreateTicket(ctx, NewTicket{Source: "github", Origin: "github", Repo: "owner/repo", SourceURL: "https://github.com/owner/repo/issues/5", IssueNumber: 5, BaseBranch: "main", Title: "Fictional", Body: "Fictional", Agent: "default", CreatedBy: "alice", SourceKey: "fictional"})
	if err != nil {
		t.Fatal(err)
	}
	run, err := store.QueueRun(ctx, ticket.ID, "codex")
	if err != nil {
		t.Fatal(err)
	}
	claim, err := store.ClaimRun(ctx, "runner", []string{"codex"}, base.Add(time.Hour), nil)
	if err != nil || claim == nil || claim.Run.ID != run.ID {
		t.Fatalf("claim %+v %v", claim, err)
	}
	now = base.Add(time.Minute)
	cost := 0.31
	ticket, _, err = store.CompleteRun(ctx, RunCompletion{RunID: run.ID, Status: RunSucceeded, Cost: &cost}, func(Ticket, string) Transition { return Transition{State: StatePRReady, PRNumber: 7, Shipping: "{}"} })
	if err != nil {
		t.Fatal(err)
	}
	now = base.Add(2 * time.Minute)
	ticket, _, err = store.SetShipping(ctx, ticket, Shipped{Failed: true, Message: "Fictional failed check"})
	if err != nil {
		t.Fatal(err)
	}
	now = base.Add(4 * time.Minute)
	ticket, _, err = store.SetPRState(ctx, ticket, PRUpdate{Number: 7, State: PRClosed, At: now})
	if err != nil {
		t.Fatal(err)
	}
	// Emulate pre-v15 data in the isolated test store only.
	if _, err = store.q().ExecContext(ctx, `UPDATE tickets SET failed_at=NULL,failure_generation=0 WHERE id=?`, ticket.ID); err != nil {
		t.Fatal(err)
	}
	ticket, err = store.Ticket(ctx, ticket.ID)
	if err != nil {
		t.Fatal(err)
	}
	original := ticket
	now = base.Add(time.Hour)
	r := LegacyDispositionReceipt{TicketID: ticket.ID, Repo: ticket.Repo, SourceURL: ticket.SourceURL, Branch: ticket.Branch(), LatestRunID: run.ID, IssueNumber: 5, OldPR: 7, ReplacementPR: 9,
		Kind: DispositionScopeRetired, ActorID: "fictional-admin", Rationale: "Verified wrong-target replacement", AttestedAt: now, SourceClosedAt: base.Add(3 * time.Minute), SourceState: "closed", SourceReason: "completed",
		OriginalBase: "main", ReplacementBase: "staging", ReplacementSHA: strings.Repeat("a", 40), SourceClosureEventID: 100, OldPRClosureEventID: 200, BranchFingerprint: strings.Repeat("b", 64)}
	e := LegacyDispositionEvidence{Identity: ticket.SourceClosureIdentity(), LatestRunID: run.ID, ObservedAt: now, SourceClosedAt: r.SourceClosedAt, Complete: true, NoOpenBranchPR: true, SourceState: "closed", SourceReason: "completed", OldPRState: PRClosed,
		ReplacementRepo: ticket.Repo, ReplacementPR: 9, ReplacementState: PRMerged, ReplacementBase: "staging", ReplacementSHA: r.ReplacementSHA, SourceClosureEventID: 100, OldPRClosureEventID: 200, BranchFingerprint: r.BranchFingerprint}
	saved, err := store.SaveLegacyDisposition(ctx, r, e)
	if err != nil {
		t.Fatal(err)
	}
	status, err := store.LegacyDispositionStatuses(ctx, []string{ticket.ID})
	if err != nil || status[ticket.ID].ID != saved.ID {
		t.Fatalf("status %+v %v", status, err)
	}
	if _, err = store.SaveLegacyDisposition(ctx, r, e); err == nil {
		t.Fatal("duplicate active receipt")
	}
	closure := SourceClosure{SourceClosureIdentity: ticket.SourceClosureIdentity(), Reason: "completed", ClosedAt: r.SourceClosedAt, Legacy: saved.Projection()}
	filter := TicketFilter{Repo: ticket.Repo, SourceClosures: map[string]SourceClosure{ticket.ID: closure}}
	page, err := store.ListBoardTickets(ctx, filter, 10)
	if err != nil || page.Counts.Failed != 0 || page.Counts.SourceClosed != 1 || page.Tickets[0].State != StateFailed || page.Tickets[0].LegacyDisposition == nil {
		t.Fatalf("board %+v %v", page, err)
	}
	filter.State = "source_closed"
	list, err := store.ListTicketsPage(ctx, filter)
	if err != nil || list.Total != 1 || list.Counts != page.Counts {
		t.Fatalf("list %+v %v", list, err)
	}
	detail, err := store.ProjectSourceClosure(ctx, ticket, closure)
	if err != nil || detail.LegacyDisposition == nil || detail.State != StateFailed {
		t.Fatalf("detail %+v %v", detail, err)
	}
	if err = store.RevokeLegacyDisposition(ctx, ticket.ID, saved.ID, "fictional-admin", "Revoke fictional receipt"); err != nil {
		t.Fatal(err)
	}
	// The caller may still hold a fresh cached positive; transactional CAS
	// against receipt ID revocation prevents all three views from showing it.
	filter.State = ""
	page, err = store.ListBoardTickets(ctx, filter, 10)
	if err != nil || page.Counts.Failed != 1 || page.Counts.SourceClosed != 0 || page.Tickets[0].LegacyDisposition != nil {
		t.Fatalf("revoked board %+v %v", page, err)
	}
	filter.State = "source_closed"
	list, err = store.ListTicketsPage(ctx, filter)
	if err != nil || list.Total != 0 || list.Counts != page.Counts {
		t.Fatalf("revoked list %+v %v", list, err)
	}
	detail, err = store.ProjectSourceClosure(ctx, ticket, closure)
	if err != nil || detail.LegacyDisposition != nil {
		t.Fatalf("revoked detail %+v %v", detail, err)
	}
	raw, err := store.Ticket(ctx, ticket.ID)
	if err != nil || !raw.UpdatedAt.Equal(original.UpdatedAt) || raw.State != StateFailed || raw.FailureGeneration != 0 || raw.FailedAt != nil || raw.LegacyDisposition != nil {
		t.Fatalf("raw changed %+v %v", raw, err)
	}
	runs, err := store.Runs(ctx, ticket.ID)
	if err != nil || len(runs) != 1 || runs[0].Cost == nil || *runs[0].Cost != cost {
		t.Fatalf("spend changed %+v %v", runs, err)
	}
	history, err := store.LegacyDispositionHistory(ctx, ticket.ID)
	if err != nil || len(history) != 1 || history[0].RevokedAt == nil || history[0].RevokeReason == "" {
		t.Fatalf("history %+v %v", history, err)
	}
}
