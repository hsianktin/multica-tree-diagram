//go:build !windows

package daemon

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestReviewPruneWhileUsageUploadIsInFlight prunes a run whose backend has
// returned while its usage upload is stalled. The slot must come back within
// 2 s, the usage must still be posted once, and the cancel ack must follow it.
//
// It does not assert the run context's cancellation cause: the backend has
// already returned, so nothing reads that context any more, and once the slot
// is back handleTask's deferred runCancel(nil) may legitimately cancel it
// before the cancellation goroutine records the bounded cause.
func TestReviewPruneWhileUsageUploadIsInFlight(t *testing.T) {
	const taskID = "33333333-4444-4555-8666-777777777778"
	const runtimeID = "rt-usage"
	const stall = 2500 * time.Millisecond
	s := newRunCancelServer(t, taskID, 0)
	upstream, err := url.Parse(s.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(upstream)
	started := make(chan struct{})
	var stalled atomic.Bool
	var usagePosts atomic.Int32
	var usageDone atomic.Int64
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/usage") {
			usagePosts.Add(1)
			defer func() { usageDone.Store(time.Now().UnixNano()) }()
			if stalled.CompareAndSwap(false, true) {
				close(started)
				select {
				case <-time.After(stall):
				case <-r.Context().Done():
					return
				}
			}
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(api.Close)
	d := New(Config{ServerBaseURL: api.URL, WorkspacesRoot: t.TempDir()}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	d.runtimeIndex = map[string]Runtime{runtimeID: {ID: runtimeID, Provider: "claude"}}
	d.cancelPollInterval = time.Hour
	d.runner = taskRunnerFunc(func(context.Context, Task, string, int, *slog.Logger) (TaskResult, error) {
		return TaskResult{Status: "completed", Usage: []TaskUsageEntry{{}}}, nil
	})
	conn := s.connect(t, d, runtimeID)
	done := make(chan time.Time, 1)
	go func() {
		d.handleTask(context.Background(), Task{ID: taskID, RuntimeID: runtimeID}, 0)
		done <- time.Now()
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("usage upload did not start")
	}
	s.status.Store("cancelled")
	sentAt := sendRunCancel(t, conn, runtimeID, taskID)
	select {
	case at := <-done:
		elapsed := at.Sub(sentAt)
		t.Logf("slot released %s after the prune with usage in flight", elapsed)
		if elapsed > 2*time.Second {
			t.Errorf("slot released %s after prune while usage upload was in flight", elapsed)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("slot never released")
	}
	var ackedAt time.Time
	select {
	case ackedAt = <-s.acked:
	case <-time.After(stall + 5*time.Second):
		t.Fatal("cancel ack never sent after the stalled usage upload")
	}
	d.cancelSettles.Wait()
	if got := usagePosts.Load(); got != 1 {
		t.Fatalf("usage posted %d times, want once", got)
	}
	if finished := time.Unix(0, usageDone.Load()); ackedAt.Before(finished) {
		t.Fatalf("cancel ack landed %s before the usage upload finished", finished.Sub(ackedAt))
	}
}
