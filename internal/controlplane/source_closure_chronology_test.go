package controlplane

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/owainlewis/machinist/internal/ghclient"
	"github.com/owainlewis/machinist/internal/tickets"
)

// The runner succeeded, but the control plane later failed the attempt when
// shipping checks failed. Closing the linked PR updates ticket metadata again.
func TestJobsSourceClosureUsesActualShippingFailureChronology(t *testing.T) {
	f := newFixture(t)
	f.server.config.GitHub.Repositories = []string{"owner/repo"}
	base := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	at := base
	f.store.SetClock(func() time.Time { return at })
	f.server.now = func() time.Time { return base.Add(time.Hour) }

	cases := []struct {
		closedAt      time.Time
		wrongIdentity bool
		wantClosed    bool
	}{
		// The actual defect: source closes after shipping fails but before
		// Machinist learns that the linked PR closed.
		{base.Add(3 * time.Minute), false, true},
		// Runner completion is not the attempt's terminal failure.
		{base.Add(90 * time.Second), false, false},
		// Still preserve the pre-existing positive, after metadata update.
		{base.Add(5 * time.Minute), false, true},
		// Correct chronology alone does not authorize a mismatching source.
		{base.Add(3 * time.Minute), true, false},
	}
	var originals []tickets.Ticket
	for index, tc := range cases {
		n := index + 1
		at = base
		u := fmt.Sprintf("https://github.com/owner/repo/issues/%d", n)
		ticket, _, err := f.store.CreateTicket(t.Context(), tickets.NewTicket{
			Source: "github", Origin: "github", Repo: "owner/repo", SourceURL: u, IssueNumber: n,
			Title: "Synthetic work", Body: "Synthetic request", Agent: "default", CreatedBy: "alice",
			SourceKey: fmt.Sprintf("github:issue:owner/repo#%d", n),
		})
		if err != nil {
			t.Fatal(err)
		}
		run, err := f.store.QueueRun(t.Context(), ticket.ID, "codex")
		if err != nil {
			t.Fatal(err)
		}
		claim, err := f.store.ClaimRun(t.Context(), "runner-1", []string{"codex"}, base.Add(time.Hour), nil)
		if err != nil || claim == nil || claim.Run.ID != run.ID {
			t.Fatalf("claim=%+v, err=%v", claim, err)
		}
		at = base.Add(time.Minute)
		ticket, _, err = f.store.CompleteRun(t.Context(), tickets.RunCompletion{RunID: run.ID, Status: tickets.RunSucceeded}, func(tickets.Ticket, string) tickets.Transition {
			return tickets.Transition{State: tickets.StatePRReady, PRNumber: n + 100, Shipping: "{}"}
		})
		if err != nil || ticket.State != tickets.StatePRReady {
			t.Fatalf("runner completion=%+v, err=%v", ticket, err)
		}
		at = base.Add(2 * time.Minute)
		ticket, _, err = f.store.SetShipping(t.Context(), ticket, tickets.Shipped{Failed: true, Message: "Required check failed."})
		if err != nil || ticket.State != tickets.StateFailed {
			t.Fatalf("shipping failure=%+v, err=%v", ticket, err)
		}
		at = base.Add(4 * time.Minute)
		ticket, _, err = f.store.SetPRState(t.Context(), ticket, tickets.PRUpdate{Number: n + 100, State: tickets.PRClosed, At: at})
		if err != nil || ticket.State != tickets.StateFailed || !ticket.UpdatedAt.Equal(at) {
			t.Fatalf("PR close=%+v, err=%v", ticket, err)
		}
		f.github.SetBranchPR(ticket.Branch(), ticket.PRNumber, "CLOSED", false)
		issueNumber := n
		if tc.wrongIdentity {
			issueNumber = 999
		}
		f.github.SetIssueEvidence(n, map[string]any{"number": issueNumber, "html_url": u, "state": "closed", "state_reason": "completed", "closed_at": tc.closedAt})
		originals = append(originals, ticket)
	}

	response, body := f.call(t, http.MethodGet, "/api/v1/tickets?repo=owner%2Frepo&reconcile=1&view=board", f.token, nil)
	var page tickets.TicketPage
	if response.StatusCode != http.StatusOK || json.Unmarshal(body, &page) != nil || page.Counts.Failed != 2 || page.Counts.SourceClosed != 2 {
		t.Fatalf("expected 2 closed, 2 active: %d %s", response.StatusCode, body)
	}
	for i, old := range originals {
		got, err := f.store.Ticket(t.Context(), old.ID)
		if err != nil || got.State != tickets.StateFailed || got.PRState != tickets.PRClosed || got.MergedAt != nil || got.SourceClosureReason != "" || !got.UpdatedAt.Equal(old.UpdatedAt) {
			t.Fatalf("changed original: %+v, err=%v", got, err)
		}
		runs, err := f.store.Runs(t.Context(), old.ID)
		if err != nil || len(runs) != 1 || runs[0].Status != tickets.RunSucceeded {
			t.Fatalf("changed runner history: %+v, err=%v", runs, err)
		}
		reconciled := false
		for _, row := range page.Tickets {
			if row.ID == old.ID {
				reconciled = row.SourceClosureReason == "completed"
			}
		}
		if reconciled != cases[i].wantClosed {
			t.Fatalf("case %d: reconciled=%v want=%v", i, reconciled, cases[i].wantClosed)
		}
	}
}

