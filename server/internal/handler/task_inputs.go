package handler

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Mid-run comment delivery (NUC1-384).
//
// A comment routed to an agent that is already running on the issue used to
// wait in a queued follow-up run until the current run finished. Now the daemon
// polls these two endpoints while the run is live and appends each such
// comment to the agent's session as a user message; the agent sees it at its
// next step without losing its place.
//
// The queued follow-up is the source of truth for WHICH comments belong to the
// run: comment routing (assignee, mentions, thread parent, squads) already put
// them there. Delivery moves a comment into the running task's delivery
// receipt; once every comment the follow-up holds has been delivered, the
// follow-up is redundant and is cancelled. A comment the daemon cannot append
// (old daemon, backend without mid-run input, turn already ending) is simply
// never acknowledged and stays in the follow-up, which runs as before.

// pendingTaskInputIDs lists the comments waiting for a running task: those
// held by its agent's queued follow-up on the same issue, plus those planned
// onto the task itself after it was claimed, minus everything already
// delivered. Oldest first.
func (h *Handler) pendingTaskInputIDs(ctx context.Context, task db.AgentTaskQueue) ([]pgtype.UUID, error) {
	if task.Status != "running" || !task.IssueID.Valid {
		return nil, nil
	}
	rows, err := h.DB.Query(ctx, `
		WITH t AS (
			SELECT id, issue_id, agent_id, trigger_comment_id,
			       COALESCE(coalesced_comment_ids, '{}') AS planned,
			       COALESCE(delivered_comment_ids, '{}') AS delivered
			FROM agent_task_queue WHERE id = $1
		), q AS (
			SELECT q.trigger_comment_id, COALESCE(q.coalesced_comment_ids, '{}') AS coalesced
			FROM agent_task_queue q, t
			WHERE q.issue_id = t.issue_id AND q.agent_id = t.agent_id AND q.status = 'queued'
		), cand AS (
			SELECT unnest(t.planned) AS id FROM t
			UNION SELECT trigger_comment_id FROM q WHERE trigger_comment_id IS NOT NULL
			UNION SELECT unnest(coalesced) FROM q
		)
		SELECT c.id
		FROM cand JOIN comment c ON c.id = cand.id, t
		WHERE c.issue_id = t.issue_id
		  AND NOT (c.id = ANY(t.delivered))
		  AND c.id IS DISTINCT FROM t.trigger_comment_id
		ORDER BY c.created_at, c.id
	`, task.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []pgtype.UUID
	for rows.Next() {
		var id pgtype.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// ListTaskInputs returns the comments waiting to be appended to a running
// task's session.
func (h *Handler) ListTaskInputs(w http.ResponseWriter, r *http.Request) {
	task, workspaceID, ok := h.requireDaemonTaskAccessWithWorkspace(w, r, chi.URLParam(r, "taskId"))
	if !ok {
		return
	}
	ids, err := h.pendingTaskInputIDs(r.Context(), task)
	if err != nil {
		slog.Warn("task inputs: list failed", "task_id", uuidToString(task.ID), "error", err)
		writeError(w, http.StatusInternalServerError, "failed to list task inputs")
		return
	}
	inputs := h.buildCoalescedCommentData(r.Context(), parseUUID(workspaceID), ids)
	if inputs == nil {
		inputs = []CoalescedCommentData{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": task.Status, "inputs": inputs})
}

type TaskInputsAckRequest struct {
	CommentIDs []string `json:"comment_ids"`
}

// AckTaskInputs records comments the daemon appended to a running session:
// they join the task's delivery receipt (so completion reconciliation does not
// replay them), the follow-up run is cancelled once it holds nothing
// undelivered, and the agent marks each comment with a ✅ reaction.
func (h *Handler) AckTaskInputs(w http.ResponseWriter, r *http.Request) {
	task, workspaceID, ok := h.requireDaemonTaskAccessWithWorkspace(w, r, chi.URLParam(r, "taskId"))
	if !ok {
		return
	}
	var req TaskInputsAckRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	ctx := r.Context()
	pending, err := h.pendingTaskInputIDs(ctx, task)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list task inputs")
		return
	}
	// Only comments that are actually pending for this task can be acked.
	want := map[string]bool{}
	for _, id := range req.CommentIDs {
		want[id] = true
	}
	var acked []pgtype.UUID
	for _, id := range pending {
		if want[uuidToString(id)] {
			acked = append(acked, id)
		}
	}
	if len(acked) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"delivered": []string{}})
		return
	}

	tag, err := h.DB.Exec(ctx, `
		UPDATE agent_task_queue
		SET delivered_comment_ids = ARRAY(
			SELECT DISTINCT x FROM unnest(COALESCE(delivered_comment_ids, '{}') || $2::uuid[]) AS x
		)
		WHERE id = $1 AND status = 'running'
	`, task.ID, acked)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to record delivery")
		return
	}
	if tag.RowsAffected() == 0 {
		// The run ended between list and ack. The comments stay undelivered
		// and the follow-up still carries them.
		writeError(w, http.StatusConflict, "task is no longer running")
		return
	}

	resp := map[string]any{"delivered": uuidStringsOrEmpty(acked)}
	if superseded := h.cancelDeliveredFollowUp(ctx, task); superseded != "" {
		resp["superseded_task_id"] = superseded
	}
	for _, id := range acked {
		h.reactDelivered(ctx, parseUUID(workspaceID), task.IssueID, task.AgentID, id)
	}
	slog.Info("comments appended to running session", "task_id", uuidToString(task.ID), "count", len(acked))
	writeJSON(w, http.StatusOK, resp)
}

