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
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

// telemetryRecorder is a stub daemon API that records what the daemon reports:
// the telemetry batches, and the status polls the cancellation watcher makes.
type telemetryRecorder struct {
	srv *httptest.Server

	mu         sync.Mutex
	telemetry  []TaskTelemetrySpanData
	reportErr  int           // HTTP status to return for telemetry (0 = 200)
	pruned     bool          // when set, the status poll reports a terminal state
	reportWait time.Duration // delay before answering a telemetry POST
	posts      int
}

func newTelemetryRecorder(t *testing.T, taskID string) *telemetryRecorder {
	t.Helper()
	rec := &telemetryRecorder{}
	rec.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/tasks/"+taskID+"/telemetry"):
			var batch TaskTelemetryBatchRequest
			body, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(body, &batch)
			rec.mu.Lock()
			rec.posts++
			wait, status := rec.reportWait, rec.reportErr
			rec.mu.Unlock()
			if wait > 0 {
				time.Sleep(wait)
			}
			if status != 0 {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"error":"nope"}`))
				return
			}
			rec.mu.Lock()
			rec.telemetry = append(rec.telemetry, batch.Spans...)
			rec.mu.Unlock()
			_, _ = w.Write([]byte(`{"spans":` + itoa(len(batch.Spans)) + `}`))
		case strings.HasSuffix(r.URL.Path, "/tasks/"+taskID+"/status"):
			rec.mu.Lock()
			pruned := rec.pruned
			rec.mu.Unlock()
			if pruned {
				_, _ = w.Write([]byte(`{"status":"cancelled"}`))
				return
			}
			_, _ = w.Write([]byte(`{"status":"running"}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(rec.srv.Close)
	return rec
}

func (r *telemetryRecorder) spans() []TaskTelemetrySpanData {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]TaskTelemetrySpanData, len(r.telemetry))
	copy(out, r.telemetry)
	return out
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// fakeStreamBackend replays a scripted message stream with real delays, so the
// daemon's drain loop observes it exactly as it would observe a provider.
type fakeStreamBackend struct {
	script []timedMessage
}

type timedMessage struct {
	after time.Duration // elapsed since the previous message
	msg   agent.Message
}

func (f *fakeStreamBackend) Execute(ctx context.Context, _ string, _ agent.ExecOptions) (*agent.Session, error) {
	msgs := make(chan agent.Message, len(f.script))
	result := make(chan agent.Result, 1)
	go func() {
		defer close(msgs)
		for _, step := range f.script {
			select {
			case <-ctx.Done():
				result <- agent.Result{Status: "aborted"}
				close(result)
				return
			case <-time.After(step.after):
			}
			msgs <- step.msg
		}
		result <- agent.Result{Status: "completed", Output: "done"}
		close(result)
	}()
	return &agent.Session{Messages: msgs, Result: result}, nil
}

