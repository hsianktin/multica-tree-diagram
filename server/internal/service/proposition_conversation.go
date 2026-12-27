package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/attribution"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// ErrPropositionBindingRemoved identifies a node run whose tree was deleted
// while the daemon claim was being assembled.
var ErrPropositionBindingRemoved = errors.New("proposition node run binding was removed")

// PropositionHistory supplies the opening prompt with the conversation for
// this run's project manager or linked node. Each message has exactly one
// path into this run: the opening prompt or a live intervention.
func (s *TaskService) PropositionHistory(ctx context.Context, task db.AgentTaskQueue, chatHistoryLimit int32) (pgtype.UUID, []protocol.PropositionHistoryMessage, error) {
	var nodeID pgtype.UUID
	var history []protocol.PropositionHistoryMessage
	err := s.runInTx(ctx, func(q *db.Queries) error {
		scope, err := q.GetPropositionTaskScope(ctx, task.ID)
		if errors.Is(err, pgx.ErrNoRows) {
			// The binding can outlive an available conversation scope.
			nodeID, err = q.GetPropositionNodeRunNodeID(ctx, task.ID)
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			nodeRun, err := q.IsPropositionNodeRun(ctx, task.ID)
			if err == nil && nodeRun {
				return ErrPropositionBindingRemoved
			}
			return err
		}
		if err != nil {
			return err
		}
		nodeID = scope.NodeID
		limit := int32(2)
		if IsMainQuestion(task) || IsNodeQuestion(task) {
			limit = chatHistoryLimit
		}
		history, err = propositionHistoryMessages(ctx, q, task, scope.WorkspaceID, scope.ProjectID, nodeID, limit)
		return err
	})
	return nodeID, history, err
}

func propositionHistoryMessages(ctx context.Context, q *db.Queries, task db.AgentTaskQueue, workspaceID, projectID, nodeID pgtype.UUID, limit int32) ([]protocol.PropositionHistoryMessage, error) {
	if limit == 0 {
		return nil, nil
	}
	rows, err := q.ListPropositionTaskHistory(ctx, db.ListPropositionTaskHistoryParams{
		WorkspaceID: workspaceID, ProjectID: projectID, NodeID: nodeID,
		AgentID: task.AgentID, TaskID: task.ID, ExcerptLimit: limit,
	})
	if err != nil {
		return nil, err
	}
	history := make([]protocol.PropositionHistoryMessage, 0, len(rows))
	for i := len(rows) - 1; i >= 0; i-- {
		history = append(history, protocol.PropositionHistoryMessage{ID: rows[i].ID.String(), Role: rows[i].Role, Content: rows[i].Content})
	}
	return history, nil
}

// ResearchContext reads the other conversation without broadening GetPropositionTaskScope,
// which also controls intervention delivery, retry registration and completion.
func (s *TaskService) ResearchContext(ctx context.Context, task db.AgentTaskQueue, issue db.Issue, boundNode pgtype.UUID, manager bool, treeExcerptCount int, chatHistoryLimit int32) (*protocol.ResearchContext, error) {
	if task.ChatSessionID.Valid || task.IssueID != issue.ID || !issue.ProjectID.Valid {
		return nil, nil
	}
	var out protocol.ResearchContext
	if !manager {
		binding, err := s.Queries.GetResearchNodeForIssue(ctx, db.GetResearchNodeForIssueParams{
			WorkspaceID: issue.WorkspaceID, ProjectID: issue.ProjectID, IssueID: issue.ID,
		})
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && boundNode.Valid && binding.ID != boundNode) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		node := binding.ID
		out.DirectIssue = binding.Direct
		// A concluded branch can still receive an issue review. This
		// does not authorize launching another node run on that verdict.
		out.NodeManager, err = s.Queries.IsResearchNodeManager(ctx, db.IsResearchNodeManagerParams{
			AllowConcluded: !boundNode.Valid || IsNodeQuestion(task),
			WorkspaceID:    issue.WorkspaceID, ProjectID: issue.ProjectID, NodeID: node, IssueID: issue.ID, AgentID: task.AgentID,
		})
		if err != nil {
			return nil, err
		}
		// Only read after checking the current project and node binding.
		// Other metadata keys and non-string values are not chat context.
		var metadata map[string]json.RawMessage
		if binding.Direct && json.Unmarshal(issue.Metadata, &metadata) == nil {
			var note string
			if json.Unmarshal(metadata[protocol.NodeChatMemoryKey(node.String())], &note) == nil {
				out.ChatMemory = truncateForSummary(note, 500)
			}
		}
		if !boundNode.Valid {
			out.LinkedNodeID = node.String()
			out.History, err = propositionHistoryMessages(ctx, s.Queries, task, issue.WorkspaceID, issue.ProjectID, node, 2)
			return &out, err
		}
	} else {
		out.MainQuestion = IsMainQuestion(task)
	}

	out.Title = truncateForSummary(issue.Title, 300)
	out.Description = issue.Description.String
	if utf8.RuneCountInString(out.Description) > 500 {
		out.Description = string([]rune(out.Description)[:500]) + "…"
	}
	limit := int32(2)
	if out.MainQuestion || IsNodeQuestion(task) {
		limit = chatHistoryLimit - int32(treeExcerptCount)
	}
	if limit <= 0 {
		return &out, nil
	}
	rows, err := s.Queries.ListResearchIssueContext(ctx, db.ListResearchIssueContextParams{
		WorkspaceID: issue.WorkspaceID, IssueID: issue.ID, AgentID: task.AgentID,
		DispatchedAt: task.DispatchedAt, ExcerptLimit: limit,
	})
	if err != nil {
		return nil, err
	}
	for i := len(rows) - 1; i >= 0; i-- {
		c := rows[i]
		out.Comments = append(out.Comments, protocol.ResearchComment{
			ID: c.ID.String(), ParentID: util.UUIDToString(c.ParentID), AuthorType: c.AuthorType,
			AuthorID: util.UUIDToString(c.AuthorID), Content: c.Content,
		})
	}
	return &out, nil
}

