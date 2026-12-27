package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/go-chi/chi/v5"
)

// taskInputsFixture: an issue assigned to an agent whose run is in flight.
func taskInputsFixture(t *testing.T, label string) (agentID, issueID, runningID string) {
	t.Helper()
	ctx := context.Background()
	runtimeID := createClaimReclaimRuntime(t, ctx, label+" runtime")
	agentID, issueID = createClaimReclaimAgentAndIssue(t, ctx, runtimeID, label+" agent")
	if _, err := testPool.Exec(ctx, `UPDATE issue SET assignee_type = 'agent', assignee_id = $2 WHERE id = $1`, issueID, agentID); err != nil {
		t.Fatalf("assign issue: %v", err)
	}
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (agent_id, runtime_id, issue_id, status, priority, dispatched_at, started_at, created_at)
		VALUES ($1, $2, $3, 'running', 0, now() - interval '1 minute', now() - interval '1 minute', now() - interval '1 minute')
		RETURNING id
	`, agentID, runtimeID, issueID).Scan(&runningID); err != nil {
		t.Fatalf("insert running task: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE issue_id = $1`, issueID)
	})
	return
}

func postTaskInputComment(t *testing.T, issueID, content string) string {
	t.Helper()
	w := httptest.NewRecorder()
	req := newRequest("POST", "/api/issues/"+issueID+"/comments", map[string]any{"content": content})
	req = withURLParam(req, "id", issueID)
	testHandler.CreateComment(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("CreateComment: expected 201, got %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode comment: %v", err)
	}
	return body.ID
}

func inputsRequest(method, taskID, suffix string, body any) *http.Request {
	req := newDaemonTokenRequest(method, "/api/daemon/tasks/"+taskID+suffix, body, testWorkspaceID, "task-inputs-test")
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("taskId", taskID)
	return req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
}

func listTaskInputIDs(t *testing.T, taskID string) []string {
	t.Helper()
	w := httptest.NewRecorder()
	testHandler.ListTaskInputs(w, inputsRequest(http.MethodGet, taskID, "/inputs", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("ListTaskInputs: %d %s", w.Code, w.Body.String())
	}
	var body struct {
		Inputs []CoalescedCommentData `json:"inputs"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode inputs: %v", err)
	}
	var ids []string
	for _, in := range body.Inputs {
		ids = append(ids, in.ID)
	}
	return ids
}

func ackTaskInputs(t *testing.T, taskID string, ids ...string) (int, map[string]any) {
	t.Helper()
	w := httptest.NewRecorder()
	testHandler.AckTaskInputs(w, inputsRequest(http.MethodPost, taskID, "/inputs/ack", map[string]any{"comment_ids": ids}))
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return w.Code, body
}

func inputsTaskStatus(t *testing.T, taskID string) string {
	t.Helper()
	var s string
	if err := testPool.QueryRow(context.Background(), `SELECT status FROM agent_task_queue WHERE id = $1`, taskID).Scan(&s); err != nil {
		t.Fatalf("task status: %v", err)
	}
	return s
}

func queuedFollowUp(t *testing.T, issueID string) string {
	t.Helper()
	var id string
	_ = testPool.QueryRow(context.Background(), `SELECT id FROM agent_task_queue WHERE issue_id = $1 AND status = 'queued'`, issueID).Scan(&id)
	return id
}

func TestTaskInputs_CommentIsAppendedToRunningSession(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	agentID, issueID, runningID := taskInputsFixture(t, "task inputs append")

	commentID := postTaskInputComment(t, issueID, "also handle the edge case")
	followUp := queuedFollowUp(t, issueID)
	if followUp == "" {
		t.Fatal("comment on a busy agent queued no follow-up")
	}
	if got := listTaskInputIDs(t, runningID); !slices.Equal(got, []string{commentID}) {
		t.Fatalf("inputs = %v, want [%s]", got, commentID)
	}

	code, body := ackTaskInputs(t, runningID, commentID)
	if code != http.StatusOK {
		t.Fatalf("ack: %d %v", code, body)
	}
	if body["superseded_task_id"] != followUp {
		t.Fatalf("superseded_task_id = %v, want %s", body["superseded_task_id"], followUp)
	}
	if s := inputsTaskStatus(t, followUp); s != "cancelled" {
		t.Fatalf("follow-up status = %q, want cancelled", s)
	}
	if s := inputsTaskStatus(t, runningID); s != "running" {
		t.Fatalf("running task status = %q, want running", s)
	}
	if !slices.Contains(deliveredCommentIDsForTask(t, runningID), commentID) {
		t.Fatal("comment not in the running task's delivery receipt")
	}
	if got := listTaskInputIDs(t, runningID); len(got) != 0 {
		t.Fatalf("inputs after ack = %v, want none", got)
	}
	var n int
	testPool.QueryRow(context.Background(), `
		SELECT count(*) FROM comment_reaction WHERE comment_id = $1 AND actor_type = 'agent' AND actor_id = $2 AND emoji = '✅'
	`, commentID, agentID).Scan(&n)
	if n != 1 {
		t.Fatalf("delivery reactions = %d, want 1", n)
	}
}

func TestTaskInputs_PartialAckKeepsFollowUp(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	_, issueID, runningID := taskInputsFixture(t, "task inputs partial")

	first := postTaskInputComment(t, issueID, "first")
	second := postTaskInputComment(t, issueID, "second")
	followUp := queuedFollowUp(t, issueID)
	if got := listTaskInputIDs(t, runningID); !slices.Equal(got, []string{first, second}) {
		t.Fatalf("inputs = %v, want [%s %s]", got, first, second)
	}

	// Only the first went in (say the turn ended): the follow-up must survive
	// to carry the second.
	if code, body := ackTaskInputs(t, runningID, first); code != http.StatusOK || body["superseded_task_id"] != nil {
		t.Fatalf("ack first: %d %v", code, body)
	}
	if s := inputsTaskStatus(t, followUp); s != "queued" {
		t.Fatalf("follow-up status = %q, want queued", s)
	}
	if got := listTaskInputIDs(t, runningID); !slices.Equal(got, []string{second}) {
		t.Fatalf("inputs = %v, want [%s]", got, second)
	}
}

func TestTaskInputs_AckRejectsUnknownAndFinishedRuns(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	_, issueID, runningID := taskInputsFixture(t, "task inputs reject")
	commentID := postTaskInputComment(t, issueID, "hello")

	// A comment id that is not pending for this task is ignored.
	if _, body := ackTaskInputs(t, runningID, "00000000-0000-0000-0000-000000000001"); len(body["delivered"].([]any)) != 0 {
		t.Fatalf("unknown id acked: %v", body)
	}

	// Once the run has ended nothing is listed and the follow-up stays.
	testPool.Exec(context.Background(), `UPDATE agent_task_queue SET status = 'completed' WHERE id = $1`, runningID)
	if got := listTaskInputIDs(t, runningID); len(got) != 0 {
		t.Fatalf("inputs for finished run = %v", got)
	}
	if code, _ := ackTaskInputs(t, runningID, commentID); code != http.StatusOK {
		t.Fatalf("ack on finished run: %d", code)
	}
	if queuedFollowUp(t, issueID) == "" {
		t.Fatal("follow-up was cancelled for a finished run")
	}
}
