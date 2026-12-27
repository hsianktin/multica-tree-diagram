package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func (h *Handler) inTx(ctx context.Context, fn func(*db.Queries) error) error {
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := fn(h.Queries.WithTx(tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (h *Handler) memberName(ctx context.Context, userID pgtype.UUID) string {
	u, err := h.Queries.GetUser(ctx, userID)
	if err != nil {
		return ""
	}
	return u.Name
}

func (h *Handler) publishSystemNotice(row db.CreateCommentRow, on db.Issue) {
	resp := commentToResponse(row.Comment(), nil, nil)
	resp.IssueRevision = row.IssueRevision
	h.publish(protocol.EventCommentCreated, uuidToString(on.WorkspaceID), "system", "", map[string]any{
		"comment": resp, "issue_title": on.Title,
		"issue_assignee_type": textToPtr(on.AssigneeType), "issue_assignee_id": uuidToPtr(on.AssigneeID),
		"issue_status": on.Status, "issue_revision": row.IssueRevision,
	})
}

// postParentNotice records a notice on a parent issue and wakes its owner. A
// repeated key posts nothing, and queues a run only if the first wake was lost.
func (h *Handler) postParentNotice(ctx context.Context, parent db.Issue, n service.DecisionNotice) {
	n.Recipient, n.Role = parent, service.NoticeRoleNode
	n.AgentID, _ = h.parentWakeAgentID(ctx, parent)
	log := []any{"issue_id", uuidToString(n.Issue.ID), "parent_id", uuidToString(parent.ID), "kind", string(n.Kind)}
	handoff, err := service.NoticeRecipientName(ctx, h.Queries, parent)
	if err != nil {
		slog.Warn("parent notice: resolve handoff recipient failed", append(log, "error", err)...)
		return
	}
	n.Handoff = handoff
	var row db.CreateCommentRow
	created := false
	if err := h.inTx(ctx, func(q *db.Queries) error {
		var err error
		row, created, err = service.RecordDecisionNotice(ctx, q, n)
		return err
	}); err != nil {
		slog.Warn("parent notice: record failed", append(log, "error", err)...)
		return
	}
	commentID := row.ID
	if created {
		h.publishSystemNotice(row, parent)
	} else {
		notice, err := h.Queries.GetDecisionNoticeByKey(ctx, db.GetDecisionNoticeByKeyParams{WorkspaceID: parent.WorkspaceID, DedupeKey: n.Key})
		if err != nil {
			slog.Warn("parent notice: load recorded notice failed", append(log, "error", err)...)
			return
		}
		if lost, err := h.noticeWakeLost(ctx, notice); err != nil || !lost {
			return
		}
		commentID = notice.CommentID
	}
	h.dispatchParentAssigneeTrigger(ctx, parent, commentID)
}

// addNoticeToActiveTurn puts a notice into the agent's queued turn, or plans it
// as a follow-up to the turn already claimed. False means there is no turn.
func (h *Handler) addNoticeToActiveTurn(ctx context.Context, issueID, agentID, commentID pgtype.UUID, headSHA pgtype.Text) (bool, error) {
	_, err := h.Queries.MergeSystemNoticeIntoQueuedIssueTask(ctx, db.MergeSystemNoticeIntoQueuedIssueTaskParams{
		CommentID: commentID, IssueID: issueID, AgentID: agentID, HeadSha: headSHA,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		_, err = h.Queries.RegisterPlannedCommentForActiveTask(ctx, db.RegisterPlannedCommentForActiveTaskParams{
			CommentID: commentID, IssueID: issueID, AgentID: agentID, HeadSha: headSHA,
		})
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (h *Handler) decisionNoticeRow(ctx context.Context, ws, id pgtype.UUID) (db.ListDecisionNoticesRow, error) {
	rows, err := h.Queries.ListDecisionNotices(ctx, db.ListDecisionNoticesParams{WorkspaceID: ws, NoticeID: id, LimitCount: 1})
	if err != nil {
		return db.ListDecisionNoticesRow{}, err
	}
	if len(rows) == 0 {
		return db.ListDecisionNoticesRow{}, pgx.ErrNoRows
	}
	return rows[0], nil
}

// noticeWakeLost reports a notice that no run received and no run will.
func (h *Handler) noticeWakeLost(ctx context.Context, n db.DecisionNotice) (bool, error) {
	row, err := h.decisionNoticeRow(ctx, n.WorkspaceID, n.ID)
	if err != nil {
		return false, err
	}
	return n.CommentID.Valid && n.RecipientAgentID.Valid && !n.DecidedAt.Valid && !row.AckTaskID.Valid && !row.PendingTaskID.Valid, nil
}

// DecisionNoticeResponse is the audit record of one notice: what was delivered,
// which run received it, what was decided and which run it restarted.
type DecisionNoticeResponse struct {
	ID               string  `json:"id"`
	IssueID          string  `json:"issue_id"`
	RecipientIssueID string  `json:"recipient_issue_id"`
	RecipientAgentID *string `json:"recipient_agent_id"`
	RecipientRole    string  `json:"recipient_role"`
	Kind             string  `json:"kind"`
	State            string  `json:"state"`
	Overdue          bool    `json:"overdue"`
	CommentID        *string `json:"comment_id"`
	ThreadRootID     *string `json:"thread_root_id"`
	DeliveredAt      string  `json:"delivered_at"`

	AckTaskID     *string `json:"ack_task_id"`
	AckedAt       *string `json:"acked_at"`
	PendingTaskID *string `json:"pending_task_id"`

	Decision      *string `json:"decision"`
	Rationale     *string `json:"rationale"`
	NextAction    *string `json:"next_action"`
	NextOwnerType *string `json:"next_owner_type"`
	NextOwnerID   *string `json:"next_owner_id"`
	RecoverBy     *string `json:"recover_by"`
	HumanReason   *string `json:"human_reason"`
	DecidedByType *string `json:"decided_by_type"`
	DecidedByID   *string `json:"decided_by_id"`
	DecidedAt     *string `json:"decided_at"`

	ReactivationTaskID *string `json:"reactivation_task_id"`
	ReactivationStatus *string `json:"reactivation_status"`
	ReactivatedAt      *string `json:"reactivated_at"`
}

func decisionNeedsRun(n db.DecisionNotice) bool {
	return (n.Decision.String == service.DecisionRequestChanges || n.Decision.String == service.DecisionReassign) && n.NextOwnerType.String != "member"
}

func decisionNoticeState(row db.ListDecisionNoticesRow) string {
	n := row.DecisionNotice
	switch {
	case n.DecidedAt.Valid && decisionNeedsRun(n) && !n.ReactivationTaskID.Valid:
		return "awaiting_run"
	case n.DecidedAt.Valid && n.ReactivationTaskID.Valid:
		return "reactivated"
	case n.DecidedAt.Valid:
		return "decided"
	case row.AckTaskID.Valid:
		return "acknowledged"
	case row.PendingTaskID.Valid:
		return "queued"
	}
	return "unacknowledged"
}

func decisionNoticeToResponse(row db.ListDecisionNoticesRow, now time.Time) DecisionNoticeResponse {
	n := row.DecisionNotice
	state := decisionNoticeState(row)
	out := DecisionNoticeResponse{
		ID: uuidToString(n.ID), IssueID: uuidToString(n.IssueID), RecipientIssueID: uuidToString(n.RecipientIssueID),
		RecipientAgentID: uuidToPtr(n.RecipientAgentID), RecipientRole: n.RecipientRole, Kind: n.Kind, State: state,
		// A deadline matters until the work it covers has restarted.
		Overdue:   n.RecoverBy.Valid && state != "reactivated" && now.After(n.RecoverBy.Time),
		CommentID: uuidToPtr(n.CommentID), ThreadRootID: uuidToPtr(n.ThreadRootID), DeliveredAt: timestampToString(n.CreatedAt),
		AckTaskID: uuidToPtr(row.AckTaskID), AckedAt: timestampToPtr(row.AckedAt), PendingTaskID: uuidToPtr(row.PendingTaskID),
		Decision: textToPtr(n.Decision), Rationale: textToPtr(n.Rationale), NextAction: textToPtr(n.NextAction),
		NextOwnerType: textToPtr(n.NextOwnerType), NextOwnerID: uuidToPtr(n.NextOwnerID),
		RecoverBy: timestampToPtr(n.RecoverBy), HumanReason: textToPtr(n.HumanReason),
		DecidedByType: textToPtr(n.DecidedByType), DecidedByID: uuidToPtr(n.DecidedByID), DecidedAt: timestampToPtr(n.DecidedAt),
		ReactivationTaskID: uuidToPtr(n.ReactivationTaskID), ReactivatedAt: timestampToPtr(n.ReactivatedAt),
	}
	if n.ReactivationTaskID.Valid {
		status := row.ReactivationStatus
		out.ReactivationStatus = &status
	}
	return out
}

// ListIssueNotices returns the audit trail of notices about an issue and of
// notices delivered to it, newest first.
func (h *Handler) ListIssueNotices(w http.ResponseWriter, r *http.Request) {
	issue, ok := h.loadIssueForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	rows, err := h.Queries.ListDecisionNotices(r.Context(), db.ListDecisionNoticesParams{
		WorkspaceID: issue.WorkspaceID, IssueID: issue.ID, LimitCount: 100,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list notices")
		return
	}
	now := time.Now()
	out := make([]DecisionNoticeResponse, len(rows))
	for i, row := range rows {
		out[i] = decisionNoticeToResponse(row, now)
	}
	writeJSON(w, http.StatusOK, map[string]any{"notices": out})
}

// loadNoticeForActor resolves a notice and checks that the caller may act on
// it: any workspace member, or the agent the notice was delivered to.
func (h *Handler) loadNoticeForActor(w http.ResponseWriter, r *http.Request) (n db.DecisionNotice, subject db.Issue, actorType, actorID string, ok bool) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return n, subject, "", "", false
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "noticeId"), "notice id")
	if !ok {
		return n, subject, "", "", false
	}
	workspaceID := h.resolveWorkspaceID(r)
	ws, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace_id")
	if !ok {
		return n, subject, "", "", false
	}
	n, err := h.Queries.GetDecisionNotice(r.Context(), db.GetDecisionNoticeParams{ID: id, WorkspaceID: ws})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "notice not found")
		return n, subject, "", "", false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load notice")
		return n, subject, "", "", false
	}
	if subject, ok = h.loadIssueForUser(w, r, uuidToString(n.IssueID)); !ok {
		return n, subject, "", "", false
	}
	actorType, actorID = h.resolveActor(r, userID, workspaceID)
	if actorType == "agent" && actorID != uuidToString(n.RecipientAgentID) {
		writeError(w, http.StatusForbidden, "only the notice's recipient or a workspace member can act on it")
		return n, subject, "", "", false
	}
	return n, subject, actorType, actorID, true
}

type DecideNoticeRequest struct {
	Decision      string  `json:"decision"`
	Rationale     string  `json:"rationale"`
	NextAction    string  `json:"next_action"`
	NextOwnerType *string `json:"next_owner_type"`
	NextOwnerID   *string `json:"next_owner_id"`
	RecoverBy     *string `json:"recover_by"`
	HumanReason   string  `json:"human_reason"`
}

// DecideNoticeResponse tells the caller what is left to carry out. The decision
// itself changes no issue: the comment or assignment goes through the ordinary
// endpoints, with their permission checks and run deduplication.
type DecideNoticeResponse struct {
	Notice   DecisionNoticeResponse `json:"notice"`
	Replayed bool                   `json:"replayed"`
	// ActionMarker ends the comment that carries this decision, and
	// ActionCommentID is that comment once it exists.
	ActionMarker    string  `json:"action_marker"`
	ActionCommentID *string `json:"action_comment_id"`
	// ReplyToCommentID continues the subject issue's existing thread.
	ReplyToCommentID *string `json:"reply_to_comment_id"`
	OwnerName        string  `json:"owner_name"`
	OwnerAssigned    bool    `json:"owner_assigned"`
}

func decisionActionMarker(noticeID pgtype.UUID) string {
	return fmt.Sprintf("<!-- notice-decision:%s -->", uuidToString(noticeID))
}

// DecideNotice records the one decision a notice takes. Repeating the same
// decision returns the recorded one; a different decision is a conflict.
func (h *Handler) DecideNotice(w http.ResponseWriter, r *http.Request) {
	n, subject, actorType, actorID, ok := h.loadNoticeForActor(w, r)
	if !ok {
		return
	}
	if n.RecipientRole == string(service.NoticeRoleWorker) {
		writeError(w, http.StatusConflict, "an assignment notice takes no decision; report on the issue instead")
		return
	}
	var req DecideNoticeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	ctx := r.Context()
	arg, ownerName, ok := h.validateNoticeDecision(w, ctx, req, n, subject)
	if !ok {
		return
	}
	arg.DecidedByType = pgtype.Text{String: actorType, Valid: true}
	arg.DecidedByID = parseUUID(actorID)

	replayed, conflict := false, ""
	err := h.inTx(ctx, func(q *db.Queries) error {
		current, err := q.LockDecisionNotice(ctx, db.LockDecisionNoticeParams{ID: n.ID, WorkspaceID: n.WorkspaceID})
		if err != nil {
			return err
		}
		if current.DecidedAt.Valid {
			replayed = true
			if current.Decision != arg.Decision || current.NextOwnerType != arg.NextOwnerType || current.NextOwnerID != arg.NextOwnerID {
				conflict = current.Decision.String
			}
			return nil
		}
		_, err = q.DecideDecisionNotice(ctx, arg)
		return err
	})
	if err != nil {
		slog.Error("record notice decision", "notice_id", uuidToString(n.ID), "error", err)
		writeError(w, http.StatusInternalServerError, "failed to record decision")
		return
	}
	if conflict != "" {
		writeError(w, http.StatusConflict, fmt.Sprintf("this notice was already decided as %s with a different decision or owner", conflict))
		return
	}

	row, err := h.decisionNoticeRow(ctx, n.WorkspaceID, n.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load recorded decision")
		return
	}
	resp := DecideNoticeResponse{
		Notice: decisionNoticeToResponse(row, time.Now()), Replayed: replayed, ActionMarker: decisionActionMarker(n.ID), OwnerName: ownerName,
		OwnerAssigned: subject.AssigneeType == arg.NextOwnerType && subject.AssigneeID == arg.NextOwnerID,
	}
	action, err := h.Queries.FindDecisionActionComment(ctx, db.FindDecisionActionCommentParams{
		WorkspaceID: n.WorkspaceID, IssueID: n.IssueID, Marker: resp.ActionMarker,
	})
	if err == nil {
		resp.ActionCommentID = uuidToPtr(action)
	} else if !errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, "failed to look up the decision comment")
		return
	}
	evidence, err := h.Queries.GetNoticeEvidenceComment(ctx, db.GetNoticeEvidenceCommentParams{WorkspaceID: n.WorkspaceID, IssueID: n.IssueID})
	if err == nil {
		resp.ReplyToCommentID = uuidToPtr(evidence.ThreadID)
	} else if !errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, "failed to look up the issue thread")
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) validateNoticeDecision(w http.ResponseWriter, ctx context.Context, req DecideNoticeRequest, n db.DecisionNotice, subject db.Issue) (arg db.DecideDecisionNoticeParams, ownerName string, ok bool) {
	reject := func(msg string) (db.DecideDecisionNoticeParams, string, bool) {
		writeError(w, http.StatusBadRequest, msg)
		return db.DecideDecisionNoticeParams{}, "", false
	}
	rationale, next, human := strings.TrimSpace(req.Rationale), strings.TrimSpace(req.NextAction), strings.TrimSpace(req.HumanReason)
	if rationale == "" || next == "" {
		return reject("rationale and next_action are required")
	}
	var recoverBy pgtype.Timestamptz
	if req.RecoverBy != nil && *req.RecoverBy != "" {
		at, err := time.Parse(time.RFC3339, *req.RecoverBy)
		if err != nil {
			return reject("recover_by must be an RFC3339 time")
		}
		recoverBy = pgtype.Timestamptz{Time: at, Valid: true}
	}

	var ownerType pgtype.Text
	var ownerID pgtype.UUID
	if req.NextOwnerType != nil && req.NextOwnerID != nil && *req.NextOwnerType != "" {
		id, ok := parseUUIDOrBadRequest(w, *req.NextOwnerID, "next_owner_id")
		if !ok {
			return arg, "", false
		}
		ownerType, ownerID = pgtype.Text{String: *req.NextOwnerType, Valid: true}, id
	}

	switch req.Decision {
	case service.DecisionAccept, service.DecisionStop:
	case service.DecisionRequestChanges:
		if !ownerType.Valid {
			ownerType, ownerID = subject.AssigneeType, subject.AssigneeID
		}
		if !ownerType.Valid {
			return reject("the issue has no owner; name one with next_owner_type and next_owner_id, or reassign it")
		}
	case service.DecisionReassign:
		if !ownerType.Valid {
			return reject("reassign needs next_owner_type and next_owner_id")
		}
	case service.DecisionEscalate:
		if human == "" || !recoverBy.Valid {
			return reject("escalate needs human_reason (why no agent can act) and recover_by")
		}
		if target := service.EscalationContact(); target != "" {
			contact, err := h.Queries.GetEscalationContact(ctx, db.GetEscalationContactParams{WorkspaceID: n.WorkspaceID, Contact: target})
			if errors.Is(err, pgx.ErrNoRows) {
				writeError(w, http.StatusUnprocessableEntity, "configured escalation contact is not a member of this workspace")
				return arg, "", false
			}
			if err != nil {
				writeError(w, http.StatusInternalServerError, "failed to resolve the escalation contact")
				return arg, "", false
			}
			ownerID = contact.ID
		} else {
			ownerID = h.TaskService.OriginatorForIssueTask(ctx, subject, pgtype.UUID{})
			if !ownerID.Valid {
				writeError(w, http.StatusUnprocessableEntity, "no issue originator available; set MULTICA_ESCALATION_CONTACT")
				return arg, "", false
			}
		}
		// noticeOwnerName below also checks current membership for the originator.
		ownerType = pgtype.Text{String: "member", Valid: true}
	default:
		return reject("decision must be accept, request_changes, reassign, escalate or stop")
	}

	if ownerType.Valid {
		var known bool
		ownerName, known = h.noticeOwnerName(ctx, n.WorkspaceID, ownerType.String, ownerID)
		if !known {
			return reject("the next owner is not an agent, squad or member of this workspace")
		}
	}
	return db.DecideDecisionNoticeParams{
		ID: n.ID, WorkspaceID: n.WorkspaceID, Decision: pgtype.Text{String: req.Decision, Valid: true},
		Rationale: pgtype.Text{String: rationale, Valid: true}, NextAction: pgtype.Text{String: next, Valid: true},
		NextOwnerType: ownerType, NextOwnerID: ownerID, RecoverBy: recoverBy,
		HumanReason: pgtype.Text{String: human, Valid: human != ""},
	}, ownerName, true
}

