package handler

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestCommentInputSchedule(t *testing.T) {
	if testHandler == nil {
		t.Skip("isolated database required")
	}
	ctx := context.Background()
	runtimeID := dbfx.Runtime(t, "comment-schedule-runtime")
	agentID := dbfx.Agent(t, "Scheduled agent", runtimeID)
	issueID := dbfx.Issue(t, "Scheduled comment", testutil.Cols{"assignee_type": "agent", "assignee_id": agentID})
	runningID := dbfx.Task(t, agentID, testutil.Cols{"runtime_id": runtimeID, "issue_id": issueID, "status": "running"})
	content := fmt.Sprintf("[@Scheduled agent](mention://agent/%s) #+5h inspect this later", agentID)
	var preview CommentTriggerPreviewResponse
	req := withURLParam(newRequest("POST", "/preview", map[string]any{"content": content}), "id", issueID)
	testutil.Call(t, testHandler.PreviewCommentTriggers, req).Want(200).JSON(&preview)
	if len(preview.Agents) != 1 || preview.Agents[0].RunAt == nil {
		t.Fatalf("missing scheduled preview: %+v", preview)
	}
	var posted CommentResponse
	req = withURLParam(newRequest("POST", "/comments", map[string]any{"content": content}), "id", issueID)
	testutil.Call(t, testHandler.CreateComment, req).Want(201).JSON(&posted)
	rows, err := testHandler.Queries.ListTasksByIssue(ctx, parseUUID(issueID))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("expected original run and one deferred task: %d", len(rows))
	}
	var scheduled db.AgentTaskQueue
	for _, row := range rows {
		if row.ID != parseUUID(runningID) {
			scheduled = row
		}
	}
	if scheduled.Status != "deferred" || scheduled.TriggerCommentID != parseUUID(posted.ID) || scheduled.FireAt.Time.Before(time.Now().Add(5*time.Hour-time.Minute)) {
		t.Fatalf("invalid deferred task: %+v", scheduled)
	}
	running, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(runningID))
	if err != nil {
		t.Fatal(err)
	}
	if running.TriggerCommentID.Valid || len(running.CoalescedCommentIds) > 0 {
		t.Fatal("delayed comment leaked into running input")
	}
	testHandler.reconcileCommentsOnCompletion(ctx, &running)
	rows, _ = testHandler.Queries.ListTasksByIssue(ctx, parseUUID(issueID))
	if len(rows) != 2 {
		t.Fatal("completion reconcile duplicated delayed input")
	}
	req = withURLParam(newRequest("PUT", "/comments", map[string]any{"content": fmt.Sprintf("[@Scheduled agent](mention://agent/%s) #+6h updated", agentID)}), "commentId", posted.ID)
	testutil.Call(t, testHandler.UpdateComment, req).Want(200)
	old, _ := testHandler.Queries.GetAgentTask(ctx, scheduled.ID)
	if old.Status != "cancelled" {
		t.Fatal("editing did not cancel old schedule")
	}
	req = withURLParam(newRequest("DELETE", "/comments", nil), "commentId", posted.ID)
	testutil.Call(t, testHandler.DeleteComment, req).Want(204)
	rows, _ = testHandler.Queries.ListTasksByIssue(ctx, parseUUID(issueID))
	for _, row := range rows {
		if row.Status == "deferred" {
			t.Fatal("deleted comment retained a schedule")
		}
	}
}

func TestInvalidCommentScheduleDoesNotSend(t *testing.T) {
	if testHandler == nil {
		t.Skip("isolated database required")
	}
	runtimeID := dbfx.Runtime(t, "bad-schedule")
	agentID := dbfx.Agent(t, "Agent", runtimeID)
	issueID := dbfx.Issue(t, "bad schedule")
	for _, suffix := range []string{"#+", "#+invalid", "#2020-01-01T00:00:00Z"} {
		content := fmt.Sprintf("[@Agent](mention://agent/%s) %s task", agentID, suffix)
		req := withURLParam(newRequest("POST", "/comments", map[string]any{"content": content}), "id", issueID)
		testutil.Call(t, testHandler.CreateComment, req).Want(http.StatusBadRequest)
	}
	rows, _ := testHandler.Queries.ListTasksByIssue(context.Background(), parseUUID(issueID))
	if len(rows) != 0 {
		t.Fatal("invalid schedule dispatched")
	}
}

func TestIssueDescriptionInputSchedule(t *testing.T) {
	if testHandler == nil {
		t.Skip("isolated database required")
	}
	ctx := context.Background()
	runtimeID := dbfx.Runtime(t, "description-schedule")
	agentID := dbfx.Agent(t, "Description agent", runtimeID)
	description := fmt.Sprintf("[@Description agent](mention://agent/%s) #+5h review the issue", agentID)
	var created IssueResponse
	req := newRequest("POST", "/api/issues", map[string]any{"title": "Description schedule " + agentID, "description": description, "assignee_type": "agent", "assignee_id": agentID})
	testutil.Call(t, testHandler.CreateIssue, req).Want(201).JSON(&created)
	t.Cleanup(func() {
		testPool.Exec(context.Background(), "DELETE FROM agent_task_queue WHERE issue_id=$1", created.ID)
		testPool.Exec(context.Background(), "DELETE FROM issue WHERE id=$1", created.ID)
	})
	rows, err := testHandler.Queries.ListTasksByIssue(ctx, parseUUID(created.ID))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Status != "deferred" {
		t.Fatalf("description schedule started immediately or missing: %+v", rows)
	}
	first := rows[0]
	req = withURLParam(newRequest("PUT", "/issue", map[string]any{"description": description + " with more detail"}), "id", created.ID)
	testutil.Call(t, testHandler.UpdateIssue, req).Want(200)
	rows, _ = testHandler.Queries.ListTasksByIssue(ctx, parseUUID(created.ID))
	if len(rows) != 1 || !rows[0].FireAt.Time.Equal(first.FireAt.Time) {
		t.Fatal("autosave changed the scheduled time")
	}
	req = withURLParam(newRequest("PUT", "/issue", map[string]any{"description": "No scheduled input now"}), "id", created.ID)
	testutil.Call(t, testHandler.UpdateIssue, req).Want(200)
	old, _ := testHandler.Queries.GetAgentTask(ctx, first.ID)
	if old.Status != "cancelled" {
		t.Fatal("removing description directive did not cancel pending task")
	}
}

func TestDescriptionEditKeepsScheduledComment(t *testing.T) {
	if testHandler == nil {
		t.Skip("isolated database required")
	}
	runtimeID := dbfx.Runtime(t, "independent-inputs")
	agentID := dbfx.Agent(t, "Independent", runtimeID)
	mention := fmt.Sprintf("[@Independent](mention://agent/%s) #+5h", agentID)
	issueID := dbfx.Issue(t, "independent input sources", testutil.Cols{"description": mention})
	var comment CommentResponse
	req := withURLParam(newRequest("POST", "/comments", map[string]any{"content": descriptionSchedulePrefix + mention}), "id", issueID)
	testutil.Call(t, testHandler.CreateComment, req).Want(201).JSON(&comment)
	req = withURLParam(newRequest("PUT", "/issue", map[string]any{"description": "removed description directive"}), "id", issueID)
	testutil.Call(t, testHandler.UpdateIssue, req).Want(200)
	rows, err := testHandler.Queries.ListTasksByIssue(context.Background(), parseUUID(issueID))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Status != "deferred" || rows[0].TriggerCommentID != parseUUID(comment.ID) {
		t.Fatalf("description edit cancelled independent comment schedule: %+v", rows)
	}
}
