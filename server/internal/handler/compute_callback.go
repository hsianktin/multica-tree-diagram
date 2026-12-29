package handler

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/middleware"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// ComputeSupervisorAgentName is the workspace agent that authors every
// durable-compute callback and supervision notice. No work is ever assigned to
// it; it exists so a callback reads as machine-written rather than as the
// runtime owner, and so the comment can carry the submitting task as its
// source_task_id. Create it once per workspace:
//
//	multica agent create --name compute-supervisor --runtime-id <any runtime> \
//	  --description "Author identity for durable compute callbacks; never assign work"
const ComputeSupervisorAgentName = "compute-supervisor"

// computeCallbackContentLimit bounds the daemon-supplied body. The daemon
// already clips to 4 KiB; the server cap is defense in depth.
const computeCallbackContentLimit = 8192

type computeCallbackRequest struct {
	DaemonID  string `json:"daemon_id"`
	Content   string `json:"content"`
	WakeAgent bool   `json:"wake_agent"`
	// JobID and PlacementGrant let a daemon that does not own the task's
	// runtime post for a job the server placed on it (DEMO1-1185).
	JobID          string `json:"job_id,omitempty"`
	PlacementGrant string `json:"placement_grant,omitempty"`
	TerminalState  string `json:"terminal_state,omitempty"`
}

type computeCallbackResponse struct {
	CommentID       string                  `json:"comment_id"`
	AuthorAgentID   string                  `json:"author_agent_id"`
	OwnerAgentName  string                  `json:"owner_agent_name"`
	TriggerOutcomes []CommentTriggerOutcome `json:"trigger_outcomes,omitempty"`
}

// PostComputeCallback lets a daemon post a durable-compute callback onto the
// issue of the task that submitted the job (POST
// /api/daemon/tasks/{taskId}/compute-callback).
//
// The comment is authored by the workspace's compute-supervisor agent with
// source_task_id = the submitting task, so a run it wakes is attributed as a
// delegation from that task (delegated_from_task_id) instead of as a direct
// human action by the daemon's owner. That lineage is what lets delegated
// failure recovery reach the submitter's own coordinator when the follow-up
// run fails. Receipt-backed terminal callbacks resolve the issue's current
// authorized assignee at event dispatch while preserving that lineage.
//
// The caller must own the task's runtime or present a valid placement grant: a daemon token's daemon id must
// match, and a member credential must both name the runtime's daemon and be
// the runtime's owner.
func (h *Handler) PostComputeCallback(w http.ResponseWriter, r *http.Request) {
	task, wsID, ok := h.requireDaemonTaskAccessWithWorkspace(w, r, chi.URLParam(r, "taskId"))
	if !ok {
		return
	}
	var req computeCallbackRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	req.Content = strings.TrimSpace(sanitizeNullBytes(req.Content))
	if req.Content == "" {
		writeError(w, http.StatusBadRequest, "content is required")
		return
	}
	if len(req.Content) > computeCallbackContentLimit {
		req.Content = req.Content[:computeCallbackContentLimit]
	}
	if !task.IssueID.Valid {
		writeError(w, http.StatusBadRequest, "task is not issue-owned")
		return
	}
	if req.PlacementGrant != "" {
		daemonID := middleware.DaemonIDFromContext(r.Context())
		if daemonID == "" {
			daemonID = strings.TrimSpace(req.DaemonID)
		}
		if !verifyComputePlacementGrant(req.PlacementGrant, req.JobID, uuidToString(task.ID), daemonID, wsID) {
			writeError(w, http.StatusForbidden, "invalid placement grant")
			return
		}
	} else if !h.daemonOwnsTaskRuntime(w, r, task, req.DaemonID) {
		return
	}

	ctx := r.Context()
	issue, err := h.Queries.GetIssue(ctx, task.IssueID)
	if err != nil || uuidToString(issue.WorkspaceID) != wsID {
		writeError(w, http.StatusNotFound, "issue not found")
		return
	}
	supervisor, found, err := h.findComputeSupervisor(r, issue.WorkspaceID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load agents")
		return
	}
	if !found {
		writeError(w, http.StatusConflict, "workspace has no active "+ComputeSupervisorAgentName+" agent")
		return
	}

	ownerName := uuidToString(task.AgentID)
	if owner, err := h.Queries.GetAgent(ctx, task.AgentID); err == nil && strings.TrimSpace(owner.Name) != "" {
		ownerName = owner.Name
	}
	nodeScoped, err := h.Queries.IsPropositionNodeRun(ctx, task.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to verify callback conversation")
		return
	}
	if req.TerminalState != "" {
		if !terminalComputeEvent(req.TerminalState) || req.JobID == "" || len(req.JobID) > 128 {
			writeError(w, http.StatusBadRequest, "invalid compute terminal event")
			return
		}
		// A node task has a separate research conversation and dispatch
		// protocol even though its task also carries an issue ID.
		if !nodeScoped {
			h.postTerminalComputeCallback(w, r, task, issue, supervisor, ownerName, req)
			return
		}
	}
	content := req.Content
	if req.WakeAgent {
		if nodeScoped {
			content = computeCallbackMention(ownerName, uuidToString(task.AgentID)) + " " + content
		} else if recipient, ok := h.computeNoticeRecipient(ctx, issue, task); ok {
			content = computeCallbackMention(recipient.Name, uuidToString(recipient.ID)) + " " + content
		} else {
			req.WakeAgent = false
			content += "\n\nNo authorized current issue assignee for compute continuation."
		}
	}

	supervisorID := uuidToString(supervisor.ID)
	created, err := h.Queries.CreateComment(ctx, db.CreateCommentParams{
		ID:              dbid.NewV7(),
		IssueID:         issue.ID,
		WorkspaceID:     issue.WorkspaceID,
		AuthorType:      "agent",
		AuthorID:        supervisor.ID,
		Content:         content,
		Type:            "comment",
		SourceTaskID:    task.ID,
		ComputeCallback: req.WakeAgent,
	})
	if err != nil {
		slog.Warn("compute callback: create comment failed", append(logger.RequestAttrs(r), "error", err, "task_id", uuidToString(task.ID))...)
		writeError(w, http.StatusInternalServerError, "failed to create comment")
		return
	}
	comment := created.Comment()
	resp := commentToResponse(comment, nil, nil)
	resp.IssueRevision = created.IssueRevision
	h.publish(protocol.EventCommentCreated, wsID, "agent", supervisorID, map[string]any{
		"comment":             resp,
		"issue_title":         issue.Title,
		"issue_assignee_type": textToPtr(issue.AssigneeType),
		"issue_assignee_id":   uuidToPtr(issue.AssigneeID),
		"issue_status":        issue.Status,
		"issue_revision":      created.IssueRevision,
	})

	// Authority is the submitting task's own: its originator, and the
	// autopilot delegation authority its lineage verifies. The supervisor
	// lends none of its own.
	originator := uuidToString(task.OriginatorUserID)
	delegationAuthority := h.autopilotDelegationAuthority(ctx, issue, "agent", supervisorID, task)
	var outcomes []CommentTriggerOutcome
	if req.WakeAgent {
		outcomes = h.triggerTasksForComment(ctx, issue, comment, nil, "agent", supervisorID, originator, delegationAuthority, nil)
	}
	writeJSON(w, http.StatusCreated, computeCallbackResponse{
		CommentID:       uuidToString(comment.ID),
		AuthorAgentID:   supervisorID,
		OwnerAgentName:  ownerName,
		TriggerOutcomes: outcomes,
	})
}

