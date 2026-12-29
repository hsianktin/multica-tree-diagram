package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/agentquota"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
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

// Exercise the same durable subscription across the issue projection, research
// tree and Home history, including the actual wake dispatcher.
func TestResourceWaitOperationalLifecycle(t *testing.T) {
	s := newEventTestScene(t, "operational lifecycle")
	project := dbfx.Project(t, "Operational research", testutil.Cols{"mode": "research"})
	eventTestSQL(t, "UPDATE issue SET project_id=$1 WHERE id=$2", project, s.issue)
	node := dbfx.Insert(t, "proposition_nodes", testutil.Cols{"workspace_id": testWorkspaceID, "project_id": project,
		"relation_type": "ROOT", "title": "Resource bound", "issue_id": s.issue, "status": "running"})
	wait := subscribeEventTest(t, s, eventSubscribeRequest{Condition: eventCondition{Kind: "runtime.online", RuntimeID: s.runtime}}, 201)
	waitID := uuidToString(wait.ID)
	cancelled := subscribeEventTest(t, s, eventSubscribeRequest{Condition: eventCondition{Kind: "quota.available", Provider: "codex", MinRemaining: 23}}, 201)
	expired := subscribeEventTest(t, s, eventSubscribeRequest{Condition: eventCondition{Kind: "quota.available", Provider: "codex", MinRemaining: 24}}, 201)
	eventTestSQL(t, "UPDATE event_subscription SET created_at=now()-interval '2 minutes', expires_at=now()-interval '1 minute' WHERE id=$1", expired.ID)
	eventTestSQL(t, "UPDATE event_subscription SET status='cancelled',finished_at=now() WHERE id=$1", cancelled.ID)
	readTree := func(state string) {
		t.Helper()
		var tree propositionTreeResponse
		testutil.Call(t, testHandler.GetPropositionTree, withURLParam(newRequest("GET", "/api/projects/"+project+"/tree", nil), "id", project)).Want(200).JSON(&tree)
		if tree.NodeStates[node] != state || len(tree.IssueActivity) != 1 || tree.IssueActivity[0].WorkState != state || tree.IssueActivity[0].Status != "in_progress" || tree.Nodes[0].Status != "running" {
			t.Fatalf("want %s with unchanged workflow and verdict, got %+v", state, tree)
		}
		if state == "resource_waiting" || state == "running" {
			if len(tree.IssueActivity[0].ResourceWaits) != 1 || tree.IssueActivity[0].ResourceWaits[0].ID != waitID || tree.IssueActivity[0].Stalled {
				t.Fatalf("waiting reason missing or misreported as stalled: %+v", tree.IssueActivity[0])
			}
		}
	}
	readHome := func(active bool) {
		t.Helper()
		var data workspaceProgress
		testutil.Call(t, testHandler.WorkspaceProgress, newRequest("GET", "/api/workspace-progress?window=24h&project_id="+project, nil)).Want(200).JSON(&data)
		if !data.WaitsComplete || len(data.Projects) != 1 || len(data.Projects[0].Rows) != 1 {
			t.Fatalf("incomplete Home snapshot %+v", data)
		}
		waits := map[string]AgentWaitingEvent{}
		for _, row := range data.Projects[0].Rows[0].Waits {
			waits[row.ID] = row
		}
		if row := waits[waitID]; row.Since == "" || (row.Until == "") != active {
			t.Fatalf("bad wait interval %+v", row)
		}
		for _, id := range []string{uuidToString(cancelled.ID), uuidToString(expired.ID)} {
			if row := waits[id]; row.Since == "" || row.Until == "" {
				t.Fatalf("terminal wait lacks recorded endpoints: %+v", row)
			}
		}
	}
	readTree("running")
	readHome(true)
	eventTestSQL(t, "UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE id=$1", s.task)
	readTree("resource_waiting")
	other := newEventTestScene(t, "unrelated resource observer")
	var scopedTree propositionTreeResponse
	testutil.Call(t, testHandler.GetPropositionTree, withURLParam(other.request("GET", "/api/projects/"+project+"/tree", nil), "id", project)).Want(200).JSON(&scopedTree)
	if scopedTree.NodeStates[node] != "resource_waiting" || len(scopedTree.IssueActivity) != 1 || len(scopedTree.IssueActivity[0].ResourceWaits) != 0 {
		t.Fatalf("project state missing or cross-conversation wait leaked: %+v", scopedTree)
	}
	var scopedHome workspaceProgress
	testutil.Call(t, testHandler.WorkspaceProgress, other.request("GET", "/api/workspace-progress?project_id="+project, nil)).Want(200).JSON(&scopedHome)
	if scopedHome.WaitsComplete || len(scopedHome.Projects) != 1 || len(scopedHome.Projects[0].Rows) != 1 || len(scopedHome.Projects[0].Rows[0].Waits) != 0 {
		t.Fatalf("cross-conversation wait leaked in Home: %+v", scopedHome)
	}
	readHome(true)
	eventTestSQL(t, "UPDATE agent_runtime SET last_seen_at=now() WHERE id=$1", s.runtime)
	eventTestDue(t, waitID)
	testHandler.SweepEventSubscriptions(context.Background())
	if resumed := eventTestRead(t, waitID); resumed.Status != "queued" || !resumed.TaskID.Valid {
		t.Fatalf("wait did not resume: %+v", resumed)
	}
	readTree("queued")
	readHome(false)
}

