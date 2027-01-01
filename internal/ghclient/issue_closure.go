package ghclient

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// IssueClosure is the tracker disposition, not evidence that a PR shipped.
type IssueClosure struct {
	Reason   string
	ClosedAt time.Time
}

// ReadIssueClosure verifies the exact GitHub issue identity and reads its
// explicit closure reason. An open issue has no closure. A PR, redirect to
// another repository, malformed answer, or ambiguous closure is not evidence.
func (c *Client) ReadIssueClosure(ctx context.Context, repository string, number int) (IssueClosure, error) {
	if err := validRepository(repository); err != nil {
		return IssueClosure{}, err
	}
	if number < 1 {
		return IssueClosure{}, fmt.Errorf("invalid GitHub issue number")
	}
	const operation = "read issue closure"
	path := fmt.Sprintf("repos/%s/issues/%d", repository, number)
	output, err := c.run(ctx, repository, operation, nil, "api", "--method", "GET", path)
	if err != nil {
		return IssueClosure{}, err
	}
	var issue struct {
		Number      int             `json:"number"`
		HTMLURL     string          `json:"html_url"`
		PullRequest json.RawMessage `json:"pull_request"`
		State       string          `json:"state"`
		StateReason string          `json:"state_reason"`
		ClosedAt    time.Time       `json:"closed_at"`
	}
	if err := decode(operation, output, &issue); err != nil {
		return IssueClosure{}, err
	}
	want := fmt.Sprintf("https://github.com/%s/issues/%d", repository, number)
	if issue.Number != number || !strings.EqualFold(issue.HTMLURL, want) ||
		(len(issue.PullRequest) > 0 && string(issue.PullRequest) != "null") {
		return IssueClosure{}, fmt.Errorf("GitHub issue identity mismatch")
	}
	if issue.State == "open" {
		return IssueClosure{}, nil
	}
	if issue.State != "closed" || issue.ClosedAt.IsZero() ||
		(issue.StateReason != "completed" && issue.StateReason != "not_planned") {
		return IssueClosure{}, fmt.Errorf("GitHub issue closure unverified")
	}
	return IssueClosure{Reason: issue.StateReason, ClosedAt: issue.ClosedAt}, nil
}

// ConfirmNoOpenPR checks the exact job branch independently of the stored PR
// state. Refuse truncated, malformed, or mismatching evidence. A new or
// reopened PR remains actionable even if the source issue has closed.
func (c *Client) ConfirmNoOpenPR(ctx context.Context, repository, branch string, linkedNumber int) (bool, error) {
	return c.confirmNoOpenPR(ctx, repository, branch, linkedNumber, false)
}

// ConfirmClosedPRAndNoOpen additionally requires the linked PR itself to be
// closed but unmerged in the same inventory, for an explicit legacy preview.
func (c *Client) ConfirmClosedPRAndNoOpen(ctx context.Context, repository, branch string, linkedNumber int) (bool, error) {
	if linkedNumber < 1 {
		return false, fmt.Errorf("invalid linked PR identity")
	}
	return c.confirmNoOpenPR(ctx, repository, branch, linkedNumber, true)
}

func (c *Client) confirmNoOpenPR(ctx context.Context, repository, branch string, linkedNumber int, requireClosed bool) (bool, error) {
	if err := validRepository(repository); err != nil {
		return false, err
	}
	const operation = "check open PRs on job branch"
	output, err := c.run(ctx, repository, operation, nil, "pr", "list", "--repo", repository,
		"--head", branch, "--state", "all", "--limit", "100", "--json", "number,state,isCrossRepository")
	if err != nil {
		return false, err
	}
	var refs []struct {
		Number            int
		State             string
		IsCrossRepository *bool `json:"isCrossRepository"`
	}
	if err := decode(operation, output, &refs); err != nil {
		return false, err
	}
	if refs == nil || len(refs) >= 100 {
		return false, fmt.Errorf("incomplete PR branch observation")
	}
	linkedFound := linkedNumber == 0
	for _, ref := range refs {
		if ref.Number <= 0 || ref.IsCrossRepository == nil ||
			(ref.State != StateOpen && ref.State != StateClosed && ref.State != StateMerged) {
			return false, fmt.Errorf("invalid PR branch observation")
		}
		if *ref.IsCrossRepository {
			continue
		}
		if ref.State == StateOpen {
			return false, nil
		}
		if ref.Number == linkedNumber {
			if requireClosed && ref.State != StateClosed {
				return false, nil
			}
			linkedFound = true
		}
	}
	return linkedFound, nil
}
