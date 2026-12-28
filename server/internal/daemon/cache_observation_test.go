package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/cachemeter"
	"github.com/multica-ai/multica/server/pkg/agent"
)

func TestCacheObservationReportOnCancelledContext(t *testing.T) {
	received := make(chan cachemeter.Observation, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/daemon/tasks/task-1/cache-observation" {
			t.Errorf("wrong callback %s", r.URL.Path)
		}
		var o cachemeter.Observation
		if err := json.NewDecoder(r.Body).Decode(&o); err != nil {
			t.Error(err)
		}
		received <- o
		// A failed write must not escape the best-effort observation boundary.
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	d := &Daemon{client: NewClient(server.URL)}
	home := t.TempDir()
	f := filepath.Join(home, "sessions", "2026", "12", "26", "rollout-test-session-1.jsonl")
	if err := os.MkdirAll(filepath.Dir(f), 0700); err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Truncate(time.Millisecond).Add(-time.Minute)
	event := fmt.Sprintf(`{"type":"token_usage_record","timestamp":%q,"payload":{"thread_id":"session-1","response_id":"response-1","model":"m","usage":{"input_tokens":100,"cached_input_tokens":0},"text":"private transcript"}}`, start.Add(time.Second).Format(time.RFC3339Nano))
	if err := os.WriteFile(f, []byte(event+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	source := cachemeter.Source{Provider: "codex", SessionID: "session-1", WorkDir: filepath.Join(home, "workdir"), CodexHome: home}
	d.reportCacheObservation(ctx, "task-1", source, agent.Result{Status: "cancelled", SessionID: "session-1", Usage: map[string]agent.TokenUsage{"m": {InputTokens: 100}}}, false, start, time.Now(), slog.Default())
	select {
	case measurement := <-received:
		if measurement.First == nil || measurement.First.CacheRead != 0 {
			t.Fatalf("cancelled task did not deliver measured zero: %+v", measurement)
		}
	default:
		t.Fatal("cancelled task did not report")
	}
	if err := os.Remove(f); err != nil {
		t.Fatal(err)
	}
	d.reportCacheObservation(ctx, "task-1", source, agent.Result{Status: "cancelled", Usage: map[string]agent.TokenUsage{"m": {InputTokens: 100}}}, false, start, time.Now(), slog.Default())
	select {
	case measurement := <-received:
		if measurement.First != nil || measurement.SessionID != "session-1" || measurement.MissingReason != "transcript_unavailable" {
			t.Fatalf("missing transcript did not produce missing observation: %+v", measurement)
		}
	default:
		t.Fatal("missing transcript did not report")
	}
}
