package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/agentquota"
	"github.com/multica-ai/multica/server/internal/testutil"
)

type eventTestScene struct{ agent, issue, runtime, task string }

func newEventTestScene(t *testing.T, name string) eventTestScene {
	t.Helper()
	rt := dbfx.Runtime(t, name+" runtime", testutil.Cols{"provider": "codex", "last_seen_at": testutil.Raw("now()")})
	agent := dbfx.Agent(t, name, rt)
	issue := dbfx.Issue(t, name, testutil.Cols{"status": "in_progress", "assignee_type": "agent", "assignee_id": agent})
	task := dbfx.Task(t, agent, testutil.Cols{"runtime_id": rt, "issue_id": issue, "status": "running", "originator_user_id": testUserID, "accountable_user_id": testUserID, "originator_source": "direct_human"})
	dbfx.Cleanup(t, "DELETE FROM agent_task_queue WHERE agent_id=$1", agent)
	dbfx.Cleanup(t, "DELETE FROM comment WHERE issue_id=$1", issue)
	dbfx.Cleanup(t, "DELETE FROM compute_event WHERE owner_task_id=$1", task)
	dbfx.Cleanup(t, "DELETE FROM event_subscription WHERE agent_id=$1", agent)
	return eventTestScene{agent, issue, rt, task}
}

func (s eventTestScene) request(method, path string, body any) *http.Request {
	r := newRequest(method, path, body)
	r.Header.Set("X-Actor-Source", "task_token")
	r.Header.Set("X-Agent-ID", s.agent)
	r.Header.Set("X-Task-ID", s.task)
	return r
}

func subscribeEventTest(t *testing.T, s eventTestScene, body eventSubscribeRequest, want int) eventSubscription {
	t.Helper()
	var out eventSubscription
	testutil.Call(t, testHandler.SubscribeEvent, s.request("POST", "/api/events", body)).Want(want).JSON(&out)
	return out
}

