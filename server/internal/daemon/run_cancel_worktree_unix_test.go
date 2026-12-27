//go:build !windows

package daemon

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestPrunedWorktreeRunFinalizesOffTheSlot prunes a run inherited from a
// project-local worktree while another holder keeps the repository's git
// lock, so the worktree's Finalize cannot start its Git section. The slot
// must still come back within 2 s, with the CLI's process group gone. The
// cancel ack waits for Finalize and carries the branch it delivered, so the
// recovery path still names where the agent's work went.
func TestPrunedWorktreeRunFinalizesOffTheSlot(t *testing.T) {
	f := startPrunedWorktreeRun(t, 0)
	d, s, repo, unlock := f.d, f.s, f.repo, f.unlock

	// Finalize is still waiting, so the ack, which reports its outcome, must too.
	select {
	case <-s.acked:
		t.Fatal("cancel ack sent before the worktree was finalized")
	case <-time.After(300 * time.Millisecond):
	}
	shutdownCtx, stop := context.WithCancel(context.Background())
	defer stop()
	shutdownDone := make(chan error, 1)
	go func() { shutdownDone <- d.pollLoop(shutdownCtx, nil) }()
	stop()
	select {
	case err := <-shutdownDone:
		unlock()
		d.cancelSettles.Wait()
		t.Fatalf("production poll loop finished shutdown while the pruned worktree was still finalizing: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if d.trySetClaimBarrier() {
		d.releaseClaimBarrier()
		t.Error("auto-update acquired the production restart barrier while worktree finalization was pending")
	}
	if got := d.tryBeginServerUpdate(context.Background()); got == serverUpdateAcquired {
		d.releaseClaimBarrier()
		d.updating.Store(false)
		t.Error("server update acquired the production restart barrier while worktree finalization was pending")
	}
	releasedAt := time.Now()
	unlock()
	select {
	case at := <-s.acked:
		t.Logf("cancel ack %s after the git lock was released", at.Sub(releasedAt))
	case <-time.After(15 * time.Second):
		t.Fatal("cancel ack never sent after the git lock was released")
	}
	select {
	case <-shutdownDone:
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown did not complete after cancellation settled")
	}

	var ack map[string]any
	body, _ := s.ackBody.Load().(string)
	if err := json.Unmarshal([]byte(body), &ack); err != nil {
		t.Fatalf("cancel ack body %q: %v", body, err)
	}
	branch, _ := ack["branch_name"].(string)
	if branch == "" {
		t.Fatalf("cancel ack carries no branch: %s", body)
	}
	if out, err := exec.Command("git", "-C", repo, "cat-file", "-e", "refs/heads/"+branch+":partial.txt").CombinedOutput(); err != nil {
		t.Fatalf("branch %q does not hold the agent's partial work: %v\n%s", branch, err, out)
	}
	if out, err := exec.Command("git", "-C", repo, "rev-parse", "--verify", "refs/heads/"+branch).CombinedOutput(); err != nil {
		t.Fatalf("ack names branch %q, which the repository lacks: %v\n%s", branch, err, out)
	}
	if out, _ := exec.Command("git", "-C", repo, "worktree", "list").CombinedOutput(); strings.Count(strings.TrimSpace(string(out)), "\n") != 0 {
		t.Fatalf("task worktree still registered after Finalize:\n%s", out)
	}
}

// prunedWorktreeRun is a pruned run whose project-local worktree cannot
// finalize: another holder keeps the repository's git lock. Its slot is back.
type prunedWorktreeRun struct {
	d        *Daemon
	s        *runCancelServer
	repo     string
	taskTree string
	unlock   func()
}

// startPrunedWorktreeRun runs the production handleTask with the fake Claude
// on a real repository, leaves partial work in the task worktree, takes the
// repository's worktree lock from another file description, prunes the run
// and checks the slot comes back within 2 s with the CLI's process group gone.
func startPrunedWorktreeRun(t *testing.T, ackWait time.Duration) prunedWorktreeRun {
	t.Helper()
	const taskID = "33333333-4444-4555-8666-777777777777"
	const runtimeID = "rt-worktree"
	const daemonID = "daemon-worktree"
	s := newRunCancelServer(t, taskID, ackWait)

	repo := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "init"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	ref, _ := json.Marshal(localDirectoryRef{LocalPath: repo, DaemonID: daemonID, ExecutionMode: "worktree"})

	pidFile := filepath.Join(t.TempDir(), "pids")
	d := New(Config{
		ServerBaseURL:  s.srv.URL,
		WorkspacesRoot: t.TempDir(),
		DaemonID:       daemonID,
		Agents:         map[string]AgentEntry{"claude": {Path: writeFakeClaude(t, pidFile, false)}},
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	d.executionEnvironmentCommand = nil
	d.cancelPollInterval = time.Hour
	d.runtimeIndex = map[string]Runtime{runtimeID: {ID: runtimeID, Provider: "claude"}}
	conn := s.connect(t, d, runtimeID)

	slotFreed := make(chan time.Time, 1)
	go func() {
		defer func() { slotFreed <- time.Now() }()
		d.handleTask(context.Background(), Task{
			ID: taskID, WorkspaceID: "ws-worktree", RuntimeID: runtimeID, IssueID: "issue-worktree",
			AgentID: "agent-worktree", Agent: &AgentData{ID: "agent-worktree", Name: "worktree"}, AuthToken: "mat_test",
			ProjectResources: []ProjectResourceData{{ID: "r1", ResourceType: localDirectoryResourceType, ResourceRef: ref}},
		}, 0)
	}()
	leader, child := readStubbornPIDs(t, pidFile)
	t.Cleanup(func() {
		_ = syscall.Kill(-leader, syscall.SIGKILL)
		_ = syscall.Kill(child, syscall.SIGKILL)
	})

	// The agent leaves work in its task worktree, so Finalize has a branch
	// to deliver.
	out, err := exec.Command("git", "-C", repo, "worktree", "list", "--porcelain").CombinedOutput()
	if err != nil {
		t.Fatalf("git worktree list: %v\n%s", err, out)
	}
	var taskTree string
	for _, line := range strings.Split(string(out), "\n") {
		if p, ok := strings.CutPrefix(line, "worktree "); ok && p != repo {
			if real, _ := filepath.EvalSymlinks(repo); p != real {
				taskTree = p
			}
		}
	}
	if taskTree == "" {
		t.Fatalf("no task worktree registered:\n%s", out)
	}
	if err := os.WriteFile(filepath.Join(taskTree, "partial.txt"), []byte("partial work\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// The run's worktree is in place; now another task holds the repository.
	lock, err := os.OpenFile(filepath.Join(repo, ".git", "multica-worktree.lock"), os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	locked := true
	unlock := func() {
		if locked {
			locked = false
			_ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
			_ = lock.Close()
		}
	}
	t.Cleanup(unlock)
	// A Finalize the settle stopped waiting for still runs Git on the
	// repository; let it finish before TempDir deletes the repository. This
	// runs after the test's own cleanups (which release any Git stall) and
	// before the repository's TempDir is removed.
	t.Cleanup(func() {
		unlock()
		d.worktreeFinalizers.Wait()
	})

	s.status.Store("cancelled")
	sentAt := sendRunCancel(t, conn, runtimeID, taskID)
	select {
	case at := <-slotFreed:
		if !processGone(leader) || !processGone(child) {
			t.Fatal("slot came back while the CLI's process group still ran")
		}
		t.Logf("slot back %s after daemon.run.cancel with the git lock held", at.Sub(sentAt))
	case <-time.After(time.Until(sentAt.Add(2 * time.Second))):
		t.Fatal("slot not reclaimed within 2s while Finalize waited on the git lock")
	}

	return prunedWorktreeRun{d: d, s: s, repo: repo, taskTree: taskTree, unlock: unlock}
}
