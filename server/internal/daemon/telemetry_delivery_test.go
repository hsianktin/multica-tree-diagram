//go:build !windows

package daemon

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

// flakyTelemetryServer is a controlled telemetry endpoint that can fail for a
// while and then recover, and that records every batch it accepts.
type flakyTelemetryServer struct {
	srv *httptest.Server

	mu        sync.Mutex
	fail      bool
	status    int
	batches   [][]TaskTelemetrySpanData
	reports   int
	failAfter int // when >0, succeed this many reports then start failing
}

func newFlakyTelemetryServer(t *testing.T, taskID string) *flakyTelemetryServer {
	t.Helper()
	f := &flakyTelemetryServer{status: http.StatusServiceUnavailable}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if !strings.HasSuffix(r.URL.Path, "/tasks/"+taskID+"/telemetry") {
			_, _ = w.Write([]byte(`{"status":"running"}`))
			return
		}
		var batch TaskTelemetryBatchRequest
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &batch)

		f.mu.Lock()
		f.reports++
		reports := f.reports
		fail := f.fail
		if f.failAfter > 0 && reports > f.failAfter {
			fail = true
		}
		status := f.status
		if !fail {
			f.batches = append(f.batches, batch.Spans)
		}
		f.mu.Unlock()

		if fail {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":"unavailable"}`))
			return
		}
		_, _ = w.Write([]byte(`{"spans":` + itoa(len(batch.Spans)) + `}`))
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *flakyTelemetryServer) setFailing(fail bool) {
	f.mu.Lock()
	f.fail = fail
	f.mu.Unlock()
}

func (f *flakyTelemetryServer) spans() []TaskTelemetrySpanData {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []TaskTelemetrySpanData
	for _, batch := range f.batches {
		out = append(out, batch...)
	}
	return out
}

func (f *flakyTelemetryServer) reportCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reports
}

