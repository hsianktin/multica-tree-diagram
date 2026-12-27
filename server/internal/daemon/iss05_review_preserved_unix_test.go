//go:build !windows

package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIndependentReviewPreservedWorktreeSurvivesLateUnlock(t *testing.T) {
	previousWait := worktreeFinalizeWait
	worktreeFinalizeWait = 300 * time.Millisecond
	t.Cleanup(func() { worktreeFinalizeWait = previousWait })

	f := startPrunedWorktreeRun(t, 0)
	select {
	case <-f.s.acked:
	case <-time.After(3 * time.Second):
		t.Fatal("cancel acknowledgement did not arrive after finalize wait expired")
	}
	f.d.cancelSettles.Wait()
	body, _ := f.s.ackBody.Load().(string)
	if !strings.Contains(body, f.taskTree) || !strings.Contains(body, "local_directory_error") {
		t.Fatalf("cancel acknowledgement lacks the preserved worktree: %s", body)
	}
	path := filepath.Join(f.taskTree, "partial.txt")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("missing partial work at acknowledgement: %v", err)
	}
	f.unlock()
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("acknowledged recovery path disappeared after unlock: %v; ack: %s", err, body)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
