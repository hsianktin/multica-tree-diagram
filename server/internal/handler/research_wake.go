package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// recordResearchWake runs under the recipient issue lock. Commit the comment
// and its delivery together so a retry cannot consume a dedup key without work.
// subject and kind name the issue the wake asks about. Without a kind the
// content stands alone: a digest of several nodes has no single issue to decide.
func (h *Handler) recordResearchWake(ctx context.Context, tx pgx.Tx, target, subject db.Issue, kind service.NoticeKind, key, content string, actorID, excludeAgent pgtype.UUID) error {
	q := h.Queries.WithTx(tx)
	status := issuestatus.Effective(ctx, q, target.WorkspaceID, target.Status)
	if status == issuestatus.Done || status == issuestatus.Cancelled || status == issuestatus.Backlog {
		return nil
	}
	memberHandoff := excludeAgent.Valid && target.AssigneeType.String == "member"
	var agent db.Agent
	if !memberHandoff {
		agentID, ok := h.parentWakeAgentID(ctx, target)
		if !ok || agentID == excludeAgent {
			return nil
		}
		var err error
		agent, err = q.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{ID: agentID, WorkspaceID: target.WorkspaceID})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if agent.ArchivedAt.Valid || !agent.RuntimeID.Valid {
			return nil
		}
		if actorID.Valid {
			_, err := q.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{UserID: actorID, WorkspaceID: target.WorkspaceID})
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			if !h.canInvokeAgent(ctx, agent, "member", actorID.String(), actorID.String(), target.WorkspaceID.String()) {
				return nil
			}
		}
	}
	dedupe := pgtype.Text{String: key, Valid: true}
	exists, err := q.HasResearchWakeComment(ctx, db.HasResearchWakeCommentParams{
		WorkspaceID: target.WorkspaceID, IssueID: target.ID, WakeKey: dedupe,
	})
	if err != nil || exists {
		return err
	}
	var created db.CreateCommentRow
	if kind == "" {
		created, err = q.CreateComment(ctx, db.CreateCommentParams{
			ID: dbid.NewV7(), IssueID: target.ID, WorkspaceID: target.WorkspaceID,
			AuthorType: "system", AuthorID: pgtype.UUID{Valid: true}, Type: "system", Content: content, ResearchWakeKey: dedupe,
		})
	} else {
		role := service.NoticeRoleNode
		if strings.HasPrefix(content, ProjectManagerEventMarker) {
			role = service.NoticeRoleMain
		}
		var handoff string
		if handoff, err = service.NoticeRecipientName(ctx, q, target); err != nil {
			return err
		}
		var recorded bool
		created, recorded, err = service.RecordDecisionNotice(ctx, q, service.DecisionNotice{
			Issue: subject, Recipient: target, AgentID: agent.ID, Role: role, Kind: kind,
			Key: "wake:" + target.ID.String() + ":" + key, Lead: content, Handoff: handoff, PointersOnly: true,
			WakeKey: dedupe,
		})
		if err == nil && !recorded {
			return nil
		}
	}
	if err != nil {
		return err
	}
	var task db.AgentTaskQueue
	var inbox db.InboxItem
	if memberHandoff {
		inbox, err = q.CreateComputeHandoffInboxItem(ctx, db.CreateComputeHandoffInboxItemParams{
			ID: dbid.NewV7(), WorkspaceID: target.WorkspaceID, IssueID: target.ID, CommentID: created.ID,
		})
	} else {
		task, err = h.queueResearchWake(ctx, q, target, agent, created.ID, actorID)
	}
	if err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	resp := commentToResponse(created.Comment(), nil, nil)
	resp.IssueRevision = created.IssueRevision
	h.publish(protocol.EventCommentCreated, target.WorkspaceID.String(), "system", "", map[string]any{
		"comment": resp, "issue_title": target.Title, "issue_status": target.Status,
		"issue_assignee_type": textToPtr(target.AssigneeType), "issue_assignee_id": uuidToPtr(target.AssigneeID),
		"issue_revision": created.IssueRevision,
	})
	if task.ID.Valid {
		h.TaskService.FinalizeResearchWake(ctx, task)
	}
	if inbox.ID.Valid {
		item := inboxToResponse(inbox)
		item.IssueStatus = &target.Status
		item.IssuePriority = &target.Priority
		h.publish(protocol.EventInboxNew, target.WorkspaceID.String(), "system", "", map[string]any{"item": item})
	}
	return nil
}

func (h *Handler) queueResearchWake(ctx context.Context, q *db.Queries, target db.Issue, agent db.Agent, commentID, actorID pgtype.UUID) (db.AgentTaskQueue, error) {
	// A queued turn can take an additional platform-authored input without
	// changing its attribution. A running turn gets a separate queued turn.
	_, err := q.MergeSystemNoticeIntoQueuedIssueTask(ctx, db.MergeSystemNoticeIntoQueuedIssueTaskParams{
		CommentID: commentID, IssueID: target.ID, AgentID: agent.ID, HeadSha: h.TaskService.ResolveIssueReviewSHAParam(ctx, target.ID),
	})
	if !errors.Is(err, pgx.ErrNoRows) {
		return db.AgentTaskQueue{}, err
	}
	return h.TaskService.EnqueueResearchWakeInTx(ctx, q, target, agent, commentID, actorID)
}

