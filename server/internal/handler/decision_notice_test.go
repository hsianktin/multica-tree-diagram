package handler

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type noticeScene struct {
	project, pm, manager, worker, issue string
}

func newNoticeScene(t *testing.T) noticeScene {
	t.Helper()
	s := noticeScene{project: dbfx.Project(t, "Notice project"), manager: dbfx.Agent(t, "Notice manager", testRuntimeID), worker: dbfx.Agent(t, "Notice worker", testRuntimeID)}
	cleanupManagerRuntime(t, s.project)
	testutil.Call(t, testHandler.SetProjectManager, projectManagerRequest("PUT", s.project, "/manager", map[string]any{"manager_agent_id": s.manager})).Want(http.StatusOK)
	s.pm = projectManagerIssueID(t, s.project)
	s.issue = dbfx.Issue(t, "Notice subject", testutil.Cols{
		"project_id": s.project, "status": "in_progress", "assignee_type": "agent", "assignee_id": s.worker,
		"description": "## Goal\nBuild it\n\n## Acceptance\n- [ ] tests pass",
	})
	cleanupNotices(t, s.pm, s.issue)
	return s
}

func cleanupNotices(t *testing.T, issues ...string) {
	t.Cleanup(func() {
		for _, id := range issues {
			dbfx.Exec(t, `DELETE FROM decision_notice WHERE issue_id = $1 OR recipient_issue_id = $1`, id)
			dbfx.Exec(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, id)
			dbfx.Exec(t, `DELETE FROM comment WHERE issue_id = $1`, id)
		}
	})
}

func issueNotices(t *testing.T, issueID string) []DecisionNoticeResponse {
	t.Helper()
	var out struct {
		Notices []DecisionNoticeResponse `json:"notices"`
	}
	testutil.Call(t, testHandler.ListIssueNotices, withURLParam(newRequest("GET", "/", nil), "id", issueID)).Want(http.StatusOK).JSON(&out)
	return out.Notices
}

func noticeRequest(noticeID string, body any) *http.Request {
	return withURLParam(newRequest("POST", "/", body), "noticeId", noticeID)
}

func decideNotice(t *testing.T, noticeID string, body map[string]any, want int) DecideNoticeResponse {
	t.Helper()
	var out DecideNoticeResponse
	resp := testutil.Call(t, testHandler.DecideNotice, noticeRequest(noticeID, body)).Want(want)
	if want == http.StatusOK {
		resp.JSON(&out)
	}
	return out
}

func verifyNotice(t *testing.T, noticeID string) DecisionNoticeResponse {
	t.Helper()
	return testutil.Decode[DecisionNoticeResponse](t, testHandler.VerifyNoticeReactivation, noticeRequest(noticeID, nil), http.StatusOK)
}

func decision(kind string, extra map[string]any) map[string]any {
	body := map[string]any{"decision": kind, "rationale": "tests pass is unproven", "next_action": "run the tests"}
	for k, v := range extra {
		body[k] = v
	}
	return body
}

