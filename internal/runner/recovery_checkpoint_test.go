package runner

import (
	"strings"
	"testing"

	"github.com/owainlewis/machinist/internal/protocol"
)

func TestAssistedRecoveryChecksBaseAndHeadBeforeReplay(t *testing.T) {
	dir := t.TempDir()
	runTestGit(t, dir, "init", "-b", "main")
	runTestGit(t, dir, "remote", "add", "origin", dir)
	runTestGit(t, dir, "commit", "--allow-empty", "-m", "base")
	base := runTestGit(t, dir, "rev-parse", "HEAD")
	runTestGit(t, dir, "branch", "saved-base", base)
	runTestGit(t, dir, "commit", "--allow-empty", "-m", "saved job work")
	head := runTestGit(t, dir, "rev-parse", "HEAD")
	ws := Workspace{Directory: dir}
	cp := &protocol.Checkpoint{HeadSHA: head, BaseSHA: base, BaseRef: "refs/heads/saved-base"}
	if err := verifyRecoveryCheckout(t.Context(), ws, cp); err != nil {
		t.Fatalf("exact saved head: %v", err)
	}
	runTestGit(t, dir, "branch", "-f", "saved-base", head)
	if err := verifyRecoveryCheckout(t.Context(), ws, cp); err == nil || !strings.Contains(err.Error(), "base moved") {
		t.Fatalf("changed base should stop recovery, got %v", err)
	}
	runTestGit(t, dir, "branch", "-f", "saved-base", base)
	runTestGit(t, dir, "commit", "--allow-empty", "-m", "different job work")
	if err := verifyRecoveryCheckout(t.Context(), ws, cp); err == nil || !strings.Contains(err.Error(), "different head") {
		t.Fatalf("outside branch work should stop recovery, got %v", err)
	}
	runTestGit(t, dir, "switch", "--detach", base)
	if err := verifyRecoveryCheckout(t.Context(), ws, cp); err == nil || !strings.Contains(err.Error(), "no replayable patch") {
		t.Fatalf("a missing commit patch should stop recovery, got %v", err)
	}
	cp.Patch = []byte("test marker; this unit test verifies only refs")
	if err := verifyRecoveryCheckout(t.Context(), ws, cp); err != nil {
		t.Fatalf("unchanged checkout base with a saved patch: %v", err)
	}
}
