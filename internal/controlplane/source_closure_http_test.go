package controlplane

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/owainlewis/machinist/internal/tickets"
)

func TestJobsSourceClosureReconcilesWithoutChangingAttempts(t *testing.T) {
	f := newFixture(t)
	f.server.config.GitHub.Repositories = []string{"owner/repo"}
	// Allow every candidate to reach the fake GitHub concurrently so selected
	// blocked lookups cannot starve the deliberately unblocked observation.
	f.server.githubSem = make(chan struct{}, sourceClosureBatch)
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
	// All six closed observations expire together. Allow one to settle while
	// five are blocked: the old concurrent GET reported 12 Failed / 1 Closed
	// source, despite no source changing since the 7 / 6 snapshot.
	now = now.Add(sourceClosureTTL + time.Second)
	release := f.github.BlockIssues(2, 3, 4, 5, 6)
	defer release()
	concurrent := func(ctx context.Context) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/tickets?repo=owner%2Frepo&reconcile=1&view=board", nil).WithContext(ctx)
		rec := httptest.NewRecorder()
		f.server.listTickets(rec, req, "")
		return rec
	}
	first := make(chan *httptest.ResponseRecorder, 1)
	go func() { first <- concurrent(t.Context()) }()
	deadline := time.After(3 * time.Second)
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		if _, ok := f.server.observedSourceClosure(originals[0]); ok {
			break
		}
		select {
		case <-deadline:
			t.Fatal("unblocked observation did not settle")
		case <-tick.C:
		}
	}
	wait, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	pending := concurrent(wait)
	if pending.Code != http.StatusServiceUnavailable || strings.Contains(pending.Body.String(), `"counts"`) {
		t.Fatalf("concurrent refresh returned authoritative partial counts: %d %s", pending.Code, pending.Body.String())
	}
	joined := make(chan *httptest.ResponseRecorder, 1)
	go func() { joined <- concurrent(t.Context()) }()
	release()
	for _, response := range []<-chan *httptest.ResponseRecorder{first, joined} {
		select {
		case rec := <-response:
			var got tickets.TicketPage
			if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil ||
				got.Counts.Failed != 7 || got.Counts.SourceClosed != 6 || got.Counts.NeedsPerson != 7 {
				t.Fatalf("settled concurrent count: %d %s", rec.Code, rec.Body.String())
			}
		case <-time.After(7 * time.Second):
			t.Fatal("refresh or join did not finish")
		}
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

func TestJobsSourceClosurePendingAcrossBatchesAndGeneration(t *testing.T) {
	f := newFixture(t)
	f.server.config.GitHub.Repositories = []string{"owner/repo"}
	f.server.githubSem = make(chan struct{}, sourceClosureBatch)
	failedAt := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	now := failedAt.Add(time.Hour)
	f.store.SetClock(func() time.Time { return failedAt })
	f.server.now = func() time.Time { return now }
	for n := 1; n <= 13; n++ {
		u := fmt.Sprintf("https://github.com/owner/repo/issues/%d", n)
		ticket, _, err := f.store.CreateTicket(t.Context(), tickets.NewTicket{
			Source: "github", Origin: "github", Repo: "owner/repo", SourceURL: u,
			Title: "Synthetic work", Body: "Synthetic request", Agent: "default", CreatedBy: "alice",
			SourceKey: fmt.Sprintf("github:issue:owner/repo#%d", n),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := f.store.Apply(t.Context(), ticket.ID, tickets.StateWorking, tickets.Transition{State: tickets.StateFailed}); err != nil {
			t.Fatal(err)
		}
		f.github.SetIssueEvidence(n, map[string]any{"number": n, "html_url": u, "state": "closed", "state_reason": "completed", "closed_at": failedAt.Add(time.Minute)})
	}
	call := func(ctx context.Context) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/tickets?repo=owner%2Frepo&reconcile=1&view=board", nil).WithContext(ctx)
		f.server.listTickets(rec, req, "")
		return rec
	}
	assertPending := func(rec *httptest.ResponseRecorder) {
		t.Helper()
		if rec.Code != http.StatusServiceUnavailable || strings.Contains(rec.Body.String(), `"counts"`) {
			t.Fatalf("expected pending without counts: %d %s", rec.Code, rec.Body.String())
		}
	}
	assertClosed := func(rec *httptest.ResponseRecorder) {
		t.Helper()
		var page tickets.TicketPage
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &page) != nil || page.Counts.SourceClosed != 13 || page.Counts.Failed != 0 {
			t.Fatalf("expected 13 verified closures: %d %s", rec.Code, rec.Body.String())
		}
	}
	countIssueReads := func() int {
		count := 0
		for _, call := range f.github.Calls() {
			if strings.HasPrefix(call, "api --method GET repos/owner/repo/issues/") {
				count++
			}
		}
		return count
	}
	assertTwoBatches := func() {
		t.Helper()
		before := countIssueReads()
		assertPending(call(t.Context()))
		if got := countIssueReads() - before; got != sourceClosureBatch {
			t.Fatalf("refresh used %d issue reads instead of %d", got, sourceClosureBatch)
		}
		assertClosed(call(t.Context()))
	}
	assertTwoBatches()
	now = now.Add(sourceClosureTTL + time.Second)
	assertTwoBatches()

	// Block every lookup to make both a parent cancellation and a new auth
	// generation deterministic, independently of which 12 candidates rank first.
	all := []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13}
	runInterrupted := func(cancelParent bool) {
		t.Helper()
		now = now.Add(sourceClosureTTL + time.Second)
		release := f.github.BlockIssues(all...)
		defer release()
		before := countIssueReads()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		first := make(chan *httptest.ResponseRecorder, 1)
		go func() { first <- call(ctx) }()
		deadline := time.After(3 * time.Second)
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		for countIssueReads() == before {
			select {
			case <-deadline:
				t.Fatal("blocked lookups did not start")
			case <-tick.C:
			}
		}
		if cancelParent {
			cancel()
		} else {
			f.server.githubCache.clear()
		}
		release()
		select {
		case rec := <-first:
			assertPending(rec)
		case <-time.After(7 * time.Second):
			t.Fatal("interrupted refresh did not return")
		}
		// All 13 must be looked up again. A cancelled or old-generation
		// result must not cache an authoritative negative.
		assertTwoBatches()
	}
	runInterrupted(false)
	runInterrupted(true)
}

