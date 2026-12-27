package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// An agent session belongs to one issue. Mentioning an agent therefore starts
// it on the issue where the comment was written, which is wrong for a message
// meant for an ongoing conversation elsewhere: a node manager reporting to the
// project manager used to start a second manager session on the sub-issue, and
// the main conversation never heard of it.
//
// A comment can address a conversation instead of an agent:
//
//	[@Label](mention://project/<id>)  the project manager's main conversation
//	[@Label](mention://node/<id>)     the issue linked to a Research node
//	[@Label](mention://issue/<id>)    that issue's owner, on that issue
//
// The message is copied to the addressed issue under its author's name and the
// owner runs there.

// commentRelayMarker starts the last line of every relayed copy.
const commentRelayMarker = "<!-- multica:comment-relay:"

const maxRelayExcerptBytes = 3 << 10

// managerConversation returns the main conversation an agent's mention of the
// Research project manager belongs to, or nil when the mention stays on the
// issue: people keep talking to the manager where they wrote, and a manager
// that owns the issue already works there.
func (h *Handler) managerConversation(ctx context.Context, issue db.Issue, agentID pgtype.UUID, authorType, authorID string) (*db.Issue, error) {
	if authorType != "agent" || authorID == uuidToString(agentID) || !issue.ProjectID.Valid ||
		(issue.AssigneeType.String == "agent" && issue.AssigneeID == agentID) {
		return nil, nil
	}
	project, err := h.Queries.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{WorkspaceID: issue.WorkspaceID, ID: issue.ProjectID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if project.Mode != "research" || project.ManagerAgentID != agentID || !project.ManagerIssueID.Valid || project.ManagerIssueID == issue.ID {
		return nil, nil
	}
	main, err := h.Queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{WorkspaceID: issue.WorkspaceID, ID: project.ManagerIssueID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &main, nil
}

// conversationIssue resolves an addressed conversation to the issue that holds
// it. A node without an owned issue falls back to the project's main one.
func (h *Handler) conversationIssue(ctx context.Context, workspaceID pgtype.UUID, m util.Mention) (db.Issue, error) {
	id, err := util.ParseUUID(m.ID)
	if err != nil {
		return db.Issue{}, pgx.ErrNoRows
	}
	issueByID := func(id pgtype.UUID) (db.Issue, error) {
		return h.Queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{WorkspaceID: workspaceID, ID: id})
	}
	switch m.Type {
	case "issue":
		return issueByID(id)
	case "node":
		node, err := h.Queries.GetPropositionNodeInWorkspace(ctx, db.GetPropositionNodeInWorkspaceParams{WorkspaceID: workspaceID, ID: id})
		if err != nil {
			return db.Issue{}, err
		}
		if node.IssueID.Valid {
			issue, err := issueByID(node.IssueID)
			if err != nil {
				return issue, err
			}
			if _, owned := h.parentWakeAgentID(ctx, issue); owned {
				return issue, nil
			}
		}
		id = node.ProjectID
	}
	project, err := h.Queries.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{WorkspaceID: workspaceID, ID: id})
	if err != nil {
		return db.Issue{}, err
	}
	if !project.ManagerIssueID.Valid {
		return db.Issue{}, pgx.ErrNoRows
	}
	return issueByID(project.ManagerIssueID)
}

// resolveConversationTriggers adds the runs asked for by conversation mentions
// to those of the comment's agent and squad mentions. The gates match the
// agent path: permission first, so a refusal never reveals the owner's state.
func (h *Handler) resolveConversationTriggers(ctx context.Context, issue db.Issue, mentions []util.Mention, authorType, authorID string, opts commentTriggerComputeOptions, triggers []commentAgentTrigger, targets []commentMentionTarget) ([]commentAgentTrigger, []commentMentionTarget) {
	seen := make(map[string]bool, len(triggers))
	for _, t := range triggers {
		seen[t.execKey()] = true
	}
	for _, m := range mentions {
		target := commentMentionTarget{TargetType: m.Type, TargetID: m.ID, Status: DispatchBlocked}
		trigger, verdict, reason := h.conversationTrigger(ctx, issue, m, authorType, authorID, opts)
		if reason != "" {
			target.ReasonCode = reason
			if reason == ReasonRuntimeUnusable {
				target.unusable = &blockedRuntimeNotice{agent: trigger.Agent, verdict: verdict}
			}
			targets = append(targets, target)
			continue
		}
		key := trigger.execKey()
		targets = append(targets, commentMentionTarget{TargetType: m.Type, TargetID: m.ID, ExecAgentID: key})
		if !seen[key] {
			seen[key] = true
			triggers = append(triggers, trigger)
		}
	}
	return triggers, targets
}

