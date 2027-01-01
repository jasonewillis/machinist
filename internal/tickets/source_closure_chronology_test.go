package tickets

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/owainlewis/machinist/internal/protocol"
)

func TestFailureChronologyRecoverAndProjectionCAS(t *testing.T) {
	store := openStore(t)
	ctx := t.Context()
	at := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	store.SetClock(func() time.Time { return at })
	ticket, _, err := store.CreateTicket(ctx, NewTicket{
		Source: "github", Origin: "github", Repo: "owner/repo", SourceURL: "https://github.com/owner/repo/issues/1", IssueNumber: 1,
		Title: "Synthetic work", Body: "Synthetic request", Agent: "default", CreatedBy: "alice", SourceKey: "github:issue:owner/repo#1",
	})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := store.QueueRun(ctx, ticket.ID, protocol.StepsHarness)
	if err != nil {
		t.Fatal(err)
	}
	if run, err := store.ClaimRun(ctx, "runner-1", []string{protocol.StepsHarness}, at.Add(time.Hour), nil); err != nil || run == nil || run.Run.ID != claim.ID {
		t.Fatalf("claim=%+v err=%v", run, err)
	}
	cp := &protocol.Checkpoint{FailedStep: "review", HeadSHA: "abc123", BaseRef: "origin/HEAD", BaseSHA: "000base123", Worktree: []byte("saved work")}
	ticket, _, err = store.CompleteRun(ctx, RunCompletion{RunID: claim.ID, Status: RunTimedOut, FailedStep: "review", Checkpoint: cp}, completeTo(StateFailed))
	if err != nil || ticket.FailedAt == nil || !ticket.FailedAt.Equal(at) || ticket.FailureGeneration != 1 {
		t.Fatalf("terminal transition: %+v err=%v", ticket, err)
	}
	closure := SourceClosure{SourceClosureIdentity: ticket.SourceClosureIdentity(), ClosedAt: at.Add(time.Minute), Reason: "completed"}
	assertProjection := func(c SourceClosure, wantClosed bool) {
		t.Helper()
		filter := TicketFilter{Repo: ticket.Repo, SourceClosures: map[string]SourceClosure{ticket.ID: c}}
		for _, board := range []bool{false, true} {
			var page TicketPage
			var err error
			if board {
				page, err = store.ListBoardTickets(ctx, filter, 50)
			} else {
				page, err = store.ListTicketsPage(ctx, filter)
			}
			want := 0
			if wantClosed {
				want = 1
			}
			if err != nil || page.Counts.SourceClosed != want || page.Counts.Failed != 1-want || len(page.Tickets) != 1 || (page.Tickets[0].SourceClosureReason == "completed") != wantClosed {
				t.Fatalf("board=%v projection=%+v, err=%v, want closed=%v", board, page, err, wantClosed)
			}
		}
	}
	assertProjection(closure, true)
	// Store filtering, counts and enrichment must independently reject wrong
	// source/PR identities, even when the ticket and timestamp are the same.
	for _, change := range []func(*SourceClosure){
		func(c *SourceClosure) { c.SourceURL = "https://github.com/owner/repo/issues/2" },
		func(c *SourceClosure) { c.TicketID = "t_other" },
		func(c *SourceClosure) { c.Repo = "owner/other" },
		func(c *SourceClosure) { c.IssueNumber++ },
		func(c *SourceClosure) { c.PRNumber++ },
		func(c *SourceClosure) { c.FailedAt = c.FailedAt.Add(time.Second) },
		func(c *SourceClosure) { c.UpdatedAt = c.UpdatedAt.Add(time.Second) },
	} {
		wrong := closure
		change(&wrong)
		assertProjection(wrong, false)
	}

	// Recover the real checkpoint; no generic rerun of a failed attempt.
	// Keep the clock exactly equal deliberately to prove the attempt counter,
	// not the timestamp alone, protects a subsequent failure.
	resumed, err := store.Recover(ctx, ticket.ID, "alice", claim.ID, "review", "Runner restored.", "Review the saved work.")
	if err != nil || resumed.State != StateWorking || resumed.FailedAt != nil || resumed.FailureGeneration != 1 {
		t.Fatalf("recovery=%+v, err=%v", resumed, err)
	}
	page, err := store.ListTicketsPage(ctx, TicketFilter{Repo: ticket.Repo, SourceClosures: map[string]SourceClosure{ticket.ID: closure}})
	if err != nil || page.Counts.SourceClosed != 0 {
		t.Fatalf("recovery snapshot=%+v, err=%v", page, err)
	}
	ticket, _, err = store.Apply(ctx, ticket.ID, StateWorking, Transition{State: StateFailed})
	if err != nil || ticket.FailedAt == nil || !ticket.FailedAt.Equal(at) || !ticket.UpdatedAt.Equal(closure.UpdatedAt) || ticket.FailureGeneration != 2 {
		t.Fatalf("new attempt did not get its own failure identity: %+v err=%v", ticket, err)
	}
	assertProjection(closure, false)
	closure.SourceClosureIdentity = ticket.SourceClosureIdentity()
	assertProjection(closure, true)
	// Updating the same failed transition must not replace its original time.
	at = at.Add(time.Minute)
	ticket, _, err = store.Apply(ctx, ticket.ID, StateFailed, Transition{State: StateFailed})
	if err != nil || ticket.FailedAt == nil || !ticket.FailedAt.Equal(closure.FailedAt) || ticket.FailureGeneration != 2 || !ticket.UpdatedAt.Equal(at) {
		t.Fatalf("same-state edit replaced original failure: %+v err=%v", ticket, err)
	}
}

