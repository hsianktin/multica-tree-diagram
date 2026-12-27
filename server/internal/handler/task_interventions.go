package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

// Live-terminal interventions (DEMO1-383).
//
// A member watching a run in progress (`multica task attach`) can type into
// it: an input is appended to the agent's session, an interrupt stops the turn
// in flight and optionally redirects it with a new instruction. Everything
// goes into the SAME task and session — an intervention never enqueues a task
// and never starts a session; a run that is not running refuses it.
//
// The server only records intent. The daemon running the task polls the
// pending rows, applies each to the live session, and reports the outcome, so
// every row is also the audit record: who, when, what, into which
// task/issue/session, and whether it went in.

const (
	interventionKindInput     = "input"
	interventionKindInterrupt = "interrupt"
	// attach/detach audit a member opening and leaving the run's real
	// terminal (terminal mode, DEMO1-383 phase 2). They are recorded as
	// delivered: there is nothing for the daemon to apply.
	interventionKindAttach = "attach"
	interventionKindDetach = "detach"
)

// TaskInterventionResponse is one intervention as the API returns it.
type TaskInterventionResponse struct {
	ID          string  `json:"id"`
	WorkspaceID string  `json:"workspace_id"`
	TaskID      string  `json:"task_id"`
	IssueID     *string `json:"issue_id"`
	AgentID     string  `json:"agent_id"`
	SessionID   *string `json:"session_id"`
	ActorType   string  `json:"actor_type"`
	ActorID     string  `json:"actor_id"`
	Kind        string  `json:"kind"`
	Content     string  `json:"content"`
	Status      string  `json:"status"`
	Error       *string `json:"error"`
	CreatedAt   string  `json:"created_at"`
	DeliveredAt *string `json:"delivered_at"`
}

const taskInterventionColumns = `id, workspace_id, task_id, issue_id, agent_id, session_id, actor_type, actor_id,
	kind, content, status, error, created_at, delivered_at`

func scanTaskIntervention(row pgx.Row) (TaskInterventionResponse, error) {
	var (
		id, workspaceID, taskID, issueID, agentID, actorID pgtype.UUID
		sessionID, errText                                 pgtype.Text
		createdAt, deliveredAt                             pgtype.Timestamptz
		out                                                TaskInterventionResponse
	)
	if err := row.Scan(&id, &workspaceID, &taskID, &issueID, &agentID, &sessionID, &out.ActorType, &actorID,
		&out.Kind, &out.Content, &out.Status, &errText, &createdAt, &deliveredAt); err != nil {
		return TaskInterventionResponse{}, err
	}
	out.ID = uuidToString(id)
	out.WorkspaceID = uuidToString(workspaceID)
	out.TaskID = uuidToString(taskID)
	out.IssueID = uuidToPtr(issueID)
	out.AgentID = uuidToString(agentID)
	out.SessionID = textToPtr(sessionID)
	out.ActorID = uuidToString(actorID)
	out.Error = textToPtr(errText)
	out.CreatedAt = timestampToString(createdAt)
	out.DeliveredAt = timestampToPtr(deliveredAt)
	return out, nil
}

func (h *Handler) queryTaskInterventions(ctx context.Context, sql string, args ...any) ([]TaskInterventionResponse, error) {
	rows, err := h.DB.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TaskInterventionResponse{}
	for rows.Next() {
		iv, err := scanTaskIntervention(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, iv)
	}
	return out, rows.Err()
}

// loadTaskForMember resolves a task for the user-facing routes with the same
// gates as CancelTaskByUser: the task must be in the caller's workspace
// (anything else is not found), a chat task only for the member who opened
// the conversation, any other task only for members who can access its agent.
// Typing into a run is at least as privileged as cancelling it.
func (h *Handler) loadTaskForMember(w http.ResponseWriter, r *http.Request) (db.AgentTaskQueue, string, bool) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return db.AgentTaskQueue{}, "", false
	}
	workspaceID := ctxWorkspaceID(r.Context())
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return db.AgentTaskQueue{}, "", false
	}
	taskUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "taskId"), "task_id")
	if !ok {
		return db.AgentTaskQueue{}, "", false
	}
	task, err := h.Queries.GetAgentTaskInWorkspace(r.Context(), db.GetAgentTaskInWorkspaceParams{
		ID:          taskUUID,
		WorkspaceID: wsUUID,
	})
	if err != nil {
		writeError(w, http.StatusNotFound, "task not found")
		return db.AgentTaskQueue{}, "", false
	}
	if !h.authorizeUserTaskAccess(w, r, task, userID, workspaceID, wsUUID) {
		return db.AgentTaskQueue{}, "", false
	}
	return task, workspaceID, true
}

type CreateTaskInterventionRequest struct {
	Kind    string `json:"kind"`
	Content string `json:"content"`
}

