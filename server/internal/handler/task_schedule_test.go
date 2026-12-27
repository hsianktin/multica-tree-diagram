package handler

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestScheduleIssueDeferredUntilDue(t *testing.T) {
	if testHandler == nil {
		t.Skip("isolated database required")
	}
	ctx := context.Background()
	runtimeID := dbfx.Runtime(t, "schedule-runtime", testutil.Cols{"status": "online", "last_seen_at": time.Now()})
	agentID := dbfx.Agent(t, "schedule-agent", runtimeID)
	issueID := dbfx.Issue(t, "scheduled task")
	at := time.Now().Add(5 * time.Hour).Truncate(time.Second)
	req := withURLParam(newRequest("POST", "/api/issues/"+issueID+"/schedule", map[string]any{"agent_id": agentID, "run_at": at.Format(time.RFC3339)}), "id", issueID)
	var result struct {
		ID     string    `json:"id"`
		Status string    `json:"status"`
		RunAt  time.Time `json:"run_at"`
	}
	testutil.Call(t, testHandler.ScheduleIssue, req).Want(http.StatusAccepted).JSON(&result)
	if result.Status != "deferred" || !result.RunAt.Equal(at) {
		t.Fatalf("schedule=%+v", result)
	}
	task, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(result.ID))
	if err != nil {
		t.Fatal(err)
	}
	if task.AgentID != parseUUID(agentID) || !task.FireAt.Time.Equal(at) {
		t.Fatalf("task=%+v", task)
	}
	if task.OriginatorSource.String != "direct_human" || task.AccountableUserID != parseUUID(testUserID) {
		t.Fatalf("missing scheduler attribution")
	}
	rows, err := testHandler.Queries.PromoteDueDeferredTasksForRuntime(ctx, db.PromoteDueDeferredTasksForRuntimeParams{RuntimeID: parseUUID(runtimeID), RuntimeStaleSecs: 300})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatal("scheduled task promoted before due")
	}
	_, err = testPool.Exec(ctx, "UPDATE agent_task_queue SET fire_at=now()-interval '1 second' WHERE id=$1", task.ID)
	if err != nil {
		t.Fatal(err)
	}
	rows, err = testHandler.Queries.PromoteDueDeferredTasksForRuntime(ctx, db.PromoteDueDeferredTasksForRuntimeParams{RuntimeID: parseUUID(runtimeID), RuntimeStaleSecs: 300})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Status != "queued" {
		t.Fatalf("due task not promoted: %+v", rows)
	}
}

func TestScheduleIssueValidationAndAccess(t *testing.T) {
	if testHandler == nil {
		t.Skip("isolated database required")
	}
	runtimeID := dbfx.Runtime(t, "schedule-validation")
	agentID := dbfx.Agent(t, "schedule-private", runtimeID, testutil.Cols{"visibility": "private"})
	issueID := dbfx.Issue(t, "schedule validation")
	for _, at := range []string{"2020-01-01T00:00:00Z", "not-a-date"} {
		req := withURLParam(newRequest("POST", "/schedule", map[string]any{"agent_id": agentID, "run_at": at}), "id", issueID)
		testutil.Call(t, testHandler.ScheduleIssue, req).Want(http.StatusBadRequest)
	}
	issue, err := testHandler.Queries.GetIssue(context.Background(), parseUUID(issueID))
	if err != nil {
		t.Fatal(err)
	}
	_, err = testHandler.TaskService.ScheduleIssueTask(context.Background(), issue, parseUUID(agentID), parseUUID(testUserID), time.Now().Add(time.Hour), func(db.Agent) bool { return false })
	if err == nil {
		t.Fatal("private agent invocation bypassed")
	}
	var count int
	if err := testPool.QueryRow(context.Background(), "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", issue.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatal("validation/access denial created a task")
	}
}

func TestScheduleIssuePrivateAgentDenied(t *testing.T) {
	if testHandler == nil {
		t.Skip("isolated database required")
	}
	agentID, _, _ := privateAgentTestFixture(t)
	issueID := dbfx.Issue(t, "schedule private denial")
	req := withURLParam(newRequest("POST", "/schedule", map[string]any{"agent_id": agentID, "run_at": time.Now().Add(time.Hour).Format(time.RFC3339)}), "id", issueID)
	testutil.Call(t, testHandler.ScheduleIssue, req).Want(http.StatusForbidden)
}

func TestProviderLimitDurableRetry(t *testing.T) {
	if testHandler == nil {
		t.Skip("isolated database required")
	}
	for _, tc := range []struct {
		name, message, reason, status string
		attempt                       int
		wait                          time.Duration
	}{
		{"codex-usage", "You've hit your usage limit. Try again in 5 hours.", "agent_error.provider_quota_limit", "deferred", 1, 5 * time.Hour},
		{"claude-rate", "rate_limit", "agent_error.provider_capacity_or_rate_limit", "queued", 1, 0},
		{"rate-backoff", "API Error: 429 rate_limit_error", "agent_error.provider_capacity_or_rate_limit", "deferred", 2, 10 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			runtimeID := dbfx.Runtime(t, "retry-"+tc.name)
			agentID := dbfx.Agent(t, "retry-"+tc.name, runtimeID)
			issueID := dbfx.Issue(t, "retry-"+tc.name, testutil.Cols{"assignee_type": "agent", "assignee_id": agentID})
			parentID := dbfx.Task(t, agentID, testutil.Cols{"issue_id": issueID, "runtime_id": runtimeID, "status": "running", "attempt": tc.attempt, "max_attempts": 2, "session_id": "session-preserved", "work_dir": "/test/preserved"})
			before := time.Now()
			if _, err := testHandler.TaskService.FailTask(ctx, parseUUID(parentID), tc.message, "", "", "", tc.reason, false, "", ""); err != nil {
				t.Fatal(err)
			}
			rows, err := testHandler.Queries.ListTasksByIssue(ctx, parseUUID(issueID))
			if err != nil {
				t.Fatal(err)
			}
			var child *db.AgentTaskQueue
			for i := range rows {
				if rows[i].ParentTaskID == parseUUID(parentID) {
					child = &rows[i]
				}
			}
			if child == nil {
				t.Fatal("no durable retry child")
			}
			if child.Status != tc.status || child.SessionID.String != "session-preserved" || child.WorkDir.String != "/test/preserved" {
				t.Fatalf("continuity lost: %+v", child)
			}
			if tc.wait > 0 && child.FireAt.Time.Before(before.Add(tc.wait)) {
				t.Fatalf("retry fired too early: %s", child.FireAt.Time)
			}
		})
	}
}
