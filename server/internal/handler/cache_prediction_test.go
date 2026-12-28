package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/cachemeter"
	"github.com/multica-ai/multica/server/internal/cacheprediction"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestCachePredictionFrozenForecastAndWorkspace(t *testing.T) {
	agent := dbfx.Agent(t, "cache-prediction", testRuntimeID)
	issue := dbfx.Issue(t, "cache prediction")
	model := "cache-prediction-test"
	session := "cache-prediction-session"
	work := "/work/cache-prediction"
	start := time.Now().UTC().Truncate(time.Millisecond).Add(-time.Hour)
	firstID := dbfx.Task(t, agent, testutil.Cols{"issue_id": issue, "runtime_id": testRuntimeID, "status": "completed", "session_id": session, "work_dir": work, "created_at": start, "started_at": start, "completed_at": start.Add(time.Minute)})
	next := start.Add(time.Minute * 10)
	nextID := dbfx.Task(t, agent, testutil.Cols{"issue_id": issue, "runtime_id": testRuntimeID, "status": "running", "session_id": session, "work_dir": work, "created_at": next, "started_at": next})
	first := cachemeter.Observation{Provider: "codex", Model: model, SessionID: session, WorkDir: work, Version: cachemeter.Version, ObservedAt: start.Add(time.Minute),
		First: &cachemeter.Request{At: start.Add(time.Second), Key: strings.Repeat("a", 64), Input: 100, CacheRead: 50},
		Last:  &cachemeter.Request{At: start.Add(30 * time.Second), Key: strings.Repeat("b", 64), Input: 100, CacheRead: 70}}
	t.Cleanup(func() { dbfx.Exec(t, "DELETE FROM task_cache_observation WHERE task_id IN ($1,$2)", firstID, nextID) })
	post := func(id string, o cachemeter.Observation) {
		testutil.Call(t, testHandler.ReportTaskCacheObservation, daemonTaskRequest(t, "/api/daemon/tasks/"+id+"/cache-observation", id, o)).Want(http.StatusOK)
	}
	first.FreshSession = true
	post(firstID, first)
	dbfx.Exec(t, "UPDATE task_cache_observation SET received_at=$2 WHERE task_id=$1", firstID, start.Add(time.Minute))
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='queued',started_at=NULL WHERE id=$1", nextID)
	for _, compacted := range []bool{false, true} {
		dbfx.Exec(t, "UPDATE task_cache_observation SET is_compacted=$2 WHERE task_id=$1", firstID, compacted)
		var state struct{ Sessions []cacheSessionPrediction }
		testutil.Call(t, testHandler.CacheStatus, newRequest(http.MethodGet, "/api/cache/status?format=summary&issue="+issue, nil)).Want(http.StatusOK).JSON(&state)
		if len(state.Sessions) != 1 || state.Sessions[0].Prediction == nil {
			t.Fatal("fresh or internally compacted completed session must predict")
		}
	}
	dbfx.Exec(t, "UPDATE agent_task_queue SET force_fresh_session=true WHERE id=$1", nextID)
	var freshState struct{ Sessions []cacheSessionPrediction }
	testutil.Call(t, testHandler.CacheStatus, newRequest(http.MethodGet, "/api/cache/status?format=summary&issue="+issue, nil)).Want(http.StatusOK).JSON(&freshState)
	if len(freshState.Sessions) != 1 || freshState.Sessions[0].Status != "fresh_session" || freshState.Sessions[0].Prediction != nil {
		t.Fatal("known next fresh session must suppress forecast")
	}
	dbfx.Exec(t, "UPDATE agent_task_queue SET force_fresh_session=false WHERE id=$1", nextID)
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='running',started_at=$2 WHERE id=$1", nextID, next)
	task, err := testHandler.Queries.GetAgentTask(t.Context(), parseUUID(nextID))
	if err != nil {
		t.Fatal(err)
	}
	// A blocked workspace snapshot must not delay the start or refresh callback.
	ws := testHandler.cacheWorkspace(testWorkspaceID)
	if !ws.lock(t.Context()) {
		t.Fatal("failed to acquire workspace")
	}
	started := time.Now()
	done := testHandler.queueCacheStart(testWorkspaceID, task)
	refreshed := testHandler.queueCacheRefresh(testWorkspaceID)
	if time.Since(started) > 100*time.Millisecond {
		t.Fatal("callback work was synchronous")
	}
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='completed',completed_at=$2 WHERE id=$1", nextID, next.Add(time.Minute))
	ws.unlock()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("forecast worker stalled")
	}
	select {
	case <-refreshed:
	case <-time.After(20 * time.Second):
		t.Fatal("refresh worker stalled")
	}
	late, err := testHandler.Queries.GetAgentTask(t.Context(), parseUUID(nextID))
	if err != nil || len(late.CachePrediction) != 0 {
		t.Fatal("late forecast must not be recorded")
	}
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='running',completed_at=NULL WHERE id=$1", nextID)
	dbfx.Exec(t, "UPDATE task_cache_observation SET received_at=$2 WHERE task_id=$1", firstID, next.Add(time.Second))
	<-testHandler.queueCacheStart(testWorkspaceID, task)
	late, err = testHandler.Queries.GetAgentTask(t.Context(), parseUUID(nextID))
	if err != nil || len(late.CachePrediction) != 0 {
		t.Fatal("post-start measurement must not be used")
	}
	dbfx.Exec(t, "UPDATE task_cache_observation SET received_at=$2 WHERE task_id=$1", firstID, start.Add(time.Minute))
	<-testHandler.queueCacheStart(testWorkspaceID, task)
	task, err = testHandler.Queries.GetAgentTask(t.Context(), parseUUID(nextID))
	if err != nil || len(task.CachePrediction) == 0 {
		t.Fatalf("missing pre-request forecast: %v", err)
	}
	before := string(task.CachePrediction)
	var forecast struct{ P, Q float64 }
	if err = json.Unmarshal(task.CachePrediction, &forecast); err != nil {
		t.Fatal(err)
	}
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='completed',completed_at=$2 WHERE id=$1", nextID, next.Add(time.Minute))
	second := first
	second.FreshSession = false
	second.ObservedAt = next.Add(time.Minute)
	second.First = &cachemeter.Request{At: next.Add(time.Second), Key: strings.Repeat("c", 64), Input: 100, CacheRead: 80}
	second.Last = second.First
	second.PrecedingRequestAt = &first.Last.At
	second.PrecedingRequestKey = first.Last.Key
	post(nextID, second)
	// The second outcome is already completed by this cutoff, but had not
	// been received yet. It must not leak into a historical forecast.
	historical := &cacheWorkspace{engine: newCacheEngine()}
	available, err := testHandler.syncCacheObservations(t.Context(), testWorkspaceID, historical, next.Add(2*time.Minute))
	if err != nil || len(available) != 0 {
		t.Fatalf("late receipt entered historical forecast: %d %v", len(available), err)
	}
	// Retries must leave the forecast fixed even though its outcome is now known.
	testHandler.recordCacheStart(t.Context(), testWorkspaceID, task)
	task, err = testHandler.Queries.GetAgentTask(t.Context(), parseUUID(nextID))
	if err != nil || string(task.CachePrediction) != before {
		t.Fatalf("forecast changed after outcome: %v", err)
	}
	var result struct {
		Models []struct {
			Path cacheprediction.Path
			cacheprediction.Posterior
			Calibration *cacheCalibration
		}
		Sessions []cacheSessionPrediction
	}
	testutil.Call(t, testHandler.CacheStatus, newRequest(http.MethodGet, "/api/cache/status?format=summary&issue="+issue, nil)).Want(http.StatusOK).JSON(&result)
	found := false
	for _, m := range result.Models {
		if m.Path.Model == model {
			found = true
			if m.Samples != 1 || m.Calibration == nil || m.Calibration.N != 1 || m.Calibration.Brier != (1-forecast.P)*(1-forecast.P) {
				t.Fatalf("model samples/calibration incorrect: %+v", m.Calibration)
			}
			if len(m.Calibration.Daily) != 1 || m.Calibration.Daily[0].N != 1 || m.Calibration.Daily[0].Brier != m.Calibration.Brier || m.Calibration.Daily[0].Day != second.First.At.UTC().Format("2006-01-02") {
				t.Fatalf("daily calibration: %+v", m.Calibration.Daily)
			}
		}
	}
	if !found || len(result.Sessions) != 1 || result.Sessions[0].Prediction == nil || len(result.Sessions[0].LocalEvidence) == 0 {
		t.Fatalf("missing session forecast: model=%v sessions=%d", found, len(result.Sessions))
	}
	// Drop only the in-memory posterior, as on restart, and recover from
	// the durable ledger with the same stored forecast and observed outcome.
	testHandler.cachePredictions.Delete(testWorkspaceID)
	var recovered struct {
		Models []struct {
			Path cacheprediction.Path
			cacheprediction.Posterior
			Calibration *cacheCalibration
		}
	}
	testutil.Call(t, testHandler.CacheStatus, newRequest(http.MethodGet, "/api/cache/status?format=summary&issue="+issue, nil)).Want(http.StatusOK).JSON(&recovered)
	if len(recovered.Models) != 1 || recovered.Models[0].Samples != 1 || recovered.Models[0].Calibration == nil || recovered.Models[0].Calibration.N != 1 {
		t.Fatal("restart lost durable evidence or calibration")
	}
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			testutil.Call(t, testHandler.CacheStatus, newRequest(http.MethodGet, "/api/cache/status?format=summary&issue="+issue, nil)).Want(http.StatusOK)
		})
	}
	wg.Wait()
	// The last request on a changed model is itself a valid cache boundary.
	dbfx.Exec(t, "UPDATE task_cache_observation SET model='changed-model' WHERE task_id=$1", nextID)
	var changedState struct{ Sessions []cacheSessionPrediction }
	testutil.Call(t, testHandler.CacheStatus, newRequest(http.MethodGet, "/api/cache/status?format=summary&issue="+issue, nil)).Want(http.StatusOK).JSON(&changedState)
	if len(changedState.Sessions) != 1 || changedState.Sessions[0].Prediction == nil || changedState.Sessions[0].Path.Model != "changed-model" {
		t.Fatal("model switch with measured last request must predict")
	}
	dbfx.Exec(t, "UPDATE task_cache_observation SET model='cache-prediction-test' WHERE task_id=$1", nextID)
	// Known continuity boundaries must not be evaluated on a reuse curve.
	for _, tc := range []struct{ update, reset, status string }{
		{"UPDATE agent_task_queue SET status='running' WHERE id=$1", "UPDATE agent_task_queue SET status='completed' WHERE id=$1", "running"},
		{"UPDATE task_cache_observation SET is_compacted=true,last_request_at=NULL WHERE task_id=$1", "UPDATE task_cache_observation SET is_compacted=false,last_request_at=first_request_at WHERE task_id=$1", "compacted"},
		{"UPDATE agent_task_queue SET session_rollout_missing=true WHERE id=$1", "UPDATE agent_task_queue SET session_rollout_missing=false WHERE id=$1", "session_missing"},
	} {
		dbfx.Exec(t, tc.update, nextID)
		var state struct{ Sessions []cacheSessionPrediction }
		testutil.Call(t, testHandler.CacheStatus, newRequest(http.MethodGet, "/api/cache/status?format=summary&issue="+issue, nil)).Want(http.StatusOK).JSON(&state)
		if len(state.Sessions) != 1 || state.Sessions[0].Status != tc.status || state.Sessions[0].Prediction != nil {
			t.Fatalf("expected %s without a curve, got %+v", tc.status, state.Sessions)
		}
		dbfx.Exec(t, tc.reset, nextID)
	}
	other := dbfx.Workspace(t, "cache prediction foreign", "cache-prediction-foreign")
	dbfx.Member(t, other, testUserID, "owner")
	request := newRequest(http.MethodGet, "/api/cache/status?format=summary", nil)
	request.Header.Set("X-Workspace-ID", other)
	var isolated struct {
		Models   []json.RawMessage
		Sessions []json.RawMessage
	}
	testutil.Call(t, testHandler.CacheStatus, request).Want(http.StatusOK).JSON(&isolated)
	if len(isolated.Models) > 0 || len(isolated.Sessions) > 0 {
		t.Fatal("foreign workspace sees cache data")
	}
}

