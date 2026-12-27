package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Store the handoff with the terminal CAS. A callback retry cannot create a
// second request. Never forward worker prose or depend on a truncated reply.
func (s *TaskService) requestResearchReview(ctx context.Context, q *db.Queries, task db.AgentTaskQueue, reply db.NodeMessage) (*db.Comment, error) {
	if !reply.NodeID.Valid || !task.DelegatedFromTaskID.Valid || task.AutopilotRunID.Valid {
		return nil, nil
	}
	reviewer, err := q.GetResearchReviewer(ctx, db.GetResearchReviewerParams{
		WorkspaceID: reply.WorkspaceID, ProjectID: reply.ProjectID, NodeID: reply.NodeID,
		SourceTaskID: task.DelegatedFromTaskID, WorkerIssueID: task.IssueID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if reviewer.IssueID == task.IssueID {
		return nil, nil
	}
	content := fmt.Sprintf("A delegated Research run returned a result. "+
		"Review task %s with `multica issue runs %s --output json` and check node %s in project %s. "+
		"Check active work before continuing the approved plan. Preserve prior verdicts. "+
		"Report the next task ID, ongoing work, a blocker with its owner and resume condition, or a reason to stop.",
		task.ID.String(), task.IssueID.String(), reply.NodeID.String(), reply.ProjectID.String())
	worker, err := q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{WorkspaceID: reply.WorkspaceID, ID: task.IssueID})
	if err != nil {
		return nil, err
	}
	if s.ComputeContinuation != nil && s.ComputeContinuation(ctx, q, worker, task) {
		return nil, nil
	}
	recipient, err := q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{WorkspaceID: reply.WorkspaceID, ID: reviewer.IssueID})
	if err != nil {
		return nil, err
	}
	handoff, err := NoticeRecipientName(ctx, q, recipient)
	if err != nil {
		return nil, err
	}
	role, err := researchNoticeRole(ctx, q, recipient)
	if err != nil {
		return nil, err
	}
	row, created, err := RecordDecisionNotice(ctx, q, DecisionNotice{
		Issue: worker, Recipient: recipient, AgentID: reviewer.AgentID, Role: role, Kind: NoticeRunEnded,
		Key: "research-node-run:" + task.ID.String(), Lead: content, Handoff: handoff, PointersOnly: true,
		SourceTaskID: task.ID,
	})
	if err != nil || !created {
		return nil, err
	}
	c := row.Comment()
	err = q.RequestResearchReview(ctx, db.RequestResearchReviewParams{
		WorkspaceID: reply.WorkspaceID, ProjectID: reply.ProjectID, TaskID: task.ID, CommentID: c.ID,
	})
	return &c, err
}

// RequestResearchIssueReview records a status delivery on the current node's
// manager issue. The durable receipt uses the same delivery queue as run replies.
func (s *TaskService) RequestResearchIssueReview(ctx context.Context, issue db.Issue, revision int64, category, actorType, actorID string) (created, duplicate bool, err error) {
	state, kind := "is ready for review", NoticeReview
	switch category {
	case "done":
		state, kind = "was marked done", NoticeDone
	case "blocked":
		state, kind = "is blocked", NoticeBlocked
	}
	// A status transition and the terminal retry own the same receipt even
	// when comments have advanced the issue revision in between.
	if issue.StatusChangedAt.Valid {
		revision = issue.StatusChangedAt.Time.UnixNano()
	}
	return s.requestResearchDelivery(ctx, researchDelivery{
		issue: issue, actorType: actorType, actorID: actorID, state: state, kind: kind,
		marker:               fmt.Sprintf("<!-- research-issue-review:%s:%d -->", issue.ID, revision),
		skipIfDeliveredSince: issue.StatusChangedAt,
	})
}

// RequestResearchRunReview delivers the end of an agent run that left the
// issue without a delivery status (a comment-only answer, a run that stopped
// in progress) or that failed for good. A completed run whose status delivery
// already reached the same reviewer during the run is not repeated.
func (s *TaskService) RequestResearchRunReview(ctx context.Context, issue db.Issue, task db.AgentTaskQueue, outcome string) (created, duplicate bool, err error) {
	state, kind := fmt.Sprintf("had an agent run end without a delivery status (issue is `%s`)", issue.Status), NoticeRunEnded
	if outcome == "failed" {
		kind = NoticeRunFailed
		state = fmt.Sprintf("had an agent run fail (issue is `%s`)", issue.Status)
	}
	since := task.StartedAt
	if !since.Valid {
		since = task.CreatedAt
	}
	d := researchDelivery{
		issue: issue, actorType: "agent", actorID: task.AgentID.String(), state: state, kind: kind,
		marker: fmt.Sprintf("<!-- research-run-%s:%s -->", outcome, task.ID),
	}
	if outcome != "failed" {
		d.skipIfDeliveredSince = since
	}
	return s.requestResearchDelivery(ctx, d)
}

