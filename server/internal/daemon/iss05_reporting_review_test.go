package daemon

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestIndependentReviewLatePruneReporting(t *testing.T) {
	for _, endpoint := range []string{"usage", "progress"} {
		t.Run(endpoint, func(t *testing.T) {
			entered := make(chan struct{})
			released := make(chan struct{})
			finished := make(chan struct{})
			rootCtx, cancel := context.WithCancel(context.Background())
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if strings.HasSuffix(r.URL.Path, "/"+endpoint) {
					close(entered)
					<-released
				}
				_, _ = w.Write([]byte("{}"))
			}))
			defer func() {
				close(released)
				cancel()
				<-finished
				srv.Close()
			}()
			d := New(Config{ServerBaseURL: srv.URL, WorkspacesRoot: t.TempDir()}, slog.New(slog.NewTextHandler(io.Discard, nil)))
			d.runtimeIndex = map[string]Runtime{"runtime": {ID: "runtime", Provider: "claude"}}
			d.runner = taskRunnerFunc(func(_ context.Context, _ Task, _ string, _ int, _ *slog.Logger) (TaskResult, error) {
				result := TaskResult{Status: "completed"}
				if endpoint == "usage" {
					result.Usage = []TaskUsageEntry{{}}
				}
				return result, nil
			})
			go func() {
				defer close(finished)
				d.handleTask(rootCtx, Task{ID: "review-task", RuntimeID: "runtime", NodeID: "node"}, 0)
			}()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("terminal reporting endpoint never entered")
			}
			if !d.pokeTaskCancellation("review-task", protocol.RunCancelReasonPruned) {
				t.Fatal("cancellation watcher missing after entering terminal request")
			}
			select {
			case <-finished:
			case <-time.After(2 * time.Second):
				t.Fatalf("completed task held slot beyond 2s after prune while /%s was stalled", endpoint)
			}
		})
	}
}