func TestDecisionNoticeDeliveryIsOneCanonicalAuditedThread(t *testing.T) {
	s := newNoticeScene(t)
	moveIssue(t, s.issue, "in_review")
	first := issueNotices(t, s.issue)
	if len(first) != 1 || first[0].Kind != "review" || first[0].RecipientRole != "main-agent" || first[0].State != "queued" || first[0].PendingTaskID == nil {
		t.Fatalf("first delivery = %+v", first)
	}
	content := lastSystemComment(t, s.pm)
	for _, want := range []string{first[0].ID, "Build it", "[ ] tests pass", "agent Notice worker"} {
		if !strings.Contains(content, want) {
			t.Fatalf("notice does not state %q:\n%s", want, content)
		}
	}
	if len(content) > 4<<10 {
		t.Fatalf("notice is %d bytes and would be cut in a manager claim", len(content))
	}

	// A later event about the same issue joins the first notice's thread, and
	// reopens it when it was resolved.
	dbfx.Exec(t, `UPDATE comment SET resolved_at = now(), resolved_by_type = 'member', resolved_by_id = $2 WHERE id = $1`, *first[0].CommentID, testUserID)
	moveIssue(t, s.issue, "blocked")
	all := issueNotices(t, s.issue)
	if len(all) != 2 || all[0].Kind != "blocked" || *all[0].ThreadRootID != *first[0].CommentID {
		t.Fatalf("second delivery left the canonical thread: %+v", all)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE id = $1 AND parent_id = $2`, *all[0].CommentID, *first[0].CommentID); n != 1 {
		t.Fatal("second notice is not a reply to the first")
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE id = $1 AND resolved_at IS NULL`, *first[0].CommentID); n != 1 {
		t.Fatal("a new notice left its thread resolved")
	}
	if got := countPendingTasksForAgent(t, s.pm, s.manager); got != 1 {
		t.Fatalf("two notices queued %d manager runs, want 1", got)
	}

	// The claim receipt is the acknowledgement.
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'running', dispatched_at = now(), started_at = now(), delivered_comment_ids = ARRAY[$2]::uuid[] WHERE issue_id = $1`, s.pm, *first[0].CommentID)
	all = issueNotices(t, s.issue)
	if all[1].State != "acknowledged" || all[1].AckTaskID == nil || all[1].AckedAt == nil {
		t.Fatalf("delivered notice is not acknowledged: %+v", all[1])
	}
	if all[0].State != "queued" {
		t.Fatalf("undelivered notice reported %q", all[0].State)
	}
}

// The notice commits before its run is queued. A repeat of the event must
// repair a wake that was lost in between, and stay silent otherwise.
func TestDecisionNoticeRepeatRepairsOnlyALostWake(t *testing.T) {
	s := newNoticeScene(t)
	moveIssue(t, s.issue, "in_review")
	row, err := testHandler.Queries.GetIssue(t.Context(), parseUUID(s.issue))
	if err != nil {
		t.Fatal(err)
	}
	repeat := func(want ProjectManagerWakeResult) {
		t.Helper()
		got, err := testHandler.NotifyManagerOfIssueDelivery(t.Context(), issueToResponse(row, "T"), "in_progress", "member", testUserID)
		if err != nil || got != want {
			t.Fatalf("repeat = %s, want %s (%v)", got, want, err)
		}
	}
	repeat(ProjectManagerWakeDuplicate)
	notice := issueNotices(t, s.issue)[0]
	redeliver := func() DecisionNoticeResponse {
		return testutil.Decode[DecisionNoticeResponse](t, testHandler.RedeliverNotice, noticeRequest(notice.ID, nil), http.StatusOK)
	}
	if redeliver(); countPendingTasksForAgent(t, s.pm, s.manager) != 1 {
		t.Fatal("redelivering a queued notice changed its runs")
	}
	drop := func() { dbfx.Exec(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, s.pm) }
	drop()
	if got := issueNotices(t, s.issue)[0].State; got != "unacknowledged" {
		t.Fatalf("lost wake reported %q", got)
	}
	repeat(ProjectManagerWakeQueued)
	drop()
	if got := redeliver(); got.State != "queued" || countPendingTasksForAgent(t, s.pm, s.manager) != 1 {
		t.Fatalf("redelivery did not queue one run: %+v", got)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id = $1`, s.pm); n != 1 {
		t.Fatalf("repeats posted %d comments, want 1", n)
	}
}