// TestRunTelemetryEndToEndFromStream drives the real drain loop with a fake
// provider stream and checks that what reaches the server is a complete,
// non-overlapping account of the run: every second after the claim is in exactly
// one span, the tool identities are right, and per-request usage lands on the
// interval that spent it.
func TestRunTelemetryEndToEndFromStream(t *testing.T) {
	const taskID = "aaaaaaaa-1111-4222-8333-444444444444"
	rec := newTelemetryRecorder(t, taskID)

	d := New(Config{ServerBaseURL: rec.srv.URL, WorkspacesRoot: t.TempDir()}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	d.cancelPollInterval = time.Hour

	first := agent.TokenUsage{InputTokens: 800, OutputTokens: 90, CacheReadTokens: 2400}
	second := agent.TokenUsage{InputTokens: 40, OutputTokens: 60, CacheReadTokens: 3160}
	backend := &fakeStreamBackend{script: []timedMessage{
		{0, agent.Message{Type: agent.MessageStatus, Status: "running"}},
		{120 * time.Millisecond, agent.Message{Type: agent.MessageThinking, Content: "plan"}},
		{80 * time.Millisecond, agent.Message{Type: agent.MessageText, Content: "running it", Usage: &first}},
		{40 * time.Millisecond, agent.Message{Type: agent.MessageToolUse, Tool: "Bash", CallID: "build"}},
		{200 * time.Millisecond, agent.Message{Type: agent.MessageToolResult, CallID: "build", Output: "ok"}},
		{40 * time.Millisecond, agent.Message{Type: agent.MessageToolUse, Tool: "Read", CallID: "f"}},
		{80 * time.Millisecond, agent.Message{Type: agent.MessageToolResult, CallID: "f", Output: "x"}},
		{40 * time.Millisecond, agent.Message{Type: agent.MessageText, Content: "finished", Usage: &second}},
	}}

	// The tracker starts here, as handleTask does before runTask.
	tracker := &telemetryRun{t: newRunTelemetry(time.Now()), claimedAt: time.Now()}
	ctx := withRunTelemetry(context.Background(), tracker)

	_, _, err := d.executeAndDrain(ctx, backend, "go", agent.ExecOptions{
		Cwd: t.TempDir(), Timeout: 30 * time.Second,
	}, slog.New(slog.NewTextHandler(io.Discard, nil)), taskID, "", new(atomic.Int32))
	if err != nil {
		t.Fatalf("drain: %v", err)
	}
	// The run's report runs from runTask's defer; here it is called directly.
	tracker.addResultUsage(nil)
	// report ships on a detached goroutine so a finished run's slot is never
	// held by telemetry; wait for that send here.
	select {
	case <-tracker.report(ctx, d, taskID):
	case <-time.After(telemetrySendBudget + 5*time.Second):
		t.Fatal("telemetry send did not finish")
	}

	spans := rec.spans()
	if len(spans) == 0 {
		t.Fatal("no telemetry reached the server")
	}

	// Wall clock: spans must tile the run. Rebuild intervals and check that no
	// time between the first start and the last end is unaccounted for.
	type interval struct{ start, end time.Time }
	var ivs []interval
	for _, span := range spans {
		start, err := time.Parse(time.RFC3339Nano, span.StartedAt)
		if err != nil {
			t.Fatalf("span start %q: %v", span.StartedAt, err)
		}
		end, err := time.Parse(time.RFC3339Nano, span.EndedAt)
		if err != nil {
			t.Fatalf("span end %q: %v", span.EndedAt, err)
		}
		if end.Before(start) {
			t.Errorf("span %q ends before it starts: %+v", span.StateKind, span)
		}
		ivs = append(ivs, interval{start, end})
	}
	for i := 1; i < len(ivs); i++ {
		if ivs[i].start.Before(ivs[i-1].end) {
			t.Errorf("spans %d and %d overlap", i-1, i)
		}
		if ivs[i].start.Sub(ivs[i-1].end) > 2*time.Millisecond {
			t.Errorf("gap of %s between span %d and %d", ivs[i].start.Sub(ivs[i-1].end), i-1, i)
		}
	}

	// Command identity: exactly one exec_cmd for the Bash call, one tool for the
	// Read, and no wait span carrying a call id.
	var execs, tools, waits int
	for _, span := range spans {
		switch span.StateKind {
		case "exec_cmd":
			execs++
			if span.CallID != "build" || span.ToolName != "Bash" {
				t.Errorf("exec_cmd span has wrong call identity: %+v", span)
			}
		case "tool":
			tools++
			if span.CallID != "f" {
				t.Errorf("tool span has wrong call identity: %+v", span)
			}
		case "wait_reply", "wait_bg", "pending_sched", "queue_key", "thinking", "generating":
			waits++
			if span.CallID != "" {
				t.Errorf("non-tool span carries a call id: %+v", span)
			}
		}
	}
	if execs != 1 || tools != 1 {
		t.Errorf("exec_cmd=%d tool=%d, want one of each", execs, tools)
	}

	// Tokens: provider figures, on model intervals only, and the run total is the
	// provider's own sum.
	var totalIn, totalOut, totalCached int64
	for _, span := range spans {
		if span.CallID != "" && (span.InputTokens != 0 || span.OutputTokens != 0) {
			t.Errorf("tool span carries tokens: %+v", span)
		}
		totalIn += span.InputTokens
		totalOut += span.OutputTokens
		totalCached += span.CachedInputTokens
		if span.InputTokens > 0 && span.TokenSource != "provider" {
			t.Errorf("token source = %q, want provider", span.TokenSource)
		}
	}
	if totalIn != 840 || totalOut != 150 || totalCached != 5560 {
		t.Errorf("tokens = %d/%d/%d, want the provider's 840/150/5560", totalIn, totalOut, totalCached)
	}
}

// TestRunTelemetrySlowEndpointDoesNotHoldTheRun: telemetry is observability, so a
// stuck endpoint must not keep the run alive or fail it. The report is bounded
// by its own detached timeout and the caller is never blocked on it.
func TestRunTelemetrySlowEndpointDoesNotHoldTheRun(t *testing.T) {
	const taskID = "bbbbbbbb-1111-4222-8333-444444444444"
	rec := newTelemetryRecorder(t, taskID)
	rec.mu.Lock()
	rec.reportWait = 30 * time.Second // far longer than the report budget
	rec.mu.Unlock()

	d := New(Config{ServerBaseURL: rec.srv.URL, WorkspacesRoot: t.TempDir()}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	recorder := &slowRecorder{}
	d.logger = slog.New(recorder)

	tracker := &telemetryRun{t: newRunTelemetry(time.Now()), claimedAt: time.Now()}
	ctx := withRunTelemetry(context.Background(), tracker)
	tracker.observe(agent.Message{Type: agent.MessageText, Content: "x"}, time.Now())

	// report() must return promptly: the run's slot comes back here.
	returned := make(chan struct{})
	var done <-chan struct{}
	go func() {
		defer close(returned)
		done = tracker.report(ctx, d, taskID)
	}()
	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		t.Fatal("report blocked the caller on a slow telemetry endpoint")
	}
	// The detached send gives up inside its own budget rather than waiting on
	// the endpoint.
	select {
	case <-done:
	case <-time.After(telemetrySendBudget + 5*time.Second):
		t.Fatal("detached telemetry send outlived its budget")
	}
	// A failed report must be logged, not raised: the run's own outcome is not
	// this path's to change.
	if !recorder.sawLevel(slog.LevelWarn) {
		t.Error("a failed telemetry report was not logged as a warning")
	}
}

// slowRecorder captures log records so a test can assert a warning was emitted.
type slowRecorder struct {
	mu     sync.Mutex
	levels []slog.Level
}

func (r *slowRecorder) Enabled(context.Context, slog.Level) bool { return true }
func (r *slowRecorder) Handle(_ context.Context, rec slog.Record) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.levels = append(r.levels, rec.Level)
	return nil
}
func (r *slowRecorder) WithAttrs([]slog.Attr) slog.Handler { return r }
func (r *slowRecorder) WithGroup(string) slog.Handler      { return r }

