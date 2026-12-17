package controlplane

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/tickets"
)

func TestLinkedRerunAdmissionFreshGitHubEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, remote, base, branch, want string
		merged, conflict                 bool
	}{
		{"merged before watcher", "closed", "main", "", "already merged", true, false},
		{"merge to different target", "closed", "other", "", "could not be verified", true, false},
		{"open owned work", "open", "main", "", "already has an open pull request", false, false},
		{"linked conflict", "open", "main", "", "already has an open pull request", false, true},
		{"unowned branch", "open", "main", "external", "could not be verified", false, false},
		{"closed unmerged", "closed", "main", "", "could not be verified", false, false},
		{"no GitHub evidence", "", "", "", "could not be verified", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			ticket := f.assign(t, "linked-rerun")
			if err := f.store.AddProject(t.Context(), ticket.Repo, "alice"); err != nil {
				t.Fatal(err)
			}
			_, _, err := f.store.Apply(t.Context(), ticket.ID, tickets.StateWorking, tickets.Transition{State: tickets.StatePRReady, PRNumber: 42})
			if err != nil {
				t.Fatal(err)
			}
			if tc.remote != "" {
				branch := tc.branch
				if branch == "" {
					branch = ticket.Branch()
				}
				f.github.SetPullEvidence(42, map[string]any{
					"number": 42, "state": tc.remote, "merged": tc.merged, "draft": false, "mergeable": !tc.conflict, "mergeable_state": "dirty",
					"head": map[string]any{"sha": strings.Repeat("a", 40), "ref": branch, "repo": map[string]any{"full_name": ticket.Repo}},
					"base": map[string]any{"sha": strings.Repeat("b", 40), "ref": tc.base, "repo": map[string]any{"full_name": ticket.Repo, "default_branch": "main"}},
				})
			}
			for _, path := range []string{"/api/v1/tickets/" + ticket.ID + "/rerun", "/machinist/jobs/" + ticket.ID + "/rerun"} {
				res, body := f.call(t, http.MethodPost, path, f.token, nil)
				if res.StatusCode != http.StatusConflict || !strings.Contains(string(body), tc.want) {
					t.Fatalf("%s returned %d, %s; want %q", path, res.StatusCode, body, tc.want)
				}
			}
			got, err := f.store.Ticket(t.Context(), ticket.ID)
			if err != nil || got.State != tickets.StatePRReady || got.PRNumber != 42 {
				t.Fatalf("job changed: %+v %v", got, err)
			}
			runs, err := f.store.Runs(t.Context(), ticket.ID)
			if err != nil || len(runs) != 0 {
				t.Fatalf("admission started a run: %v %v", runs, err)
			}
		})
	}
}

// A legacy Steward requeue can already be queued when the control plane
// upgrades. Guard runner handoff using the same exact identity as preview.
func TestStewardAssignmentHoldsConflictingPRWithWrongBase(t *testing.T) {
	f := newFixture(t)
	ticket := f.assign(t, "steward-target-mismatch")
	linked, _, err := f.store.Apply(t.Context(), ticket.ID, tickets.StateWorking, tickets.Transition{
		State: tickets.StatePRReady, PRNumber: 42, Shipping: `{"hold":"test fixture"}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, queued, err := f.store.StewardRequeue(t.Context(), linked, tickets.StewardRequeueRequest{MaxRetries: 2, Prompt: "Resolve the conflict"})
	if err != nil || !queued {
		t.Fatalf("failed to seed legacy steward requeue: %v %v", queued, err)
	}
	f.github.SetPullEvidence(42, map[string]any{
		"number": 42, "state": "open", "draft": false, "merged": false,
		"mergeable": false, "mergeable_state": "dirty",
		"head": map[string]any{"sha": strings.Repeat("a", 40), "ref": ticket.Branch(), "repo": map[string]any{"full_name": ticket.Repo}},
		"base": map[string]any{"sha": strings.Repeat("b", 40), "ref": "release/example", "repo": map[string]any{"full_name": ticket.Repo, "default_branch": "main"}},
	})
	tokenRequests := 0
	f.server.engine.GitHubToken = func(context.Context, string) (string, error) {
		tokenRequests++
		return "", nil
	}
	if err := f.server.engine.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	req, err := f.server.engine.Assign(t.Context(), "fixture", []string{protocol.StepsHarness}, nil, false)
	if err != nil || req != nil || tokenRequests != 0 {
		t.Fatalf("wrong-base job dispatched: request=%v err=%v tokens=%d", req, err, tokenRequests)
	}
	runs, err := f.store.Runs(t.Context(), ticket.ID)
	if err != nil || len(runs) != 1 || runs[0].Status != tickets.RunCancelled {
		t.Fatalf("mismatched claim not held: %+v %v", runs, err)
	}
	current, err := f.store.Ticket(t.Context(), ticket.ID)
	if err != nil || current.State != tickets.StatePRReady || current.PRNumber != 42 {
		t.Fatalf("linked work not preserved: %+v %v", current, err)
	}
}
