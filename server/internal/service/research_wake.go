package service

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// EnqueueResearchWakeInTx persists the task alongside its system comment.
func (s *TaskService) EnqueueResearchWakeInTx(ctx context.Context, q *db.Queries, issue db.Issue, agent db.Agent, commentID, actorUserID pgtype.UUID) (db.AgentTaskQueue, error) {
	squadID := pgtype.UUID{}
	if issue.AssigneeType.String == "squad" {
		squadID = issue.AssigneeID
	}
	issue.AssigneeID = agent.ID
	params, err := s.prepareIssueTask(ctx, issue, agent, pgtype.UUID{}, nil, false, "", actorUserID, pgtype.UUID{})
	if err != nil {
		return db.AgentTaskQueue{}, err
	}
	params.TriggerCommentID = commentID
	params.IsLeaderTask = pgtype.Bool{Bool: squadID.Valid, Valid: squadID.Valid}
	params.SquadID = squadID
	return q.CreateAgentTask(ctx, params)
}

func (s *TaskService) FinalizeResearchWake(ctx context.Context, task db.AgentTaskQueue) {
	s.broadcastTaskEvent(ctx, protocol.EventTaskQueued, task)
	s.NotifyTaskEnqueued(ctx, task)
}
