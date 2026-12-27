package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/middleware"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// interventionFixture: a running task of an agent on an issue, with a session.
func interventionFixture(t *testing.T, label string) (issueID, taskID string) {
	t.Helper()
	_, issueID, taskID = taskInputsFixture(t, label)
	if _, err := testPool.Exec(context.Background(), `UPDATE agent_task_queue SET session_id = 'sess-live' WHERE id = $1`, taskID); err != nil {
		t.Fatalf("set session: %v", err)
	}
	return issueID, taskID
}

func memberInterventionRequest(t *testing.T, method, taskID string, body any) *http.Request {
	t.Helper()
	req := newRequest(method, "/api/tasks/"+taskID+"/interventions", body)
	return withChatTestWorkspaceCtx(t, withURLParam(req, "taskId", taskID))
}

func createIntervention(t *testing.T, taskID string, body any) (int, TaskInterventionResponse) {
	t.Helper()
	w := httptest.NewRecorder()
	testHandler.CreateTaskIntervention(w, memberInterventionRequest(t, http.MethodPost, taskID, body))
	var iv TaskInterventionResponse
	_ = json.Unmarshal(w.Body.Bytes(), &iv)
	return w.Code, iv
}

func listInterventionsAsMember(t *testing.T, taskID string) []TaskInterventionResponse {
	t.Helper()
	w := httptest.NewRecorder()
	testHandler.ListTaskInterventions(w, memberInterventionRequest(t, http.MethodGet, taskID, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("ListTaskInterventions: %d %s", w.Code, w.Body.String())
	}
	var body struct {
		Interventions []TaskInterventionResponse `json:"interventions"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return body.Interventions
}

func listPendingInterventions(t *testing.T, taskID string) []TaskInterventionResponse {
	t.Helper()
	w := httptest.NewRecorder()
	testHandler.ListPendingTaskInterventions(w, inputsRequest(http.MethodGet, taskID, "/interventions", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("ListPendingTaskInterventions: %d %s", w.Code, w.Body.String())
	}
	var body struct {
		Interventions []TaskInterventionResponse `json:"interventions"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return body.Interventions
}

func reportInterventionResult(t *testing.T, taskID, ivID string, body any) (int, TaskInterventionResponse) {
	t.Helper()
	req := newDaemonTokenRequest(http.MethodPost, "/api/daemon/tasks/"+taskID+"/interventions/"+ivID+"/result", body, testWorkspaceID, "task-interventions-test")
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("taskId", taskID)
	rctx.URLParams.Add("id", ivID)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	w := httptest.NewRecorder()
	testHandler.ReportTaskInterventionResult(w, req)
	var iv TaskInterventionResponse
	_ = json.Unmarshal(w.Body.Bytes(), &iv)
	return w.Code, iv
}

func countTasksOnIssue(t *testing.T, issueID string) int {
	t.Helper()
	var n int
	if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issueID).Scan(&n); err != nil {
		t.Fatalf("count tasks: %v", err)
	}
	return n
}

func TestTaskIntervention_RecordDeliverAudit(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	issueID, taskID := interventionFixture(t, "intervention deliver")
	tasksBefore := countTasksOnIssue(t, issueID)

	code, input := createIntervention(t, taskID, map[string]any{"kind": "input", "content": "check the logs too"})
	if code != http.StatusCreated {
		t.Fatalf("create input: %d", code)
	}
	if input.Status != "pending" || input.ActorType != "member" || input.ActorID != testUserID ||
		input.SessionID == nil || *input.SessionID != "sess-live" || input.IssueID == nil || *input.IssueID != issueID {
		t.Fatalf("recorded input = %+v", input)
	}
	code, stop := createIntervention(t, taskID, map[string]any{"kind": "interrupt"})
	if code != http.StatusCreated || stop.Kind != "interrupt" || stop.Content != "" {
		t.Fatalf("create interrupt: %d %+v", code, stop)
	}
	if n := countTasksOnIssue(t, issueID); n != tasksBefore {
		t.Fatalf("an intervention enqueued work: %d tasks, want %d", n, tasksBefore)
	}

	pending := listPendingInterventions(t, taskID)
	if len(pending) != 2 || pending[0].ID != input.ID || pending[1].ID != stop.ID {
		t.Fatalf("pending = %+v, want [input, interrupt]", pending)
	}

	if code, iv := reportInterventionResult(t, taskID, input.ID, map[string]any{"status": "delivered"}); code != http.StatusOK || iv.Status != "delivered" || iv.DeliveredAt == nil {
		t.Fatalf("report delivered: %d %+v", code, iv)
	}
	if code, iv := reportInterventionResult(t, taskID, stop.ID, map[string]any{"status": "failed", "error": "agent backend does not support interrupt"}); code != http.StatusOK || iv.Status != "failed" || iv.Error == nil {
		t.Fatalf("report failed: %d %+v", code, iv)
	}
	// Resolved once only.
	if code, _ := reportInterventionResult(t, taskID, input.ID, map[string]any{"status": "failed"}); code != http.StatusConflict {
		t.Fatalf("second report: %d, want 409", code)
	}
	if got := listPendingInterventions(t, taskID); len(got) != 0 {
		t.Fatalf("pending after delivery = %+v", got)
	}

	w := httptest.NewRecorder()
	testHandler.ListTaskInterventions(w, memberInterventionRequest(t, http.MethodGet, taskID, nil))
	var withTask struct {
		Task map[string]any `json:"task"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &withTask)
	if withTask.Task["status"] != "running" || withTask.Task["session_id"] != "sess-live" ||
		withTask.Task["issue_identifier"] == nil || withTask.Task["agent_name"] == "" {
		t.Fatalf("task summary = %v", withTask.Task)
	}

	log := listInterventionsAsMember(t, taskID)
	if len(log) != 2 || log[0].Status != "delivered" || log[1].Status != "failed" || *log[1].Error != "agent backend does not support interrupt" {
		t.Fatalf("audit log = %+v", log)
	}
}

func TestTaskIntervention_RejectsNotRunningAndBadInput(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	issueID, taskID := interventionFixture(t, "intervention reject")

	for _, body := range []map[string]any{
		{"kind": "input", "content": "   "},
		{"kind": "shout", "content": "x"},
	} {
		if code, _ := createIntervention(t, taskID, body); code != http.StatusBadRequest {
			t.Fatalf("create %v: %d, want 400", body, code)
		}
	}

	testPool.Exec(context.Background(), `UPDATE agent_task_queue SET status = 'completed' WHERE id = $1`, taskID)
	tasksBefore := countTasksOnIssue(t, issueID)
	w := httptest.NewRecorder()
	testHandler.CreateTaskIntervention(w, memberInterventionRequest(t, http.MethodPost, taskID, map[string]any{"kind": "input", "content": "hello"}))
	if w.Code != http.StatusConflict {
		t.Fatalf("create on finished run: %d %s, want 409", w.Code, w.Body.String())
	}
	var errBody map[string]string
	_ = json.Unmarshal(w.Body.Bytes(), &errBody)
	if errBody["error"] != "task is not running" {
		t.Fatalf("error body = %v", errBody)
	}
	if got := listInterventionsAsMember(t, taskID); len(got) != 0 {
		t.Fatalf("a refused intervention was recorded: %+v", got)
	}
	if n := countTasksOnIssue(t, issueID); n != tasksBefore {
		t.Fatalf("a refused intervention enqueued work: %d tasks, want %d", n, tasksBefore)
	}
}

func TestTaskIntervention_PendingExpiresWhenRunEnds(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	_, taskID := interventionFixture(t, "intervention expire")
	if code, _ := createIntervention(t, taskID, map[string]any{"kind": "input", "content": "late"}); code != http.StatusCreated {
		t.Fatalf("create: %d", code)
	}
	testPool.Exec(context.Background(), `UPDATE agent_task_queue SET status = 'completed' WHERE id = $1`, taskID)

	if got := listPendingInterventions(t, taskID); len(got) != 0 {
		t.Fatalf("daemon sees pending rows of a finished run: %+v", got)
	}
	log := listInterventionsAsMember(t, taskID)
	if len(log) != 1 || log[0].Status != "expired" || log[0].Error == nil || *log[0].Error != "run ended before delivery" {
		t.Fatalf("audit log = %+v", log)
	}
	if code, _ := reportInterventionResult(t, taskID, log[0].ID, map[string]any{"status": "delivered"}); code != http.StatusConflict {
		t.Fatalf("report on expired: %d, want 409", code)
	}
}

func TestTaskIntervention_OtherWorkspaceIsNotFound(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	_, taskID := interventionFixture(t, "intervention workspace")
	// The caller acts in another workspace: the task does not exist for them.
	req := withURLParam(newRequest(http.MethodPost, "/api/tasks/"+taskID+"/interventions", map[string]any{"kind": "interrupt"}), "taskId", taskID)
	req = req.WithContext(middleware.SetMemberContext(req.Context(), "00000000-0000-0000-0000-0000000000aa", db.Member{Role: "owner"}))
	w := httptest.NewRecorder()
	testHandler.CreateTaskIntervention(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("create from another workspace: %d, want 404", w.Code)
	}
}

// interventionAs sends a create and a list for taskID as userID (a member of
// the test workspace) and returns both status codes.
func interventionAs(t *testing.T, userID, taskID string) (createCode, listCode int) {
	t.Helper()
	post := withChatTestWorkspaceCtx(t, withURLParam(newRequestAs(userID, http.MethodPost, "/api/tasks/"+taskID+"/interventions", map[string]any{"kind": "interrupt"}), "taskId", taskID))
	w := httptest.NewRecorder()
	testHandler.CreateTaskIntervention(w, post)
	get := withChatTestWorkspaceCtx(t, withURLParam(newRequestAs(userID, http.MethodGet, "/api/tasks/"+taskID+"/interventions", nil), "taskId", taskID))
	w2 := httptest.NewRecorder()
	testHandler.ListTaskInterventions(w2, get)
	return w.Code, w2.Code
}

func TestTaskIntervention_ChatTaskIsPrivateToItsCreator(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	runtimeID := createClaimReclaimRuntime(t, ctx, "intervention chat runtime")
	agentID, _ := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, "intervention chat agent")
	var sessionID, taskID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO chat_session (workspace_id, agent_id, creator_id, title, status)
		VALUES ($1, $2, $3, 'intervention chat', 'active') RETURNING id
	`, testWorkspaceID, agentID, testUserID).Scan(&sessionID); err != nil {
		t.Fatalf("seed chat session: %v", err)
	}
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (agent_id, runtime_id, chat_session_id, status, priority, dispatched_at, started_at)
		VALUES ($1, $2, $3, 'running', 0, now(), now()) RETURNING id
	`, agentID, runtimeID, sessionID).Scan(&taskID); err != nil {
		t.Fatalf("insert chat task: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE id = $1`, taskID)
		testPool.Exec(context.Background(), `DELETE FROM chat_session WHERE id = $1`, sessionID)
	})

	other := createWorkspaceMemberUser(t, "Intervention Other", "intervention-other@multica.test")
	if c, l := interventionAs(t, other, taskID); c != http.StatusForbidden || l != http.StatusForbidden {
		t.Fatalf("another member on someone else's chat task: create %d, list %d; want 403, 403", c, l)
	}
	if c, l := interventionAs(t, testUserID, taskID); c != http.StatusCreated || l != http.StatusOK {
		t.Fatalf("chat creator: create %d, list %d; want 201, 200", c, l)
	}
}

