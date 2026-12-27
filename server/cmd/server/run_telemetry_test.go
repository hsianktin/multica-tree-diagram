package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// telemetryCall posts one run's spans as the daemon would.
func telemetryCall(t *testing.T, path, workspaceID, body string, want int, result any) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, testServer.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("X-Workspace-ID", workspaceID)
	resp, err := testServer.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != want {
		content := make([]byte, 2048)
		n, _ := resp.Body.Read(content)
		t.Fatalf("POST %s = %d, want %d: %s", path, resp.StatusCode, want, content[:n])
	}
	if result != nil {
		if err := json.NewDecoder(resp.Body).Decode(result); err != nil {
			t.Fatalf("POST %s: decode: %v", path, err)
		}
	}
}

// telemetryGet reads the persisted spans back through the same API ISS-14/15 use.
func telemetryGet(t *testing.T, path, workspaceID string, want int, result any) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, testServer.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("X-Workspace-ID", workspaceID)
	resp, err := testServer.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != want {
		t.Fatalf("GET %s = %d, want %d", path, resp.StatusCode, want)
	}
	if result != nil {
		if err := json.NewDecoder(resp.Body).Decode(result); err != nil {
			t.Fatalf("GET %s: decode: %v", path, err)
		}
	}
}

type persistedSpan struct {
	TaskID            string `json:"task_id"`
	ProjectID         string `json:"project_id"`
	NodeID            string `json:"node_id"`
	TokenSource       string `json:"token_source"`
	StateKind         string `json:"state_kind"`
	ToolName          string `json:"tool_name"`
	CallID            string `json:"call_id"`
	StartedAt         string `json:"started_at"`
	EndedAt           string `json:"ended_at"`
	DurationMs        int64  `json:"duration_ms"`
	InputTokens       int64  `json:"input_tokens"`
	OutputTokens      int64  `json:"output_tokens"`
	CachedInputTokens int64  `json:"cached_input_tokens"`
	InferenceTokens   int64  `json:"inference_tokens"`
}

type runTelemetryResponse struct {
	TaskID        string           `json:"task_id"`
	ProjectID     string           `json:"project_id"`
	Spans         []persistedSpan  `json:"spans"`
	StatesMs      map[string]int64 `json:"states_ms"`
	ParallelMs    int64            `json:"parallel_ms"`
	ParallelCalls []struct {
		CallID     string `json:"call_id"`
		ToolName   string `json:"tool_name"`
		StateKind  string `json:"state_kind"`
		StartedAt  string `json:"started_at"`
		EndedAt    string `json:"ended_at"`
		DurationMs int64  `json:"duration_ms"`
	} `json:"parallel_calls"`
	Tokens struct {
		Input           int64   `json:"input_tokens"`
		Output          int64   `json:"output_tokens"`
		CachedInput     int64   `json:"cached_input_tokens"`
		Inference       int64   `json:"inference_tokens"`
		PrefixCacheRate float64 `json:"prefix_cache_hit_rate"`
		Source          string  `json:"token_source"`
	} `json:"tokens"`
}

// TestRunTelemetryPersistsLLMAndCommandSpans is ISS-13's acceptance check: one
// run's representative LLM and command executions — all eight states — are
// persisted through the daemon endpoint and read back complete, with input,
// output and prefix-cache tokens attributed.
func TestRunTelemetryPersistsLLMAndCommandSpans(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	project := f.Project(t, "Telemetry project", testutil.Cols{"mode": "research"})
	issue := f.Issue(t, "Telemetry run", testutil.Cols{"project_id": project})
	runtime := f.Runtime(t, "telemetry-runtime")
	agent := f.Agent(t, "telemetry-agent", runtime)
	task := f.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id": agent, "runtime_id": runtime, "issue_id": issue, "status": "running", "priority": 0,
	})

	// A run shaped like a real fan-out step: queued behind the key pool, waited
	// for a slot, was slow to first token, thought, generated, ran two shell
	// commands, read a file, and waited on a background build.
	start := time.Now().UTC().Add(-2 * time.Minute).Truncate(time.Millisecond)
	type spanSpec struct {
		state           string
		tool, call      string
		offset, dur     time.Duration
		in, out, cached int64
	}
	specs := []spanSpec{
		{"queue_key", "", "", 0, 8 * time.Second, 0, 0, 0},
		{"pending_sched", "", "", 8 * time.Second, 2 * time.Second, 0, 0, 0},
		{"wait_reply", "", "", 10 * time.Second, 3 * time.Second, 0, 0, 0},
		{"thinking", "", "", 13 * time.Second, 2 * time.Second, 0, 0, 0},
		{"generating", "", "", 15 * time.Second, 4 * time.Second, 900, 220, 3200},
		{"exec_cmd", "Bash", "call-1", 19 * time.Second, 5 * time.Second, 0, 0, 0},
		{"tool", "Read", "call-2", 24 * time.Second, time.Second, 0, 0, 0},
		{"exec_cmd", "Bash", "call-3", 25 * time.Second, 6 * time.Second, 0, 0, 0},
		{"wait_bg", "bashOutput", "call-4", 31 * time.Second, 4 * time.Second, 0, 0, 0},
		{"generating", "", "", 35 * time.Second, 4 * time.Second, 150, 80, 3950},
	}
	var body strings.Builder
	body.WriteString(`{"spans":[`)
	for i, spec := range specs {
		if i > 0 {
			body.WriteString(",")
		}
		started := start.Add(spec.offset)
		ended := started.Add(spec.dur)
		fmt.Fprintf(&body, `{"state_kind":%q,"tool_name":%q,"call_id":%q,"started_at":%q,"ended_at":%q,"duration_ms":%d,"input_tokens":%d,"output_tokens":%d,"cached_input_tokens":%d,"inference_tokens":%d}`,
			spec.state, spec.tool, spec.call,
			started.Format(time.RFC3339Nano), ended.Format(time.RFC3339Nano),
			spec.dur.Milliseconds(), spec.in, spec.out, spec.cached, spec.in+spec.cached)
	}
	body.WriteString(`]}`)

	var posted struct {
		Spans int `json:"spans"`
	}
	telemetryCall(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, body.String(), 200, &posted)
	if posted.Spans != len(specs) {
		t.Fatalf("persisted %d spans, want %d", posted.Spans, len(specs))
	}

	var got runTelemetryResponse
	telemetryGet(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, 200, &got)

	if got.TaskID != task {
		t.Errorf("task id = %q, want %q", got.TaskID, task)
	}
	if got.ProjectID != project {
		t.Errorf("project attribution = %q, want %q", got.ProjectID, project)
	}
	if len(got.Spans) != len(specs) {
		t.Fatalf("read back %d spans, want %d", len(got.Spans), len(specs))
	}

	// Every state is present exactly once, in wall-clock order, with no gap
	// between consecutive intervals — the "no missing duration" criterion.
	seen := map[string]int{}
	for i, span := range got.Spans {
		seen[span.StateKind]++
		if span.StateKind != specs[i].state {
			t.Errorf("span %d state = %q, want %q", i, span.StateKind, specs[i].state)
		}
		if span.DurationMs != specs[i].dur.Milliseconds() {
			t.Errorf("span %d duration = %dms, want %dms", i, span.DurationMs, specs[i].dur.Milliseconds())
		}
		if i > 0 {
			prevEnd, _ := time.Parse(time.RFC3339Nano, got.Spans[i-1].EndedAt)
			thisStart, _ := time.Parse(time.RFC3339Nano, span.StartedAt)
			if !prevEnd.Equal(thisStart) {
				t.Errorf("gap between span %d end (%s) and span %d start (%s)", i-1, prevEnd, i, thisStart)
			}
		}
	}
	for _, state := range []string{"queue_key", "wait_reply", "pending_sched", "wait_bg", "thinking", "generating", "exec_cmd", "tool"} {
		if seen[state] == 0 {
			t.Errorf("state %q missing from persisted spans", state)
		}
	}
	if got.StatesMs["exec_cmd"] != 11_000 {
		t.Errorf("exec_cmd total = %dms, want 11000ms", got.StatesMs["exec_cmd"])
	}
	if got.StatesMs["wait_bg"] != 4000 {
		t.Errorf("wait_bg total = %dms, want 4000ms", got.StatesMs["wait_bg"])
	}

	// Token attribution: input, output and prefix-cache input all land on the
	// generating intervals, and the hit rate is cached/inference.
	if got.Tokens.Input != 1050 || got.Tokens.Output != 300 || got.Tokens.CachedInput != 7150 {
		t.Errorf("tokens = input %d output %d cached %d, want 1050/300/7150",
			got.Tokens.Input, got.Tokens.Output, got.Tokens.CachedInput)
	}
	if got.Tokens.Inference != 8200 {
		t.Errorf("inference = %d, want 8200", got.Tokens.Inference)
	}
	if rate := got.Tokens.PrefixCacheRate; rate < 0.87 || rate > 0.88 {
		t.Errorf("prefix cache hit rate = %v, want ~0.872", rate)
	}
}

