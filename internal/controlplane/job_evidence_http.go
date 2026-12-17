package controlplane

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/owainlewis/machinist/internal/ghclient"
	"github.com/owainlewis/machinist/internal/tickets"
)

const (
	jobEvidenceLookupTimeout = 5 * time.Second
	jobEvidenceFreshness     = 30 * time.Second
)

// Live routing intentionally has no authority to decide a PR is approved,
// establish a cross-job dependency, start a run, or change state in the store.
type jobEvidence struct {
	Status       string                 `json:"status"`
	Reason       string                 `json:"reason"`
	Next         string                 `json:"next"`
	Repository   string                 `json:"repository,omitempty"`
	PR           *ghclient.PullEvidence `json:"pr,omitempty"`
	PushedHead   string                 `json:"pushed_head,omitempty"`
	ObservedAt   *time.Time             `json:"observed_at,omitempty"`
	ValidUntil   *time.Time             `json:"valid_until,omitempty"`
	Approvals    string                 `json:"approvals"`
	Dependencies string                 `json:"dependencies"`
}

func (s *Server) configuredEvidenceRepo(repo string) string {
	repos := s.state().config.GitHub.Repositories
	for _, configured := range repos {
		if strings.EqualFold(configured, repo) {
			return configured
		}
	}
	return ""
}

// GET /api/v1/tickets/{id}/evidence performs one bounded, read-only lookup.
// The repository and PR number come only from a visible ticket, never a
// caller-provided GitHub target. No historical result is used on failure.
func (s *Server) getJobEvidence(w http.ResponseWriter, r *http.Request, _ string) {
	w.Header().Set("Cache-Control", "no-store")
	ticket, err := s.store.Ticket(r.Context(), r.PathValue("id"))
	if err != nil {
		writeTicketError(w, err)
		return
	}
	result := jobEvidence{Status: "unknown", Next: "verify_evidence", Approvals: "unknown", Dependencies: "unknown"}
	reply := func(reason string) {
		result.Reason = reason
		writeJSON(w, http.StatusOK, result)
	}
	if ticket.PRNumber < 1 {
		s.getUnlinkedPublishEvidence(w, r, ticket, result)
		return
	}
	repo := s.configuredEvidenceRepo(ticket.Repo)
	if repo == "" {
		reply("repository_not_configured")
		return
	}
	// Background lookups are not created by Jobs rendering. Bound both
	// wait-for-slot and authenticated query time on explicit refresh.
	ctx, cancel := context.WithTimeout(r.Context(), jobEvidenceLookupTimeout)
	defer cancel()
	release, err := s.acquireGitHubSlot(ctx)
	if err != nil {
		reply("lookup_unavailable")
		return
	}
	defer release()
	started := s.currentTime().UTC()
	pr, err := s.client.ReadPullEvidence(ctx, repo, ticket.PRNumber)
	if err != nil {
		reply("lookup_unavailable")
		return
	}
	current, err := s.store.Ticket(ctx, ticket.ID)
	if errors.Is(err, tickets.ErrNotFound) {
		reply("ticket_link_changed")
		return
	}
	if err != nil {
		writeTicketError(w, err)
		return
	}
	if current.PRNumber != ticket.PRNumber || current.BaseBranch != ticket.BaseBranch ||
		!strings.EqualFold(current.Repo, ticket.Repo) || s.configuredEvidenceRepo(current.Repo) != repo {
		reply("ticket_link_changed")
		return
	}
	if reason := linkedPREvidenceMismatch(current, repo, pr); reason != "" {
		reply(reason)
		return
	}
	expires := started.Add(jobEvidenceFreshness)
	if now := s.currentTime(); now.Before(started) || !now.Before(expires) {
		reply("stale_observation")
		return
	}
	result.Status = "observed"
	result.Repository, result.PR = repo, &pr
	result.ObservedAt, result.ValidUntil = &started, &expires
	switch {
	case pr.State == ghclient.StateMerged:
		result.Next = "verify_merged"
		reply("merged_pr")
	case pr.MergeConflict:
		result.Next = "resolve_conflict"
		reply("merge_conflict")
	case pr.State == ghclient.StateOpen && !pr.Draft:
		result.Next = "open_pr"
		reply("open_pr")
	case pr.State == ghclient.StateOpen:
		reply("draft_pr")
	default:
		reply("closed_unmerged")
	}
}

