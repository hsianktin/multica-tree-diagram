package handler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// GetTaskContext refreshes the text layers of a claim. The claimed project is
// a ceiling, not a selector: moving a task to another project cannot pull
// the new project's guidance into the old project's active execution env.
func (h *Handler) GetTaskContext(w http.ResponseWriter, r *http.Request) {
	task, workspaceID, ok := h.requireDaemonTaskAccessWithWorkspace(w, r, chi.URLParam(r, "taskId"))
	if !ok {
		return
	}
	if task.Status != "running" {
		writeError(w, http.StatusConflict, "task is no longer running")
		return
	}
	var claimedProject pgtype.UUID
	if raw := r.URL.Query().Get("project_id"); raw != "" {
		claimedProject, ok = parseUUIDOrBadRequest(w, raw, "project_id")
		if !ok {
			return
		}
	}
	snapshot, err := h.readTaskContext(r.Context(), task, parseUUID(workspaceID), claimedProject)
	if err != nil {
		slog.Warn("task context: refresh failed", "task_id", uuidToString(task.ID), "error", err)
		writeError(w, http.StatusInternalServerError, "failed to refresh task context")
		return
	}
	writeJSON(w, http.StatusOK, snapshot)
}

func (h *Handler) readTaskContext(ctx context.Context, task db.AgentTaskQueue, wsID, claimedProject pgtype.UUID) (protocol.TaskContextSnapshot, error) {
	ws, err := h.Queries.GetWorkspace(ctx, wsID)
	if err != nil {
		return protocol.TaskContextSnapshot{}, err
	}
	out := protocol.TaskContextSnapshot{WorkspaceID: uuidToString(ws.ID), WorkspacePolicy: ws.Context.String}
	if !claimedProject.Valid {
		return out, nil
	}
	currentProject, err := h.taskContextProject(ctx, task, wsID)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	if currentProject != claimedProject {
		return out, nil
	}
	p, err := h.Queries.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{WorkspaceID: wsID, ID: claimedProject})
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	out.ProjectID = uuidToString(p.ID)
	out.ProjectMode = p.Mode
	if task.IssueID.Valid && task.IssueID == p.ManagerIssueID {
		out.WorkspacePolicy = ""
	} else {
		out.ProjectBrief = p.Description.String
	}
	return out, nil
}

func (h *Handler) taskContextProject(ctx context.Context, task db.AgentTaskQueue, wsID pgtype.UUID) (pgtype.UUID, error) {
	switch {
	case task.IssueID.Valid:
		issue, err := h.Queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: task.IssueID, WorkspaceID: wsID})
		return issue.ProjectID, err
	case task.ChatSessionID.Valid:
		chat, err := h.Queries.GetChatSessionInWorkspace(ctx, db.GetChatSessionInWorkspaceParams{ID: task.ChatSessionID, WorkspaceID: wsID})
		return chat.ProjectID, err
	case task.AutopilotRunID.Valid:
		run, err := h.Queries.GetAutopilotRun(ctx, task.AutopilotRunID)
		if err != nil {
			return pgtype.UUID{}, err
		}
		ap, err := h.Queries.GetAutopilotInWorkspace(ctx, db.GetAutopilotInWorkspaceParams{ID: run.AutopilotID, WorkspaceID: wsID})
		return ap.ProjectID, err
	default:
		var qc service.QuickCreateContext
		if json.Unmarshal(task.Context, &qc) == nil && qc.Type == service.QuickCreateContextType && qc.WorkspaceID == uuidToString(wsID) && qc.ProjectID != "" {
			if project, err := util.ParseUUID(qc.ProjectID); err == nil {
				return project, nil
			}
		}
		return pgtype.UUID{}, nil
	}
}
