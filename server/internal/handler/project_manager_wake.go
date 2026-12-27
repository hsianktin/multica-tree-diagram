package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// ProjectManagerEventMarker opens every automatic completion notice so the
// manager (and a reader of the issue) can tell it from a human turn.
const ProjectManagerEventMarker = "<!-- multica:project-manager-event -->"

// projectManagerWakeLocks serializes wakes per project inside this process so
// two notices landing together coalesce instead of racing to create two turns.
var projectManagerWakeLocks [256]sync.Mutex

func projectManagerWakeLock(projectID pgtype.UUID) *sync.Mutex {
	return &projectManagerWakeLocks[projectID.Bytes[15]]
}

func logProjectManagerError(msg string, err error, args ...any) {
	slog.Error(msg, append([]any{"error", err}, args...)...)
}

// ProjectManagerWakeResult says what a completion notice did, for tests and logs.
type ProjectManagerWakeResult string

const (
	ProjectManagerWakeSkipped   ProjectManagerWakeResult = "skipped"
	ProjectManagerWakeRecorded  ProjectManagerWakeResult = "recorded"
	ProjectManagerWakeQueued    ProjectManagerWakeResult = "queued"
	ProjectManagerWakeCoalesced ProjectManagerWakeResult = "coalesced"
	ProjectManagerWakeDuplicate ProjectManagerWakeResult = "duplicate"
)

// NotifyManagerOfIssueDelivery routes a status delivery by project mode.
//
//   - Development (flat): every issue in the project, sub-issues included,
//     reaches the project manager when it enters review, is blocked, or is
//     completed without passing through review. Completing an issue that was
//     already delivered for review is acceptance, not a new delivery.
//   - Research (hierarchical): the delivery goes to the manager of the node
//     the issue belongs to through the durable research review receipt. The
//     project manager receives it only as a fallback, with the reason.
//
// The generic parent hooks (notifyParentOfChildReview/Done) stand down for
// issues this router covers; see projectRoutesDelivery.
func (h *Handler) NotifyManagerOfIssueDelivery(ctx context.Context, event IssueResponse, previous, actorType, actorID string) (ProjectManagerWakeResult, error) {
	if event.ProjectID == nil || previous == "" || previous == event.Status {
		return ProjectManagerWakeSkipped, nil
	}
	ws := parseUUID(event.WorkspaceID)
	category := issuestatus.Effective(ctx, h.Queries, ws, event.Status)
	previousCategory := issuestatus.Effective(ctx, h.Queries, ws, previous)
	if !isDeliveryCategory(category) || previousCategory == category {
		return ProjectManagerWakeSkipped, nil
	}
	// A reopened issue is not a delivery, and accepting a reviewed issue
	// repeats the review delivery the recipient already has.
	if previousCategory == issuestatus.Done || (previousCategory == issuestatus.InReview && category == issuestatus.Done) {
		return ProjectManagerWakeSkipped, nil
	}
	issue, err := h.Queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{WorkspaceID: ws, ID: parseUUID(event.ID)})
	if errors.Is(err, pgx.ErrNoRows) {
		return ProjectManagerWakeSkipped, nil
	}
	if err != nil {
		return ProjectManagerWakeSkipped, err
	}
	if !issue.ProjectID.Valid || uuidToString(issue.ProjectID) != *event.ProjectID || issue.Status != event.Status {
		return ProjectManagerWakeSkipped, nil
	}
	project, err := h.Queries.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{WorkspaceID: ws, ID: issue.ProjectID})
	if errors.Is(err, pgx.ErrNoRows) {
		return ProjectManagerWakeSkipped, nil
	}
	if err != nil {
		return ProjectManagerWakeSkipped, err
	}
	if project.Mode == "research" {
		// A project manager closing another agent's issue already has the
		// delivery in hand. Work assigned to that same agent can still
		// report to a different node manager.
		if category == issuestatus.Done && actorType == "agent" && actorID == project.ManagerAgentID.String() && actorID != issue.AssigneeID.String() {
			return ProjectManagerWakeSkipped, nil
		}
		// Ordinary completion of a node stays in its local conversation.
		// Explicit review and blocked states are routed to its immediate
		// reviewer. Tree verdicts have their own propagation path.
		if category == issuestatus.Done {
			binding, err := h.Queries.GetResearchNodeForIssue(ctx, db.GetResearchNodeForIssueParams{
				WorkspaceID: issue.WorkspaceID, ProjectID: issue.ProjectID, IssueID: issue.ID,
			})
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return ProjectManagerWakeSkipped, err
			}
			if binding.Binding == "direct" {
				return ProjectManagerWakeSkipped, nil
			}
		}
		created, duplicate, err := h.TaskService.RequestResearchIssueReview(ctx, issue, event.Revision, category, actorType, actorID)
		switch {
		case created:
			return ProjectManagerWakeRecorded, err
		case duplicate:
			return ProjectManagerWakeDuplicate, err
		default:
			return ProjectManagerWakeSkipped, err
		}
	}
	if project.Mode != "development" {
		return ProjectManagerWakeSkipped, nil
	}
	heading, kind := "Issue completed", service.NoticeDone
	switch category {
	case issuestatus.InReview:
		heading, kind = "Issue ready for review", service.NoticeReview
	case issuestatus.Blocked:
		heading, kind = "Issue blocked", service.NoticeBlocked
	}
	return h.wakeProjectManager(ctx, managerCompletion{
		workspaceID: issue.WorkspaceID, projectID: issue.ProjectID, issueID: issue.ID, kind: kind, mode: "development",
		actorType: actorType, actorID: actorID, heading: heading,
		line:   h.projectManagerDeliveryLine(ctx, issue),
		dedupe: fmt.Sprintf("<!-- pm-%s:%s:%d -->", kind, event.ID, event.Revision),
	})
}

