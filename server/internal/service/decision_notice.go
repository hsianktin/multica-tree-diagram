package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/issuestatus"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

// DecisionNotice is one platform notice about Issue, delivered on Recipient.
type DecisionNotice struct {
	Issue, Recipient db.Issue
	AgentID          pgtype.UUID // agent woken by the notice; invalid when nobody is
	Role             NoticeRole
	Kind             NoticeKind
	Key              string // idempotency key within the workspace
	Lead             string // what happened, in one or two sentences
	Suffix           string // trailing dedupe marker read by existing queries
	Goal             string // replaces the issue's goal when the subject is a Research node
	Handoff          string // who receives the recipient's result
	// PointersOnly leaves worker prose out. Research reviews judge the evidence
	// itself, never the worker's summary of it.
	PointersOnly bool

	// Optional comment columns that existing queries look notices up by.
	CommentType  string // default "system"
	ReplyTo      pgtype.UUID
	SourceTaskID pgtype.UUID
	WakeKey      pgtype.Text
}

// RecordDecisionNotice writes the ledger row and its comment. Call it inside a
// transaction: the pair must commit together, otherwise a retry could find the
// key taken with nothing delivered. created is false for a repeated key.
func RecordDecisionNotice(ctx context.Context, q *db.Queries, n DecisionNotice) (row db.CreateCommentRow, created bool, err error) {
	noticeID, commentID := dbid.NewV7(), dbid.NewV7()
	packet, err := BuildDecisionPacket(ctx, q, n, noticeID)
	if err != nil {
		return row, false, err
	}
	root, err := q.GetDecisionNoticeThreadRoot(ctx, db.GetDecisionNoticeThreadRootParams{
		WorkspaceID: n.Issue.WorkspaceID, IssueID: n.Issue.ID, RecipientIssueID: n.Recipient.ID,
	})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return row, false, err
	}
	replyTo, threadRoot := root, root
	if n.ReplyTo.Valid {
		replyTo, threadRoot = n.ReplyTo, n.ReplyTo
	} else if !root.Valid {
		threadRoot = commentID
	}
	_, err = q.CreateDecisionNotice(ctx, db.CreateDecisionNoticeParams{
		ID: noticeID, WorkspaceID: n.Issue.WorkspaceID, IssueID: n.Issue.ID,
		RecipientIssueID: n.Recipient.ID, RecipientAgentID: n.AgentID, RecipientRole: string(n.Role),
		Kind: string(n.Kind), DedupeKey: n.Key, CommentID: commentID, ThreadRootID: threadRoot,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return row, false, nil
	}
	if err != nil {
		return row, false, err
	}
	content := n.Lead + "\n\n" + packet.Render()
	if n.Suffix != "" {
		content += "\n\n" + n.Suffix
	}
	commentType := n.CommentType
	if commentType == "" {
		commentType = "system"
	}
	row, err = q.CreateComment(ctx, db.CreateCommentParams{
		ID: commentID, IssueID: n.Recipient.ID, WorkspaceID: n.Recipient.WorkspaceID,
		AuthorType: "system", AuthorID: pgtype.UUID{Valid: true}, Type: commentType, Content: content,
		ParentID: replyTo, SourceTaskID: n.SourceTaskID, ResearchWakeKey: n.WakeKey,
	})
	if err != nil {
		return row, false, err
	}
	if replyTo == root && root.Valid {
		// A new notice reopens the thread, as any other reply does.
		if _, err := q.UnresolveComment(ctx, root); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return row, false, err
		}
	}
	return row, true, nil
}

