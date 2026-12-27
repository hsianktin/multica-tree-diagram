//go:build !windows

package daemon

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// TestReviewDetachedCompleteTimeoutStillSendsCancelAck prunes a run while its
// /complete callback is stalled. The reporting becomes a detached settle, and
// the callback must stop when that settle's deadline passes rather than run
// on under reportTerminalTask's six-minute timeout.
func TestReviewDetachedCompleteTimeoutStillSendsCancelAck(t *testing.T) {
	previous := detachedSettleTimeout
	detachedSettleTimeout = 120 * time.Millisecond
	t.Cleanup(func() { detachedSettleTimeout = previous })

	const taskID = "review-detached-callback-ack"
	const branchName = "agent/review/partial"
	ack := make(chan string, 1)
	entered := make(chan struct{})
	release := make(chan struct{})
	var once atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/cancel-ack") {
			body, _ := io.ReadAll(r.Body)
			ack <- string(body)
		}
		if strings.HasSuffix(r.URL.Path, "/complete") {
			if once.CompareAndSwap(false, true) {
				close(entered)
			}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		if strings.HasSuffix(r.URL.Path, "/status") {
			_, _ = w.Write([]byte(`{"status":"running"}`))
			return
		}
		_, _ = w.Write([]byte("{}"))
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	d := New(Config{ServerBaseURL: srv.URL, WorkspacesRoot: t.TempDir()}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	d.runtimeIndex = map[string]Runtime{"runtime": {ID: "runtime", Provider: "claude"}}
	d.cancelPollInterval = time.Hour
	d.runner = taskRunnerFunc(func(context.Context, Task, string, int, *slog.Logger) (TaskResult, error) {
		return TaskResult{Status: "completed", Comment: "done", BranchName: branchName}, nil
	})
	finished := make(chan struct{})
	go func() {
		d.handleTask(context.Background(), Task{ID: taskID, RuntimeID: "runtime", NodeID: "node"}, 0)
		close(finished)
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("/complete never requested")
	}
	prunedAt := time.Now()
	if !d.pokeTaskCancellation(taskID, protocol.RunCancelReasonPruned) {
		t.Fatal("cancellation watcher missing during post-run reporting")
	}
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("slot held beyond 2s after a prune while /complete was stalled")
	}
	settled := make(chan struct{})
	go func() { d.cancelSettles.Wait(); close(settled) }()
	select {
	case <-settled:
		t.Logf("detached settle ended %s after the prune", time.Since(prunedAt))
	case <-time.After(2 * time.Second):
		t.Fatalf("detached settle still running %s after the prune; its 120ms deadline did not stop the callback", time.Since(prunedAt))
	}
	select {
	case body := <-ack:
		if !strings.Contains(body, branchName) {
			t.Fatalf("cancel ack lacks the branch: %s", body)
		}
	default:
		t.Fatal("detached settle ended without reaching the available cancel-ack endpoint")
	}
}
