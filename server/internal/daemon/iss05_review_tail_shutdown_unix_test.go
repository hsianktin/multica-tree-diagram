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
	"testing"
	"time"
)

func TestReviewShutdownPublishesRecoveryWhileTranscriptStalls(t *testing.T) {
	const branch = "agent/review/transcript-partial"
	acks := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/cancel-ack") {
			body, _ := io.ReadAll(r.Body)
			acks <- string(body)
		}
		_, _ = w.Write([]byte("{}"))
	}))
	defer srv.Close()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := New(Config{ServerBaseURL: srv.URL, WorkspacesRoot: t.TempDir()}, logger)
	d.shutdownDrainBudget = 50 * time.Millisecond
	task := Task{ID: "transcript-expiry", NodeID: "proposition"}
	release := make(chan struct{})
	d.detachTranscriptTail(task.ID, func() { <-release })
	d.settleCancelledRunAsync(context.Background(), task, TaskResult{BranchName: branch}, nil, "", logger)
	start := time.Now()
	d.drainForShutdown(&sync.WaitGroup{})
	elapsed := time.Since(start)
	select {
	case body := <-acks:
		close(release)
		d.cancelSettles.Wait()
		if !strings.Contains(body, branch) {
			t.Fatalf("cancel ack missing branch: %s", body)
		}
	default:
		close(release)
		d.cancelSettles.Wait()
		t.Fatalf("shutdown returned after %s without a cancel ack while transcript tail was stalled", elapsed)
	}
}