// BuildDecisionPacket loads the facts a packet states from committed rows.
func BuildDecisionPacket(ctx context.Context, q *db.Queries, n DecisionNotice, noticeID pgtype.UUID) (DecisionPacket, error) {
	issue := n.Issue
	p := DecisionPacket{
		NoticeID: noticeID.String(), Kind: n.Kind, Role: n.Role, IssueID: issue.ID.String(),
		Status: issue.Status, IssueGoal: issueGoal(issue), Deliverable: ParseIssueDeliverable(issue.Description.String),
		Acceptance: issueAcceptance(issue), OwnerIsAgent: issue.AssigneeType.String == "agent", Handoff: n.Handoff,
	}
	if n.Goal != "" {
		p.IssueGoal = n.Goal
	}
	var err error
	if p.Owner, err = noticeActorLabel(ctx, q, issue.WorkspaceID, issue.AssigneeType.String, issue.AssigneeID); err != nil {
		return p, err
	}
	if issue.ParentIssueID.Valid {
		parent, err := q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: issue.ParentIssueID, WorkspaceID: issue.WorkspaceID})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return p, err
		}
		if err == nil {
			p.ParentGoal = issueGoal(parent)
		}
	} else if issue.ProjectID.Valid {
		project, err := q.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{ID: issue.ProjectID, WorkspaceID: issue.WorkspaceID})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return p, err
		}
		if err == nil {
			p.ParentGoal = "project " + project.Title
		}
	}

	runs, err := q.ListNoticeRuns(ctx, issue.ID)
	if err != nil {
		return p, err
	}
	for _, r := range runs {
		at := r.CreatedAt.Time
		if r.CompletedAt.Valid {
			at = r.CompletedAt.Time
		}
		p.Runs = append(p.Runs, NoticeRun{ID: r.ID.String(), AgentName: r.AgentName, Status: r.Status, FailureReason: r.FailureReason, At: at})
	}

	evidence, err := q.GetNoticeEvidenceComment(ctx, db.GetNoticeEvidenceCommentParams{WorkspaceID: issue.WorkspaceID, IssueID: issue.ID})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return p, err
	}
	if err == nil {
		p.EvidenceID, p.EvidenceAt = evidence.ID.String(), evidence.CreatedAt.Time
		if p.EvidenceBy, err = noticeActorLabel(ctx, q, issue.WorkspaceID, evidence.AuthorType, evidence.AuthorID); err != nil {
			return p, err
		}
		if !n.PointersOnly {
			p.EvidenceText = evidence.Excerpt
		}
	}

	children, err := q.ListChildIssues(ctx, issue.ID)
	if err != nil {
		return p, err
	}
	p.ChildrenTotal = len(children)
	for _, c := range children {
		switch issuestatus.Effective(ctx, q, c.WorkspaceID, c.Status) {
		case issuestatus.Done, issuestatus.Cancelled:
			p.ChildrenDone++
		default:
			p.OpenChildren = append(p.OpenChildren, fmt.Sprintf("#%d %s (`%s`)", c.Number, c.Title, c.Status))
		}
	}
	return p, nil
}

func issueGoal(issue db.Issue) string {
	goal := ParseIssueGoal(issue.Description.String)
	if goal == "" || goal == issue.Title {
		return issue.Title
	}
	return issue.Title + ": " + goal
}

func issueAcceptance(issue db.Issue) []AcceptanceItem {
	var stated []string
	if json.Unmarshal(issue.AcceptanceCriteria, &stated) == nil && len(stated) > 0 {
		items := make([]AcceptanceItem, len(stated))
		for i, s := range stated {
			items[i].Text = s
		}
		return items
	}
	if items := ParseAcceptance(issue.Description.String); len(items) > 0 {
		return items
	}
	// Board tasks synced as one line keep their criterion in the title.
	return ParseAcceptance(issue.Title)
}