// A notice can join a manager run that is about to end. The run never reads it,
// so its end must start exactly one follow-up that holds every such notice.
func TestNoticeUnreadByEndingRunStartsOneFollowUp(t *testing.T) {
	s := newNoticeScene(t)
	moveIssue(t, s.issue, "in_review")
	read := issueNotices(t, s.issue)[0]
	run := *read.PendingTaskID
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'running', dispatched_at = now(), started_at = now(), delivered_comment_ids = ARRAY[$2]::uuid[] WHERE id = $1`, run, *read.CommentID)
	moveIssue(t, s.issue, "blocked")
	moveIssue(t, s.issue, "in_review")
	if got := issueNotices(t, s.issue)[0].State; got != "queued" {
		t.Fatalf("notice held by the running turn is %q", got)
	}
	end := func(id string) {
		t.Helper()
		dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, id)
		if err := testHandler.RedeliverUnreadNotices(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
	end(run)
	all := issueNotices(t, s.issue)
	if len(all) != 3 || all[0].State != "queued" || all[1].State != "queued" || *all[0].PendingTaskID != *all[1].PendingTaskID || all[2].State != "acknowledged" {
		t.Fatalf("notices after the run ended = %+v", all)
	}
	end(run) // a repeated run-end event
	if got := countPendingTasksForAgent(t, s.pm, s.manager); got != 1 {
		t.Fatalf("manager has %d follow-ups, want 1", got)
	}
	// A run that read its notices ends without another wake.
	next := *all[0].PendingTaskID
	dbfx.Exec(t, `UPDATE agent_task_queue SET delivered_comment_ids = coalesced_comment_ids || trigger_comment_id WHERE id = $1`, next)
	end(next)
	if got := countPendingTasksForAgent(t, s.pm, s.manager); got != 0 {
		t.Fatalf("a read notice woke the manager again (%d runs)", got)
	}
}

func TestDecisionNoticeRequestChangesNeedsRealRun(t *testing.T) {
	s := newNoticeScene(t)
	moveIssue(t, s.issue, "in_review")
	id := issueNotices(t, s.issue)[0].ID
	testutil.Call(t, testHandler.VerifyNoticeReactivation, noticeRequest(id, nil)).Want(http.StatusConflict)

	// A run that finished before the decision is not evidence of a restart.
	dbfx.Task(t, s.worker, testutil.Cols{"issue_id": s.issue, "runtime_id": testRuntimeID, "status": "completed", "completed_at": testutil.Raw("now()")})
	got := decideNotice(t, id, decision("request_changes", nil), http.StatusOK)
	if got.Replayed || *got.Notice.NextOwnerID != s.worker || got.OwnerName != "Notice worker" || got.ActionCommentID != nil {
		t.Fatalf("decision = %+v", got)
	}
	if state := verifyNotice(t, id).State; state != "awaiting_run" {
		t.Fatalf("decision without a run is %q, want awaiting_run", state)
	}

	comment := "[@Notice worker](mention://agent/" + s.worker + ") run the tests\n\n" + got.ActionMarker
	testutil.Call(t, testHandler.CreateComment, withURLParam(newRequest("POST", "/", map[string]any{"content": comment}), "id", s.issue)).Want(http.StatusCreated)
	done := verifyNotice(t, id)
	if done.State != "reactivated" || done.ReactivationTaskID == nil || *done.ReactivationStatus != "queued" {
		t.Fatalf("queued run is not recorded: %+v", done)
	}

	// A retry finds the comment and the run, and cannot change the decision.
	again := decideNotice(t, id, decision("request_changes", nil), http.StatusOK)
	if !again.Replayed || again.ActionCommentID == nil || *again.Notice.ReactivationTaskID != *done.ReactivationTaskID {
		t.Fatalf("replay = %+v", again)
	}
	decideNotice(t, id, decision("accept", nil), http.StatusConflict)
	if n := countPendingTasksForAgent(t, s.issue, s.worker); n != 1 {
		t.Fatalf("worker has %d runs, want 1", n)
	}
}

// A run that was already active when the manager decided counts only once it
// holds the comment that carries the decision.
func TestDecisionNoticeEarlierRunIsNotASuccessor(t *testing.T) {
	for _, status := range []string{"queued", "running"} {
		t.Run(status, func(t *testing.T) {
			s := newNoticeScene(t)
			earlier := dbfx.Task(t, s.worker, testutil.Cols{"issue_id": s.issue, "runtime_id": testRuntimeID, "status": status})
			moveIssue(t, s.issue, "in_review")
			id := issueNotices(t, s.issue)[0].ID
			got := decideNotice(t, id, decision("request_changes", nil), http.StatusOK)
			if state := verifyNotice(t, id).State; state != "awaiting_run" {
				t.Fatalf("a %s run from before the decision made it %q", status, state)
			}
			comment := "[@Notice worker](mention://agent/" + s.worker + ") run the tests\n\n" + got.ActionMarker
			testutil.Call(t, testHandler.CreateComment, withURLParam(newRequest("POST", "/", map[string]any{"content": comment}), "id", s.issue)).Want(http.StatusCreated)
			done := verifyNotice(t, id)
			if done.State != "reactivated" {
				t.Fatalf("delivered decision is %q", done.State)
			}
			// The queued run absorbs the comment; a running one gets a successor.
			if reused := *done.ReactivationTaskID == earlier; reused != (status == "queued") {
				t.Errorf("reactivation run reuses the earlier one = %v", reused)
			}
		})
	}
}

func TestManagerNoticeNeutralizesMentionsInTitles(t *testing.T) {
	s := newNoticeScene(t)
	live := "](mention://agent/" + s.worker + ")"
	dbfx.Exec(t, `UPDATE issue SET title = $2 WHERE id = $1`, s.issue, "fix [@all"+live+" now")
	moveIssue(t, s.issue, "in_review")
	if c := lastSystemComment(t, s.pm); strings.Contains(c, live) || !strings.Contains(c, "**Issue ready for review**") {
		t.Fatalf("notice carries a live mention from the title:\n%s", c)
	}
}

func TestDecisionNoticeReassignOpensHandoffRun(t *testing.T) {
	s := newNoticeScene(t)
	next := dbfx.Agent(t, "Notice successor", testRuntimeID)
	dbfx.Task(t, s.worker, testutil.Cols{"issue_id": s.issue, "runtime_id": testRuntimeID, "status": "failed", "completed_at": testutil.Raw("now()")})
	moveIssue(t, s.issue, "blocked")
	notice := issueNotices(t, s.issue)[0]
	if c := lastSystemComment(t, s.pm); !strings.Contains(c, "clear the blocker yourself, resume it") {
		t.Fatalf("blocked notice does not ask for agent recovery first:\n%s", c)
	}
	decideNotice(t, notice.ID, decision("reassign", nil), http.StatusBadRequest)
	owner := map[string]any{"next_owner_type": "agent", "next_owner_id": next}
	if got := decideNotice(t, notice.ID, decision("reassign", owner), http.StatusOK); got.OwnerAssigned {
		t.Fatal("successor reported as already assigned")
	}
	testutil.Call(t, testHandler.UpdateIssue, withURLParam(newRequest("PUT", "/", map[string]any{
		"assignee_type": "agent", "assignee_id": next, "handoff_note": "run the tests",
	}), "id", s.issue)).Want(http.StatusOK)
	if got := verifyNotice(t, notice.ID); got.State != "reactivated" {
		t.Fatalf("reassignment = %+v", got)
	}
	if got := decideNotice(t, notice.ID, decision("reassign", owner), http.StatusOK); !got.OwnerAssigned || !got.Replayed {
		t.Fatalf("replayed reassignment = %+v", got)
	}

	// The successor's run opens with the same contract, from the worker's side.
	taskID := *issueNotices(t, s.issue)[0].ReactivationTaskID
	task, err := testHandler.Queries.GetAgentTask(t.Context(), parseUUID(taskID))
	if err != nil {
		t.Fatal(err)
	}
	issue, err := testHandler.Queries.GetIssue(t.Context(), parseUUID(s.issue))
	if err != nil {
		t.Fatal(err)
	}
	packet := func() string {
		t.Helper()
		p, err := testHandler.TaskService.AssignmentPacket(t.Context(), task, issue)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	first := packet()
	for _, want := range []string{"`handoff`", "your role: `worker`", "Previous owner: Notice worker", "[ ] tests pass", "agent Notice manager"} {
		if !strings.Contains(first, want) {
			t.Errorf("handoff packet misses %q:\n%s", want, first)
		}
	}
	if packet() != first {
		t.Error("a reclaimed task got a different packet")
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM decision_notice WHERE task_id = $1`, taskID); n != 1 {
		t.Errorf("assignment recorded %d times", n)
	}
	assignment := issueNotices(t, s.issue)[0]
	decideNotice(t, assignment.ID, decision("accept", nil), http.StatusConflict)
}

