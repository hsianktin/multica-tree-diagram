//go:build !windows

package daemon

import (
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestReviewShutdownPublishesRecoveryWhileGitHoldsLock(t *testing.T) {
	f := startPrunedWorktreeRun(t, 0)
	hold := t.TempDir()
	t.Setenv("ISS05_REVIEW_GATE", hold)
	filter := filepath.Join(hold, "clean")
	if err := os.WriteFile(filter, []byte(`#!/bin/sh
touch "$ISS05_REVIEW_GATE/entered"
while [ ! -e "$ISS05_REVIEW_GATE/proceed" ]; do sleep .05; done
cat
`), 0755); err != nil {
		t.Fatal(err)
	}
	// Let Git resume and wait for Finalize itself, not only the settle,
	// before t.Setenv restores ISS05_REVIEW_GATE: a filter Git spawns after
	// the restore would poll "/proceed" and never return.
	defer func() {
		_ = os.WriteFile(filepath.Join(hold, "proceed"), nil, 0600)
		f.unlock()
		f.d.cancelSettles.Wait()
		f.d.worktreeFinalizers.Wait()
	}()
	for _, args := range [][]string{
		{"config", "filter.iss05review.clean", filter},
		{"config", "filter.iss05review.required", "true"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", f.repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(f.repo, ".git", "info", "attributes"), []byte("partial.txt filter=iss05review\n"), 0644); err != nil {
		t.Fatal(err)
	}
	f.unlock()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(hold, "entered")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Git filter did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.d.shutdownDrainBudget = 50 * time.Millisecond
	started := time.Now()
	f.d.drainForShutdown(&sync.WaitGroup{})
	select {
	case <-f.s.acked:
		t.Logf("recovery acknowledgement sent before shutdown drained in %s", time.Since(started))
	default:
		t.Errorf("shutdown drain returned after %s with no recovery acknowledgement; Git was still finalizing the pruned worktree", time.Since(started))
	}
}
