package handler

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// runTelemetryEvent is the realtime hint the swimlane and the four capsules
// refresh on. It is the name the PRD fixes, so ISS-14/ISS-15 can subscribe before
// this lands.
const runTelemetryEvent = "telemetry.span.appended"

// runTelemetryStateKinds is the closed set of eight atomic states from REQ-501.
// The database enforces the same set; validating here turns a malformed daemon
// batch into a 400 that names the offending field instead of a constraint error.
var runTelemetryStateKindSet = map[string]struct{}{
	"queue_key": {}, "wait_reply": {}, "pending_sched": {}, "wait_bg": {},
	"thinking": {}, "generating": {}, "exec_cmd": {}, "tool": {},
}

const (
	// runTelemetryBatchLimit caps one POST. A long fan-out run legitimately has
	// many more intervals than 512 (every tool call is at least two), so this is
	// a per-request size bound, not a per-run one: the daemon splits a large run
	// into chunks and the primary-key upsert makes the chunks independently
	// replayable. Truncating a real run's tail would leave exactly the missing
	// duration this feature exists to remove.
	runTelemetryBatchLimit = 2000
	// runTelemetryMaxSpan caps a single interval at 30 days. Spans are
	// second-scale, so anything larger is a clock problem, and storing it would
	// poison every average computed over the table.
	runTelemetryMaxSpan = 30 * 24 * time.Hour
)

// Where a span's token figures came from. Kept in step with the daemon's
// telemetry.tokenSource* and with migration 476's documented values.
const (
	// tokenSourceProvider is a provider figure for ONE model request.
	tokenSourceProvider = "provider"
	// tokenSourceProviderTurn is a provider figure for a whole turn containing
	// several invocations. Exact in total; the per-request split inside it is a
	// distribution, so a reader must not quote it as a request measurement.
	tokenSourceProviderTurn = "provider_turn"
	// tokenSourceApportioned is a share of a run total: a distribution only.
	tokenSourceApportioned = "apportioned"
)

// TaskTelemetrySpanRequest is one span as the daemon reports it.
type TaskTelemetrySpanRequest struct {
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
	TokenSource       string `json:"token_source"`
	Parallelism       bool   `json:"parallelism,omitempty"`
}

type TaskTelemetryBatchRequest struct {
	Spans []TaskTelemetrySpanRequest `json:"spans"`
}