func TestTaskIntervention_PrivateAgentTaskNeedsAgentAccess(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	agentID, ownerID, memberID := privateAgentTestFixture(t)
	issueID := dbfx.Issue(t, "intervention private agent issue")
	var taskID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (agent_id, runtime_id, issue_id, status, priority, dispatched_at, started_at)
		VALUES ($1, $2, $3, 'running', 0, now(), now()) RETURNING id
	`, agentID, handlerTestRuntimeID(t), issueID).Scan(&taskID); err != nil {
		t.Fatalf("insert private agent task: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE id = $1`, taskID)
	})

	if c, l := interventionAs(t, memberID, taskID); c != http.StatusForbidden || l != http.StatusForbidden {
		t.Fatalf("plain member on a private agent's task: create %d, list %d; want 403, 403", c, l)
	}
	if c, l := interventionAs(t, ownerID, taskID); c != http.StatusCreated || l != http.StatusOK {
		t.Fatalf("agent owner: create %d, list %d; want 201, 200", c, l)
	}
}

func TestTaskIntervention_RejectsMachineActor(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	_, taskID := interventionFixture(t, "intervention machine")
	req := memberInterventionRequest(t, http.MethodPost, taskID, map[string]any{"kind": "interrupt"})
	req.Header.Set("X-Actor-Source", "task_token")
	w := httptest.NewRecorder()
	testHandler.CreateTaskIntervention(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("create as agent task token: %d, want 403", w.Code)
	}
}