func (r *slowRecorder) sawLevel(level slog.Level) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, l := range r.levels {
		if l == level {
			return true
		}
	}
	return false
}

// TestPrunedRunReturnsSlotWithSlowTelemetry is the review's "preserve pruning and
// slot return under a slow/unavailable telemetry endpoint" case, end to end
// through handleTask: a run is pruned, its slot must come back promptly, and the
// telemetry endpoint answering only after a long delay must not be what the slot
// waits on.
func TestPrunedRunReturnsSlotWithSlowTelemetry(t *testing.T) {
	const taskID = "cccccccc-1111-4222-8333-444444444444"
	const runtimeID = "rt-slow-telemetry"
	rec := newTelemetryRecorder(t, taskID)
	rec.mu.Lock()
	rec.reportWait = 25 * time.Second
	rec.mu.Unlock()

	d := New(Config{ServerBaseURL: rec.srv.URL, WorkspacesRoot: t.TempDir()}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	d.cancelPollInterval = 20 * time.Millisecond
	d.runtimeIndex = map[string]Runtime{runtimeID: {ID: runtimeID, Provider: "claude"}}

	started := make(chan struct{}, 1)
	d.runner = taskRunnerFunc(func(runCtx context.Context, _ Task, _ string, _ int, _ *slog.Logger) (TaskResult, error) {
		started <- struct{}{}
		// Emit a little stream so the tracker has something to report.
		if run := runTelemetryFrom(runCtx); run != nil {
			run.observe(agent.Message{Type: agent.MessageText, Content: "working"}, time.Now())
			run.observe(agent.Message{Type: agent.MessageToolUse, Tool: "Bash", CallID: "c"}, time.Now())
		}
		<-runCtx.Done()
		return TaskResult{Status: "aborted"}, nil
	})

	slots := newTaskSlotSemaphore(1)
	slot := <-slots
	returned := make(chan time.Time, 1)
	go func() {
		defer func() { returned <- time.Now() }()
		defer func() { slots <- slot }()
		d.handleTask(context.Background(), Task{
			ID: taskID, RuntimeID: runtimeID, IssueID: "issue-1", WorkspaceID: "ws-1",
			Agent: &AgentData{Name: "pruned"},
		}, slot)
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("run never started")
	}

	// Prune it: the status poll sees the terminal status and cancels the run.
	rec.mu.Lock()
	rec.pruned = true
	rec.mu.Unlock()

	prunedAt := time.Now()
	select {
	case at := <-returned:
		elapsed := at.Sub(prunedAt)
		if elapsed > 3*time.Second {
			t.Fatalf("slot returned %s after pruning, want promptly (slow telemetry must not hold it)", elapsed)
		}
		t.Logf("pruned run returned its slot in %s with a 25s-slow telemetry endpoint", elapsed)
	case <-time.After(10 * time.Second):
		t.Fatal("slot never returned after pruning")
	}
}

// TestRunTelemetryReportChunksLongRun drives the reporter itself, not the
// endpoint: a run with more spans than one body can carry must be sent as
// several chunks and arrive completely. This is the daemon half of the review's
// >512-span case; the server half (an idempotent replay per chunk) is
// TestRunTelemetryLongRunPersistsCompletely in cmd/server.
func TestRunTelemetryReportChunksLongRun(t *testing.T) {
	const taskID = "cccccccc-1111-4222-8333-444444444444"
	rec := newTelemetryRecorder(t, taskID)

	d := New(Config{ServerBaseURL: rec.srv.URL, WorkspacesRoot: t.TempDir()}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	reporter := &telemetryReporter{client: d.client, log: d.logger}

	const total = 2*telemetryChunk + 137
	base := time.Now().UTC().Add(-time.Hour).Truncate(time.Millisecond)
	spans := make([]telemetrySpan, 0, total)
	for i := 0; i < total; i++ {
		start := base.Add(time.Duration(i) * 10 * time.Millisecond)
		spans = append(spans, telemetrySpan{
			StateKind: spanThinking,
			StartedAt: start,
			EndedAt:   start.Add(10 * time.Millisecond),
		})
	}

	reporter.report(context.Background(), taskID, spans)

	rec.mu.Lock()
	posts := rec.posts
	rec.mu.Unlock()
	if want := (total + telemetryChunk - 1) / telemetryChunk; posts != want {
		t.Fatalf("report sent %d posts, want %d chunks", posts, want)
	}
	got := rec.spans()
	if len(got) != total {
		t.Fatalf("server received %d spans, want all %d", len(got), total)
	}
	seen := map[string]bool{}
	for _, span := range got {
		seen[span.StartedAt] = true
	}
	if len(seen) != total {
		t.Fatalf("received %d distinct spans, want %d (a chunk was lost or repeated)", len(seen), total)
	}
}

// TestRunTelemetryLaunchTimeline starts where the review's third case does: a
// task that sat in the platform queue, was dispatched, and then waited for the
// daemon's local slot, with the provider's first byte a full second after the
// claim. Every second from the server's created_at to the run's end must be
// exactly one span, so neither queue accounting nor the opening second can hide.
//
// The second before the first byte is classified by what the run was actually
// doing, which the daemon knows from the agent's startup status: before the
// process reports in it is still setting up (`pending_sched`), afterwards it is
// waiting for the model (`wait_reply`). Both cases are exercised.
func TestRunTelemetryLaunchTimeline(t *testing.T) {
	cases := []struct {
		name        string
		startupAt   time.Duration // when the agent reports ready; 0 = never
		wantSchedMs [2]int64      // min, max for pending_sched
		wantReplyMs [2]int64      // min, max for wait_reply
	}{
		{name: "no startup status", startupAt: 0, wantSchedMs: [2]int64{2900, 3200}},
		{name: "startup status at 250ms", startupAt: 250 * time.Millisecond,
			wantSchedMs: [2]int64{2100, 2400}, wantReplyMs: [2]int64{600, 900}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			const taskID = "dddddddd-1111-4222-8333-444444444444"
			rec := newTelemetryRecorder(t, taskID)

			d := New(Config{ServerBaseURL: rec.srv.URL, WorkspacesRoot: t.TempDir()}, slog.New(slog.NewTextHandler(io.Discard, nil)))
			d.cancelPollInterval = time.Hour

			// The server's instants: queued, dispatched 3 s later, claimed 2 s after that.
			claimedAt := time.Now().UTC().Truncate(time.Millisecond)
			createdAt := claimedAt.Add(-5 * time.Second)
			dispatchedAt := claimedAt.Add(-2 * time.Second)
			task := Task{
				ID:           taskID,
				CreatedAt:    createdAt.Format(time.RFC3339Nano),
				DispatchedAt: dispatchedAt.Format(time.RFC3339Nano),
			}

			tracker := &telemetryRun{t: newRunTelemetry(claimedAt), claimedAt: claimedAt}
			tracker.seedHandoff(task)
			ctx := withRunTelemetry(context.Background(), tracker)

			// The first provider byte is one second after the claim — the
			// review's initial-hole case, exercised through the real drain loop.
			usage := agent.TokenUsage{InputTokens: 120, OutputTokens: 30, CacheReadTokens: 800}
			script := []timedMessage{}
			if tc.startupAt > 0 {
				script = append(script, timedMessage{tc.startupAt, agent.Message{Type: agent.MessageStatus, Status: "running"}})
			}
			firstByteAt := time.Second
			firstAfter := firstByteAt
			if tc.startupAt > 0 {
				firstAfter = firstByteAt - tc.startupAt
			}
			script = append(script,
				timedMessage{firstAfter, agent.Message{Type: agent.MessageText, Content: "on it", Usage: &usage}},
				timedMessage{100 * time.Millisecond, agent.Message{Type: agent.MessageToolUse, Tool: "Bash", CallID: "cmd"}},
				timedMessage{400 * time.Millisecond, agent.Message{Type: agent.MessageToolResult, CallID: "cmd", Output: "ok"}},
				timedMessage{50 * time.Millisecond, agent.Message{Type: agent.MessageText, Content: "done"}},
			)
			if _, _, err := d.executeAndDrain(ctx, &fakeStreamBackend{script: script}, "go", agent.ExecOptions{
				Cwd: t.TempDir(), Timeout: 30 * time.Second,
			}, slog.New(slog.NewTextHandler(io.Discard, nil)), taskID, "", new(atomic.Int32)); err != nil {
				t.Fatalf("drain: %v", err)
			}
			tracker.addResultUsage(nil)
			select {
			case <-tracker.report(ctx, d, taskID):
			case <-time.After(telemetrySendBudget + 5*time.Second):
				t.Fatal("telemetry send did not finish")
			}

			spans := rec.spans()
			if len(spans) == 0 {
				t.Fatal("no telemetry reached the server")
			}
			parse := func(raw string) time.Time {
				parsed, err := time.Parse(time.RFC3339Nano, raw)
				if err != nil {
					t.Fatalf("span instant %q: %v", raw, err)
				}
				return parsed
			}
			first, last := parse(spans[0].StartedAt), parse(spans[0].EndedAt)
			for _, span := range spans {
				start, end := parse(span.StartedAt), parse(span.EndedAt)
				if start.Before(first) {
					first = start
				}
				if end.After(last) {
					last = end
				}
			}
			if !first.Equal(createdAt) {
				t.Errorf("first span starts at %s, want the server's created_at %s", first, createdAt)
			}
			states := map[string]bool{}
			byState := map[string]int64{}
			for i, span := range spans {
				states[span.StateKind] = true
				byState[span.StateKind] += parse(span.EndedAt).Sub(parse(span.StartedAt)).Milliseconds()
				if i == 0 {
					continue
				}
				prevEnd := parse(spans[i-1].EndedAt)
				start := parse(span.StartedAt)
				if start.Before(prevEnd) {
					t.Errorf("span %d (%s) overlaps its predecessor", i, span.StateKind)
				}
				if gap := start.Sub(prevEnd); gap > 2*time.Millisecond {
					t.Errorf("gap of %s before span %d (%s) — a run must have no unaccounted time", gap, i, span.StateKind)
				}
			}
			for _, want := range []string{"queue_key", "pending_sched", "generating", "exec_cmd"} {
				if !states[want] {
					t.Errorf("no %s span in the launch timeline: %v", want, states)
				}
			}
			// queue_key is the platform's hold and pending_sched the delivery plus
			// local readiness, matching the server's instants rather than a guess.
			if got := byState["queue_key"]; got < 2900 || got > 3100 {
				t.Errorf("queue_key = %dms, want ~3000ms", got)
			}
			if got := byState["pending_sched"]; got < tc.wantSchedMs[0] || got > tc.wantSchedMs[1] {
				t.Errorf("pending_sched = %dms, want %d-%dms", got, tc.wantSchedMs[0], tc.wantSchedMs[1])
			}
			if tc.wantReplyMs[1] > 0 {
				if got := byState["wait_reply"]; got < tc.wantReplyMs[0] || got > tc.wantReplyMs[1] {
					t.Errorf("wait_reply = %dms, want %d-%dms", got, tc.wantReplyMs[0], tc.wantReplyMs[1])
				}
			}
			if last.Before(claimedAt.Add(time.Second)) {
				t.Errorf("run ends at %s, before the provider's first byte at %s", last, claimedAt.Add(time.Second))
			}
		})
	}
}
