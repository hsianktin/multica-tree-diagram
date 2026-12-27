package handler

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// computeCallbackScene is a coordinator delegating a child issue to a worker
// whose task submitted a durable compute job:
//
//	coordinator task (parent issue) → worker task S (child issue) → job
type computeCallbackScene struct {
	runtimeID, coordinatorID, workerID, workerName string
	parentIssueID, childIssueID                    string
	coordinatorTaskID, submitTaskID                string
}

func newComputeCallbackScene(t *testing.T) computeCallbackScene {
	t.Helper()
	s := computeCallbackScene{workerName: "compute fixture worker"}
	s.runtimeID = dbfx.Runtime(t, "compute callback runtime", testutil.Cols{"daemon_id": "daemon-compute-cc", "runtime_mode": "local"})
	s.coordinatorID = dbfx.Agent(t, "compute fixture coordinator", s.runtimeID)
	s.workerID = dbfx.Agent(t, s.workerName, s.runtimeID)
	s.parentIssueID = dbfx.Issue(t, "compute callback parent", testutil.Cols{"status": "in_progress", "assignee_type": "agent", "assignee_id": s.coordinatorID})
	s.childIssueID = dbfx.Issue(t, "compute callback child", testutil.Cols{"status": "in_progress", "assignee_type": "agent", "assignee_id": s.workerID, "parent_issue_id": s.parentIssueID})
	s.coordinatorTaskID = dbfx.Task(t, s.coordinatorID, testutil.Cols{
		"runtime_id": s.runtimeID, "issue_id": s.parentIssueID, "status": "completed",
		"originator_user_id": testUserID, "accountable_user_id": testUserID, "originator_source": "direct_human",
	})
	s.submitTaskID = dbfx.Task(t, s.workerID, testutil.Cols{
		"runtime_id": s.runtimeID, "issue_id": s.childIssueID, "status": "completed",
		"originator_user_id": testUserID, "accountable_user_id": testUserID, "originator_source": "delegation",
		"delegated_from_task_id": s.coordinatorTaskID,
	})
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id IN ($1, $2)`, s.parentIssueID, s.childIssueID)
	dbfx.Cleanup(t, `DELETE FROM comment WHERE issue_id IN ($1, $2)`, s.parentIssueID, s.childIssueID)
	return s
}

func computeCallbackReq(taskID string, body map[string]any) *http.Request {
	return testutil.WithURLParams(newRequest(http.MethodPost, "/api/daemon/tasks/"+taskID+"/compute-callback", body), "taskId", taskID)
}

func TestComputeCallbackRequiresSupervisorAgentAndRuntimeOwnership(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	s := newComputeCallbackScene(t)
	body := map[string]any{"daemon_id": "daemon-compute-cc", "content": "done", "wake_agent": true}

	// Without a compute-supervisor agent the daemon keeps the callback
	// pending (409) rather than posting under another identity.
	testutil.Call(t, testHandler.PostComputeCallback, computeCallbackReq(s.submitTaskID, body)).Want(http.StatusConflict)

	supervisorID := dbfx.Agent(t, ComputeSupervisorAgentName, s.runtimeID)
	_ = supervisorID
	// A daemon that does not run the task's runtime is refused.
	wrong := map[string]any{"daemon_id": "some-other-daemon", "content": "done", "wake_agent": true}
	testutil.Call(t, testHandler.PostComputeCallback, computeCallbackReq(s.submitTaskID, wrong)).Want(http.StatusForbidden)
	missing := map[string]any{"content": "done"}
	testutil.Call(t, testHandler.PostComputeCallback, computeCallbackReq(s.submitTaskID, missing)).Want(http.StatusForbidden)
	empty := map[string]any{"daemon_id": "daemon-compute-cc", "content": "  "}
	testutil.Call(t, testHandler.PostComputeCallback, computeCallbackReq(s.submitTaskID, empty)).Want(http.StatusBadRequest)
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id = $1`, s.childIssueID); n != 0 {
		t.Fatalf("refused callbacks wrote %d comments", n)
	}
}