func TestResourceWaitInvalidationHint(t *testing.T) {
	h := &Handler{Bus: events.New()}
	var got []events.Event
	h.Bus.Subscribe(protocol.EventWaitingChanged, func(e events.Event) { got = append(got, e) })
	sub := eventSubscription{WorkspaceID: parseUUID(testWorkspaceID), IssueID: parseUUID(testWorkspaceID), Condition: eventCondition{Kind: "runtime.online", RuntimeID: "private"}}
	h.publishEventWaitingChanged(sub)
	sub.Condition.Kind = "external.webhook"
	h.publishEventWaitingChanged(sub)
	sub.Condition.Kind = "quota.available"
	sub.IssueID.Valid = false
	h.publishEventWaitingChanged(sub)
	if len(got) != 1 || got[0].WorkspaceID != testWorkspaceID || got[0].ActorID != "" || got[0].Payload != (struct{}{}) {
		t.Fatalf("expected one identifier-free issue invalidation: %+v", got)
	}
}

func TestManageWaitingEvent(t *testing.T) {
	s := newEventTestScene(t, "manage waits")
	other := newEventTestScene(t, "manage waits other")
	sub := subscribeEventTest(t, s, eventSubscribeRequest{Priority: "low", Condition: eventCondition{Kind: "runtime.online", RuntimeID: s.runtime}}, 201)
	eventTestSQL(t, "UPDATE agent_task_queue SET status='failed' WHERE id=$1", s.task)
	retry := dbfx.Task(t, s.agent, testutil.Cols{"runtime_id": s.runtime, "issue_id": s.issue, "status": "deferred", "retry_of_task_id": s.task, "originator_user_id": testUserID, "accountable_user_id": testUserID})
	for _, id := range []string{uuidToString(sub.ID), retry} {
		path := "/api/events/waiting/" + id
		testutil.Call(t, testHandler.ManageAgentWaitingEvent, withURLParam(other.request("PATCH", path, map[string]string{"priority": "urgent"}), "subscriptionId", id)).Want(409)
		testutil.Call(t, testHandler.ManageAgentWaitingEvent, withURLParam(newRequest("PATCH", path, map[string]string{"priority": "invalid"}), "subscriptionId", id)).Want(400)
		testutil.Call(t, testHandler.ManageAgentWaitingEvent, withURLParam(newRequest("PATCH", path, map[string]string{"priority": "urgent"}), "subscriptionId", id)).Want(200)
		var list []AgentWaitingEvent
		testutil.Call(t, testHandler.ListAgentWaitingEvents, newRequest("GET", "/api/events/waiting", nil)).Want(200).JSON(&list)
		found := false
		for _, row := range list {
			if row.ID == id {
				found = true
				if row.Priority != "urgent" || !row.CanManage {
					t.Fatalf("unexpected wait: %+v", row)
				}
			}
		}
		if !found {
			t.Fatalf("missing waiting event %s", id)
		}
		testutil.Call(t, testHandler.ManageAgentWaitingEvent, withURLParam(newRequest("DELETE", path, nil), "subscriptionId", id)).Want(200)
		testutil.Call(t, testHandler.ManageAgentWaitingEvent, withURLParam(newRequest("DELETE", path, nil), "subscriptionId", id)).Want(409)
	}
	var status string
	if err := testPool.QueryRow(context.Background(), "SELECT status FROM issue WHERE id=$1", s.issue).Scan(&status); err != nil || status != "todo" {
		t.Fatalf("issue status=%s, err=%v", status, err)
	}
}