func TestCachePredictionChatVisibility(t *testing.T) {
	agent := dbfx.Agent(t, "cache-chat-visibility", testRuntimeID)
	user := dbfx.User(t, "cache-chat-other", "cache-chat-other@example.test")
	dbfx.Member(t, testWorkspaceID, user, "member")
	now := time.Now().UTC()
	own := dbfx.ChatSession(t, agent, testutil.Cols{"explicitly_created_at": now})
	other := dbfx.ChatSession(t, agent, testutil.Cols{"creator_id": user, "explicitly_created_at": now})
	hidden := dbfx.ChatSession(t, agent, testutil.Cols{"explicitly_created_at": nil})
	for _, chat := range []string{own, other, hidden} {
		dbfx.Task(t, agent, testutil.Cols{"chat_session_id": chat, "runtime_id": testRuntimeID, "status": "running", "started_at": now})
	}
	for _, tc := range []struct {
		session string
		want    int
	}{{own, 1}, {other, 0}, {hidden, 0}} {
		var result struct{ Sessions []cacheSessionPrediction }
		testutil.Call(t, testHandler.CacheStatus, newRequest(http.MethodGet, "/api/cache/status?format=summary&session="+tc.session, nil)).Want(http.StatusOK).JSON(&result)
		if len(result.Sessions) != tc.want {
			t.Fatalf("chat %s visible sessions=%d want %d", tc.session, len(result.Sessions), tc.want)
		}
	}
}

