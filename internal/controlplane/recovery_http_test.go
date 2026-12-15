package controlplane

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/owainlewis/machinist/internal/factory"
	"github.com/owainlewis/machinist/internal/protocol"
	"github.com/owainlewis/machinist/internal/runner"
	"github.com/owainlewis/machinist/internal/tickets"
)

func TestAssistedRecoveryHTTPKeepsCheckpointAndReviewedInstruction(t *testing.T) {
	f := newFixture(t)
	loaded := &factory.Factory{Presets: map[string]factory.Preset{
		"default": {Name: "default", Steps: []runner.Step{
			{Name: "checkout", Run: "true"}, {Name: "implement", Run: "true"}, {Name: "review", Run: "true"},
		}},
	}}
	f.server.factory = loaded
	f.server.engine.Factory = loaded
	ticket := f.assign(t, "recover-1")
	tick := func() {
		t.Helper()
		if err := f.server.engine.Tick(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	assign := func() *runner.RunRequest {
		t.Helper()
		tick()
		run, err := f.server.engine.Assign(t.Context(), "runner-1", []string{protocol.StepsHarness}, nil, false)
		if err != nil || run == nil {
			t.Fatalf("assign run = %v: %v", run, err)
		}
		return run
	}
	run := assign()
	cp := &protocol.Checkpoint{FailedStep: "review", HeadSHA: "2222222", BaseSHA: "1111111", BaseRef: "refs/remotes/origin/main", Patch: []byte("saved patch")}
	completion := protocol.Completion{State: tickets.RunTimedOut, FailedStep: "review", Error: "step review exceeded timeout", Checkpoint: cp}
	if res, body := f.call(t, http.MethodPost, "/api/v1/runs/"+run.RunID+"/complete", f.token, completion); res.StatusCode != http.StatusNoContent {
		t.Fatalf("complete status=%d: %s", res.StatusCode, body)
	}
	path := "/api/v1/tickets/" + ticket.ID
	res, body := f.call(t, http.MethodGet, path, f.token, nil)
	var got struct {
		Recovery tickets.Recovery `json:"recovery"`
	}
	if res.StatusCode != http.StatusOK || json.Unmarshal(body, &got) != nil || !got.Recovery.Eligible || got.Recovery.RunID != run.RunID {
		t.Fatalf("unexpected recovery detail: status=%d body=%s", res.StatusCode, body)
	}
	held, heldBody := f.call(t, http.MethodPost, path+"/rerun", f.token, map[string]bool{"bulk": true})
	if held.StatusCode != http.StatusConflict || !strings.Contains(string(heldBody), "individual recovery review") {
		t.Fatalf("bulk submission bypassed the held state: %d %s", held.StatusCode, heldBody)
	}
	request := map[string]string{
		"from_step": "review", "recovery_run_id": run.RunID,
		"recovery_note":        "Runner is back after the interruption.",
		"recovery_instruction": "Review only the restored fixture change.",
	}
	res, body = f.call(t, http.MethodPost, path+"/rerun", f.token, request)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("explicit assisted recovery status=%d: %s", res.StatusCode, body)
	}
	res, _ = f.call(t, http.MethodPost, path+"/rerun", f.token, request)
	if res.StatusCode < 400 {
		t.Fatalf("recovery accepted a duplicate click: %d", res.StatusCode)
	}
	resumed := assign()
	if resumed.ResumeFromStep != "review" || resumed.Checkpoint == nil ||
		string(resumed.Checkpoint.Patch) != "saved patch" || !resumed.VerifyRecoveryRefs ||
		!strings.Contains(resumed.Prompt, request["recovery_instruction"]) {
		t.Fatal("resumed assignment did not preserve the reviewed instruction and checkpoint")
	}
}
