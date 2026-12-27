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

// TestDetachedTerminalCallbackHonoursSettleDeadline prunes a run while its
// /complete callback is stalled. The reporting becomes a detached settle, and
// the callback must stop when that settle's deadline passes rather than run
// on under reportTerminalTask's six-minute timeout.
func TestDetachedTerminalCallbackHonoursSettleDeadline(t *testing.T) {
	previous := detachedSettleTimeout
	detachedSettleTimeout = 120 * time.Millisecond
	t.Cleanup(func() { detachedSettleTimeout = previous })

	const taskID = "review-detached-callback"
	entered := make(chan struct{})
	release := make(chan struct{})
	var once atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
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
		return TaskResult{Status: "completed", Comment: "done"}, nil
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
}

// TestSettleUsageYieldsToShutdownExpiry stalls a pruned run's usage upload in
// its background settle, then expires the settles as shutdown does when the
// drain budget runs out. The cancel ack, which carries the pointer to the
// agent's work, must still go out inside settleExpiryGrace instead of waiting
// behind the usage request's 30 s settle deadline.
func TestSettleUsageYieldsToShutdownExpiry(t *testing.T) {
	const taskID = "review-settle-usage-expiry"
	usageStarted := make(chan struct{})
	release := make(chan struct{})
	acked := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/usage"):
			close(usageStarted)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		case strings.HasSuffix(r.URL.Path, "/cancel-ack"):
			body, _ := io.ReadAll(r.Body)
			acked <- string(body)
		}
		_, _ = w.Write([]byte("{}"))
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	d := New(Config{ServerBaseURL: srv.URL, WorkspacesRoot: t.TempDir()}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	taskLog := slog.New(slog.NewTextHandler(io.Discard, nil))
	d.settleCancelledRunAsync(context.Background(), Task{ID: taskID},
		TaskResult{BranchName: "agent/review/settled", Usage: []TaskUsageEntry{{}}}, nil, t.TempDir(), taskLog)
	select {
	case <-usageStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("usage upload did not start")
	}
	expiredAt := time.Now()
	d.expireSettles()
	select {
	case body := <-acked:
		elapsed := time.Since(expiredAt)
		t.Logf("cancel ack %s after the settles expired", elapsed)
		if elapsed > settleExpiryGrace/2 {
			t.Fatalf("cancel ack took %s after expiry; shutdown gives it %s", elapsed, settleExpiryGrace)
		}
		if !strings.Contains(body, "agent/review/settled") {
			t.Fatalf("cancel ack lacks the branch: %s", body)
		}
	case <-time.After(settleExpiryGrace):
		t.Fatal("cancel ack still waiting behind the stalled usage upload after the settles expired")
	}
	d.cancelSettles.Wait()
}