// TestRunTelemetryLabelsTokenSource keeps the acceptance honest about which
// figures are measurements. A provider-reported request is 'provider'; a run that
// only reported a total is 'apportioned'; and a batch that says neither is
// labelled apportioned rather than left to look measured. The per-task summary
// reports apportioned if any span was, because a cache hit rate or a bill
// computed over the run is then partly an estimate.
func TestRunTelemetryLabelsTokenSource(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	issue := f.Issue(t, "Telemetry token source")
	runtime := f.Runtime(t, "telemetry-source-runtime")
	agent := f.Agent(t, "telemetry-source-agent", runtime)
	task := f.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id": agent, "runtime_id": runtime, "issue_id": issue, "status": "running", "priority": 0,
	})

	start := time.Now().UTC().Add(-time.Minute).Truncate(time.Millisecond)
	span := func(state, source string, offset, dur time.Duration, in, out, cached int64) string {
		at := start.Add(offset)
		return fmt.Sprintf(`{"state_kind":%q,"started_at":%q,"ended_at":%q,"input_tokens":%d,"output_tokens":%d,"cached_input_tokens":%d,"token_source":%q}`,
			state, at.Format(time.RFC3339Nano), at.Add(dur).Format(time.RFC3339Nano), in, out, cached, source)
	}
	body := `{"spans":[` +
		span("generating", "provider", 0, 2*time.Second, 100, 40, 900) + `,` +
		span("generating", "apportioned", 2*time.Second, 2*time.Second, 60, 20, 540) + `,` +
		span("generating", "", 4*time.Second, time.Second, 10, 5, 90) + `]}`
	telemetryCall(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, body, 200, nil)

	var got runTelemetryResponse
	telemetryGet(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, 200, &got)
	if len(got.Spans) != 3 {
		t.Fatalf("read %d spans, want 3", len(got.Spans))
	}
	// Keyed by parsed instant: PostgreSQL renders timestamptz in the session's
	// zone, so the stored string's offset need not match the UTC input.
	byStart := map[time.Time]persistedSpan{}
	for _, span := range got.Spans {
		if parsed, err := time.Parse(time.RFC3339Nano, span.StartedAt); err == nil {
			byStart[parsed.UTC()] = span
		}
	}
	want := map[time.Duration]string{0: "provider", 2 * time.Second: "apportioned", 4 * time.Second: "apportioned"}
	for offset, source := range want {
		at := start.Add(offset).UTC()
		span, ok := byStart[at]
		if !ok {
			t.Fatalf("no span at %s", at)
		}
		if span.TokenSource != source {
			t.Errorf("span at +%s has token_source %q, want %q", offset, span.TokenSource, source)
		}
	}
	if got.Tokens.Source != "apportioned" {
		t.Errorf("run token source = %q, want apportioned (one estimate makes the run's figures an estimate)", got.Tokens.Source)
	}
	if got.Tokens.Input != 170 || got.Tokens.Output != 65 || got.Tokens.CachedInput != 1530 {
		t.Errorf("tokens = %d/%d/%d, want 170/65/1530", got.Tokens.Input, got.Tokens.Output, got.Tokens.CachedInput)
	}

	// A call that reports a per-request figure with no source at all is still
	// recorded faithfully as a measurement.
	alone := f.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id": agent, "runtime_id": runtime, "issue_id": issue, "status": "running", "priority": 0,
	})
	telemetryCall(t, "/api/daemon/tasks/"+alone+"/telemetry", testWorkspaceID,
		`{"spans":[`+span("generating", "provider", 0, time.Second, 7, 3, 21)+`]}`, 200, nil)
	var single runTelemetryResponse
	telemetryGet(t, "/api/daemon/tasks/"+alone+"/telemetry", testWorkspaceID, 200, &single)
	if single.Tokens.Source != "provider" {
		t.Errorf("measured run token source = %q, want provider", single.Tokens.Source)
	}
	if single.Tokens.PrefixCacheRate < 0.74 || single.Tokens.PrefixCacheRate > 0.76 {
		t.Errorf("prefix cache rate = %v, want 21/28 = 0.75", single.Tokens.PrefixCacheRate)
	}
}

