package handler

import (
	"context"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// A quote-reply to a completion notice becomes the member's comment in the
// thread of the agent's final comment, mentions the agent that finished, and
// enqueues that agent (DEMO1-1104).
func TestRouteQuotedReplyPostsThreadCommentForFinishingAgent(t *testing.T) {
	ctx := context.Background()
	var agentID, agentName string
	if err := testPool.QueryRow(ctx,
		`SELECT id, name FROM agent WHERE workspace_id = $1 AND name = 'Handler Test Agent'`,
		testWorkspaceID).Scan(&agentID, &agentName); err != nil {
		t.Fatalf("seeded agent: %v", err)
	}
	issueID := dbfx.Issue(t, "quoted reply routing", testutil.Cols{
		"assignee_type": "agent", "assignee_id": agentID, "status": "in_review",
	})
	finalComment := dbfx.Comment(t, issueID, "Done: shipped the fix.", testutil.Cols{
		"author_type": "agent", "author_id": agentID,
	})
	instID := dbfx.Insert(t, "channel_installation", testutil.Cols{
		"workspace_id": testWorkspaceID, "agent_id": agentID, "channel_type": "feishu",
		"installer_user_id": testUserID, "config": testutil.Raw(`'{"app_id":"cli_test_quoted_reply"}'::jsonb`),
	})
	dbfx.InsertNoID(t, "channel_task_notification", testutil.Cols{
		"installation_id": instID, "channel_type": "feishu", "channel_message_id": "om_notice_test",
		"workspace_id": testWorkspaceID, "task_id": testutil.Raw("gen_random_uuid()"), "issue_id": issueID,
		"agent_id": agentID, "comment_id": finalComment, "recipient_user_id": testUserID,
	}, "installation_id = $1", instID)
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, issueID)
	dbfx.Cleanup(t, `DELETE FROM comment WHERE issue_id = $1`, issueID)

	req := engine.QuotedReplyRequest{
		InstallationID: parseUUID(instID), WorkspaceID: parseUUID(testWorkspaceID), ChannelType: "feishu",
		QuotedMessageID: "om_notice_test", SenderUserID: parseUUID(testUserID),
		Text: "<quoted_message message_id=\"om_notice_test\" sender=\"Bot\" type=\"interactive\">\n[interactive card]\n</quoted_message>\n\nPlease also update the docs.",
	}
	handled, notice, err := testHandler.RouteQuotedReply(ctx, req)
	if err != nil || !handled {
		t.Fatalf("RouteQuotedReply handled=%v err=%v", handled, err)
	}
	if !strings.Contains(notice, agentName) {
		t.Errorf("notice %q should name the agent", notice)
	}

	var commentID, parentID, authorType, authorID, content string
	if err := testPool.QueryRow(ctx, `
		SELECT id, COALESCE(parent_id::text, ''), author_type, author_id, content FROM comment
		WHERE issue_id = $1 AND id <> $2 ORDER BY created_at DESC LIMIT 1`, issueID, finalComment).
		Scan(&commentID, &parentID, &authorType, &authorID, &content); err != nil {
		t.Fatalf("reply comment not created: %v", err)
	}
	if parentID != finalComment {
		t.Errorf("reply should thread under the agent's final comment; parent=%q", parentID)
	}
	if authorType != "member" || authorID != testUserID {
		t.Errorf("reply author = %s/%s, want member/%s", authorType, authorID, testUserID)
	}
	if strings.Contains(content, "quoted_message") || strings.Contains(content, "[interactive card]") {
		t.Errorf("the quoted notice must not be copied into the comment: %q", content)
	}
	if !strings.Contains(content, "mention://agent/"+agentID) || !strings.Contains(content, "Please also update the docs.") {
		t.Errorf("reply content = %q", content)
	}
	var queued int
	if err := testPool.QueryRow(ctx, `
		SELECT COUNT(*) FROM agent_task_queue WHERE issue_id = $1 AND agent_id = $2 AND trigger_comment_id = $3`,
		issueID, agentID, commentID).Scan(&queued); err != nil {
		t.Fatal(err)
	}
	if queued != 1 {
		t.Errorf("the finishing agent should be enqueued by the reply; tasks = %d", queued)
	}

	// Quote-replies to anything else stay on the chat path.
	req.QuotedMessageID = "om_unrelated"
	if handled, _, err := testHandler.RouteQuotedReply(ctx, req); handled || err != nil {
		t.Errorf("unrelated quote should not be claimed: handled=%v err=%v", handled, err)
	}
}
