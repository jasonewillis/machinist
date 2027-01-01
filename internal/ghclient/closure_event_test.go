package ghclient

import (
	"testing"
	"time"

	"github.com/owainlewis/machinist/internal/fakegh"
)

func TestReadClosureEventBindsLatestTransitionEvenSameSecond(t *testing.T) {
	gh := fakegh.Install(t, "bot")
	c := New()
	at := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	event := func(id int, event string, when time.Time) map[string]any {
		return map[string]any{"id": id, "event": event, "created_at": when}
	}
	gh.SetTimelinePage(7, 1, []map[string]any{event(1, "closed", at)})
	if id, err := c.ReadClosureEvent(t.Context(), "owner/repo", 7, at); err != nil || id != 1 {
		t.Fatalf("first id %d %v", id, err)
	}
	gh.SetTimelinePage(7, 1, []map[string]any{event(1, "closed", at), event(2, "reopened", at), event(3, "closed", at)})
	if id, err := c.ReadClosureEvent(t.Context(), "owner/repo", 7, at); err != nil || id != 3 {
		t.Fatalf("reclosed id %d %v", id, err)
	}
	for name, events := range map[string][]map[string]any{
		"open":            {event(1, "closed", at), event(2, "reopened", at)},
		"duplicate":       {event(1, "closed", at), event(1, "closed", at)},
		"merged":          {event(1, "merged", at), event(2, "closed", at)},
		"wrong time":      {event(1, "closed", at.Add(time.Minute))},
		"out of order":    {event(1, "reopened", at.Add(time.Minute)), event(2, "closed", at)},
		"missing id":      {event(0, "closed", at)},
		"missing event":   {{}, event(2, "closed", at)},
		"unknown event":   {event(1, "unexpected_transition", at), event(2, "closed", at)},
		"double closed":   {event(1, "closed", at), event(2, "closed", at)},
		"first reopened":  {event(1, "reopened", at), event(2, "closed", at)},
		"double reopened": {event(1, "closed", at), event(2, "reopened", at), event(3, "reopened", at), event(4, "closed", at)},
	} {
		t.Run(name, func(t *testing.T) {
			gh.SetTimelinePage(7, 1, events)
			if id, err := c.ReadClosureEvent(t.Context(), "owner/repo", 7, at); err == nil || id != 0 {
				t.Fatalf("unsafe event %d %v", id, err)
			}
		})
	}
	full := make([]map[string]any, 100)
	for i := range full {
		full[i] = event(i+10, "commented", at)
	}
	gh.SetTimelinePage(7, 1, full)
	gh.SetTimelinePage(7, 2, []map[string]any{event(200, "closed", at)})
	if id, err := c.ReadClosureEvent(t.Context(), "owner/repo", 7, at); err != nil || id != 200 {
		t.Fatalf("paged %d %v", id, err)
	}
	gh.SetTimelinePage(7, 2, full)
	gh.SetTimelinePage(7, 3, full)
	if id, err := c.ReadClosureEvent(t.Context(), "owner/repo", 7, at); err == nil || id != 0 {
		t.Fatalf("truncated %d %v", id, err)
	}
}

func TestClosedBranchFingerprintDetectsAddedClosedPR(t *testing.T) {
	gh := fakegh.Install(t, "bot")
	c := New()
	one := map[string]any{"number": 7, "state": "CLOSED", "isCrossRepository": false}
	two := map[string]any{"number": 8, "state": "CLOSED", "isCrossRepository": false}
	fork := map[string]any{"number": 9, "state": "OPEN", "isCrossRepository": true}
	gh.SetBranchPRs("machinist/t", []map[string]any{one})
	first, err := c.ClosedBranchFingerprint(t.Context(), "owner/repo", "machinist/t", 7)
	if err != nil || len(first) != 64 {
		t.Fatalf("first %q %v", first, err)
	}
	gh.SetBranchPRs("machinist/t", []map[string]any{two, one, fork})
	second, err := c.ClosedBranchFingerprint(t.Context(), "owner/repo", "machinist/t", 7)
	if err != nil || second == first {
		t.Fatalf("new branch PR did not change fingerprint %q %v", second, err)
	}
	gh.SetBranchPRs("machinist/t", []map[string]any{one, two})
	reordered, err := c.ClosedBranchFingerprint(t.Context(), "owner/repo", "machinist/t", 7)
	if err != nil || reordered != second {
		t.Fatalf("unstable fingerprint %q %v", reordered, err)
	}
	gh.SetBranchPRs("machinist/t", []map[string]any{one, one})
	if _, err = c.ClosedBranchFingerprint(t.Context(), "owner/repo", "machinist/t", 7); err == nil {
		t.Fatal("duplicate old PR accepted")
	}
}