// IsNodeQuestion identifies a turn started by direct member chat. A prior
// research run cannot gain branch manager rights just by finishing a proof.
func IsNodeQuestion(task db.AgentTaskQueue) bool {
	var scope struct {
		NodeQuestion bool `json:"proposition_node_question"`
	}
	return json.Unmarshal(task.Context, &scope) == nil && scope.NodeQuestion
}

// IsMainQuestion distinguishes a direct Tree wake from an issue activation.
// A coalesced issue request retains its management workflow and reply target.
func IsMainQuestion(task db.AgentTaskQueue) bool {
	var scope struct {
		MainQuestion bool `json:"proposition_main_question"`
	}
	return !task.TriggerCommentID.Valid && len(task.CoalescedCommentIds) == 0 &&
		json.Unmarshal(task.Context, &scope) == nil && scope.MainQuestion
}

func propositionReplyBody(output string) string {
	body := strings.TrimSpace(util.UnescapeBackslashEscapes(output))
	if body == "" || isTrivialDoneOutput(body) {
		return ""
	}
	return body
}

func (s *TaskService) broadcastPropositionReply(task db.AgentTaskQueue, msg db.NodeMessage) {
	// A failed run also writes Tree history, but is not a manager message.
	var taskID string
	if task.Status == "completed" {
		taskID = task.ID.String()
	}
	s.Bus.Publish(events.Event{
		Type:        protocol.EventNodeMessageCreated,
		TaskID:      taskID,
		WorkspaceID: util.UUIDToString(msg.WorkspaceID),
		ActorType:   "agent",
		ActorID:     util.UUIDToString(task.AgentID),
		Payload:     map[string]any{"project_id": msg.ProjectID, "node_id": msg.NodeID, "message": msg},
	})
}

// PreparePropositionTask prepares the normal issue-run input before the
// launcher takes the tree lock. Chat questions continue the issue's latest
// conversation (forceFreshSession=false); research node launches start in
// their own conversation (forceFreshSession=true).
func (s *TaskService) PreparePropositionTask(ctx context.Context, issue db.Issue, agent db.Agent, memberID pgtype.UUID, parent db.AgentTaskQueue, forceFreshSession bool) (db.CreateAgentTaskParams, error) {
	facts := attribution.DirectFacts{IssueID: issue.ID, ActorUserID: memberID}
	if parent.ID.Valid {
		facts.OriginType = "agent_create"
		facts.OriginTaskID = parent.ID
		facts.OriginOriginator = parent.OriginatorUserID
		facts.OriginAccountable = parent.AccountableUserID
	}
	return s.prepareAttributedIssueTask(ctx, issue, agent, pgtype.UUID{}, nil, forceFreshSession, "", pgtype.UUID{}, attribution.ClassifyDirect(facts))
}

// CreatePropositionNodeTask inserts the prepared task and its authoritative
// binding using the caller's tree-locked transaction. The caller revalidates the
// launch target under that lock and calls NotifyIssueTaskQueued after commit.
func (s *TaskService) CreatePropositionNodeTask(ctx context.Context, q *db.Queries, node db.PropositionNode, params db.CreateAgentTaskParams) (db.AgentTaskQueue, error) {
	params.PropositionNodeRun = pgtype.Bool{Bool: true, Valid: true}
	task, err := q.CreateAgentTask(ctx, params)
	if err != nil {
		return db.AgentTaskQueue{}, err
	}
	err = q.RegisterPropositionNodeRun(ctx, db.RegisterPropositionNodeRunParams{
		WorkspaceID: node.WorkspaceID, ProjectID: node.ProjectID, NodeID: node.ID, TaskID: task.ID,
	})
	return task, err
}

