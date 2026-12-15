package jobdependencies

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

const repo = "Owner/Test"

func readFixture(t *testing.T, nodes string) Declaration {
	t.Helper()
	declaration, err := Parse(repo, strings.NewReader(fmt.Sprintf(`{"repository":"owner/test","version":1,"nodes":%s}`, nodes)))
	if err != nil {
		t.Fatal(err)
	}
	return declaration
}

func pr(number int, state string, at time.Time) VerifiedPR {
	return VerifiedPR{
		Repository: repo, Number: number, State: state, ObservedAt: at,
		HeadSHA: strings.Repeat("a", 40), BaseSHA: strings.Repeat("b", 40), BaseRef: "main",
	}
}

func TestResolveVerifiedRepositoryEvidence(t *testing.T) {
	d := readFixture(t, `[
		{"id":"pr:7","match":"identity","prerequisites":["pr:4","pr:2","pr:4"]},
		{"id":"pr:4","match":"identity"},
		{"id":"pr:2","match":"identity"},
		{"id":"pr:9","match":"identity"},
		{"id":"pr:8","match":"identity"},
		{"id":"decision:spec-amendment"},
		{"id":"pr:6","match":"identity","prerequisites":["decision:spec-amendment"]}
	]`)
	now := time.Now()
	other := pr(9, "MERGED", now)
	other.Repository = "other/repo"
	rows := d.Resolve([]VerifiedPR{pr(8, "CLOSED", now), pr(4, "OPEN", now), pr(7, "OPEN", now), pr(2, "MERGED", now.Add(-time.Second)), pr(6, "MERGED", now), other}, now)
	want := []Record{
		{"decision:spec-amendment", "owner_decision", "unknown", []string{}, "owner_decision_unverified"},
		{"pr:2", "pull_request", "resolved", []string{}, "verified_pr_merged"},
		{"pr:4", "pull_request", "open", []string{}, "verified_pr_open"},
		{"pr:6", "pull_request", "unknown", []string{"decision:spec-amendment"}, "unresolved_prerequisite"},
		{"pr:7", "pull_request", "open", []string{"pr:2", "pr:4"}, "verified_pr_open"},
		{"pr:8", "pull_request", "unknown", []string{}, "pr_not_verified_merged"},
		{"pr:9", "pull_request", "unknown", []string{}, "missing_pr_observation"},
	}
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("got %+v; want %+v", rows, want)
	}
}

func TestResolveExactRevision(t *testing.T) {
	d := readFixture(t, fmt.Sprintf(`[{"id":"pr:2","match":"revision","head_sha":%q,"base_sha":%q,"base_ref":"refs/heads/main"}]`, strings.Repeat("a", 40), strings.Repeat("b", 40)))
	now := time.Now()
	for _, tc := range []struct {
		name, reason string
		change       func(*VerifiedPR)
	}{
		{"exact", "verified_pr_merged", func(*VerifiedPR) {}},
		{"same commits retargeted", "pr_revision_mismatch", func(p *VerifiedPR) { p.BaseRef = "release/v1" }},
		{"different head", "pr_revision_mismatch", func(p *VerifiedPR) { p.HeadSHA = strings.Repeat("c", 40) }},
		{"base moved", "pr_revision_mismatch", func(p *VerifiedPR) { p.BaseSHA = strings.Repeat("c", 40) }},
		{"missing SHA", "incomplete_pr_observation", func(p *VerifiedPR) { p.HeadSHA = "" }},
		{"old", "stale_pr_observation", func(p *VerifiedPR) { p.ObservedAt = now.Add(-31 * time.Second) }},
		{"future", "stale_pr_observation", func(p *VerifiedPR) { p.ObservedAt = now.Add(time.Second) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			observation := pr(2, "MERGED", now)
			tc.change(&observation)
			row := d.Resolve([]VerifiedPR{observation}, now)[0]
			if row.Reason != tc.reason || (row.State == "resolved") != (tc.name == "exact") {
				t.Fatalf("got %+v, want %s", row, tc.reason)
			}
		})
	}
	if got := d.Resolve([]VerifiedPR{pr(2, "OPEN", now), pr(2, "MERGED", now)}, now)[0]; got.Reason != "ambiguous_pr_observation" || got.State != "unknown" {
		t.Fatalf("duplicate evidence cleared or was accepted: %+v", got)
	}
}

func TestResolveUnresolvedCyclesAndMissingNodes(t *testing.T) {
	d := readFixture(t, `[
		{"id":"pr:1","match":"identity","prerequisites":["pr:2"]},
		{"id":"pr:2","match":"identity","prerequisites":["pr:1"]},
		{"id":"pr:3","match":"identity","prerequisites":["pr:2"]},
		{"id":"pr:4","match":"identity","prerequisites":["pr:99"]},
		{"id":"pr:5","match":"identity","prerequisites":["pr:5"]}
	]`)
	now := time.Now()
	rows := d.Resolve([]VerifiedPR{pr(1, "MERGED", now), pr(2, "MERGED", now), pr(3, "MERGED", now), pr(4, "MERGED", now), pr(5, "MERGED", now), pr(99, "MERGED", now)}, now)
	want := []string{"dependency_cycle", "dependency_cycle", "unresolved_prerequisite", "unresolved_prerequisite", "dependency_cycle"}
	for i, row := range rows {
		if row.State != "unknown" || row.Reason != want[i] {
			t.Fatalf("unsafe or unexpected state at index %d: %+v", i, row)
		}
	}
}

func TestParseRejectsUnknownScopeAndInvalidDeclarations(t *testing.T) {
	for _, input := range []string{
		`{"repository":"other/repo","version":1}`,
		`{"repository":"owner/test","version":2}`,
		`{"repository":"owner/test","version":1,"clear":true}`,
		`{"repository":"owner/test","version":1}{}`,
		`{"repository":"owner/test","version":1,"nodes":[{"id":"pr:0","match":"identity"}]}`,
		`{"repository":"owner/test","version":1,"nodes":[{"id":"pr:1"}]}`,
		`{"repository":"owner/test","version":1,"nodes":[{"id":"pr:1","match":"identity","head_sha":"ignored"}]}`,
		`{"repository":"owner/test","version":1,"nodes":[{"id":"pr:1","match":"identity","prerequisites":["other/repo#3"]}]}`,
		`{"repository":"owner/test","version":1,"nodes":[{"id":"pr:1","match":"identity"},{"id":"pr:1","match":"identity"}]}`,
		`{"repository":"owner/test","version":1,"nodes":[{"id":"decision:spec","state":"resolved"}]}`,
		strings.Repeat(" ", maxDeclarationBytes) + `{"repository":"owner/test","version":1}`,
	} {
		if _, err := Parse(repo, strings.NewReader(input)); err == nil {
			t.Fatalf("accepted invalid declaration %.120q", input)
		}
	}
}