// TestRunTelemetryReplayIsIdempotent: the daemon retries a lost batch, so a
// replayed POST must not double the run's wall clock or tokens.
func TestRunTelemetryReplayIsIdempotent(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	issue := f.Issue(t, "Telemetry replay")
	runtime := f.Runtime(t, "telemetry-replay-runtime")
	agent := f.Agent(t, "telemetry-replay-agent", runtime)
	task := f.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id": agent, "runtime_id": runtime, "issue_id": issue, "status": "running", "priority": 0,
	})
	start := time.Now().UTC().Add(-time.Minute).Truncate(time.Millisecond)
	body := fmt.Sprintf(
		`{"spans":[{"state_kind":"exec_cmd","tool_name":"Bash","call_id":"c1","started_at":%q,"ended_at":%q,"input_tokens":50}]}`,
		start.Format(time.RFC3339Nano), start.Add(3*time.Second).Format(time.RFC3339Nano))

	for attempt := 0; attempt < 3; attempt++ {
		telemetryCall(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, body, 200, nil)
	}

	var got runTelemetryResponse
	telemetryGet(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, 200, &got)
	if len(got.Spans) != 1 {
		t.Fatalf("replayed batch created %d rows, want 1", len(got.Spans))
	}
	if got.StatesMs["exec_cmd"] != 3000 || got.Tokens.Input != 50 {
		t.Errorf("replay doubled the figures: states=%v input=%d", got.StatesMs, got.Tokens.Input)
	}
}

// TestRunTelemetryRejectsMalformedBatches: the endpoint is daemon-only input, so
// a malformed span is a 400 naming the problem rather than a stored bad row.
func TestRunTelemetryRejectsMalformedBatches(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	issue := f.Issue(t, "Telemetry rejects")
	runtime := f.Runtime(t, "telemetry-reject-runtime")
	agent := f.Agent(t, "telemetry-reject-agent", runtime)
	task := f.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id": agent, "runtime_id": runtime, "issue_id": issue, "status": "running", "priority": 0,
	})
	now := time.Now().UTC().Truncate(time.Millisecond).Format(time.RFC3339Nano)
	later := time.Now().UTC().Add(time.Second).Truncate(time.Millisecond).Format(time.RFC3339Nano)
	cases := []string{
		`{"spans":[{"state_kind":"napping","started_at":"` + now + `"}]}`,
		`{"spans":[{"state_kind":"tool","started_at":"not-a-time"}]}`,
		`{"spans":[{"state_kind":"tool","started_at":"` + later + `","ended_at":"` + now + `"}]}`,
		`{"spans":[{"state_kind":"generating","started_at":"` + now + `","input_tokens":-5}]}`,
	}
	for _, body := range cases {
		telemetryCall(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, body, 400, nil)
	}

	var got runTelemetryResponse
	telemetryGet(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, 200, &got)
	if len(got.Spans) != 0 {
		t.Fatalf("rejected batches persisted %d spans", len(got.Spans))
	}
}

// TestRunTelemetryAttributionIgnoresCallerWorkspaceHeader: the workspace a span
// is stored under comes from the task, never from the caller's header. A daemon
// serving two workspaces must not be able to attribute one run's time to another.
func TestRunTelemetryAttributionIgnoresCallerWorkspaceHeader(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	issue := f.Issue(t, "Telemetry attribution")
	runtime := f.Runtime(t, "telemetry-attribution-runtime")
	agent := f.Agent(t, "telemetry-attribution-agent", runtime)
	task := f.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id": agent, "runtime_id": runtime, "issue_id": issue, "status": "running", "priority": 0,
	})
	other := f.Workspace(t, "Attribution other", "telemetry-attribution-other")
	now := time.Now().UTC().Truncate(time.Millisecond)
	body := fmt.Sprintf(`{"spans":[{"state_kind":"tool","started_at":%q,"ended_at":%q}]}`,
		now.Format(time.RFC3339Nano), now.Add(time.Second).Format(time.RFC3339Nano))
	telemetryCall(t, "/api/daemon/tasks/"+task+"/telemetry", other, body, 200, nil)

	var misfiled int
	if err := testPool.QueryRow(context.Background(),
		`SELECT COUNT(*) FROM run_telemetry_spans WHERE task_id = $1 AND workspace_id <> $2`,
		task, testWorkspaceID).Scan(&misfiled); err != nil {
		t.Fatal(err)
	}
	if misfiled != 0 {
		t.Fatalf("%d spans were attributed to the caller's workspace header", misfiled)
	}
	var total int
	if err := testPool.QueryRow(context.Background(),
		`SELECT COUNT(*) FROM run_telemetry_spans WHERE task_id = $1`, task).Scan(&total); err != nil {
		t.Fatal(err)
	}
	if total != 1 {
		t.Fatalf("task has %d spans, want 1", total)
	}
}

