package daemon

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The final status check sees a prune before the cancellation watcher does.
// The first ack gets a 503, and the watcher catches up before drain expiry.
// The ack must use the prune retry budget regardless of observer order.
func TestReviewPrunedFinalStatusAckReceivesDetachedBudget(t *testing.T) {
	var statusCalls, acks atomic.Int32
	firstAck := make(chan struct{})
	rootCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/status"):
			if statusCalls.Add(1) > 1 {
				select {
				case <-firstAck:
				case <-r.Context().Done():
					return
				}
			}
			_, _ = io.WriteString(w, `{"status":"cancelled","failure_reason":"proposition_pruned"}`)
		case strings.HasSuffix(r.URL.Path, "/cancel-ack"):
			_, _ = io.Copy(io.Discard, r.Body)
			if acks.Add(1) == 1 {
				close(firstAck)
				w.WriteHeader(http.StatusServiceUnavailable)
			}
		}
	}))
	defer srv.Close()
	d := New(Config{ServerBaseURL: srv.URL, WorkspacesRoot: t.TempDir()}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	d.propositionCancelPollInterval = 50 * time.Millisecond
	d.shutdownDrainBudget = 300 * time.Millisecond
	d.runtimeIndex = map[string]Runtime{"runtime": {ID: "runtime", Provider: "claude"}}
	d.runner = taskRunnerFunc(func(context.Context, Task, string, int, *slog.Logger) (TaskResult, error) {
		return TaskResult{BranchName: "agent/test/partial"}, nil
	})
	var task sync.WaitGroup
	task.Add(1)
	go func() {
		defer task.Done()
		d.handleTask(rootCtx, Task{ID: "task-review", RuntimeID: "runtime", NodeID: "node"}, 0)
	}()
	d.drainForShutdown(&task)
	if got := acks.Load(); got != 2 {
		t.Fatalf("cancel ack attempts = %d, want 2 after immediate transient failure", got)
	}
}