// StartTaskWithPropositionInputs establishes the opening/live boundary under
// the same project lock used to queue Steer. The live pump never sees rows
// reserved for the opening prompt, even if the provider finishes immediately.
func (s *TaskService) StartTaskWithPropositionInputs(ctx context.Context, taskID pgtype.UUID) (*db.AgentTaskQueue, []protocol.PropositionHistoryMessage, error) {
	var task db.AgentTaskQueue
	var inputs []protocol.PropositionHistoryMessage
	var transitioned bool
	err := s.runInTx(ctx, func(q *db.Queries) error {
		_, scopeErr := q.GetPropositionTaskScope(ctx, taskID)
		if scopeErr != nil && !errors.Is(scopeErr, pgx.ErrNoRows) {
			return scopeErr
		}
		var err error
		task, err = q.StartAgentTask(ctx, taskID)
		if err == nil {
			transitioned = true
			if errors.Is(scopeErr, pgx.ErrNoRows) {
				return nil
			}
			rows, err := q.ReservePropositionOpeningInputs(ctx, taskID)
			for _, row := range rows {
				inputs = append(inputs, propositionOpeningMessage(util.UUIDToString(row.PropositionMessageID), row.ActorType, row.Content))
			}
			return err
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}

		// A previous request may have committed before its response was
		// lost. Recover the reservation by task ID without touching live input.
		task, err = q.GetAgentTask(ctx, taskID)
		if err != nil {
			return err
		}
		if task.Status != "running" {
			return pgx.ErrNoRows
		}
		rows, err := q.ListPropositionOpeningInputs(ctx, taskID)
		for _, row := range rows {
			inputs = append(inputs, propositionOpeningMessage(util.UUIDToString(row.PropositionMessageID), row.ActorType, row.Content))
		}
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	if transitioned {
		s.afterTaskStarted(ctx, task)
	}
	return &task, inputs, nil
}

func propositionOpeningMessage(id, actorType, content string) protocol.PropositionHistoryMessage {
	role := "user"
	if actorType == "system" {
		role = "system"
	}
	return protocol.PropositionHistoryMessage{ID: id, Role: role, Content: content}
}

// propositionRetryOpen also takes the project lock before the retry writes a
// task row, so prune evaluation sees either the whole retry or none of it.
func propositionRetryOpen(ctx context.Context, q *db.Queries, taskID pgtype.UUID) (db.GetPropositionTaskScopeRow, bool, error) {
	scope, err := q.GetPropositionTaskScope(ctx, taskID)
	if errors.Is(err, pgx.ErrNoRows) {
		nodeRun, err := q.IsPropositionNodeRun(ctx, taskID)
		return scope, !nodeRun, err
	}
	if err != nil || !scope.NodeID.Valid {
		return scope, err == nil, err
	}
	assigned, err := q.PropositionQuestionStillAssigned(ctx, db.PropositionQuestionStillAssignedParams{
		WorkspaceID: scope.WorkspaceID, TaskID: taskID,
	})
	if !errors.Is(err, pgx.ErrNoRows) {
		return scope, assigned, err
	}
	open, err := q.PropositionNodeRunIsOpen(ctx, db.PropositionNodeRunIsOpenParams(scope))
	return scope, open, err
}

func createAutomaticRetry(ctx context.Context, q *db.Queries, scope db.GetPropositionTaskScopeRow, params db.CreateRetryTaskParams) (db.AgentTaskQueue, error) {
	child, err := q.CreateRetryTask(ctx, params)
	if scope.NodeID.Valid && !params.FireAt.Valid && errors.Is(err, pgx.ErrNoRows) {
		// A backing-issue run can hold the pending slot but cannot continue
		// the node conversation. Persist a due retry outside that slot.
		params.FireAt = pgtype.Timestamptz{Time: time.Now(), Valid: true}
		return q.CreateRetryTask(ctx, params)
	}
	return child, err
}

func registerPropositionRetry(ctx context.Context, q *db.Queries, scope db.GetPropositionTaskScopeRow, parent, child pgtype.UUID) error {
	if scope.NodeID.Valid {
		if err := q.RegisterPropositionNodeRun(ctx, db.RegisterPropositionNodeRunParams{
			WorkspaceID: scope.WorkspaceID, ProjectID: scope.ProjectID, NodeID: scope.NodeID, TaskID: child,
		}); err != nil {
			return err
		}
	}
	if scope.ProjectID.Valid {
		return q.CopyPendingPropositionInputsToRetry(ctx, db.CopyPendingPropositionInputsToRetryParams{
			ParentTaskID: parent, ChildTaskID: child,
		})
	}
	return nil
}
