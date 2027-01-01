package controlplane

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/owainlewis/machinist/internal/fakegh"
	"github.com/owainlewis/machinist/internal/tickets"
)

type legacyExample struct {
	ticket                    tickets.Ticket
	runID                     string
	oldBase, newBase, kind    string
	issue, oldPR, replacement int
	closedAt                  time.Time
}
type legacyPullFixture func(int, string, string, bool, string) map[string]any

func newLegacyDispositionFixture(t *testing.T) (*fixture, []legacyExample, string, legacyPullFixture, *time.Time, string) {
	// Emulate old schema only in a fresh, isolated fictional SQLite fixture.
	// The preview itself never writes ticket/run/receipt data.
	path := filepath.Join(t.TempDir(), "legacy.db")
	store, err := tickets.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	at := base
	store.SetClock(func() time.Time { return at })
	var examples []legacyExample
	for i, b := range []string{"staging", "main"} {
		at = base
		n := i + 1
		ticket, _, err := store.CreateTicket(t.Context(), tickets.NewTicket{Source: "github", Origin: "github", Repo: "owner/repo", BaseBranch: b, IssueNumber: n,
			SourceURL: fmt.Sprintf("https://github.com/owner/repo/issues/%d", n), Title: "Fictional work", Body: "Synthetic", Agent: "default", CreatedBy: "alice", SourceKey: fmt.Sprintf("test-%d", n)})
		if err != nil {
			t.Fatal(err)
		}
		run, err := store.QueueRun(t.Context(), ticket.ID, "codex")
		if err != nil {
			t.Fatal(err)
		}
		claim, err := store.ClaimRun(t.Context(), "runner", []string{"codex"}, base.Add(time.Hour), nil)
		if err != nil || claim == nil || claim.Run.ID != run.ID {
			t.Fatalf("claim: %+v %v", claim, err)
		}
		at = base.Add(time.Minute)
		cost := 0.31
		ticket, _, err = store.CompleteRun(t.Context(), tickets.RunCompletion{RunID: run.ID, Status: tickets.RunSucceeded, Cost: &cost}, func(tickets.Ticket, string) tickets.Transition {
			return tickets.Transition{State: tickets.StatePRReady, PRNumber: 100 + n, Shipping: "{}"}
		})
		if err != nil {
			t.Fatal(err)
		}
		at = base.Add(2 * time.Minute)
		ticket, _, err = store.SetShipping(t.Context(), ticket, tickets.Shipped{Failed: true, Message: "Synthetic failed check."})
		if err != nil {
			t.Fatal(err)
		}
		at = base.Add(4 * time.Minute)
		ticket, _, err = store.SetPRState(t.Context(), ticket, tickets.PRUpdate{Number: 100 + n, State: tickets.PRClosed, At: at})
		if err != nil {
			t.Fatal(err)
		}
		kind := tickets.DispositionReplaced
		if b == "main" {
			kind = tickets.DispositionScopeRetired
		}
		examples = append(examples, legacyExample{ticket: ticket, runID: run.ID, oldBase: b, newBase: "staging", kind: kind, issue: n, oldPR: 100 + n, replacement: 200 + n, closedAt: base.Add(3 * time.Minute)})
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{"ALTER TABLE tickets DROP COLUMN failed_at", "ALTER TABLE tickets DROP COLUMN failure_generation"} {
		if _, err = db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = tickets.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	now := base.Add(time.Hour)
	store.SetClock(func() time.Time { return now })
	cfg := testConfig()
	cfg.GitHub.Repositories = []string{"owner/repo"}
	github := fakegh.Install(t, cfg.GitHub.Handle)
	server, err := New(cfg, store, testFactory(), "v-test", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	server.now = func() time.Time { return now }
	token, err := store.CreateToken(t.Context(), "admin", tickets.RoleOperator)
	if err != nil {
		t.Fatal(err)
	}
	web := httptest.NewServer(server.Handler())
	t.Cleanup(web.Close)
	f := fixture{server: server, store: store, http: web, token: token, github: github}
	sha := strings.Repeat("a", 40)
	pull := func(n int, b, branch string, merged bool, mergeSHA string) map[string]any {
		return map[string]any{"number": n, "state": "closed", "draft": false, "merged": merged, "merge_commit_sha": mergeSHA, "closed_at": base.Add(4 * time.Minute),
			"head": map[string]any{"sha": sha, "ref": branch, "repo": map[string]any{"full_name": "owner/repo"}},
			"base": map[string]any{"sha": sha, "ref": b, "repo": map[string]any{"full_name": "owner/repo", "default_branch": "main"}}}
	}
	for _, x := range examples {
		github.SetIssueEvidence(x.issue, map[string]any{"number": x.issue, "html_url": x.ticket.SourceURL, "state": "closed", "state_reason": "completed", "closed_at": x.closedAt})
		github.SetBranchPR(x.ticket.Branch(), x.oldPR, "CLOSED", false)
		github.SetPullEvidence(x.oldPR, pull(x.oldPR, x.oldBase, x.ticket.Branch(), false, ""))
		github.SetPullEvidence(x.replacement, pull(x.replacement, x.newBase, "replacement", true, sha))
	}
	return &f, examples, sha, pull, &now, path
}

func TestLegacyDispositionPreviewUsesRealBoardListAndDetail(t *testing.T) {
	f, examples, sha, pull, _, _ := newLegacyDispositionFixture(t)
	store, token, github, web := f.store, f.token, f.github, f.http
	for _, x := range examples {
		t.Run(x.kind, func(t *testing.T) {
			prior, err := store.Ticket(t.Context(), x.ticket.ID)
			if err != nil || prior.FailedAt != nil || prior.FailureGeneration != 0 {
				t.Fatalf("legacy: %+v %v", prior, err)
			}
			runs, err := store.Runs(t.Context(), prior.ID)
			if err != nil {
				t.Fatal(err)
			}
			entries, err := store.Entries(t.Context(), prior.ID)
			if err != nil {
				t.Fatal(err)
			}
			input := legacyPreviewRequest{Kind: x.kind, LatestRunID: x.runID, OldPR: x.oldPR, IssueNumber: x.issue, OriginalBase: x.oldBase, SourceClosedAt: x.closedAt, ReplacementPR: x.replacement, ReplacementSHA: sha, ReplacementBase: x.newBase, Rationale: "Fictional explicit attestation"}
			endpoint := "/api/v1/tickets/" + prior.ID + "/disposition-preview"
			res, body := f.call(t, http.MethodPost, endpoint, token, input)
			var got legacyPreviewResponse
			if res.StatusCode != http.StatusOK || json.Unmarshal(body, &got) != nil || !got.PreviewOnly || got.Disposition != x.kind || got.ActorID == "" || got.Board.Counts.Failed != 1 || got.Board.Counts.SourceClosed != 1 || got.Board.Counts.Done != 0 || got.List.Total != 1 || got.List.Counts != got.Board.Counts || got.Ticket.ID != prior.ID || got.Ticket.State != tickets.StateFailed || !reflect.DeepEqual(got.Runs, runs) || !reflect.DeepEqual(got.Entries, entries) {
				t.Fatalf("preview: %d %s", res.StatusCode, body)
			}
			if x.kind == tickets.DispositionScopeRetired && !strings.Contains(got.Message, "No shipment to the original target") {
				t.Fatal(got.Message)
			}
			// Actor claims in the body are not authoritative. Existing decode behavior
			// ignores an unknown field; the server derives the actual identity.
			raw, _ := json.Marshal(input)
			var forged map[string]any
			if err := json.Unmarshal(raw, &forged); err != nil {
				t.Fatal(err)
			}
			forged["actor_id"] = "forged-different-actor"
			res, body = f.call(t, http.MethodPost, endpoint, token, forged)
			var actor legacyPreviewResponse
			if res.StatusCode != http.StatusOK || json.Unmarshal(body, &actor) != nil || actor.ActorID != got.ActorID || actor.ActorID == "forged-different-actor" {
				t.Fatalf("actor spoof %d %s", res.StatusCode, body)
			}
			// No ordinary board or detail response changes afterward.
			after, err := store.Ticket(t.Context(), prior.ID)
			if err != nil || !reflect.DeepEqual(prior, after) {
				t.Fatalf("mutated ticket: %+v %v", after, err)
			}
			res, body = f.call(t, http.MethodGet, "/api/v1/tickets?view=board&reconcile=1&repo=owner%2Frepo", token, nil)
			var actual tickets.TicketPage
			if res.StatusCode != http.StatusOK || json.Unmarshal(body, &actual) != nil || actual.Counts.Failed != 2 || actual.Counts.SourceClosed != 0 {
				t.Fatalf("actual board: %d %s", res.StatusCode, body)
			}
			for name, mutate := range map[string]func(*legacyPreviewRequest){
				"wrong latest run":          func(r *legacyPreviewRequest) { r.LatestRunID = "wrong" },
				"wrong source":              func(r *legacyPreviewRequest) { r.IssueNumber++ },
				"wrong old PR":              func(r *legacyPreviewRequest) { r.OldPR++ },
				"wrong original base":       func(r *legacyPreviewRequest) { r.OriginalBase = "other" },
				"wrong replacement sha":     func(r *legacyPreviewRequest) { r.ReplacementSHA = strings.Repeat("b", 40) },
				"wrong replacement base":    func(r *legacyPreviewRequest) { r.ReplacementBase = "other" },
				"wrong source closure time": func(r *legacyPreviewRequest) { r.SourceClosedAt = r.SourceClosedAt.Add(time.Second) },
				"wrong disposition kind": func(r *legacyPreviewRequest) {
					if r.Kind == tickets.DispositionReplaced {
						r.Kind = tickets.DispositionScopeRetired
					} else {
						r.Kind = tickets.DispositionReplaced
					}
				},
			} {
				t.Run(name, func(t *testing.T) {
					bad := input
					mutate(&bad)
					res, _ := f.call(t, http.MethodPost, endpoint, token, bad)
					if res.StatusCode != http.StatusConflict {
						t.Fatalf("unsafe status %d", res.StatusCode)
					}
				})
			}
			github.SetBranchPRs(prior.Branch(), []map[string]any{{"number": x.oldPR, "state": "CLOSED", "isCrossRepository": false}, {"number": 999, "state": "OPEN", "isCrossRepository": false}})
			res, _ = f.call(t, http.MethodPost, endpoint, token, input)
			if res.StatusCode != http.StatusConflict {
				t.Fatalf("open branch %d", res.StatusCode)
			}
			github.SetBranchPR(prior.Branch(), x.oldPR, "MERGED", false)
			res, _ = f.call(t, http.MethodPost, endpoint, token, input)
			if res.StatusCode != http.StatusConflict {
				t.Fatalf("contradictory merged linked branch PR %d", res.StatusCode)
			}
			github.SetBranchPR(prior.Branch(), x.oldPR, "CLOSED", false)
			github.SetIssueEvidence(x.issue, map[string]any{"number": x.issue, "html_url": prior.SourceURL, "state": "open", "state_reason": "", "closed_at": nil})
			res, _ = f.call(t, http.MethodPost, endpoint, token, input)
			if res.StatusCode != http.StatusConflict {
				t.Fatalf("reopened issue %d", res.StatusCode)
			}
			github.SetIssueEvidence(x.issue, map[string]any{"number": x.issue, "html_url": prior.SourceURL, "state": "closed", "state_reason": "completed", "closed_at": x.closedAt})
			github.SetPullEvidence(x.oldPR, pull(x.oldPR, x.oldBase, "wrong-branch", false, ""))
			res, _ = f.call(t, http.MethodPost, endpoint, token, input)
			if res.StatusCode != http.StatusConflict {
				t.Fatalf("wrong old branch %d", res.StatusCode)
			}
			github.SetPullEvidence(x.oldPR, pull(x.oldPR, x.oldBase, x.ticket.Branch(), true, sha))
			res, _ = f.call(t, http.MethodPost, endpoint, token, input)
			if res.StatusCode != http.StatusConflict {
				t.Fatalf("actually merged old PR %d", res.StatusCode)
			}
			github.SetPullEvidence(x.oldPR, pull(x.oldPR, x.oldBase, x.ticket.Branch(), false, ""))
			github.SetPullEvidence(x.replacement, pull(x.replacement, x.newBase, "replacement", false, ""))
			res, _ = f.call(t, http.MethodPost, endpoint, token, input)
			if res.StatusCode != http.StatusConflict {
				t.Fatalf("unmerged replacement %d", res.StatusCode)
			}
			github.SetPullEvidence(x.replacement, pull(x.replacement, x.newBase, "replacement", true, ""))
			res, _ = f.call(t, http.MethodPost, endpoint, token, input)
			if res.StatusCode != http.StatusConflict {
				t.Fatalf("unknown merge hash %d", res.StatusCode)
			}
			contradictory := pull(x.replacement, x.newBase, "replacement", true, sha)
			contradictory["draft"] = true
			github.SetPullEvidence(x.replacement, contradictory)
			res, _ = f.call(t, http.MethodPost, endpoint, token, input)
			if res.StatusCode != http.StatusConflict {
				t.Fatalf("merged draft contradiction %d", res.StatusCode)
			}
			github.SetPullEvidence(x.replacement, pull(x.replacement, x.newBase, "replacement", true, sha))
			res, body = f.call(t, http.MethodGet, "/api/v1/tickets/"+prior.ID, token, nil)
			if res.StatusCode != http.StatusOK || strings.Contains(string(body), `"source_closure_reason":"completed"`) {
				t.Fatalf("ordinary detail mutated %d %s", res.StatusCode, body)
			}
			// A historical failed ticket with an explicit unresolved merge
			// gate stays active rather than becoming a preview suggestion.
			_, changed, err := store.Apply(t.Context(), prior.ID, tickets.StateFailed, tickets.Transition{State: tickets.StateFailed, MergeGate: &tickets.MergeGate{Decision: "human_review", Risk: "high", Reason: "Synthetic hold"}})
			if err != nil || !changed {
				t.Fatalf("hold setup %v %v", changed, err)
			}
			before := len(github.Calls())
			res, _ = f.call(t, http.MethodPost, endpoint, token, input)
			if res.StatusCode != http.StatusConflict || len(github.Calls()) != before {
				t.Fatalf("hold %d", res.StatusCode)
			}
			// Fixture-only removal of hold before other cases; no receipt or
			// preview modifies the recorded gate.
			_, changed, err = store.Apply(t.Context(), prior.ID, tickets.StateFailed, tickets.Transition{State: tickets.StateFailed, MergeGate: &tickets.MergeGate{Decision: "approve", Risk: "low", Reason: "Synthetic fixture"}})
			if err != nil || !changed {
				t.Fatalf("hold reset %v %v", changed, err)
			}

		})
	}
	// Same existing RBAC: scoped operator and runner cannot assert relationships.
	for _, scope := range []struct{ role, scope string }{{tickets.RoleOperator, tickets.ScopeRead}, {tickets.RoleOperator, tickets.ScopeRun}, {tickets.RoleRunner, tickets.ScopeAll}} {
		blocked, err := store.CreateScopedToken(t.Context(), scope.role+scope.scope, scope.role, scope.scope)
		if err != nil {
			t.Fatal(err)
		}
		before := len(github.Calls())
		res, _ := f.call(t, http.MethodPost, "/api/v1/tickets/"+examples[0].ticket.ID+"/disposition-preview", blocked, legacyPreviewRequest{})
		if res.StatusCode != http.StatusForbidden || len(github.Calls()) != before {
			t.Fatalf("RBAC %d", res.StatusCode)
		}
	}
	// In-flight evidence cannot project a ticket with a newly started
	// synthetic attempt after the receipt snapshot, even with a fresh GitHub answer.
	x := examples[0]
	input := legacyPreviewRequest{Kind: x.kind, LatestRunID: x.runID, OldPR: x.oldPR, IssueNumber: x.issue, OriginalBase: x.oldBase, SourceClosedAt: x.closedAt, ReplacementPR: x.replacement, ReplacementSHA: sha, ReplacementBase: x.newBase, Rationale: "Fictional in-flight proof"}
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	unblock := github.BlockIssues(x.issue)
	before := len(github.Calls())
	type outcome struct {
		status int
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		req, err := http.NewRequest(http.MethodPost, web.URL+"/api/v1/tickets/"+x.ticket.ID+"/disposition-preview", bytes.NewReader(raw))
		if err != nil {
			done <- outcome{err: err}
			return
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		res, err := web.Client().Do(req)
		if err != nil {
			done <- outcome{err: err}
			return
		}
		res.Body.Close()
		done <- outcome{status: res.StatusCode}
	}()
	deadline := time.Now().Add(2 * time.Second)
	for len(github.Calls()) == before && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if len(github.Calls()) == before {
		unblock()
		t.Fatal("preview did not start read")
	}
	old, err := store.Ticket(t.Context(), x.ticket.ID)
	if err != nil {
		unblock()
		t.Fatal(err)
	}
	if _, changed, err := store.Apply(t.Context(), old.ID, tickets.StateFailed, tickets.Transition{State: tickets.StateWorking}); err != nil || !changed {
		unblock()
		t.Fatalf("synthetic transition %v %v", changed, err)
	}
	if _, err = store.QueueRun(t.Context(), old.ID, "codex"); err != nil {
		unblock()
		t.Fatal(err)
	}
	unblock()
	select {
	case result := <-done:
		if result.err != nil || result.status != http.StatusConflict {
			t.Fatalf("stale snapshot accepted %+v", result)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("preview did not settle")
	}
	for _, call := range github.Calls() {
		if !strings.HasPrefix(call, "api --method GET ") && !strings.HasPrefix(call, "pr list ") {
			t.Fatalf("non-read GitHub call: %s", call)
		}
	}
}