// isDeliveryCategory reports the canonical statuses that hand work back.
func isDeliveryCategory(category string) bool {
	return category == issuestatus.InReview || category == issuestatus.Done || category == issuestatus.Blocked
}

// developmentStatusDeliveryPatterns match the status deliveries of one issue
// on the manager issue (see NotifyManagerOfIssueDelivery).
func developmentStatusDeliveryPatterns(issueID pgtype.UUID) []string {
	id := uuidToString(issueID)
	return []string{
		"%<!-- pm-review:" + id + ":%", "%<!-- pm-done:" + id + ":%", "%<!-- pm-blocked:" + id + ":%",
	}
}

// NotifyManagerOfRunEnd routes the end of an agent run on a project issue
// when the run did not already deliver through a status change: a
// comment-only answer, a run that stopped while the issue stayed in progress,
// or a run that failed for good. Development runs reach the project manager;
// Research runs reach the issue's node manager (project manager as fallback).
//
// Skipped: chat runs, runs on the manager issue, Research node runs (their
// result travels through the Tree), and ordinary completed runs of a node's own issue. Explicit review or blocked
// status deliveries are retried at terminal time.
func (h *Handler) NotifyManagerOfRunEnd(ctx context.Context, taskID, outcome string) (ProjectManagerWakeResult, error) {
	id, err := util.ParseUUID(taskID)
	if err != nil {
		return ProjectManagerWakeSkipped, nil
	}
	task, err := h.Queries.GetAgentTask(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ProjectManagerWakeSkipped, nil
	}
	if err != nil {
		return ProjectManagerWakeSkipped, err
	}
	if !task.IssueID.Valid || task.ChatSessionID.Valid {
		return ProjectManagerWakeSkipped, nil
	}
	issue, err := h.Queries.GetIssue(ctx, task.IssueID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ProjectManagerWakeSkipped, nil
	}
	if err != nil {
		return ProjectManagerWakeSkipped, err
	}
	if !issue.ProjectID.Valid {
		return ProjectManagerWakeSkipped, nil
	}
	project, err := h.Queries.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{WorkspaceID: issue.WorkspaceID, ID: issue.ProjectID})
	if errors.Is(err, pgx.ErrNoRows) {
		return ProjectManagerWakeSkipped, nil
	}
	if err != nil {
		return ProjectManagerWakeSkipped, err
	}
	if project.ManagerIssueID.Valid && project.ManagerIssueID == issue.ID {
		return ProjectManagerWakeSkipped, nil
	}
	agentID := uuidToString(task.AgentID)
	switch project.Mode {
	case "research":
		binding, err := h.Queries.GetResearchNodeForIssue(ctx, db.GetResearchNodeForIssueParams{
			WorkspaceID: issue.WorkspaceID, ProjectID: issue.ProjectID, IssueID: issue.ID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ProjectManagerWakeSkipped, nil
		}
		if err != nil {
			return ProjectManagerWakeSkipped, err
		}
		if binding.Binding == "direct" && outcome != "failed" {
			return h.confirmResearchNodeDelivery(ctx, issue, task)
		}
		if isPropositionNodeRunTask(task) {
			return ProjectManagerWakeSkipped, nil
		}
		if agentID == uuidToString(project.ManagerAgentID) && agentID != uuidToString(issue.AssigneeID) {
			return ProjectManagerWakeSkipped, nil
		}
		if outcome == "completed" && h.hasActiveComputeContinuation(ctx, h.Queries, issue, task) {
			return ProjectManagerWakeSkipped, nil
		}
		created, duplicate, err := h.TaskService.RequestResearchRunReview(ctx, issue, task, outcome)
		switch {
		case created:
			return ProjectManagerWakeRecorded, err
		case duplicate:
			return ProjectManagerWakeDuplicate, err
		default:
			return ProjectManagerWakeSkipped, err
		}
	case "development":
	default:
		return ProjectManagerWakeSkipped, nil
	}
	if !project.ManagerIssueID.Valid {
		return ProjectManagerWakeSkipped, nil
	}
	if outcome == "completed" && h.hasActiveComputeContinuation(ctx, h.Queries, issue, task) {
		return ProjectManagerWakeSkipped, nil
	}
	heading, kind := "Agent run failed", service.NoticeRunFailed
	if outcome != "failed" {
		heading, kind = "Agent run ended without a delivery", service.NoticeRunEnded
		since := task.StartedAt
		if !since.Valid {
			since = task.CreatedAt
		}
		delivered, err := h.Queries.HasIssueDeliveryNoticeSince(ctx, db.HasIssueDeliveryNoticeSinceParams{
			WorkspaceID: issue.WorkspaceID, RecipientIssueID: project.ManagerIssueID,
			Since: since, Patterns: developmentStatusDeliveryPatterns(issue.ID),
		})
		if err != nil {
			return ProjectManagerWakeSkipped, err
		}
		if delivered {
			return ProjectManagerWakeSkipped, nil
		}
	}
	return h.wakeProjectManager(ctx, managerCompletion{
		workspaceID: issue.WorkspaceID, projectID: issue.ProjectID, issueID: issue.ID, kind: kind, mode: "development",
		actorType: "agent", actorID: agentID, heading: heading,
		line:   fmt.Sprintf("%s (issue is `%s`; run `%s`).", h.projectManagerDeliveryLine(ctx, issue), issue.Status, taskID),
		dedupe: fmt.Sprintf("<!-- pm-run-%s:%s -->", outcome, taskID),
	})
}