// computeCallbackMention renders the owning agent's mention with its real
// name. Brackets would end the link label early, so they are dropped.
func computeCallbackMention(name, agentID string) string {
	label := strings.NewReplacer("[", "", "]", "", "\n", " ").Replace(strings.TrimSpace(name))
	if label == "" {
		label = agentID
	}
	return "[@" + label + "](mention://agent/" + agentID + ")"
}

func (h *Handler) findComputeSupervisor(r *http.Request, workspaceID pgtype.UUID) (db.Agent, bool, error) {
	agents, err := h.Queries.ListAllAgents(r.Context(), workspaceID)
	if err != nil {
		return db.Agent{}, false, err
	}
	for _, a := range agents {
		if a.Name == ComputeSupervisorAgentName && !a.ArchivedAt.Valid {
			return a, true, nil
		}
	}
	return db.Agent{}, false, nil
}

// daemonOwnsTaskRuntime proves the caller is the daemon running the task's
// runtime, not merely a member of the same workspace.
func (h *Handler) daemonOwnsTaskRuntime(w http.ResponseWriter, r *http.Request, task db.AgentTaskQueue, claimedDaemonID string) bool {
	if !task.RuntimeID.Valid {
		writeError(w, http.StatusForbidden, "task has no runtime")
		return false
	}
	rt, err := h.Queries.GetAgentRuntime(r.Context(), task.RuntimeID)
	if err != nil {
		writeError(w, http.StatusForbidden, "task runtime not found")
		return false
	}
	if ctxDaemonID := middleware.DaemonIDFromContext(r.Context()); ctxDaemonID != "" {
		if !rt.DaemonID.Valid || rt.DaemonID.String != ctxDaemonID {
			writeError(w, http.StatusForbidden, "task does not belong to this daemon")
			return false
		}
		return true
	}
	if claimedDaemonID == "" || !rt.DaemonID.Valid || rt.DaemonID.String != claimedDaemonID {
		writeError(w, http.StatusForbidden, "task does not belong to this daemon")
		return false
	}
	if userID := requestUserID(r); userID == "" || !rt.OwnerID.Valid || uuidToString(rt.OwnerID) != userID {
		writeError(w, http.StatusForbidden, "caller does not own the task runtime")
		return false
	}
	return true
}

// computeNoticeRecipient resolves informational callback recipients using the
// original task's authority. Terminal continuations use the locked event path.
func (h *Handler) computeNoticeRecipient(ctx context.Context, issue db.Issue, task db.AgentTaskQueue) (db.Agent, bool) {
	if !task.ID.Valid || !task.OriginatorUserID.Valid || task.IssueID != issue.ID || issue.AssigneeType.String != "agent" || !issue.AssigneeID.Valid {
		return db.Agent{}, false
	}
	status := issuestatus.Effective(ctx, h.Queries, issue.WorkspaceID, issue.Status)
	if status == "done" || status == "cancelled" {
		return db.Agent{}, false
	}
	if _, err := h.Queries.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{UserID: task.OriginatorUserID, WorkspaceID: issue.WorkspaceID}); err != nil {
		return db.Agent{}, false
	}
	agent, err := h.Queries.GetAgent(ctx, issue.AssigneeID)
	return agent, err == nil && agent.WorkspaceID == issue.WorkspaceID && !agent.ArchivedAt.Valid &&
		h.canInvokeAgent(ctx, agent, "agent", uuidToString(task.AgentID), uuidToString(task.OriginatorUserID), uuidToString(issue.WorkspaceID))
}