// RequestResearchEscalationReview hands an explicitly escalated decision to
// the next reviewer in the issue's hierarchy.
func (s *TaskService) RequestResearchEscalationReview(ctx context.Context, issue db.Issue, task db.AgentTaskQueue, noticeID pgtype.UUID, nextAction, humanReason string) (bool, bool, error) {
	return s.requestResearchDelivery(ctx, researchDelivery{
		issue: issue, actorType: "system", actorID: task.AgentID.String(), kind: NoticeBlocked,
		state:  fmt.Sprintf("needs an upper decision. Next action: %s. Human action: %s", noticeText(nextAction, 300), noticeText(humanReason, 300)),
		marker: fmt.Sprintf("<!-- research-escalation:%s -->", noticeID),
	})
}

type researchDelivery struct {
	issue              db.Issue
	actorType, actorID string
	state, marker      string
	kind               NoticeKind
	// skipIfDeliveredSince suppresses this delivery when a status delivery
	// for the same issue reached the same reviewer at or after this time.
	skipIfDeliveredSince pgtype.Timestamptz
}

// ResearchStatusDeliveryPatterns match the status deliveries of one issue.
func ResearchStatusDeliveryPatterns(issueID pgtype.UUID) []string {
	return []string{fmt.Sprintf("%%<!-- research-issue-review:%s:%%", issueID)}
}

