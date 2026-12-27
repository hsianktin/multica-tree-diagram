//go:build !windows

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

// TestDetachedCancelAckRetriesBeforeShutdownReturns settles a pruned run
// whose usage upload never answers and whose first cancel ack gets a 503.
// Shutdown expires the settle: the stalled usage must not consume the ack's
// budget, and the ack must be retried and land before shutdown returns.
func TestDetachedCancelAckRetriesBeforeShutdownReturns(t *testing.T) {
	const branch = "agent/detached/partial"
	var attempts atomic.Int32
	landed := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/usage"):
			// Read the body so the server notices the client hanging up.
			_, _ = io.Copy(io.Discard, r.Body)
			<-r.Context().Done()
			return
		case strings.HasSuffix(r.URL.Path, "/cancel-ack"):
			body, _ := io.ReadAll(r.Body)
			if attempts.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			landed <- string(body)
		}
		_, _ = w.Write([]byte("{}"))
	}))
	t.Cleanup(srv.Close)
	d := New(Config{ServerBaseURL: srv.URL, WorkspacesRoot: t.TempDir()}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	d.shutdownDrainBudget = 100 * time.Millisecond
	task := Task{ID: "detached-ack-retry", NodeID: "proposition"}
	result := TaskResult{BranchName: branch, Usage: []TaskUsageEntry{{Provider: "claude", Model: "m", InputTokens: 1}}}
	d.settleCancelledRunAsync(context.Background(), task, result, nil, "", slog.New(slog.NewTextHandler(io.Discard, nil)))

	began := time.Now()
	d.drainForShutdown(&sync.WaitGroup{})
	elapsed := time.Since(began)
	select {
	case body := <-landed:
		if !strings.Contains(body, branch) {
			t.Fatalf("cancel ack lacks the branch: %s", body)
		}
		t.Logf("shutdown returned in %s; the ack landed on attempt %d", elapsed, attempts.Load())
	default:
		t.Fatalf("shutdown returned in %s after %d ack attempt(s) and no successful ack", elapsed, attempts.Load())
	}
	if elapsed > settleExpiryGrace+d.shutdownDrainBudget {
		t.Fatalf("shutdown took %s, beyond its drain budget and grace", elapsed)
	}
	d.cancelSettles.Wait()
}
