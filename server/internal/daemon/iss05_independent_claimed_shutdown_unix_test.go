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

// A Git clean filter can hold Finalize in git add well after it has acquired
// the repository lock. Shutdown still needs to report a usable work pointer.
func TestIndependentReviewShutdownAcknowledgesClaimedSlowFinalizer(t *testing.T) {
	f := startPrunedWorktreeRun(t, 0)
	gate := t.TempDir()
	started := filepath.Join(gate, "started")
	release := filepath.Join(gate, "release")
	filter := filepath.Join(gate, "clean-filter")
	t.Setenv("ISS05_REVIEW_FILTER_STARTED", started)
	t.Setenv("ISS05_REVIEW_FILTER_RELEASE", release)
	if err := os.WriteFile(filter, []byte(`#!/bin/sh
touch "$ISS05_REVIEW_FILTER_STARTED"
while [ ! -e "$ISS05_REVIEW_FILTER_RELEASE" ]; do sleep 0.02; done
exec cat
`), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, config := range [][]string{
		{"filter.iss05-review.clean", filter},
		{"filter.iss05-review.required", "true"},
	} {
		out, err := exec.Command("git", "-C", f.repo, "config", config[0], config[1]).CombinedOutput()
		if err != nil {
			t.Fatalf("configure Git clean filter: %v\n%s", err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(f.taskTree, ".gitattributes"), []byte("partial.txt filter=iss05-review\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.WriteFile(release, nil, 0o644); err != nil {
			t.Error(err)
			return
		}
		f.d.cancelSettles.Wait()
		// The pinned Finalize finishes its commit after the settle; let it
		// end while the filter's environment is still set.
		f.d.worktreeFinalizers.Wait()
	})
	f.unlock()

	for until := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(until) {
			t.Fatal("Git clean filter did not start during finalization")
		}
	}

	f.d.shutdownDrainBudget = 100 * time.Millisecond
	begin := time.Now()
	f.d.drainForShutdown(&sync.WaitGroup{})
	select {
	case <-f.s.acked:
	default:
		t.Fatalf("shutdown finished after %s with no cancel ack while the claimed finalizer waited in a Git clean filter", time.Since(begin))
	}
}
