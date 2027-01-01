package ghclient

import (
	"context"
	"fmt"
	"time"
)

// ReadClosureEvent resolves the latest current closed event for an exact
// issue or PR. The event identity, unlike a same-second timestamp, changes
// after reopen/reclose. Read a bounded complete timeline, not comment prose.
func (c *Client) ReadClosureEvent(ctx context.Context, repo string, number int, closedAt time.Time) (int64, error) {
	if err := validRepository(repo); err != nil {
		return 0, err
	}
	if number < 1 || closedAt.IsZero() {
		return 0, fmt.Errorf("invalid closure identity")
	}
	const size, maxPages = 100, 3
	var lastID int64
	var lastAt time.Time
	var lastKind string
	seen := map[int64]bool{}
	for page := 1; page <= maxPages; page++ {
		output, err := c.run(ctx, repo, "read closure event", nil, "api", "--method", "GET", fmt.Sprintf("repos/%s/issues/%d/timeline?per_page=%d&page=%d", repo, number, size, page))
		if err != nil {
			return 0, err
		}
		var events []struct {
			ID        int64     `json:"id"`
			Event     string    `json:"event"`
			CreatedAt time.Time `json:"created_at"`
		}
		if err = decode("read closure event", output, &events); err != nil || events == nil || len(events) > size {
			return 0, fmt.Errorf("incomplete closure event timeline")
		}
		for _, event := range events {
			if event.Event == "merged" {
				return 0, fmt.Errorf("contradictory merged event")
			}
			if event.Event != "closed" && event.Event != "reopened" {
				continue
			}
			if event.ID < 1 || event.CreatedAt.IsZero() || seen[event.ID] || event.CreatedAt.Before(lastAt) {
				return 0, fmt.Errorf("invalid closure event timeline")
			}
			seen[event.ID] = true
			lastID, lastKind, lastAt = event.ID, event.Event, event.CreatedAt
		}
		if len(events) < size {
			if lastKind != "closed" || !lastAt.Equal(closedAt) {
				return 0, fmt.Errorf("current closure event unverified")
			}
			return lastID, nil
		}
	}
	return 0, fmt.Errorf("closure timeline exceeds bound")
}