// confirmResearchNodeDelivery retries the explicit delivery at terminal time.
// An ordinary node review completion is local. Entering review or blocked
// during the node owner's run is an explicit handoff to its upper reviewer.
func (h *Handler) confirmResearchNodeDelivery(ctx context.Context, issue db.Issue, task db.AgentTaskQueue) (ProjectManagerWakeResult, error) {
	if task.Status != "completed" || task.AutopilotRunID.Valid {
		return ProjectManagerWakeSkipped, nil
	}
	category := issuestatus.Effective(ctx, h.Queries, issue.WorkspaceID, issue.Status)
	if category == issuestatus.InReview || category == issuestatus.Blocked {
		if issue.StatusChangedAt.Valid && task.StartedAt.Valid && !issue.StatusChangedAt.Time.Before(task.StartedAt.Time) {
			created, duplicate, err := h.TaskService.RequestResearchIssueReview(ctx, issue, issue.Revision, category, "system", task.AgentID.String())
			if err != nil || created || duplicate {
				return researchDeliveryResult(created, duplicate, err)
			}
		}
	}
	notices, err := h.Queries.ListCompletedResearchReviewEscalations(ctx, db.ListCompletedResearchReviewEscalationsParams{
		TaskID: task.ID, IssueID: issue.ID, WorkspaceID: issue.WorkspaceID,
	})
	if err != nil {
		return ProjectManagerWakeSkipped, err
	}
	result := ProjectManagerWakeSkipped
	for _, n := range notices {
		created, duplicate, err := h.TaskService.RequestResearchEscalationReview(ctx, issue, task, n.ID, n.NextAction.String, n.HumanReason.String)
		if err != nil {
			return ProjectManagerWakeSkipped, err
		}
		result, _ = researchDeliveryResult(created, duplicate, nil)
	}
	return result, nil
}

