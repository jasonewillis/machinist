package controlplane

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/owainlewis/machinist/internal/tickets"
)

func TestJobsSourceClosureReconcilesWithoutChangingAttempts(t *testing.T) {
	f := newFixture(t)
	f.server.config.GitHub.Repositories = []string{"owner/repo"}
	failedAt := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	now := failedAt.Add(30 * time.Minute)
	f.store.SetClock(func() time.Time { return failedAt })
	f.server.now = func() time.Time { return now }

	issue := func(number int, state, reason string, closedAt time.Time) map[string]any {
		return map[string]any{"number": number, "html_url": fmt.Sprintf("https://github.com/owner/repo/issues/%d", number),
			"state": state, "state_reason": reason, "closed_at": closedAt}
	}
	makeTicket := func(n int, sourceURL, state string, linkedClosed bool) tickets.Ticket {
		t.Helper()
		ticket, _, err := f.store.CreateTicket(t.Context(), tickets.NewTicket{
			Source: "github", Origin: "github", Repo: "owner/repo", SourceURL: sourceURL,
			Title: "Synthetic work", Body: "Synthetic request", Agent: "default", CreatedBy: "alice",
			SourceKey: fmt.Sprintf("github:issue:owner/repo#%d", n),
		})
		if err != nil {
			t.Fatal(err)
		}
		transition := tickets.Transition{State: state}
		if linkedClosed || state == tickets.StatePRReady {
			transition.PRNumber = n + 100
		}
		ticket, _, err = f.store.Apply(t.Context(), ticket.ID, tickets.StateWorking, transition)
		if err != nil {
			t.Fatal(err)
		}
		if linkedClosed {
			ticket, _, err = f.store.SetPRState(t.Context(), ticket, tickets.PRUpdate{Number: ticket.PRNumber, State: tickets.PRClosed, At: failedAt})
			if err != nil {
				t.Fatal(err)
			}
			f.github.SetBranchPR(ticket.Branch(), ticket.PRNumber, "CLOSED", false)
		}
		return ticket
	}
	var originals []tickets.Ticket
	for n := 1; n <= 13; n++ {
		sourceURL := fmt.Sprintf("https://github.com/owner/repo/issues/%d", n)
		if n == 10 {
			sourceURL = "https://github.com/other/repo/issues/10"
		}
		originals = append(originals, makeTicket(n, sourceURL, tickets.StateFailed, n >= 3 && n <= 7))
		reason, state, at := "completed", "closed", failedAt.Add(time.Minute)
		switch n {
		case 6:
			reason = "not_planned"
		case 7, 8:
			state, reason, at = "open", "", time.Time{}
		case 9:
			reason = ""
		case 12:
			at = failedAt.Add(-time.Minute)
		}
		value := issue(n, state, reason, at)
		if n == 11 {
			value["number"] = 999
		}
		f.github.SetIssueEvidence(n, value)
		if n == 2 {
			f.github.SetBranchPR(originals[n-1].Branch(), 501, "MERGED", false)
		}
		if n == 13 {
			f.github.SetBranchPR(originals[n-1].Branch(), 502, "OPEN", false)
		}
	}
	for n := 14; n <= 20; n++ {
		makeTicket(n, fmt.Sprintf("https://github.com/owner/repo/issues/%d", n), tickets.StatePRReady, false)
	}
	call := func(query string) tickets.TicketPage {
		t.Helper()
		res, raw := f.call(t, http.MethodGet, "/api/v1/tickets?repo=owner%2Frepo&reconcile=1&"+query, f.token, nil)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("status=%d body=%s", res.StatusCode, raw)
		}
		var page tickets.TicketPage
		if err := json.Unmarshal(raw, &page); err != nil {
			t.Fatal(err)
		}
		return page
	}
	before := len(f.github.Calls())
	page := call("view=board")
	if page.Counts.Failed != 7 || page.Counts.SourceClosed != 6 || page.Counts.NeedsPerson != 7 || page.Total != 20 {
		t.Fatalf("board counts=%+v total=%d, want seven failed, six closed, seven review", page.Counts, page.Total)
	}
	// Original failure, PR link and run metadata are never rewritten. The
	// observed disposition only affects the requested view and its filter.
	for i, old := range originals {
		got, err := f.store.Ticket(t.Context(), old.ID)
		if err != nil || got.State != tickets.StateFailed || got.PRNumber != old.PRNumber ||
			got.PRState != old.PRState || got.MergedAt != nil || got.SourceClosureReason != "" {
			t.Fatalf("attempt %d changed: %+v, %v", i+1, got, err)
		}
	}
	calls := f.github.Calls()[before:]
	for _, call := range calls {
		if strings.Contains(call, "other/repo") || strings.Contains(call, "/issues/10") ||
			(!strings.HasPrefix(call, "api --method GET ") && !strings.HasPrefix(call, "pr list ")) {
			t.Fatalf("unsafe lookup: %s", call)
		}
	}
	// Filter count, pagination and whole-board counts agree.
	if p := call("state=failed&limit=3&offset=0"); p.Total != 7 || len(p.Tickets) != 3 || !p.HasMore || p.Counts.SourceClosed != 6 {
		t.Fatalf("failed page: %+v", p)
	}
	if p := call("state=source_closed&limit=5&offset=0"); p.Total != 6 || len(p.Tickets) != 5 || !p.HasMore {
		t.Fatalf("closed page: %+v", p)
	}
	if p := call("state=failed,source_closed&limit=20"); p.Total != 13 || len(p.Tickets) != 13 {
		t.Fatalf("combined page: %+v", p)
	}
	if len(f.github.Calls()) != before+len(calls) {
		t.Fatal("Jobs polling did not reuse fresh bounded observations")
	}
	res, raw := f.call(t, http.MethodGet, "/api/v1/tickets/"+originals[0].ID, f.token, nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"source_closure_reason":"completed"`) ||
		!strings.Contains(string(raw), `"state":"failed"`) {
		t.Fatalf("history detail: %d %s", res.StatusCode, raw)
	}
	// A reopened source and a reopened original PR become active again as
	// soon as the cache refreshes. Failed reads likewise cannot hide work.
	now = now.Add(sourceClosureTTL + time.Second)
	f.github.SetIssueEvidence(1, issue(1, "open", "", time.Time{}))
	f.github.SetBranchPR(originals[2].Branch(), originals[2].PRNumber, "OPEN", false)
	f.github.FailOn("/issues/4", "HTTP 503")
	page = call("view=board")
	if page.Counts.Failed != 10 || page.Counts.SourceClosed != 3 || page.Counts.NeedsPerson != 7 || page.Total != 20 {
		t.Fatalf("reopened/unverified board: %+v", page.Counts)
	}
}

func TestClosureIssueRejectsUnverifiedIdentity(t *testing.T) {
	base := tickets.Ticket{State: tickets.StateFailed, Source: "github", Origin: "github", Repo: "owner/repo", SourceURL: "https://github.com/owner/repo/issues/1"}
	if n, ok := closureIssue(base); !ok || n != 1 {
		t.Fatal("valid canonical source refused")
	}
	for _, url := range []string{"https://github.com.evil.test/owner/repo/issues/1", "https://github.com:443/owner/repo/issues/1",
		"https://github.com/other/repo/issues/1", "https://github.com/owner/repo/pull/1", "https://github.com/owner/repo/issues/01",
		"https://github.com/owner/repo/issues/1?x=1", "https://github.com/owner/repo/issues/1#fragment", "http://github.com/owner/repo/issues/1"} {
		ticket := base
		ticket.SourceURL = url
		if _, ok := closureIssue(ticket); ok {
			t.Errorf("trusted noncanonical source %s", url)
		}
	}
	base.IssueNumber = 2
	if _, ok := closureIssue(base); ok {
		t.Fatal("trusted mismatched issue identity")
	}
}