// CreateTaskIntervention records a member's input or interrupt for a running
// task. A task that is not running answers 409 and nothing is recorded: the
// intervention exists only for the live session, never as new work.
func (h *Handler) CreateTaskIntervention(w http.ResponseWriter, r *http.Request) {
	// Backstop for the router's RequireHumanActor: an agent process must not
	// type into another run as if it were the watching member.
	if isMachineCredentialActor(r) {
		writeError(w, http.StatusForbidden, "this endpoint is only available to human actors")
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	task, wsID, ok := h.loadTaskForMember(w, r)
	if !ok {
		return
	}
	var req CreateTaskInterventionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	switch req.Kind {
	case interventionKindInput:
		if strings.TrimSpace(req.Content) == "" {
			writeError(w, http.StatusBadRequest, "content is required for an input intervention")
			return
		}
	case interventionKindInterrupt, interventionKindAttach, interventionKindDetach:
	default:
		writeError(w, http.StatusBadRequest, "kind must be input, interrupt, attach or detach")
		return
	}
	// Attach and detach are audit rows, resolved on insert. A detach is
	// still recorded after the run ended under the member's terminal.
	status, requireRunning := "pending", true
	switch req.Kind {
	case interventionKindAttach:
		status = "delivered"
	case interventionKindDetach:
		status, requireRunning = "delivered", false
	}
	actorUUID, ok := parseUUIDOrBadRequest(w, userID, "user_id")
	if !ok {
		return
	}

	// Insert only while the task is running, in one statement, so a run that
	// ends between the check and the insert cannot collect a row.
	iv, err := scanTaskIntervention(h.DB.QueryRow(r.Context(), `
		INSERT INTO task_intervention (id, workspace_id, task_id, issue_id, agent_id, session_id,
		                               actor_type, actor_id, kind, content, status, delivered_at)
		SELECT COALESCE($1::uuid, gen_random_uuid()), $2, t.id, t.issue_id, t.agent_id, t.session_id,
		       'member', $4, $5, $6, $7, CASE WHEN $7 = 'delivered' THEN now() END
		FROM agent_task_queue t
		WHERE t.id = $3 AND (t.status = 'running' OR NOT $8)
		RETURNING `+taskInterventionColumns,
		dbid.NewV7(), parseUUID(wsID), task.ID, actorUUID, req.Kind, req.Content, status, requireRunning))
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusConflict, "task is not running")
		return
	}
	if err != nil {
		slog.Warn("task interventions: insert failed", "task_id", uuidToString(task.ID), "error", err)
		writeError(w, http.StatusInternalServerError, "failed to record intervention")
		return
	}
	slog.Info("task intervention recorded", "task_id", iv.TaskID, "intervention_id", iv.ID, "kind", iv.Kind, "actor_id", iv.ActorID)
	writeJSON(w, http.StatusCreated, iv)
}

// ListTaskInterventions returns the audit log of a task's interventions,
// oldest first. Rows still pending on a run that has ended can no longer be
// delivered; they are marked expired here, lazily, so the log tells the truth.
func (h *Handler) ListTaskInterventions(w http.ResponseWriter, r *http.Request) {
	task, _, ok := h.loadTaskForMember(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if _, err := h.DB.Exec(ctx, `
		UPDATE task_intervention
		SET status = 'expired', error = 'run ended before delivery'
		WHERE task_id = $1 AND status = 'pending'
		  AND EXISTS (SELECT 1 FROM agent_task_queue WHERE id = $1 AND status IN ('completed', 'failed', 'cancelled'))
	`, task.ID); err != nil {
		slog.Warn("task interventions: expire failed", "task_id", uuidToString(task.ID), "error", err)
	}
	out, err := h.queryTaskInterventions(ctx, `SELECT `+taskInterventionColumns+`
		FROM task_intervention WHERE task_id = $1 ORDER BY created_at, id`, task.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list interventions")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"task_status":   task.Status,
		"task":          h.taskInterventionSummary(ctx, task),
		"interventions": out,
	})
}

