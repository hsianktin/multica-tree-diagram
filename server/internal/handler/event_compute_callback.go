package handler

import (
	"net/http"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// A terminal callback and a subscription share one origin-conversation wake
// receipt. Keep the supervisor's normal comment even when the explicit
// subscription already queued a continuation. Daemon retries reuse its ID.
func (h *Handler) postTerminalComputeCallback(w http.ResponseWriter, r *http.Request, task db.AgentTaskQueue, issue db.Issue, supervisor db.Agent, ownerName string, req computeCallbackRequest) {
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, 500, "cannot persist terminal callback")
		return
	}
	defer tx.Rollback(ctx)
	if err = lockEvents(ctx, tx); err != nil {
		writeError(w, 500, "cannot lock terminal callback")
		return
	}
	if _, err = tx.Exec(ctx, "INSERT INTO compute_event (workspace_id,job_id,owner_task_id,status) VALUES ($1,$2,$3,$4) ON CONFLICT (workspace_id,job_id) DO NOTHING", issue.WorkspaceID, req.JobID, task.ID, req.TerminalState); err != nil {
		writeError(w, 500, "cannot persist terminal event")
		return
	}
	var ownerID, commentID, wakeID pgtype.UUID
	var status string
	if err = tx.QueryRow(ctx, "SELECT owner_task_id,status,callback_comment_id,wake_task_id FROM compute_event WHERE workspace_id=$1 AND job_id=$2 FOR UPDATE", issue.WorkspaceID, req.JobID).Scan(&ownerID, &status, &commentID, &wakeID); err != nil {
		writeError(w, 500, "cannot load terminal event")
		return
	}
	if ownerID != task.ID || status != req.TerminalState {
		writeError(w, http.StatusConflict, "compute terminal event does not match")
		return
	}
	q := h.Queries.WithTx(tx)
	var created db.CreateCommentRow
	if !commentID.Valid {
		content := req.Content
		if req.WakeAgent {
			if task.OriginatorUserID.Valid {
				content += "\n\nContinuation will be evaluated against the issue's current authorized assignee."
			} else {
				content += "\n\nContinuation unavailable: original task lacks an authenticated originator."
			}
		}
		created, err = q.CreateComment(ctx, db.CreateCommentParams{ID: dbid.NewV7(), IssueID: issue.ID, WorkspaceID: issue.WorkspaceID, AuthorType: "agent", AuthorID: supervisor.ID, Content: content, Type: "comment", SourceTaskID: task.ID, ComputeCallback: req.WakeAgent})
		if err != nil {
			writeError(w, 500, "cannot persist callback comment")
			return
		}
		commentID = created.ID
		if _, err = tx.Exec(ctx, "UPDATE compute_event SET callback_comment_id=$3 WHERE workspace_id=$1 AND job_id=$2", issue.WorkspaceID, req.JobID, commentID); err != nil {
			writeError(w, 500, "cannot link callback comment")
			return
		}
		if req.WakeAgent && task.OriginatorUserID.Valid {
			// Use an independent durable default wake intent, even when an
			// agent cancels its explicit subscription or requests a different
			// terminal outcome. Both intents resolve to the same queue row.
			s := eventSubscription{ID: dbid.NewV7(), WorkspaceID: issue.WorkspaceID, CreatorUserID: task.OriginatorUserID, AgentID: task.AgentID, IssueID: issue.ID, SourceTaskID: task.ID, Condition: eventCondition{Kind: "compute.finished", JobID: req.JobID, ExpectedOwnerTaskID: uuidToString(task.ID)}, ResourceKey: "job:" + uuidToString(issue.WorkspaceID) + ":" + req.JobID}
			if _, err = insertEvent(ctx, tx, s); err != nil {
				writeError(w, 500, "cannot persist callback wake")
				return
			}
		}
	}
	if tx.Commit(ctx) != nil {
		writeError(w, 500, "cannot commit terminal callback")
		return
	}
	if created.ID.Valid {
		resp := commentToResponse(created.Comment(), nil, nil)
		resp.IssueRevision = created.IssueRevision
		h.publish(protocol.EventCommentCreated, uuidToString(issue.WorkspaceID), "agent", uuidToString(supervisor.ID), map[string]any{"comment": resp, "issue_title": issue.Title, "issue_revision": created.IssueRevision})
	}
	out := computeCallbackResponse{CommentID: uuidToString(commentID), AuthorAgentID: uuidToString(supervisor.ID), OwnerAgentName: ownerName}
	if req.WakeAgent && task.OriginatorUserID.Valid {
		outcome := CommentTriggerOutcome{TargetType: "agent", TargetID: uuidToString(issue.AssigneeID), Status: DispatchDeferred, ReasonCode: ReasonDeferred}
		if wakeID.Valid {
			outcome.Status, outcome.ReasonCode = DispatchCoalesced, ReasonCoalesced
		}
		out.TriggerOutcomes = []CommentTriggerOutcome{outcome}
	}
	writeJSON(w, http.StatusCreated, out)
}
