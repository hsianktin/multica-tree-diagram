package handler

import (
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestAgentWaitingEventsProjection(t *testing.T) {
	s := newEventTestScene(t, "waiting event view")
	other := newEventTestScene(t, "other waiting view")
	project := dbfx.Project(t, "Wait test project", testutil.Cols{"mode": "development"})
	eventTestSQL(t, "UPDATE issue SET project_id=$1 WHERE id=$2", project, s.issue)
	sub := subscribeEventTest(t, s, eventSubscribeRequest{Condition: eventCondition{Kind: "quota.available", Provider: "codex", MinRemaining: 20}}, 201)
	cancelled := subscribeEventTest(t, s, eventSubscribeRequest{Condition: eventCondition{Kind: "runtime.online", RuntimeID: s.runtime}}, 201)
	eventTestSQL(t, "UPDATE event_subscription SET status='cancelled' WHERE id=$1", cancelled.ID)
	eventTestSQL(t, "UPDATE agent_task_queue SET status='failed',failure_reason='agent_error.provider_quota_limit' WHERE id=$1", s.task)
	retry := dbfx.Task(t, s.agent, testutil.Cols{"runtime_id": s.runtime, "issue_id": s.issue, "status": "deferred", "retry_of_task_id": s.task, "fire_at": testutil.Raw("now()+interval '1 minute'")})
	scheduled := dbfx.Task(t, other.agent, testutil.Cols{"runtime_id": other.runtime, "issue_id": other.issue, "status": "deferred", "fire_at": testutil.Raw("now()+interval '1 minute'")})
	privateUser := dbfx.User(t, "Private chat creator", "event-wait-private@example.invalid")
	dbfx.Member(t, testWorkspaceID, privateUser, "member")
	privateChat := dbfx.ChatSession(t, s.agent, testutil.Cols{"creator_id": privateUser, "title": "Private wait"})
	privateWait := dbfx.Task(t, s.agent, testutil.Cols{"runtime_id": s.runtime, "chat_session_id": privateChat, "status": "waiting_local_directory"})
	var list []AgentWaitingEvent
	testutil.Call(t, testHandler.ListAgentWaitingEvents, newRequest("GET", "/api/events/waiting", nil)).Want(http.StatusOK).JSON(&list)
	found := map[string]AgentWaitingEvent{}
	for _, row := range list {
		found[row.ID] = row
	}
	if row := found[uuidToString(sub.ID)]; row.Condition.Kind != "quota.available" || row.Condition.MinRemaining != 20 || row.IssueID != s.issue || row.ProjectID != project || row.Since == "" {
		t.Fatalf("missing subscription %+v", row)
	}
	if row := found[retry]; row.Condition.Kind != "retry" || row.RetryReason != "agent_error.provider_quota_limit" {
		t.Fatalf("missing retry cause %+v", row)
	}
	if _, ok := found[uuidToString(cancelled.ID)]; ok {
		t.Fatal("cancelled event still listed")
	}
	if _, ok := found[privateWait]; ok {
		t.Fatal("private chat wait exposed to another workspace member")
	}
	if _, ok := found[scheduled]; ok {
		t.Fatal("ordinary scheduled job included")
	}
	// Task-scoped credentials cannot observe another conversation's waits.
	var scoped []AgentWaitingEvent
	testutil.Call(t, testHandler.ListAgentWaitingEvents, other.request("GET", "/api/events/waiting", nil)).Want(http.StatusOK).JSON(&scoped)
	for _, row := range scoped {
		if row.IssueID == s.issue {
			t.Fatal("cross-conversation wait exposed")
		}
	}
	// A queued subscription and a resumed retry must disappear from the waiting projection.
	eventTestSQL(t, "UPDATE event_subscription SET status='queued' WHERE id=$1", sub.ID)
	eventTestSQL(t, "UPDATE agent_task_queue SET status='queued' WHERE id=$1", retry)
	var settled []AgentWaitingEvent
	testutil.Call(t, testHandler.ListAgentWaitingEvents, newRequest("GET", "/api/events/waiting", nil)).Want(http.StatusOK).JSON(&settled)
	for _, row := range settled {
		if row.ID == retry || row.ID == uuidToString(sub.ID) {
			t.Fatal("resolved wait still listed")
		}
	}

}