func (h *Handler) notifyResearchTaskCompletion(ctx context.Context, task db.AgentTaskQueue) error {
	if (task.Status != "completed" && task.Status != "failed") || !task.IssueID.Valid || task.ChatSessionID.Valid {
		return nil
	}
	issue, err := h.Queries.GetIssue(ctx, task.IssueID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}

	handedOff, err := h.handoffTerminalComputeCallback(ctx, issue, task)
	if err != nil || handedOff || task.Status != "completed" || !issue.ParentIssueID.Valid {
		return err
	}
	return h.notifyParentOfSilentChild(ctx, issue, task)
}

func (h *Handler) handoffTerminalComputeCallback(ctx context.Context, issue db.Issue, task db.AgentTaskQueue) (bool, error) {
	inputs := task.DeliveredCommentIds
	if len(inputs) == 0 && task.TriggerCommentID.Valid {
		inputs = []pgtype.UUID{task.TriggerCommentID}
	}
	if len(inputs) == 0 {
		return false, nil
	}
	callbacks, err := h.Queries.ListCompletedComputeCallbackInputs(ctx, db.ListCompletedComputeCallbackInputsParams{
		WorkspaceID: issue.WorkspaceID, IssueID: issue.ID, CommentIds: inputs, AgentID: task.AgentID, SupervisorName: ComputeSupervisorAgentName,
	})
	if err != nil {
		return false, err
	}
	if len(callbacks) == 0 {
		return false, nil
	}
	if task.Status == "failed" {
		subtrees, err := loadResearchSubtreeWork(ctx, h.Queries, issue.WorkspaceID, []pgtype.UUID{issue.ID})
		if err != nil {
			return false, err
		}
		for _, member := range subtrees[issue.ID] {
			if member.IssueID == issue.ID && member.LatestTask != task.ID {
				return false, nil
			}
		}
	}
	handedOff := false
	for _, callback := range callbacks {
		tx, err := h.TxStarter.Begin(ctx)
		if err != nil {
			return false, err
		}
		target, err := h.Queries.WithTx(tx).LockResearchWakeIssue(ctx, db.LockResearchWakeIssueParams{ID: issue.ID, WorkspaceID: issue.WorkspaceID})
		if err == nil {
			agentID, ok := h.parentWakeAgentID(ctx, target)
			if (ok && agentID != task.AgentID && task.OriginatorUserID.Valid) || target.AssigneeType.String == "member" {
				content := fmt.Sprintf("The previous compute submitter's follow-up run ended (%s) after the issue was reassigned. Review compute callback %s and take over any remaining work on this issue.", task.Status, callback.ID)
				err = h.recordResearchWake(ctx, tx, target, target, service.NoticeRunEnded, "compute:"+callback.ID.String(), content, task.OriginatorUserID, task.AgentID)
				handedOff = true
			}
		}
		_ = tx.Rollback(ctx)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return false, err
		}
	}
	return handedOff, nil
}

