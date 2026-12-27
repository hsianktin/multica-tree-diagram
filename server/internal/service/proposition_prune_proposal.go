package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const (
	propositionPruneWait        = 30 * time.Minute
	propositionPruneTokenBudget = 100_000
)

// ProposeStalledPropositionPrunes records advisory messages for Main Agent.
// It neither transitions a node nor cancels or reprioritizes a task.
func (s *TaskService) ProposeStalledPropositionPrunes(ctx context.Context, now time.Time) error {
	params := db.ListStalledPropositionRunsParams{
		StalledSince:   pgtype.Timestamptz{Time: now.Add(-propositionPruneWait), Valid: true},
		HealthySince:   pgtype.Timestamptz{Time: now.Add(-time.Duration(RuntimeClaimFreshnessSeconds) * time.Second), Valid: true},
		TokenThreshold: propositionPruneTokenBudget,
	}
	candidates, err := s.Queries.ListStalledPropositionRuns(ctx, params)
	if err != nil {
		return err
	}
	var sweepErr error
	for _, candidate := range candidates {
		params.TaskID = candidate.TaskID
		if err := s.proposeStalledPropositionPrune(ctx, candidate, params); err != nil {
			sweepErr = errors.Join(sweepErr, fmt.Errorf("task %s: %w", candidate.TaskID, err))
		}
	}
	return sweepErr
}

func (s *TaskService) proposeStalledPropositionPrune(ctx context.Context, candidate db.ListStalledPropositionRunsRow, params db.ListStalledPropositionRunsParams) error {
	var message db.NodeMessage
	err := s.runInTx(ctx, func(q *db.Queries) error {
		_, err := q.LockProjectForTreeWrite(ctx, db.LockProjectForTreeWriteParams{
			WorkspaceID: candidate.WorkspaceID, ID: candidate.ProjectID,
		})
		if err != nil {
			return err
		}
		// Matches the gate evaluation and progress callback lock order.
		_, err = q.LockPropositionPruneProposalNode(ctx, db.LockPropositionPruneProposalNodeParams{
			WorkspaceID: candidate.WorkspaceID, ProjectID: candidate.ProjectID, ID: candidate.NodeID,
		})
		if err != nil {
			return err
		}
		if _, err := q.LockPropositionPruneProposalTask(ctx, candidate.TaskID); err != nil {
			return err
		}
		current, err := q.ListStalledPropositionRuns(ctx, params)
		if err != nil || len(current) == 0 {
			return err
		}
		if current[0].NodeID != candidate.NodeID || current[0].ProjectID != candidate.ProjectID ||
			current[0].WorkspaceID != candidate.WorkspaceID {
			return nil
		}

		minutes := int(propositionPruneWait / time.Minute)
		reason := fmt.Sprintf("the run has used at least %d provider-reported tokens (fresh input, cached input, and output) with zero reported progress after %d minutes",
			propositionPruneTokenBudget, minutes)
		if current[0].LongQueued {
			reason = fmt.Sprintf("the run has been queued for at least %d minutes without dispatch", minutes)
		}
		content := fmt.Sprintf("Prune proposal for branch %s (run %s): %s. Review the branch and ask a human to confirm before pruning or lowering priority.",
			candidate.NodeID, candidate.TaskID, reason)
		tag := "prune_proposal:" + candidate.TaskID.String()
		messageID := pgtype.UUID{Bytes: uuid.NewSHA1(uuid.NameSpaceOID, []byte("multica:"+tag)), Valid: true}
		message, err = q.CreateNodeMessage(ctx, db.CreateNodeMessageParams{
			ID: messageID, WorkspaceID: candidate.WorkspaceID, ProjectID: candidate.ProjectID,
			Role: "system", Tag: tag, Content: content, SourceNodeID: candidate.NodeID,
		})
		if err != nil {
			return err
		}
		return q.QueueMainAgentPruneProposal(ctx, db.QueueMainAgentPruneProposalParams{
			WorkspaceID: message.WorkspaceID, ProjectID: message.ProjectID, Content: message.Content, MessageID: message.ID,
		})
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if message.ID.Valid {
		s.Bus.Publish(events.Event{
			Type: protocol.EventNodeMessageCreated, WorkspaceID: message.WorkspaceID.String(), ActorType: "system",
			Payload: map[string]any{"project_id": message.ProjectID, "node_id": message.NodeID, "message": message},
		})
	}
	return nil
}