func (h *Handler) noticeOwnerName(ctx context.Context, ws pgtype.UUID, ownerType string, id pgtype.UUID) (string, bool) {
	if ownerType == "member" {
		if _, err := h.Queries.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{UserID: id, WorkspaceID: ws}); err != nil {
			return "", false
		}
		return sanitizeMentionLabel(h.memberName(ctx, id)), true
	}
	return h.resolveAssigneeMentionLabel(ctx, ws, ownerType, id)
}

// VerifyNoticeReactivation looks for the run a decision restarted and records
// it. No run is an ordinary answer: the notice then stays awaiting_run.
func (h *Handler) VerifyNoticeReactivation(w http.ResponseWriter, r *http.Request) {
	n, _, _, _, ok := h.loadNoticeForActor(w, r)
	if !ok {
		return
	}
	if !n.DecidedAt.Valid {
		writeError(w, http.StatusConflict, "record a decision first")
		return
	}
	ctx := r.Context()
	if decisionNeedsRun(n) && !n.ReactivationTaskID.Valid {
		agentID := n.NextOwnerID
		if n.NextOwnerType.String == "squad" {
			squad, err := h.Queries.GetSquadInWorkspace(ctx, db.GetSquadInWorkspaceParams{ID: n.NextOwnerID, WorkspaceID: n.WorkspaceID})
			if err != nil {
				writeError(w, http.StatusConflict, "the squad that owns the next action no longer exists")
				return
			}
			agentID = squad.LeaderID
		}
		action, err := h.Queries.FindDecisionActionComment(ctx, db.FindDecisionActionCommentParams{
			WorkspaceID: n.WorkspaceID, IssueID: n.IssueID, Marker: decisionActionMarker(n.ID),
		})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusInternalServerError, "failed to look up the decision comment")
			return
		}
		run, err := h.Queries.FindDecisionSuccessorRun(ctx, db.FindDecisionSuccessorRunParams{
			IssueID: n.IssueID, AgentID: agentID, DecidedAt: n.DecidedAt, ActionCommentID: action,
			Reassigned: n.Decision.String == service.DecisionReassign,
		})
		if err == nil {
			_, err = h.Queries.RecordDecisionReactivation(ctx, db.RecordDecisionReactivationParams{ID: n.ID, WorkspaceID: n.WorkspaceID, TaskID: run.ID})
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusInternalServerError, "failed to verify the successor run")
			return
		}
	}
	h.writeNotice(w, r, n)
}