// noticeActorLabel names an agent, squad or member. A deleted actor keeps its
// ID so the packet never presents an owner as missing.
func noticeActorLabel(ctx context.Context, q *db.Queries, ws pgtype.UUID, actorType string, id pgtype.UUID) (string, error) {
	if actorType == "" || !id.Valid {
		return "", nil
	}
	name, err := "", error(nil)
	switch actorType {
	case "agent":
		var a db.Agent
		a, err = q.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{ID: id, WorkspaceID: ws})
		name = a.Name
	case "squad":
		var s db.Squad
		s, err = q.GetSquadInWorkspace(ctx, db.GetSquadInWorkspaceParams{ID: id, WorkspaceID: ws})
		name = s.Name
	case "member":
		var u db.User
		u, err = q.GetUser(ctx, id)
		name = u.Name
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	return strings.TrimSpace(fmt.Sprintf("%s %s (`%s`)", actorType, name, id)), nil
}

// NoticeRecipientName names who reviews an issue's result: its parent's owner,
// or the project manager.
func NoticeRecipientName(ctx context.Context, q *db.Queries, issue db.Issue) (string, error) {
	if issue.ParentIssueID.Valid {
		parent, err := q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: issue.ParentIssueID, WorkspaceID: issue.WorkspaceID})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return "", err
		}
		if err == nil && parent.AssigneeID.Valid {
			label, err := noticeActorLabel(ctx, q, issue.WorkspaceID, parent.AssigneeType.String, parent.AssigneeID)
			return label + ", owner of the parent issue", err
		}
	}
	if issue.ProjectID.Valid {
		project, err := q.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{ID: issue.ProjectID, WorkspaceID: issue.WorkspaceID})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return "", err
		}
		if err == nil && project.ManagerAgentID.Valid && project.ManagerIssueID != issue.ID {
			label, err := noticeActorLabel(ctx, q, issue.WorkspaceID, "agent", project.ManagerAgentID)
			return label + ", project manager", err
		}
	}
	label, err := noticeActorLabel(ctx, q, issue.WorkspaceID, issue.CreatorType, issue.CreatorID)
	return label + ", creator of the issue", err
}

// AssignmentPacket opens a run that no comment triggered. It records the
// delivery once per task, so a reclaimed task repeats the same packet.
func (s *TaskService) AssignmentPacket(ctx context.Context, task db.AgentTaskQueue, issue db.Issue) (string, error) {
	runs, err := s.Queries.ListNoticeRuns(ctx, issue.ID)
	if err != nil {
		return "", err
	}
	kind, previous := NoticeAssigned, ""
	for _, r := range runs {
		if r.ID == task.ID || !r.CompletedAt.Valid {
			continue
		}
		if r.AgentID == task.AgentID {
			kind = NoticeReactivated
		} else {
			kind, previous = NoticeReassigned, r.AgentName
		}
		break
	}
	if task.HandoffNote.Valid && task.HandoffNote.String != "" {
		kind = NoticeHandoff
	}
	handoff, err := NoticeRecipientName(ctx, s.Queries, issue)
	if err != nil {
		return "", err
	}
	n := DecisionNotice{Issue: issue, Recipient: issue, AgentID: task.AgentID, Role: NoticeRoleWorker, Kind: kind, Handoff: handoff}
	key := "assignment:" + task.ID.String()
	id := dbid.NewV7()
	_, err = s.Queries.CreateDecisionNotice(ctx, db.CreateDecisionNoticeParams{
		ID: id, WorkspaceID: issue.WorkspaceID, IssueID: issue.ID, RecipientIssueID: issue.ID,
		RecipientAgentID: task.AgentID, RecipientRole: string(n.Role), Kind: string(kind), DedupeKey: key, TaskID: task.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		existing, err := s.Queries.GetDecisionNoticeByKey(ctx, db.GetDecisionNoticeByKeyParams{WorkspaceID: issue.WorkspaceID, DedupeKey: key})
		if err != nil {
			return "", err
		}
		id = existing.ID
	} else if err != nil {
		return "", err
	}
	p, err := BuildDecisionPacket(ctx, s.Queries, n, id)
	if err != nil {
		return "", err
	}
	p.PreviousOwner = previous
	return p.Render(), nil
}
