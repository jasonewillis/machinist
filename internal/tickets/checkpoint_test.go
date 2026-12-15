package tickets

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/owainlewis/machinist/internal/protocol"
)

func TestCheckpointPersistAndRecover(t *testing.T) {
	store := openStore(t)

	ticket, _, err := store.CreateTicket(t.Context(), NewTicket{
		Source:    "api",
		Repo:      "owner/repo",
		Title:     "Fix bug",
		Body:      "Please fix it",
		Agent:     "default",
		CreatedBy: "alice",
		SourceKey: "api:1",
	})
	if err != nil {
		t.Fatal(err)
	}

	// No checkpoint before any run fails.
	if _, _, err := store.LatestCheckpoint(t.Context(), ticket.ID); !errors.Is(err, ErrNoCheckpoint) {
		t.Fatalf("LatestCheckpoint = %v, want ErrNoCheckpoint", err)
	}

	run1, err := store.QueueRun(t.Context(), ticket.ID, protocol.StepsHarness)
	if err != nil {
		t.Fatal(err)
	}
	claim1, err := store.ClaimRun(t.Context(), "runner-1", []string{protocol.StepsHarness}, store.now().Add(60_000_000_000), nil)
	if err != nil || claim1 == nil || claim1.Run.ID != run1.ID {
		t.Fatalf("claim1 = %+v, err = %v", claim1, err)
	}

	wantCP := &protocol.Checkpoint{
		FailedStep:   "review",
		HeadSHA:      "abc123",
		BaseRef:      "origin/HEAD",
		BaseSHA:      "000base123",
		Patch:        []byte("patch-bytes"),
		Worktree:     []byte("worktree-bytes"),
		ControlFiles: map[string]string{"assumptions.md": "note\n", "review.json": `{"verdict":"revision_needed"}`, "spec.md": "# Spec\n"},
	}
	if _, _, err := store.CompleteRun(t.Context(), RunCompletion{
		RunID:      run1.ID,
		Status:     RunTimedOut,
		FailedStep: "review",
		Checkpoint: wantCP,
		Stages: []protocol.StageResult{
			{Name: "checkout", Kind: "step", State: "succeeded"},
			{Name: "implement", Kind: "step", State: "succeeded"},
			{Name: "review", Kind: "step", State: "failed", Error: "exit 1"},
		},
	}, func(Ticket, string) Transition {
		return Transition{State: StateFailed, Message: "step review failed"}
	}); err != nil {
		t.Fatal(err)
	}

	runs, err := store.Runs(t.Context(), ticket.ID)
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs = %+v, err = %v", runs, err)
	}
	if !runs[0].Checkpoint || runs[0].FailedStep != "review" {
		t.Fatalf("run1 = %+v", runs[0])
	}

	cpRunID, gotCP, err := store.LatestCheckpoint(t.Context(), ticket.ID)
	if err != nil || cpRunID != run1.ID {
		t.Fatalf("LatestCheckpoint = (%q, %+v, %v)", cpRunID, gotCP, err)
	}
	if gotCP.FailedStep != wantCP.FailedStep || gotCP.HeadSHA != wantCP.HeadSHA || gotCP.BaseRef != wantCP.BaseRef || gotCP.BaseSHA != wantCP.BaseSHA || string(gotCP.Patch) != string(wantCP.Patch) || string(gotCP.Worktree) != string(wantCP.Worktree) || gotCP.ControlFiles["assumptions.md"] != "note\n" || gotCP.ControlFiles["spec.md"] != "# Spec\n" {
		t.Fatalf("gotCP = %+v, want %+v", gotCP, wantCP)
	}

	// Resume from review.
	resumedTicket, err := store.Recover(t.Context(), ticket.ID, "alice", run1.ID, "review", "Runner capacity restored.", "Review the saved work.")
	if err != nil {
		t.Fatal(err)
	}
	if resumedTicket.State != StateWorking {
		t.Fatalf("resumedTicket.State = %q", resumedTicket.State)
	}
	// Cannot rerun while working.
	if _, err := store.RerunFromStep(t.Context(), ticket.ID, "alice", "review"); !errors.Is(err, ErrStillWorking) {
		t.Fatalf("expected ErrStillWorking, got %v", err)
	}

	run2, err := store.QueueRun(t.Context(), ticket.ID, protocol.StepsHarness)
	if err != nil {
		t.Fatal(err)
	}
	if run2.ResumeFromStep != "review" || run2.CheckpointRunID != run1.ID {
		t.Fatalf("run2 = %+v", run2)
	}
	claim2, err := store.ClaimRunWithRecoveryRefs(t.Context(), "runner-1", []string{protocol.StepsHarness}, store.now().Add(60_000_000_000), nil, true)
	if err != nil || claim2 == nil || claim2.Run.ResumeFromStep != "review" || claim2.Run.CheckpointRunID != run1.ID {
		t.Fatalf("claim2 = %+v, err = %v", claim2, err)
	}

	// Succeed run2; afterwards LatestCheckpoint returns ErrNoCheckpoint because the latest run succeeded.
	if _, _, err := store.CompleteRun(t.Context(), RunCompletion{
		RunID:  run2.ID,
		Status: RunSucceeded,
		Report: &protocol.Report{Outcome: protocol.OutcomeNoChange, Summary: "All good"},
	}, func(Ticket, string) Transition {
		return Transition{State: StateDone, Message: "All good"}
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.LatestCheckpoint(t.Context(), ticket.ID); !errors.Is(err, ErrNoCheckpoint) {
		t.Fatalf("expected ErrNoCheckpoint after succeeded run, got %v", err)
	}
	if _, err := store.RerunFromStep(t.Context(), ticket.ID, "alice", "review"); !errors.Is(err, ErrNoCheckpoint) {
		t.Fatalf("expected ErrNoCheckpoint on RerunFromStep after succeeded run, got %v", err)
	}

	// Full Rerun clears resume state and queues a fresh run.
	if _, err := store.Rerun(t.Context(), ticket.ID, "alice"); err != nil {
		t.Fatal(err)
	}
	run3, err := store.QueueRun(t.Context(), ticket.ID, protocol.StepsHarness)
	if err != nil {
		t.Fatal(err)
	}
	if run3.ResumeFromStep != "" || run3.CheckpointRunID != "" {
		t.Fatalf("expected full rerun to have no resume state, got %+v", run3)
	}
}

func setupResumedRun(t *testing.T, store *Store, sourceKey string) (Ticket, Run, Run) {
	t.Helper()
	ticket, _, err := store.CreateTicket(t.Context(), NewTicket{
		Source:    "api",
		Repo:      "owner/repo",
		Title:     "Fix bug",
		Body:      "Please fix it",
		Agent:     "default",
		CreatedBy: "alice",
		SourceKey: sourceKey,
	})
	if err != nil {
		t.Fatal(err)
	}
	run1, err := store.QueueRun(t.Context(), ticket.ID, protocol.StepsHarness)
	if err != nil {
		t.Fatal(err)
	}
	claim1, err := store.ClaimRun(t.Context(), "runner-1", []string{protocol.StepsHarness}, store.now().Add(60_000_000_000), nil)
	if err != nil || claim1 == nil || claim1.Run.ID != run1.ID {
		t.Fatalf("claim1 = %+v, err = %v", claim1, err)
	}
	if _, _, err := store.CompleteRun(t.Context(), RunCompletion{
		RunID:      run1.ID,
		Status:     RunTimedOut,
		FailedStep: "review",
		Checkpoint: &protocol.Checkpoint{
			FailedStep: "review",
			HeadSHA:    "abc123",
			BaseSHA:    "000base123",
			BaseRef:    "origin/HEAD",
			Patch:      []byte("patch-bytes"),
		},
	}, func(Ticket, string) Transition {
		return Transition{State: StateFailed, Message: "step review failed"}
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Recover(t.Context(), ticket.ID, "alice", run1.ID, "review", "Runner capacity restored.", "Review the saved work."); err != nil {
		t.Fatal(err)
	}
	run2, err := store.QueueRun(t.Context(), ticket.ID, protocol.StepsHarness)
	if err != nil {
		t.Fatal(err)
	}
	if run2.ResumeFromStep != "review" || run2.CheckpointRunID != run1.ID {
		t.Fatalf("run2 = %+v, want resume from review/%s", run2, run1.ID)
	}
	claim2, err := store.ClaimRunWithRecoveryRefs(t.Context(), "runner-1", []string{protocol.StepsHarness}, store.now().Add(60_000_000_000), nil, true)
	if err != nil || claim2 == nil || claim2.Run.ID != run2.ID {
		t.Fatalf("claim2 = %+v, err = %v", claim2, err)
	}
	return ticket, run1, claim2.Run
}

func TestAssistedRecoveryPreservesSourceWhenNoReplacement(t *testing.T) {
	for _, status := range []string{RunFailed, RunTimedOut} {
		t.Run(status, func(t *testing.T) {
			store := openStore(t)
			ctx := t.Context()
			ticket, source, attempt := setupResumedRun(t, store, "api:preserve:"+status)
			now := store.now().Add(DefaultCheckpointRetention + time.Hour)
			store.SetClock(func() time.Time { return now })
			assertSaved := func() {
				t.Helper()
				cp, err := store.RunCheckpoint(ctx, source.ID)
				if err != nil || string(cp.Patch) != "patch-bytes" {
					t.Fatalf("reviewed source checkpoint = (%+v, %v)", cp, err)
				}
			}
			prune := func(want int64) {
				t.Helper()
				got, err := store.PruneRunBlobs(ctx, RetentionPolicy{})
				if err != nil || got.Checkpoints != want {
					t.Fatalf("PruneRunBlobs = (%+v, %v), want %d checkpoints pruned", got, err, want)
				}
			}
			prune(0)
			assertSaved() // An in-flight attempt still needs the old checkpoint.
			_, _, err := store.CompleteRun(ctx, RunCompletion{
				RunID: attempt.ID, Status: status, FailedStep: "checkout",
			}, completeTo(StateFailed))
			if err != nil {
				t.Fatal(err)
			}
			assertSaved()
			prune(0) // Retention starts again at the unsuccessful assisted attempt.
			assertSaved()
			if _, _, err := store.LatestCheckpoint(ctx, ticket.ID); !errors.Is(err, ErrNoCheckpoint) {
				t.Fatalf("LatestCheckpoint = %v; source must be available only as evidence", err)
			}
			plan, err := store.Recovery(ctx, ticket.ID)
			if err != nil || plan.Eligible || plan.Action != "investigate" || plan.RunID != attempt.ID ||
				plan.PreservedCheckpointRunID != source.ID {
				t.Fatalf("recovery plan = (%+v, %v), want investigation with original evidence", plan, err)
			}
			for _, id := range []string{source.ID, attempt.ID} {
				if _, err := store.Recover(ctx, ticket.ID, "alice", id, "review", "Rechecked the runner.", "Try review."); err == nil {
					t.Fatalf("second recovery was accepted for %q", id)
				}
			}
			now = now.Add(DefaultCheckpointRetention + time.Hour)
			prune(1)
			if _, err := store.RunCheckpoint(ctx, source.ID); !errors.Is(err, ErrNotFound) {
				t.Fatalf("checkpoint after retention = %v, want ErrNotFound", err)
			}
			plan, err = store.Recovery(ctx, ticket.ID)
			if err != nil || plan.Eligible || plan.Action != "investigate" || plan.PreservedCheckpointRunID != "" {
				t.Fatalf("recovery after retention = (%+v, %v), want investigation with no checkpoint", plan, err)
			}
		})
	}
}

func TestFailedAssistedRecoveryKeepsReplacementCheckpoint(t *testing.T) {
	store := openStore(t)
	ctx := t.Context()
	ticket, source, attempt := setupResumedRun(t, store, "api:replaced-checkpoint")
	replacement := &protocol.Checkpoint{
		FailedStep: "review", HeadSHA: "abc123", BaseSHA: "000base123",
		BaseRef: "origin/HEAD", Patch: []byte("replacement"),
	}
	_, _, err := store.CompleteRun(ctx, RunCompletion{
		RunID: attempt.ID, Status: RunTimedOut, FailedStep: "review", Checkpoint: replacement,
	}, completeTo(StateFailed))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.RunCheckpoint(ctx, source.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old checkpoint = %v, want ErrNotFound", err)
	}
	if id, cp, err := store.LatestCheckpoint(ctx, ticket.ID); err != nil || id != attempt.ID || string(cp.Patch) != "replacement" {
		t.Fatalf("new checkpoint = (%s, %+v, %v)", id, cp, err)
	}
	plan, err := store.Recovery(ctx, ticket.ID)
	if err != nil || plan.Eligible || plan.Action != "investigate" || plan.PreservedCheckpointRunID != "" {
		t.Fatalf("replacement recovery plan = (%+v, %v), want investigation without retrying the same step", plan, err)
	}
}

func TestResumedRunWithMidRunInputClearsCheckpointFields(t *testing.T) {
	store := openStore(t)
	ticket, _, run2 := setupResumedRun(t, store, "api:resume-mid-input")

	// New input arrives while the resumed run is in progress.
	if _, added, err := store.AddInput(t.Context(), ticket.ID, Input{
		Kind:      EntryComment,
		Author:    "bob",
		Body:      "Please also update docs.",
		SourceKey: "api:comment:1",
	}); err != nil || !added {
		t.Fatalf("AddInput = added:%v err:%v", added, err)
	}

	// The resumed run succeeds with a PRReady transition, which CompleteRun converts
	// to StateWorking because of the unconsumed mid-run input.
	updated, transitioned, err := store.CompleteRun(t.Context(), RunCompletion{
		RunID:  run2.ID,
		Status: RunSucceeded,
		Report: &protocol.Report{Outcome: protocol.OutcomePRReady, Summary: "Opened PR"},
	}, func(Ticket, string) Transition {
		return Transition{State: StatePRReady, PRNumber: 42, Message: "Opened PR"}
	})
	if err != nil || !transitioned {
		t.Fatalf("CompleteRun = transitioned:%v err:%v", transitioned, err)
	}
	if updated.State != StateWorking {
		t.Fatalf("updated.State = %q, want %q", updated.State, StateWorking)
	}

	// The follow-up run must not inherit the stale checkpoint fields from run1.
	run3, err := store.QueueRun(t.Context(), ticket.ID, protocol.StepsHarness)
	if err != nil {
		t.Fatal(err)
	}
	if run3.ResumeFromStep != "" || run3.CheckpointRunID != "" {
		t.Fatalf("follow-up run inherited stale checkpoint fields: ResumeFromStep=%q CheckpointRunID=%q", run3.ResumeFromStep, run3.CheckpointRunID)
	}
	claim3, err := store.ClaimRun(t.Context(), "runner-1", []string{protocol.StepsHarness}, store.now().Add(60_000_000_000), nil)
	if err != nil || claim3 == nil || claim3.Run.ID != run3.ID {
		t.Fatalf("claim3 = %+v, err = %v", claim3, err)
	}
	if claim3.Run.ResumeFromStep != "" || claim3.Run.CheckpointRunID != "" {
		t.Fatalf("claimed follow-up run inherited stale checkpoint fields: %+v", claim3.Run)
	}
}

func TestResumedRunCheckpointRetentionByCompletionStatus(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     string
		wantRetain bool
	}{
		{name: "succeeded clears", status: RunSucceeded, wantRetain: false},
		{name: "failed clears", status: RunFailed, wantRetain: false},
		{name: "timed out clears", status: RunTimedOut, wantRetain: false},
		{name: "interrupted retains", status: RunInterrupted, wantRetain: true},
		{name: "runner stopped retains", status: RunCancelled, wantRetain: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := openStore(t)
			ticket, run1, run2 := setupResumedRun(t, store, "api:status:"+tc.status)

			updated, transitioned, err := store.CompleteRun(t.Context(), RunCompletion{
				RunID:  run2.ID,
				Status: tc.status,
			}, func(Ticket, string) Transition {
				return Transition{State: StateWorking}
			})
			if err != nil || !transitioned || updated.State != StateWorking {
				t.Fatalf("CompleteRun = (%+v, %v, %v)", updated, transitioned, err)
			}

			run3, err := store.QueueRun(t.Context(), ticket.ID, protocol.StepsHarness)
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantRetain {
				if run3.ResumeFromStep != "review" || run3.CheckpointRunID != run1.ID {
					t.Fatalf("run3 = %+v, want retained resume from review/%s", run3, run1.ID)
				}
			} else {
				if run3.ResumeFromStep != "" || run3.CheckpointRunID != "" {
					t.Fatalf("run3 = %+v, want cleared resume fields", run3)
				}
			}
		})
	}

	t.Run("expired lease retains", func(t *testing.T) {
		store := openStore(t)
		now := store.now()
		store.SetClock(func() time.Time { return now })
		ticket, run1, _ := setupResumedRun(t, store, "api:status:expired")

		now = now.Add(120 * time.Second)
		expired, err := store.ExpireLeases(t.Context())
		if err != nil || expired != 1 {
			t.Fatalf("ExpireLeases = (%d, %v), want (1, nil)", expired, err)
		}

		run3, err := store.QueueRun(t.Context(), ticket.ID, protocol.StepsHarness)
		if err != nil {
			t.Fatal(err)
		}
		if run3.ResumeFromStep != "review" || run3.CheckpointRunID != run1.ID {
			t.Fatalf("run3 = %+v, want retained resume from review/%s", run3, run1.ID)
		}
	})
}

func TestStalePublishCheckpointIsNotReplayed(t *testing.T) {
	for _, tt := range []struct {
		name, failure string
		wantBlocked   bool
	}{
		{"branch moved", "step release: machinist: GitHub rejected the push: ! [rejected] HEAD -> job/branch (fetch first)", true},
		{"non fast forward", "GitHub rejected the push: ! [rejected] HEAD -> job/branch (non-fast-forward); remote: warning", true},
		{"transient", "GitHub rejected the push: fatal: remote temporarily unavailable", false},
		{"not a push", "test fixture says fetch first", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			store := openStore(t)
			ticket, _, err := store.CreateTicket(ctx, NewTicket{
				Source: "api", Repo: "another-owner/another-repo", Title: "Work", Body: "Work",
				Agent: "default", CreatedBy: "alice", SourceKey: "api:checkpoint-replay",
			})
			if err != nil {
				t.Fatal(err)
			}
			run, err := store.QueueRun(ctx, ticket.ID, protocol.StepsHarness)
			if err != nil {
				t.Fatal(err)
			}
			if claim, err := store.ClaimRun(ctx, "runner", []string{protocol.StepsHarness}, store.now().Add(time.Minute), nil); err != nil || claim == nil {
				t.Fatalf("claim = %+v, err = %v", claim, err)
			}
			cp := &protocol.Checkpoint{FailedStep: "release", HeadSHA: "abc", BaseRef: "origin/HEAD", BaseSHA: "def", Patch: []byte("saved work")}
			if _, _, err := store.CompleteRun(ctx, RunCompletion{
				RunID: run.ID, Status: RunFailed, FailedStep: "release", Checkpoint: cp,
				Stages: []protocol.StageResult{{Name: "release", Kind: "step", State: "failed", Error: tt.failure}},
			}, func(Ticket, string) Transition {
				return Transition{State: StateFailed, Message: tt.failure}
			}); err != nil {
				t.Fatal(err)
			}
			decision, err := store.Recovery(ctx, ticket.ID)
			want := "investigate"
			if tt.wantBlocked {
				want = "hold"
			}
			if err != nil || decision.Action != want || decision.Eligible {
				t.Fatalf("recovery = %+v, err = %v, want %s", decision, err, want)
			}
			if _, err := store.RerunFromStep(ctx, ticket.ID, "alice", "release"); !errors.Is(err, ErrRecoveryRequired) {
				t.Fatalf("unguarded checkpoint restart: %v", err)
			}
			got, err := store.Ticket(ctx, ticket.ID)
			if err != nil || got.State != StateFailed {
				t.Fatalf("ticket mutated: %+v, err = %v", got, err)
			}
			_, saved, err := store.LatestCheckpoint(ctx, ticket.ID)
			if err != nil || string(saved.Patch) != "saved work" {
				t.Fatalf("checkpoint not preserved: %+v, err = %v", saved, err)
			}
			if _, err = store.Rerun(ctx, ticket.ID, "alice"); !errors.Is(err, ErrRecoveryRequired) {
				t.Fatalf("unguarded full restart: %v", err)
			}
		})
	}
}