func (s *TaskService) requestResearchDelivery(ctx context.Context, d researchDelivery) (created, duplicate bool, err error) {
	issue := d.issue
	var review, blocked *db.Comment
	err = s.runInTx(ctx, func(q *db.Queries) error {
		if _, err := q.LockWorkspaceForChatSessionCreate(ctx, issue.WorkspaceID); err != nil {
			return err
		}
		mode, err := q.LockProjectForTreeWrite(ctx, db.LockProjectForTreeWriteParams{WorkspaceID: issue.WorkspaceID, ID: issue.ProjectID})
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && mode != "research") {
			return nil
		}
		if err != nil {
			return err
		}
		reviewer, err := q.GetResearchIssueReviewer(ctx, db.GetResearchIssueReviewerParams{
			WorkspaceID: issue.WorkspaceID, ProjectID: issue.ProjectID, WorkerIssueID: issue.ID, WorkerStatus: issue.Status,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			slog.Warn("research delivery has no eligible reviewer", "issue_id", issue.ID, "marker", d.marker)
			if d.kind != NoticeReview && d.kind != NoticeBlocked {
				return nil
			}
			_, err := q.GetResearchNodeForIssue(ctx, db.GetResearchNodeForIssueParams{
				WorkspaceID: issue.WorkspaceID, ProjectID: issue.ProjectID, IssueID: issue.ID,
			})
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			blocked, err = recordResearchDeliveryProblem(ctx, q, issue, d.marker,
				"Review delivery blocked: no eligible upper reviewer. Assign or restore a node or project manager, then return the issue to review to retry the handoff. The review has not been received.")
			return err
		}
		if err != nil {
			return err
		}
		// One agent may own work on a child issue and manage a separate
		// node session. That work still needs a review receipt. When the
		// reviewer acts on somebody else's issue, suppress ordinary
		// self-notices. Explicit review or blocked transitions own a
		// receipt even when the reviewer is the actor.
		explicit := d.kind == NoticeReview || d.kind == NoticeBlocked
		sameReviewer := d.actorType == "agent" && d.actorID == reviewer.AgentID.String()
		if sameReviewer && d.actorID != issue.AssigneeID.String() && !explicit {
			return nil
		}
		duplicate, err = q.HasProjectManagerEvent(ctx, db.HasProjectManagerEventParams{
			WorkspaceID: issue.WorkspaceID, ManagerIssueID: reviewer.IssueID, DedupeMarker: d.marker,
		})
		if err != nil || duplicate {
			return err
		}
		if d.skipIfDeliveredSince.Valid {
			delivered, err := q.HasIssueDeliveryNoticeSince(ctx, db.HasIssueDeliveryNoticeSinceParams{
				WorkspaceID: issue.WorkspaceID, RecipientIssueID: reviewer.IssueID,
				Since: d.skipIfDeliveredSince, Patterns: ResearchStatusDeliveryPatterns(issue.ID),
			})
			if err != nil || delivered {
				return err
			}
		}
		fallback := ""
		if reviewer.IsProjectManager {
			diag, err := q.DiagnoseResearchIssueReviewer(ctx, db.DiagnoseResearchIssueReviewerParams{
				WorkspaceID: issue.WorkspaceID, ProjectID: issue.ProjectID, WorkerIssueID: issue.ID,
			})
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			if reason := ResearchFallbackReason(diag); reason != "" {
				fallback = fmt.Sprintf(" Delivered to the project manager because the node manager is ineligible: %s.", reason)
			}
		}
		lead := fmt.Sprintf("Research issue [#%d](mention://issue/%s) %s on node %s in project %s.%s "+
			"Review its evidence and check `multica issue runs %s --output json` and active work before continuing. "+
			"Only a node verdict settles the research question.",
			issue.Number, issue.ID, d.state, reviewer.NodeID, issue.ProjectID, fallback, issue.ID)
		recipient, err := q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{WorkspaceID: issue.WorkspaceID, ID: reviewer.IssueID})
		if err != nil {
			return err
		}
		handoff, err := NoticeRecipientName(ctx, q, recipient)
		if err != nil {
			return err
		}
		role := NoticeRoleNode
		if reviewer.IsProjectManager {
			role = NoticeRoleMain
		}
		row, recorded, err := RecordDecisionNotice(ctx, q, DecisionNotice{
			Issue: issue, Recipient: recipient, AgentID: reviewer.AgentID, Role: role, Kind: d.kind,
			Key: "research:" + d.marker, Lead: lead, Suffix: d.marker, Handoff: handoff, PointersOnly: reviewer.Binding != "direct",
		})
		if err != nil {
			return err
		}
		if !recorded {
			duplicate = true
			return nil
		}
		comment := row.Comment()
		review = &comment
		if err := q.CreateResearchIssueReview(ctx, db.CreateResearchIssueReviewParams{
			WorkspaceID: issue.WorkspaceID, ProjectID: issue.ProjectID, NodeID: reviewer.NodeID,
			WorkerIssueID: issue.ID, ReviewerIssueID: reviewer.IssueID, AgentID: reviewer.AgentID,
			InvokerID: reviewer.InvokerID, CommentID: comment.ID,
		}); err != nil {
			return err
		}
		if explicit && sameReviewer {
			// The reviewer may already be acting in its own issue session.
			// The planned input is durable and is replayed if the turn
			// exits without acknowledging it.
			_, err := q.RegisterPlannedCommentForActiveTask(ctx, db.RegisterPlannedCommentForActiveTaskParams{
				CommentID: comment.ID, IssueID: reviewer.IssueID, AgentID: reviewer.AgentID,
			})
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		return nil
	})
	if err == nil && review != nil {
		s.notifyResearchReviewer(ctx, db.AgentTaskQueue{}, review)
	}
	if err == nil && (review != nil || duplicate) && (d.kind == NoticeReview || d.kind == NoticeBlocked) {
		notice, lookupErr := s.Queries.GetDecisionNoticeByKey(ctx, db.GetDecisionNoticeByKeyParams{
			WorkspaceID: issue.WorkspaceID, DedupeKey: "research:" + d.marker,
		})
		if lookupErr == nil {
			if duplicate {
				if dispatchErr := s.dispatchResearchReviews(ctx, notice.RecipientIssueID); dispatchErr != nil {
					slog.Warn("retry research delivery", "issue_id", issue.ID, "error", dispatchErr)
				}
			}
			rows, readErr := s.Queries.ListDecisionNotices(ctx, db.ListDecisionNoticesParams{
				WorkspaceID: issue.WorkspaceID, NoticeID: notice.ID, LimitCount: 1,
			})
			if readErr != nil {
				err = readErr
			} else if len(rows) == 1 && !rows[0].AckTaskID.Valid && !rows[0].PendingTaskID.Valid && !notice.DecidedAt.Valid {
				err = s.runInTx(ctx, func(q *db.Queries) error {
					if _, lockErr := q.LockWorkspaceForChatSessionCreate(ctx, issue.WorkspaceID); lockErr != nil {
						return lockErr
					}
					if _, lockErr := q.LockProjectForTreeWrite(ctx, db.LockProjectForTreeWriteParams{WorkspaceID: issue.WorkspaceID, ID: issue.ProjectID}); lockErr != nil {
						return lockErr
					}
					var recordErr error
					blocked, recordErr = recordResearchDeliveryProblem(ctx, q, issue, d.marker,
						fmt.Sprintf("Review delivery pending: [reviewer issue](mention://issue/%s), notice %s. No receiving run is confirmed yet. The durable review queue will retry; check the reviewer's runtime and invocation permission if it remains pending.", notice.RecipientIssueID, notice.ID))
					return recordErr
				})
			}
		} else if !errors.Is(lookupErr, pgx.ErrNoRows) {
			err = lookupErr
		}
	}
	if err == nil && blocked != nil && s.Bus != nil {
		s.Bus.Publish(events.Event{Type: protocol.EventCommentCreated, WorkspaceID: blocked.WorkspaceID.String(),
			ActorType: "system", Payload: map[string]any{"comment": commentEventFields(*blocked)}})
	}
	return err == nil && review != nil, duplicate, err
}

