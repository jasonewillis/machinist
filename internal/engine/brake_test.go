package engine

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAssignBrakeKeepsJobsQueued(t *testing.T) {
	brake := filepath.Join(t.TempDir(), "factory-stop")
	old := brakeFile
	brakeFile = brake
	t.Cleanup(func() { brakeFile = old })

	e := newEngine(t)
	newTicket(t, e, "web")
	if err := os.WriteFile(brake, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	request, err := e.Assign(t.Context(), "runner-1", []string{"steps"}, nil, false)
	if err != nil || request != nil {
		t.Fatalf("braked: request = %v, err = %v", request, err)
	}

	// Brake released: the same job is still waiting and is handed out.
	if err := os.Remove(brake); err != nil {
		t.Fatal(err)
	}
	assignRun(t, e)
}
