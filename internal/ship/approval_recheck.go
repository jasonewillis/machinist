package ship

import (
	"fmt"
	"slices"
	"strings"
)

// ApprovalRecheck compares the selected rows as shown to a separately supplied
// current snapshot. Neither snapshot nor the selection is approval authority.
type ApprovalRecheck struct {
	Shown    ApprovalSnapshot `json:"shown"`
	Current  ApprovalSnapshot `json:"current"`
	Selected []int            `json:"selected"`
}

type ApprovalRecheckReport struct {
	Mode       string                  `json:"mode"`
	Evidence   string                  `json:"evidence"`
	Repository string                  `json:"repository"`
	Results    []ApprovalRecheckResult `json:"results"`
}

type ApprovalRecheckResult struct {
	Number        int    `json:"number"`
	StillEligible bool   `json:"still_eligible"`
	Reason        string `json:"reason"`
}

func RecheckApprovals(input ApprovalRecheck) (ApprovalRecheckReport, error) {
	shown, current := input.Shown, input.Current
	for _, snapshot := range []ApprovalSnapshot{shown, current} {
		// Share policy validation, but do not classify or validate unrelated PRs.
		snapshot.PRs = nil
		if _, err := PreviewApprovals(snapshot); err != nil {
			return ApprovalRecheckReport{}, err
		}
	}
	if shown.Repository != current.Repository {
		return ApprovalRecheckReport{}, fmt.Errorf("shown and current evidence must describe the same repository")
	}
	if len(input.Selected) == 0 {
		return ApprovalRecheckReport{}, fmt.Errorf("select at least one PR to recheck")
	}
	numbers := slices.Clone(input.Selected)
	slices.Sort(numbers)
	if numbers[0] <= 0 || len(slices.Compact(slices.Clone(numbers))) != len(numbers) {
		return ApprovalRecheckReport{}, fmt.Errorf("selected PR numbers must be positive and unique")
	}
	selected := make(map[int]bool, len(numbers))
	for _, number := range numbers {
		selected[number] = true
	}
	before, beforeDuplicate := selectedCandidates(shown.PRs, selected)
	after, afterDuplicate := selectedCandidates(current.PRs, selected)
	samePolicy := shown.Policy.Version == current.Policy.Version &&
		equalStringSets(shown.Policy.AutoPaths, current.Policy.AutoPaths) &&
		equalStringSets(shown.Policy.BatchPaths, current.Policy.BatchPaths)
	report := ApprovalRecheckReport{
		Mode: "report_only", Evidence: "operator_supplied_unverified",
		Repository: shown.Repository, Results: make([]ApprovalRecheckResult, 0, len(numbers)),
	}
	for _, number := range numbers {
		result := ApprovalRecheckResult{Number: number}
		original, haveOriginal := before[number]
		latest, haveLatest := after[number]
		switch {
		case beforeDuplicate[number] || afterDuplicate[number]:
			result.Reason = "ambiguous_selected_pr"
		case !haveOriginal || !batchEligible(classifyApproval(original, shown.Policy)):
			result.Reason = "not_eligible_in_shown_snapshot"
		case !validApprovalBaseRef(original.BaseRef):
			result.Reason = "missing_or_invalid_shown_target_branch"
		case !samePolicy:
			result.Reason = "policy_changed"
		case !haveLatest:
			result.Reason = "missing_current_evidence"
		case !validApprovalBaseRef(latest.BaseRef):
			result.Reason = "missing_or_invalid_current_target_branch"
		case original.BaseRef != latest.BaseRef:
			result.Reason = "target_branch_changed"
		case original.Head != latest.Head:
			result.Reason = "head_changed"
		case original.Base != latest.Base:
			result.Reason = "base_changed"
		default:
			decision := classifyApproval(latest, current.Policy)
			switch {
			case !batchEligible(decision):
				result.Reason = decision.Reason
			case original.Hold != latest.Hold:
				result.Reason = "hold_changed"
			case !equalStringSets(original.Paths, latest.Paths):
				result.Reason = "changed_path_evidence_differs"
			default:
				result.StillEligible = true
				result.Reason = "selected_snapshot_still_matches"
			}
		}
		report.Results = append(report.Results, result)
	}
	return report, nil
}

func selectedCandidates(prs []ApprovalCandidate, selected map[int]bool) (map[int]ApprovalCandidate, map[int]bool) {
	matches := make(map[int]ApprovalCandidate, len(selected))
	duplicates := make(map[int]bool)
	for _, pr := range prs {
		if !selected[pr.Number] {
			continue
		}
		if _, exists := matches[pr.Number]; exists {
			duplicates[pr.Number] = true
		}
		matches[pr.Number] = pr
	}
	return matches, duplicates
}

func batchEligible(d ApprovalDecision) bool {
	return d.Bucket == "batch_candidate" || d.Bucket == "auto_candidate"
}

func equalStringSets(a, b []string) bool {
	canonical := func(values []string) []string {
		sorted := slices.Clone(values)
		slices.Sort(sorted)
		return slices.Compact(sorted)
	}
	return slices.Equal(canonical(a), canonical(b))
}

// Require a canonical heads ref to distinguish a retarget even when two
// branches happen to point at the same base commit.
func validApprovalBaseRef(ref string) bool {
	name, ok := strings.CutPrefix(ref, "refs/heads/")
	if !ok || name == "" || strings.Contains(name, "..") ||
		strings.Contains(name, "@{") || strings.HasSuffix(name, ".") ||
		strings.ContainsAny(name, " ~^:?*[\\") {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
		for _, ch := range part {
			if ch < 32 || ch == 127 {
				return false
			}
		}
	}
	return true
}