func TestWaitingPriorityDispatch(t *testing.T) {
	low := newEventTestScene(t, "lower priority")
	high := newEventTestScene(t, "higher priority")
	condition := eventCondition{Kind: "quota.available", Provider: "codex", MinRemaining: 10}
	first := subscribeEventTest(t, low, eventSubscribeRequest{Condition: condition, Priority: "low"}, 201)
	second := subscribeEventTest(t, high, eventSubscribeRequest{Condition: condition, Priority: "urgent"}, 201)
	eventTestSQL(t, "UPDATE agent_task_queue SET status='completed' WHERE id IN ($1,$2)", low.task, high.task)
	snapshot := eventQuotaSnapshot(t, time.Now(), `[{"remaining":45},{"remaining":20}]`)
	quotas := map[string]agentquota.Response{testWorkspaceID: snapshot}
	if _, err := testHandler.sweepOneEvent(context.Background(), quotas); err != nil {
		t.Fatal(err)
	}
	a, b := eventTestRead(t, uuidToString(first.ID)), eventTestRead(t, uuidToString(second.ID))
	if a.Status != "waiting" || b.Status != "queued" {
		t.Fatalf("wrong priority order: %s %s", a.Status, b.Status)
	}
	var priority int
	if err := testPool.QueryRow(context.Background(), "SELECT priority FROM agent_task_queue WHERE id=$1", b.TaskID).Scan(&priority); err != nil || priority != 4 {
		t.Fatalf("continuation priority=%d, err=%v", priority, err)
	}
}

func TestSubscriptionCancelReleaseRace(t *testing.T) {
	s := newEventTestScene(t, "cancel-release race")
	sub := subscribeEventTest(t, s, eventSubscribeRequest{Condition: eventCondition{Kind: "runtime.online", RuntimeID: s.runtime}}, 201)
	eventTestSQL(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", s.task)
	id := uuidToString(sub.ID)
	path := "/api/events/waiting/" + id
	var code int
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		code = testutil.Call(t, testHandler.ManageAgentWaitingEvent, withURLParam(newRequest("DELETE", path, nil), "subscriptionId", id)).Code
	}()
	go func() { defer wg.Done(); testHandler.SweepEventSubscriptions(context.Background()) }()
	wg.Wait()
	settled := eventTestRead(t, id)
	if !(code == 200 && settled.Status == "cancelled" && !settled.TaskID.Valid || code == 409 && settled.Status == "queued" && settled.TaskID.Valid) {
		t.Fatalf("inconsistent cancellation and release: HTTP %d, event %+v", code, settled)
	}
}

func TestRetryCancelReleaseRace(t *testing.T) {
	s := newEventTestScene(t, "retry cancel-release race")
	eventTestSQL(t, "UPDATE agent_task_queue SET status='failed' WHERE id=$1", s.task)
	retry := dbfx.Task(t, s.agent, testutil.Cols{"runtime_id": s.runtime, "issue_id": s.issue, "status": "deferred", "retry_of_task_id": s.task, "fire_at": testutil.Raw("now()-interval '1 minute'")})
	var code int
	var promoteErr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		code = testutil.Call(t, testHandler.ManageAgentWaitingEvent, withURLParam(newRequest("DELETE", "/api/events/waiting/"+retry, nil), "subscriptionId", retry)).Code
	}()
	go func() {
		defer wg.Done()
		_, promoteErr = testHandler.Queries.PromoteDueDeferredTasksForRuntime(context.Background(), db.PromoteDueDeferredTasksForRuntimeParams{RuntimeID: parseUUID(s.runtime), RuntimeStaleSecs: 120})
	}()
	wg.Wait()
	var status string
	if err := testPool.QueryRow(context.Background(), "SELECT status FROM agent_task_queue WHERE id=$1", retry).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if promoteErr != nil || !(code == 200 && status == "cancelled" || code == 409 && status == "queued") {
		t.Fatalf("result HTTP %d, task=%s, promotion=%v", code, status, promoteErr)
	}
}