// recordResearchDeliveryProblem makes an unreceived handoff visible on the
// source issue. The independent marker never claims that delivery succeeded.
func recordResearchDeliveryProblem(ctx context.Context, q *db.Queries, issue db.Issue, deliveryMarker, content string) (*db.Comment, error) {
	marker := "<!-- research-delivery-blocked:" + strings.TrimPrefix(deliveryMarker, "<!-- ")
	exists, err := q.HasProjectManagerEvent(ctx, db.HasProjectManagerEventParams{
		WorkspaceID: issue.WorkspaceID, ManagerIssueID: issue.ID, DedupeMarker: marker,
	})
	if err != nil || exists {
		return nil, err
	}
	row, err := q.CreateComment(ctx, db.CreateCommentParams{
		ID: dbid.NewV7(), WorkspaceID: issue.WorkspaceID, IssueID: issue.ID, AuthorType: "system",
		AuthorID: pgtype.UUID{Valid: true}, Type: "system", Content: content + "\n" + marker,
	})
	if err != nil {
		return nil, err
	}
	c := row.Comment()
	return &c, nil
}

// ResearchFallbackReason explains why the node-level reviewer was passed
// over. An empty result means the project manager is the intended reviewer:
// root-level work, or the root node's own issue.
func ResearchFallbackReason(d db.DiagnoseResearchIssueReviewerRow) string {
	if d.Binding == "" || d.Binding == "manager" {
		return ""
	}
	if d.Binding == "direct" {
		if !d.HasParentNode {
			return ""
		}
		switch d.ParentStatus {
		case "pending", "running", "proved", "refuted":
		default:
			return fmt.Sprintf("parent node is %s", d.ParentStatus)
		}
	}
	if !d.CandidateIssueID.Valid {
		if d.Binding == "root" {
			return ""
		}
		if d.Binding == "direct" {
			return "the parent node has no eligible linked issue"
		}
		return "node has no linked issue"
	}
	switch d.CandidateAssigneeType {
	case "agent":
	case "":
		return "node issue is unassigned"
	default:
		return fmt.Sprintf("node issue is assigned to a %s, not an agent", d.CandidateAssigneeType)
	}
	switch d.CandidateStatus {
	case "backlog", "cancelled":
		return fmt.Sprintf("node issue in %s", d.CandidateStatus)
	}
	switch {
	case !d.AgentFound:
		return "node manager agent not found"
	case d.AgentArchived:
		return "node manager agent is archived"
	case !d.AgentHasRuntime:
		return "node manager agent has no runtime"
	}
	return "node manager could not be resolved"
}

func (s *TaskService) notifyResearchReviewer(ctx context.Context, task db.AgentTaskQueue, review *db.Comment) {
	if review != nil && s.Bus != nil {
		s.Bus.Publish(events.Event{
			Type: protocol.EventCommentCreated, WorkspaceID: review.WorkspaceID.String(),
			ActorType: "system", Payload: map[string]any{"comment": commentEventFields(*review)},
		})
	}
	var targets []pgtype.UUID
	if task.IssueID.Valid {
		pending, err := s.Queries.HasPendingResearchReviews(ctx, task.IssueID)
		if err != nil {
			slog.Warn("check pending research reviews", "issue_id", task.IssueID, "error", err)
		}
		if pending {
			targets = append(targets, task.IssueID)
		}
	}
	if review != nil {
		targets = append(targets, review.IssueID)
	}
	for _, target := range targets {
		if err := s.dispatchResearchReviews(ctx, target); err != nil {
			slog.Warn("research review pending", "issue_id", target, "error", err)
		}
	}
}

