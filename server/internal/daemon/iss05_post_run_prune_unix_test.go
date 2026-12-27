//go:build !windows

package daemon

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// TestLatePruneDuringFinalReporting prunes a run after its backend returned,
// while one of the post-run requests is stalled: the final status check or
// the terminal callback (usage and progress are covered by
// TestIndependentReviewLatePruneReporting). The slot must come back within
// 2 s; the reporting then finishes in the background and still sends the
// usage exactly once. Without a prune, the same stall keeps the slot as
// before, so ordinary completion still reports before the slot is free.
func TestLatePruneDuringFinalReporting(t *testing.T) {
	for _, endpoint := range []string{"status", "complete"} {
		for _, prune := range []bool{true, false} {
			name := endpoint + "/ordinary"
			if prune {
				name = endpoint + "/pruned"
			}
			t.Run(name, func(t *testing.T) {
				const taskID = "review-final-reporting"
				const stall = 600 * time.Millisecond
				entered := make(chan struct{})
				var enterOnce sync.Once
				var usagePosts, completes, cancelAcks atomic.Int32
				var ackBody atomic.Value
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					switch {
					case strings.HasSuffix(r.URL.Path, "/usage"):
						usagePosts.Add(1)
					case strings.HasSuffix(r.URL.Path, "/complete"):
						completes.Add(1)
					case strings.HasSuffix(r.URL.Path, "/cancel-ack"):
						cancelAcks.Add(1)
						body, _ := io.ReadAll(r.Body)
						ackBody.Store(string(body))
					}
					if strings.HasSuffix(r.URL.Path, "/"+endpoint) {
						first := false
						enterOnce.Do(func() { first = true; close(entered) })
						if first {
							time.Sleep(stall)
						}
					}
					if strings.HasSuffix(r.URL.Path, "/status") {
						_, _ = w.Write([]byte(`{"status":"running"}`))
						return
					}
					_, _ = w.Write([]byte("{}"))
				}))
				t.Cleanup(srv.Close)
				d := New(Config{ServerBaseURL: srv.URL, WorkspacesRoot: t.TempDir()}, slog.New(slog.NewTextHandler(io.Discard, nil)))
				d.runtimeIndex = map[string]Runtime{"runtime": {ID: "runtime", Provider: "claude"}}
				d.cancelPollInterval = time.Hour
				d.runner = taskRunnerFunc(func(context.Context, Task, string, int, *slog.Logger) (TaskResult, error) {
					return TaskResult{Status: "completed", Comment: "done", BranchName: "agent/review/finalized", Usage: []TaskUsageEntry{{}}}, nil
				})
				finished := make(chan time.Time, 1)
				go func() {
					d.handleTask(context.Background(), Task{ID: taskID, RuntimeID: "runtime", NodeID: "node"}, 0)
					finished <- time.Now()
				}()
				select {
				case <-entered:
				case <-time.After(5 * time.Second):
					t.Fatalf("/%s never requested", endpoint)
				}
				if !prune {
					select {
					case at := <-finished:
						t.Fatalf("ordinary completion freed the slot %s before /%s answered", time.Until(at), endpoint)
					case <-time.After(stall / 2):
					}
					<-finished
				} else {
					prunedAt := time.Now()
					if !d.pokeTaskCancellation(taskID, protocol.RunCancelReasonPruned) {
						t.Fatal("cancellation watcher missing during post-run reporting")
					}
					select {
					case at := <-finished:
						t.Logf("slot back %s after the prune with /%s stalled", at.Sub(prunedAt), endpoint)
						if at.Sub(prunedAt) > stall/2 {
							t.Fatalf("slot waited %s for the stalled /%s", at.Sub(prunedAt), endpoint)
						}
					case <-time.After(2 * time.Second):
						t.Fatalf("slot held beyond 2s after a prune while /%s was stalled", endpoint)
					}
					if d.trySetClaimBarrier() {
						d.releaseClaimBarrier()
						t.Error("restart barrier acquired while the pruned run was still reporting")
					}
				}
				d.cancelSettles.Wait()
				if got := usagePosts.Load(); got != 1 {
					t.Fatalf("usage posted %d times, want once", got)
				}
				if endpoint == "complete" && completes.Load() != 1 {
					t.Fatalf("terminal callback sent %d times, want once", completes.Load())
				}
				if endpoint == "complete" && prune && cancelAcks.Load() == 0 {
					t.Fatal("pruned during /complete: finalized branch had no cancel ack")
				}
				if prune {
					if body, _ := ackBody.Load().(string); !strings.Contains(body, "agent/review/finalized") {
						t.Fatalf("cancel ack after a prune during /%s lacks the finalized branch: %q", endpoint, body)
					}
				} else if cancelAcks.Load() != 0 {
					t.Fatalf("ordinary completion sent %d cancel acks", cancelAcks.Load())
				}
			})
		}
	}
}

// TestPrunedWorktreeShutdownPastDrainBudgetAcksPreservedWorktree shuts the
// daemon down while a pruned run's worktree still waits for the repository
// lock, with a drain budget shorter than that wait. Shutdown must finish,
// and before it does the cancel ack must name the preserved worktree (the
// existing local_directory_error recovery path), which still holds the
// agent's partial work.
func TestPrunedWorktreeShutdownPastDrainBudgetAcksPreservedWorktree(t *testing.T) {
	f := startPrunedWorktreeRun(t, 2*time.Second)
	f.d.shutdownDrainBudget = 300 * time.Millisecond

	shutdownCtx, stop := context.WithCancel(context.Background())
	shutdownDone := make(chan error, 1)
	stoppedAt := time.Now()
	go func() { shutdownDone <- f.d.pollLoop(shutdownCtx, nil) }()
	stop()
	select {
	case <-f.s.ackReceived:
		f.unlock()
	case <-time.After(5 * time.Second):
		t.Fatal("no cancel ack started after the drain budget ran out")
	}
	select {
	case <-f.s.acked:
	case <-time.After(5 * time.Second):
		t.Fatal("no cancel ack after the drain budget ran out")
	}
	select {
	case <-shutdownDone:
		t.Logf("shutdown finished after %s", time.Since(stoppedAt))
	case <-time.After(settleExpiryGrace + 2*time.Second):
		t.Fatal("shutdown did not finish after the drain budget ran out")
	}

	var ack map[string]any
	body, _ := f.s.ackBody.Load().(string)
	if err := json.Unmarshal([]byte(body), &ack); err != nil {
		t.Fatalf("cancel ack body %q: %v", body, err)
	}
	msg, _ := ack["error_message"].(string)
	if ack["failure_reason"] != "local_directory_error" || !strings.Contains(msg, f.taskTree) {
		t.Fatalf("cancel ack does not name the preserved worktree %s: %s", f.taskTree, body)
	}
	if b, _ := ack["branch_name"].(string); b != "" {
		t.Fatalf("cancel ack names branch %q although nothing was committed to it: %s", b, body)
	}
	if _, err := os.Stat(filepath.Join(f.taskTree, "partial.txt")); err != nil {
		t.Fatalf("preserved worktree lost the partial work: %v", err)
	}
	out, _ := exec.Command("git", "-C", f.repo, "worktree", "list").CombinedOutput()
	if !strings.Contains(string(out), filepath.Base(f.taskTree)) {
		t.Fatalf("preserved worktree is not listed by git worktree list:\n%s", out)
	}
	// Let the detached finalize run to its end before the temp dirs go.
	f.unlock()
	f.d.cancelSettles.Wait()
}