func TestWaitingManagementPermissions(t *testing.T) {
	s := newEventTestScene(t, "wait permissions")
	member := dbfx.User(t, "Wait observer", "wait-observer@example.invalid")
	admin := dbfx.User(t, "Wait administrator", "wait-admin@example.invalid")
	dbfx.Member(t, testWorkspaceID, member, "member")
	dbfx.Member(t, testWorkspaceID, admin, "admin")
	eventTestSQL(t, "UPDATE agent SET permission_mode='public_to' WHERE id=$1", s.agent)
	dbfx.Insert(t, "agent_invocation_target", testutil.Cols{"agent_id": s.agent, "target_type": "workspace", "target_id": testWorkspaceID})
	sub := subscribeEventTest(t, s, eventSubscribeRequest{Condition: eventCondition{Kind: "runtime.online", RuntimeID: s.runtime}}, 201)
	id := uuidToString(sub.ID)
	path := "/api/events/waiting/" + id
	testutil.Call(t, testHandler.ManageAgentWaitingEvent, withURLParam(newRequestAs(member, "PATCH", path, map[string]string{"priority": "high"}), "subscriptionId", id)).Want(403)
	testutil.Call(t, testHandler.ManageAgentWaitingEvent, withURLParam(newRequestAs(admin, "PATCH", path, map[string]string{"priority": "high"}), "subscriptionId", id)).Want(200)
	var memberSub eventSubscription
	testutil.Call(t, testHandler.SubscribeEvent, newRequestAs(member, "POST", "/api/events", eventSubscribeRequest{IssueID: s.issue, AgentID: s.agent, Condition: eventCondition{Kind: "quota.available", Provider: "codex", MinRemaining: 10}})).Want(201).JSON(&memberSub)
	memberID := uuidToString(memberSub.ID)
	testutil.Call(t, testHandler.ManageAgentWaitingEvent, withURLParam(newRequestAs(member, "DELETE", "/api/events/waiting/"+memberID, nil), "subscriptionId", memberID)).Want(200)

	chat := dbfx.ChatSession(t, s.agent, testutil.Cols{"creator_id": member})
	private := dbfx.Task(t, s.agent, testutil.Cols{"chat_session_id": chat, "runtime_id": s.runtime, "status": "deferred", "retry_of_task_id": s.task})
	var list []AgentWaitingEvent
	testutil.Call(t, testHandler.ListAgentWaitingEvents, newRequestAs(admin, "GET", "/api/events/waiting", nil)).Want(200).JSON(&list)
	for _, row := range list {
		if row.ID == private {
			t.Fatal("administrator can see a private chat wait")
		}
	}
	testutil.Call(t, testHandler.ManageAgentWaitingEvent, withURLParam(newRequestAs(admin, "DELETE", "/api/events/waiting/"+private, nil), "subscriptionId", private)).Want(409)
}

