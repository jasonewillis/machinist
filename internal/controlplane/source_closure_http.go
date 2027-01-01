package controlplane

import (
	"context"
	"errors"
	"net/url"
	"sort"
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

var errSourceClosureRefreshPending = errors.New("source closure refresh pending; retry shortly")

type closureObservation struct {
	repo       string
	identity   tickets.SourceClosureIdentity
	generation uint64
	expires    time.Time
	closed     ghclient.IssueClosure
	receiptKey string
	legacy     *tickets.LegacyDispositionProjection
}

type sourceClosureCache struct {
	mu      sync.Mutex
	refresh chan struct{}
	byID    map[string]closureObservation
}

// acquireRefresh serializes refreshes and their projection snapshots. A Jobs
// poll that outlives the bounded wait reports pending instead of publishing
// counts assembled from a batch that is still in flight.
func (c *sourceClosureCache) acquireRefresh(ctx context.Context) (func(), error) {
	c.mu.Lock()
	if c.refresh == nil {
		c.refresh = make(chan struct{}, 1)
	}
	refresh := c.refresh
	c.mu.Unlock()

	wait, cancel := context.WithTimeout(ctx, jobEvidenceLookupTimeout)
	defer cancel()
	select {
	case refresh <- struct{}{}:
		if wait.Err() != nil {
			<-refresh
			return nil, errSourceClosureRefreshPending
		}
		return func() { <-refresh }, nil
	case <-wait.Done():
		return nil, errSourceClosureRefreshPending
	}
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

func (c *sourceClosureCache) observation(ticket tickets.Ticket, generation uint64) (closureObservation, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.byID[ticket.ID]
	return entry, ok && entry.identity.Matches(ticket) && entry.generation == generation
}

func (c *sourceClosureCache) lookup(ticket tickets.Ticket, now time.Time, generation uint64) (closureObservation, bool) {
	entry, matches := c.observation(ticket, generation)
	return entry, matches && now.Before(entry.expires)
}

func (c *sourceClosureCache) put(id string, observation closureObservation) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.byID == nil {
		c.byID = make(map[string]closureObservation)
	}
	c.byID[id] = observation
}

// Retain settled negative observations separately from their retry deadline.
// Otherwise retrying expired negatives can starve older, never-read candidates.
// Bound memory to the newest candidate inventory per configured repo, without
// evicting current candidates while switching repository filters.
func (c *sourceClosureCache) prune(candidates []tickets.Ticket, generation uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	protected := make(map[string]bool, len(candidates))
	for _, ticket := range candidates {
		protected[ticket.ID] = true
	}
	counts := make(map[string]int)
	evictable := make(map[string][]string)
	for id, entry := range c.byID {
		if entry.generation != generation {
			delete(c.byID, id)
			continue
		}
		counts[entry.repo]++
		if !protected[id] {
			evictable[entry.repo] = append(evictable[entry.repo], id)
		}
	}
	for repo, ids := range evictable {
		excess := counts[repo] - tickets.SourceClosureCandidateLimit
		if excess <= 0 {
			continue
		}
		sort.Slice(ids, func(i, j int) bool {
			a, b := c.byID[ids[i]], c.byID[ids[j]]
			if a.identity.UpdatedAt.Equal(b.identity.UpdatedAt) {
				return ids[i] < ids[j]
			}
			return a.identity.UpdatedAt.Before(b.identity.UpdatedAt)
		})
		for _, id := range ids[:min(excess, len(ids))] {
			delete(c.byID, id)
		}
	}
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
	ids := make([]string, 0, len(candidates))
	for _, ticket := range candidates {
		ids = append(ids, ticket.ID)
	}
	receipts, err := s.store.LegacyDispositionStatuses(ctx, ids)
	if err != nil {
		return nil, err
	}
	generation := s.githubCache.generation()
	if s.client != nil {
		releaseRefresh, err := s.sourceClosures.acquireRefresh(ctx)
		if err != nil {
			return nil, err
		}
		// Keep ownership until after the result map is assembled, not merely
		// until the last lookup returns.
		defer releaseRefresh()
		generation = s.githubCache.generation()
		defer s.sourceClosures.prune(candidates, generation)
		func() {
			var group sync.WaitGroup
			var unsettled, retry []tickets.Ticket
			now := s.currentTime()
			for _, ticket := range candidates {
				if _, ok := closureIssue(ticket); !ok || s.configuredEvidenceRepo(ticket.Repo) == "" {
					continue
				}
				entry, matches := s.sourceClosures.observation(ticket, generation)
				matches = matches && entry.receiptKey == receipts[ticket.ID].Key()
				if matches && now.Before(entry.expires) {
					continue
				}
				if !matches || entry.closed.Reason != "" {
					unsettled = append(unsettled, ticket)
				} else {
					retry = append(retry, ticket)
				}
			}
			pending := 0
			for _, ticket := range append(unsettled, retry...) {
				repo := s.configuredEvidenceRepo(ticket.Repo)
				n, ok := closureIssue(ticket)
				if !ok || repo == "" {
					continue
				}
				group.Go(func() {
					lookupCtx, cancel := context.WithTimeout(ctx, jobEvidenceLookupTimeout)
					defer cancel()
					start := s.currentTime()
					receipt := receipts[ticket.ID]
					entry := closureObservation{repo: strings.ToLower(repo), identity: ticket.SourceClosureIdentity(), generation: generation, expires: start.Add(sourceClosureFailureTTL), receiptKey: receipt.Key()}
					if receipt.ID != "" {
						// No fallback chronology for the same attempt once a
						// receipt exists, including revoked/unknown evidence.
						if receipt.RevokedAt == nil {
							runs, err := s.store.Runs(lookupCtx, ticket.ID)
							if err == nil {
								evidence, err := s.readLegacyPreviewEvidence(lookupCtx, repo, ticket, receipt.Receipt, true)
								if err == nil && tickets.EvaluateLegacyDisposition(ticket, runs, receipt.Receipt, evidence, s.currentTime()) == receipt.Receipt.Kind {
									entry.closed = ghclient.IssueClosure{Reason: "completed", ClosedAt: evidence.SourceClosedAt}
									entry.legacy = receipt.Projection()
									entry.expires = start.Add(sourceClosureTTL)
								}
							}
						}
					} else if release, err := s.acquireGitHubSlot(lookupCtx); err == nil {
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
					if ctx.Err() == nil && s.githubCache.generation() == generation {
						s.sourceClosures.put(ticket.ID, entry)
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
	now := s.currentTime()
	for _, ticket := range candidates {
		if _, ok := closureIssue(ticket); !ok || s.configuredEvidenceRepo(ticket.Repo) == "" {
			continue
		}
		entry, matches := s.sourceClosures.observation(ticket, generation)
		matches = matches && entry.receiptKey == receipts[ticket.ID].Key()
		fresh := matches && now.Before(entry.expires)
		// An expired negative can only keep the attempt active, never hide
		// it. Unread or expired positive observations remain pending until
		// the bounded refresh settles them.
		if s.client != nil && (!matches || (!fresh && entry.closed.Reason != "")) {
			return nil, errSourceClosureRefreshPending
		}
		if closure, ok := sourceClosureFromObservation(ticket, entry, fresh, now); ok {
			result[ticket.ID] = closure
		}
	}
	if ctx.Err() != nil || s.githubCache.generation() != generation {
		return nil, errSourceClosureRefreshPending
	}
	return result, nil
}

func (s *Server) observedSourceClosure(ctx context.Context, ticket tickets.Ticket) (tickets.SourceClosure, bool) {
	if _, ok := closureIssue(ticket); !ok || s.configuredEvidenceRepo(ticket.Repo) == "" {
		return tickets.SourceClosure{}, false
	}
	now := s.currentTime()
	entry, fresh := s.sourceClosures.lookup(ticket, now, s.githubCache.generation())
	receipts, err := s.store.LegacyDispositionStatuses(ctx, []string{ticket.ID})
	if err != nil || entry.receiptKey != receipts[ticket.ID].Key() {
		return tickets.SourceClosure{}, false
	}
	return sourceClosureFromObservation(ticket, entry, fresh, now)
}

func sourceClosureFromObservation(ticket tickets.Ticket, entry closureObservation, fresh bool, now time.Time) (tickets.SourceClosure, bool) {
	if entry.receiptKey != "" {
		if !fresh || !entry.identity.Matches(ticket) || entry.legacy == nil || entry.closed.Reason != "completed" || entry.closed.ClosedAt.IsZero() || entry.closed.ClosedAt.After(now) {
			return tickets.SourceClosure{}, false
		}
		return tickets.SourceClosure{SourceClosureIdentity: entry.identity, ClosedAt: entry.closed.ClosedAt, Reason: entry.closed.Reason, Legacy: entry.legacy}, true
	}
	cutoff := entry.identity.FailureCutoff()
	if !fresh || !entry.identity.Matches(ticket) || cutoff.IsZero() || entry.closed.Reason == "" || entry.closed.ClosedAt.Before(cutoff) || entry.closed.ClosedAt.After(now) {
		return tickets.SourceClosure{}, false
	}
	return tickets.SourceClosure{SourceClosureIdentity: entry.identity, ClosedAt: entry.closed.ClosedAt, Reason: entry.closed.Reason}, true
}
