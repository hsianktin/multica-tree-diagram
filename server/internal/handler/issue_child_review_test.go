package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestEnteredReview(t *testing.T) {
	cases := []struct {
		prev, now string
		want      bool
	}{
		{"in_progress", "in_review", true},
		{"todo", "in_review", true},
		{"done", "in_review", true}, // reopened for another review round
		{"in_review", "in_review", false},
		{"in_progress", "done", false},
		{"in_review", "in_progress", false},
	}
	for _, c := range cases {
		if got := enteredReview(c.prev, c.now); got != c.want {
			t.Errorf("enteredReview(%q, %q) = %v, want %v", c.prev, c.now, got, c.want)
		}
	}
}

func TestParentAcceptsReviewWake(t *testing.T) {
	agent := pgtype.Text{String: "agent", Valid: true}
	squad := pgtype.Text{String: "squad", Valid: true}
	member := pgtype.Text{String: "member", Valid: true}
	none := pgtype.Text{}
	cases := []struct {
		status   string
		assignee pgtype.Text
		want     bool
	}{
		{"in_progress", agent, true},
		{"in_progress", squad, true},
		{"todo", squad, true},
		{"blocked", agent, true},
		{"in_progress", member, false},
		{"in_progress", none, false},
		{"backlog", squad, false},
		{"done", agent, false},
		{"cancelled", agent, false},
	}
	for _, c := range cases {
		if got := parentAcceptsReviewWake(c.status, c.assignee); got != c.want {
			t.Errorf("parentAcceptsReviewWake(%q, %q) = %v, want %v", c.status, c.assignee.String, got, c.want)
		}
	}
}

func handlerTestAgentID(t *testing.T) string {
	t.Helper()
	var agentID string
	if err := testPool.QueryRow(context.Background(),
		`SELECT id FROM agent WHERE workspace_id = $1 AND name = $2`,
		testWorkspaceID, "Handler Test Agent",
	).Scan(&agentID); err != nil {
		t.Fatalf("locate test agent: %v", err)
	}
	return agentID
}

