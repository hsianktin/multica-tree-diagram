package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

var _ engine.QuotedReplyRouter = (*Handler)(nil)

var quotedMessageBlock = regexp.MustCompile(`(?s)<quoted_message\b[^>]*>.*?</quoted_message>\s*`)

// RouteQuotedReply turns a chat quote-reply to a task-completion notice
// (channel_task_notification, DEMO1-1104) into the member's comment on that
// issue: a reply in the thread of the agent's final comment, addressed with
// an explicit mention to the agent that finished, so that agent picks it up
// through the normal comment trigger path. Quote-replies to anything else are
// left to the chat path.
func (h *Handler) RouteQuotedReply(ctx context.Context, req engine.QuotedReplyRequest) (bool, string, error) {
	// The Feishu enricher prepends the quoted message (here: the notice card
	// itself) as a <quoted_message> block; the issue thread already holds it.
	text := strings.TrimSpace(quotedMessageBlock.ReplaceAllString(req.Text, ""))
	var issueID, agentID, commentID pgtype.UUID
	err := h.DB.QueryRow(ctx, `
		SELECT issue_id, agent_id, comment_id FROM channel_task_notification
		WHERE installation_id = $1 AND channel_message_id = $2 AND workspace_id = $3`,
		req.InstallationID, req.QuotedMessageID, req.WorkspaceID).Scan(&issueID, &agentID, &commentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, "", nil
	}
	if err != nil {
		return false, "", fmt.Errorf("look up notice: %w", err)
	}
	issue, err := h.Queries.GetIssue(ctx, issueID)
	if err != nil {
		return true, "That issue is no longer available, so the reply was not posted.", nil
	}
	agent, err := h.Queries.GetAgent(ctx, agentID)
	if err != nil {
		return true, "The agent that sent this notice no longer exists, so the reply was not posted.", nil
	}
	if text == "" {
		return true, fmt.Sprintf("Quote the notice with some text to reply to %s.", agent.Name), nil
	}
	prefix := ""
	if ws, wsErr := h.Queries.GetWorkspace(ctx, issue.WorkspaceID); wsErr == nil {
		prefix = ws.IssuePrefix
	}
	issueKey := fmt.Sprintf("#%d", issue.Number)
	if prefix != "" {
		issueKey = fmt.Sprintf("%s-%d", prefix, issue.Number)
	}

	userID := uuidToString(req.SenderUserID)
	post := func(ctx context.Context, body string) error {
		content := fmt.Sprintf("[@%s](mention://agent/%s) %s\n\n<sub>via Feishu</sub>", agent.Name, uuidToString(agent.ID), body)
		_, err := h.createChannelMemberComment(ctx, issue, commentID, userID, content)
		return err
	}

	// Inbound translation into the project's main language. The model call
	// takes seconds, so it runs off the inbound (ACK) path; the comment is
	// posted when it returns, with the original kept underneath.
	target := h.projectLanguage(ctx, issue)
	source := dominantLanguage(text)
	if h.ChannelTranslator != nil && h.ChannelTranslator.Enabled() && target != "" && source != "" && source != target {
		h.channelReplies.Add(1)
		go func() {
			defer h.channelReplies.Done()
			bg, cancel := context.WithTimeout(context.Background(), inboundTranslationTimeout+15*time.Second)
			defer cancel()
			body := text
			if translated, ok, why := translateInbound(bg, h.ChannelTranslator, h.ChannelTranslationModel, text, target); ok {
				body = formatTranslatedReply(translated, text, source)
			} else {
				slog.Warn("feishu reply translation skipped; posting original", "reason", why, "issue", issueKey)
			}
			if err := post(bg, body); err != nil {
				slog.Error("feishu reply comment failed", "issue", issueKey, "error", err)
			}
		}()
		return true, fmt.Sprintf("↪ Translating into %s and sending to %s on %s.", target, agent.Name, issueKey), nil
	}
	if err := post(ctx, text); err != nil {
		return true, "", fmt.Errorf("post reply comment: %w", err)
	}
	return true, fmt.Sprintf("↪ Sent to %s on %s.", agent.Name, issueKey), nil
}

// projectLanguage is the main language of the issue's project, judged from
// its title and description, or ChannelInboundDefaultLanguage when the issue
// has no project or the text is inconclusive.
func (h *Handler) projectLanguage(ctx context.Context, issue db.Issue) string {
	if issue.ProjectID.Valid {
		if p, err := h.Queries.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{
			ID: issue.ProjectID, WorkspaceID: issue.WorkspaceID,
		}); err == nil {
			if lang := dominantLanguage(p.Title + "\n" + p.Description.String); lang != "" {
				return lang
			}
		}
	}
	return h.ChannelInboundDefaultLanguage
}

// createChannelMemberComment is the request-free core of CreateComment for a
// member speaking through a chat channel: create, publish, re-open a resolved
// thread, trigger agents with the member as originator.
func (h *Handler) createChannelMemberComment(ctx context.Context, issue db.Issue, parentID pgtype.UUID, userID, content string) (db.Comment, error) {
	var parentComment, rootComment *db.Comment
	if parentID.Valid {
		if parent, err := h.Queries.GetComment(ctx, parentID); err == nil && parent.IssueID == issue.ID {
			parentComment = &parent
			if root, err := h.Queries.GetThreadRoot(ctx, db.GetThreadRootParams{
				CommentID: parentID, WorkspaceID: issue.WorkspaceID,
			}); err == nil {
				rootComment = &root
			}
		} else {
			parentID = pgtype.UUID{} // the agent's comment is gone: post top-level
		}
	}
	created, err := h.Queries.CreateComment(ctx, db.CreateCommentParams{
		ID:          dbid.NewV7(),
		IssueID:     issue.ID,
		WorkspaceID: issue.WorkspaceID,
		AuthorType:  "member",
		AuthorID:    parseUUID(userID),
		Content:     content,
		Type:        "comment",
		ParentID:    parentID,
	})
	if err != nil {
		return db.Comment{}, err
	}
	comment := created.Comment()
	resp := commentToResponse(comment, nil, nil)
	resp.IssueRevision = created.IssueRevision
	slog.Info("comment created from channel quote-reply", "comment_id", uuidToString(comment.ID), "issue_id", uuidToString(issue.ID))
	h.publish(protocol.EventCommentCreated, uuidToString(issue.WorkspaceID), "member", userID, map[string]any{
		"comment":             resp,
		"issue_title":         issue.Title,
		"issue_assignee_type": textToPtr(issue.AssigneeType),
		"issue_assignee_id":   uuidToPtr(issue.AssigneeID),
		"issue_status":        issue.Status,
		"issue_revision":      created.IssueRevision,
	})
	h.TaskService.AutoUnresolveThreadOnReply(ctx, rootComment, uuidToString(issue.WorkspaceID), "member", userID)
	h.triggerTasksForComment(ctx, issue, comment, parentComment, "member", userID, userID, "", nil)
	return comment, nil
}