// SweepResearchReviews repairs a lost post-commit wake, including after a
// server restart. There is no scan or backfill of historical run replies.
func (s *TaskService) SweepResearchReviews(ctx context.Context) error {
	return s.dispatchResearchReviews(ctx, pgtype.UUID{})
}

func (s *TaskService) dispatchResearchReviews(ctx context.Context, target pgtype.UUID) error {
	rows, err := s.Queries.PendingResearchReviews(ctx, target)
	if err != nil {
		return err
	}
	seen := make(map[pgtype.UUID]bool)
	var errs []error
	for _, r := range rows {
		if seen[r.IssueID] {
			continue
		}
		seen[r.IssueID] = true
		if err := s.dispatchReviewBatch(ctx, r); err != nil {
			errs = append(errs, fmt.Errorf("review issue %s: %w", r.IssueID.String(), err))
		}
	}
	return errors.Join(errs...)
}

func (s *TaskService) dispatchReviewBatch(ctx context.Context, r db.PendingResearchReviewsRow) error {
	issue, err := s.Queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{WorkspaceID: r.WorkspaceID, ID: r.IssueID})
	if err != nil {
		return err
	}
	if issue.AssigneeID != r.AgentID || issue.ProjectID != r.ProjectID {
		return nil
	}
	agent, err := s.Queries.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{WorkspaceID: r.WorkspaceID, ID: r.AgentID})
	if err != nil {
		return err
	}
	if agent.ArchivedAt.Valid || !agent.RuntimeID.Valid {
		return nil
	}
	// Prepare provider data outside the tree lock. Recheck ownership, membership
	// and invocation permission in the same transaction as queue insertion.
	params, err := s.prepareIssueTask(ctx, issue, agent, r.CommentID, nil, false, "", r.InvokerID, pgtype.UUID{})
	if err != nil {
		return err
	}
	var queued db.AgentTaskQueue
	err = s.runInTx(ctx, func(q *db.Queries) error {
		if _, err := q.LockWorkspaceForChatSessionCreate(ctx, r.WorkspaceID); err != nil {
			return err
		}
		if _, err := q.LockProjectForTreeWrite(ctx, db.LockProjectForTreeWriteParams{WorkspaceID: r.WorkspaceID, ID: r.ProjectID}); err != nil {
			return err
		}
		if _, err := q.LockPropositionLaunchTarget(ctx, db.LockPropositionLaunchTargetParams{
			WorkspaceID: r.WorkspaceID, ProjectID: r.ProjectID, IssueID: r.IssueID,
			AgentID: r.AgentID, RuntimeID: agent.RuntimeID, OwnerID: agent.OwnerID, InvokerID: r.InvokerID,
		}); err != nil {
			return err
		}
		pending, err := q.PendingResearchReviews(ctx, r.IssueID)
		if err != nil {
			return err
		}
		if len(pending) == 0 || pending[0] != r {
			return nil
		}
		ids := make([]pgtype.UUID, 0, len(pending))
		for _, item := range pending {
			if item.InvokerID == r.InvokerID {
				ids = append(ids, item.CommentID)
			}
		}
		merged, err := q.MergeQueuedResearchReviews(ctx, db.MergeQueuedResearchReviewsParams{
			IssueID: r.IssueID, AgentID: r.AgentID, InvokerID: r.InvokerID, Comments: ids,
		})
		if err != nil || merged != 0 {
			return err
		}
		params.CoalescedCommentIds = ids[1:]
		queued, err = q.CreateAgentTask(ctx, params)
		return err
	})
	if err == nil && queued.ID.Valid {
		s.NotifyIssueTaskQueued(ctx, queued)
	}
	return err
}

func researchNoticeRole(ctx context.Context, q *db.Queries, recipient db.Issue) (NoticeRole, error) {
	project, err := q.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{ID: recipient.ProjectID, WorkspaceID: recipient.WorkspaceID})
	if err != nil {
		return "", err
	}
	if project.ManagerIssueID == recipient.ID {
		return NoticeRoleMain, nil
	}
	return NoticeRoleNode, nil
}
