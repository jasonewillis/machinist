package controlplane

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/owainlewis/machinist/internal/tickets"
)

func TestConfiguredJobDependenciesRequiresReadScopeAndFreshDeclaredPRs(t *testing.T) {
	f := newFixture(t)
	f.server.config.GitHub.Repositories = []string{"owner/repo"}
	f.server.config.GitHub.JobDependencies = map[string]string{"owner/repo": `{
		"version":1, "repository":"owner/repo", "nodes":[
			{"id":"pr:31","match":"identity","prerequisites":[]},
			{"id":"pr:32","match":"identity","prerequisites":["pr:31","decision:spec"]},
			{"id":"decision:spec","prerequisites":[]}
		]
	}`}
	f.github.SetPullEvidence(31, map[string]any{
		"number": 31, "state": "closed", "draft": false, "merged": true,
		"head": map[string]any{"sha": strings.Repeat("a", 40)},
		"base": map[string]any{"sha": strings.Repeat("b", 40), "ref": "main", "repo": map[string]any{"full_name": "owner/repo"}},
	})
	runner := f.newToken(t, "dependency-runner", tickets.RoleRunner)
	call := func(token, repo string, status int) jobDependencyEvidence {
		t.Helper()
		res, raw := f.call(t, http.MethodGet, "/api/v1/job-dependencies?repo="+repo, token, nil)
		if res.StatusCode != status {
			t.Fatalf("GET status: %d body=%s", res.StatusCode, raw)
		}
		var found jobDependencyEvidence
		if status == http.StatusOK {
			if err := json.Unmarshal(raw, &found); err != nil {
				t.Fatal(err)
			}
		}
		return found
	}
	before := len(f.github.Calls())
	call("", "owner/repo", http.StatusUnauthorized)
	call(runner, "owner/repo", http.StatusForbidden)
	if got := call(f.token, "outside/repo", http.StatusOK); got.Status != "repository_not_configured" {
		t.Fatalf("unexpected repository response: %+v", got)
	}
	if len(f.github.Calls()) != before {
		t.Fatal("unauthorized or unconfigured requests queried GitHub")
	}

	got := call(f.token, "owner/repo", http.StatusOK)
	reads := f.github.Calls()[before:]
	slices.Sort(reads)
	if !slices.Equal(reads, []string{"api --method GET repos/owner/repo/pulls/31", "api --method GET repos/owner/repo/pulls/32"}) {
		t.Fatalf("GitHub read was not confined to declared PRs: %v (status=%s)", reads, got.Status)
	}
	if got.Status != "observed" || got.ValidUntil == nil || len(got.Rows) != 3 ||
		got.Rows[0].ID != "decision:spec" || got.Rows[0].State != "unknown" ||
		got.Rows[1].ID != "pr:31" || got.Rows[1].State != "resolved" ||
		got.Rows[2].ID != "pr:32" || got.Rows[2].State != "unknown" ||
		got.Rows[2].Reason != "missing_pr_observation" {
		t.Fatalf("unexpected dependency observation: %+v", got)
	}
}