func researchDeliveryResult(created, duplicate bool, err error) (ProjectManagerWakeResult, error) {
	switch {
	case created:
		return ProjectManagerWakeRecorded, err
	case duplicate:
		return ProjectManagerWakeDuplicate, err
	default:
		return ProjectManagerWakeSkipped, err
	}
}

// isPropositionNodeRunTask reports a Research node run: its result is a Tree
// message reviewed through the proposition path, not an issue delivery.
func isPropositionNodeRunTask(task db.AgentTaskQueue) bool {
	if len(task.Context) == 0 {
		return false
	}
	var ctx struct {
		PropositionNodeRun any `json:"proposition_node_run"`
	}
	if json.Unmarshal(task.Context, &ctx) != nil {
		return false
	}
	switch v := ctx.PropositionNodeRun.(type) {
	case bool:
		return v
	case string:
		return v == "true"
	}
	return false
}

// projectRoutesDelivery reports whether the project-mode router delivers this
// issue's results, in which case the generic parent hooks stand down so the
// recipient is woken once: Development projects with a manager and Research
// issues bound to a node. Research owns the recovery notice even when the
// upper reviewer is unavailable.
func (h *Handler) projectRoutesDelivery(ctx context.Context, issue db.Issue) bool {
	routed, _ := h.projectDeliveryRoute(ctx, issue)
	return routed
}

// projectRoutesRunEnd reports whether NotifyManagerOfRunEnd delivers a
// completed run on this issue, so the silent-child parent wake stands down.
// A Research node's own issue is excluded: the router leaves those runs to
// the Tree, and the parent wake remains their stall signal.
func (h *Handler) projectRoutesRunEnd(ctx context.Context, issue db.Issue) bool {
	routed, binding := h.projectDeliveryRoute(ctx, issue)
	return routed && binding != "direct"
}

// projectDeliveryRoute reports whether the project-mode router owns the
// issue's delivery and, in Research, the issue's node binding.
func (h *Handler) projectDeliveryRoute(ctx context.Context, issue db.Issue) (bool, string) {
	if !issue.ProjectID.Valid {
		return false, ""
	}
	project, err := h.Queries.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{WorkspaceID: issue.WorkspaceID, ID: issue.ProjectID})
	if err != nil {
		return false, ""
	}
	if project.ManagerIssueID.Valid && project.ManagerIssueID == issue.ID {
		return false, ""
	}
	switch project.Mode {
	case "development":
		return project.ManagerAgentID.Valid && project.ManagerIssueID.Valid && project.ManagerAssignedBy.Valid, ""
	case "research":
		binding, err := h.Queries.GetResearchNodeForIssue(ctx, db.GetResearchNodeForIssueParams{
			WorkspaceID: issue.WorkspaceID, ProjectID: issue.ProjectID, IssueID: issue.ID,
		})
		if err != nil {
			return false, ""
		}
		return true, binding.Binding
	}
	return false, ""
}

// projectManagerDeliveryLine renders the issue reference, naming the parent
// of a sub-issue so the manager can place it.
func (h *Handler) projectManagerDeliveryLine(ctx context.Context, issue db.Issue) string {
	line := h.projectManagerIssueRef(ctx, issue)
	if issue.ParentIssueID.Valid {
		if parent, err := h.Queries.GetIssue(ctx, issue.ParentIssueID); err == nil && parent.WorkspaceID == issue.WorkspaceID {
			line += " — sub-issue of " + h.projectManagerIssueRef(ctx, parent)
		}
	}
	return line
}

type managerCompletion struct {
	workspaceID, projectID, issueID pgtype.UUID // issueID may be empty for a Research node
	goal                            string      // states the subject when no issue does
	kind                            service.NoticeKind
	mode, actorType, actorID        string
	heading, line, dedupe           string
}

