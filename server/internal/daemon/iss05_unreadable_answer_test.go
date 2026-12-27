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
)

// A terminal callback whose 2xx answer cannot be read may have been the only
// sign of a prune. A proposition run reads the row once instead; other runs,
// and readable answers, send no extra request. The callback is never resent.
func TestTerminalCallbackUnreadableAnswerReadsStatusOnce(t *testing.T) {
	const pruned = `{"status":"cancelled","failure_reason":"proposition_pruned"}`
	for _, tc := range []struct {
		name        string
		proposition bool
		failBody    string
		statusCode  int
		wantReads   int32
		wantStatus  string
	}{
		{name: "proposition truncated", proposition: true, failBody: "{", statusCode: http.StatusOK, wantReads: 1, wantStatus: "cancelled"},
		{name: "proposition empty", proposition: true, failBody: "", statusCode: http.StatusOK, wantReads: 1, wantStatus: "cancelled"},
		{name: "proposition status read fails", proposition: true, failBody: "{", statusCode: http.StatusServiceUnavailable, wantReads: 1, wantStatus: ""},
		{name: "proposition readable answer", proposition: true, failBody: pruned, statusCode: http.StatusOK, wantReads: 0, wantStatus: "cancelled"},
		{name: "ordinary run truncated", proposition: false, failBody: "{", statusCode: http.StatusOK, wantReads: 0, wantStatus: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var fails, reads atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/fail"):
					fails.Add(1)
					_, _ = io.WriteString(w, tc.failBody)
				case strings.HasSuffix(r.URL.Path, "/status"):
					reads.Add(1)
					w.WriteHeader(tc.statusCode)
					_, _ = io.WriteString(w, pruned)
				}
			}))
			defer srv.Close()
			d := New(Config{ServerBaseURL: srv.URL, WorkspacesRoot: t.TempDir()}, slog.New(slog.NewTextHandler(io.Discard, nil)))
			var observed []TaskStatus
			ctx := context.WithValue(context.Background(), prunedAnswerKey{}, func(state TaskStatus) {
				observed = append(observed, state)
			})
			if tc.proposition {
				ctx = context.WithValue(ctx, readUnreadableAnswerKey{}, true)
			}
			if err := d.reportTerminalTask(ctx, terminalTaskReport{kind: terminalTaskReportFail, taskID: "task-1", errorMessage: "boom"}); err != nil {
				t.Fatalf("fail callback: %v", err)
			}
			if n := fails.Load(); n != 1 {
				t.Fatalf("/fail posts = %d, want 1", n)
			}
			if n := reads.Load(); n != tc.wantReads {
				t.Fatalf("status reads = %d, want %d", n, tc.wantReads)
			}
			if len(observed) != 1 || observed[0].Status != tc.wantStatus {
				t.Fatalf("observed = %+v, want one answer with status %q", observed, tc.wantStatus)
			}
		})
	}
}