func TestWorkflowRejectionPreservesCheckpointAndRefusesBlindReruns(t *testing.T) {
	ctx := t.Context()
	store := openStore(t)
	ticket, _, err := store.CreateTicket(ctx, NewTicket{
		Source: "api", Repo: "independent-owner/another-repo", Title: "Change CI", Body: "Change CI",
		Agent: "default", CreatedBy: "alice", SourceKey: "api:workflow-denial",
	})
	if err != nil {
		t.Fatal(err)
	}
	run, err := store.QueueRun(ctx, ticket.ID, protocol.StepsHarness)
	if err != nil {
		t.Fatal(err)
	}
	if claim, err := store.ClaimRun(ctx, "runner", []string{protocol.StepsHarness}, store.now().Add(time.Minute), nil); err != nil || claim == nil {
		t.Fatalf("claim = %+v, err = %v", claim, err)
	}
	cp := &protocol.Checkpoint{FailedStep: "release", HeadSHA: "abc", BaseRef: "origin/HEAD", BaseSHA: "def", Patch: []byte("saved work")}
	if _, _, err := store.CompleteRun(ctx, RunCompletion{
		RunID: run.ID, Status: RunFailed, FailedStep: "release", Checkpoint: cp,
		Stages: []protocol.StageResult{{Name: "release", Kind: "step", State: RunFailed, Error: "command exited with status 2: machinist: GitHub rejected the push: ! [remote rejected] HEAD -> job/branch (refusing to allow a GitHub App to create or update workflow `.github/workflows/ci.yml` without `workflows` permission)"}},
	}, func(Ticket, string) Transition {
		return Transition{State: StateFailed}
	}); err != nil {
		t.Fatal(err)
	}
	if decision, err := store.Recovery(ctx, ticket.ID); err != nil || decision.Action != "hold" || decision.Eligible || decision.Reason != ErrWorkflowPublishDenied.Error() {
		t.Fatalf("workflow refusal should never offer an investigation job: decision=%+v err=%v", decision, err)
	}
	if _, err := store.Rerun(ctx, ticket.ID, "alice"); !errors.Is(err, ErrRecoveryRequired) {
		t.Fatalf("full rerun error = %v", err)
	}
	if _, err := store.RerunFromStep(ctx, ticket.ID, "alice", "release"); !errors.Is(err, ErrRecoveryRequired) {
		t.Fatalf("checkpoint rerun error = %v", err)
	}
	if got, err := store.Ticket(ctx, ticket.ID); err != nil || got.State != StateFailed {
		t.Fatalf("ticket mutated: %+v, err = %v", got, err)
	}
	if _, saved, err := store.LatestCheckpoint(ctx, ticket.ID); err != nil || string(saved.Patch) != "saved work" {
		t.Fatalf("checkpoint not preserved: %+v, err = %v", saved, err)
	}
	if _, err := store.Reply(ctx, ticket.ID, "alice", []Comment{{Body: "Revised scope: only change the documentation."}}); !errors.Is(err, ErrRecoveryRequired) {
		t.Fatalf("tracker reply must not restart a failed job: %v", err)
	}
}

