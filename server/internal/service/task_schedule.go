package service

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/attribution"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// ScheduleIssueTask persists a one-shot run. The ordinary due-task promotion
// handles wakeup and runtime health; scheduling never starts a process early.
func (s *TaskService) ScheduleIssueTask(ctx context.Context, issue db.Issue, agentID, actorUserID pgtype.UUID, at time.Time, canInvoke func(db.Agent) bool) (db.AgentTaskQueue, error) {
	return s.scheduleIssueInput(ctx, issue, agentID, actorUserID, at, canInvoke, "")
}

// Caller resolves explicit description targets through the normal invoke gate.
func (s *TaskService) ScheduleDescriptionInput(ctx context.Context, issue db.Issue, agentID, actorUserID pgtype.UUID, at time.Time, summary string) (db.AgentTaskQueue, error) {
	return s.scheduleIssueInput(ctx, issue, agentID, actorUserID, at, nil, summary)
}

func (s *TaskService) scheduleIssueInput(ctx context.Context, issue db.Issue, agentID, actorUserID pgtype.UUID, at time.Time, canInvoke func(db.Agent) bool, summary string) (db.AgentTaskQueue, error) {
	if !at.After(time.Now()) {
		return db.AgentTaskQueue{}, fmt.Errorf("run_at must be in the future")
	}
	agent, err := s.Queries.GetAgent(ctx, agentID)
	if err != nil {
		return db.AgentTaskQueue{}, fmt.Errorf("load agent: %w", err)
	}
	if agent.WorkspaceID != issue.WorkspaceID || (canInvoke != nil && !canInvoke(agent)) {
		return db.AgentTaskQueue{}, ErrRerunInvokeNotAllowed
	}
	if agent.ArchivedAt.Valid || !agent.RuntimeID.Valid {
		return db.AgentTaskQueue{}, fmt.Errorf("agent must be active and have a runtime")
	}
	attr := s.attributionForIssueTask(ctx, issue, pgtype.UUID{}, attribution.SourceDelegation, actorUserID)
	attr, err = s.applyAttributionFallback(ctx, attr, agent)
	if err != nil {
		return db.AgentTaskQueue{}, err
	}
	source, delegated, evidence, evidenceRef := attributionCreateParams(attr)
	task, err := s.Queries.CreateDeferredAgentTask(ctx, db.CreateDeferredAgentTaskParams{
		ID: dbid.NewV7(), PAgentID: agent.ID, PRuntimeID: agent.RuntimeID, PIssueID: issue.ID,
		AgentID: agent.ID, RuntimeID: agent.RuntimeID, IssueID: issue.ID,
		TriggerSummary: pgtype.Text{String: summary, Valid: summary != ""},
		Priority:       priorityToInt(issue.Priority), FireAt: pgtype.Timestamptz{Time: at.UTC(), Valid: true},
		OriginatorUserID: attr.UserID, AccountableUserID: attr.AccountableUserID,
		OriginatorSource: source, DelegatedFromTaskID: delegated, TriggerEvidenceKind: evidence, TriggerEvidenceRefID: evidenceRef,
	})
	if err != nil {
		return db.AgentTaskQueue{}, err
	}
	s.broadcastTaskEvent(ctx, protocol.EventTaskScheduled, task)
	return task, nil

}

// ScheduleCommentInput bypasses pending-task coalescing: a delayed comment must
// not be delivered to an active run before its deadline. The issue lock makes
// completion reconciliation idempotent for the same comment revision/agent.
func (s *TaskService) ScheduleCommentInput(ctx context.Context, issue db.Issue, agent db.Agent, commentID pgtype.UUID, at time.Time, squadID pgtype.UUID) (db.AgentTaskQueue, error) {
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return db.AgentTaskQueue{}, err
	}
	defer tx.Rollback(ctx)
	q := s.Queries.WithTx(tx)
	if _, err = q.LockIssueForDescriptionUpdate(ctx, db.LockIssueForDescriptionUpdateParams{ID: issue.ID, WorkspaceID: issue.WorkspaceID}); err != nil {
		return db.AgentTaskQueue{}, err
	}
	comment, err := q.GetComment(ctx, commentID)
	if err != nil {
		return db.AgentTaskQueue{}, err
	}
	if comment.IssueID != issue.ID {
		return db.AgentTaskQueue{}, fmt.Errorf("comment does not belong to issue")
	}
	schedules, parseErr := util.ParseInputSchedules(comment.Content, comment.UpdatedAt.Time)
	if parseErr != nil {
		return db.AgentTaskQueue{}, parseErr
	}
	schedule, ok := schedules[util.UUIDToString(agent.ID)]
	if !ok {
		return db.AgentTaskQueue{}, fmt.Errorf("scheduled input was removed")
	}
	at = schedule.RunAt

	rows, err := q.ListTasksByIssue(ctx, issue.ID)
	if err != nil {
		return db.AgentTaskQueue{}, err
	}
	for _, row := range rows {
		if row.AgentID == agent.ID && row.TriggerCommentID == commentID && !row.CreatedAt.Time.Before(comment.UpdatedAt.Time) {
			if err = tx.Commit(ctx); err != nil {
				return db.AgentTaskQueue{}, err
			}
			return row, nil
		}
	}
	attr := s.attributionForIssueTask(ctx, issue, commentID, attribution.SourceDelegation, pgtype.UUID{})
	attr, err = s.applyAttributionFallback(ctx, attr, agent)
	if err != nil {
		return db.AgentTaskQueue{}, err
	}
	source, delegated, evidence, evidenceRef := attributionCreateParams(attr)
	task, err := q.CreateDeferredAgentTask(ctx, db.CreateDeferredAgentTaskParams{
		ID: dbid.NewV7(), PAgentID: agent.ID, PRuntimeID: agent.RuntimeID, PIssueID: issue.ID,
		AgentID: agent.ID, RuntimeID: agent.RuntimeID, IssueID: issue.ID, TriggerCommentID: commentID,
		SquadID: squadID, IsLeaderTask: pgtype.Bool{Bool: squadID.Valid, Valid: true},
		TriggerSummary: s.buildCommentTriggerSummary(ctx, issue.WorkspaceID, commentID),
		Priority:       priorityToInt(issue.Priority), FireAt: pgtype.Timestamptz{Time: at, Valid: true},
		OriginatorUserID: attr.UserID, AccountableUserID: attr.AccountableUserID, OriginatorSource: source,
		DelegatedFromTaskID: delegated, TriggerEvidenceKind: evidence, TriggerEvidenceRefID: evidenceRef,
	})
	if err != nil {
		return db.AgentTaskQueue{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return db.AgentTaskQueue{}, err
	}
	s.broadcastTaskEvent(ctx, protocol.EventTaskScheduled, task)
	return task, nil
}
