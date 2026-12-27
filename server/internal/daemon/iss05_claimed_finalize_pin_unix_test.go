//go:build !windows

package daemon

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

// TestShutdownPinsClaimedWorktreeUntilGitResumes stalls a pruned run's
// Finalize inside `git add` (a clean filter) after it has taken the
// repository lock, then shuts down with a short drain budget. Shutdown must
// publish the preserved worktree before it returns, and that worktree must
// stay registered and hold partial.txt after Git resumes and Finalize ends.
func TestShutdownPinsClaimedWorktreeUntilGitResumes(t *testing.T) {
	f := startPrunedWorktreeRun(t, 0)
	gate := t.TempDir()
	t.Setenv("ISS05_PIN_GATE", gate)
	filter := filepath.Join(gate, "clean")
	if err := os.WriteFile(filter, []byte(`#!/bin/sh
touch "$ISS05_PIN_GATE/entered"
while [ ! -e "$ISS05_PIN_GATE/proceed" ]; do sleep .02; done
exec cat
`), 0o755); err != nil {
		t.Fatal(err)
	}
	proceed := func() { _ = os.WriteFile(filepath.Join(gate, "proceed"), nil, 0o600) }
	t.Cleanup(proceed)
	for _, args := range [][]string{
		{"config", "filter.iss05pin.clean", filter},
		{"config", "filter.iss05pin.required", "true"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", f.repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(f.repo, ".git", "info", "attributes"), []byte("partial.txt filter=iss05pin\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.unlock()
	for until := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(gate, "entered")); err == nil {
			break
		}
		if time.Now().After(until) {
			t.Fatal("Git clean filter did not start during finalization")
		}
	}

	f.d.shutdownDrainBudget = 50 * time.Millisecond
	began := time.Now()
	f.d.drainForShutdown(&sync.WaitGroup{})
	select {
	case <-f.s.acked:
		t.Logf("shutdown returned %s after it began, with the ack sent", time.Since(began))
	default:
		t.Fatalf("shutdown returned after %s with no cancel ack while Git held the lock", time.Since(began))
	}
	var ack map[string]any
	body, _ := f.s.ackBody.Load().(string)
	if err := json.Unmarshal([]byte(body), &ack); err != nil {
		t.Fatalf("ack body %q: %v", body, err)
	}
	if b, _ := ack["branch_name"].(string); b != "" {
		t.Fatalf("ack names branch %q although Finalize had not committed: %s", b, body)
	}
	msg, _ := ack["error_message"].(string)
	if ack["failure_reason"] != "local_directory_error" || !strings.Contains(msg, f.taskTree) {
		t.Fatalf("ack does not name the preserved worktree %s: %s", f.taskTree, body)
	}

	// Let Git resume, then wait for Finalize to give up the repository lock.
	proceed()
	lock, err := os.OpenFile(filepath.Join(f.repo, ".git", "multica-worktree.lock"), os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	for until := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil {
			_ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
			break
		}
		if time.Now().After(until) {
			t.Fatal("Finalize never released the repository lock after Git resumed")
		}
	}
	if got, err := os.ReadFile(filepath.Join(f.taskTree, "partial.txt")); err != nil || string(got) != "partial work\n" {
		t.Fatalf("preserved worktree lost partial.txt after Git resumed: %q, %v", got, err)
	}
	out, err := exec.Command("git", "-C", f.repo, "worktree", "list", "--porcelain").CombinedOutput()
	if err != nil {
		t.Fatalf("git worktree list: %v\n%s", err, out)
	}
	real, _ := filepath.EvalSymlinks(f.taskTree)
	if !strings.Contains(string(out), "worktree "+f.taskTree) && !strings.Contains(string(out), "worktree "+real) {
		t.Fatalf("preserved worktree %s no longer registered after Git resumed:\n%s", f.taskTree, out)
	}
	if out, err := exec.Command("git", "-C", f.taskTree, "status", "--porcelain").CombinedOutput(); err != nil {
		t.Fatalf("preserved worktree unusable after Git resumed: %v\n%s", err, out)
	}
}

// The handoff's three outcomes when the settle stops waiting: before the
// claim and during Git the worktree is preserved and Finalize must keep it;
// after the commit the settle reports the committed branch.
func TestWorktreeFinalizeHandoffStop(t *testing.T) {
	committed := execenv.LocalWorktreeOutcome{Branch: "agent/x"}

	h := &worktreeFinalizeHandoff{}
	if _, ok := h.stop(); ok {
		t.Fatal("pending: stop reported a commit")
	}
	if h.Claim() {
		t.Fatal("abandoned: Finalize may still claim")
	}

	h = &worktreeFinalizeHandoff{}
	if !h.Claim() {
		t.Fatal("pending: Finalize could not claim")
	}
	if _, ok := h.stop(); ok {
		t.Fatal("claimed: stop reported a commit")
	}
	if h.Remove(committed) {
		t.Fatal("pinned: Finalize may still remove the reported worktree")
	}

	h = &worktreeFinalizeHandoff{durableWorkDir: "/repo"}
	if !h.Claim() || !h.Remove(committed) {
		t.Fatal("unstopped Finalize could not claim and remove")
	}
	got, ok := h.stop()
	if !ok || got.outcome.Branch != "agent/x" || got.err != nil || got.durableWorkDir != "/repo" {
		t.Fatalf("removing: stop = %+v, %v; want the committed branch", got, ok)
	}
}