func cleanupTasksOn(t *testing.T, issueIDs ...string) {
	t.Cleanup(func() {
		for _, id := range issueIDs {
			testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE issue_id = $1`, id)
		}
	})
}

// A worker delivering its sub-issue (→ in_review) wakes the parent's agent
// assignee with one system comment that names the child and mentions the agent.
func TestChildReviewWakesParentAgent(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newChildDoneFixture(t, "in_progress")
	agentID := handlerTestAgentID(t)
	setIssueAssigneeDirect(t, fx.parent.ID, "agent", agentID)
	cleanupTasksOn(t, fx.parent.ID)

	updateChildStatus(t, fx.child.ID, "in_review")

	content := parentSystemCommentContent(t, fx.parent.ID)
	for _, want := range []string{"mention://agent/" + agentID, "mention://issue/" + fx.child.ID, fx.child.Identifier, "ready for review"} {
		if !strings.Contains(content, want) {
			t.Errorf("expected %q in system comment, got: %s", want, content)
		}
	}
	if got := countPendingTasksForAgent(t, fx.parent.ID, agentID); got != 1 {
		t.Errorf("expected 1 pending task for parent agent, got %d", got)
	}
}

// The squad branch wakes the leader with a leader-role task on the parent.
func TestChildReviewWakesParentSquadLeader(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newChildDoneFixture(t, "in_progress")
	sq := newSquadCommentTriggerFixture(t)
	setIssueAssigneeDirect(t, fx.parent.ID, "squad", sq.SquadID)
	cleanupTasksOn(t, fx.parent.ID)

	updateChildStatus(t, fx.child.ID, "in_review")

	content := parentSystemCommentContent(t, fx.parent.ID)
	if !strings.Contains(content, "mention://squad/"+sq.SquadID) {
		t.Errorf("expected squad mention in system comment, got: %s", content)
	}
	if got := countPendingTasksForAgent(t, fx.parent.ID, sq.LeaderID); got != 1 {
		t.Errorf("expected 1 pending leader task for parent squad, got %d", got)
	}
	var isLeader bool
	if err := testPool.QueryRow(context.Background(),
		`SELECT bool_or(is_leader_task) FROM agent_task_queue WHERE issue_id = $1 AND agent_id = $2`,
		fx.parent.ID, sq.LeaderID,
	).Scan(&isLeader); err != nil {
		t.Fatalf("read leader flag: %v", err)
	}
	if !isLeader {
		t.Errorf("expected the parent wake to be a leader task")
	}
}

// Re-saving in_review is not a transition; a send-back and second delivery is.
func TestChildReviewFiresOncePerDelivery(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newChildDoneFixture(t, "in_progress")
	setIssueAssigneeDirect(t, fx.parent.ID, "agent", handlerTestAgentID(t))
	cleanupTasksOn(t, fx.parent.ID)

	updateChildStatus(t, fx.child.ID, "in_review")
	updateChildStatus(t, fx.child.ID, "in_review")
	if got := countSystemCommentsOn(t, fx.parent.ID); got != 1 {
		t.Fatalf("after repeat save: expected 1 system comment, got %d", got)
	}

	updateChildStatus(t, fx.child.ID, "in_progress") // sent back
	updateChildStatus(t, fx.child.ID, "in_review")   // delivered again
	if got := countSystemCommentsOn(t, fx.parent.ID); got != 2 {
		t.Fatalf("after second delivery: expected 2 system comments, got %d", got)
	}
}

// Parents that must stay inert: parked in backlog, owned by a human, unassigned.
func TestChildReviewSkippedForInertParents(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	agentID := handlerTestAgentID(t)

	t.Run("backlog parent", func(t *testing.T) {
		fx := newChildDoneFixture(t, "backlog")
		setIssueAssigneeDirect(t, fx.parent.ID, "agent", agentID)
		cleanupTasksOn(t, fx.parent.ID)
		updateChildStatus(t, fx.child.ID, "in_review")
		if got := countSystemCommentsOn(t, fx.parent.ID); got != 0 {
			t.Errorf("backlog parent: expected 0 system comments, got %d", got)
		}
		if got := countPendingTasksForAgent(t, fx.parent.ID, agentID); got != 0 {
			t.Errorf("backlog parent: expected 0 tasks, got %d", got)
		}
	})

	t.Run("member parent", func(t *testing.T) {
		fx := newChildDoneFixture(t, "in_progress")
		var userID string
		if err := testPool.QueryRow(context.Background(),
			`SELECT user_id FROM member WHERE workspace_id = $1 LIMIT 1`, testWorkspaceID,
		).Scan(&userID); err != nil {
			t.Fatalf("locate member: %v", err)
		}
		setIssueAssigneeDirect(t, fx.parent.ID, "member", userID)
		updateChildStatus(t, fx.child.ID, "in_review")
		if got := countSystemCommentsOn(t, fx.parent.ID); got != 0 {
			t.Errorf("member parent: expected 0 system comments, got %d", got)
		}
	})

	t.Run("unassigned parent", func(t *testing.T) {
		fx := newChildDoneFixture(t, "in_progress")
		updateChildStatus(t, fx.child.ID, "in_review")
		if got := countSystemCommentsOn(t, fx.parent.ID); got != 0 {
			t.Errorf("unassigned parent: expected 0 system comments, got %d", got)
		}
	})
}

// insertRunningTask seeds a running task for agentID on issueID and returns its id.
func insertRunningTask(t *testing.T, agentID, issueID string) string {
	t.Helper()
	var taskID string
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO agent_task_queue (agent_id, issue_id, runtime_id, status, started_at, created_at)
		SELECT id, $2, runtime_id, 'running', now(), now() FROM agent WHERE id = $1
		RETURNING id`, agentID, issueID,
	).Scan(&taskID); err != nil {
		t.Fatalf("insert running task: %v", err)
	}
	return taskID
}

func updateChildStatusAsAgentTask(t *testing.T, childID, status, agentID, taskID string) {
	t.Helper()
	w := httptest.NewRecorder()
	req := newRequest("PUT", "/api/issues/"+childID, map[string]any{"status": status})
	req = withURLParam(req, "id", childID)
	req.Header.Set("X-Agent-ID", agentID)
	req.Header.Set("X-Task-ID", taskID)
	testHandler.UpdateIssue(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("UpdateIssue as agent task: expected 200, got %d: %s", w.Code, w.Body.String())
	}
}

// The parent's own agent moving a child from inside its PARENT run already
// knows; no comment and no extra run.
func TestChildReviewSkipsParentAssigneeActingOnParent(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newChildDoneFixture(t, "in_progress")
	agentID := handlerTestAgentID(t)
	setIssueAssigneeDirect(t, fx.parent.ID, "agent", agentID)
	cleanupTasksOn(t, fx.parent.ID)
	taskID := insertRunningTask(t, agentID, fx.parent.ID)

	updateChildStatusAsAgentTask(t, fx.child.ID, "in_review", agentID, taskID)

	if got := countSystemCommentsOn(t, fx.parent.ID); got != 0 {
		t.Errorf("self-loop: expected 0 system comments, got %d", got)
	}
	if got := countPendingTasksForAgent(t, fx.parent.ID, agentID); got != 1 {
		t.Errorf("self-loop: expected only the seeded running task, got %d", got)
	}
}

// The same agent finishing its run on the CHILD is a serial handoff and must
// wake it on the parent (the lone-agent pattern, as on the child-done path).
func TestChildReviewFiresForSameAgentFinishingChild(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newChildDoneFixture(t, "in_progress")
	agentID := handlerTestAgentID(t)
	setIssueAssigneeDirect(t, fx.parent.ID, "agent", agentID)
	setIssueAssigneeDirect(t, fx.child.ID, "agent", agentID)
	cleanupTasksOn(t, fx.parent.ID, fx.child.ID)
	taskID := insertRunningTask(t, agentID, fx.child.ID)

	updateChildStatusAsAgentTask(t, fx.child.ID, "in_review", agentID, taskID)

	if got := countSystemCommentsOn(t, fx.parent.ID); got != 1 {
		t.Fatalf("expected 1 system comment on parent, got %d", got)
	}
	if got := countPendingTasksForAgent(t, fx.parent.ID, agentID); got != 1 {
		t.Errorf("expected 1 pending task on parent, got %d", got)
	}
}