// ReportTaskTelemetry receives a run's finished spans. The daemon is the only
// writer: it observes the provider stream, so it alone can classify an interval
// into one of the eight states. The server validates the shape, resolves
// attribution, and stores what it is handed.
//
// The daemon sends this best-effort (it must never fail a run), so a lost
// response produces a replay. Rows therefore carry a deterministic id derived
// from task, state, call id and start instant, which is the table's primary key,
// and the insert upserts on it with DO UPDATE: a replay overwrites the same
// interval (including one whose end was not yet known) instead of adding a
// second that would double the run's wall clock. This holds for every state,
// not only the ones that have a tool call id to key on.
//
// Two properties follow from that and are both load-bearing:
//   - the end only moves forward, so a stale replay of a span as it was first
//     sent (still open) cannot truncate the correction a later batch wrote;
//   - only a write that changes the row is returned, so the append event is
//     published once per real change rather than once per attempt. A lost
//     response followed by a byte-identical replay used to re-announce every
//     span to every client.
func (h *Handler) ReportTaskTelemetry(w http.ResponseWriter, r *http.Request) {
	taskID := chi.URLParam(r, "taskId")
	var req TaskTelemetryBatchRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if len(req.Spans) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"spans": 0})
		return
	}
	if len(req.Spans) > runTelemetryBatchLimit {
		writeError(w, http.StatusBadRequest, "too many spans in one batch")
		return
	}

	task, wsID, ok := h.requireDaemonTaskAccessWithWorkspace(w, r, taskID)
	if !ok {
		return
	}

	// Attribution: a run belongs to a project through its issue. node_id stays
	// NULL until a proposition node is bound to the run — issue, chat, autopilot
	// and quick-create runs have none, and refusing them would leave exactly the
	// runs this table exists to account for without any rows.
	var projectID, nodeID pgtype.UUID
	if task.IssueID.Valid {
		attribution, err := h.Queries.GetTaskProjectForTelemetry(r.Context(), task.ID)
		if err != nil && !isNotFound(err) {
			slog.Warn("resolve task project for telemetry failed", "task_id", taskID, "error", err)
			writeError(w, http.StatusInternalServerError, "failed to resolve telemetry attribution")
			return
		}
		if err == nil {
			projectID, nodeID = attribution.ProjectID, attribution.NodeID
		}
	}

	workspaceID, err := parseUUIDString(wsID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to resolve workspace")
		return
	}

	now := time.Now().UTC()
	params := db.InsertRunTelemetrySpansParams{
		TaskID:            task.ID,
		WorkspaceID:       workspaceID,
		ProjectID:         projectID,
		NodeID:            nodeID,
		RunID:             task.ID,
		Ids:               make([]pgtype.UUID, 0, len(req.Spans)),
		CallIds:           make([]string, 0, len(req.Spans)),
		ToolNames:         make([]string, 0, len(req.Spans)),
		StateKinds:        make([]string, 0, len(req.Spans)),
		StartedAt:         make([]pgtype.Timestamptz, 0, len(req.Spans)),
		EndedAt:           make([]pgtype.Timestamptz, 0, len(req.Spans)),
		DurationsMs:       make([]int64, 0, len(req.Spans)),
		InputTokens:       make([]int64, 0, len(req.Spans)),
		OutputTokens:      make([]int64, 0, len(req.Spans)),
		CachedInputTokens: make([]int64, 0, len(req.Spans)),
		InferenceTokens:   make([]int64, 0, len(req.Spans)),
		TokenSources:      make([]string, 0, len(req.Spans)),
		Parallelisms:      make([]bool, 0, len(req.Spans)),
	}
	for _, span := range req.Spans {
		if _, known := runTelemetryStateKindSet[span.StateKind]; !known {
			writeError(w, http.StatusBadRequest, "unknown state_kind")
			return
		}
		started, err := time.Parse(time.RFC3339Nano, span.StartedAt)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid started_at")
			return
		}
		ended := started
		if span.EndedAt != "" {
			ended, err = time.Parse(time.RFC3339Nano, span.EndedAt)
			if err != nil {
				writeError(w, http.StatusBadRequest, "invalid ended_at")
				return
			}
			if ended.Before(started) {
				writeError(w, http.StatusBadRequest, "ended_at precedes started_at")
				return
			}
		}
		if ended.Sub(started) > runTelemetryMaxSpan || started.After(now.Add(time.Hour)) {
			// A clock far in the future or a weeks-long interval is a broken
			// sender, not a long run. Refuse rather than store a figure every
			// later average has to work around.
			writeError(w, http.StatusBadRequest, "span duration or timestamp out of range")
			return
		}
		if span.InputTokens < 0 || span.OutputTokens < 0 || span.CachedInputTokens < 0 || span.InferenceTokens < 0 {
			writeError(w, http.StatusBadRequest, "token counts must not be negative")
			return
		}
		if span.TokenSource != "" && span.TokenSource != tokenSourceProvider &&
			span.TokenSource != tokenSourceProviderTurn && span.TokenSource != tokenSourceApportioned {
			// The label decides whether a downstream bill treats the figure as a
			// measurement, so an unrecognised one is refused rather than stored
			// and silently read as an estimate.
			writeError(w, http.StatusBadRequest, "unknown token_source")
			return
		}
		tokenSource := span.TokenSource
		if tokenSource == "" && (span.InputTokens > 0 || span.OutputTokens > 0 || span.CachedInputTokens > 0) {
			// A token-bearing span that does not say where its figures came from
			// is an estimate until proven otherwise: the column exists so a bill
			// can tell the two apart, and an empty label would be read as a wait
			// interval with tokens rather than as a measurement.
			tokenSource = tokenSourceApportioned
		}
		inferenceTokens := span.InferenceTokens
		if inferenceTokens == 0 && tokenSource == tokenSourceProvider {
			// A provider-reported request states the prompt it was invoked with.
			// When the sender omits it, the provider's own input and cache-read
			// figures are that prompt, so a zero it did not intend cannot make
			// the cache hit rate read as a miss.
			inferenceTokens = span.InputTokens + span.CachedInputTokens
		}
		// The stored duration is derived from the instants rather than trusted
		// from the request, so duration_ms can never disagree with the interval
		// the swimlane draws.
		durationMs := ended.Sub(started).Milliseconds()
		params.Ids = append(params.Ids, pgtype.UUID{
			Bytes: telemetrySpanID(uuidToString(task.ID), span.CallID, span.StateKind, started),
			Valid: true,
		})
		params.CallIds = append(params.CallIds, span.CallID)
		params.ToolNames = append(params.ToolNames, span.ToolName)
		params.StateKinds = append(params.StateKinds, span.StateKind)
		params.StartedAt = append(params.StartedAt, pgtype.Timestamptz{Time: started.UTC(), Valid: true})
		params.EndedAt = append(params.EndedAt, pgtype.Timestamptz{Time: ended.UTC(), Valid: true})
		params.DurationsMs = append(params.DurationsMs, durationMs)
		params.InputTokens = append(params.InputTokens, span.InputTokens)
		params.OutputTokens = append(params.OutputTokens, span.OutputTokens)
		params.CachedInputTokens = append(params.CachedInputTokens, span.CachedInputTokens)
		params.InferenceTokens = append(params.InferenceTokens, inferenceTokens)
		params.TokenSources = append(params.TokenSources, tokenSource)
		params.Parallelisms = append(params.Parallelisms, span.Parallelism)
	}

	created, err := h.Queries.InsertRunTelemetrySpans(r.Context(), params)
	if err != nil {
		slog.Error("insert run telemetry spans failed", "task_id", taskID, "count", len(req.Spans), "error", err)
		writeError(w, http.StatusInternalServerError, "failed to persist telemetry")
		return
	}

	// Broadcast reach matches the transcript stream: only issue- and
	// chat-backed tasks have a live surface, and widening it would be a product
	// change. Autopilot and quick-create runs are stored without an event,
	// exactly as their transcript is.
	if task.IssueID.Valid || task.ChatSessionID.Valid {
		for _, row := range created {
			h.publishTask(runTelemetryEvent, wsID, "system", "", taskID, telemetryEventPayload{
				ProjectID:    uuidOrEmpty(row.ProjectID),
				NodeID:       uuidOrEmpty(row.NodeID),
				StateKind:    row.StateKind,
				DurationMs:   row.DurationMs,
				Tokens:       row.InputTokens + row.OutputTokens,
				CachedTokens: row.CachedInputTokens,
			})
		}
	}

	// "spans" is what the batch carried; "changed" is how many rows an exact
	// replay left untouched. A successful retry of a lost response therefore
	// reports the batch as accepted without pretending it wrote anything new.
	writeJSON(w, http.StatusOK, map[string]any{"spans": len(req.Spans), "changed": len(created)})
}

