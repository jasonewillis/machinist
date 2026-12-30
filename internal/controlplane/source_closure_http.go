package controlplane

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/owainlewis/machinist/internal/ghclient"
	"github.com/owainlewis/machinist/internal/tickets"
)

const (
	sourceClosureTTL        = 5 * time.Minute
	sourceClosureFailureTTL = time.Minute
	sourceClosureBatch      = 12
)

type closureObservation struct {
	ticketUpdated time.Time
	sourceURL     string
	generation    uint64
	expires       time.Time
	closed        ghclient.IssueClosure
}

type sourceClosureCache struct {
	mu      sync.Mutex
	refresh sync.Mutex
	byID    map[string]closureObservation
}

// closureIssue requires a same-repository, canonical GitHub issue from the
// stored intake, never a URL from the HTTP caller or issue/PR body.
func closureIssue(ticket tickets.Ticket) (int, bool) {
	if ticket.Source != "github" || ticket.Origin != "github" || ticket.State != tickets.StateFailed ||
		(ticket.PRNumber > 0 && ticket.PRState != tickets.PRClosed) {
		return 0, false
	}
	u, err := url.Parse(ticket.SourceURL)
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, "github.com") ||
		u.User != nil || u.RawPath != "" || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
		return 0, false
	}
	parts := strings.Split(u.Path, "/")
	if len(parts) != 5 || parts[0] != "" || !strings.EqualFold(parts[1]+"/"+parts[2], ticket.Repo) || parts[3] != "issues" {
		return 0, false
	}
	n, err := strconv.Atoi(parts[4])
	return n, err == nil && n > 0 && strconv.Itoa(n) == parts[4] && (ticket.IssueNumber == 0 || ticket.IssueNumber == n)
}

func (c *sourceClosureCache) lookup(ticket tickets.Ticket, now time.Time, generation uint64) (closureObservation, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.byID[ticket.ID]
	return entry, ok && now.Before(entry.expires) && entry.ticketUpdated.Equal(ticket.UpdatedAt) &&
		entry.sourceURL == ticket.SourceURL && entry.generation == generation
}

func (c *sourceClosureCache) put(id string, observation closureObservation, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.byID == nil {
		c.byID = make(map[string]closureObservation)
	}
	for key, entry := range c.byID {
		if !now.Before(entry.expires) {
			delete(c.byID, key)
		}
	}
	c.byID[id] = observation
}

// observedSourceClosures shares a bounded cache across Jobs polling requests.
// Missing/stale/failed evidence never suppresses an attempt. Only the current
// tracked issue's explicit closure, newer than the failed attempt, can place
// it in the non-active history column.
func (s *Server) observedSourceClosures(ctx context.Context, filter tickets.TicketFilter) (map[string]tickets.SourceClosure, error) {
	candidates, err := s.store.SourceClosureCandidates(ctx, filter)
	if err != nil {
		return nil, err
	}
	generation := s.githubCache.generation()
	if s.client != nil && s.sourceClosures.refresh.TryLock() {
		func() {
			defer s.sourceClosures.refresh.Unlock()
			var group sync.WaitGroup
			pending := 0
			for _, ticket := range candidates {
				repo := s.configuredEvidenceRepo(ticket.Repo)
				n, ok := closureIssue(ticket)
				if !ok || repo == "" {
					continue
				}
				if _, fresh := s.sourceClosures.lookup(ticket, s.currentTime(), generation); fresh {
					continue
				}
				group.Go(func() {
					lookupCtx, cancel := context.WithTimeout(ctx, jobEvidenceLookupTimeout)
					defer cancel()
					start := s.currentTime()
					entry := closureObservation{ticketUpdated: ticket.UpdatedAt, sourceURL: ticket.SourceURL, generation: generation, expires: start.Add(sourceClosureFailureTTL)}
					if release, err := s.acquireGitHubSlot(lookupCtx); err == nil {
						defer release()
						if closure, err := s.client.ReadIssueClosure(lookupCtx, repo, n); err == nil {
							// Re-read all PRs on the exact job branch before a closed
							// source leaves the active queue. A reopened or new
							// open PR remains actionable even if the source closed.
							if closure.Reason == "" {
								entry.expires = start.Add(sourceClosureTTL)
							} else if noOpen, err := s.client.ConfirmNoOpenPR(lookupCtx, repo, ticket.Branch(), ticket.PRNumber); err == nil && noOpen {
								entry.closed = closure
								entry.expires = start.Add(sourceClosureTTL)
							}
						}
					}
					// A concurrent repo/auth reload invalidates the observation.
					if s.githubCache.generation() == generation {
						s.sourceClosures.put(ticket.ID, entry, s.currentTime())
					}
				})
				pending++
				if pending >= sourceClosureBatch {
					break
				}
			}
			group.Wait()
		}()
	}
	result := make(map[string]tickets.SourceClosure)
	for _, ticket := range candidates {
		if closure, ok := s.observedSourceClosure(ticket); ok {
			result[ticket.ID] = closure
		}
	}
	return result, nil
}

func (s *Server) observedSourceClosure(ticket tickets.Ticket) (tickets.SourceClosure, bool) {
	if _, ok := closureIssue(ticket); !ok || s.configuredEvidenceRepo(ticket.Repo) == "" {
		return tickets.SourceClosure{}, false
	}
	entry, fresh := s.sourceClosures.lookup(ticket, s.currentTime(), s.githubCache.generation())
	if !fresh || entry.closed.Reason == "" || entry.closed.ClosedAt.Before(ticket.UpdatedAt) || entry.closed.ClosedAt.After(s.currentTime()) {
		return tickets.SourceClosure{}, false
	}
	return tickets.SourceClosure{UpdatedAt: ticket.UpdatedAt, ClosedAt: entry.closed.ClosedAt, Reason: entry.closed.Reason}, true
}