func TestComputeCallbackAuthoredBySupervisorWithLineageAndRecovery(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	s := newComputeCallbackScene(t)
	supervisorID := dbfx.Agent(t, ComputeSupervisorAgentName, s.runtimeID)

	var resp computeCallbackResponse
	testutil.Call(t, testHandler.PostComputeCallback, computeCallbackReq(s.submitTaskID, map[string]any{
		"daemon_id":  "daemon-compute-cc",
		"content":    "Durable computation `sim` (`job-1`, production run) succeeded.",
		"wake_agent": true,
	})).Want(http.StatusCreated).JSON(&resp)

	// (1) authored by compute-supervisor, (2) mention label is the real name.
	if resp.AuthorAgentID != supervisorID || resp.OwnerAgentName != s.workerName {
		t.Fatalf("response = %+v", resp)
	}
	var authorType, authorID, content, sourceTask string
	dbfx.QueryRow(t, `SELECT author_type, author_id::text, content, source_task_id::text FROM comment WHERE id = $1`, resp.CommentID).Scan(&authorType, &authorID, &content, &sourceTask)
	if authorType != "agent" || authorID != supervisorID || sourceTask != s.submitTaskID {
		t.Fatalf("comment author=%s/%s source_task=%s", authorType, authorID, sourceTask)
	}
	wantMention := "[@" + s.workerName + "](mention://agent/" + s.workerID + ") "
	if !strings.HasPrefix(content, wantMention) || strings.Contains(content, "Owning agent") {
		t.Fatalf("content = %q, want prefix %q", content, wantMention)
	}

	// (3) the woken run carries delegation lineage back to the submitter.
	var wokenID, delegatedFrom, source string
	dbfx.QueryRow(t, `
		SELECT id::text, COALESCE(delegated_from_task_id::text, ''), COALESCE(originator_source, '')
		FROM agent_task_queue
		WHERE agent_id = $1 AND issue_id = $2 AND status = 'queued' AND trigger_comment_id = $3`,
		s.workerID, s.childIssueID, resp.CommentID).Scan(&wokenID, &delegatedFrom, &source)
	if delegatedFrom != s.submitTaskID || source == "direct_human" {
		t.Fatalf("woken task delegated_from=%q source=%q, want delegation from %s", delegatedFrom, source, s.submitTaskID)
	}

	// (4) a final failure of the woken run reaches the coordinator through
	// the delegated-failure recovery path, climbing past the worker's own
	// earlier task.
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'running', started_at = now(), dispatched_at = now(), attempt = max_attempts WHERE id = $1`, wokenID)
	if _, err := testHandler.TaskService.FailTask(ctx, parseUUID(wokenID), "follow-up crashed", "", "", "", "agent_error.process_failure", false, "", ""); err != nil {
		t.Fatalf("FailTask: %v", err)
	}
	retries := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE parent_task_id = $1`, wokenID)
	if retries != 0 {
		t.Fatalf("failure scheduled %d automatic retries; the fixture must be a final failure", retries)
	}
	recovery := dbfx.Count(t, `
		SELECT count(*) FROM comment
		WHERE issue_id = $1 AND author_type = 'system' AND type = 'progress_update' AND source_task_id = $2`,
		s.parentIssueID, wokenID)
	if recovery != 1 {
		t.Fatalf("recovery comments on the coordinator's issue = %d, want 1", recovery)
	}
	woke := dbfx.Count(t, `
		SELECT count(*) FROM agent_task_queue
		WHERE agent_id = $1 AND issue_id = $2 AND status IN ('queued', 'dispatched', 'running')`,
		s.coordinatorID, s.parentIssueID)
	if woke != 1 {
		t.Fatalf("coordinator wake tasks = %d, want 1", woke)
	}
}

func TestComputeCallbackMentionLabel(t *testing.T) {
	if got := computeCallbackMention("pi [research]", "a1"); got != "[@pi research](mention://agent/a1)" {
		t.Fatalf("label = %q", got)
	}
	if got := computeCallbackMention("  ", "a1"); got != "[@a1](mention://agent/a1)" {
		t.Fatalf("fallback = %q", got)
	}
}
