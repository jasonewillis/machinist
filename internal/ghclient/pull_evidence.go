package ghclient

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode"
)

// PullEvidence is structured GitHub metadata, not a review or approval.
type PullEvidence struct {
	Number        int       `json:"number"`
	State         string    `json:"state"`
	Draft         bool      `json:"draft"`
	HeadSHA       string    `json:"head_sha"`
	BaseSHA       string    `json:"base_sha"`
	BaseRef       string    `json:"base_ref"`
	MergeSHA      string    `json:"-"`
	ClosedAt      time.Time `json:"-"`
	DefaultBranch string    `json:"-"`
	HeadRef       string    `json:"-"`
	HeadRepo      string    `json:"-"`
	MergeConflict bool      `json:"merge_conflict,omitempty"`
}

// ReadPullEvidence takes one current observation of a pull request's state
// and refs in a single GET. It intentionally does not parse or expose human-authored text.
func (c *Client) ReadPullEvidence(ctx context.Context, repository string, number int) (PullEvidence, error) {
	const operation = "read pull request evidence"
	if err := validRepository(repository); err != nil {
		return PullEvidence{}, err
	}
	if number < 1 {
		return PullEvidence{}, fmt.Errorf("invalid pull request number")
	}
	output, err := c.run(ctx, repository, operation, nil, "api", "--method", "GET", fmt.Sprintf("repos/%s/pulls/%d", repository, number))
	if err != nil {
		return PullEvidence{}, err
	}
	var pr struct {
		Number         int
		State          string
		Draft          *bool
		Merged         *bool
		Mergeable      *bool
		MergeableState string    `json:"mergeable_state"`
		MergeCommitSHA string    `json:"merge_commit_sha"`
		ClosedAt       time.Time `json:"closed_at"`
		Head           struct {
			SHA, Ref string
			Repo     struct {
				FullName string `json:"full_name"`
			}
		}
		Base struct {
			SHA  string
			Ref  string
			Repo struct {
				FullName      string `json:"full_name"`
				DefaultBranch string `json:"default_branch"`
			}
		}
	}
	if err := decode(operation, output, &pr); err != nil {
		return PullEvidence{}, err
	}
	if pr.Number != number || !strings.EqualFold(repository, pr.Base.Repo.FullName) ||
		!commitSHAPattern.MatchString(pr.Head.SHA) || !commitSHAPattern.MatchString(pr.Base.SHA) ||
		pr.Draft == nil || pr.Merged == nil || pr.Base.Ref == "" || len(pr.Base.Ref) > 255 ||
		strings.ContainsFunc(pr.Base.Ref, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) {
		return PullEvidence{}, &Error{Kind: ErrorMalformed, Operation: operation, Detail: "incomplete or mismatched pull request identity"}
	}
	var state string
	switch {
	case pr.State == "open" && !*pr.Merged:
		state = StateOpen
	case pr.State == "closed" && *pr.Merged:
		state = StateMerged
	case pr.State == "closed" && !*pr.Merged:
		state = StateClosed
	default:
		return PullEvidence{}, &Error{Kind: ErrorMalformed, Operation: operation, Detail: "ambiguous pull request state"}
	}
	return PullEvidence{Number: number, State: state, Draft: *pr.Draft,
		MergeSHA: pr.MergeCommitSHA, ClosedAt: pr.ClosedAt, HeadSHA: strings.ToLower(pr.Head.SHA), BaseSHA: strings.ToLower(pr.Base.SHA), BaseRef: pr.Base.Ref, DefaultBranch: pr.Base.Repo.DefaultBranch, HeadRef: pr.Head.Ref, HeadRepo: pr.Head.Repo.FullName,
		MergeConflict: state == StateOpen && pr.Mergeable != nil && !*pr.Mergeable && pr.MergeableState == "dirty"}, nil
}