func TestDecisionNoticeEscalationNeedsReasonDeadlineAndContact(t *testing.T) {
	s := newNoticeScene(t)
	moveIssue(t, s.issue, "blocked")
	id := issueNotices(t, s.issue)[0].ID
	deadline := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	full := decision("escalate", map[string]any{"human_reason": "needs a paid licence", "recover_by": deadline})

	decideNotice(t, id, decision("escalate", nil), http.StatusBadRequest)
	decideNotice(t, id, decision("escalate", map[string]any{"human_reason": "needs a paid licence"}), http.StatusBadRequest)
	decideNotice(t, id, decision("escalate", map[string]any{"human_reason": "x", "recover_by": "soon"}), http.StatusBadRequest)
	t.Setenv("MULTICA_ESCALATION_CONTACT", "nobody-by-this-name")
	decideNotice(t, id, full, http.StatusUnprocessableEntity)

	t.Setenv("MULTICA_ESCALATION_CONTACT", testUserID)
	got := decideNotice(t, id, full, http.StatusOK)
	if *got.Notice.NextOwnerType != "member" || *got.Notice.NextOwnerID != testUserID || *got.Notice.HumanReason != "needs a paid licence" {
		t.Fatalf("escalation = %+v", got.Notice)
	}
	if v := verifyNotice(t, id); v.State != "decided" || !v.Overdue {
		t.Fatalf("an escalation past its deadline is not overdue: %+v", v)
	}
}