// TestProjectSwimlaneTelemetry covers the project window read ISS-14 draws.
func TestProjectSwimlaneTelemetry(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	project := f.Project(t, "Swimlane project", testutil.Cols{"mode": "research"})
	issue := f.Issue(t, "Swimlane run", testutil.Cols{"project_id": project})
	runtime := f.Runtime(t, "swimlane-runtime")
	agent := f.Agent(t, "swimlane-agent", runtime)
	task := f.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id": agent, "runtime_id": runtime, "issue_id": issue, "status": "running", "priority": 0,
	})
	start := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Millisecond)
	body := fmt.Sprintf(
		`{"spans":[{"state_kind":"thinking","started_at":%q,"ended_at":%q},{"state_kind":"generating","started_at":%q,"ended_at":%q}]}`,
		start.Format(time.RFC3339Nano), start.Add(2*time.Second).Format(time.RFC3339Nano),
		start.Add(2*time.Second).Format(time.RFC3339Nano), start.Add(6*time.Second).Format(time.RFC3339Nano))
	telemetryCall(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, body, 200, nil)

	var window struct {
		ProjectID    string            `json:"project_id"`
		StatesMs     map[string]int64  `json:"states_ms"`
		Spans        []persistedSpan   `json:"spans"`
		TaskStatuses map[string]string `json:"task_statuses"`
	}
	telemetryGet(t, "/api/projects/"+project+"/telemetry/swimlanes?window=1h", testWorkspaceID, 200, &window)
	if window.ProjectID != project {
		t.Errorf("project id = %q, want %q", window.ProjectID, project)
	}
	if window.StatesMs["thinking"] != 2000 || window.StatesMs["generating"] != 4000 {
		t.Errorf("states = %v, want thinking 2000 generating 4000", window.StatesMs)
	}
	if len(window.Spans) != 2 {
		t.Errorf("spans = %d, want 2", len(window.Spans))
	}
	if window.TaskStatuses[task] != "running" {
		t.Errorf("task status = %q, want running", window.TaskStatuses[task])
	}

	// The polled page asks for the drawn fields only; the window is the same.
	var timeline struct {
		StatesMs     map[string]int64  `json:"states_ms"`
		Spans        []map[string]any  `json:"spans"`
		TaskStatuses map[string]string `json:"task_statuses"`
	}
	telemetryGet(t, "/api/projects/"+project+"/telemetry/swimlanes?window=1h&fields=timeline", testWorkspaceID, 200, &timeline)
	if len(timeline.Spans) != 2 || timeline.StatesMs["thinking"] != 2000 || timeline.TaskStatuses[task] != "running" {
		t.Fatalf("timeline = %+v", timeline)
	}
	for _, field := range []string{"id", "task_id", "node_id", "state_kind", "started_at", "ended_at"} {
		if _, ok := timeline.Spans[0][field]; !ok {
			t.Errorf("timeline span lacks %q: %v", field, timeline.Spans[0])
		}
	}
	if _, ok := timeline.Spans[0]["token_source"]; ok {
		t.Errorf("timeline span carries undrawn fields: %v", timeline.Spans[0])
	}

	// A window that excludes the spans returns none rather than the old ones.
	telemetryGet(t, "/api/projects/"+project+"/telemetry/swimlanes?window=1m", testWorkspaceID, 200, &window)
	if len(window.Spans) != 0 {
		t.Errorf("narrow window returned %d spans, want 0", len(window.Spans))
	}
	// A run already in progress at the left edge retains its visible part.
	now := time.Now().UTC().Truncate(time.Millisecond)
	crossing := fmt.Sprintf(`{"spans":[{"state_kind":"wait_bg","started_at":%q,"ended_at":%q}]}`,
		now.Add(-2*time.Minute).Format(time.RFC3339Nano), now.Format(time.RFC3339Nano))
	telemetryCall(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, crossing, 200, nil)
	var clipped struct {
		Since    time.Time        `json:"since"`
		StatesMs map[string]int64 `json:"states_ms"`
		Spans    []persistedSpan  `json:"spans"`
	}
	telemetryGet(t, "/api/projects/"+project+"/telemetry/swimlanes?window=1m", testWorkspaceID, 200, &clipped)
	if len(clipped.Spans) != 1 || clipped.StatesMs["wait_bg"] != now.Sub(clipped.Since).Round(time.Millisecond).Milliseconds() {
		t.Errorf("window did not clip the crossing span: %+v", clipped)
	}
	telemetryGet(t, "/api/projects/"+project+"/telemetry/swimlanes?window=bogus", testWorkspaceID, 400, nil)
}

// TestDeleteProjectRemovesTelemetry: spans have no foreign key to cascade from, so
// project deletion must sweep them explicitly.
func TestDeleteProjectRemovesTelemetry(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	project := f.Project(t, "Telemetry delete project", testutil.Cols{"mode": "research"})
	issue := f.Issue(t, "Telemetry delete run", testutil.Cols{"project_id": project})
	runtime := f.Runtime(t, "telemetry-delete-runtime")
	agent := f.Agent(t, "telemetry-delete-agent", runtime)
	task := f.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id": agent, "runtime_id": runtime, "issue_id": issue, "status": "running", "priority": 0,
	})
	now := time.Now().UTC().Truncate(time.Millisecond)
	body := fmt.Sprintf(`{"spans":[{"state_kind":"tool","started_at":%q,"ended_at":%q}]}`,
		now.Format(time.RFC3339Nano), now.Add(time.Second).Format(time.RFC3339Nano))
	telemetryCall(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, body, 200, nil)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodDelete,
		testServer.URL+"/api/projects/"+project, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("X-Workspace-ID", testWorkspaceID)
	resp, err := testServer.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete project = %d, want 204", resp.StatusCode)
	}

	var remaining int
	if err := testPool.QueryRow(context.Background(),
		`SELECT COUNT(*) FROM run_telemetry_spans WHERE task_id = $1`, task).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 0 {
		t.Fatalf("%d telemetry rows survived project deletion", remaining)
	}
}

// TestRunTelemetryReplayCoversEveryState is the review's duplicate case on the
// real endpoint: the same 3-second `generating` span posted three times with the
// same start and no call id. Expect ONE row, unchanged tokens and duration.
//
// The earlier partial index on (task_id, call_id) could not deduplicate a span
// with no call id, which is every model and wait span, so all three inserted.
func TestRunTelemetryReplayCoversEveryState(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	issue := f.Issue(t, "Telemetry replay every state")
	runtime := f.Runtime(t, "telemetry-replay-all-runtime")
	agent := f.Agent(t, "telemetry-replay-all-agent", runtime)
	task := f.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id": agent, "runtime_id": runtime, "issue_id": issue, "status": "running", "priority": 0,
	})
	start := time.Now().UTC().Add(-time.Minute).Truncate(time.Millisecond)
	body := fmt.Sprintf(
		`{"spans":[{"state_kind":"generating","started_at":%q,"ended_at":%q,"input_tokens":900,"output_tokens":120,"cached_input_tokens":3000,"inference_tokens":3900,"token_source":"provider"}]}`,
		start.Format(time.RFC3339Nano), start.Add(3*time.Second).Format(time.RFC3339Nano))

	for attempt := 0; attempt < 3; attempt++ {
		telemetryCall(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, body, 200, nil)
	}

	var got runTelemetryResponse
	telemetryGet(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, 200, &got)
	if len(got.Spans) != 1 {
		t.Fatalf("replayed generating span created %d rows, want 1", len(got.Spans))
	}
	if got.StatesMs["generating"] != 3000 {
		t.Errorf("generating total = %dms, want 3000ms", got.StatesMs["generating"])
	}
	if got.Tokens.Input != 900 || got.Tokens.Output != 120 || got.Tokens.CachedInput != 3000 {
		t.Errorf("tokens = %d/%d/%d, want 900/120/3000", got.Tokens.Input, got.Tokens.Output, got.Tokens.CachedInput)
	}
	if got.Tokens.Source != "provider" {
		t.Errorf("token source = %q, want provider", got.Tokens.Source)
	}
}