// wakeProjectManager records one event line on the project's manager issue
// and wakes the manager, applying the guards shared by every trigger:
//
//   - Self-trigger guard: events caused by the manager agent itself, and events
//     on the manager issue, never wake it, so its own triage cannot loop.
//   - Coalescing: while a manager turn is still queued (not yet claimed), new
//     events are appended to that turn's input rather than queueing another
//     turn; a completion is recorded once. A running turn picks events up as planned comments.
//   - The run is attributed to the member who assigned the manager.
func (h *Handler) wakeProjectManager(ctx context.Context, event managerCompletion) (ProjectManagerWakeResult, error) {
	lock := projectManagerWakeLock(event.projectID)
	lock.Lock()
	defer lock.Unlock()

	project, err := h.Queries.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{ID: event.projectID, WorkspaceID: event.workspaceID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ProjectManagerWakeSkipped, nil
		}
		return ProjectManagerWakeSkipped, err
	}
	if !project.ManagerAgentID.Valid || !project.ManagerAssignedBy.Valid || !project.ManagerIssueID.Valid {
		return ProjectManagerWakeSkipped, nil
	}
	if project.Mode != event.mode || event.issueID == project.ManagerIssueID {
		return ProjectManagerWakeSkipped, nil
	}
	if event.actorType == "agent" && event.actorID == uuidToString(project.ManagerAgentID) {
		return ProjectManagerWakeSkipped, nil
	}
	agent, err := h.Queries.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{ID: project.ManagerAgentID, WorkspaceID: project.WorkspaceID})
	if err != nil || agent.ArchivedAt.Valid || !agent.RuntimeID.Valid {
		return ProjectManagerWakeSkipped, nil
	}
	if _, err := h.Queries.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{UserID: project.ManagerAssignedBy, WorkspaceID: project.WorkspaceID}); err != nil {
		// The accountable member left; there is nobody to run this on behalf of.
		return ProjectManagerWakeSkipped, nil
	}

	assigner := uuidToString(project.ManagerAssignedBy)
	if !h.canInvokeAgent(ctx, agent, "member", assigner, assigner, uuidToString(project.WorkspaceID)) {
		return ProjectManagerWakeSkipped, nil
	}

	managerIssue, err := h.Queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: project.ManagerIssueID, WorkspaceID: project.WorkspaceID})
	if err != nil || managerIssue.AssigneeType.String != "agent" || managerIssue.AssigneeID != project.ManagerAgentID {
		if errors.Is(err, pgx.ErrNoRows) || err == nil {
			return ProjectManagerWakeSkipped, nil
		}
		return ProjectManagerWakeSkipped, err
	}
	duplicate, err := h.Queries.HasProjectManagerEvent(ctx, db.HasProjectManagerEventParams{
		WorkspaceID: project.WorkspaceID, ManagerIssueID: managerIssue.ID, DedupeMarker: event.dedupe,
	})
	if err != nil {
		return ProjectManagerWakeSkipped, err
	}
	if duplicate {
		return h.repairManagerWake(ctx, project, managerIssue, event.dedupe)
	}
	subject := managerIssue
	if event.issueID.Valid {
		if subject, err = h.Queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: event.issueID, WorkspaceID: event.workspaceID}); errors.Is(err, pgx.ErrNoRows) {
			return ProjectManagerWakeSkipped, nil
		} else if err != nil {
			return ProjectManagerWakeSkipped, err
		}
	}
	manager := h.memberName(ctx, project.ManagerAssignedBy)
	var row db.CreateCommentRow
	created := false
	err = h.inTx(ctx, func(q *db.Queries) error {
		var err error
		row, created, err = service.RecordDecisionNotice(ctx, q, service.DecisionNotice{
			Issue: subject, Goal: event.goal, Recipient: managerIssue, AgentID: project.ManagerAgentID,
			Role: service.NoticeRoleMain, Kind: event.kind, Key: event.dedupe, Suffix: event.dedupe,
			Lead:    ProjectManagerEventMarker + "\n**" + event.heading + "**: " + event.line,
			Handoff: strings.TrimSpace("the member who assigned you " + manager),
		})
		return err
	})
	if err != nil {
		return ProjectManagerWakeSkipped, err
	}
	if !created {
		return h.repairManagerWake(ctx, project, managerIssue, event.dedupe)
	}
	h.publishSystemNotice(row, managerIssue)
	return h.wakeManagerWithNotice(ctx, project, managerIssue, row.ID)
}

// repairManagerWake handles a repeated event. The notice comment commits
// before its run is queued, so a crash or a failed enqueue can leave a notice
// nobody was woken for. A repeat queues that run, and is otherwise silent.
func (h *Handler) repairManagerWake(ctx context.Context, project db.Project, managerIssue db.Issue, key string) (ProjectManagerWakeResult, error) {
	notice, err := h.Queries.GetDecisionNoticeByKey(ctx, db.GetDecisionNoticeByKeyParams{WorkspaceID: project.WorkspaceID, DedupeKey: key})
	if errors.Is(err, pgx.ErrNoRows) {
		return ProjectManagerWakeDuplicate, nil // recorded before the ledger existed
	}
	if err != nil {
		return ProjectManagerWakeSkipped, err
	}
	lost, err := h.noticeWakeLost(ctx, notice)
	if err != nil || !lost || notice.RecipientAgentID != project.ManagerAgentID {
		return ProjectManagerWakeDuplicate, err
	}
	return h.wakeManagerWithNotice(ctx, project, managerIssue, notice.CommentID)
}

