package engine

import (
	"errors"
	"testing"

	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/tickets"
)

func TestEngineCheckpointAssignAndRefuseUnreviewedRerun(t *testing.T) {
	e := newEngine(t)
	ticket, _, err := e.Store.CreateTicket(t.Context(), tickets.NewTicket{
		Source:    "api",
		Repo:      "owner/repo",
		Title:     "Fix it",
		Body:      "Do the work",
		Agent:     "default",
		CreatedBy: "alice",
		SourceKey: "api:cp-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	req1, err := e.Assign(t.Context(), "runner-1", []string{protocol.StepsHarness}, nil, false)
	if err != nil || req1 == nil {
		t.Fatalf("req1 = %+v, err = %v", req1, err)
	}
	if req1.ResumeFromStep != "" || req1.Checkpoint != nil {
		t.Fatalf("first run should not resume: %+v", req1)
	}

	// Oversized checkpoint is rejected with ErrInvalidCompletion.
	oversized := &protocol.Checkpoint{
		FailedStep: "review",
		Patch:      make([]byte, protocol.MaxPatchBytes+1),
	}
	if err := e.Complete(t.Context(), req1.RunID, protocol.Completion{
		State:      tickets.RunFailed,
		Error:      "step review: exit 1",
		FailedStep: "review",
		Checkpoint: oversized,
	}); !errors.Is(err, ErrInvalidCompletion) {
		t.Fatalf("expected ErrInvalidCompletion for oversized checkpoint, got %v", err)
	}

	// Valid checkpoint is persisted on failure.
	cp := &protocol.Checkpoint{
		FailedStep:   "review",
		HeadSHA:      "deadbeef",
		BaseSHA:      "baseabc",
		BaseRef:      "origin/main",
		Patch:        []byte("From abc\nSubject: [PATCH] Fix\n"),
		ControlFiles: map[string]string{"assumptions.md": "Small change.\n"},
	}
	if err := e.Complete(t.Context(), req1.RunID, protocol.Completion{
		State:      tickets.RunTimedOut,
		Error:      "step review: exit 1",
		FailedStep: "review",
		Checkpoint: cp,
		Stages: []protocol.StageResult{
			{Name: "checkout", Kind: "step", State: "succeeded"},
			{Name: "implement", Kind: "step", State: "succeeded"},
			{Name: "review", Kind: "step", State: "failed", Error: "exit 1"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Resume from the reviewed step only on a compatible runner.
	if _, err := e.Store.Recover(t.Context(), ticket.ID, "alice", req1.RunID, "review", "Runner capacity restored.", "Review the saved work."); err != nil {
		t.Fatal(err)
	}
	if err := e.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	req2, err := e.AssignWithRecoveryRefs(t.Context(), "runner-1", []string{protocol.StepsHarness}, nil, false, true)
	if err != nil || req2 == nil {
		t.Fatalf("req2 = %+v, err = %v", req2, err)
	}
	if req2.ResumeFromStep != "review" || req2.Checkpoint == nil || !req2.VerifyRecoveryRefs {
		t.Fatalf("expected resumed request, got %+v", req2)
	}
	if req2.Checkpoint.HeadSHA != "deadbeef" || string(req2.Checkpoint.Patch) != string(cp.Patch) || req2.Checkpoint.ControlFiles["assumptions.md"] != "Small change.\n" {
		t.Fatalf("checkpoint mismatch: %+v", req2.Checkpoint)
	}

	// If runner is lost (RunInterrupted), the automatic retry still carries ResumeFromStep and Checkpoint.
	if err := e.Complete(t.Context(), req2.RunID, protocol.Completion{State: tickets.RunCancelled}); err != nil {
		t.Fatal(err)
	}
	if err := e.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	req3, err := e.AssignWithRecoveryRefs(t.Context(), "runner-2", []string{protocol.StepsHarness}, nil, false, true)
	if err != nil || req3 == nil {
		t.Fatalf("req3 = %+v, err = %v", req3, err)
	}
	if req3.ResumeFromStep != "review" || req3.Checkpoint == nil || req3.Checkpoint.HeadSHA != "deadbeef" || !req3.VerifyRecoveryRefs {
		t.Fatalf("expected interrupted retry to keep checkpoint, got %+v", req3)
	}

	// The replacement runner failed before saving a checkpoint. Full rerun
	// must neither restart this job nor delete the original saved work.
	if err := e.Complete(t.Context(), req3.RunID, protocol.Completion{State: tickets.RunFailed, FailedStep: "checkout", Error: "checkout failed"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Store.Rerun(t.Context(), ticket.ID, "alice"); !errors.Is(err, tickets.ErrRecoveryRequired) {
		t.Fatalf("full rerun error = %v, want ErrRecoveryRequired", err)
	}
	if err := e.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	if req, err := e.AssignWithRecoveryRefs(t.Context(), "runner-2", []string{protocol.StepsHarness}, nil, false, true); err != nil || req != nil {
		t.Fatalf("a stopped recovery was queued again: %+v, %v", req, err)
	}
	if saved, err := e.Store.RunCheckpoint(t.Context(), req1.RunID); err != nil || string(saved.Patch) != string(cp.Patch) {
		t.Fatalf("reviewed checkpoint = (%+v, %v)", saved, err)
	}
}