// TestRunTelemetrySlowEndpointDoesNotFailTheRun is covered at the daemon level;
// here the endpoint's own contract is checked: a replayed POST after the row was
// first written with an OPEN end (ended_at absent) updates it rather than
// inserting a second row, so a client never sees the interval twice.
func TestRunTelemetryReplayUpdatesOpenEnd(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	issue := f.Issue(t, "Telemetry open end replay")
	runtime := f.Runtime(t, "telemetry-open-runtime")
	agent := f.Agent(t, "telemetry-open-agent", runtime)
	task := f.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id": agent, "runtime_id": runtime, "issue_id": issue, "status": "running", "priority": 0,
	})
	start := time.Now().UTC().Add(-time.Minute).Truncate(time.Millisecond)
	openBody := fmt.Sprintf(`{"spans":[{"state_kind":"exec_cmd","tool_name":"Bash","call_id":"c9","started_at":%q}]}`,
		start.Format(time.RFC3339Nano))
	telemetryCall(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, openBody, 200, nil)

	closedBody := fmt.Sprintf(`{"spans":[{"state_kind":"exec_cmd","tool_name":"Bash","call_id":"c9","started_at":%q,"ended_at":%q}]}`,
		start.Format(time.RFC3339Nano), start.Add(7*time.Second).Format(time.RFC3339Nano))
	telemetryCall(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, closedBody, 200, nil)

	var got runTelemetryResponse
	telemetryGet(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, 200, &got)
	if len(got.Spans) != 1 {
		t.Fatalf("got %d rows, want the first write completed in place", len(got.Spans))
	}
	if got.Spans[0].DurationMs != 7000 {
		t.Errorf("duration = %dms, want the corrected 7000ms", got.Spans[0].DurationMs)
	}
}

// TestRunTelemetryLongRunPersistsCompletely is the review's >512-span case: a run
// with more intervals than one batch must be written in full, and replaying all
// of it must leave the same rows. The daemon chunks its report; here the chunks
// are posted directly to show the endpoint accepts them.
func TestRunTelemetryLongRunPersistsCompletely(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	project := f.Project(t, "Telemetry long run project", testutil.Cols{"mode": "research"})
	issue := f.Issue(t, "Telemetry long run", testutil.Cols{"project_id": project})
	runtime := f.Runtime(t, "telemetry-long-runtime")
	agent := f.Agent(t, "telemetry-long-agent", runtime)
	task := f.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id": agent, "runtime_id": runtime, "issue_id": issue, "status": "running", "priority": 0,
	})

	const chunks = 3
	const perChunk = 400 // the daemon's telemetryChunk
	start := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Millisecond)
	var body strings.Builder
	body.WriteString(`{"spans":[`)
	total := 0
	for chunk := 0; chunk < chunks; chunk++ {
		for i := 0; i < perChunk; i++ {
			if i > 0 {
				body.WriteString(",")
			}
			at := start.Add(time.Duration(total) * 10 * time.Millisecond)
			state := "tool"
			if total%2 == 0 {
				state = "thinking"
			}
			fmt.Fprintf(&body, `{"state_kind":%q,"call_id":"call-%d","started_at":%q,"ended_at":%q}`,
				state, total, at.Format(time.RFC3339Nano), at.Add(10*time.Millisecond).Format(time.RFC3339Nano))
			total++
		}
		body.WriteString(`]}`)
		telemetryCall(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, body.String(), 200, nil)
		// Replay the same chunk: a lost response followed by a retry.
		telemetryCall(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, body.String(), 200, nil)
		body.Reset()
		body.WriteString(`{"spans":[`)
	}

	if total <= 512 {
		t.Fatalf("test wrote %d spans, want more than one batch", total)
	}
	var rows int
	if err := testPool.QueryRow(context.Background(),
		`SELECT COUNT(*) FROM run_telemetry_spans WHERE task_id = $1`, task).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != total {
		t.Fatalf("persisted %d spans, want all %d (a long run must not be truncated)", rows, total)
	}
}

// TestRunTelemetryAttribution BindsNodeRun: a node run is attributed to its
// project, node and run; an ordinary Research run follows its issue to the root.
//
// This is the review's third finding: the attribution query returned a literal
// NULL node id, so no run could ever be attributed to the node that spawned it.
func TestRunTelemetryAttributionBindsNodeRun(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	project := f.Project(t, "Node attribution project", testutil.Cols{"mode": "research"})
	issue := f.Issue(t, "Node attribution run", testutil.Cols{"project_id": project})
	runtime := f.Runtime(t, "node-attribution-runtime")
	agent := f.Agent(t, "node-attribution-agent", runtime)
	node := f.Insert(t, "proposition_nodes", testutil.Cols{
		"workspace_id": testWorkspaceID, "project_id": project,
		"relation_type": "ROOT", "title": "Attribution root", "status": "running",
	})
	nodeRun := f.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id": agent, "runtime_id": runtime, "issue_id": issue, "status": "running", "priority": 0,
	})
	f.InsertNoID(t, "proposition_node_runs", testutil.Cols{
		"workspace_id": testWorkspaceID, "project_id": project, "node_id": node, "task_id": nodeRun,
	}, "task_id = $1", nodeRun)
	ordinary := f.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id": agent, "runtime_id": runtime, "issue_id": issue, "status": "running", "priority": 0,
	})

	post := func(task string) {
		now := time.Now().UTC().Truncate(time.Millisecond)
		body := fmt.Sprintf(`{"spans":[{"state_kind":"generating","started_at":%q,"ended_at":%q,"input_tokens":10}]}`,
			now.Format(time.RFC3339Nano), now.Add(time.Second).Format(time.RFC3339Nano))
		telemetryCall(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, body, 200, nil)
	}
	post(nodeRun)
	post(ordinary)

	type attribution struct {
		ProjectID, NodeID string
	}
	read := func(task string) attribution {
		var a attribution
		if err := testPool.QueryRow(context.Background(),
			`SELECT COALESCE(project_id::text, ''), COALESCE(node_id::text, '') FROM run_telemetry_spans WHERE task_id = $1`,
			task).Scan(&a.ProjectID, &a.NodeID); err != nil {
			t.Fatalf("read attribution for %s: %v", task, err)
		}
		return a
	}

	if got := read(nodeRun); got.ProjectID != project || got.NodeID != node {
		t.Errorf("node run attributed to project %q node %q, want %q / %q", got.ProjectID, got.NodeID, project, node)
	}
	if got := read(ordinary); got.ProjectID != project || got.NodeID != node {
		t.Errorf("ordinary run attributed to project %q node %q, want %q / %q", got.ProjectID, got.NodeID, project, node)
	}

	// The swimlane groups by node, so the node run's spans must be visible under
	// the project window with the node attached.
	var window struct {
		Spans []persistedSpan `json:"spans"`
	}
	telemetryGet(t, "/api/projects/"+project+"/telemetry/swimlanes?window=1h", testWorkspaceID, 200, &window)
	var withNode int
	for _, span := range window.Spans {
		if span.NodeID == node {
			withNode++
		}
	}
	if withNode != 2 {
		t.Errorf("swimlane has %d spans under the node, want 2", withNode)
	}
}