// wakeManagerWithNotice adds a notice to the manager's queued or running turn,
// or queues a turn for it.
func (h *Handler) wakeManagerWithNotice(ctx context.Context, project db.Project, managerIssue db.Issue, commentID pgtype.UUID) (ProjectManagerWakeResult, error) {
	merged, err := h.addNoticeToActiveTurn(ctx, managerIssue.ID, project.ManagerAgentID, commentID, pgtype.Text{})
	if err != nil {
		return ProjectManagerWakeSkipped, err
	}
	if merged {
		return ProjectManagerWakeCoalesced, nil
	}
	if _, err := h.TaskService.EnqueueTaskForIssueAs(ctx, managerIssue, commentID, project.ManagerAssignedBy); err != nil {
		return ProjectManagerWakeSkipped, err
	}
	return ProjectManagerWakeQueued, nil
}

// projectManagerIssueRef renders an issue as "[KEY-12](mention) title".
func (h *Handler) projectManagerIssueRef(ctx context.Context, issue db.Issue) string {
	ref := fmt.Sprintf("#%d", issue.Number)
	if ws, err := h.Queries.GetWorkspace(ctx, issue.WorkspaceID); err == nil && ws.IssuePrefix != "" {
		ref = fmt.Sprintf("%s-%d", ws.IssuePrefix, issue.Number)
	}
	title := sanitizeChildTitleForSystemComment(strings.ReplaceAll(issue.Title, "\n", " "))
	return fmt.Sprintf("[%s](mention://issue/%s) %s", ref, uuidToString(issue.ID), title)
}

// ProjectManagerClaim is the manager context carried by tasks on the project's
// hidden manager issue. Older daemons still require an inline memory revision.
type ProjectManagerClaim struct {
	projectMode     string
	ProjectID       string  `json:"project_id"`
	ProjectTitle    string  `json:"project_title"`
	MemoryRevision  int64   `json:"memory_revision,omitempty"`
	MemoryBody      string  `json:"memory_body,omitempty"`
	MemoryUpdatedAt *string `json:"memory_updated_at,omitempty"`
}

func (h *Handler) resolveProjectManagerClaim(ctx context.Context, task db.AgentTaskQueue, issue db.Issue, pullMemory bool) (*ProjectManagerClaim, error) {
	project, err := h.getProjectForManagerIssue(ctx, issue)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !project.ManagerAgentID.Valid || project.ManagerAgentID != task.AgentID {
		return nil, nil
	}
	out := &ProjectManagerClaim{projectMode: project.Mode, ProjectID: uuidToString(project.ID), ProjectTitle: project.Title}
	if pullMemory {
		return out, nil
	}
	memory, err := h.Queries.GetProjectManagerMemory(ctx, db.GetProjectManagerMemoryParams{ProjectID: project.ID, WorkspaceID: project.WorkspaceID})
	if err != nil {
		return nil, err
	}
	out.MemoryRevision = memory.Revision
	out.MemoryBody = memory.Body
	if len(out.MemoryBody) > projectManagerAgentMemoryMaxBytes {
		out.MemoryBody = fmt.Sprintf("The saved memory exceeds the startup budget. Read and compact it with `multica project manager memory get %s` before saving a revision.", out.ProjectID)
	}
	if memory.CreatedAt.Valid {
		at := timestampToString(memory.CreatedAt)
		out.MemoryUpdatedAt = &at
	}
	return out, nil
}

// managerCommentExcerpt keeps a large source comment addressable without
// sending its full body as startup context. The issue log retains the body.
func managerCommentExcerpt(content, issueID, commentID string) string {
	const maxBytes = 4 << 10
	if len(content) <= maxBytes {
		return content
	}
	suffix := fmt.Sprintf("\n\n[Excerpt. Read the full comment %s with `multica issue comment list %s --thread %s --tail 1 --compact --output json`. If it is an older reply, page back to that ID.]", commentID, issueID, commentID)
	end := maxBytes - len(suffix)
	for !utf8.RuneStart(content[end]) {
		end--
	}
	return content[:end] + suffix
}