func TestDecisionNoticeDefaultEscalationUsesOriginator(t *testing.T) {
	t.Setenv("MULTICA_ESCALATION_CONTACT", " ")
	s := newNoticeScene(t)
	moveIssue(t, s.issue, "blocked")
	got := decideNotice(t, issueNotices(t, s.issue)[0].ID, decision("escalate", map[string]any{
		"human_reason": "requires approval",
		"recover_by":   time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
	}), http.StatusOK)
	if got.Notice.NextOwnerID == nil || *got.Notice.NextOwnerID != testUserID {
		t.Fatal("did not notify issue originator")
	}
}

func TestDecisionNoticeValidationAndAuthority(t *testing.T) {
	s := newNoticeScene(t)
	moveIssue(t, s.issue, "in_review")
	id := issueNotices(t, s.issue)[0].ID
	decideNotice(t, id, decision("continue", nil), http.StatusBadRequest)
	decideNotice(t, id, map[string]any{"decision": "accept"}, http.StatusBadRequest)
	decideNotice(t, id, decision("reassign", map[string]any{"next_owner_type": "agent", "next_owner_id": testUserID}), http.StatusBadRequest)
	decideNotice(t, "00000000-0000-4000-8000-000000000000", decision("accept", nil), http.StatusNotFound)
	decideNotice(t, "nope", decision("accept", nil), http.StatusBadRequest)

	as := func(agent string, want int) {
		t.Helper()
		task := dbfx.Task(t, agent, testutil.Cols{"issue_id": s.pm, "runtime_id": testRuntimeID, "status": "completed"})
		req := testutil.WithHeaders(noticeRequest(id, decision("accept", nil)), "X-Agent-ID", agent, "X-Task-ID", task)
		testutil.Call(t, testHandler.DecideNotice, req).Want(want)
	}
	as(s.worker, http.StatusForbidden)
	as(s.manager, http.StatusOK)
	got := issueNotices(t, s.issue)[0]
	if got.State != "decided" || *got.DecidedByType != "agent" || *got.DecidedByID != s.manager {
		t.Fatalf("recorded decision = %+v", got)
	}
}