// taskInterventionSummary describes the run an intervention log belongs to,
// enough for the terminal window's header and its exit check.
func (h *Handler) taskInterventionSummary(ctx context.Context, task db.AgentTaskQueue) map[string]any {
	summary := map[string]any{
		"id":         uuidToString(task.ID),
		"status":     task.Status,
		"agent_id":   uuidToString(task.AgentID),
		"issue_id":   uuidToPtr(task.IssueID),
		"session_id": textToPtr(task.SessionID),
	}
	var agentName string
	var issueNumber pgtype.Int4
	var workspaceID pgtype.UUID
	var terminal []byte
	if err := h.DB.QueryRow(ctx, `
		SELECT COALESCE(a.name, ''), i.number, i.workspace_id, t.terminal
		FROM agent_task_queue t
		LEFT JOIN agent a ON a.id = t.agent_id
		LEFT JOIN issue i ON i.id = t.issue_id
		WHERE t.id = $1
	`, task.ID).Scan(&agentName, &issueNumber, &workspaceID, &terminal); err == nil {
		summary["agent_name"] = agentName
		// Where the run's real terminal can be attached (terminal mode);
		// null for a headless run.
		var info *TaskTerminalInfo
		if len(terminal) > 0 {
			info = &TaskTerminalInfo{}
			if json.Unmarshal(terminal, info) != nil {
				info = nil
			}
		}
		summary["terminal"] = info
		if issueNumber.Valid {
			summary["issue_identifier"] = fmt.Sprintf("%s-%d", h.getIssuePrefix(ctx, workspaceID), issueNumber.Int32)
		}
	}
	return summary
}

// ListPendingTaskInterventions returns the interventions the daemon has yet to
// apply to a running task's session, oldest first.
func (h *Handler) ListPendingTaskInterventions(w http.ResponseWriter, r *http.Request) {
	task, _, ok := h.requireDaemonTaskAccessWithWorkspace(w, r, chi.URLParam(r, "taskId"))
	if !ok {
		return
	}
	out := []TaskInterventionResponse{}
	if task.Status == "running" {
		var err error
		out, err = h.queryTaskInterventions(r.Context(), `SELECT `+taskInterventionColumns+`
			FROM task_intervention WHERE task_id = $1 AND status = 'pending' AND NOT opening_prompt ORDER BY created_at, id`, task.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to list interventions")
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": task.Status, "interventions": out})
}

type TaskInterventionResultRequest struct {
	Status string `json:"status"`
	Error  string `json:"error"`
}

// ReportTaskInterventionResult records whether the daemon got an intervention
// into the session. Only a pending row of this task can be resolved, once.
func (h *Handler) ReportTaskInterventionResult(w http.ResponseWriter, r *http.Request) {
	task, _, ok := h.requireDaemonTaskAccessWithWorkspace(w, r, chi.URLParam(r, "taskId"))
	if !ok {
		return
	}
	ivUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "intervention_id")
	if !ok {
		return
	}
	var req TaskInterventionResultRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Status != "delivered" && req.Status != "failed" {
		writeError(w, http.StatusBadRequest, "status must be delivered or failed")
		return
	}
	iv, err := scanTaskIntervention(h.DB.QueryRow(r.Context(), `
		UPDATE task_intervention
		SET status = $3, error = NULLIF($4, ''), delivered_at = now()
		WHERE id = $1 AND task_id = $2 AND status = 'pending' AND NOT opening_prompt
		RETURNING `+taskInterventionColumns,
		ivUUID, task.ID, req.Status, req.Error))
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusConflict, "intervention is not pending for this task")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to record intervention result")
		return
	}
	slog.Info("task intervention resolved", "task_id", iv.TaskID, "intervention_id", iv.ID, "kind", iv.Kind, "status", iv.Status)
	writeJSON(w, http.StatusOK, iv)
}

// TaskTerminalInfo says where a terminal-mode run's tmux session lives
// (DEMO1-383 phase 2): `multica task attach` runs
// `tmux -L <socket> attach -t <session>`, over `ssh -t <host>` when the
// member is on another machine.
type TaskTerminalInfo struct {
	Socket  string `json:"socket"`
	Session string `json:"session"`
	Host    string `json:"host"`
}

// terminalNamePattern bounds what the daemon may report: the CLI passes these
// values to tmux and, for a remote host, through ssh to a remote shell.
var terminalNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// ReportTaskTerminal records where a running task's terminal can be attached.
// The daemon reports it once the tmux session exists.
func (h *Handler) ReportTaskTerminal(w http.ResponseWriter, r *http.Request) {
	task, _, ok := h.requireDaemonTaskAccessWithWorkspace(w, r, chi.URLParam(r, "taskId"))
	if !ok {
		return
	}
	var req TaskTerminalInfo
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	for _, v := range []string{req.Socket, req.Session, req.Host} {
		if !terminalNamePattern.MatchString(v) {
			writeError(w, http.StatusBadRequest, "socket, session and host must be non-empty names of letters, digits, '.', '_' or '-'")
			return
		}
	}
	data, _ := json.Marshal(req)
	tag, err := h.DB.Exec(r.Context(), `UPDATE agent_task_queue SET terminal = $2 WHERE id = $1 AND status = 'running'`, task.ID, data)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to record terminal")
		return
	}
	if tag.RowsAffected() == 0 {
		writeError(w, http.StatusConflict, "task is not running")
		return
	}
	slog.Info("task terminal recorded", "task_id", uuidToString(task.ID), "host", req.Host, "socket", req.Socket, "session", req.Session)
	writeJSON(w, http.StatusOK, req)
}
