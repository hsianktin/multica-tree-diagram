package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// ScheduleIssue creates a single durable run without changing the assignee.
func (h *Handler) ScheduleIssue(w http.ResponseWriter, r *http.Request) {
	issue, ok := h.loadIssueForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	var req struct {
		AgentID string    `json:"agent_id"`
		RunAt   time.Time `json:"run_at"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body (run_at must be RFC3339)")
		return
	}
	agentID, ok := parseUUIDOrBadRequest(w, req.AgentID, "agent_id")
	if !ok {
		return
	}
	if !req.RunAt.After(time.Now()) {
		writeError(w, http.StatusBadRequest, "run_at must be in the future")
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	wsID := uuidToString(issue.WorkspaceID)
	actorType, actorID := h.resolveActor(r, userID, wsID)
	originator := h.invokeOriginatorFromRequest(r, actorType, actorID)
	task, err := h.TaskService.ScheduleIssueTask(r.Context(), issue, agentID, memberActorUserID(actorType, actorID), req.RunAt, func(agent db.Agent) bool {
		return h.canInvokeAgent(r.Context(), agent, actorType, actorID, originator, wsID)
	})
	if errors.Is(err, service.ErrRerunInvokeNotAllowed) {
		h.writeDispatchBlocked(w, http.StatusForbidden, ReasonInvocationNotAllowed)
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"id": uuidToString(task.ID), "agent_id": uuidToString(task.AgentID), "issue_id": uuidToString(task.IssueID),
		"status": task.Status, "run_at": task.FireAt.Time.UTC().Format(time.RFC3339),
	})
}