// Outside a managed project the parent's owner receives deliveries. A blocked
// child used to wake nobody there.
func TestBlockedChildWakesParentOwner(t *testing.T) {
	owner := dbfx.Agent(t, "Parent owner", testRuntimeID)
	parent := dbfx.Issue(t, "Owned parent", testutil.Cols{"status": "in_progress", "assignee_type": "agent", "assignee_id": owner})
	child := dbfx.Issue(t, "Blocked child", testutil.Cols{"status": "in_progress", "parent_issue_id": parent})
	cleanupNotices(t, parent, child)
	updateChildStatus(t, child, "blocked")
	if got := countPendingTasksForAgent(t, parent, owner); got != 1 {
		t.Fatalf("parent owner has %d runs, want 1", got)
	}
	n := issueNotices(t, child)
	if len(n) != 1 || n[0].Kind != "blocked" || n[0].RecipientRole != "node-manager" {
		t.Fatalf("notices = %+v", n)
	}
	updateChildStatus(t, child, "blocked")
	// The next event joins the queued run as input instead of being dropped.
	updateChildStatus(t, child, "in_review")
	n = issueNotices(t, child)
	if len(n) != 2 || n[0].State != "queued" || countPendingTasksForAgent(t, parent, owner) != 1 {
		t.Fatalf("second event = %+v", n)
	}
}

func TestAssignmentPacketKinds(t *testing.T) {
	s := newNoticeScene(t)
	open := func(agent string, note any) string {
		t.Helper()
		id := dbfx.Task(t, agent, testutil.Cols{"issue_id": s.issue, "runtime_id": testRuntimeID, "status": "dispatched", "handoff_note": note})
		task, err := testHandler.Queries.GetAgentTask(t.Context(), parseUUID(id))
		if err != nil {
			t.Fatal(err)
		}
		issue, err := testHandler.Queries.GetIssue(t.Context(), task.IssueID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := testHandler.TaskService.AssignmentPacket(t.Context(), task, issue); err != nil {
			t.Fatal(err)
		}
		dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', started_at = now(), completed_at = now() WHERE id = $1`, id)
		n, err := testHandler.Queries.GetDecisionNoticeByKey(t.Context(), dbNoticeKey("assignment:"+id))
		if err != nil {
			t.Fatal(err)
		}
		return n.Kind
	}
	other := dbfx.Agent(t, "Other worker", testRuntimeID)
	for _, step := range []struct {
		agent string
		note  any
		want  service.NoticeKind
	}{{s.worker, nil, service.NoticeAssigned}, {s.worker, nil, service.NoticeReactivated}, {other, nil, service.NoticeReassigned}, {other, "take over", service.NoticeHandoff}} {
		if got := open(step.agent, step.note); got != string(step.want) {
			t.Fatalf("kind = %s, want %s", got, step.want)
		}
	}
	if got := issueNotices(t, s.issue)[0]; got.State != "acknowledged" {
		t.Fatalf("started assignment is %q", got.State)
	}
}

func TestDeletingIssueClearsItsNotices(t *testing.T) {
	s := newNoticeScene(t)
	moveIssue(t, s.issue, "in_review")
	testutil.Call(t, testHandler.DeleteIssue, withURLParam(newRequest("DELETE", "/", nil), "id", s.issue)).WantOneOf(http.StatusOK, http.StatusNoContent)
	if n := dbfx.Count(t, `SELECT count(*) FROM decision_notice WHERE issue_id = $1`, s.issue); n != 0 {
		t.Fatalf("%d notices outlived their issue", n)
	}
}

func dbNoticeKey(key string) db.GetDecisionNoticeByKeyParams {
	return db.GetDecisionNoticeByKeyParams{WorkspaceID: parseUUID(testWorkspaceID), DedupeKey: key}
}
