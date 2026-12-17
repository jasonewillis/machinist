package controlplane

import (
	"context"
	"strings"

	"github.com/owainlewis/machinist/internal/ghclient"
	"github.com/owainlewis/machinist/internal/tickets"
)

func (s *Server) linkedRerunRepo(ctx context.Context, name string) string {
	repos, err := s.intake.Connected(ctx)
	if err != nil {
		return ""
	}
	for _, repo := range repos {
		if strings.EqualFold(repo, name) {
			return repo
		}
	}
	return ""
}

// verifyLinkedPR uses the same repository-scoped read and time limit as the
// Jobs preview. It does not follow URLs supplied by users, or act on PR text.
func (s *Server) verifyLinkedPR(ctx context.Context, ticket tickets.Ticket) error {
	repo := s.linkedRerunRepo(ctx, ticket.Repo)
	if repo == "" {
		return tickets.ErrLinkedPRUnverified
	}
	ctx, cancel := context.WithTimeout(ctx, jobEvidenceLookupTimeout)
	defer cancel()
	release, err := s.acquireGitHubSlot(ctx)
	if err != nil {
		return tickets.ErrLinkedPRUnverified
	}
	defer release()
	pr, err := s.client.ReadPullEvidence(ctx, repo, ticket.PRNumber)
	if err != nil || s.linkedRerunRepo(ctx, ticket.Repo) != repo {
		return tickets.ErrLinkedPRUnverified
	}
	if linkedPREvidenceMismatch(ticket, repo, pr) != "" {
		return tickets.ErrLinkedPRUnverified
	}
	if pr.State == ghclient.StateMerged {
		// A deleted head repo may make HeadRepo unavailable. The durable PR
		// link and checked target suffice to stop a duplicate, not to deploy.
		return tickets.ErrAlreadyShipped
	}
	if pr.State != ghclient.StateOpen || !strings.EqualFold(pr.HeadRepo, repo) {
		return tickets.ErrLinkedPRUnverified
	}
	return nil
}

// linkedPREvidenceMismatch keeps the dry run and the retry admission guard on
// the same identity rules. ReadPullEvidence has already checked the PR number
// and base repository. A deleted source repo is acceptable only for stopping
// duplicate work on a merged PR; this never authorizes a deployment.
func linkedPREvidenceMismatch(ticket tickets.Ticket, repo string, pr ghclient.PullEvidence) string {
	base := ticket.BaseBranch
	if base == "" {
		base = pr.DefaultBranch
	}
	if base == "" || pr.BaseRef != base {
		return "target_branch_changed"
	}
	if pr.HeadRef != ticket.Branch() ||
		(!strings.EqualFold(pr.HeadRepo, repo) && !(pr.HeadRepo == "" && pr.State == ghclient.StateMerged)) {
		return "linked_pr_identity_changed"
	}
	return ""
}
