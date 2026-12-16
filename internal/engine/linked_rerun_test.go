package engine

import (
	"context"
	"testing"

	"github.com/owainlewis/machinist/internal/tickets"
)

func TestLinkedRerunDispatchStopsBeforeRunnerToken(t *testing.T) {
	e, github, ticket := jobWithOpenPR(t)
	_, err := e.Store.Rerun(t.Context(), ticket.ID, "older caller")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	reads := 0
	e.VerifyLinkedPR = func(_ context.Context, linked tickets.Ticket) error {
		reads++
		if linked.ID != ticket.ID || linked.PRNumber != 42 {
			t.Fatalf("wrong PR %+v", linked)
		}
		return tickets.ErrAlreadyShipped
	}
	tokenCalls := 0
	e.GitHubToken = func(context.Context, string) (string, error) { tokenCalls++; return "", nil }
	req, err := e.Assign(t.Context(), "older-runner", []string{"steps"}, nil, false)
	if err != nil || req != nil || reads != 1 || tokenCalls != 0 {
		t.Fatalf("request=%v err=%v reads=%d tokens=%d", req, err, reads, tokenCalls)
	}
	runs, err := e.Store.Runs(t.Context(), ticket.ID)
	if err != nil || len(runs) != 2 || runs[1].Status != tickets.RunCancelled || runs[0].Status != tickets.RunSucceeded {
		t.Fatalf("attempt not withdrawn: %v %v", runs, err)
	}
	got := ticketOf(t, e, ticket.ID)
	if got.State != tickets.StatePRReady || got.PRNumber != 42 {
		t.Fatalf("delivery history changed: %+v", got)
	}
	github.pr.Merged = true
	checkPRs(t, e)
	if got = ticketOf(t, e, ticket.ID); got.State != tickets.StateDone || got.PRState != tickets.PRMerged {
		t.Fatalf("canonical watcher did not reconcile: %+v", got)
	}
}

func TestLegacyRerunOnOpenPRIsNotAContinuation(t *testing.T) {
	for _, reply := range []bool{false, true} {
		name := "ordinary legacy rerun"
		if reply {
			name = "explicit same PR reply"
		}
		t.Run(name, func(t *testing.T) {
			e, _, ticket := jobWithOpenPR(t)
			var err error
			if reply {
				_, err = e.Store.Reply(t.Context(), ticket.ID, "alice", []tickets.Comment{{Body: "Review requested a controlled follow-up on this PR."}})
			} else {
				_, err = e.Store.Rerun(t.Context(), ticket.ID, "alice")
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := e.Tick(t.Context()); err != nil {
				t.Fatal(err)
			}
			e.VerifyLinkedPR = func(context.Context, tickets.Ticket) error { return nil }
			req, err := e.Assign(t.Context(), "older-runner", []string{"steps"}, nil, false)
			if err != nil || (req != nil) != reply {
				t.Fatalf("request=%+v err=%v", req, err)
			}
		})
	}
}

func TestLinkedRerunChecksClaimGenerationAfterRemoteLookup(t *testing.T) {
	e, _, ticket := jobWithOpenPR(t)
	_, err := e.Store.Reply(t.Context(), ticket.ID, "alice", []tickets.Comment{{Body: "Explicitly continue the same PR"}})
	if err != nil {
		t.Fatal(err)
	}
	e.VerifyLinkedPR = func(ctx context.Context, tkt tickets.Ticket) error {
		_, _, err := e.Store.Apply(ctx, tkt.ID, tickets.StateWorking, tickets.Transition{State: tickets.StateWorking, PRNumber: 43})
		return err
	}
	tokenCalls := 0
	e.GitHubToken = func(context.Context, string) (string, error) { tokenCalls++; return "", nil }
	if err := e.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	req, err := e.Assign(t.Context(), "runner-1", []string{"steps"}, nil, false)
	if req != nil || err != nil || tokenCalls != 0 {
		t.Fatalf("stale claim: request=%v error=%v token requests=%d", req, err, tokenCalls)
	}
	got := ticketOf(t, e, ticket.ID)
	if got.PRNumber != 43 || got.State != tickets.StateWorking {
		t.Fatalf("new generation was overwritten: %+v", got)
	}
}