func (h *Handler) notifyParentOfSilentChild(ctx context.Context, child db.Issue, task db.AgentTaskQueue) error {
	if !awaitingResearchHandoff(issuestatus.Effective(ctx, h.Queries, child.WorkspaceID, child.Status)) {
		return nil
	}
	// The project-mode router delivers this run end to the project or node
	// manager (NotifyManagerOfRunEnd); a parent wake would duplicate it.
	if h.projectRoutesRunEnd(ctx, child) {
		return nil
	}
	// Direct node managers report explicit review/blocked states through the
	// Research router. An internal completion is not a parent stall signal.
	if child.ProjectID.Valid && task.Status == "completed" && !isPropositionNodeRunTask(task) && !task.AutopilotRunID.Valid {
		if routed, binding := h.projectDeliveryRoute(ctx, child); routed && binding == "direct" {
			return nil
		}
	}
	if task.TriggerCommentID.Valid {
		trigger, err := h.Queries.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{ID: task.TriggerCommentID, WorkspaceID: child.WorkspaceID})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if strings.HasPrefix(trigger.ResearchWakeKey.String, "stalled:") || strings.HasPrefix(trigger.ResearchWakeKey.String, "child:") {
			return nil
		}
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := h.Queries.WithTx(tx)
	// Lock in tree order, from parent to child.
	parent, err := q.LockResearchWakeIssue(ctx, db.LockResearchWakeIssueParams{ID: child.ParentIssueID, WorkspaceID: child.WorkspaceID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	current, err := q.LockResearchWakeIssue(ctx, db.LockResearchWakeIssueParams{ID: child.ID, WorkspaceID: child.WorkspaceID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if current.ParentIssueID != parent.ID || !awaitingResearchHandoff(issuestatus.Effective(ctx, q, current.WorkspaceID, current.Status)) {
		return nil
	}
	subtrees, err := loadResearchSubtreeWork(ctx, q, current.WorkspaceID, []pgtype.UUID{current.ID})
	if err != nil {
		return err
	}
	jobs := h.researchJobs(current.WorkspaceID)
	for _, member := range subtrees[current.ID] {
		if member.ActiveTask || (member.IssueID == current.ID && member.LatestTask != task.ID) {
			return nil
		}
		for _, job := range jobs[member.IssueID.String()] {
			if computeJobActive(job.Status) {
				return nil
			}
		}
	}
	ref := fmt.Sprintf("[%s-%d](mention://issue/%s)", h.getIssuePrefix(ctx, current.WorkspaceID), current.Number, current.ID)
	content := fmt.Sprintf("The run on sub-issue %s completed while the issue remained in %s. Review its result and record the handoff or tell the worker what is still needed.", ref, current.Status)
	return h.recordResearchWake(ctx, tx, parent, current, service.NoticeRunEnded, "child:"+task.ID.String(), content, pgtype.UUID{}, pgtype.UUID{})
}

const ResearchStallSweepInterval = time.Minute

func (h *Handler) SweepResearchStalls(ctx context.Context) {
	projects, err := h.Queries.ListResearchRecoveryProjects(ctx)
	if err != nil {
		slog.WarnContext(ctx, "research stall sweep: list projects", "error", err)
		return
	}
	for _, project := range projects {
		if ctx.Err() != nil {
			return
		}
		if err := h.sweepResearchProject(ctx, project); err != nil {
			slog.WarnContext(ctx, "research stall sweep: check project", "project_id", project.ID, "error", err)
		}
	}
}

func (h *Handler) sweepResearchProject(ctx context.Context, project db.ListResearchRecoveryProjectsRow) error {
	scope := propositionScope{workspaceID: project.WorkspaceID, projectID: project.ID}
	activity, err := h.researchActivity(ctx, h.Queries, h.DB, scope, pgtype.UUID{}, nil)
	if err != nil {
		return err
	}
	nodes, err := h.Queries.ListPropositionNodes(ctx, db.ListPropositionNodesParams{WorkspaceID: project.WorkspaceID, ProjectID: project.ID})
	if err != nil {
		return err
	}
	byID := make(map[pgtype.UUID]db.PropositionNode, len(nodes))
	for _, node := range nodes {
		byID[node.ID] = node
	}
	var errs []error
	for _, stalled := range activity {
		if !stalled.Stalled || stalled.Binding == "manager" {
			continue
		}
		if err := h.wakeForResearchStall(ctx, project, byID, stalled); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (h *Handler) wakeForResearchStall(ctx context.Context, project db.ListResearchRecoveryProjectsRow, nodes map[pgtype.UUID]db.PropositionNode, stalled researchActivity) error {
	node := nodes[stalled.NodeID]
	if stalled.Binding == "direct" {
		node = nodes[node.ParentNodeID]
	}
	var recipient pgtype.UUID
	for range len(nodes) {
		if !node.ID.Valid {
			break
		}
		if node.IssueID.Valid && node.IssueID != stalled.IssueID {
			recipient = node.IssueID
			break
		}
		node = nodes[node.ParentNodeID]
	}
	if !recipient.Valid {
		recipient = project.ManagerIssueID
	}
	if !recipient.Valid || recipient == stalled.IssueID {
		return nil
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := h.Queries.WithTx(tx)
	target, err := q.LockResearchWakeIssue(ctx, db.LockResearchWakeIssueParams{ID: recipient, WorkspaceID: project.WorkspaceID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if target.ProjectID != project.ID {
		return nil
	}

	// Recheck after securing the recipient lock. Another wake, a worker run
	// or a compute report may have changed the activity since listing it.
	current, err := h.researchActivity(ctx, q, tx, propositionScope{workspaceID: project.WorkspaceID, projectID: project.ID}, stalled.IssueID, nil)
	if err != nil {
		return err
	}
	for _, candidate := range current {
		if candidate.IssueID != stalled.IssueID || !candidate.Stalled || candidate.wakeEvidence != stalled.wakeEvidence ||
			candidate.NodeID != stalled.NodeID || candidate.Binding != stalled.Binding {
			continue
		}
		keyReason := candidate.StalledReason
		if keyReason == "never_started" || keyReason == "idle_without_handoff" {
			keyReason = "idle"
		}
		key := "stalled:" + candidate.IssueID.String() + ":" + keyReason + ":" + candidate.wakeEvidence
		content := fmt.Sprintf("Research issue [%s](mention://issue/%s) is stalled (%s). Check the issue and compute state before deciding how to resume or record a blocker.",
			candidate.Identifier, candidate.IssueID, candidate.StalledReason)
		subject, err := q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: candidate.IssueID, WorkspaceID: project.WorkspaceID})
		if err != nil {
			return err
		}
		var actorID pgtype.UUID
		if recipient == project.ManagerIssueID {
			if target.AssigneeID != project.ManagerAgentID || !project.ManagerAssignedBy.Valid {
				return nil
			}
			actorID = project.ManagerAssignedBy
			content = ProjectManagerEventMarker + "\n" + content
		}
		return h.recordResearchWake(ctx, tx, target, subject, service.NoticeStalled, key, content, actorID, pgtype.UUID{})
	}
	return nil
}
