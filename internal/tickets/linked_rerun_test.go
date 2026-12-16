package tickets

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func checkLinkedRerunGeneration(t *testing.T, store *Store) {
	t.Helper()
	ctx := t.Context()
	job, _, err := store.CreateTicket(ctx, NewTicket{Source: "api", Repo: "owner/repo", Title: "Work", Body: "Make the change", Agent: "default", CreatedBy: "alice", SourceKey: "linked-generation"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Apply(ctx, job.ID, StateWorking, Transition{State: StatePRReady, PRNumber: 42}); err != nil {
		t.Fatal(err)
	}
	verifications := 0
	_, err = store.Rerun(ctx, job.ID, "alice", func(ctx context.Context, observed Ticket) error {
		verifications++
		if observed.PRNumber != 42 {
			t.Fatalf("wrong observation: %+v", observed)
		}
		// Represents a concurrent reconciliation while the GitHub read was
		// outside the transaction. Approval for #42 cannot authorize #43.
		_, _, err := store.Apply(ctx, job.ID, StatePRReady, Transition{State: StatePRReady, PRNumber: 43})
		return err
	})
	if !errors.Is(err, ErrLinkedPRUnverified) || verifications != 1 {
		t.Fatalf("result=%v verifications=%d", err, verifications)
	}
	got, err := store.Ticket(ctx, job.ID)
	if err != nil || got.PRNumber != 43 || got.State != StatePRReady {
		t.Fatalf("changed generation was overwritten: %+v %v", got, err)
	}
	next, err := store.TicketsAwaitingRun(ctx)
	if err != nil || len(next) != 0 {
		t.Fatalf("stale verification queued work: %+v %v", next, err)
	}
}

func TestLinkedRerunRejectsChangedGeneration(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "test.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	checkLinkedRerunGeneration(t, store)
}

func TestPostgresLinkedRerunRejectsChangedGeneration(t *testing.T) {
	url := os.Getenv("TEST_POSTGRES_URL")
	if url == "" {
		t.Skip("TEST_POSTGRES_URL not set")
	}
	checkLinkedRerunGeneration(t, openPostgresTestStore(t, url))
}