// telemetryEventPayload is the WebSocket frame shape the PRD names:
// node_id, state_kind, duration_ms, tokens, cached_tokens.
type telemetryEventPayload struct {
	ProjectID    string `json:"project_id,omitempty"`
	NodeID       string `json:"node_id"`
	StateKind    string `json:"state_kind"`
	DurationMs   int64  `json:"duration_ms"`
	Tokens       int64  `json:"tokens"`
	CachedTokens int64  `json:"cached_tokens"`
}

// telemetrySpanID mirrors the daemon's deterministic derivation so both sides
// name the same interval. Task + state + call id + start instant is unique within
// a run: the daemon never opens two intervals in one state at the same instant.
func telemetrySpanID(taskID, callID, state string, startedAt time.Time) [16]byte {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%d", taskID, callID, state, startedAt.UnixNano())))
	var id [16]byte
	copy(id[:], sum[:16])
	return id
}

// TaskRunTelemetryResponse is one run's persisted spans plus the eight-state
// rollup and token attribution.
type TaskRunTelemetryResponse struct {
	TaskID    string                `json:"task_id"`
	ProjectID string                `json:"project_id,omitempty"`
	Spans     []db.RunTelemetrySpan `json:"spans"`
	StatesMs  map[string]int64      `json:"states_ms"`
	// ParallelMs is wall clock during which more than one tool call was running.
	// It is already inside StatesMs; it is reported so a reader can see how much
	// of the run was parallel. ParallelCalls carries the true per-call lifetimes
	// that the exclusive rows had to truncate.
	ParallelMs    int64                  `json:"parallel_ms"`
	ParallelCalls []parallelCallInterval `json:"parallel_calls,omitempty"`
	Tokens        taskTelemetryTokens    `json:"tokens"`
}

// parallelCallInterval is one tool call's real start-to-result interval, as
// recorded on its parallelism row.
type parallelCallInterval struct {
	CallID     string `json:"call_id"`
	ToolName   string `json:"tool_name"`
	StateKind  string `json:"state_kind"`
	StartedAt  string `json:"started_at"`
	EndedAt    string `json:"ended_at"`
	DurationMs int64  `json:"duration_ms"`
}