func (h *Handler) conversationTrigger(ctx context.Context, issue db.Issue, m util.Mention, authorType, authorID string, opts commentTriggerComputeOptions) (trigger commentAgentTrigger, verdict service.AgentVerdict, reason DispatchReasonCode) {
	fail := func(err error) (commentAgentTrigger, service.AgentVerdict, DispatchReasonCode) {
		if errors.Is(err, pgx.ErrNoRows) {
			return trigger, verdict, ReasonTargetUnavailable
		}
		return trigger, verdict, ReasonInternalError
	}
	target, err := h.conversationIssue(ctx, issue.WorkspaceID, m)
	if err != nil {
		return fail(err)
	}
	trigger.Source = commentTriggerSourceMentionAgent
	ownerID := target.AssigneeID
	switch target.AssigneeType.String {
	case "agent":
	case "squad":
		squad, err := h.Queries.GetSquadInWorkspace(ctx, db.GetSquadInWorkspaceParams{ID: target.AssigneeID, WorkspaceID: target.WorkspaceID})
		if err != nil {
			return fail(err)
		}
		trigger.Source, trigger.Squad, ownerID = commentTriggerSourceMentionSquadLeader, &squad, squad.LeaderID
	default:
		return trigger, verdict, ReasonTargetUnavailable // nobody to run
	}
	agent, err := h.Queries.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{ID: ownerID, WorkspaceID: target.WorkspaceID})
	if err != nil {
		return fail(err)
	}
	if !h.canInvokeAgent(ctx, agent, authorType, authorID, opts.effectiveInvoker(), uuidToString(target.WorkspaceID)) {
		return trigger, verdict, ReasonInvocationNotAllowed
	}
	trigger.Agent = agent
	if agent.ArchivedAt.Valid {
		return trigger, verdict, ReasonTargetUnavailable
	}
	if v, err := service.AgentReadiness(ctx, h.Queries, agent); err == nil && v.Blocked() {
		return trigger, v, v.Reason
	}
	if target.ID != issue.ID {
		trigger.Conversation = &target
		return trigger, verdict, ""
	}
	if authorType == "agent" && authorID == uuidToString(agent.ID) {
		return trigger, verdict, ReasonSelfTriggerSuppressed
	}
	if trigger.AlreadyPending, err = h.hasPendingTaskForIssueAndAgent(ctx, issue.ID, agent.ID, opts); err != nil {
		return trigger, verdict, ReasonInternalError
	}
	return trigger, verdict, ""
}

// relayCommentToConversation copies the comment to the addressed issue and
// queues its owner there. The copy keeps the author and the authoring run, so
// attribution and the invoke gate see the same chain as the original.
func (h *Handler) relayCommentToConversation(ctx context.Context, from db.Issue, trigger commentAgentTrigger, commentID pgtype.UUID, getEscalationDelay func() time.Duration) (DispatchStatus, DispatchReasonCode) {
	to := *trigger.Conversation
	fail := func(step string, err error) (DispatchStatus, DispatchReasonCode) {
		slog.Warn("relay comment: "+step+" failed", "comment_id", uuidToString(commentID), "to_issue_id", uuidToString(to.ID), "error", err)
		return DispatchBlocked, ReasonInternalError
	}
	comment, err := h.Queries.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{ID: commentID, WorkspaceID: from.WorkspaceID})
	if err != nil {
		return fail("load comment", err)
	}
	marker := fmt.Sprintf("%s%s:%d -->", commentRelayMarker, uuidToString(comment.ID), comment.Revision)
	relayed, err := h.Queries.HasRelayedComment(ctx, db.HasRelayedCommentParams{WorkspaceID: to.WorkspaceID, IssueID: to.ID, Marker: marker})
	if err != nil {
		return fail("check earlier copy", err)
	}
	if relayed {
		return DispatchCoalesced, ReasonCoalesced
	}
	row, err := h.Queries.CreateComment(ctx, db.CreateCommentParams{
		ID: dbid.NewV7(), IssueID: to.ID, WorkspaceID: to.WorkspaceID,
		AuthorType: comment.AuthorType, AuthorID: comment.AuthorID, Type: "comment",
		Content: h.relayedCommentBody(ctx, from, trigger, comment, marker), SourceTaskID: comment.SourceTaskID,
	})
	if err != nil {
		return fail("create copy", err)
	}
	resp := commentToResponse(row.Comment(), nil, nil)
	resp.IssueRevision = row.IssueRevision
	h.publish(protocol.EventCommentCreated, uuidToString(to.WorkspaceID), comment.AuthorType, uuidToString(comment.AuthorID), map[string]any{
		"comment": resp, "issue_title": to.Title, "issue_status": to.Status,
		"issue_assignee_type": textToPtr(to.AssigneeType), "issue_assignee_id": uuidToPtr(to.AssigneeID),
		"issue_revision": row.IssueRevision,
	})
	trigger.Conversation = nil
	if trigger.AlreadyPending, err = h.hasPendingTaskForIssueAndAgent(ctx, to.ID, trigger.Agent.ID, commentTriggerComputeOptions{}); err != nil {
		return fail("check pending run", err)
	}
	return h.resolveCommentTriggerEnqueue(ctx, to, trigger, row.ID, getEscalationDelay)
}

// relayedCommentBody names the recipient in a live mention, so a copy that
// arrives during a run is replayed when it ends, and quotes the message with
// its other mentions made inert.
func (h *Handler) relayedCommentBody(ctx context.Context, from db.Issue, trigger commentAgentTrigger, comment db.Comment, marker string) string {
	recipient := formatMention(trigger.Agent.Name, "agent", uuidToString(trigger.Agent.ID))
	if trigger.Squad != nil {
		recipient = formatMention(trigger.Squad.Name, "squad", uuidToString(trigger.Squad.ID))
	}
	excerpt := strings.TrimSpace(util.PlainMentions(comment.Content))
	if len(excerpt) > maxRelayExcerptBytes {
		end := maxRelayExcerptBytes
		for !utf8.RuneStart(excerpt[end]) {
			end--
		}
		excerpt = excerpt[:end] + "\n\n[Excerpt. The full comment is on the source issue.]"
	}
	thread := comment.ID
	if comment.ParentID.Valid {
		thread = comment.ParentID
	}
	source := uuidToString(from.ID)
	return fmt.Sprintf("Message for %s from %s\n\n> %s\n\nContinue in this conversation. Source: `multica issue comment list %s --thread %s --tail 30 --compact --output json`. "+
		"If the sender needs an answer, reply there with `multica issue comment add %s --parent %s --content-file <file>`.\n\n%s",
		recipient, h.projectManagerIssueRef(ctx, from), strings.ReplaceAll(excerpt, "\n", "\n> "),
		source, uuidToString(thread), source, uuidToString(comment.ID), marker)
}
