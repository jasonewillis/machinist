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
	for _, action := range []any{nil, map[string]bool{"bulk": true}, map[string]string{"from_step": "review"}} {
		for _, endpoint := range []string{path, "/machinist/jobs/" + ticket.ID} {
			held, heldBody := f.call(t, http.MethodPost, endpoint+"/rerun", f.token, action)
			if held.StatusCode != http.StatusConflict || !strings.Contains(string(heldBody), "individual recovery review") {
				t.Fatalf("generic recovery request %#v: %d %s", action, held.StatusCode, heldBody)
			}
		}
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
	tick()
	poll := func(kind string, recoveryRefs bool) (*http.Response, []byte) {
		t.Helper()
		return f.call(t, http.MethodPost, "/api/v1/runners/poll", f.token, protocol.PollRequest{
			Kind: kind, Harnesses: []string{protocol.StepsHarness}, VerifyRecoveryRefs: recoveryRefs,
		})
	}
	for _, kind := range []string{"", "local", "docker", "kubernetes"} {
		// A daemon's container transport is not evidence about its image.
		result, payload := poll(kind, kind == "docker" || kind == "kubernetes")
		if result.StatusCode != http.StatusNoContent {
			t.Fatalf("incompatible %q runner: poll = %d, %s", kind, result.StatusCode, payload)
		}
	}
	ordinary := f.assign(t, "ordinary-job")
	tick()
	res, body = poll("local", false)
	var regular runner.RunRequest
	if res.StatusCode != http.StatusOK || json.Unmarshal(body, &regular) != nil || regular.TicketID != ordinary.ID || regular.VerifyRecoveryRefs {
		t.Fatalf("old local runner must still be offered ordinary work: %d %s", res.StatusCode, body)
	}

	res, body = poll("local", true)
	var resumed runner.RunRequest
	if res.StatusCode != http.StatusOK || json.Unmarshal(body, &resumed) != nil || resumed.TicketID != ticket.ID {
		t.Fatalf("compatible local recovery poll = %d %s", res.StatusCode, body)
	}
	if resumed.ResumeFromStep != "review" || resumed.Checkpoint == nil ||
		string(resumed.Checkpoint.Patch) != "saved patch" || !resumed.VerifyRecoveryRefs ||
		!strings.Contains(resumed.Prompt, request["recovery_instruction"]) {
		t.Fatal("resumed assignment did not preserve the reviewed instruction and checkpoint")
	}
	// The compatible runner stopped at ref verification before restoring
	// anything. This is a recorded outcome, not a reason to lose the old work.
	stopped := protocol.Completion{State: tickets.RunFailed, FailedStep: "checkout", Error: "the saved checkout no longer matches"}
	if res, body := f.call(t, http.MethodPost, "/api/v1/runs/"+resumed.RunID+"/complete", f.token, stopped); res.StatusCode != http.StatusNoContent {
		t.Fatalf("complete stopped recovery: status=%d: %s", res.StatusCode, body)
	}
	res, body = f.call(t, http.MethodGet, path, f.token, nil)
	var recoveryDetail struct {
		Recovery tickets.Recovery `json:"recovery"`
		Runs     []tickets.Run    `json:"runs"`
	}
	if res.StatusCode != http.StatusOK || json.Unmarshal(body, &recoveryDetail) != nil ||
		recoveryDetail.Recovery.Action != "investigate" || recoveryDetail.Recovery.Eligible ||
		recoveryDetail.Recovery.RunID != resumed.RunID || recoveryDetail.Recovery.PreservedCheckpointRunID != run.RunID ||
		len(recoveryDetail.Runs) != 2 || !recoveryDetail.Runs[0].Checkpoint || recoveryDetail.Runs[1].Checkpoint {
		t.Fatalf("failed assisted recovery should show historical evidence only: %d %s", res.StatusCode, body)
	}
	res, body = f.call(t, http.MethodPost, path+"/rerun", f.token, request)
	if res.StatusCode < 400 {
		t.Fatalf("old recovery attempt was accepted: %d %s", res.StatusCode, body)
	}
	tick()
	if result, payload := poll("local", true); result.StatusCode != http.StatusNoContent {
		t.Fatalf("unexpected job after refusing replay of old source: %d %s", result.StatusCode, payload)
	}

}