func TestLegacyFailureChronologySQLiteMigrationDoesNotInfer(t *testing.T) {
	// Construct a pre-change database with a failed ticket. Dropping only
	// these two newly introduced columns emulates the previous schema.
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "legacy.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ticket := createTicket(t, store, "legacy:1")
	ticket, _, err = store.Apply(ctx, ticket.ID, StateWorking, Transition{State: StateFailed, Message: "A required check failed."})
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{"ALTER TABLE tickets DROP COLUMN failed_at", "ALTER TABLE tickets DROP COLUMN failure_generation"} {
		if _, err = store.q().ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	got, err := store.Ticket(ctx, ticket.ID)
	if err != nil || got.State != StateFailed || got.FailedAt != nil || got.FailureGeneration != 0 || !got.UpdatedAt.Equal(ticket.UpdatedAt) {
		t.Fatalf("migration invented failure chronology: %+v err=%v", got, err)
	}
}

// Both migration implementations must preserve a pre-v15 failure without
// creating an exact transition timestamp from the mutable update or message.
func TestLegacyFailureChronologyPostgresMigrationDoesNotInfer(t *testing.T) {
	pgURL := strings.TrimSpace(os.Getenv("TEST_POSTGRES_URL"))
	if pgURL == "" {
		t.Skip("TEST_POSTGRES_URL not set")
	}
	ctx := t.Context()
	store, dsn := openPostgresTestStoreWithDSN(t, pgURL)
	ticket := createTicket(t, store, "legacy:1")
	ticket, _, err := store.Apply(ctx, ticket.ID, StateWorking, Transition{State: StateFailed, Message: "A required check failed."})
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{"ALTER TABLE tickets DROP COLUMN failed_at", "ALTER TABLE tickets DROP COLUMN failure_generation", "DROP TABLE legacy_dispositions", "DELETE FROM schema_migrations WHERE version>=15"} {
		if _, err = store.q().ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	upgraded, err := Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	got, err := upgraded.Ticket(ctx, ticket.ID)
	if err != nil || got.State != StateFailed || got.FailedAt != nil || got.FailureGeneration != 0 || !got.UpdatedAt.Equal(ticket.UpdatedAt) {
		t.Fatalf("migration invented failure chronology: %+v err=%v", got, err)
	}
	var count int
	if err = upgraded.q().QueryRowContext(ctx, "SELECT COUNT(*) FROM legacy_dispositions").Scan(&count); err != nil || count != 0 {
		t.Fatalf("migration invented receipt: %d %v", count, err)
	}
}

func TestSourceClosureChronologyMaximumCandidateCAS(t *testing.T) {
	store := openStore(t)
	at := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	store.SetClock(func() time.Time { return at })
	closures := make(map[string]SourceClosure)
	for n := 1; n <= SourceClosureCandidateLimit; n++ {
		ticket, _, err := store.CreateTicket(t.Context(), NewTicket{
			Source: "github", Origin: "github", Repo: "owner/repo", SourceURL: fmt.Sprintf("https://github.com/owner/repo/issues/%d", n), IssueNumber: n,
			Title: "Synthetic work", Body: "Synthetic request", Agent: "default", CreatedBy: "alice", SourceKey: fmt.Sprintf("github:issue:owner/repo#%d", n),
		})
		if err != nil {
			t.Fatal(err)
		}
		ticket, _, err = store.Apply(t.Context(), ticket.ID, StateWorking, Transition{State: StateFailed})
		if err != nil {
			t.Fatal(err)
		}
		closures[ticket.ID] = SourceClosure{SourceClosureIdentity: ticket.SourceClosureIdentity(), ClosedAt: at.Add(time.Minute), Reason: "completed"}
	}
	// The expanded exact-identity predicate (200*8 parameters) must be valid
	// for both database engines and must count as well as filter the rows.
	filter := TicketFilter{Repo: "owner/repo", States: []string{"source_closed"}, SourceClosures: closures}
	got, err := store.ListTicketsPage(t.Context(), filter)
	if err != nil || got.Counts.SourceClosed != SourceClosureCandidateLimit || got.Total != SourceClosureCandidateLimit || got.Counts.Failed != 0 {
		t.Fatalf("maximum bounded CAS: counts=%+v total=%d err=%v", got.Counts, got.Total, err)
	}
}

func TestFailureChronologyRejectsStaleShippingAndPRWatcher(t *testing.T) {
	store := openStore(t)
	ctx := t.Context()
	at := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	store.SetClock(func() time.Time { return at })
	ticket := createTicket(t, store, "watcher:1")
	first, _, err := store.Apply(ctx, ticket.ID, StateWorking, Transition{State: StatePRReady, PRNumber: 7, Shipping: "{}"})
	if err != nil {
		t.Fatal(err)
	}
	// Rerun and open a different PR with an identical observed PR timestamp.
	if _, err = store.Rerun(ctx, ticket.ID, "alice"); err != nil {
		t.Fatal(err)
	}
	current, _, err := store.Apply(ctx, ticket.ID, StateWorking, Transition{State: StatePRReady, PRNumber: 8, Shipping: "{}"})
	if err != nil {
		t.Fatal(err)
	}
	if _, matched, err := store.SetShipping(ctx, first, Shipped{Failed: true, Message: "Old check failed."}); err != nil || matched {
		t.Fatalf("stale shipping result applied: %v %v", matched, err)
	}
	if _, matched, err := store.SetPRState(ctx, first, PRUpdate{Number: 7, State: PRClosed, At: at}); err != nil || matched {
		t.Fatalf("stale PR result applied: %v %v", matched, err)
	}
	failed, matched, err := store.SetShipping(ctx, current, Shipped{Failed: true, Message: "Current check failed."})
	if err != nil || !matched || failed.FailureGeneration != 1 || failed.FailedAt == nil || !failed.FailedAt.Equal(at) {
		t.Fatalf("current shipping failure not recorded: %+v %v %v", failed, matched, err)
	}
	// State, PR number and PR metadata can all be unchanged during
	// a refailure; the stable failure generation distinguishes attempts.
	if _, _, err = store.Apply(ctx, ticket.ID, StateFailed, Transition{State: StateWorking}); err != nil {
		t.Fatal(err)
	}
	ready, _, err := store.Apply(ctx, ticket.ID, StateWorking, Transition{State: StatePRReady, PRNumber: 8, Shipping: "{}"})
	if err != nil {
		t.Fatal(err)
	}
	if _, matched, err := store.SetShipping(ctx, current, Shipped{Failed: true}); err != nil || matched {
		t.Fatalf("old generation shipping result applied: %v %v", matched, err)
	}
	refailed, matched, err := store.SetShipping(ctx, ready, Shipped{Failed: true})
	if err != nil || !matched || refailed.FailureGeneration != 2 {
		t.Fatalf("new failure not recorded: %+v %v %v", refailed, matched, err)
	}
	if _, matched, err := store.SetPRState(ctx, failed, PRUpdate{Number: 8, State: PRClosed, At: at}); err != nil || matched {
		t.Fatalf("old generation PR result applied: %v %v", matched, err)
	}
	got := reload(t, store, ticket.ID)
	if got.State != StateFailed || got.PRState != PROpen || got.FailureGeneration != 2 {
		t.Fatalf("new failure altered: %+v", got)
	}
}
