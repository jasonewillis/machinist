package controlplane

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/owainlewis/machinist/internal/tickets"
)

func TestDurableLegacyDispositionBoardListDetailRevokeReopenRetry(t *testing.T) {
	f, examples, sha, _, now, path := newLegacyDispositionFixture(t)
	input := func(x legacyExample) legacyPreviewRequest {
		return legacyPreviewRequest{Kind: x.kind, LatestRunID: x.runID, OldPR: x.oldPR, IssueNumber: x.issue, OriginalBase: x.oldBase, SourceClosedAt: x.closedAt, ReplacementPR: x.replacement, ReplacementSHA: sha, ReplacementBase: x.newBase, Rationale: "Fictional explicit durable attestation"}
	}
	endpoint := func(x legacyExample) string { return "/api/v1/tickets/" + x.ticket.ID + "/dispositions" }
	for _, x := range examples {
		f.github.SetTimelinePage(x.issue, 1, []map[string]any{{"id": x.issue * 100, "event": "closed", "created_at": x.closedAt}})
		f.github.SetTimelinePage(x.oldPR, 1, []map[string]any{{"id": x.oldPR * 100, "event": "closed", "created_at": x.closedAt.Add(time.Minute)}})
	}
	originals := map[string]tickets.Ticket{}
	runs := map[string][]tickets.Run{}
	entries := map[string][]tickets.Entry{}
	for _, x := range examples {
		ticket, err := f.store.Ticket(t.Context(), x.ticket.ID)
		if err != nil {
			t.Fatal(err)
		}
		originals[ticket.ID] = ticket
		runs[ticket.ID], err = f.store.Runs(t.Context(), ticket.ID)
		if err != nil {
			t.Fatal(err)
		}
		entries[ticket.ID], err = f.store.Entries(t.Context(), ticket.ID)
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, scope := range []struct{ role, scope string }{{tickets.RoleOperator, tickets.ScopeRead}, {tickets.RoleOperator, tickets.ScopeRun}, {tickets.RoleRunner, tickets.ScopeAll}} {
		token, err := f.store.CreateScopedToken(t.Context(), scope.role+scope.scope, scope.role, scope.scope)
		if err != nil {
			t.Fatal(err)
		}
		before := len(f.github.Calls())
		res, _ := f.call(t, http.MethodPost, endpoint(examples[0]), token, input(examples[0]))
		if res.StatusCode != http.StatusForbidden || len(f.github.Calls()) != before {
			t.Fatalf("unauthorized create %d", res.StatusCode)
		}
		res, _ = f.call(t, http.MethodPost, endpoint(examples[0])+"/fictional/revoke", token, map[string]string{"reason": "no authority"})
		if res.StatusCode != http.StatusForbidden {
			t.Fatalf("unauthorized revoke %d", res.StatusCode)
		}
		res, _ = f.call(t, http.MethodGet, endpoint(examples[0]), token, nil)
		if res.StatusCode != http.StatusForbidden || len(f.github.Calls()) != before {
			t.Fatalf("unauthorized history %d", res.StatusCode)
		}

	}
	create := func(x legacyExample) string {
		res, raw := f.call(t, http.MethodPost, endpoint(x), f.token, input(x))
		var got struct {
			ID string `json:"receipt_id"`
		}
		if res.StatusCode != http.StatusCreated || json.Unmarshal(raw, &got) != nil || got.ID == "" {
			t.Fatalf("create %d %s", res.StatusCode, raw)
		}
		return got.ID
	}
	revoke := func(x legacyExample, id string) {
		res, raw := f.call(t, http.MethodPost, endpoint(x)+"/"+id+"/revoke", f.token, map[string]string{"reason": "Fictional operator revocation"})
		if res.StatusCode != http.StatusNoContent {
			t.Fatalf("revoke %d %s", res.StatusCode, raw)
		}
	}
	board := func(failed, closed int) tickets.TicketPage {
		res, raw := f.call(t, http.MethodGet, "/api/v1/tickets?repo=owner%2Frepo&view=board&reconcile=1", f.token, nil)
		var page tickets.TicketPage
		if res.StatusCode != http.StatusOK || json.Unmarshal(raw, &page) != nil || page.Counts.Failed != failed || page.Counts.SourceClosed != closed || page.Counts.Done != 0 {
			t.Fatalf("board expected %d/%d %d %s", failed, closed, res.StatusCode, raw)
		}
		res, raw = f.call(t, http.MethodGet, "/api/v1/tickets?repo=owner%2Frepo&state=source_closed&reconcile=1", f.token, nil)
		var list tickets.TicketPage
		if res.StatusCode != http.StatusOK || json.Unmarshal(raw, &list) != nil || list.Total != closed || list.Counts != page.Counts {
			t.Fatalf("list %d %s", res.StatusCode, raw)
		}
		return page
	}
	detail := func(x legacyExample, want string) {
		res, raw := f.call(t, http.MethodGet, "/api/v1/tickets/"+x.ticket.ID, f.token, nil)
		var got struct {
			Ticket  tickets.Ticket
			Runs    []tickets.Run
			Entries []tickets.Entry
		}
		if res.StatusCode != http.StatusOK || json.Unmarshal(raw, &got) != nil || got.Ticket.State != tickets.StateFailed || !reflect.DeepEqual(got.Runs, runs[x.ticket.ID]) || !reflect.DeepEqual(got.Entries, entries[x.ticket.ID]) {
			t.Fatalf("detail %d %s", res.StatusCode, raw)
		}
		if want == "" {
			if got.Ticket.LegacyDisposition != nil || got.Ticket.SourceClosureReason != "" {
				t.Fatalf("stale detail %s", raw)
			}
		} else if got.Ticket.LegacyDisposition == nil || got.Ticket.LegacyDisposition.Kind != want || got.Ticket.LegacyDisposition.OriginalBase != x.oldBase || got.Ticket.LegacyDisposition.ReplacementBase != x.newBase || got.Ticket.LegacyDisposition.ReplacementSHA != sha {
			t.Fatalf("receipt detail %s", raw)
		}
	}
	board(2, 0)
	first, second := examples[0], examples[1]
	// Current merge hold remains active, even if all GitHub evidence matches.
	_, changed, err := f.store.Apply(t.Context(), first.ticket.ID, tickets.StateFailed, tickets.Transition{State: tickets.StateFailed, MergeGate: &tickets.MergeGate{Decision: "human_review", Risk: "high", Reason: "Synthetic hold"}})
	if err != nil || !changed {
		t.Fatal(err)
	}
	before := len(f.github.Calls())
	res, _ := f.call(t, http.MethodPost, endpoint(first), f.token, input(first))
	if res.StatusCode != http.StatusConflict || len(f.github.Calls()) != before {
		t.Fatalf("hold %d", res.StatusCode)
	}
	_, changed, err = f.store.Apply(t.Context(), first.ticket.ID, tickets.StateFailed, tickets.Transition{State: tickets.StateFailed, MergeGate: &tickets.MergeGate{Decision: "approve", Risk: "low", Reason: "Synthetic fixture"}})
	if err != nil || !changed {
		t.Fatal(err)
	}
	// Save original metadata after synthetic hold changes only; no receipt has been created yet.
	originals[first.ticket.ID], err = f.store.Ticket(t.Context(), first.ticket.ID)
	if err != nil {
		t.Fatal(err)
	}
	a, b := create(first), create(second)
	adminAuth, err := f.store.Authenticate(t.Context(), f.token)
	if err != nil {
		t.Fatal(err)
	}
	// Preview does not pretend to override a persisted/revoked receipt.
	res, _ = f.call(t, http.MethodPost, "/api/v1/tickets/"+first.ticket.ID+"/disposition-preview", f.token, input(first))
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("persisted preview %d", res.StatusCode)
	}

	res, _ = f.call(t, http.MethodPost, endpoint(first), f.token, input(first))
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate receipt %d", res.StatusCode)
	}
	page := board(0, 2)
	for _, row := range page.Tickets {
		if row.State != tickets.StateFailed || row.LegacyDisposition == nil || row.SourceClosureReason != "completed" {
			t.Fatalf("not historical %+v", row)
		}
	}
	for _, x := range examples {
		detail(x, x.kind)
		current, err := f.store.Ticket(t.Context(), x.ticket.ID)
		if err != nil || !reflect.DeepEqual(current, originals[x.ticket.ID]) {
			t.Fatalf("changed original %+v %v", current, err)
		}
	}
	// Revocation immediately defeats a still-fresh positive cache in detail and board.
	revoke(first, a)
	res, _ = f.call(t, http.MethodPost, "/api/v1/tickets/"+first.ticket.ID+"/disposition-preview", f.token, input(first))
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("revoked preview %d", res.StatusCode)
	}
	detail(first, "")
	board(1, 1)
	// Reopen source and reclose in the SAME second: changed event identity
	// prevents reuse, even though state and timestamp are identical again.
	f.github.SetIssueEvidence(second.issue, map[string]any{"number": second.issue, "html_url": second.ticket.SourceURL, "state": "open", "state_reason": ""})
	*now = now.Add(6 * time.Minute)
	board(2, 0)
	detail(second, "")
	newEvent := second.issue*100 + 2
	f.github.SetIssueEvidence(second.issue, map[string]any{"number": second.issue, "html_url": second.ticket.SourceURL, "state": "closed", "state_reason": "completed", "closed_at": second.closedAt})
	f.github.SetTimelinePage(second.issue, 1, []map[string]any{{"id": second.issue * 100, "event": "closed", "created_at": second.closedAt}, {"id": newEvent - 1, "event": "reopened", "created_at": second.closedAt}, {"id": newEvent, "event": "closed", "created_at": second.closedAt}})
	*now = now.Add(6 * time.Minute)
	board(2, 0)
	detail(second, "")
	// Explicit admin reattestation after revocation is a new immutable receipt.
	revoke(second, b)
	c := create(second)
	if c == b {
		t.Fatal("overwrote receipt")
	}
	board(1, 1)
	detail(second, second.kind)
	oldAt := second.closedAt.Add(time.Minute)
	oldID := second.oldPR * 100
	f.github.SetTimelinePage(second.oldPR, 1, []map[string]any{{"id": oldID, "event": "closed", "created_at": oldAt}, {"id": oldID + 1, "event": "reopened", "created_at": oldAt}, {"id": oldID + 2, "event": "closed", "created_at": oldAt}})
	*now = now.Add(6 * time.Minute)
	board(2, 0)
	detail(second, "")
	// A new synthetic run makes the old receipt irrelevant regardless of cache.
	if _, changed, err = f.store.Apply(t.Context(), second.ticket.ID, tickets.StateFailed, tickets.Transition{State: tickets.StateWorking}); err != nil || !changed {
		t.Fatal(err)
	}
	if _, err = f.store.QueueRun(t.Context(), second.ticket.ID, "codex"); err != nil {
		t.Fatal(err)
	}
	board(1, 0)
	currentRuns, err := f.store.Runs(t.Context(), second.ticket.ID)
	if err != nil || len(currentRuns) != 2 || !reflect.DeepEqual(currentRuns[0], runs[second.ticket.ID][0]) {
		t.Fatalf("old spend/history changed: %+v %v", currentRuns, err)
	}
	res, raw := f.call(t, http.MethodGet, endpoint(second), f.token, nil)
	var history []tickets.StoredLegacyDisposition
	if res.StatusCode != http.StatusOK || json.Unmarshal(raw, &history) != nil || len(history) != 2 {
		t.Fatalf("history %d %s", res.StatusCode, raw)
	}
	foundRevoked, foundActive := false, false
	for _, row := range history {
		if row.ID == b && row.Receipt.ActorID == adminAuth.ID && row.RevokedAt != nil && row.RevokedBy == adminAuth.ID && row.RevokeReason != "" {
			foundRevoked = true
		}
		if row.ID == c && row.Receipt.ActorID == adminAuth.ID && row.RevokedAt == nil {
			foundActive = true
		}
	}
	if !foundRevoked || !foundActive {
		t.Fatalf("receipt audit incomplete %+v", history)
	}
	// Verify actual durable records through a reopen of the synthetic database.
	f.http.Close()
	if err = f.store.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var count, revoked int
	if err = db.QueryRow("SELECT COUNT(*),SUM(CASE WHEN revoked_at IS NOT NULL THEN 1 ELSE 0 END) FROM legacy_dispositions").Scan(&count, &revoked); err != nil || count != 3 || revoked != 2 {
		t.Fatalf("durable receipts %d revoked %d %v", count, revoked, err)
	}
}