// errNoticeRecipientChanged means the notice no longer has the reader it was
// written for.
var errNoticeRecipientChanged = errors.New("the recipient issue has a new owner")

// redeliverLostNotice wakes the recipient of a notice that no run received.
// It does nothing while a run still holds the notice.
func (h *Handler) redeliverLostNotice(ctx context.Context, n db.DecisionNotice) error {
	lost, err := h.noticeWakeLost(ctx, n)
	if err != nil || !lost {
		return err
	}
	target, err := h.Queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: n.RecipientIssueID, WorkspaceID: n.WorkspaceID})
	if errors.Is(err, pgx.ErrNoRows) {
		return errNoticeRecipientChanged
	}
	if err != nil {
		return err
	}
	project, err := h.getProjectForManagerIssue(ctx, target)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err == nil && n.RecipientRole == string(service.NoticeRoleMain) && project.ManagerAgentID == n.RecipientAgentID {
		_, err = h.wakeManagerWithNotice(ctx, project, target, n.CommentID)
		return err
	}
	if agentID, ok := h.parentWakeAgentID(ctx, target); !ok || agentID != n.RecipientAgentID {
		return errNoticeRecipientChanged
	}
	h.dispatchParentAssigneeTrigger(ctx, target, n.CommentID)
	return nil
}

