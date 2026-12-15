package ship

import (
	"cmp"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

// ApprovalSnapshot is an offline, operator-supplied evidence snapshot for one
// repository. It is not an authorization or a trusted source for live merges.
type ApprovalSnapshot struct {
	Repository string              `json:"repository"`
	Policy     ApprovalPolicy      `json:"policy"`
	PRs        []ApprovalCandidate `json:"prs"`
}

type ApprovalPolicy struct {
	Version    string   `json:"version"`
	AutoPaths  []string `json:"auto_paths"`  // Exact paths or directory prefixes ending in "/".
	BatchPaths []string `json:"batch_paths"` // Additional paths explicitly permitted in batch preview.
}

type ApprovalCandidate struct {
	Number        int              `json:"number"`
	Head          string           `json:"head"`
	Base          string           `json:"base"`
	BaseRef       string           `json:"base_ref,omitempty"` // Full refs/heads/...; required for batch recheck.
	State         string           `json:"state"`              // open_ready, draft or closed
	Mergeability  string           `json:"mergeability"`       // clean or conflict
	Review        ApprovalEvidence `json:"review"`
	Independent   bool             `json:"independent"`
	Checks        ApprovalEvidence `json:"checks"`
	Hold          string           `json:"hold"` // none, owner, separate or blocked
	PathsComplete bool             `json:"paths_complete"`
	Paths         []string         `json:"paths"`
}

type ApprovalEvidence struct {
	Head   string `json:"head"`
	Base   string `json:"base"`
	Result string `json:"result"`
}

type ApprovalDecision struct {
	Number       int    `json:"number"`
	Head         string `json:"head"`
	Base         string `json:"base"`
	Bucket       string `json:"bucket"`
	Reason       string `json:"reason"`
	ExplicitHold string `json:"explicit_hold,omitempty"`
}

type ApprovalPreview struct {
	Evidence             string             `json:"evidence"`
	Mode                 string             `json:"mode"`
	Repository           string             `json:"repository"`
	PolicyVersion        string             `json:"policy_version"`
	AutoCandidates       int                `json:"auto_candidates"`
	BatchCandidates      int                `json:"batch_candidates"`
	Blocked              int                `json:"blocked"`
	Separate             int                `json:"separate_approvals"`
	EstimatedClicksSaved int                `json:"estimated_clicks_saved"`
	Decisions            []ApprovalDecision `json:"decisions"`
}

var approvalRepo = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
var approvalSHA = regexp.MustCompile(`^[a-f0-9]{40}$`)
var policyVersion = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

// PreviewApprovals is pure: no authorization is created and there is no
// client or side-effecting callback to invoke, even for an auto candidate.
func PreviewApprovals(s ApprovalSnapshot) (ApprovalPreview, error) {
	if !approvalRepo.MatchString(s.Repository) || !policyVersion.MatchString(s.Policy.Version) {
		return ApprovalPreview{}, fmt.Errorf("provide an owner/repo and a simple policy version")
	}
	for _, rules := range [][]string{s.Policy.AutoPaths, s.Policy.BatchPaths} {
		for _, rule := range rules {
			if !validApprovalPath(strings.TrimSuffix(rule, "/")) || strings.ContainsAny(rule, "*?") {
				return ApprovalPreview{}, fmt.Errorf("invalid approval path policy; use literal repository-relative files or directories")
			}
		}
	}
	p := ApprovalPreview{Mode: "report_only", Evidence: "operator_supplied_unverified", Repository: s.Repository, PolicyVersion: s.Policy.Version, Decisions: make([]ApprovalDecision, 0, len(s.PRs))}
	seen := make(map[int]bool, len(s.PRs))
	for _, pr := range s.PRs {
		if pr.Number <= 0 {
			return ApprovalPreview{}, fmt.Errorf("PR number %d is invalid; use positive GitHub PR numbers", pr.Number)
		}
		if seen[pr.Number] {
			return ApprovalPreview{}, fmt.Errorf("PR #%d occurs twice; provide one evidence row per PR", pr.Number)
		}
		seen[pr.Number] = true
		d := classifyApproval(pr, s.Policy)
		// Never echo unvalidated values into an audit log.
		if approvalSHA.MatchString(pr.Head) {
			d.Head = pr.Head
		}
		if approvalSHA.MatchString(pr.Base) {
			d.Base = pr.Base
		}
		p.Decisions = append(p.Decisions, d)
		switch d.Bucket {
		case "auto_candidate":
			p.AutoCandidates++
		case "batch_candidate":
			p.BatchCandidates++
		case "separate_approval":
			p.Separate++
		default:
			p.Blocked++
		}
	}
	slices.SortFunc(p.Decisions, func(a, b ApprovalDecision) int { return cmp.Compare(a.Number, b.Number) })
	p.EstimatedClicksSaved = p.AutoCandidates + max(0, p.BatchCandidates-1)
	return p, nil
}

func classifyApproval(pr ApprovalCandidate, policy ApprovalPolicy) ApprovalDecision {
	decision := func(bucket, reason string) ApprovalDecision {
		d := ApprovalDecision{Number: pr.Number, Bucket: bucket, Reason: reason}
		if pr.Hold == "owner" || pr.Hold == "separate" || pr.Hold == "blocked" {
			d.ExplicitHold = pr.Hold
		}
		return d
	}
	switch {
	case pr.State != "open_ready":
		return decision("blocked", "not_open_and_ready")
	case !approvalSHA.MatchString(pr.Head) || !approvalSHA.MatchString(pr.Base):
		return decision("blocked", "missing_exact_refs")
	case pr.Mergeability != "clean":
		return decision("blocked", "mergeability_not_clean")
	case !pr.Independent || !matchesApproval(pr, pr.Review, "ready"):
		return decision("blocked", "independent_review_not_ready_on_refs")
	case !matchesApproval(pr, pr.Checks, "passed"):
		return decision("blocked", "required_checks_not_passed_on_refs")
	case pr.Hold != "none" && pr.Hold != "owner" && pr.Hold != "separate":
		return decision("blocked", "unresolved_or_unknown_hold")
	case !pr.PathsComplete || len(pr.Paths) == 0:
		return decision("blocked", "incomplete_changed_paths")
	}

	auto, batch := true, true
	separate := pr.Hold == "separate"
	for _, file := range pr.Paths {
		if !validApprovalPath(file) {
			return decision("blocked", "invalid_changed_path")
		}
		// GitHub configuration can control CI, permissions and ownership.
		lower := strings.ToLower(file)
		if lower == ".github" || strings.HasPrefix(lower, ".github/") || path.Base(lower) == "codeowners" {
			separate = true
		}
		autoPath := matchesApprovalPath(policy.AutoPaths, file)
		auto = auto && autoPath
		batch = batch && (autoPath || matchesApprovalPath(policy.BatchPaths, file))
	}
	switch {
	case separate:
		return decision("separate_approval", "separate_approval_required")
	case !batch:
		return decision("separate_approval", "outside_preapproved_batch_paths")
	case pr.Hold == "owner":
		return decision("batch_candidate", "owner_signoff_required")
	case auto:
		return decision("auto_candidate", "paths_match_policy_and_snapshot_refs_agree")
	default:
		return decision("batch_candidate", "paths_match_batch_policy")
	}
}

func matchesApprovalPath(rules []string, file string) bool {
	return slices.ContainsFunc(rules, func(rule string) bool {
		return rule == file || strings.HasSuffix(rule, "/") && strings.HasPrefix(file, rule)
	})
}

func matchesApproval(pr ApprovalCandidate, evidence ApprovalEvidence, result string) bool {
	return evidence.Head == pr.Head && evidence.Base == pr.Base && evidence.Result == result
}

func validApprovalPath(file string) bool {
	return file != "" && file != "." && file != ".." && !strings.HasPrefix(file, "../") &&
		!strings.HasPrefix(file, "/") && path.Clean(file) == file &&
		!strings.ContainsAny(file, "\\\x00\r\n\t")
}