func TestJobsSourceClosureNegativeTTLDoesNotStarveHealthyOlderCandidates(t *testing.T) {
	f := newFixture(t)
	f.server.config.GitHub.Repositories = []string{"owner/repo"}
	f.server.githubSem = make(chan struct{}, sourceClosureBatch)
	base := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	failedAt := base
	now := base.Add(time.Hour)
	f.store.SetClock(func() time.Time { return failedAt })
	f.server.now = func() time.Time { return now }
	for n := 1; n <= 120; n++ {
		// 108 newer unreadable tickets are encountered before 12 older healthy
		// closures under the store's newest-first ordering.
		failedAt = base.Add(time.Duration(n) * time.Second)
		u := fmt.Sprintf("https://github.com/owner/repo/issues/%d", n)
		ticket, _, err := f.store.CreateTicket(t.Context(), tickets.NewTicket{
			Source: "github", Origin: "github", Repo: "owner/repo", SourceURL: u,
			Title: "Synthetic work", Body: "Synthetic request", Agent: "default", CreatedBy: "alice",
			SourceKey: fmt.Sprintf("github:issue:owner/repo#%d", n),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err = f.store.Apply(t.Context(), ticket.ID, tickets.StateWorking, tickets.Transition{State: tickets.StateFailed}); err != nil {
			t.Fatal(err)
		}
		if n <= 12 {
			f.github.SetIssueEvidence(n, map[string]any{"number": n, "html_url": u, "state": "closed", "state_reason": "completed", "closed_at": failedAt.Add(time.Minute)})
		} else {
			f.github.RemoveIssue(n)
		}
	}
	reads := func() int {
		count := 0
		for _, call := range f.github.Calls() {
			if strings.HasPrefix(call, "api --method GET repos/owner/repo/issues/") {
				count++
			}
		}
		return count
	}
	for poll := 1; poll <= 11; poll++ {
		before := reads()
		res, raw := f.call(t, http.MethodGet, "/api/v1/tickets?repo=owner%2Frepo&reconcile=1&view=board", f.token, nil)
		if got := reads() - before; got > sourceClosureBatch {
			t.Fatalf("poll %d used %d issue reads", poll, got)
		}
		if poll < 10 {
			if res.StatusCode != http.StatusServiceUnavailable || strings.Contains(string(raw), `"counts"`) {
				t.Fatalf("poll %d expected pending: %d", poll, res.StatusCode)
			}
		} else {
			var page tickets.TicketPage
			if res.StatusCode != http.StatusOK || json.Unmarshal(raw, &page) != nil || page.Counts.SourceClosed != 12 || page.Counts.Failed != 108 {
				t.Fatalf("poll %d expected 12 closed, 108 active: %d %s", poll, res.StatusCode, raw)
			}
		}
		// Simulate one fully spent five-second lookup window plus the two-
		// second Jobs poll interval. Early negative retries become due
		// before all older candidates have first been attempted.
		now = now.Add(7 * time.Second)
	}
	if reads() != 132 {
		t.Fatalf("expected 120 first attempts and 12 opportunistic retries, got %d", reads())
	}
}

func TestSourceClosureObservationRetentionIsBoundedAndIdentityScoped(t *testing.T) {
	cache := sourceClosureCache{}
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	var protected []tickets.Ticket
	for n := 0; n < tickets.SourceClosureCandidateLimit+sourceClosureBatch; n++ {
		id := fmt.Sprintf("a-%03d", n)
		ticket := tickets.Ticket{ID: id, UpdatedAt: now.Add(time.Duration(n) * time.Second), SourceURL: fmt.Sprintf("https://github.com/owner/a/issues/%d", n+1)}
		cache.put(id, closureObservation{repo: "owner/a", ticketUpdated: ticket.UpdatedAt, sourceURL: ticket.SourceURL, generation: 4, expires: now})
		if n >= sourceClosureBatch {
			protected = append(protected, ticket)
		}
	}
	cache.put("other-repo", closureObservation{repo: "owner/b", generation: 4, expires: now})
	cache.put("old-generation", closureObservation{repo: "owner/a", generation: 3, expires: now})
	cache.prune(protected, 4)
	if len(cache.byID) != tickets.SourceClosureCandidateLimit+1 {
		t.Fatalf("cache retained %d entries", len(cache.byID))
	}
	for _, ticket := range protected {
		if _, matches := cache.observation(ticket, 4); !matches {
			t.Fatalf("evicted settled candidate %s", ticket.ID)
		}
		if _, fresh := cache.lookup(ticket, now.Add(time.Minute), 4); fresh {
			t.Fatalf("accepted expired observation %s as fresh", ticket.ID)
		}
	}
	ticket := protected[0]
	if _, matches := cache.observation(ticket, 5); matches {
		t.Fatal("reused a previous generation")
	}
	ticket.UpdatedAt = ticket.UpdatedAt.Add(time.Second)
	if _, matches := cache.observation(ticket, 4); matches {
		t.Fatal("reused a previous attempt")
	}
	if _, ok := cache.byID["other-repo"]; !ok {
		t.Fatal("evicted another repository's settled progress")
	}
}
