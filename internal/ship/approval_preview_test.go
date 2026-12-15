package ship

import (
	"reflect"
	"strings"
	"testing"
)

func TestPreviewApprovals(t *testing.T) {
	head, base := strings.Repeat("a", 40), strings.Repeat("b", 40)
	for _, tc := range []struct {
		name           string
		change         func(*ApprovalCandidate)
		bucket, reason string
	}{
		{"low risk", func(*ApprovalCandidate) {}, "auto_candidate", "paths_match_policy_and_snapshot_refs_agree"},
		{"outside scope", func(p *ApprovalCandidate) { p.Paths = []string{"docs-note.md"} }, "separate_approval", "outside_preapproved_batch_paths"},
		{"explicit batch scope", func(p *ApprovalCandidate) { p.Paths = []string{"website/layout.html"} }, "batch_candidate", "paths_match_batch_policy"},
		{"composite action", func(p *ApprovalCandidate) { p.Paths = []string{".GitHub/Actions/example/action.yml"} }, "separate_approval", "separate_approval_required"},
		{"blocked hold", func(p *ApprovalCandidate) { p.Hold = "blocked" }, "blocked", "unresolved_or_unknown_hold"},

		{"owner hold", func(p *ApprovalCandidate) { p.Hold = "owner" }, "batch_candidate", "owner_signoff_required"},
		{"separate hold", func(p *ApprovalCandidate) { p.Hold = "separate" }, "separate_approval", "separate_approval_required"},
		{"workflow not overridden", func(p *ApprovalCandidate) { p.Paths = []string{"docs/old.md", ".github/workflows/build.yml"} }, "separate_approval", "separate_approval_required"},
		{"ownership not overridden", func(p *ApprovalCandidate) { p.Paths = []string{"docs/CODEOWNERS"} }, "separate_approval", "separate_approval_required"},
		{"draft", func(p *ApprovalCandidate) { p.State = "draft" }, "blocked", "not_open_and_ready"},
		{"conflict wins over signoff", func(p *ApprovalCandidate) { p.Mergeability = "conflict"; p.Hold = "owner" }, "blocked", "mergeability_not_clean"},
		{"short hash", func(p *ApprovalCandidate) { p.Head = head[:8] }, "blocked", "missing_exact_refs"},
		{"head changed", func(p *ApprovalCandidate) { p.Head = strings.Repeat("d", 40) }, "blocked", "independent_review_not_ready_on_refs"},
		{"self review", func(p *ApprovalCandidate) { p.Independent = false }, "blocked", "independent_review_not_ready_on_refs"},
		{"base changed", func(p *ApprovalCandidate) { p.Base = strings.Repeat("d", 40) }, "blocked", "independent_review_not_ready_on_refs"},
		{"old checks", func(p *ApprovalCandidate) { p.Checks.Head = strings.Repeat("d", 40); p.Hold = "owner" }, "blocked", "required_checks_not_passed_on_refs"},
		{"ci pending", func(p *ApprovalCandidate) { p.Checks.Result = "pending" }, "blocked", "required_checks_not_passed_on_refs"},
		{"ci failed", func(p *ApprovalCandidate) { p.Checks.Result = "failed" }, "blocked", "required_checks_not_passed_on_refs"},
		{"missing ci", func(p *ApprovalCandidate) { p.Checks = ApprovalEvidence{} }, "blocked", "required_checks_not_passed_on_refs"},
		{"unknown hold", func(p *ApprovalCandidate) { p.Hold = "" }, "blocked", "unresolved_or_unknown_hold"},
		{"incomplete file list", func(p *ApprovalCandidate) { p.PathsComplete = false }, "blocked", "incomplete_changed_paths"},
		{"untrusted path", func(p *ApprovalCandidate) { p.Paths = []string{"docs/../outside"} }, "blocked", "invalid_changed_path"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pr := ApprovalCandidate{Number: 7, Head: head, Base: base, State: "open_ready", Mergeability: "clean", Independent: true,
				Review: ApprovalEvidence{Head: head, Base: base, Result: "ready"}, Checks: ApprovalEvidence{Head: head, Base: base, Result: "passed"},
				Hold: "none", PathsComplete: true, Paths: []string{"docs/readme.md"}}
			tc.change(&pr)
			out, err := PreviewApprovals(ApprovalSnapshot{Repository: "team/repo", Policy: ApprovalPolicy{Version: "v1", AutoPaths: []string{"docs/", ".GitHub/"}, BatchPaths: []string{"website/layout.html", ".GitHub/"}}, PRs: []ApprovalCandidate{pr}})
			if err != nil || out.Mode != "report_only" || out.Evidence != "operator_supplied_unverified" || len(out.Decisions) != 1 || out.Decisions[0].Bucket != tc.bucket || out.Decisions[0].Reason != tc.reason {
				t.Fatalf("got %+v, %v; want %s/%s", out, err, tc.bucket, tc.reason)
			}
		})
	}
}

func TestPreviewApprovalsIsStableAndRejectsDuplicatePRs(t *testing.T) {
	s := ApprovalSnapshot{Repository: "team/repo", Policy: ApprovalPolicy{Version: "v1"}, PRs: []ApprovalCandidate{{Number: 3}, {Number: 2}}}
	first, err := PreviewApprovals(s)
	if err != nil || first.Blocked != 2 || first.EstimatedClicksSaved != 0 || first.Decisions[0].Number != 2 {
		t.Fatalf("got %+v, %v", first, err)
	}
	s.PRs[0], s.PRs[1] = s.PRs[1], s.PRs[0]
	second, err := PreviewApprovals(s)
	if err != nil || !reflect.DeepEqual(first, second) {
		t.Fatalf("output depends on input order: %+v, %v", second, err)
	}
	s.PRs[1] = s.PRs[0]
	if _, err = PreviewApprovals(s); err == nil {
		t.Fatal("duplicate PR accepted")
	}
}