// telemetryEventCounter subscribes to the bus and counts telemetry append
// events for a task, so a test asserts on what CLIENTS were told rather than
// only on what the DB holds.
func telemetryEventCounter(taskID string) (*int, func()) {
	count := new(int)
	handler := func(e events.Event) {
		if e.Type != "telemetry.span.appended" || e.TaskID != taskID {
			return
		}
		*count++
	}
	testAPIHandler.Bus.Subscribe("telemetry.span.appended", handler)
	return count, func() {}
}

// TestRunTelemetryReplayEmitsOneAppendEvent is the review's event-side finding:
// the same 3-second generating span posted three times produced three realtime
// events even though it produced one row. A reconnect-replaying daemon made every
// client redraw a span that had not changed.
func TestRunTelemetryReplayEmitsOneAppendEvent(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	issue := f.Issue(t, "Telemetry replay events")
	runtime := f.Runtime(t, "telemetry-events-runtime")
	agent := f.Agent(t, "telemetry-events-agent", runtime)
	task := f.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id": agent, "runtime_id": runtime, "issue_id": issue, "status": "running", "priority": 0,
	})
	start := time.Now().UTC().Add(-time.Minute).Truncate(time.Millisecond)
	body := fmt.Sprintf(
		`{"spans":[{"state_kind":"generating","started_at":%q,"ended_at":%q,"input_tokens":900,"output_tokens":120,"cached_input_tokens":3000}]}`,
		start.Format(time.RFC3339Nano), start.Add(3*time.Second).Format(time.RFC3339Nano))

	count, _ := telemetryEventCounter(task)
	for attempt := 0; attempt < 3; attempt++ {
		telemetryCall(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, body, 200, nil)
	}
	if *count != 1 {
		t.Fatalf("exact replay published %d append events, want 1", *count)
	}

	// A correction — an open span completed later — is a real change and must
	// still be announced.
	openBody := fmt.Sprintf(`{"spans":[{"state_kind":"exec_cmd","tool_name":"Bash","call_id":"c1","started_at":%q}]}`,
		start.Format(time.RFC3339Nano))
	before := *count
	telemetryCall(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, openBody, 200, nil)
	corrected := fmt.Sprintf(`{"spans":[{"state_kind":"exec_cmd","tool_name":"Bash","call_id":"c1","started_at":%q,"ended_at":%q}]}`,
		start.Format(time.RFC3339Nano), start.Add(7*time.Second).Format(time.RFC3339Nano))
	telemetryCall(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, corrected, 200, nil)
	if *count != before+2 {
		t.Fatalf("an open-then-completed span published %d events, want 2 (insert + correction)", *count-before)
	}
	// Replaying the correction again changes nothing.
	telemetryCall(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, corrected, 200, nil)
	if *count != before+2 {
		t.Fatalf("replayed correction published an extra event (%d)", *count-before)
	}
}

// TestRunTelemetryStaleOpenReplayPreservesFinalEnd is the review's ordering case:
// a stale replay of a span as it was first sent — still open — arrives AFTER the
// batch that completed it. The final end time must survive.
func TestRunTelemetryStaleOpenReplayPreservesFinalEnd(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	issue := f.Issue(t, "Telemetry stale replay")
	runtime := f.Runtime(t, "telemetry-stale-runtime")
	agent := f.Agent(t, "telemetry-stale-agent", runtime)
	task := f.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id": agent, "runtime_id": runtime, "issue_id": issue, "status": "running", "priority": 0,
	})
	start := time.Now().UTC().Add(-time.Minute).Truncate(time.Millisecond)
	openBody := fmt.Sprintf(`{"spans":[{"state_kind":"generating","started_at":%q}]}`,
		start.Format(time.RFC3339Nano))
	closedBody := fmt.Sprintf(`{"spans":[{"state_kind":"generating","started_at":%q,"ended_at":%q,"input_tokens":42,"token_source":"provider"}]}`,
		start.Format(time.RFC3339Nano), start.Add(9*time.Second).Format(time.RFC3339Nano))

	telemetryCall(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, openBody, 200, nil)
	telemetryCall(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, closedBody, 200, nil)
	// The stale replay of the original, still-open span.
	telemetryCall(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, openBody, 200, nil)

	var got runTelemetryResponse
	telemetryGet(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, 200, &got)
	if len(got.Spans) != 1 {
		t.Fatalf("got %d rows, want 1", len(got.Spans))
	}
	if got.Spans[0].DurationMs != 9000 {
		t.Errorf("duration = %dms, want the corrected 9000ms (a stale open replay must not truncate it)", got.Spans[0].DurationMs)
	}
	if got.Spans[0].InputTokens != 42 || got.Spans[0].TokenSource != "provider" {
		t.Errorf("stale open replay changed the corrected usage: %+v", got.Spans[0])
	}
}

