package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestApprovalPreviewCLI(t *testing.T) {
	snapshot := `{"repository":"team/repo","policy":{"version":"v1"},"prs":[{"number":1}]}`
	var stdout, stderr bytes.Buffer
	if code := Execute(t.Context(), []string{"approval-preview"}, strings.NewReader(snapshot), &stdout, &stderr, "test"); code != 0 {
		t.Fatalf("exit %d: %s", code, &stderr)
	}
	if !strings.Contains(stdout.String(), `"mode": "report_only"`) || !strings.Contains(stdout.String(), `"blocked": 1`) {
		t.Fatalf("unexpected output: %s", &stdout)
	}
	for _, invalid := range []string{snapshot + "{}", `{"repository":"team/repo","policy":{"version":"v1"},"merge":true}`} {
		stdout.Reset()
		stderr.Reset()
		if code := Execute(t.Context(), []string{"approval-preview"}, strings.NewReader(invalid), &stdout, &stderr, "test"); code == 0 || stdout.Len() != 0 {
			t.Fatalf("invalid snapshot produced a report: %s", &stdout)
		}
	}
}

func TestApprovalRecheckCLI(t *testing.T) {
	input := `{"shown":{"repository":"team/repo","policy":{"version":"v1"},"prs":[{"number":1}]},"current":{"repository":"team/repo","policy":{"version":"v1"},"prs":[{"number":1}]},"selected":[1]}`
	var stdout, stderr bytes.Buffer
	args := []string{"approval-preview", "recheck"}
	if code := Execute(t.Context(), args, strings.NewReader(input), &stdout, &stderr, "test"); code != 0 {
		t.Fatalf("exit %d: %s", code, &stderr)
	}
	if !strings.Contains(stdout.String(), `"still_eligible": false`) || !strings.Contains(stdout.String(), `"reason": "not_eligible_in_shown_snapshot"`) {
		t.Fatalf("unexpected output: %s", &stdout)
	}
	stdout.Reset()
	stderr.Reset()
	if code := Execute(t.Context(), args, strings.NewReader(input+"{}"), &stdout, &stderr, "test"); code == 0 || stdout.Len() != 0 {
		t.Fatalf("invalid recheck produced a report: %s", &stdout)
	}
}
