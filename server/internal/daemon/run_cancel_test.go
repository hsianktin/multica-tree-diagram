package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// TestRunCancelFrameIgnoredWhileServerSaysRunning pins that the frame is only
// a hint: a run the server still reports as running keeps going.
func TestRunCancelFrameIgnoredWhileServerSaysRunning(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"running"}`))
	}))
	t.Cleanup(srv.Close)
	d := &Daemon{client: NewClient(srv.URL), logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	cancelled := d.watchTaskCancellation(ctx, "task-live", time.Hour, d.logger)
	if !d.pokeTaskCancellation("task-live", "") {
		t.Fatal("poke found no watcher")
	}
	if d.pokeTaskCancellation("task-other", "") {
		t.Fatal("poke woke a watcher of another task")
	}
	select {
	case <-cancelled:
		t.Fatal("a running task was interrupted by a bare hint")
	case <-time.After(200 * time.Millisecond):
	}
	cancel()
	deadline := time.Now().Add(time.Second)
	for d.pokeTaskCancellation("task-live", "") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if d.pokeTaskCancellation("task-live", "") {
		t.Fatal("watcher stayed registered after its context ended")
	}
}

// TestRunCancelHintBeforeWatcherRegisters covers the claim → run window: a
// pruned frame arrives while no watcher exists, and the watcher that
// registers later interrupts the run at once. The server only sends that
// frame after the cancellation committed, so the watcher does not wait for a
// status read, which here never answers.
func TestRunCancelHintBeforeWatcherRegisters(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() { close(release); srv.Close() })
	d := &Daemon{client: NewClient(srv.URL), logger: slog.New(slog.NewTextHandler(io.Discard, nil))}

	if d.pokeTaskCancellation("task-early", protocol.RunCancelReasonPruned) {
		t.Fatal("poke reported a watcher before any registered")
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	cancelled := d.watchTaskCancellation(ctx, "task-early", time.Hour, d.logger)
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("an early pruned hint did not interrupt the watcher that registered after it")
	}
	var req *agent.TerminateRequest
	if !errors.As(d.runCancelCause("task-early"), &req) || req.Grace != prunedRunTerminateGrace {
		t.Fatalf("pruned run cause = %v, want TerminateRequest with %s grace", d.runCancelCause("task-early"), prunedRunTerminateGrace)
	}
	if !errors.Is(d.runCancelCause("task-unhinted"), context.Canceled) {
		t.Fatal("a run without a pruned hint must keep the backend's default grace")
	}
}

// TestStalledStatusReadDoesNotDelayPoll covers a lost daemon.run.cancel with
// a status read that stalls: the next poll goes out on time and its answer
// interrupts the run, long before the stalled read would return.
func TestStalledStatusReadDoesNotDelayPoll(t *testing.T) {
	var reads atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if reads.Add(1) == 1 {
			select {
			case <-release:
			case <-r.Context().Done():
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"cancelled","failure_reason":"proposition_pruned"}`))
	}))
	t.Cleanup(func() { close(release); srv.Close() })
	d := &Daemon{client: NewClient(srv.URL), logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	start := time.Now()
	select {
	case <-d.watchTaskCancellation(ctx, "task-stalled", 50*time.Millisecond, d.logger):
	case <-time.After(2 * time.Second):
		t.Fatal("a stalled status read held up the poll")
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("interrupted %s after the watcher started, want the second poll (~100ms)", elapsed)
	}
	if !d.prunedRunCancel("task-stalled") {
		t.Fatal("the poll that saw the prune did not record it")
	}
}

// TestStatusCheckTimeout pins the per-read bound: a bound run's reads time
// out well inside the prune budget, and the in-flight cap still leaves a
// slot for every poll.
func TestStatusCheckTimeout(t *testing.T) {
	if got := statusCheckTimeout(propositionRunCancelPoll); got != time.Second {
		t.Fatalf("bound run read timeout = %s, want 1s", got)
	}
	if got := statusCheckTimeout(time.Hour); got != 15*time.Second {
		t.Fatalf("read timeout = %s, want the 15s cap", got)
	}
	if time.Duration(maxStatusChecksInFlight)*propositionRunCancelPoll < statusCheckTimeout(propositionRunCancelPoll) {
		t.Fatal("stalled reads can fill every slot before the first times out")
	}
}

// TestPrunedRunRecoveredFromStatusPoll covers a lost daemon.run.cancel: no
// hint ever arrives, and the watcher's own poll reads the durable
// failure_reason, so the run still gets the pruned termination grace. Another
// cancellation reason keeps the default grace.
func TestPrunedRunRecoveredFromStatusPoll(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/daemon/tasks/task-pruned/status" {
			_, _ = w.Write([]byte(`{"status":"cancelled","failure_reason":"proposition_pruned"}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"cancelled","failure_reason":"user_cancelled"}`))
	}))
	t.Cleanup(srv.Close)
	d := &Daemon{client: NewClient(srv.URL), logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	for _, id := range []string{"task-pruned", "task-other"} {
		select {
		case <-d.watchTaskCancellation(ctx, id, 20*time.Millisecond, d.logger):
		case <-time.After(time.Second):
			t.Fatalf("%s: poll never observed the cancellation", id)
		}
	}
	var req *agent.TerminateRequest
	if !errors.As(d.runCancelCause("task-pruned"), &req) || req.Grace != prunedRunTerminateGrace {
		t.Fatalf("pruned run cause = %v, want TerminateRequest with %s grace", d.runCancelCause("task-pruned"), prunedRunTerminateGrace)
	}
	if !errors.Is(d.runCancelCause("task-other"), context.Canceled) {
		t.Fatal("a run cancelled for another reason must keep the backend's default grace")
	}
}

// TestPropositionRunPollInterval pins that only runs bound to a proposition
// node pay for the short status poll, and that it never lengthens a shorter
// configured interval.
func TestPropositionRunPollInterval(t *testing.T) {
	d := &Daemon{cancelPollInterval: 5 * time.Second, propositionCancelPollInterval: propositionRunCancelPoll}
	if got := d.taskCancelPollInterval(Task{}); got != 5*time.Second {
		t.Fatalf("unbound run polls every %s, want 5s", got)
	}
	if got := d.taskCancelPollInterval(Task{NodeID: "node"}); got != propositionRunCancelPoll {
		t.Fatalf("bound run polls every %s, want %s", got, propositionRunCancelPoll)
	}
	if propositionRunCancelPoll+prunedRunTerminateGrace >= 1500*time.Millisecond {
		t.Fatal("poll interval plus termination grace leaves too little of the 2s prune budget")
	}
	d.cancelPollInterval = 50 * time.Millisecond
	if got := d.taskCancelPollInterval(Task{NodeID: "node"}); got != 50*time.Millisecond {
		t.Fatalf("bound run polls every %s, want the shorter configured 50ms", got)
	}
}

// TestRunCancelHintExpires pins that hints for tasks this daemon never runs
// do not accumulate.
func TestRunCancelHintExpires(t *testing.T) {
	d := &Daemon{}
	d.pokeTaskCancellation("stale", protocol.RunCancelReasonPruned)
	d.cancelHints["stale"] = runCancelHint{reason: protocol.RunCancelReasonPruned, at: time.Now().Add(-runCancelHintTTL)}
	d.pokeTaskCancellation("fresh", protocol.RunCancelReasonPruned)
	if _, ok := d.cancelHints["stale"]; ok {
		t.Fatal("expired hint was kept")
	}
	if _, ok := d.cancelHints["fresh"]; !ok {
		t.Fatal("fresh hint was dropped")
	}
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