func TestAssistedRecoveryBoundaries(t *testing.T) {
	store := openStore(t)
	ticket := createTicket(t, store, "api:recovery")
	run, err := store.QueueRun(t.Context(), ticket.ID, protocol.StepsHarness)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.ClaimRun(t.Context(), "runner", []string{protocol.StepsHarness}, store.now().Add(time.Minute), nil); err != nil {
		t.Fatal(err)
	}
	cp := &protocol.Checkpoint{FailedStep: "review", HeadSHA: "head", BaseSHA: "base", BaseRef: "origin/main", Patch: []byte("patch")}
	_, _, err = store.CompleteRun(t.Context(), RunCompletion{RunID: run.ID, Status: RunTimedOut, FailedStep: "review", Checkpoint: cp}, func(Ticket, string) Transition { return Transition{State: StateFailed} })
	if err != nil {
		t.Fatal(err)
	}
	decision, err := store.Recovery(t.Context(), ticket.ID)
	if err != nil || !decision.Eligible || decision.RunID != run.ID {
		t.Fatalf("decision=%+v err=%v", decision, err)
	}

	for _, tc := range []struct {
		change, undo, reason string
		undoArgs             []any
	}{
		{`UPDATE tickets SET pr_number=42 WHERE id=?`, `UPDATE tickets SET pr_number=NULL WHERE id=?`, "pull request", nil},
		{`UPDATE run_checkpoints SET head_sha=base_sha,patch=NULL WHERE run=?`, `UPDATE run_checkpoints SET head_sha='head',patch=? WHERE run=?`, "no recoverable changes", []any{[]byte("patch")}},
		{`UPDATE runs SET status='failed' WHERE id=?`, `UPDATE runs SET status='timed_out' WHERE id=?`, "not a trusted timeout", nil},
		{`UPDATE runs SET resume_from_step='review' WHERE id=?`, `UPDATE runs SET resume_from_step='' WHERE id=?`, "already been resumed", nil},
	} {
		id := run.ID
		if strings.Contains(tc.change, "tickets SET") {
			id = ticket.ID
		}
		if _, err := store.q().ExecContext(t.Context(), tc.change, id); err != nil {
			t.Fatal(err)
		}
		held, err := store.Recovery(t.Context(), ticket.ID)
		if err != nil || held.Eligible || !strings.Contains(held.Reason, tc.reason) {
			t.Fatalf("held=%+v err=%v", held, err)
		}
		if _, err := store.q().ExecContext(t.Context(), tc.undo, append(tc.undoArgs, id)...); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = store.Recover(t.Context(), ticket.ID, "alice", "stale", "review", "Increased timeout", "Continue review"); err == nil {
		t.Fatal("accepted stale run")
	}
	if _, err = store.Recover(t.Context(), ticket.ID, "alice", run.ID, "review", "", "Continue review"); err == nil {
		t.Fatal("accepted empty attestation")
	}
	if _, err = store.Recover(t.Context(), ticket.ID, "alice", run.ID, "review", "Increased timeout", "Continue review"); err != nil {
		t.Fatal(err)
	}
	instruction, err := store.RecoveryInstruction(t.Context(), ticket.ID, run.ID)
	if err != nil || !strings.Contains(instruction, "Increased timeout") {
		t.Fatalf("instruction=%q err=%v", instruction, err)
	}
	entries, err := store.Entries(t.Context(), ticket.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(RenderLog(entries), "Increased timeout") {
		t.Fatal("instruction leaked into normal log")
	}
	other, err := store.RecoveryInstruction(t.Context(), ticket.ID, "other")
	if err != nil || other != "" {
		t.Fatalf("unrelated instruction=%q err=%v", other, err)
	}
}
