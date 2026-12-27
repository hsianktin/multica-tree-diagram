//go:build !windows

package daemon

import (
	"context"
	"errors"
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

// TestReviewDetachedFailTimeoutStillSendsCancelAck prunes a run while its
// /fail callback is stalled. The reporting becomes a detached settle, and
// the callback must stop when that settle's deadline passes rather than run
// on under reportTerminalTask's six-minute timeout.
func TestReviewDetachedFailTimeoutStillSendsCancelAck(t *testing.T) {
	previous := detachedSettleTimeout
	detachedSettleTimeout = 120 * time.Millisecond
	t.Cleanup(func() { detachedSettleTimeout = previous })

	const taskID = "review-detached-fail-ack"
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
		if strings.HasSuffix(r.URL.Path, "/fail") {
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
		return TaskResult{BranchName: branchName}, errors.New("runner failed after writing partial work")
	})
	finished := make(chan struct{})
	go func() {
		d.handleTask(context.Background(), Task{ID: taskID, RuntimeID: "runtime", NodeID: "node"}, 0)
		close(finished)
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("/fail never requested")
	}
	prunedAt := time.Now()
	if !d.pokeTaskCancellation(taskID, protocol.RunCancelReasonPruned) {
		t.Fatal("cancellation watcher missing during post-run reporting")
	}
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("slot held beyond 2s after a prune while /fail was stalled")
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

func TestReviewOrdinaryCancelAckRetriesTransientFailure(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/status"):
			_, _ = w.Write([]byte(`{"status":"cancelled"}`))
			return
		case strings.HasSuffix(r.URL.Path, "/cancel-ack"):
			if attempts.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
		}
		_, _ = w.Write([]byte("{}"))
	}))
	t.Cleanup(srv.Close)
	d := New(Config{ServerBaseURL: srv.URL, WorkspacesRoot: t.TempDir()}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	d.runtimeIndex = map[string]Runtime{"runtime": {ID: "runtime", Provider: "claude"}}
	d.cancelPollInterval = time.Hour
	d.runner = taskRunnerFunc(func(context.Context, Task, string, int, *slog.Logger) (TaskResult, error) {
		return TaskResult{Status: "completed", BranchName: "agent/review/partial"}, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 9*time.Second)
	defer cancel()
	start := time.Now()
	d.handleTask(ctx, Task{ID: "review-ordinary-cancel-ack", RuntimeID: "runtime"}, 0)
	t.Logf("ordinary post-run cancel ack returned in %s with %d attempts", time.Since(start), attempts.Load())
	if got := attempts.Load(); got != 2 {
		t.Fatalf("cancel ack attempts = %d, want 2 after an immediate 503", got)
	}
}