// weakerTokenSource keeps the least exact provenance seen, so a run's summary
// never claims more precision than one of its rows has.
func weakerTokenSource(a, b string) string {
	rank := func(s string) int {
		switch s {
		case "provider":
			return 0
		case "provider_turn":
			return 1
		case "apportioned":
			return 2
		}
		return -1
	}
	if b == "" {
		return a
	}
	if a == "" || rank(b) > rank(a) {
		return b
	}
	return a
}

type taskTelemetryTokens struct {
	Input           int64   `json:"input_tokens"`
	Output          int64   `json:"output_tokens"`
	CachedInput     int64   `json:"cached_input_tokens"`
	Inference       int64   `json:"inference_tokens"`
	PrefixCacheRate float64 `json:"prefix_cache_hit_rate"`
	// Source is "provider" when every token figure on this run was reported per
	// request, "apportioned" when any was derived from a run total, and "" when
	// the run reported no tokens. A reader that bills or quotes a cache hit rate
	// must show which it is looking at.
	Source string `json:"token_source"`
}

// GetTaskRunTelemetry returns one run's spans exactly as persisted, so an
// acceptance check and ISS-15's bill read the same rows the swimlane draws.
// Scoped like every other task read.
func (h *Handler) GetTaskRunTelemetry(w http.ResponseWriter, r *http.Request) {
	taskID := chi.URLParam(r, "taskId")
	task, _, ok := h.requireDaemonTaskAccessWithWorkspace(w, r, taskID)
	if !ok {
		return
	}
	spans, err := h.Queries.ListRunTelemetrySpans(r.Context(), task.ID)
	if err != nil {
		slog.Error("list run telemetry spans failed", "task_id", taskID, "error", err)
		writeError(w, http.StatusInternalServerError, "failed to load telemetry")
		return
	}
	writeJSON(w, http.StatusOK, summarizeTaskSpans(taskID, spans))
}

func summarizeTaskSpans(taskID string, spans []db.RunTelemetrySpan) TaskRunTelemetryResponse {
	resp := TaskRunTelemetryResponse{TaskID: taskID, Spans: spans, StatesMs: map[string]int64{}}
	for _, span := range spans {
		if resp.ProjectID == "" && span.ProjectID.Valid {
			resp.ProjectID = uuidToString(span.ProjectID)
		}
		if span.Parallelism {
			// A parallel row repeats clock the exclusive lane already holds.
			// Counting it would make the run's eight-state breakdown exceed its
			// own wall time; it is reported separately as parallel_ms.
			resp.ParallelMs += span.DurationMs
			if span.StateKind == "tool" || span.StateKind == "exec_cmd" {
				resp.ParallelCalls = append(resp.ParallelCalls, parallelCallInterval{
					CallID:     span.CallID,
					ToolName:   span.ToolName,
					StateKind:  span.StateKind,
					StartedAt:  span.StartedAt.Time.UTC().Format(time.RFC3339Nano),
					EndedAt:    span.EndedAt.Time.UTC().Format(time.RFC3339Nano),
					DurationMs: span.DurationMs,
				})
			}
			continue
		}
		resp.StatesMs[span.StateKind] += span.DurationMs
		resp.Tokens.Input += span.InputTokens
		resp.Tokens.Output += span.OutputTokens
		resp.Tokens.CachedInput += span.CachedInputTokens
		resp.Tokens.Inference += span.InferenceTokens
		resp.Tokens.Source = weakerTokenSource(resp.Tokens.Source, span.TokenSource)
	}
	if resp.Tokens.Inference > 0 {
		resp.Tokens.PrefixCacheRate = float64(resp.Tokens.CachedInput) / float64(resp.Tokens.Inference)
	}
	return resp
}

// projectTelemetryRowLimit bounds one swimlane read. A 24 h window over a busy
// fan-out project can hold more spans than a browser should be sent in one
// response, so the read is capped and says so rather than silently truncating.
const projectTelemetryRowLimit = 20000

// ProjectRunTelemetryResponse is the swimlane window: per-state totals plus the
// spans needed to draw per-node lanes.
type ProjectRunTelemetryResponse struct {
	ProjectID    string                `json:"project_id"`
	Since        string                `json:"since"`
	StatesMs     map[string]int64      `json:"states_ms"`
	Spans        []db.RunTelemetrySpan `json:"spans"`
	TaskStatuses map[string]string     `json:"task_statuses"`
	// Truncated reports that the window held more spans than the row limit, so
	// the caller renders a partial swimlane knowingly rather than as the whole
	// truth. Narrow the window to see the rest.
	Truncated bool `json:"truncated"`
	// ParallelMs is clock covered by parallel tool rows, which StatesMs excludes.
	ParallelMs int64 `json:"parallel_ms"`
}

