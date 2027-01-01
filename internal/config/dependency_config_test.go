package config

import (
	"fmt"
	"strings"
	"testing"

	"github.com/owainlewis/machinist/internal/jobdependencies"
)

func TestDependencyConfigScopesAndCapsExplicitReads(t *testing.T) {
	makeDeclaration := func(number int) string {
		var nodes []string
		for i := 1; i <= number; i++ {
			nodes = append(nodes, fmt.Sprintf(`{"id":"pr:%d","match":"identity","prerequisites":[]}`, i))
		}
		return strings.Join([]string{`{"version":1,"repository":"owner/repo","nodes":[`, strings.Join(nodes, ","), "]}"}, "")
	}
	ok := makeDeclaration(jobdependencies.MaxLivePRs)
	github := GitHub{Repositories: []string{"Owner/Repo"}, JobDependencies: map[string]string{"Owner/Repo": ok}}
	resolved, err := applyGitHubDefaults(github, "")
	if err != nil || resolved.JobDependencies["owner/repo"] != ok {
		t.Fatalf("allowed declaration was not normalized: %v", err)
	}
	for _, deps := range []map[string]string{
		{"outside/repo": ok},
		{"Owner/Repo": ok, "owner/repo": ok},
		{"owner/repo": makeDeclaration(jobdependencies.MaxLivePRs + 1)},
		{"owner/repo": "{malformed"},
	} {
		github.JobDependencies = deps
		if _, err := applyGitHubDefaults(github, ""); err == nil {
			t.Fatalf("invalid dependency config was accepted")
		}
	}
}