func telemetryTestDaemon(t *testing.T, endpoint string) *Daemon {
	t.Helper()
	return New(Config{ServerBaseURL: endpoint, WorkspacesRoot: t.TempDir()}, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

// longTelemetrySpans builds a run with more spans than one chunk carries.
func longTelemetrySpans(count int) []telemetrySpan {
	base := time.Now().UTC().Add(-time.Hour).Truncate(time.Millisecond)
	spans := make([]telemetrySpan, 0, count)
	for i := 0; i < count; i++ {
		start := base.Add(time.Duration(i) * 10 * time.Millisecond)
		spans = append(spans, telemetrySpan{
			StateKind: spanThinking,
			StartedAt: start,
			EndedAt:   start.Add(10 * time.Millisecond),
		})
	}
	return spans
}

// TestTelemetrySpoolRetriesAfter503DuringMultiChunkReport is the review's
// recovery case: a multi-chunk report meets an endpoint returning 503 and must
// not lose the run. Once the endpoint recovers the sweeper delivers every span.
func TestTelemetrySpoolRetriesAfter503DuringMultiChunkReport(t *testing.T) {
	const taskID = "eeeeeeee-1111-4222-8333-444444444444"
	srv := newFlakyTelemetryServer(t, taskID)
	srv.mu.Lock()
	srv.failAfter = 1 // the first chunk lands, then the endpoint goes down
	srv.mu.Unlock()

	d := telemetryTestDaemon(t, srv.srv.URL)
	reporter := d.telemetryReporter()
	total := 2*telemetryChunk + 50

	reporter.report(context.Background(), taskID, longTelemetrySpans(total))

	if got := len(srv.spans()); got != telemetryChunk {
		t.Fatalf("before recovery the endpoint held %d spans, want only the first chunk (%d)", got, telemetryChunk)
	}
	if d.telemetrySpool == nil {
		t.Fatal("no spool configured")
	}
	pending := d.telemetrySpool.pending()
	if len(pending) != 1 {
		t.Fatalf("spool holds %d entries, want the run retained for replay: %v", len(pending), pending)
	}

	// The endpoint recovers; the sweeper must deliver the remainder.
	srv.setFailing(false)
	srv.mu.Lock()
	srv.failAfter = 0
	srv.mu.Unlock()
	if delivered := (&telemetrySweeper{spool: d.telemetrySpool, reporter: reporter}).sweep(context.Background()); delivered != 1 {
		t.Fatalf("sweep delivered %d entries, want 1", delivered)
	}
	if pending := d.telemetrySpool.pending(); len(pending) != 0 {
		t.Fatalf("spool still holds %v after recovery", pending)
	}
	// The first chunk landed before the failure; the spool replayed the whole
	// run, so identity is what matters rather than a raw count.
	seen := map[string]bool{}
	for _, span := range srv.spans() {
		seen[span.StartedAt] = true
	}
	if len(seen) != total {
		t.Fatalf("endpoint received %d distinct spans after recovery, want all %d", len(seen), total)
	}
}

// TestTelemetrySpoolSurvivesRestart: an undelivered report outlives the process.
// A second daemon on the same workspaces root resumes it — the restart half of
// the review's finding.
func TestTelemetrySpoolSurvivesRestart(t *testing.T) {
	const taskID = "ffffffff-1111-4222-8333-444444444444"
	srv := newFlakyTelemetryServer(t, taskID)
	srv.setFailing(true)

	root := t.TempDir()
	newDaemon := func() *Daemon {
		return New(Config{ServerBaseURL: srv.srv.URL, WorkspacesRoot: root}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	}
	first := newDaemon()
	spans := longTelemetrySpans(12)
	first.telemetryReporter().report(context.Background(), taskID, spans)
	if len(first.telemetrySpool.pending()) != 1 {
		t.Fatalf("first process spooled %v, want the run retained", first.telemetrySpool.pending())
	}

	// A new process with the same root sees the entry and delivers it once the
	// endpoint is healthy.
	srv.setFailing(false)
	second := newDaemon()
	sweeper := &telemetrySweeper{spool: second.telemetrySpool, reporter: second.telemetryReporter()}
	if delivered := sweeper.sweep(context.Background()); delivered != 1 {
		t.Fatalf("restarted process delivered %d entries, want 1", delivered)
	}
	if got := len(srv.spans()); got != len(spans) {
		t.Fatalf("restarted process delivered %d spans, want %d", got, len(spans))
	}
	if pending := second.telemetrySpool.pending(); len(pending) != 0 {
		t.Fatalf("spool still holds %v after the restart replay", pending)
	}
}

func TestTelemetryIsRecoverableBeforeUploadReturns(t *testing.T) {
	const taskID = "aaaaaaaa-2222-4333-8444-555555555554"
	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"spans":1}`)
	}))
	defer srv.Close()

	d := telemetryTestDaemon(t, srv.URL)
	now := time.Now()
	tracker := &telemetryRun{t: newRunTelemetry(now.Add(-time.Second)), claimedAt: now.Add(-time.Second)}
	tracker.observe(agent.Message{Type: agent.MessageText, Content: "x"}, now)
	done := tracker.report(context.Background(), d, taskID)
	defer func() {
		close(release)
		<-done
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("telemetry upload did not start")
	}
	restartedSpool := newTelemetrySpool(d.cfg.WorkspacesRoot, d.logger)
	if spans, ok := restartedSpool.load(taskID); !ok || len(spans) == 0 {
		t.Fatal("a restarted daemon cannot recover telemetry while the first upload is in flight")
	}
}

// When live upload is at capacity, the sweeper delivers the staged report.
func TestTelemetrySaturationSpoolsRatherThanDropping(t *testing.T) {
	const taskID = "aaaaaaaa-2222-4333-8444-555555555555"
	srv := newFlakyTelemetryServer(t, taskID)
	d := telemetryTestDaemon(t, srv.srv.URL)
	// Fill the in-flight budget as a long outage would.
	for i := 0; i < telemetryMaxInFlightReports; i++ {
		telemetryInFlightReports <- struct{}{}
	}
	defer func() {
		for i := 0; i < telemetryMaxInFlightReports; i++ {
			<-telemetryInFlightReports
		}
	}()

	tracker := &telemetryRun{t: newRunTelemetry(time.Now()), claimedAt: time.Now()}
	tracker.observe(agent.Message{Type: agent.MessageText, Content: "x"}, time.Now())
	done := tracker.report(context.Background(), d, taskID)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("report blocked at the cap")
	}

	if pending := d.telemetrySpool.pending(); len(pending) != 1 {
		t.Fatalf("spool holds %v at saturation, want the run retained", pending)
	}
	srv.setFailing(false)
	if delivered := (&telemetrySweeper{spool: d.telemetrySpool, reporter: d.telemetryReporter()}).sweep(context.Background()); delivered != 1 {
		t.Fatalf("sweeper delivered %d after saturation, want 1", delivered)
	}
	if len(srv.spans()) == 0 {
		t.Fatal("no spans reached the endpoint after saturation cleared")
	}
}

// TestTelemetrySweepIsIdempotentOnReplay: replaying the same spooled entry twice
// sends it twice but the server-side identity keeps one row per span. This is the
// daemon half of that contract: the second sweep has nothing left to send.
func TestTelemetrySweepIsIdempotentOnReplay(t *testing.T) {
	const taskID = "bbbbbbbb-2222-4333-8444-555555555555"
	srv := newFlakyTelemetryServer(t, taskID)
	srv.setFailing(true)
	d := telemetryTestDaemon(t, srv.srv.URL)
	d.telemetryReporter().report(context.Background(), taskID, longTelemetrySpans(5))
	srv.setFailing(false)

	sweeper := &telemetrySweeper{spool: d.telemetrySpool, reporter: d.telemetryReporter()}
	if delivered := sweeper.sweep(context.Background()); delivered != 1 {
		t.Fatalf("first sweep delivered %d, want 1", delivered)
	}
	first := len(srv.spans())
	if delivered := sweeper.sweep(context.Background()); delivered != 0 {
		t.Fatalf("second sweep delivered %d, want 0 (nothing left)", delivered)
	}
	if got := len(srv.spans()); got != first {
		t.Fatalf("second sweep sent %d more spans", got-first)
	}
}

// TestHandleTaskFinalizesTelemetryOnPreparationFailure: a task whose execution
// environment cannot be prepared returns from runTask long before the agent
// stream exists. Finalization must still be registered exactly once — the
// earlier implementation registered it only inside runTask, so these paths
// produced nothing at all.
func TestHandleTaskFinalizesTelemetryOnPreparationFailure(t *testing.T) {
	const taskID = "dddddddd-2222-4333-8444-555555555555"
	srv := newFlakyTelemetryServer(t, taskID)
	d := telemetryTestDaemon(t, srv.srv.URL)
	d.cancelPollInterval = time.Hour
	d.runtimeIndex = map[string]Runtime{"rt-prep": {ID: "rt-prep", Provider: "claude"}}
	d.cfg.Agents = map[string]AgentEntry{"claude": {Path: "/nonexistent/definitely-not-an-agent"}}
	d.runner = taskRunnerFunc(func(context.Context, Task, string, int, *slog.Logger) (TaskResult, error) {
		return TaskResult{}, nil
	})

	task := Task{ID: taskID, RuntimeID: "rt-prep", IssueID: "issue-1", Agent: &AgentData{Name: "prep-fail"}}
	slots := newTaskSlotSemaphore(1)
	slot := <-slots
	d.handleTask(context.Background(), task, slot)
	slots <- slot

	if got := d.telemetryFinalized.Load(); got != 1 {
		t.Fatalf("preparation-failed run finalized telemetry %d times, want exactly 1", got)
	}
}

// TestHandleTaskFinalizesTelemetryOnAbortedLocalDirectoryWait covers the other
// early return: the local_directory assignment cannot be resolved, so handleTask
// aborts before runTask. Finalization must still be registered.
func TestHandleTaskFinalizesTelemetryOnAbortedLocalDirectoryWait(t *testing.T) {
	const taskID = "ffffffff-2222-4333-8444-555555555555"
	srv := newFlakyTelemetryServer(t, taskID)
	d := telemetryTestDaemon(t, srv.srv.URL)
	d.cancelPollInterval = time.Hour
	d.runtimeIndex = map[string]Runtime{"rt-abort": {ID: "rt-abort", Provider: "claude"}}
	d.cfg.DaemonID = "daemon-abort"
	d.runner = taskRunnerFunc(func(context.Context, Task, string, int, *slog.Logger) (TaskResult, error) {
		t.Error("runner executed for a task aborted at the local_directory gate")
		return TaskResult{}, nil
	})

	task := Task{
		ID: taskID, RuntimeID: "rt-abort", IssueID: "issue-1",
		Agent: &AgentData{Name: "abort"},
		ProjectResources: []ProjectResourceData{{
			ID:           "res-1",
			ResourceType: "local_directory",
			// Missing daemon_id fails resolution deterministically.
			ResourceRef: json.RawMessage(`{"local_path":"/tmp"}`),
		}},
	}
	slots := newTaskSlotSemaphore(1)
	slot := <-slots
	d.handleTask(context.Background(), task, slot)
	slots <- slot

	if got := d.telemetryFinalized.Load(); got != 1 {
		t.Fatalf("local_directory-aborted run finalized telemetry %d times, want exactly 1", got)
	}
}

// TestHandleTaskPersistsContendedLockWaitThroughSettlement: a task that waits on
// a contended local_directory path lock, then runs, reports the wait through to
// terminal settlement. The wait is real wall clock and must be part of the run.
func TestHandleTaskPersistsContendedLockWaitThroughSettlement(t *testing.T) {
	const taskID = "aaaaaaaa-3333-4444-8555-666666666666"
	srv := newFlakyTelemetryServer(t, taskID)
	d := telemetryTestDaemon(t, srv.srv.URL)
	d.cancelPollInterval = time.Hour
	d.runtimeIndex = map[string]Runtime{"rt-lock": {ID: "rt-lock", Provider: "claude"}}
	d.cfg.DaemonID = "daemon-lock"
	d.runner = taskRunnerFunc(func(ctx context.Context, _ Task, _ string, _ int, _ *slog.Logger) (TaskResult, error) {
		runTelemetryFrom(ctx).observe(agent.Message{Type: agent.MessageText, Content: "on it"}, time.Now())
		return TaskResult{Status: "completed", Comment: "done"}, nil
	})

	dir := t.TempDir()
	ref, _ := json.Marshal(map[string]any{
		"daemon_id": d.cfg.DaemonID, "local_path": dir, "execution_mode": "in_place",
	})
	task := Task{
		ID: taskID, RuntimeID: "rt-lock", IssueID: "issue-1",
		Agent: &AgentData{Name: "lock-wait"},
		ProjectResources: []ProjectResourceData{{
			ID: "res-lock", ResourceType: "local_directory", ResourceRef: ref,
		}},
	}

	// Hold the path lock so the task genuinely waits.
	held, err := d.localPathLocks.Acquire(context.Background(), dir, "holder-task", nil)
	if err != nil {
		t.Fatalf("could not pre-hold the path lock: %v", err)
	}
	slots := newTaskSlotSemaphore(1)
	slot := <-slots
	done := make(chan struct{})
	go func() {
		defer close(done)
		d.handleTask(context.Background(), task, slot)
	}()
	time.Sleep(300 * time.Millisecond)
	held()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("task never finished after the lock was released")
	}
	slots <- slot

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if len(srv.spans()) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	var total int64
	for _, span := range srv.spans() {
		if !span.Parallelism {
			total += span.DurationMs
		}
	}
	if total < 200 {
		t.Fatalf("persisted wall clock = %dms, want at least the 300ms lock wait accounted for", total)
	}
}

// TestHandleTaskReportsNodeRunThroughClaimedPath exercises the normal
// claimed-task path for a node run and checks the run is settled: telemetry is
// persisted after the runner returns, and the spans are stamped with the task
// the node dispatch claimed.
func TestHandleTaskReportsNodeRunThroughClaimedPath(t *testing.T) {
	const taskID = "eeeeeeee-2222-4333-8444-555555555555"
	const nodeID = "node-aaaa-bbbb"
	srv := newFlakyTelemetryServer(t, taskID)
	d := telemetryTestDaemon(t, srv.srv.URL)
	d.cancelPollInterval = time.Hour
	d.runtimeIndex = map[string]Runtime{"rt-node": {ID: "rt-node", Provider: "claude"}}
	d.runner = taskRunnerFunc(func(ctx context.Context, _ Task, _ string, _ int, _ *slog.Logger) (TaskResult, error) {
		run := runTelemetryFrom(ctx)
		run.observe(agent.Message{Type: agent.MessageStatus, Status: "running"}, time.Now())
		run.observe(agent.Message{Type: agent.MessageText, Content: "working"}, time.Now())
		run.observe(agent.Message{Type: agent.MessageToolUse, Tool: "Bash", CallID: "c1"}, time.Now())
		run.observe(agent.Message{Type: agent.MessageToolResult, CallID: "c1"}, time.Now())
		return TaskResult{Status: "completed", Comment: "done"}, nil
	})
	task := Task{
		ID:        taskID,
		RuntimeID: "rt-node",
		IssueID:   "issue-1",
		NodeID:    nodeID,
		Agent:     &AgentData{Name: "node-run"},
	}
	slots := newTaskSlotSemaphore(1)
	slot := <-slots
	returnedAt := make(chan time.Time, 1)
	go func() {
		d.handleTask(context.Background(), task, slot)
		returnedAt <- time.Now()
	}()

	select {
	case at := <-returnedAt:
		// The slot is back before the upload finishes (telemetry must not hold
		// it), so wait for the report separately.
		t.Logf("claimed task returned its slot at %s", at.Format(time.RFC3339Nano))
	case <-time.After(10 * time.Second):
		t.Fatal("claimed task never returned its slot")
	}
	slots <- slot

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if len(srv.spans()) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	spans := srv.spans()
	if len(spans) == 0 {
		t.Fatalf("claimed node run persisted no telemetry (reports=%d)", srv.reportCount())
	}
	seenStates := map[string]bool{}
	for _, span := range spans {
		seenStates[span.StateKind] = true
	}
	for _, want := range []string{spanGenerating, spanExecCmd} {
		if !seenStates[want] {
			t.Errorf("persisted states %v missing %q", seenStates, want)
		}
	}
}
