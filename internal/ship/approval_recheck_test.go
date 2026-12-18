package ship

import (
	"reflect"
	"strings"
	"testing"
)

func recheckCandidate(number int) ApprovalCandidate {
	head, base := strings.Repeat("a", 40), strings.Repeat("b", 40)
	return ApprovalCandidate{
		Number: number, Head: head, Base: base, BaseRef: "refs/heads/main",
		State: "open_ready", Mergeability: "clean", Independent: true,
		Review: ApprovalEvidence{Head: head, Base: base, Result: "ready"},
		Checks: ApprovalEvidence{Head: head, Base: base, Result: "passed"},
		Hold:   "owner", PathsComplete: true, Paths: []string{"docs/help.md"},
	}
}

func TestApprovalRecheckSelectedOnly(t *testing.T) {
	policy := ApprovalPolicy{Version: "v1", BatchPaths: []string{"docs/", "testdata/"}}
	makeSnapshot := func(prs ...ApprovalCandidate) ApprovalSnapshot {
		return ApprovalSnapshot{Repository: "team/repo", Policy: policy, PRs: prs}
	}
	for _, tc := range []struct {
		name   string
		change func(*ApprovalCandidate)
		reason string
	}{
		{"unchanged", func(*ApprovalCandidate) {}, "selected_snapshot_still_matches"},
		{"head changed with fresh checks and review", func(p *ApprovalCandidate) {
			p.Head = strings.Repeat("c", 40)
			p.Checks.Head, p.Review.Head = p.Head, p.Head
		}, "head_changed"},
		{"base moved with fresh checks and review", func(p *ApprovalCandidate) {
			p.Base = strings.Repeat("c", 40)
			p.Checks.Base, p.Review.Base = p.Base, p.Base
		}, "base_changed"},
		{"retarget with same base SHA", func(p *ApprovalCandidate) { p.BaseRef = "refs/heads/release" }, "target_branch_changed"},
		{"missing current target", func(p *ApprovalCandidate) { p.BaseRef = "" }, "missing_or_invalid_current_target_branch"},
		{"review revoked", func(p *ApprovalCandidate) { p.Review.Result = "revoked" }, "independent_review_not_ready_on_refs"},
		{"CI pending", func(p *ApprovalCandidate) { p.Checks.Result = "pending" }, "required_checks_not_passed_on_refs"},
		{"new hold", func(p *ApprovalCandidate) { p.Hold = "blocked" }, "unresolved_or_unknown_hold"},
		{"conflict", func(p *ApprovalCandidate) { p.Mergeability = "conflict" }, "mergeability_not_clean"},
		{"path evidence differs", func(p *ApprovalCandidate) { p.Paths = []string{"docs/other.md"} }, "changed_path_evidence_differs"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pr := recheckCandidate(1)
			tc.change(&pr)
			shown := makeSnapshot(recheckCandidate(1), recheckCandidate(2), recheckCandidate(3))
			// Even duplicate/malformed unselected rows must not affect the two selected rows.
			current := makeSnapshot(recheckCandidate(2), pr, ApprovalCandidate{Number: 3}, ApprovalCandidate{Number: 3})
			current.Policy.BatchPaths = []string{"testdata/", "docs/", "docs/"}
			report, err := RecheckApprovals(ApprovalRecheck{Shown: shown, Current: current, Selected: []int{2, 1}})
			want := []ApprovalRecheckResult{
				{Number: 1, StillEligible: tc.name == "unchanged", Reason: tc.reason},
				{Number: 2, StillEligible: true, Reason: "selected_snapshot_still_matches"},
			}
			if err != nil || report.Mode != "report_only" || report.Evidence != "operator_supplied_unverified" || !reflect.DeepEqual(report.Results, want) {
				t.Fatalf("got %+v, %v; want %v", report, err, want)
			}
		})
	}
}

func TestApprovalRecheckHoldsMissingAndPolicyChanges(t *testing.T) {
	good := recheckCandidate(2)
	blocked := recheckCandidate(1)
	blocked.Hold = "separate"
	s := ApprovalSnapshot{Repository: "team/repo", Policy: ApprovalPolicy{Version: "v1", BatchPaths: []string{"docs/"}}, PRs: []ApprovalCandidate{blocked, good}}
	input := ApprovalRecheck{Shown: s, Current: s, Selected: []int{1, 2, 3}}
	input.Current.PRs = []ApprovalCandidate{recheckCandidate(1)}
	report, err := RecheckApprovals(input)
	want := []ApprovalRecheckResult{
		{Number: 1, Reason: "not_eligible_in_shown_snapshot"},
		{Number: 2, Reason: "missing_current_evidence"},
		{Number: 3, Reason: "not_eligible_in_shown_snapshot"},
	}
	if err != nil || !reflect.DeepEqual(report.Results, want) {
		t.Fatalf("got %+v, %v; want %+v", report, err, want)
	}
	input.Selected = []int{2}
	input.Current.PRs = []ApprovalCandidate{good}
	input.Current.Policy.BatchPaths = []string{"docs/", "testdata/"}
	report, err = RecheckApprovals(input)
	if err != nil || len(report.Results) != 1 || report.Results[0].Reason != "policy_changed" || report.Results[0].StillEligible {
		t.Fatalf("same-version policy change: %+v, %v", report, err)
	}
	input.Selected = []int{2, 2}
	if _, err := RecheckApprovals(input); err == nil {
		t.Fatal("accepted duplicate selection")
	}
}