// getUnlinkedPublishEvidence checks only the exact recorded job branch. Even an
// unchanged commit with no PR is not approval to create one or start a runner.
func (s *Server) getUnlinkedPublishEvidence(w http.ResponseWriter, r *http.Request, ticket tickets.Ticket, result jobEvidence) {
	reply := func(reason string) {
		result.Reason = reason
		writeJSON(w, http.StatusOK, result)
	}
	head, err := s.store.PublishTimeoutHead(r.Context(), ticket)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	if head == "" {
		reply("no_linked_pr")
		return
	}
	repo := s.configuredEvidenceRepo(ticket.Repo)
	if repo == "" {
		reply("repository_not_configured")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), jobEvidenceLookupTimeout)
	defer cancel()
	release, err := s.acquireGitHubSlot(ctx)
	if err != nil {
		reply("lookup_unavailable")
		return
	}
	defer release()
	started := s.currentTime().UTC()
	ref, err := s.client.FindPRForEvidence(ctx, repo, ticket.Branch())
	if err != nil {
		reply("lookup_unavailable")
		return
	}
	var pr *ghclient.PullEvidence
	if ref != nil {
		found, err := s.client.ReadPullEvidence(ctx, repo, ref.Number)
		if err != nil {
			reply("lookup_unavailable")
			return
		}
		expectedBase := ticket.BaseBranch
		if expectedBase == "" {
			expectedBase = found.DefaultBranch
		}
		if expectedBase == "" || found.BaseRef != expectedBase || found.HeadRef != ticket.Branch() ||
			found.HeadSHA != head || !strings.EqualFold(found.HeadRepo, repo) {
			reply("pushed_pr_identity_changed")
			return
		}
		pr = &found
	} else {
		actual, err := s.client.ReadBranchHead(ctx, repo, ticket.Branch())
		if err != nil {
			reply("lookup_unavailable")
			return
		}
		if head != actual {
			reply("pushed_branch_changed")
			return
		}
	}
	current, err := s.store.Ticket(ctx, ticket.ID)
	if err != nil || current.PRNumber != 0 || current.UpdatedAt != ticket.UpdatedAt ||
		current.Repo != ticket.Repo || current.BaseBranch != ticket.BaseBranch || s.configuredEvidenceRepo(current.Repo) != repo {
		reply("ticket_link_changed")
		return
	}
	currentHead, err := s.store.PublishTimeoutHead(ctx, current)
	if err != nil || currentHead != head {
		reply("ticket_link_changed")
		return
	}
	expires := started.Add(jobEvidenceFreshness)
	if now := s.currentTime(); now.Before(started) || !now.Before(expires) {
		reply("stale_observation")
		return
	}
	result.Status, result.Repository, result.PR = "observed", repo, pr
	result.ObservedAt, result.ValidUntil, result.PushedHead = &started, &expires, head
	switch {
	case pr == nil:
		result.Next = "verify_publish_only"
		reply("pushed_commit_no_pr")
	case pr.MergeConflict:
		result.Next = "resolve_conflict"
		reply("pushed_commit_conflict_pr")
	case pr.State == ghclient.StateOpen:
		result.Next = "open_pr"
		reply("pushed_commit_open_pr")
	case pr.State == ghclient.StateMerged:
		result.Next = "verify_merged"
		reply("pushed_commit_merged_pr")
	default:
		reply("pushed_commit_closed_pr")
	}
}