// TestRunTelemetryParallelRowsDoNotInflateWallClock: a call truncated by overlap
// is stored with its true lifetime on a parallelism row, while the run's
// eight-state breakdown stays equal to the run's wall clock.
func TestRunTelemetryParallelRowsDoNotInflateWallClock(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	issue := f.Issue(t, "Telemetry parallel rows")
	runtime := f.Runtime(t, "telemetry-parallel-runtime")
	agent := f.Agent(t, "telemetry-parallel-agent", runtime)
	task := f.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id": agent, "runtime_id": runtime, "issue_id": issue, "status": "running", "priority": 0,
	})
	start := time.Now().UTC().Add(-time.Minute).Truncate(time.Millisecond)
	body := fmt.Sprintf(`{"spans":[
		{"state_kind":"tool","tool_name":"Read","call_id":"a","started_at":%q,"ended_at":%q},
		{"state_kind":"exec_cmd","tool_name":"Bash","call_id":"b","started_at":%q,"ended_at":%q,"parallelism":true},
		{"state_kind":"exec_cmd","tool_name":"Bash","call_id":"b","started_at":%q,"ended_at":%q}
	]}`,
		start.Format(time.RFC3339Nano), start.Add(2*time.Second).Format(time.RFC3339Nano),
		start.Add(time.Second).Format(time.RFC3339Nano), start.Add(4*time.Second).Format(time.RFC3339Nano),
		start.Add(2*time.Second).Format(time.RFC3339Nano), start.Add(4*time.Second).Format(time.RFC3339Nano))
	telemetryCall(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, body, 200, nil)

	var got runTelemetryResponse
	telemetryGet(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, 200, &got)
	var total int64
	for state, ms := range got.StatesMs {
		if state == "tool" || state == "exec_cmd" {
			total += ms
		}
	}
	// Lane only: Read 0-2s plus Bash 2-4s. The parallel row (1s..4s) repeats
	// clock the lane already holds and must be excluded from states_ms.
	if total != 4000 {
		t.Errorf("tool+exec wall = %dms, want the lane's 4000ms, not 7000ms", total)
	}
	if got.ParallelMs != 3000 {
		t.Errorf("parallel_ms = %d, want the 3s true lifetime of the overlapping call", got.ParallelMs)
	}
	found := false
	for _, call := range got.ParallelCalls {
		if call.CallID == "b" && call.DurationMs == 3000 {
			found = true
		}
	}
	if !found {
		t.Errorf("parallel_calls = %+v, want call b's true 3000ms lifetime", got.ParallelCalls)
	}
}

// TestRunTelemetryTokenScopesStayDistinguishable: request-level, turn-level and
// estimated figures are stored with distinct provenance, so a reader can tell a
// measurement from a distribution.
func TestRunTelemetryTokenScopesStayDistinguishable(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	issue := f.Issue(t, "Telemetry token scopes")
	runtime := f.Runtime(t, "telemetry-scope-runtime")
	agent := f.Agent(t, "telemetry-scope-agent", runtime)
	task := f.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id": agent, "runtime_id": runtime, "issue_id": issue, "status": "running", "priority": 0,
	})
	start := time.Now().UTC().Add(-time.Minute).Truncate(time.Millisecond)
	body := fmt.Sprintf(`{"spans":[
		{"state_kind":"generating","started_at":%q,"ended_at":%q,"input_tokens":100,"output_tokens":10,"token_source":"provider"},
		{"state_kind":"generating","started_at":%q,"ended_at":%q,"input_tokens":200,"output_tokens":20,"token_source":"provider_turn"},
		{"state_kind":"generating","started_at":%q,"ended_at":%q,"input_tokens":300,"output_tokens":30,"token_source":"apportioned"}
	]}`,
		start.Format(time.RFC3339Nano), start.Add(time.Second).Format(time.RFC3339Nano),
		start.Add(time.Second).Format(time.RFC3339Nano), start.Add(2*time.Second).Format(time.RFC3339Nano),
		start.Add(2*time.Second).Format(time.RFC3339Nano), start.Add(3*time.Second).Format(time.RFC3339Nano))
	telemetryCall(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, body, 200, nil)

	var got runTelemetryResponse
	telemetryGet(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, 200, &got)
	sources := map[string]bool{}
	for _, span := range got.Spans {
		sources[span.TokenSource] = true
	}
	for _, want := range []string{"provider", "provider_turn", "apportioned"} {
		if !sources[want] {
			t.Errorf("token source %q not preserved on its row: %+v", want, sources)
		}
	}
	// The weakest figure wins the run summary.
	if got.Tokens.Source != "apportioned" {
		t.Errorf("run token source = %q, want apportioned", got.Tokens.Source)
	}
	if got.Tokens.Input != 600 || got.Tokens.Output != 60 {
		t.Errorf("tokens = %d/%d, want all three figures preserved", got.Tokens.Input, got.Tokens.Output)
	}
}

