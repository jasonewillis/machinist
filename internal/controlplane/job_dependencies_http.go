package controlplane

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/owainlewis/machinist/internal/jobdependencies"
)

type jobDependencyEvidence struct {
	Status     string                   `json:"status"`
	Repository string                   `json:"repository,omitempty"`
	ValidUntil *time.Time               `json:"valid_until,omitempty"`
	Rows       []jobdependencies.Record `json:"rows"`
}

func (s *Server) getJobDependencies(w http.ResponseWriter, r *http.Request, _ string) {
	w.Header().Set("Cache-Control", "no-store")
	repository := s.configuredEvidenceRepo(r.URL.Query().Get("repo"))
	if repository == "" {
		writeJSON(w, http.StatusOK, jobDependencyEvidence{Status: "repository_not_configured"})
		return
	}
	key := strings.ToLower(repository)
	text := s.state().config.GitHub.JobDependencies[key]
	if text == "" {
		writeJSON(w, http.StatusOK, jobDependencyEvidence{Status: "declaration_not_configured", Repository: repository})
		return
	}
	declaration, err := jobdependencies.Parse(repository, strings.NewReader(text))
	prs := declaration.PRNumbers()
	if err != nil || len(prs) > jobdependencies.MaxLivePRs {
		writeJSON(w, http.StatusOK, jobDependencyEvidence{Status: "declaration_unavailable", Repository: repository})
		return
	}

	// One fixed-size batch on explicit refresh, not page polling. Any PR
	// that cannot be read during this window remains an unknown prerequisite.
	ctx, cancel := context.WithTimeout(r.Context(), jobEvidenceLookupTimeout)
	defer cancel()
	started := s.currentTime().UTC()
	queue := make(chan int, len(prs))
	result := make(chan jobdependencies.VerifiedPR, len(prs))
	for _, n := range prs {
		queue <- n
	}
	close(queue)
	var workers sync.WaitGroup
	for range min(3, len(prs)) {
		workers.Go(func() {
			for number := range queue {
				if ctx.Err() != nil {
					return
				}
				unlock, err := s.acquireGitHubSlot(ctx)
				if err != nil {
					return
				}
				at := s.currentTime().UTC()
				pr, err := s.client.ReadPullEvidence(ctx, repository, number)
				unlock()
				if err == nil {
					result <- jobdependencies.VerifiedPR{
						Repository: repository, Number: pr.Number, State: pr.State, HeadSHA: pr.HeadSHA,
						BaseSHA: pr.BaseSHA, BaseRef: pr.BaseRef, ObservedAt: at,
					}
				}
			}
		})
	}
	workers.Wait()
	close(result)
	var observations []jobdependencies.VerifiedPR
	for observation := range result {
		observations = append(observations, observation)
	}
	expires := started.Add(jobEvidenceFreshness)
	now := s.currentTime()
	if s.configuredEvidenceRepo(repository) != repository || s.state().config.GitHub.JobDependencies[key] != text ||
		now.Before(started) || !now.Before(expires) {
		writeJSON(w, http.StatusOK, jobDependencyEvidence{Status: "observation_unavailable", Repository: repository})
		return
	}
	writeJSON(w, http.StatusOK, jobDependencyEvidence{
		Status: "observed", Repository: repository, ValidUntil: &expires, Rows: declaration.Resolve(observations, now),
	})
}