func reportTaskTerminal(t *testing.T, taskID string, body any) int {
	t.Helper()
	req := newDaemonTokenRequest(http.MethodPost, "/api/daemon/tasks/"+taskID+"/terminal", body, testWorkspaceID, "task-interventions-test")
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("taskId", taskID)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	w := httptest.NewRecorder()
	testHandler.ReportTaskTerminal(w, req)
	return w.Code
}

func interventionTaskSummary(t *testing.T, taskID string) map[string]any {
	t.Helper()
	w := httptest.NewRecorder()
	testHandler.ListTaskInterventions(w, memberInterventionRequest(t, http.MethodGet, taskID, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("ListTaskInterventions: %d %s", w.Code, w.Body.String())
	}
	var body struct {
		Task map[string]any `json:"task"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return body.Task
}

// DEMO1-383 phase 2: the daemon reports where a terminal-mode run can be
// attached, and the member-facing summary exposes it.
func TestTaskTerminal_ReportAndSummary(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	_, taskID := interventionFixture(t, "terminal report")
	if term := interventionTaskSummary(t, taskID)["terminal"]; term != nil {
		t.Fatalf("headless run has terminal %v", term)
	}
	info := map[string]any{"socket": "multica", "session": "multica-" + taskID, "host": "demo1"}
	if code := reportTaskTerminal(t, taskID, info); code != http.StatusOK {
		t.Fatalf("report: %d", code)
	}
	term, _ := interventionTaskSummary(t, taskID)["terminal"].(map[string]any)
	if term["socket"] != "multica" || term["session"] != "multica-"+taskID || term["host"] != "demo1" {
		t.Fatalf("summary terminal = %v", term)
	}
	// Values end up on a tmux/ssh command line: anything shell-shaped is refused.
	for _, bad := range []map[string]any{
		{"socket": "multica", "session": "x; rm -rf /", "host": "demo1"},
		{"socket": "multica", "session": "s", "host": "-oProxyCommand=evil"},
		{"socket": "", "session": "s", "host": "h"},
	} {
		if code := reportTaskTerminal(t, taskID, bad); code != http.StatusBadRequest {
			t.Errorf("report %v: %d, want 400", bad, code)
		}
	}
	if _, err := testPool.Exec(context.Background(), `UPDATE agent_task_queue SET status = 'completed' WHERE id = $1`, taskID); err != nil {
		t.Fatal(err)
	}
	if code := reportTaskTerminal(t, taskID, info); code != http.StatusConflict {
		t.Fatalf("report on an ended run: %d, want 409", code)
	}
}

func TestTaskIntervention_AttachDetachAudit(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	_, taskID := interventionFixture(t, "terminal attach audit")
	code, attach := createIntervention(t, taskID, map[string]any{"kind": "attach", "content": "read-only"})
	if code != http.StatusCreated || attach.Kind != "attach" || attach.Status != "delivered" || attach.DeliveredAt == nil || attach.Content != "read-only" {
		t.Fatalf("attach: %d %+v", code, attach)
	}
	// Audit rows are not work for the daemon.
	if pending := listPendingInterventions(t, taskID); len(pending) != 0 {
		t.Fatalf("attach left pending rows: %+v", pending)
	}
	// The run can end while the member is attached; the detach is still kept.
	if _, err := testPool.Exec(context.Background(), `UPDATE agent_task_queue SET status = 'completed' WHERE id = $1`, taskID); err != nil {
		t.Fatal(err)
	}
	code, detach := createIntervention(t, taskID, map[string]any{"kind": "detach"})
	if code != http.StatusCreated || detach.Status != "delivered" {
		t.Fatalf("detach after the run: %d %+v", code, detach)
	}
	if code, _ := createIntervention(t, taskID, map[string]any{"kind": "attach"}); code != http.StatusConflict {
		t.Fatalf("attach to an ended run: %d, want 409", code)
	}
	log := listInterventionsAsMember(t, taskID)
	if len(log) != 2 || log[0].Kind != "attach" || log[1].Kind != "detach" {
		t.Fatalf("audit log = %+v", log)
	}
}