func TestCachePredictionConcurrentPermissionIsolation(t *testing.T) {
	type identity struct{ user, agent, chat, issue string }
	identities := make([]identity, 2)
	shared := dbfx.Agent(t, "cache-shared-chat-agent", testRuntimeID, testutil.Cols{"permission_mode": "public_to", "visibility": "workspace"})
	dbfx.InsertNoID(t, "agent_invocation_target", testutil.Cols{"agent_id": shared, "target_type": "workspace", "target_id": testWorkspaceID}, "agent_id=$1", shared)
	for i := range identities {
		user := dbfx.User(t, fmt.Sprintf("cache-permission-%d", i), fmt.Sprintf("cache-permission-%d@example.test", i))
		dbfx.Member(t, testWorkspaceID, user, "member")
		agent := dbfx.Agent(t, fmt.Sprintf("cache-private-%d", i), testRuntimeID, testutil.Cols{"owner_id": user})
		chat := dbfx.ChatSession(t, shared, testutil.Cols{"creator_id": user, "explicitly_created_at": time.Now()})
		issue := dbfx.Issue(t, "private agent task")
		dbfx.Task(t, shared, testutil.Cols{"chat_session_id": chat, "runtime_id": testRuntimeID, "status": "running", "started_at": time.Now()})
		dbfx.Task(t, agent, testutil.Cols{"issue_id": issue, "runtime_id": testRuntimeID, "status": "running", "started_at": time.Now()})
		identities[i] = identity{user, agent, chat, issue}
	}
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Go(func() {
			own, other := identities[i%2], identities[1-i%2]
			req := newRequest(http.MethodGet, "/api/cache/status", nil)
			req.Header.Set("X-User-ID", own.user)
			rec := testutil.Call(t, testHandler.CacheStatus, req).Want(http.StatusOK)
			body := rec.Body.String()
			if !strings.Contains(body, shared) || !strings.Contains(body, own.chat) || !strings.Contains(body, own.issue) || !strings.Contains(body, own.agent) || strings.Contains(body, other.chat) || strings.Contains(body, other.issue) || strings.Contains(body, other.agent) {
				t.Errorf("cached response crossed permission boundary")
			}
		})
	}
	wg.Wait()
}

func TestCachePredictionCanceledWorkStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var started atomic.Int64
	cacheParallel(ctx, 10000, func(int) {
		started.Add(1)
		cancel()
	})
	if n := started.Load(); n == 0 || n > 12 {
		t.Fatalf("canceled request started %d computations", n)
	}
}

// Real task transitions must invalidate a previously populated full response
// before the event reaches clients, even with no measurement callback.
func TestCacheResponseInvalidatedByTerminalTransition(t *testing.T) {
	for _, terminal := range []string{"cancelled", "failed"} {
		t.Run(terminal, func(t *testing.T) {
			agent := dbfx.Agent(t, "cache-terminal-"+terminal, testRuntimeID)
			issue := dbfx.Issue(t, "cache terminal "+terminal)
			now := time.Now().UTC()
			id := dbfx.Task(t, agent, testutil.Cols{"issue_id": issue, "runtime_id": testRuntimeID, "status": "running", "session_id": "cache-terminal-" + terminal, "created_at": now, "started_at": now})
			state := func() string {
				var result struct {
					Sessions [][]json.RawMessage
					Statuses []string
				}
				testutil.Call(t, testHandler.CacheStatus, newRequest(http.MethodGet, "/api/cache/status", nil)).Want(http.StatusOK).JSON(&result)
				for _, row := range result.Sessions {
					var owner string
					if err := json.Unmarshal(row[1], &owner); err != nil {
						t.Fatal(err)
					}
					if owner == issue {
						var index int
						if err := json.Unmarshal(row[5], &index); err != nil {
							t.Fatal(err)
						}
						return result.Statuses[index]
					}
				}
				return "missing"
			}
			testHandler.invalidateCacheResponses(testWorkspaceID)
			if got := state(); got != "running" {
				t.Fatalf("initial state %s", got)
			}
			if terminal == "cancelled" {
				if _, err := testHandler.TaskService.CancelTask(t.Context(), parseUUID(id)); err != nil {
					t.Fatal(err)
				}
			} else {
				if _, err := testHandler.TaskService.FailTask(t.Context(), parseUUID(id), "test failure", "cache-terminal-"+terminal, "", "", "agent_error", false, "", ""); err != nil {
					t.Fatal(err)
				}
			}
			if got := state(); got != "unknown" {
				t.Fatalf("terminal state %s", got)
			}
		})
	}
}

// Chat and issue indicators each send a scoped request. They must share one
// read of the workspace history until a cache event changes it.
func TestScopedCacheStatusReusesFreshObservations(t *testing.T) {
	issue := dbfx.Issue(t, "cache scoped reuse")
	ws := testHandler.cacheWorkspace(testWorkspaceID)
	read := func() time.Time {
		testutil.Call(t, testHandler.CacheStatus, newRequest(http.MethodGet, "/api/cache/status?issue="+issue, nil)).Want(http.StatusOK)
		if !ws.lock(t.Context()) {
			t.Fatal("failed to acquire workspace")
		}
		defer ws.unlock()
		return ws.observationAt
	}
	testHandler.invalidateCacheResponses(testWorkspaceID)
	first := read()
	if first.IsZero() {
		t.Fatal("scoped request did not store its observations")
	}
	if second := read(); time.Since(first) < 3*time.Second && !second.Equal(first) {
		t.Fatal("scoped request read the workspace history again")
	}
	testHandler.invalidateCacheResponses(testWorkspaceID)
	if third := read(); third.Equal(first) {
		t.Fatal("scoped request ignored an invalidation")
	}
}