// RedeliverUnreadNotices starts a follow-up for notices that joined a run while
// it was working and that it ended without reading. Comment reconciliation
// covers only comments people and agents wrote.
func (h *Handler) RedeliverUnreadNotices(ctx context.Context, taskID string) error {
	id, err := util.ParseUUID(taskID)
	if err != nil {
		return err
	}
	notices, err := h.Queries.ListUnreadNoticesOfRun(ctx, id)
	if err != nil {
		return err
	}
	var failed error
	for _, n := range notices {
		if err := h.redeliverLostNotice(ctx, n); err != nil && !errors.Is(err, errNoticeRecipientChanged) {
			failed = errors.Join(failed, err)
		}
	}
	return failed
}

// RedeliverNotice wakes the recipient again when no run received the notice.
// It reuses the recorded comment, and does nothing for a delivered notice.
func (h *Handler) RedeliverNotice(w http.ResponseWriter, r *http.Request) {
	n, _, _, _, ok := h.loadNoticeForActor(w, r)
	if !ok {
		return
	}
	switch err := h.redeliverLostNotice(r.Context(), n); {
	case errors.Is(err, errNoticeRecipientChanged):
		writeError(w, http.StatusConflict, err.Error())
	case err != nil:
		writeError(w, http.StatusInternalServerError, "failed to wake the recipient")
	default:
		h.writeNotice(w, r, n)
	}
}

func (h *Handler) writeNotice(w http.ResponseWriter, r *http.Request, n db.DecisionNotice) {
	row, err := h.decisionNoticeRow(r.Context(), n.WorkspaceID, n.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load notice")
		return
	}
	writeJSON(w, http.StatusOK, decisionNoticeToResponse(row, time.Now()))
}