func TestMixedWaitingPriorityOrder(t *testing.T) {
	for _, tc := range []struct {
		name, subscriptionPriority string
		retryPriority              int
		subscriptionFirst          bool
	}{
		{"higher subscription", "urgent", 1, true},
		{"higher retry", "low", 4, false},
		{"equal priority FIFO", "medium", 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			subScene := newEventTestScene(t, tc.name+" subscription")
			retryScene := newEventTestScene(t, tc.name+" retry")
			sub := subscribeEventTest(t, subScene, eventSubscribeRequest{
				Condition: eventCondition{Kind: "quota.available", Provider: "codex", MinRemaining: 10},
				Priority:  tc.subscriptionPriority,
			}, 201)
			eventTestSQL(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", subScene.task)
			eventTestSQL(t, "UPDATE agent_task_queue SET status='failed',failure_reason='agent_error.provider_quota_limit' WHERE id=$1", retryScene.task)
			retry := dbfx.Task(t, retryScene.agent, testutil.Cols{
				"runtime_id": retryScene.runtime, "issue_id": retryScene.issue, "status": "deferred",
				"retry_of_task_id": retryScene.task, "priority": tc.retryPriority, "fire_at": testutil.Raw("now()-interval '1 minute'"),
			})
			eventTestSQL(t, "UPDATE event_subscription SET created_at=created_at-interval '6 hours' WHERE id=$1", sub.ID)
			eventTestSQL(t, "UPDATE agent_task_queue SET created_at=created_at-interval '6 hours' WHERE id=$1", retry)
			sweep := func() {
				t.Helper()
				snapshot := eventQuotaSnapshot(t, time.Now(), `[{"remaining":45},{"remaining":20}]`)
				if _, err := testHandler.sweepOneEvent(context.Background(), map[string]agentquota.Response{testWorkspaceID: snapshot}); err != nil {
					t.Fatal(err)
				}
			}
			promote := func() bool {
				t.Helper()
				var tasks []db.AgentTaskQueue
				var err error
				if tc.subscriptionFirst {
					tasks, err = testHandler.Queries.PromoteDueDeferredTasksForRuntime(context.Background(), db.PromoteDueDeferredTasksForRuntimeParams{RuntimeID: parseUUID(retryScene.runtime), RuntimeStaleSecs: 120})
				} else {
					tasks, err = testHandler.Queries.PromoteDueDeferredTasksForRuntimes(context.Background(), db.PromoteDueDeferredTasksForRuntimesParams{RuntimeIds: []pgtype.UUID{parseUUID(retryScene.runtime)}, RuntimeStaleSecs: 120})
				}
				if err != nil {
					t.Fatal(err)
				}
				for _, task := range tasks {
					if uuidToString(task.ID) == retry {
						return true
					}
				}
				return false
			}
			if tc.subscriptionFirst {
				if promote() {
					t.Fatal("retry passed earlier or higher priority subscription")
				}
				sweep()
				if got := eventTestRead(t, uuidToString(sub.ID)); got.Status != "queued" {
					t.Fatalf("subscription did not release: %s", got.Status)
				}
				if !promote() {
					t.Fatal("retry did not release after subscription")
				}
			} else {
				sweep()
				if got := eventTestRead(t, uuidToString(sub.ID)); got.Status != "waiting" {
					t.Fatalf("subscription passed higher priority retry: %s", got.Status)
				}
				if !promote() {
					t.Fatal("higher-priority retry did not release")
				}
				eventTestDue(t, uuidToString(sub.ID))
				sweep()
				if got := eventTestRead(t, uuidToString(sub.ID)); got.Status != "queued" {
					t.Fatalf("lower priority subscription did not release: %s", got.Status)
				}
			}
		})
	}
}

func TestSubscriptionInheritsIssuePriority(t *testing.T) {
	s := newEventTestScene(t, "inherit wait priority")
	eventTestSQL(t, "UPDATE issue SET priority='high' WHERE id=$1", s.issue)
	condition := eventCondition{Kind: "runtime.online", RuntimeID: s.runtime}
	inherited := subscribeEventTest(t, s, eventSubscribeRequest{Condition: condition}, 201)
	override := subscribeEventTest(t, s, eventSubscribeRequest{Condition: condition, Priority: "none"}, 201)
	if !inherited.Priority.Valid || inherited.Priority.Int32 != 3 || !override.Priority.Valid || override.Priority.Int32 != 0 {
		t.Fatalf("inherited priority=%+v, override=%+v", inherited.Priority, override.Priority)
	}
}