// TestRunTelemetryMixedBatchLostResponseReplaysExactly is the review's
// lost-response case on a batch that mixes model and tool spans: the response to
// a correct write is lost, the daemon replays the identical batch, and the result
// is the same rows, the same totals and exactly one append event per span.
func TestRunTelemetryMixedBatchLostResponseReplaysExactly(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	project := f.Project(t, "Telemetry mixed replay project", testutil.Cols{"mode": "research"})
	issue := f.Issue(t, "Telemetry mixed replay", testutil.Cols{"project_id": project})
	runtime := f.Runtime(t, "telemetry-mixed-runtime")
	agent := f.Agent(t, "telemetry-mixed-agent", runtime)
	task := f.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id": agent, "runtime_id": runtime, "issue_id": issue, "status": "running", "priority": 0,
	})
	start := time.Now().UTC().Add(-time.Minute).Truncate(time.Millisecond)
	body := fmt.Sprintf(`{"spans":[
		{"state_kind":"thinking","started_at":%q,"ended_at":%q},
		{"state_kind":"generating","started_at":%q,"ended_at":%q,"input_tokens":400,"output_tokens":50,"cached_input_tokens":1600,"token_source":"provider"},
		{"state_kind":"exec_cmd","tool_name":"Bash","call_id":"c1","started_at":%q,"ended_at":%q},
		{"state_kind":"tool","tool_name":"Read","call_id":"c2","started_at":%q,"ended_at":%q},
		{"state_kind":"generating","started_at":%q,"ended_at":%q,"input_tokens":60,"output_tokens":20,"cached_input_tokens":1950,"token_source":"provider"}
	]}`,
		start.Format(time.RFC3339Nano), start.Add(2*time.Second).Format(time.RFC3339Nano),
		start.Add(2*time.Second).Format(time.RFC3339Nano), start.Add(6*time.Second).Format(time.RFC3339Nano),
		start.Add(6*time.Second).Format(time.RFC3339Nano), start.Add(11*time.Second).Format(time.RFC3339Nano),
		start.Add(11*time.Second).Format(time.RFC3339Nano), start.Add(12*time.Second).Format(time.RFC3339Nano),
		start.Add(12*time.Second).Format(time.RFC3339Nano), start.Add(15*time.Second).Format(time.RFC3339Nano))

	count, _ := telemetryEventCounter(task)
	telemetryCall(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, body, 200, nil)
	firstEvents := *count
	if firstEvents != 5 {
		t.Fatalf("first write published %d events, want one per span (5)", firstEvents)
	}
	var first runTelemetryResponse
	telemetryGet(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, 200, &first)

	// The response was lost: the daemon replays the byte-identical batch.
	telemetryCall(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, body, 200, nil)
	if *count != firstEvents {
		t.Errorf("lost-response replay published %d extra events, want 0", *count-firstEvents)
	}

	var second runTelemetryResponse
	telemetryGet(t, "/api/daemon/tasks/"+task+"/telemetry", testWorkspaceID, 200, &second)
	if len(second.Spans) != len(first.Spans) {
		t.Fatalf("replay produced %d rows, want %d", len(second.Spans), len(first.Spans))
	}
	if fmt.Sprint(second.StatesMs) != fmt.Sprint(first.StatesMs) {
		t.Errorf("replay changed the states: %v then %v", first.StatesMs, second.StatesMs)
	}
	if second.Tokens != first.Tokens {
		t.Errorf("replay changed the tokens: %+v then %+v", first.Tokens, second.Tokens)
	}
	// The run's total wall clock is the sum of the five intervals, once.
	var total int64
	for _, ms := range second.StatesMs {
		total += ms
	}
	if total != 15000 {
		t.Errorf("wall clock = %dms, want 15000ms", total)
	}
}

// TestRunTelemetryNodeDispatchAttribution is the review's node-attribution case
// driven through the real dispatch path rather than a hand-inserted binding: a
// node is launched through POST /api/projects/{p}/nodes/{n}/runs, the resulting
// claimed task reports telemetry, and the spans are stamped with that project and
// node. An ordinary run follows its Research issue to the same node.
func TestRunTelemetryNodeDispatchAttribution(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	project := f.Project(t, "Node dispatch project", testutil.Cols{"mode": "research"})
	runtime := f.Runtime(t, "node-dispatch-runtime")
	agent := f.Agent(t, "node-dispatch-agent", runtime)
	// The node endpoint requires the backing issue to be assigned to the agent.
	issue := f.Issue(t, "Node dispatch issue", testutil.Cols{
		"project_id": project, "assignee_type": "agent", "assignee_id": agent,
	})
	node := f.Insert(t, "proposition_nodes", testutil.Cols{
		"workspace_id": testWorkspaceID, "project_id": project,
		"relation_type": "ROOT", "title": "Dispatch root", "status": "pending",
		"issue_id": issue,
	})

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
		testServer.URL+"/api/projects/"+project+"/nodes/"+node+"/runs", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("X-Workspace-ID", testWorkspaceID)
	resp, err := testServer.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var created struct {
		TaskID string `json:"task_id"`
	}
	if resp.StatusCode != http.StatusCreated {
		content := make([]byte, 2048)
		n, _ := resp.Body.Read(content)
		t.Fatalf("dispatch node run = %d, want 201: %s", resp.StatusCode, content[:n])
	}
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	if created.TaskID == "" {
		t.Fatal("node dispatch returned no task id")
	}

	now := time.Now().UTC().Truncate(time.Millisecond)
	body := fmt.Sprintf(`{"spans":[{"state_kind":"generating","started_at":%q,"ended_at":%q,"input_tokens":10,"token_source":"provider"}]}`,
		now.Format(time.RFC3339Nano), now.Add(time.Second).Format(time.RFC3339Nano))
	telemetryCall(t, "/api/daemon/tasks/"+created.TaskID+"/telemetry", testWorkspaceID, body, 200, nil)

	var got struct {
		ProjectID string          `json:"project_id"`
		Spans     []persistedSpan `json:"spans"`
	}
	telemetryGet(t, "/api/daemon/tasks/"+created.TaskID+"/telemetry", testWorkspaceID, 200, &got)
	if len(got.Spans) != 1 {
		t.Fatalf("node run persisted %d spans, want 1", len(got.Spans))
	}
	if got.Spans[0].NodeID != node {
		t.Errorf("node run span node_id = %q, want %q (the node that dispatched it)", got.Spans[0].NodeID, node)
	}
	if got.Spans[0].TaskID != created.TaskID {
		t.Errorf("span task_id = %q, want the dispatched task %q", got.Spans[0].TaskID, created.TaskID)
	}
	if got.ProjectID != project {
		t.Errorf("span project = %q, want %q", got.ProjectID, project)
	}

	// The issue launch shares attribution while retaining its own task ID.
	ordinary := f.Insert(t, "agent_task_queue", testutil.Cols{
		"agent_id": agent, "runtime_id": runtime, "issue_id": issue, "status": "running", "priority": 0,
	})
	telemetryCall(t, "/api/daemon/tasks/"+ordinary+"/telemetry", testWorkspaceID, body, 200, nil)
	var plain struct {
		Spans []persistedSpan `json:"spans"`
	}
	telemetryGet(t, "/api/daemon/tasks/"+ordinary+"/telemetry", testWorkspaceID, 200, &plain)
	if len(plain.Spans) != 1 {
		t.Fatalf("ordinary run persisted %d spans, want 1", len(plain.Spans))
	}
	if plain.Spans[0].NodeID != node {
		t.Errorf("ordinary run span node_id = %q, want %q", plain.Spans[0].NodeID, node)
	}
	if plain.Spans[0].ProjectID != project {
		t.Errorf("ordinary run project = %q, want %q", plain.Spans[0].ProjectID, project)
	}

	// run_id is the task identity the swimlane and the bill key on: the
	// dispatched task's id, not empty and not another run's.
	var runID string
	if err := testPool.QueryRow(context.Background(),
		`SELECT run_id::text FROM run_telemetry_spans WHERE task_id = $1`, ordinary).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	if runID != ordinary {
		t.Errorf("span run_id = %q, want the run's task %q", runID, ordinary)
	}
}
