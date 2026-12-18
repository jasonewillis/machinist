package tickets

import (
	"fmt"
	"testing"
)

// The Board's Failed column shows every failed job, so failed jobs are
// returned in full and never count toward the capped Done column.
func TestListBoardTicketsReturnsEveryFailedJob(t *testing.T) {
	store := openStore(t)
	for i := range 3 {
		ticket := createTicket(t, store, fmt.Sprintf("api:failed:%d", i))
		if _, _, err := store.Apply(t.Context(), ticket.ID, StateWorking, Transition{State: StateFailed}); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 2 {
		ticket := createTicket(t, store, fmt.Sprintf("api:done:%d", i))
		if _, _, err := store.Apply(t.Context(), ticket.ID, StateWorking, Transition{State: StateDone}); err != nil {
			t.Fatal(err)
		}
	}
	page, err := store.ListBoardTickets(t.Context(), TicketFilter{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	failed, done := 0, 0
	for _, ticket := range page.Tickets {
		switch ticket.State {
		case StateFailed:
			failed++
		case StateDone:
			done++
		}
	}
	if failed != 3 || done != 1 {
		t.Fatalf("failed=%d done=%d, want all 3 failed and 1 done", failed, done)
	}
	if page.DoneTotal == nil || *page.DoneTotal != 2 {
		t.Fatalf("DoneTotal = %v, want 2 (failed jobs are not Done)", page.DoneTotal)
	}
}
