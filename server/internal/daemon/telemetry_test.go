package daemon

import (
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

func at(base time.Time, d time.Duration) time.Time { return base.Add(d) }

// TestRunTelemetryClassifiesAllEightStates drives one run through every state the
// spec names and checks the exact interval sequence. This is the unit-level
// statement of the acceptance criterion "eight states, no missing duration".
func TestRunTelemetryClassifiesAllEightStates(t *testing.T) {
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	// Pre-run waits: queue_key and pending_sched from the handoff windows. The
	// pending_sched half ends exactly at the claim, where the tracker starts, so
	// the seeded intervals are contiguous with the run.
	pre := HandoffWait(at(base, -20*time.Second), at(base, -10*time.Second), 0)
	delivery, ok := (PreRunWait{State: spanPendingSched, Start: at(base, -10*time.Second), End: base}).span()
	if !ok {
		t.Fatal("delivery wait is invalid")
	}
	pre = append(pre, delivery)
	run := newRunTelemetry(base, pre...)

	// wait_reply -> thinking -> generating -> tool -> exec_cmd -> wait_bg -> tool
	run.observe(agent.Message{Type: agent.MessageStatus, Status: "running"}, at(base, 0))
	run.observe(agent.Message{Type: agent.MessageThinking, Content: "hmm"}, at(base, 2*time.Second))
	run.observe(agent.Message{Type: agent.MessageText, Content: "answer"}, at(base, 5*time.Second))
	run.observe(agent.Message{Type: agent.MessageToolUse, Tool: "Read", CallID: "c1"}, at(base, 6*time.Second))
	run.observe(agent.Message{Type: agent.MessageToolResult, CallID: "c1"}, at(base, 7*time.Second))
	run.observe(agent.Message{Type: agent.MessageToolUse, Tool: "Bash", CallID: "c2"}, at(base, 8*time.Second))
	run.observe(agent.Message{Type: agent.MessageToolResult, CallID: "c2"}, at(base, 13*time.Second))
	run.observe(agent.Message{Type: agent.MessageToolUse, Tool: "Bash", CallID: "c3"}, at(base, 14*time.Second))
	run.observe(agent.Message{
		Type: agent.MessageToolResult, CallID: "c3",
		Output: `{"status":"async_launched"}`,
	}, at(base, 15*time.Second))
	// No model output yet: the run is waiting on the background subtask.
	spans := run.finish(at(base, 25*time.Second))

	want := []struct {
		state string
		start time.Duration
		end   time.Duration
	}{
		{spanQueueKey, -20 * time.Second, -10 * time.Second},
		{spanPendingSched, -10 * time.Second, 0},
		{spanWaitReply, 0, 2 * time.Second},
		{spanThinking, 2 * time.Second, 5 * time.Second},
		{spanGenerating, 5 * time.Second, 6 * time.Second},
		{spanTool, 6 * time.Second, 7 * time.Second},
		// The gap after a tool result ends in another tool call, so the model was
		// deciding what to do next: thinking, not waiting for a first byte.
		{spanThinking, 7 * time.Second, 8 * time.Second},
		{spanExecCmd, 8 * time.Second, 13 * time.Second},
		{spanThinking, 13 * time.Second, 14 * time.Second},
		{spanExecCmd, 14 * time.Second, 15 * time.Second},
		{spanWaitBG, 15 * time.Second, 25 * time.Second},
	}
	if len(spans) != len(want) {
		t.Fatalf("got %d spans, want %d: %+v", len(spans), len(want), spans)
	}
	for i, w := range want {
		got := spans[i]
		if got.StateKind != w.state {
			t.Errorf("span %d state = %q, want %q", i, got.StateKind, w.state)
		}
		if !got.StartedAt.Equal(at(base, w.start)) || !got.EndedAt.Equal(at(base, w.end)) {
			t.Errorf("span %d = [%s, %s], want [%s, %s]", i,
				got.StartedAt.Sub(base), got.EndedAt.Sub(base), w.start, w.end)
		}
	}
	summary := summarizeSpans(spans)
	// 20s of handoff (queue + delivery) plus the 25s run, with no gap anywhere.
	if summary.TotalMs != int64(45*time.Second/time.Millisecond) {
		t.Errorf("total wall = %dms, want 45000ms", summary.TotalMs)
	}
	if summary.ByStateMs[spanWaitReply] != int64(2*time.Second/time.Millisecond) {
		t.Errorf("wait_reply = %dms, want 2000ms (only the pre-first-byte wait)", summary.ByStateMs[spanWaitReply])
	}
	if summary.ByStateMs[spanThinking] != int64(5*time.Second/time.Millisecond) {
		t.Errorf("thinking = %dms, want 5000ms", summary.ByStateMs[spanThinking])
	}
}

// TestRunTelemetryBackgroundWait: a tool result that launched work in the
// background leaves the run waiting on a subtask (wait_bg), not on the model's
// first byte. Conflating the two is the blindness REQ-502 exists to remove.
func TestRunTelemetryBackgroundWait(t *testing.T) {
	base := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	run := newRunTelemetry(base)
	run.observe(agent.Message{Type: agent.MessageToolUse, Tool: "Bash", CallID: "bg1"}, at(base, 0))
	run.observe(agent.Message{
		Type: agent.MessageToolResult, CallID: "bg1",
		Output: `{"status":"async_launched","shellId":"sh-7"}`,
	}, at(base, time.Second))
	// Ten seconds of waiting on the subtask, then the model speaks again.
	run.observe(agent.Message{Type: agent.MessageText, Content: "build finished"}, at(base, 11*time.Second))
	spans := run.finish(at(base, 12*time.Second))

	want := []struct {
		state string
		start time.Duration
		end   time.Duration
	}{
		{spanExecCmd, 0, time.Second},
		{spanWaitBG, time.Second, 11 * time.Second},
		{spanGenerating, 11 * time.Second, 12 * time.Second},
	}
	// The tracker opens a pending_sched interval at its start; the tool call at
	// the same instant makes it zero-length, so it is dropped.
	if len(spans) != len(want) {
		t.Fatalf("spans = %+v", spans)
	}
	for i, w := range want {
		if spans[i].StateKind != w.state || !spans[i].StartedAt.Equal(at(base, w.start)) || !spans[i].EndedAt.Equal(at(base, w.end)) {
			t.Errorf("span %d = %q [%s, %s], want %q [%s, %s]", i, spans[i].StateKind,
				spans[i].StartedAt.Sub(base), spans[i].EndedAt.Sub(base), w.state, w.start, w.end)
		}
	}
	summary := summarizeSpans(spans)
	if summary.ByStateMs[spanWaitBG] != 10_000 {
		t.Errorf("wait_bg = %dms, want 10000ms", summary.ByStateMs[spanWaitBG])
	}
	if summary.ByStateMs[spanExecCmd] != 1_000 {
		t.Errorf("exec_cmd = %dms, want 1000ms", summary.ByStateMs[spanExecCmd])
	}
}

// TestRunTelemetryBackgroundToolByName: a call whose documented contract is to
// wait on a background shell is a wait even without an async marker.
func TestRunTelemetryBackgroundToolByName(t *testing.T) {
	base := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	run := newRunTelemetry(base)
	run.observe(agent.Message{Type: agent.MessageToolUse, Tool: "bashOutput", CallID: "b1"}, at(base, 0))
	run.observe(agent.Message{Type: agent.MessageToolResult, CallID: "b1", Output: "done so far"}, at(base, time.Second))
	spans := run.finish(at(base, 6*time.Second))
	if spans[len(spans)-1].StateKind != spanWaitBG {
		t.Fatalf("last span = %q, want wait_bg: %+v", spans[len(spans)-1].StateKind, spans)
	}
}

// TestRunTelemetrySecondToolBeforeResult: two tool_use messages without an
// intervening result are two calls running at once. The exclusive lane stays
// contiguous — the swimlane stacks it — while each call keeps its own identity
// and its true start, even though neither has returned yet.
func TestRunTelemetrySecondToolBeforeResult(t *testing.T) {
	base := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	run := newRunTelemetry(base)
	run.observe(agent.Message{Type: agent.MessageToolUse, Tool: "Read", CallID: "a"}, at(base, 0))
	run.observe(agent.Message{Type: agent.MessageToolUse, Tool: "Grep", CallID: "b"}, at(base, time.Second))
	spans := run.finish(at(base, 2*time.Second))
	assertTiled(t, spans, at(base, 0), at(base, 2*time.Second))

	// The lane is one row: call "a" held it until the run ended, so the clock is
	// accounted once. Call "b" has a true lifetime of its own (1s..2s) recorded
	// beside the lane.
	var lane, parallel []telemetrySpan
	for _, span := range spans {
		if span.StateKind != spanTool {
			continue
		}
		if span.Overlap {
			parallel = append(parallel, span)
		} else {
			lane = append(lane, span)
		}
	}
	if len(lane) != 1 || lane[0].CallID != "a" {
		t.Fatalf("lane tool rows = %+v, want one row for call a", lane)
	}
	if len(parallel) != 1 || parallel[0].CallID != "b" {
		t.Fatalf("parallel rows = %+v, want one row for call b", parallel)
	}
	if got := parallel[0].duration(); got != time.Second {
		t.Errorf("call b lifetime = %s, want 1s", got)
	}
	if summary := summarizeSpans(spans); summary.TotalMs != 2000 {
		t.Errorf("total wall = %dms, want 2000ms (parallel rows are not double counted)", summary.TotalMs)
	}
	if summary := summarizeSpans(spans); summary.OverlapMs != 1000 {
		t.Errorf("overlap = %dms, want the 1s both calls shared", summary.OverlapMs)
	}
}

// TestRunTelemetryFinishClosesOpenInterval: a run that dies mid-tool still yields
// a closed interval, so no observed wall clock is lost.
func TestRunTelemetryFinishClosesOpenInterval(t *testing.T) {
	base := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	run := newRunTelemetry(base)
	run.observe(agent.Message{Type: agent.MessageToolUse, Tool: "Bash", CallID: "c"}, at(base, time.Second))
	spans := run.finish(at(base, 5*time.Second))
	assertTiled(t, spans, at(base, 0), at(base, 5*time.Second))
	var open *telemetrySpan
	for i := range spans {
		if spans[i].StateKind == spanExecCmd {
			open = &spans[i]
		}
	}
	if open == nil {
		t.Fatalf("no exec_cmd interval in %+v", spans)
	}
	if !open.EndedAt.Equal(at(base, 5*time.Second)) {
		t.Errorf("open interval not closed at finish: %v", open.EndedAt)
	}
}

// TestRunTelemetryTokenAttribution: one run-level usage report is attributed to
// the last model interval, and inference_tokens records the prompt size so the
// prefix-cache hit rate is computable without knowing the provider.
func TestRunTelemetryTokenAttribution(t *testing.T) {
	base := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	run := newRunTelemetry(base)
	run.observe(agent.Message{Type: agent.MessageText, Content: "done"}, at(base, time.Second))
	run.addRunUsage(agent.TokenUsage{
		InputTokens: 1200, OutputTokens: 300, CacheReadTokens: 4800,
	}, at(base, 2*time.Second))
	spans := run.finish(at(base, 2*time.Second))
	summary := summarizeSpans(spans)
	if summary.Input != 1200 || summary.Output != 300 || summary.CachedIn != 4800 {
		t.Fatalf("tokens = input %d output %d cached %d", summary.Input, summary.Output, summary.CachedIn)
	}
	if summary.Inference != 6000 {
		t.Errorf("inference tokens = %d, want 6000 (input + cached)", summary.Inference)
	}
	if got := summary.CacheHitRate(); got < 0.799 || got > 0.801 {
		t.Errorf("cache hit rate = %v, want 0.8", got)
	}
}

func TestRunTelemetryNoUsageLeavesZeroes(t *testing.T) {
	base := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	run := newRunTelemetry(base)
	run.observe(agent.Message{Type: agent.MessageText, Content: "x"}, at(base, time.Second))
	run.addRunUsage(agent.TokenUsage{}, at(base, time.Second))
	summary := summarizeSpans(run.finish(at(base, time.Second)))
	if summary.Input != 0 || summary.Output != 0 || summary.CachedIn != 0 {
		t.Fatalf("zero usage produced tokens: %+v", summary)
	}
	if summary.CacheHitRate() != 0 {
		t.Errorf("cache rate with no inference = %v, want 0", summary.CacheHitRate())
	}
}

func TestHandoffWaitSplitsQueueAndScheduling(t *testing.T) {
	base := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	created := at(base, -30*time.Second)
	claimed := base

	// No local slot wait: the whole window is the platform queue.
	spans := HandoffWait(created, claimed, 0)
	if len(spans) != 1 || spans[0].StateKind != spanQueueKey {
		t.Fatalf("spans = %+v", spans)
	}
	if !spans[0].StartedAt.Equal(created) || !spans[0].EndedAt.Equal(claimed) {
		t.Errorf("queue span = [%v, %v]", spans[0].StartedAt, spans[0].EndedAt)
	}

	// 10s of it was a slot wait, and that lands at the end of the window.
	spans = HandoffWait(created, claimed, 10*time.Second)
	if len(spans) != 2 {
		t.Fatalf("spans = %+v", spans)
	}
	if spans[0].StateKind != spanQueueKey || spans[1].StateKind != spanPendingSched {
		t.Fatalf("order = %q,%q", spans[0].StateKind, spans[1].StateKind)
	}
	if !spans[1].EndedAt.Equal(claimed) || spans[1].EndedAt.Sub(spans[1].StartedAt) != 10*time.Second {
		t.Errorf("scheduling span = [%v,%v]", spans[1].StartedAt, spans[1].EndedAt)
	}

	// Degenerate inputs yield nothing rather than negative intervals.
	for _, tc := range []struct{ created, claimed time.Time }{
		{time.Time{}, claimed}, {created, time.Time{}}, {claimed, created}, {claimed, claimed},
	} {
		if got := HandoffWait(tc.created, tc.claimed, time.Second); len(got) != 0 {
			t.Errorf("HandoffWait(%v, %v) = %+v, want none", tc.created, tc.claimed, got)
		}
	}
}

// TestRunTelemetryOrdersSpans: the finished list is wall-clock ordered even when a
// pre-run wait is appended after the tracker started.
func TestRunTelemetryOrdersSpans(t *testing.T) {
	base := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	run := newRunTelemetry(base)
	run.observe(agent.Message{Type: agent.MessageText, Content: "x"}, at(base, 3*time.Second))
	run.spans = append(run.spans, mustSpan(PreRunWait{State: spanPendingSched, Start: at(base, -5*time.Second), End: at(base, -4*time.Second)}))
	spans := run.finish(at(base, 4*time.Second))
	for i := 1; i < len(spans); i++ {
		if spans[i].StartedAt.Before(spans[i-1].StartedAt) {
			t.Fatalf("spans out of order at %d: %+v", i, spans)
		}
	}
	if spans[0].StateKind != spanPendingSched {
		t.Errorf("first span = %q, want the pre-run wait", spans[0].StateKind)
	}
}

func mustSpan(wait PreRunWait) telemetrySpan {
	span, ok := wait.span()
	if !ok {
		panic("invalid test wait")
	}
	return span
}

func TestIsExecCommandTool(t *testing.T) {
	for _, name := range []string{"Bash", "bash", "exec_command", "Shell", "run_terminal_cmd", "Terminal"} {
		if !IsExecCommandTool(name) {
			t.Errorf("%q should be exec_cmd", name)
		}
	}
	for _, name := range []string{"Read", "Grep", "web_search", "", "Edit"} {
		if IsExecCommandTool(name) {
			t.Errorf("%q should not be exec_cmd", name)
		}
	}
}

// TestRunTelemetryApportionsCumulativeUsage: the provider reports one total for
// the run, so it must be split across the model intervals without losing or
// inventing a token — the bill ISS-15 sums has to equal the provider's figure.
func TestRunTelemetryApportionsCumulativeUsage(t *testing.T) {
	base := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	run := newRunTelemetry(base)
	// Two model turns, the second twice as long, separated by one tool call.
	run.observe(agent.Message{Type: agent.MessageText, Content: "first"}, at(base, 0))
	run.observe(agent.Message{Type: agent.MessageToolUse, Tool: "Read", CallID: "r1"}, at(base, 2*time.Second))
	run.observe(agent.Message{Type: agent.MessageToolResult, CallID: "r1"}, at(base, 3*time.Second))
	run.observe(agent.Message{Type: agent.MessageText, Content: "second"}, at(base, 3*time.Second))
	// Feed the cumulative report the way runTask does, then finish.
	run.addRunUsage(agent.TokenUsage{InputTokens: 1001, OutputTokens: 401, CacheReadTokens: 7001}, at(base, 9*time.Second))
	spans := run.finish(at(base, 9*time.Second))

	summary := summarizeSpans(spans)
	if summary.Input != 1001 || summary.Output != 401 || summary.CachedIn != 7001 {
		t.Fatalf("apportioned totals = %d/%d/%d, want 1001/401/7001", summary.Input, summary.Output, summary.CachedIn)
	}
	if summary.Inference != 8002 {
		t.Errorf("inference tokens = %d, want 8002", summary.Inference)
	}
	// The longer second turn carries the larger share of prompt tokens.
	var generated []telemetrySpan
	for _, span := range spans {
		if span.StateKind == spanGenerating {
			generated = append(generated, span)
		}
	}
	if len(generated) != 2 {
		t.Fatalf("generating intervals = %d, want 2", len(generated))
	}
	if generated[1].InputTokens <= generated[0].InputTokens {
		t.Errorf("shares not proportional to duration: %d then %d",
			generated[0].InputTokens, generated[1].InputTokens)
	}
	// Tool intervals never carry model tokens.
	for _, span := range spans {
		if span.CallID != "" && (span.InputTokens != 0 || span.OutputTokens != 0) {
			t.Errorf("tool span %q carries model tokens: %+v", span.ToolName, span)
		}
	}
}

// TestRunTelemetryApportionmentWithoutModelInterval: a run that died before the
// model spoke still records its tokens rather than dropping them.
func TestRunTelemetryApportionmentWithoutModelInterval(t *testing.T) {
	base := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	run := newRunTelemetry(base)
	run.addRunUsage(agent.TokenUsage{InputTokens: 10, OutputTokens: 2, CacheReadTokens: 5}, at(base, 0))
	summary := summarizeSpans(run.finish(at(base, 0)))
	if summary.Input != 10 || summary.Output != 2 || summary.CachedIn != 5 {
		t.Fatalf("tokens dropped: %+v", summary)
	}
}

// assertTiled checks the acceptance invariant that no wall clock is missing: the
// exclusive lane covers [from, to] exactly, with no gap and no overlap. Parallel
// rows are skipped — they repeat clock the lane already holds, and are asserted
// separately by assertCallLifetime.
func assertTiled(t *testing.T, spans []telemetrySpan, from, to time.Time) {
	t.Helper()
	lane := make([]telemetrySpan, 0, len(spans))
	for _, span := range spans {
		if !span.Overlap {
			lane = append(lane, span)
		}
	}
	spans = lane
	if len(spans) == 0 {
		t.Fatalf("no spans, want a tiling of [%s, %s]", from, to)
	}
	if !spans[0].StartedAt.Equal(from) {
		t.Errorf("first span starts at %s, want %s", spans[0].StartedAt, from)
	}
	for i := 1; i < len(spans); i++ {
		if spans[i].StartedAt.Before(spans[i-1].EndedAt) {
			t.Errorf("spans %d and %d overlap: %v..%v then %v..%v", i-1, i,
				spans[i-1].StartedAt, spans[i-1].EndedAt, spans[i].StartedAt, spans[i].EndedAt)
		}
		if spans[i].StartedAt.After(spans[i-1].EndedAt) {
			t.Errorf("gap between span %d end %v and span %d start %v", i-1,
				spans[i-1].EndedAt, i, spans[i].StartedAt)
		}
	}
	if last := spans[len(spans)-1].EndedAt; !last.Equal(to) {
		t.Errorf("last span ends at %s, want %s", last, to)
	}
}

// TestRunTelemetryCallResultOrdering is the review's command-timing case: a
// command starts at 0 s, a DIFFERENT call's result arrives at 1 s, and the
// matching result arrives at 2 s. The command's interval must be 2 s, not the
// 1 s the previous implementation recorded by closing whichever call was open.
func TestRunTelemetryCallResultOrdering(t *testing.T) {
	base := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	run := newRunTelemetry(base)
	run.observe(agent.Message{Type: agent.MessageText, Content: "run the build"}, at(base, 0))
	run.observe(agent.Message{Type: agent.MessageToolUse, Tool: "Bash", CallID: "build"}, at(base, 0))
	run.observe(agent.Message{Type: agent.MessageToolResult, CallID: "other", Output: "unrelated"}, at(base, 1*time.Second))
	run.observe(agent.Message{Type: agent.MessageToolResult, CallID: "build", Output: "ok"}, at(base, 2*time.Second))
	spans := run.finish(at(base, 2*time.Second))

	var build *telemetrySpan
	for i := range spans {
		if spans[i].CallID == "build" {
			build = &spans[i]
		}
	}
	if build == nil {
		t.Fatalf("no span for the build call: %+v", spans)
	}
	if build.duration() != 2*time.Second {
		t.Fatalf("build command recorded as %s, want 2s (a stranger's result must not close it)", build.duration())
	}
	if build.StateKind != spanExecCmd {
		t.Errorf("build state = %q, want exec_cmd", build.StateKind)
	}
	assertTiled(t, spans, at(base, 0), at(base, 2*time.Second))

	// A late duplicate of a result that already closed a call changes nothing.
	before := summarizeSpans(spans).TotalMs
	run.observe(agent.Message{Type: agent.MessageToolResult, CallID: "build", Output: "ok again"}, at(base, 3*time.Second))
	after := summarizeSpans(run.finish(at(base, 3*time.Second)))
	if after.TotalMs != before+1000 {
		t.Errorf("duplicate result changed the accounting: %dms then %dms", before, after.TotalMs)
	}
}

// TestRunTelemetryOverlappingCalls is the review's parallel-lifetime case: Read
// A starts at 0 s, Bash B starts at 1 s, A returns at 2 s and B returns at 4 s.
//
// A must be recorded with its TRUE 2 s lifetime, not the 1 s it held the
// exclusive lane for; B keeps its own 3 s. The lane still tiles the run's wall
// clock exactly, so summing the exclusive rows gives 5 s rather than the 8 s a
// naive sum of both lifetimes would produce.
func TestRunTelemetryOverlappingCalls(t *testing.T) {
	base := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	run := newRunTelemetry(base)
	run.observe(agent.Message{Type: agent.MessageText, Content: "two at once"}, at(base, 0))
	run.observe(agent.Message{Type: agent.MessageToolUse, Tool: "Read", CallID: "a"}, at(base, 0))
	run.observe(agent.Message{Type: agent.MessageToolUse, Tool: "Bash", CallID: "b"}, at(base, 1*time.Second))
	run.observe(agent.Message{Type: agent.MessageToolResult, CallID: "a", Output: "file"}, at(base, 2*time.Second))
	run.observe(agent.Message{Type: agent.MessageToolResult, CallID: "b", Output: "ok"}, at(base, 4*time.Second))
	spans := run.finish(at(base, 5*time.Second))

	assertTiled(t, spans, at(base, 0), at(base, 5*time.Second))

	// True lifetimes, whichever row kind carries them.
	lifetimes := callLifetimes(spans)
	if got := lifetimes["a"]; got != 2*time.Second {
		t.Errorf("call a lifetime = %s, want its true 2s (it returns after B started)", got)
	}
	if got := lifetimes["b"]; got != 3*time.Second {
		t.Errorf("call b lifetime = %s, want 3s", got)
	}

	// Each call also keeps its own state: A is a tool call, B a command.
	for _, span := range spans {
		if span.CallID == "a" && span.StateKind != spanTool {
			t.Errorf("call a state = %q, want tool", span.StateKind)
		}
		if span.CallID == "b" && span.StateKind != spanExecCmd {
			t.Errorf("call b state = %q, want exec_cmd", span.StateKind)
		}
	}

	// The whole run still sums to its wall clock rather than to both lifetimes.
	summary := summarizeSpans(spans)
	if summary.TotalMs != 5000 {
		t.Errorf("total wall = %dms, want 5000ms", summary.TotalMs)
	}
	if summary.OverlapMs != 1000 {
		t.Errorf("overlap = %dms, want the 1s A and B shared", summary.OverlapMs)
	}
	// The lane names the call the run was blocked on: A until it returned at
	// 2s, then B until 4s. B's own 3s lifetime is the parallel row.
	if summary.ByStateMs[spanExecCmd] != 2000 {
		t.Errorf("exec_cmd lane = %dms, want 2000ms (B after A returned at 2s)", summary.ByStateMs[spanExecCmd])
	}
	if summary.ByStateMs[spanTool] != 2000 {
		t.Errorf("tool lane = %dms, want 2000ms (A from 0s to 2s)", summary.ByStateMs[spanTool])
	}
}

// TestRunTelemetryOverlapOutOfOrder exercises the same rule with results that
// arrive in the opposite order — B first, then A — which is the ordering a
// parallel executor actually produces.
func TestRunTelemetryOverlapOutOfOrder(t *testing.T) {
	base := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	run := newRunTelemetry(base)
	run.observe(agent.Message{Type: agent.MessageText, Content: "two at once"}, at(base, 0))
	run.observe(agent.Message{Type: agent.MessageToolUse, Tool: "Read", CallID: "a"}, at(base, 0))
	run.observe(agent.Message{Type: agent.MessageToolUse, Tool: "Bash", CallID: "b"}, at(base, 1*time.Second))
	run.observe(agent.Message{Type: agent.MessageToolResult, CallID: "b", Output: "ok"}, at(base, 3*time.Second))
	run.observe(agent.Message{Type: agent.MessageToolResult, CallID: "a", Output: "file"}, at(base, 5*time.Second))
	spans := run.finish(at(base, 6*time.Second))

	assertTiled(t, spans, at(base, 0), at(base, 6*time.Second))
	lifetimes := callLifetimes(spans)
	if got := lifetimes["a"]; got != 5*time.Second {
		t.Errorf("call a lifetime = %s, want 5s (its result arrives last)", got)
	}
	if got := lifetimes["b"]; got != 2*time.Second {
		t.Errorf("call b lifetime = %s, want 2s", got)
	}
	if summary := summarizeSpans(spans); summary.TotalMs != 6000 {
		t.Errorf("total wall = %dms, want 6000ms with no double counting", summary.TotalMs)
	}
}

// callLifetimes returns each call's true lifetime: the span carrying it, whether
// that is the exclusive lane row or the parallel row that repeats its real start
// and end.
func callLifetimes(spans []telemetrySpan) map[string]time.Duration {
	out := map[string]time.Duration{}
	for _, span := range spans {
		if span.CallID == "" {
			continue
		}
		d := span.duration()
		if prev, ok := out[span.CallID]; !ok || d > prev {
			out[span.CallID] = d
		}
	}
	return out
}

// TestRunTelemetryFirstTokenFromClaim is the review's opening-hole case: the
// tracker starts at 0 s and the first model text arrives at 1 s. That second
// must be a state, not a hole — the run was preparing or waiting for its first
// byte, not doing nothing.
func TestRunTelemetryFirstTokenFromClaim(t *testing.T) {
	base := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	run := newRunTelemetry(base)
	run.observe(agent.Message{Type: agent.MessageText, Content: "first token"}, at(base, time.Second))
	spans := run.finish(at(base, 3*time.Second))
	assertTiled(t, spans, at(base, 0), at(base, 3*time.Second))
	if spans[0].StateKind != spanPendingSched {
		t.Errorf("first span = %q, want the environment-prep wait pending_sched", spans[0].StateKind)
	}
	if spans[0].duration() != time.Second {
		t.Errorf("opening interval = %s, want 1s", spans[0].duration())
	}
	summary := summarizeSpans(spans)
	if summary.TotalMs != 3000 {
		t.Errorf("total wall = %dms, want 3000ms with no gap", summary.TotalMs)
	}
}

// TestRunTelemetryProviderRequestUsage attributes each request's own tokens to
// the interval that spent them, instead of apportioning a run total.
func TestRunTelemetryProviderRequestUsage(t *testing.T) {
	base := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	run := newRunTelemetry(base)
	first := agent.TokenUsage{InputTokens: 900, OutputTokens: 120, CacheReadTokens: 3000}
	second := agent.TokenUsage{InputTokens: 50, OutputTokens: 80, CacheReadTokens: 3950}
	run.observe(agent.Message{Type: agent.MessageText, Content: "first", Usage: &first}, at(base, 0))
	run.observe(agent.Message{Type: agent.MessageToolUse, Tool: "Read", CallID: "r"}, at(base, 2*time.Second))
	run.observe(agent.Message{Type: agent.MessageToolResult, CallID: "r"}, at(base, 3*time.Second))
	run.observe(agent.Message{Type: agent.MessageText, Content: "second", Usage: &second}, at(base, 3*time.Second))
	// A backend also reporting a run total must not double the bill.
	run.addRunUsage(agent.TokenUsage{InputTokens: 950, OutputTokens: 200, CacheReadTokens: 6950}, at(base, 9*time.Second))
	spans := run.finish(at(base, 9*time.Second))

	summary := summarizeSpans(spans)
	if summary.Input != 950 || summary.Output != 200 || summary.CachedIn != 6950 {
		t.Fatalf("tokens = %d/%d/%d, want the per-request totals 950/200/6950", summary.Input, summary.Output, summary.CachedIn)
	}
	if summary.TokenSource != tokenSourceProvider {
		t.Errorf("token source = %q, want provider", summary.TokenSource)
	}
	for _, span := range spans {
		if span.StateKind == spanGenerating && span.TokenSource != tokenSourceProvider {
			t.Errorf("generating span token source = %q, want provider", span.TokenSource)
		}
		if span.CallID != "" && span.InputTokens != 0 {
			t.Errorf("tool span carries tokens: %+v", span)
		}
	}
	// The first request's prompt is not the second's: each interval keeps its own.
	var generated []telemetrySpan
	for _, span := range spans {
		if span.StateKind == spanGenerating {
			generated = append(generated, span)
		}
	}
	if len(generated) != 2 {
		t.Fatalf("generating intervals = %d", len(generated))
	}
	if generated[0].InputTokens != 900 || generated[1].InputTokens != 50 {
		t.Errorf("per-request input = %d then %d, want 900 then 50", generated[0].InputTokens, generated[1].InputTokens)
	}
}

// TestRunTelemetryCodexTurnUsage: a backend reports a running per-turn total that
// REPLACES its previous report, so it is diffed rather than summed.
func TestRunTelemetryCodexTurnUsage(t *testing.T) {
	base := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	run := newRunTelemetry(base)
	run.observe(agent.Message{Type: agent.MessageText, Content: "working"}, at(base, 0))
	cumulative := agent.TokenUsage{InputTokens: 500, OutputTokens: 100}
	run.observe(agent.Message{Type: agent.MessageStatus, Status: "usage", Usage: &cumulative, UsageScope: agent.UsageScopeTurn}, at(base, time.Second))
	turn2 := agent.TokenUsage{InputTokens: 1200, OutputTokens: 260}
	run.observe(agent.Message{Type: agent.MessageStatus, Status: "usage", Usage: &turn2, UsageScope: agent.UsageScopeTurn}, at(base, 2*time.Second))
	summary := summarizeSpans(run.finish(at(base, 3*time.Second)))
	if summary.Input != 1200 || summary.Output != 260 {
		t.Fatalf("tokens = %d/%d, want the final cumulative 1200/260 (not summed)", summary.Input, summary.Output)
	}
	// A turn-scoped figure is a measurement of the TURN, not of one request, so
	// it is labelled provider_turn rather than claimed as per-request usage.
	if summary.TokenSource != tokenSourceProviderTurn {
		t.Errorf("token source = %q, want provider_turn", summary.TokenSource)
	}
}

// TestRunTelemetryGapIsFilled: a message the daemon never saw still leaves a
// spanned interval, so the swimlane shows what the run was doing rather than
// nothing.
func TestRunTelemetryGapIsFilled(t *testing.T) {
	base := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	run := newRunTelemetry(base)
	// Two classified intervals with a hole between them, as a dropped message
	// would leave, and nothing open at finish.
	run.spans = []telemetrySpan{
		{StateKind: spanGenerating, StartedAt: at(base, 0), EndedAt: at(base, time.Second)},
		{StateKind: spanGenerating, StartedAt: at(base, 5*time.Second), EndedAt: at(base, 6*time.Second)},
	}
	run.state = ""
	spans := run.finish(at(base, 6*time.Second))
	assertTiled(t, spans, at(base, 0), at(base, 6*time.Second))
	if summary := summarizeSpans(spans); summary.TotalMs != 6000 {
		t.Errorf("total wall = %dms, want 6000ms with the hole filled", summary.TotalMs)
	}
}

// TestRunTelemetryContendedLocalDirectoryWait is the lock-contention case from
// the real handleTask: the tracker is created at the claim, the task then blocks
// on the project's on-disk directory behind another run, and the first message
// only arrives after the lock is won.
//
// The lock wait is local scheduling, so it belongs to pending_sched and to the
// tracker's opening interval, which already spans claim -> first message. The
// run must therefore count the 30 s wait exactly once: not as a gap, and not
// again as a second span over the same stretch of clock.
func TestRunTelemetryContendedLocalDirectoryWait(t *testing.T) {
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	claimedAt := base
	lockWonAt := at(base, 30*time.Second)
	firstByteAt := at(base, 32*time.Second)
	runEnd := at(base, 35*time.Second)

	// handleTask creates the tracker before acquireLocalDirectoryLockIfNeeded, so
	// the opening interval starts at the claim; the lock is contended until
	// lockWonAt, and runTask then drives a stream whose first byte is after it.
	handler := &telemetryRun{t: newRunTelemetry(claimedAt), claimedAt: claimedAt}
	// The removed helper used to record exactly this interval: from the moment
	// the lock blocked to the claim, which precedes it. A reversed wait must be
	// dropped rather than stored, so the opening interval stays the only account
	// of the delay even if a caller still sends the old shape.
	handler.addPreRunWait(PreRunWait{State: spanPendingSched, Start: lockWonAt, End: handler.claimInstant()})
	handler.observe(agent.Message{Type: agent.MessageText, Content: "on it"}, firstByteAt)

	spans := handler.finish(runEnd)
	assertTiled(t, spans, claimedAt, runEnd)

	var sched int64
	for _, span := range spans {
		if span.StateKind == spanPendingSched {
			sched += span.durationMs()
		}
	}
	// Claim -> first byte is 32 s, of which 30 s was the directory held by the
	// other run. All of it is pending_sched, counted once: not zero (a gap) and
	// not 62 s (the opening interval plus a second span over the same clock).
	if sched != 32_000 {
		t.Errorf("pending_sched = %dms across the run, want the 32s claim-to-first-byte wait once", sched)
	}
}
