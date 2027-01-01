package controlplane

import (
	"net/http"
	"strings"
	"testing"

	"github.com/owainlewis/machinist/internal/tickets"
)

func TestLinkedRerunAdmissionFreshGitHubEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, remote, base, branch, want string
		merged                           bool
	}{
		{"merged before watcher", "closed", "main", "", "already merged", true},
		{"merge to different target", "closed", "other", "", "could not be verified", true},
		{"open owned work", "open", "main", "", "already has an open pull request", false},
		{"unowned branch", "open", "main", "external", "could not be verified", false},
		{"closed unmerged", "closed", "main", "", "could not be verified", false},
		{"no GitHub evidence", "", "", "", "could not be verified", false},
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
					"number": 42, "state": tc.remote, "merged": tc.merged, "draft": false,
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