func eventTestRead(t *testing.T, id string) eventSubscription {
	t.Helper()
	out, err := scanEvent(testPool.QueryRow(context.Background(), "SELECT "+eventFields+" FROM event_subscription WHERE id=$1", id))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func eventTestSQL(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := testPool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func eventTestDue(t *testing.T, id string) {
	t.Helper()
	eventTestSQL(t, "UPDATE event_subscription SET next_check_at=now() WHERE id=$1", id)
}

func TestEventSubscriptionRuntimeOwnershipIdempotencyExpiry(t *testing.T) {
	s := newEventTestScene(t, "event runtime")
	foreign := newEventTestScene(t, "other event target")
	condition := eventCondition{Kind: "runtime.online", RuntimeID: s.runtime}
	bad := eventSubscribeRequest{Condition: condition, IssueID: foreign.issue}
	testutil.Call(t, testHandler.SubscribeEvent, s.request("POST", "/api/events", bad)).Want(http.StatusForbidden)
	bad = eventSubscribeRequest{Condition: eventCondition{Kind: "runtime.online", RuntimeID: "invalid"}}
	testutil.Call(t, testHandler.SubscribeEvent, s.request("POST", "/api/events", bad)).Want(http.StatusBadRequest)
	body := eventSubscribeRequest{Condition: condition, IdempotencyKey: "wait-runtime"}
	first := subscribeEventTest(t, s, body, http.StatusCreated)
	again := subscribeEventTest(t, s, body, http.StatusOK)
	if first.ID != again.ID || first.Status != "waiting" || first.TaskID.Valid {
		t.Fatalf("unexpected initial subscriptions %+v %+v", first, again)
	}
	id := uuidToString(first.ID)
	testutil.Call(t, testHandler.GetEventSubscription, withURLParam(foreign.request("GET", "/api/events/"+id, nil), "subscriptionId", id)).Want(http.StatusNotFound)
	var list []eventSubscription
	testutil.Call(t, testHandler.ListEventSubscriptions, s.request("GET", "/api/events", nil)).Want(200).JSON(&list)
	if len(list) != 1 || list[0].ID != first.ID {
		t.Fatalf("unexpected list: %+v", list)
	}
	testHandler.SweepEventSubscriptions(context.Background())
	if got := eventTestRead(t, id); got.Status != "waiting" {
		t.Fatalf("woke active conversation: %+v", got)
	}
	cancelled := subscribeEventTest(t, s, eventSubscribeRequest{Condition: condition}, 201)
	cancelID := uuidToString(cancelled.ID)
	var result eventSubscription
	testutil.Call(t, testHandler.CancelEventSubscription, withURLParam(s.request("DELETE", "/api/events/"+cancelID, nil), "subscriptionId", cancelID)).Want(200).JSON(&result)
	if result.Status != "cancelled" {
		t.Fatalf("cancel: %+v", result)
	}
	expired := subscribeEventTest(t, s, eventSubscribeRequest{Condition: condition}, 201)
	eventTestSQL(t, "UPDATE event_subscription SET expires_at=now()-interval '1 second' WHERE id=$1", expired.ID)
	eventTestSQL(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", s.task)
	// Old online flag without a fresh heartbeat is insufficient.
	eventTestSQL(t, "UPDATE agent_runtime SET last_seen_at=now()-interval '1 hour' WHERE id=$1", s.runtime)
	eventTestDue(t, id)
	testHandler.SweepEventSubscriptions(context.Background())
	if got := eventTestRead(t, id); got.Status != "waiting" {
		t.Fatalf("stale runtime woke task: %+v", got)
	}
	if got := eventTestRead(t, uuidToString(expired.ID)); got.Status != "expired" || got.TaskID.Valid {
		t.Fatalf("expiry: %+v", got)
	}
	eventTestSQL(t, "UPDATE agent_runtime SET last_seen_at=now() WHERE id=$1", s.runtime)
	eventTestDue(t, id)
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() { testHandler.SweepEventSubscriptions(context.Background()) })
	}
	wg.Wait()
	got := eventTestRead(t, id)
	if got.Status != "queued" || !got.TaskID.Valid {
		t.Fatalf("not woken: %+v", got)
	}
	var count int
	if err := testPool.QueryRow(context.Background(), "SELECT count(*) FROM agent_task_queue WHERE trigger_evidence_ref_id=$1", got.ID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("duplicate or missing wake: %d, %v", count, err)
	}
}

func TestEventSubscriptionCapacityAndQuotaThrottle(t *testing.T) {
	for _, kind := range []string{"compute.capacity", "quota.available"} {
		t.Run(kind, func(t *testing.T) {
			a := newEventTestScene(t, "resource a "+kind)
			b := newEventTestScene(t, "resource b "+kind)
			h := *testHandler
			h.Compute = NewComputeStore()
			condition := eventCondition{Kind: kind, Provider: "codex", MinRemaining: 10}
			if kind == "compute.capacity" {
				condition = eventCondition{Kind: kind, Host: "event-host", MinCores: 1, MinMemoryBytes: 128}
				rep := computeReport{WorkspaceID: testWorkspaceID, DaemonID: "event-host", MachineID: "one-physical-machine", Host: json.RawMessage(`{"cpus":2,"load1":1,"jobs_cores":1,"mem_available_bytes":1024}`)}
				dbfx.Cleanup(t, "DELETE FROM event_compute_host WHERE workspace_id=$1 AND daemon_id=$2", testWorkspaceID, rep.DaemonID)
				if err := h.recordEventHost(context.Background(), rep); err != nil {
					t.Fatal(err)
				}
			}
			register := func(scene eventTestScene) eventSubscription {
				var out eventSubscription
				testutil.Call(t, h.SubscribeEvent, scene.request("POST", "/api/events", eventSubscribeRequest{Condition: condition})).Want(201).JSON(&out)
				eventTestSQL(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", scene.task)
				return out
			}
			first, second := register(a), register(b)
			snapshot := eventQuotaSnapshot(t, time.Now(), `[{"remaining":45},{"remaining":20}]`)
			quotas := map[string]agentquota.Response{testWorkspaceID: snapshot}
			sweep := func() {
				t.Helper()
				for range 3 {
					if _, err := h.sweepOneEvent(context.Background(), quotas); err != nil {
						t.Fatal(err)
					}
				}
			}
			if kind == "compute.capacity" {
				eventTestSQL(t, "UPDATE event_compute_host SET reported_at=now()-interval '3 minutes' WHERE workspace_id=$1 AND daemon_id='event-host'", testWorkspaceID)
				sweep()
				if got := eventTestRead(t, uuidToString(first.ID)); got.Status != "waiting" {
					t.Fatalf("stale host woke subscription: %+v", got)
				}
				eventTestSQL(t, "UPDATE event_compute_host SET reported_at=now() WHERE workspace_id=$1 AND daemon_id='event-host'", testWorkspaceID)
				eventTestDue(t, uuidToString(first.ID))
				eventTestDue(t, uuidToString(second.ID))
			}
			// Competing evaluator instances must share the same throttle
			// even when both see a ready capacity or quota snapshot.
			var wg sync.WaitGroup
			errs := make(chan error, 3)
			for range 3 {
				wg.Go(func() {
					cache := map[string]agentquota.Response{testWorkspaceID: snapshot}
					_, err := h.sweepOneEvent(context.Background(), cache)
					errs <- err
				})
			}
			wg.Wait()
			close(errs)
			for err := range errs {
				if err != nil {
					t.Fatal(err)
				}
			}
			one, two := eventTestRead(t, uuidToString(first.ID)), eventTestRead(t, uuidToString(second.ID))
			if one.Status != "queued" || two.Status != "waiting" {
				t.Fatalf("expected one FIFO wake, got %s %s", one.Status, two.Status)
			}
			eventTestSQL(t, "UPDATE event_subscription SET finished_at=now()-interval '2 minutes' WHERE id=$1", one.ID)
			eventTestDue(t, uuidToString(two.ID))
			sweep()
			if got := eventTestRead(t, uuidToString(two.ID)); got.Status != "queued" || !got.TaskID.Valid {
				t.Fatalf("later waiter did not progress: %+v", got)
			}
		})
	}
}

func eventQuotaSnapshot(t *testing.T, at time.Time, windows string) agentquota.Response {
	t.Helper()
	raw := `{"configured":true,"source":"bridge","fetched_at":"` + at.UTC().Format(time.RFC3339Nano) + `","accounts":[{"provider":"codex","windows":` + windows + `}]}`
	var snapshot agentquota.Response
	if err := json.Unmarshal([]byte(raw), &snapshot); err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func TestEventQuotaRequiresFreshKnownWindows(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		windows string
		age     time.Duration
		ready   bool
	}{
		{`[{"remaining":40},{"remaining":20}]`, 0, true},
		{`[{"remaining":40},{}]`, 0, false},
		{`[{"remaining":0,"resets_at":"2000-01-01T00:00:00Z"}]`, 0, false},
		{`[{"remaining":99}]`, time.Hour, false},
	} {
		snapshot := eventQuotaSnapshot(t, now.Add(-tc.age), tc.windows)
		if _, got := eventQuotaReady(snapshot, "codex", 10, now); got != tc.ready {
			t.Fatalf("%s age %v ready=%v want %v", tc.windows, tc.age, got, tc.ready)
		}
	}
}

func TestEventComputeTerminalReportRestartAndCallbackDedup(t *testing.T) {
	s := newEventTestScene(t, "compute terminal")
	// Make daemon callback ownership explicit.
	eventTestSQL(t, "UPDATE agent_runtime SET daemon_id='event-compute-daemon' WHERE id=$1", s.runtime)
	dbfx.Agent(t, ComputeSupervisorAgentName, s.runtime)
	job := ComputeJob{ID: "event-compute-job", Status: "succeeded", OwnerIssueID: s.issue, OwnerAgentID: s.agent, OwnerTaskID: s.task}
	report := computeReport{WorkspaceID: testWorkspaceID, Jobs: []ComputeJob{job}}
	for range 2 {
		if err := testHandler.recordComputeEvents(context.Background(), report); err != nil {
			t.Fatal(err)
		}
	}
	// Fresh handler/snapshot simulates a server restart with no callback yet.
	h := *testHandler
	h.Compute = NewComputeStore()
	var sub eventSubscription
	testutil.Call(t, h.SubscribeEvent, s.request("POST", "/api/events", eventSubscribeRequest{Condition: eventCondition{Kind: "compute.finished", JobID: job.ID}})).Want(201).JSON(&sub)
	eventTestSQL(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", s.task)
	h.SweepEventSubscriptions(context.Background())
	got := eventTestRead(t, uuidToString(sub.ID))
	if got.Status != "queued" || !got.TaskID.Valid {
		t.Fatalf("terminal report not recovered: %+v", got)
	}
	body := map[string]any{"daemon_id": "event-compute-daemon", "content": "completed computation", "wake_agent": true, "job_id": job.ID, "terminal_state": "succeeded"}
	var first, second computeCallbackResponse
	testutil.Call(t, h.PostComputeCallback, computeCallbackReq(s.task, body)).Want(201).JSON(&first)
	testutil.Call(t, h.PostComputeCallback, computeCallbackReq(s.task, body)).Want(201).JSON(&second)
	if first.CommentID == "" || first.CommentID != second.CommentID {
		t.Fatalf("callback repeated: %+v %+v", first, second)
	}
	h.SweepEventSubscriptions(context.Background())
	var count int
	if err := testPool.QueryRow(context.Background(), "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND id<>$2", s.issue, s.task).Scan(&count); err != nil || count != 1 {
		t.Fatalf("callback duplicate wake: %d, %v", count, err)
	}
}

func TestEventComputeCallbackFirstAndProspectiveRegistration(t *testing.T) {
	s := newEventTestScene(t, "compute callback first")
	eventTestSQL(t, "UPDATE agent_runtime SET daemon_id='event-compute-daemon' WHERE id=$1", s.runtime)
	dbfx.Agent(t, ComputeSupervisorAgentName, s.runtime)
	jobID := "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	// The local submit response may precede the first daemon report. Only the
	// current task can register in this state, and later evidence must match.
	sub := subscribeEventTest(t, s, eventSubscribeRequest{Condition: eventCondition{Kind: "compute.finished", JobID: jobID}}, 201)
	body := map[string]any{"daemon_id": "event-compute-daemon", "content": "failed computation", "wake_agent": true, "job_id": jobID, "terminal_state": "failed"}
	var first, again computeCallbackResponse
	testutil.Call(t, testHandler.PostComputeCallback, computeCallbackReq(s.task, body)).Want(201).JSON(&first)
	testutil.Call(t, testHandler.PostComputeCallback, computeCallbackReq(s.task, body)).Want(201).JSON(&again)
	if first.CommentID != again.CommentID {
		t.Fatalf("not idempotent: %+v %+v", first, again)
	}
	testHandler.SweepEventSubscriptions(context.Background())
	if got := eventTestRead(t, uuidToString(sub.ID)); got.Status != "waiting" {
		t.Fatalf("woke while task active: %+v", got)
	}
	eventTestSQL(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", s.task)
	eventTestSQL(t, "UPDATE event_subscription SET next_check_at=now() WHERE agent_id=$1", s.agent)
	h := *testHandler
	h.Compute = NewComputeStore()
	h.SweepEventSubscriptions(context.Background())
	got := eventTestRead(t, uuidToString(sub.ID))
	if got.Status != "queued" || !got.TaskID.Valid {
		t.Fatalf("not resumed: %+v", got)
	}
	var count, distinct int
	if err := testPool.QueryRow(context.Background(), "SELECT count(*),count(DISTINCT task_id) FROM event_subscription WHERE agent_id=$1 AND status='queued'", s.agent).Scan(&count, &distinct); err != nil || count != 2 || distinct != 1 {
		t.Fatalf("callback and subscription did not converge: rows=%d tasks=%d err=%v", count, distinct, err)
	}
}

func TestEventSubscriptionDirectChat(t *testing.T) {
	rt := dbfx.Runtime(t, "event chat runtime")
	agent := dbfx.Agent(t, "event chat agent", rt)
	chat := dbfx.ChatSession(t, agent, testutil.Cols{"runtime_id": rt})
	task := dbfx.Task(t, agent, testutil.Cols{"runtime_id": rt, "chat_session_id": chat, "status": "running", "originator_user_id": testUserID, "accountable_user_id": testUserID, "originator_source": "direct_human"})
	dbfx.Cleanup(t, "DELETE FROM agent_task_queue WHERE agent_id=$1", agent)
	dbfx.Cleanup(t, "DELETE FROM event_subscription WHERE agent_id=$1", agent)
	s := eventTestScene{agent: agent, runtime: rt, task: task}
	sub := subscribeEventTest(t, s, eventSubscribeRequest{Condition: eventCondition{Kind: "runtime.online", RuntimeID: rt}}, 201)
	if uuidToString(sub.ChatSessionID) != chat || sub.IssueID.Valid {
		t.Fatalf("wrong destination: %+v", sub)
	}
	eventTestSQL(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", task)
	testHandler.SweepEventSubscriptions(context.Background())
	got := eventTestRead(t, uuidToString(sub.ID))
	if got.Status != "queued" {
		t.Fatalf("chat not queued: %+v", got)
	}
	var message string
	if err := testPool.QueryRow(context.Background(), "SELECT content FROM chat_message WHERE chat_session_id=$1 AND task_id=$2", chat, got.TaskID).Scan(&message); err != nil || !strings.Contains(message, "runtime.online") {
		t.Fatalf("missing chat input: %q, %v", message, err)
	}
}