func TestEligibleSubscriptionBypassesEventuallyRelease(t *testing.T) {
	low := newEventTestScene(t, "aging low subscription")
	condition := eventCondition{Kind: "quota.available", Provider: "codex", MinRemaining: 10}
	wait := subscribeEventTest(t, low, eventSubscribeRequest{Condition: condition, Priority: "low"}, 201)
	eventTestSQL(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", low.task)
	eventTestSQL(t, "UPDATE event_subscription SET created_at=created_at-interval '6 hours' WHERE id=$1", wait.ID)
	sweep := func(remaining string) {
		t.Helper()
		snapshot := eventQuotaSnapshot(t, time.Now(), remaining)
		if _, err := testHandler.sweepOneEvent(context.Background(), map[string]agentquota.Response{testWorkspaceID: snapshot}); err != nil {
			t.Fatal(err)
		}
	}
	sweep(`[{"remaining":0}]`)
	if got := eventTestRead(t, uuidToString(wait.ID)); got.PriorityBypasses != 0 {
		t.Fatalf("unavailable resource aged wait: %+v", got)
	}
	for i := 0; i < 3; i++ {
		high := newEventTestScene(t, fmt.Sprintf("aging high subscription %d", i))
		competitor := subscribeEventTest(t, high, eventSubscribeRequest{Condition: condition, Priority: "urgent"}, 201)
		eventTestSQL(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", high.task)
		eventTestDue(t, uuidToString(wait.ID))
		sweep(`[{"remaining":45}]`)
		if got := eventTestRead(t, uuidToString(competitor.ID)); got.Status != "queued" {
			t.Fatalf("high wait did not release: %+v", got)
		}
		sweep(`[{"remaining":45}]`)
		got := eventTestRead(t, uuidToString(wait.ID))
		if got.Status != "waiting" || got.PriorityBypasses != int32(i+1) {
			t.Fatalf("eligible bypass %d: %+v", i+1, got)
		}
		eventTestSQL(t, "UPDATE event_subscription SET finished_at=now()-interval '2 minutes' WHERE id=$1", competitor.ID)
	}
	high := newEventTestScene(t, "aging later urgent")
	subscribeEventTest(t, high, eventSubscribeRequest{Condition: condition, Priority: "urgent"}, 201)
	eventTestSQL(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", high.task)
	eventTestDue(t, uuidToString(wait.ID))
	sweep(`[{"remaining":45}]`)
	got := eventTestRead(t, uuidToString(wait.ID))
	if got.Status != "queued" {
		t.Fatalf("aged wait did not win: %+v", got)
	}
	task, err := testHandler.Queries.GetAgentTask(context.Background(), got.TaskID)
	if err != nil || task.Priority != 1 || task.PriorityBypasses != 3 {
		t.Fatalf("queued continuation did not retain base priority and earned boost: %+v err=%v", task, err)
	}
}

func TestEligibleRetryBypassesEventuallyRelease(t *testing.T) {
	scene := newEventTestScene(t, "aging low retry")
	eventTestSQL(t, "UPDATE agent_task_queue SET status='failed',failure_reason='agent_error.provider_quota_limit' WHERE id=$1", scene.task)
	retry := dbfx.Task(t, scene.agent, testutil.Cols{
		"runtime_id": scene.runtime, "issue_id": scene.issue, "status": "deferred",
		"retry_of_task_id": scene.task, "priority": 1, "fire_at": testutil.Raw("now()-interval '1 minute'"),
		"created_at": testutil.Raw("now()-interval '6 hours'"),
	})
	condition := eventCondition{Kind: "quota.available", Provider: "codex", MinRemaining: 10}
	promote := func() bool {
		t.Helper()
		tasks, err := testHandler.Queries.PromoteDueDeferredTasksForRuntime(context.Background(), db.PromoteDueDeferredTasksForRuntimeParams{RuntimeID: parseUUID(scene.runtime), RuntimeStaleSecs: 120})
		if err != nil {
			t.Fatal(err)
		}
		for _, task := range tasks {
			if uuidToString(task.ID) == retry {
				return true
			}
		}
		return false
	}
	for i := 0; i < 4; i++ {
		high := newEventTestScene(t, fmt.Sprintf("retry bypass %d", i))
		competing := subscribeEventTest(t, high, eventSubscribeRequest{Condition: condition, Priority: "urgent"}, 201)
		eventTestSQL(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", high.task)
		if i == 3 {
			if !promote() {
				t.Fatal("aged older retry did not win against later urgent work")
			}
			return
		}
		if promote() {
			t.Fatal("low retry was promoted before higher-ranked subscription")
		}
		var before int
		if err := testPool.QueryRow(context.Background(), "SELECT priority_bypasses FROM agent_task_queue WHERE id=$1", retry).Scan(&before); err != nil || before != i {
			t.Fatalf("unconfirmed subscription did not earn another bypass: count=%d err=%v", before, err)
		}
		snapshot := eventQuotaSnapshot(t, time.Now(), `[{"remaining":45}]`)
		if _, err := testHandler.sweepOneEvent(context.Background(), map[string]agentquota.Response{testWorkspaceID: snapshot}); err != nil {
			t.Fatal(err)
		}
		if got := eventTestRead(t, uuidToString(competing.ID)); got.Status != "queued" {
			t.Fatalf("competing subscription was not released: %+v", got)
		}
		eventTestSQL(t, "UPDATE event_subscription SET finished_at=now()-interval '2 minutes' WHERE id=$1", competing.ID)
	}
}

func TestQueuedWaitAgesOnlyAfterCompetingClaims(t *testing.T) {
	scene := newEventTestScene(t, "aging queued retry")
	eventTestSQL(t, "UPDATE agent_task_queue SET status='failed' WHERE id=$1", scene.task)
	retry := dbfx.Task(t, scene.agent, testutil.Cols{
		"runtime_id": scene.runtime, "issue_id": scene.issue, "status": "queued",
		"retry_of_task_id": scene.task, "priority": 1,
		"created_at": testutil.Raw("now()-interval '6 hours'"),
	})
	for i := 0; i < 4; i++ {
		issue := dbfx.Issue(t, fmt.Sprintf("fresh urgent task %d", i))
		high := dbfx.Task(t, scene.agent, testutil.Cols{
			"runtime_id": scene.runtime, "issue_id": issue, "status": "queued", "priority": 4,
		})
		claimed, err := testHandler.TaskService.ClaimTaskForRuntime(context.Background(), parseUUID(scene.runtime), false)
		if err != nil || claimed == nil {
			t.Fatalf("claim %d: task=%+v err=%v", i, claimed, err)
		}
		if i == 3 {
			if uuidToString(claimed.ID) != retry {
				t.Fatalf("aged older retry lost to fresh urgent task: %+v", claimed)
			}
			return
		}
		if uuidToString(claimed.ID) != high {
			t.Fatalf("fresh urgent task lost before retry earned boost: %+v", claimed)
		}
		var bypasses int
		if err := testPool.QueryRow(context.Background(), "SELECT priority_bypasses FROM agent_task_queue WHERE id=$1", retry).Scan(&bypasses); err != nil || bypasses != i+1 {
			t.Fatalf("claim %d: bypasses=%d err=%v", i, bypasses, err)
		}
		eventTestSQL(t, "UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE id=$1", high)
	}
}

func TestMappedQuotaWaitSharesRetryOrdering(t *testing.T) {
	t.Setenv("MULTICA_RUNTIME_QUOTA_ACCOUNTS", `{"freehand":"codex"}`)
	subScene := newEventTestScene(t, "mapped quota subscription")
	retryScene := newEventTestScene(t, "mapped quota retry")
	eventTestSQL(t, "UPDATE agent_runtime SET provider='freehand' WHERE id=$1", subScene.runtime)
	sub := subscribeEventTest(t, subScene, eventSubscribeRequest{Condition: eventCondition{Kind: "quota.available", Provider: "freehand", MinRemaining: 10}, Priority: "urgent"}, 201)
	if got := eventTestRead(t, uuidToString(sub.ID)); got.ResourceKey != "quota:codex" {
		t.Fatalf("wrong account resource key: %s", got.ResourceKey)
	}
	eventTestSQL(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", subScene.task)
	eventTestSQL(t, "UPDATE agent_task_queue SET status='failed',failure_reason='agent_error.provider_quota_limit' WHERE id=$1", retryScene.task)
	retry := dbfx.Task(t, retryScene.agent, testutil.Cols{"runtime_id": retryScene.runtime, "issue_id": retryScene.issue, "status": "deferred", "retry_of_task_id": retryScene.task, "priority": 1, "fire_at": testutil.Raw("now()-interval '1 minute'")})
	promote := func() bool {
		t.Helper()
		tasks, err := testHandler.Queries.PromoteDueDeferredTasksForRuntime(context.Background(), db.PromoteDueDeferredTasksForRuntimeParams{RuntimeID: parseUUID(retryScene.runtime), RuntimeStaleSecs: 120, QuotaAccountMapping: agentquota.RuntimeAccountMappingsJSON()})
		if err != nil {
			t.Fatal(err)
		}
		for _, task := range tasks {
			if uuidToString(task.ID) == retry {
				return true
			}
		}
		return false
	}
	if promote() {
		t.Fatal("lower-priority retry passed a quota wait on its mapped account")
	}
	now := time.Now().Format(time.RFC3339)
	var snapshot agentquota.Response
	if err := json.Unmarshal([]byte(`{"configured":true,"source":"bridge","fetched_at":"`+now+`","accounts":[{"provider":"codex","read_at":"`+now+`","windows":[{"remaining":40}]}]}`), &snapshot); err != nil {
		t.Fatal(err)
	}
	if _, err := testHandler.sweepOneEvent(context.Background(), map[string]agentquota.Response{testWorkspaceID: snapshot}); err != nil {
		t.Fatal(err)
	}
	if got := eventTestRead(t, uuidToString(sub.ID)); got.Status != "queued" {
		t.Fatalf("mapped subscription did not dispatch: %+v", got)
	}
	if !promote() {
		t.Fatal("retry did not promote after mapped subscription")
	}
}
