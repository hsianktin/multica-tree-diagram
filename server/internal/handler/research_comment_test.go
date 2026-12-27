package handler

import (
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

func TestResearchCommentsUseScopedIssueDelivery(t *testing.T) {
	scene := newResearchRoutingScene(t)
	dbfx.Exec(t, "UPDATE issue SET assignee_type = 'member', assignee_id = $2 WHERE id = $1", scene.pm, testUserID)
	body := map[string]any{"content": "Check the assumptions"}
	requirePreviewAgents(t, previewCommentTriggersForTest(t, scene.pm, body), scene.manager)
	requirePreviewAgents(t, previewCommentTriggersForTest(t, scene.nodeIssue, body), scene.nodeManager)
	mention := map[string]any{"content": "Please review [@Root manager](mention://agent/" + scene.rootManager + ")"}
	requirePreviewAgents(t, previewCommentTriggersForTest(t, scene.pm, mention), scene.rootManager)
	suppressed := map[string]any{"content": "For reference", "suppress_agent_ids": []string{scene.manager}}
	postCommentForTriggerPreviewTest(t, scene.pm, suppressed)
	if got := countQueuedCommentTriggerTasks(t, scene.pm, scene.manager); got != 0 {
		t.Fatalf("suppressed Main Agent queued %d tasks", got)
	}

	for _, target := range []struct{ issue, agent string }{{scene.pm, scene.manager}, {scene.nodeIssue, scene.nodeManager}} {
		commentID := postCommentForTriggerPreviewTest(t, target.issue, body)
		if got := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2 AND trigger_comment_id=$3", target.issue, target.agent, commentID); got != 1 {
			t.Errorf("comment %s queued %d scoped tasks, want 1", commentID, got)
		}
	}
	dbfx.Exec(t, "UPDATE issue SET assignee_type = NULL, assignee_id = NULL WHERE id = $1", scene.nodeIssue)
	requirePreviewAgents(t, previewCommentTriggersForTest(t, scene.nodeIssue, body))
	if got := dbfx.Count(t, "SELECT count(*) FROM node_messages WHERE project_id=$1", scene.project); got != 0 {
		t.Errorf("issue comments created %d Research messages", got)
	}
}

func TestUnlinkedResearchMessageAttachments(t *testing.T) {
	project := dbfx.Project(t, "Attachment conversation", testutil.Cols{"mode": "research"})
	node := dbfx.Insert(t, "proposition_nodes", testutil.Cols{
		"workspace_id": testWorkspaceID, "project_id": project, "relation_type": "ROOT", "title": "Unlinked",
	})
	attachment := dbfx.Insert(t, "attachment", testutil.Cols{
		"workspace_id": testWorkspaceID, "uploader_type": "member", "uploader_id": testUserID,
		"filename": "evidence.txt", "url": "/uploads/evidence.txt", "content_type": "text/plain", "size_bytes": 12,
	})
	t.Cleanup(func() { dbfx.Exec(t, "DELETE FROM node_messages WHERE project_id = $1", project) })
	id := dbid.NewV7()
	body := map[string]any{"node_id": node, "message_id": uuidToString(id), "attachment_ids": []string{attachment}}
	attempt := func(status int) *testutil.Response {
		return testutil.Call(t, testHandler.CreatePropositionMessage, projectManagerRequest(http.MethodPost, project, "/steer", body)).Want(status)
	}
	for range 2 {
		var saved propositionMessageResponse
		attempt(http.StatusCreated).JSON(&saved)
		if saved.ID != id || len(saved.Attachments) != 1 || saved.Attachments[0].ID != attachment {
			t.Fatalf("unexpected attachment receipt: %+v", saved)
		}
	}
	body["message_id"] = uuidToString(dbid.NewV7())
	attempt(http.StatusBadRequest)
	var page propositionMessagesPage
	testutil.Call(t, testHandler.ListPropositionMessages,
		projectManagerRequest(http.MethodGet, project, "/messages?limit=60&node_id="+node, nil)).Want(http.StatusOK).JSON(&page)
	if len(page.Messages) != 1 || len(page.Messages[0].Attachments) != 1 || page.Messages[0].Attachments[0].ID != attachment {
		t.Fatalf("unexpected history after retry and rejected reuse: %+v", page.Messages)
	}
	testutil.Call(t, testHandler.CreatePropositionMessage,
		projectManagerRequest(http.MethodPost, project, "/steer", map[string]any{
			"node_id": node, "content": "Later message",
		})).Want(http.StatusCreated)
	testutil.Call(t, testHandler.ListPropositionMessages,
		projectManagerRequest(http.MethodGet, project, "/messages?limit=1&node_id="+node, nil)).Want(http.StatusOK).JSON(&page)
	if len(page.Messages) != 1 || page.NextCursor == "" || page.Floor == nil {
		t.Fatalf("unexpected paginated attachment conversation: %+v", page)
	}

}