// GetProjectRunTelemetry returns a project's spans since a window start — the
// read ISS-14's swimlane and ISS-15's bill both need. Defaults to 24h; a bad
// window is a 400 rather than a silent default, because a caller that asked for a
// week and got a day would draw a misleading chart.
func (h *Handler) GetProjectRunTelemetry(w http.ResponseWriter, r *http.Request) {
	scope, ok := h.propositionScope(w, r)
	if !ok {
		return
	}
	window := 24 * time.Hour
	if raw := r.URL.Query().Get("window"); raw != "" {
		parsed, err := time.ParseDuration(raw)
		if err != nil || parsed <= 0 || parsed > 30*24*time.Hour {
			writeError(w, http.StatusBadRequest, "invalid window")
			return
		}
		window = parsed
	}
	until := time.Now().UTC()
	since := until.Add(-window)
	rows, err := h.Queries.ListProjectRunTelemetrySpans(r.Context(), db.ListProjectRunTelemetrySpansParams{
		ProjectID:   scope.projectID,
		WorkspaceID: scope.workspaceID,
		Earliest:    pgtype.Timestamptz{Time: since.Add(-runTelemetryMaxSpan), Valid: true},
		WindowEnd:   pgtype.Timestamptz{Time: until, Valid: true},
		WindowStart: pgtype.Timestamptz{Time: since, Valid: true},
		RowLimit:    projectTelemetryRowLimit,
	})
	if err != nil {
		slog.Error("list project telemetry spans failed", "project_id", uuidToString(scope.projectID), "error", err)
		writeError(w, http.StatusInternalServerError, "failed to load telemetry")
		return
	}
	resp := ProjectRunTelemetryResponse{
		ProjectID:    uuidToString(scope.projectID),
		Since:        since.Format(time.RFC3339Nano),
		StatesMs:     map[string]int64{},
		Spans:        make([]db.RunTelemetrySpan, 0, len(rows)),
		TaskStatuses: map[string]string{},
	}
	for _, row := range rows {
		span := row.RunTelemetrySpan
		resp.Spans = append(resp.Spans, span)
		if row.TaskStatus != "" {
			resp.TaskStatuses[uuidToString(span.TaskID)] = row.TaskStatus
		}
		start := since
		if span.StartedAt.Time.After(start) {
			start = span.StartedAt.Time
		}
		end := until
		if span.EndedAt.Time.Before(end) {
			end = span.EndedAt.Time
		}
		duration := max(0, end.Sub(start).Round(time.Millisecond).Milliseconds())
		if span.Parallelism {
			resp.ParallelMs += duration
			continue
		}
		resp.StatesMs[span.StateKind] += duration
	}
	resp.Truncated = len(rows) >= projectTelemetryRowLimit
	if r.URL.Query().Get("fields") == "timeline" {
		writeJSON(w, http.StatusOK, projectTimelineResponse{ProjectRunTelemetryResponse: resp, Spans: timelineSpans(resp.Spans)})
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// projectTimelineResponse is the response for `?fields=timeline`: the same
// window, with only the span fields a swimlane draws. Its Spans shadows the
// embedded field. A busy day holds over ten thousand spans and the page polls
// them, so the token, run and scope columns are most of the transfer.
type projectTimelineResponse struct {
	ProjectRunTelemetryResponse
	Spans []timelineSpan `json:"spans"`
}

type timelineSpan struct {
	ID          pgtype.UUID        `json:"id"`
	TaskID      pgtype.UUID        `json:"task_id"`
	NodeID      pgtype.UUID        `json:"node_id"`
	StateKind   string             `json:"state_kind"`
	StartedAt   pgtype.Timestamptz `json:"started_at"`
	EndedAt     pgtype.Timestamptz `json:"ended_at"`
	ToolName    string             `json:"tool_name,omitempty"`
	Parallelism bool               `json:"parallelism,omitempty"`
}

func timelineSpans(rows []db.RunTelemetrySpan) []timelineSpan {
	spans := make([]timelineSpan, len(rows))
	for i, row := range rows {
		spans[i] = timelineSpan{
			ID: row.ID, TaskID: row.TaskID, NodeID: row.NodeID, StateKind: row.StateKind,
			StartedAt: row.StartedAt, EndedAt: row.EndedAt, ToolName: row.ToolName, Parallelism: row.Parallelism,
		}
	}
	return spans
}

func uuidOrEmpty(u pgtype.UUID) string {
	if !u.Valid {
		return ""
	}
	return uuidToString(u)
}