func TestSourceClosureChronologyLegacyAndIdentity(t *testing.T) {
	base := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	now := base.Add(time.Hour)
	ticket := tickets.Ticket{ID: "t_a", Repo: "owner/repo", SourceURL: "https://github.com/owner/repo/issues/1", IssueNumber: 1, PRNumber: 101, UpdatedAt: base.Add(4 * time.Minute)}
	entry := closureObservation{identity: ticket.SourceClosureIdentity(), closed: ghclient.IssueClosure{Reason: "completed", ClosedAt: base.Add(3 * time.Minute)}}
	// A legacy row has no actual transition receipt; do not move it into
	// history on evidence that preceded the conservative last-update bound.
	if _, ok := sourceClosureFromObservation(ticket, entry, true, now); ok {
		t.Fatal("inferred a legacy failure time")
	}
	entry.closed.ClosedAt = base.Add(5 * time.Minute)
	if _, ok := sourceClosureFromObservation(ticket, entry, true, now); !ok {
		t.Fatal("lost previously safe legacy disposition")
	}
	failed := base.Add(2 * time.Minute)
	ticket.FailedAt = &failed
	ticket.FailureGeneration = 1
	entry.identity = ticket.SourceClosureIdentity()
	entry.closed.ClosedAt = base.Add(3 * time.Minute)
	if _, ok := sourceClosureFromObservation(ticket, entry, true, now); !ok {
		t.Fatal("refused actual failure chronology")
	}
	entry.closed.ClosedAt = now.Add(time.Minute)
	if _, ok := sourceClosureFromObservation(ticket, entry, true, now); ok {
		t.Fatal("trusted future closure")
	}
	entry.closed.ClosedAt = base.Add(3 * time.Minute)
	if _, ok := sourceClosureFromObservation(ticket, entry, false, now); ok {
		t.Fatal("trusted stale evidence")
	}
	for _, change := range []func(*tickets.Ticket){
		func(t *tickets.Ticket) { t.FailureGeneration++ },
		func(t *tickets.Ticket) { t.ID = "t_b" },
		func(t *tickets.Ticket) { t.SourceURL = "https://github.com/owner/repo/issues/2" },
		func(t *tickets.Ticket) { t.IssueNumber++ },
		func(t *tickets.Ticket) { t.PRNumber++ },
		func(t *tickets.Ticket) { t.Repo = "owner/other" },
	} {
		newTicket := ticket
		change(&newTicket)
		if _, ok := sourceClosureFromObservation(newTicket, entry, true, now); ok {
			t.Fatal("trusted wrong attempt or source/PR identity")
		}
	}
	ticket.FailedAt = nil
	entry.identity = ticket.SourceClosureIdentity()
	entry.closed.ClosedAt = base.Add(5 * time.Minute)
	if _, ok := sourceClosureFromObservation(ticket, entry, true, now); ok {
		t.Fatal("trusted incomplete new attempt timestamp")
	}
}