// cancelDeliveredFollowUp cancels the agent's queued follow-up on the issue
// when every comment it holds has now been delivered to the running task. A
// follow-up that still holds an undelivered comment is left to run.
func (h *Handler) cancelDeliveredFollowUp(ctx context.Context, task db.AgentTaskQueue) string {
	var followUp pgtype.UUID
	err := h.DB.QueryRow(ctx, `
		SELECT q.id
		FROM agent_task_queue q, agent_task_queue t
		WHERE t.id = $1
		  AND q.issue_id = t.issue_id AND q.agent_id = t.agent_id AND q.status = 'queued'
		  AND q.trigger_comment_id IS NOT NULL
		  AND q.trigger_comment_id = ANY(COALESCE(t.delivered_comment_ids, '{}'))
		  AND COALESCE(q.coalesced_comment_ids, '{}') <@ COALESCE(t.delivered_comment_ids, '{}')
		LIMIT 1
	`, task.ID).Scan(&followUp)
	if err != nil {
		return ""
	}
	if _, err := h.TaskService.CancelTask(ctx, followUp); err != nil {
		slog.Warn("task inputs: cancel delivered follow-up failed", "task_id", uuidToString(followUp), "error", err)
		return ""
	}
	return uuidToString(followUp)
}

// reactDelivered adds the agent's ✅ to a comment it has been handed. A
// reaction notifies nobody and triggers no agent. Best effort.
func (h *Handler) reactDelivered(ctx context.Context, workspaceID, issueID, agentID, commentID pgtype.UUID) {
	reaction, err := h.Queries.AddReaction(ctx, db.AddReactionParams{
		CommentID:   commentID,
		WorkspaceID: workspaceID,
		ActorType:   "agent",
		ActorID:     agentID,
		Emoji:       "✅",
	})
	if err != nil {
		slog.Warn("task inputs: delivery reaction failed", "comment_id", uuidToString(commentID), "error", err)
		return
	}
	if reaction.CommentRevision > 0 {
		h.publish(protocol.EventReactionAdded, uuidToString(workspaceID), "agent", uuidToString(agentID), map[string]any{
			"reaction":         addedReactionToResponse(reaction),
			"issue_id":         uuidToString(issueID),
			"comment_id":       uuidToString(commentID),
			"comment_revision": reaction.CommentRevision,
		})
	}
}
