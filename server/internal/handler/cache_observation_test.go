package handler

import (
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/cachemeter"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestCacheObservationReplayLateAndCancelled(t *testing.T) {
	agentID := dbfx.Agent(t, "cache-observations", testRuntimeID)
	issueID := dbfx.Issue(t, "Cache observation test")
	start := time.Now().UTC().Truncate(time.Millisecond).Add(-time.Hour)
	session := "cache-observation-fixture"
	work := "/work/cache-observation"
	createTask := func(offset time.Duration, status string) string {
		s := start.Add(offset)
		return dbfx.Task(t, agentID, testutil.Cols{"issue_id": issueID, "runtime_id": testRuntimeID, "status": status,
			"session_id": session, "work_dir": work, "started_at": s, "completed_at": s.Add(2 * time.Minute)})
	}
	firstID := createTask(0, "completed")
	nextID := createTask(10*time.Minute, "completed")
	cancelledID := createTask(20*time.Minute, "cancelled")
	afterID := createTask(30*time.Minute, "completed")
	t.Cleanup(func() {
		dbfx.Exec(t, "DELETE FROM task_cache_observation WHERE task_id IN ($1,$2,$3,$4)", firstID, nextID, cancelledID, afterID)
	})
	obs := func(offset time.Duration, prior *time.Time) cachemeter.Observation {
		s := start.Add(offset)
		o := cachemeter.Observation{Provider: "codex", Model: "m", SessionID: session, WorkDir: work,
			First:              &cachemeter.Request{At: s.Add(time.Second), Key: strings.Repeat("a", 64), Input: 100, CacheRead: 50},
			Last:               &cachemeter.Request{At: s.Add(time.Minute), Key: strings.Repeat("b", 64), Input: 200, CacheRead: 100},
			PrecedingRequestAt: prior, ObservedAt: s.Add(2 * time.Minute), Version: cachemeter.Version}
		if prior != nil {
			o.PrecedingRequestKey = strings.Repeat("b", 64)
		}
		return o
	}
	post := func(id string, o cachemeter.Observation) {
		req := daemonTaskRequest(t, "/api/daemon/tasks/"+id+"/cache-observation", id, o)
		testutil.Call(t, testHandler.ReportTaskCacheObservation, req).Want(http.StatusOK)
	}
	pair := func(id string, want bool) {
		var eligible bool
		if err := testPool.QueryRow(t.Context(), "SELECT is_eligible_pair FROM task_cache_observation_gaps WHERE task_id=$1", id).Scan(&eligible); err != nil || eligible != want {
			t.Fatalf("task %s eligible=%v want %v err=%v", id, eligible, want, err)
		}
	}
	var reason string
	if err := testPool.QueryRow(t.Context(), "SELECT missing_reason FROM task_cache_observation_gaps WHERE task_id=$1", firstID).Scan(&reason); err != nil || reason != "not_reported" {
		t.Fatalf("old daemon missing reason=%q err=%v", reason, err)
	}
	first := obs(0, nil)
	next := obs(10*time.Minute, &first.Last.At)
	post(nextID, next) // callback arrives before the predecessor
	pair(nextID, false)
	post(firstID, first)
	pair(nextID, true)
	var replay sync.WaitGroup
	for range 4 {
		replay.Go(func() { post(nextID, next) })
	}
	replay.Wait() // concurrent duplicate reports
	foreign := daemonTaskRequest(t, "/api/daemon/tasks/"+nextID+"/cache-observation", nextID, next)
	foreign = foreign.WithContext(middleware.WithDaemonContext(foreign.Context(), uuid.NewString(), "other-workspace"))
	testutil.Call(t, testHandler.ReportTaskCacheObservation, foreign).Want(http.StatusNotFound)
	// A forced fresh task remains a boundary even if the transcript has
	// seemingly adjacent requests.
	dbfx.Exec(t, "UPDATE agent_task_queue SET force_fresh_session=true WHERE id=$1", nextID)
	pair(nextID, false)
	dbfx.Exec(t, "UPDATE agent_task_queue SET force_fresh_session=false WHERE id=$1", nextID)
	pair(nextID, true)
	// A compaction or missing request between boundaries cannot be repaired
	// merely by a matching timestamp from another request.
	mismatch := next
	mismatch.PrecedingRequestKey = strings.Repeat("c", 64)
	mismatch.Compacted = true
	mismatch.ObservedAt = next.ObservedAt.Add(time.Second)
	post(nextID, mismatch)
	pair(nextID, false)
	post(nextID, next) // delayed older report must not overwrite newer evidence
	pair(nextID, false)
	next.ObservedAt = mismatch.ObservedAt.Add(time.Second)
	post(nextID, next)
	pair(nextID, true)
	stale := next
	stale.First, stale.Last = nil, nil
	stale.MissingReason = "transcript_unavailable"
	stale.ObservedAt = next.ObservedAt.Add(time.Second)
	post(nextID, stale)
	pair(nextID, true)
	var rows int
	var requestGap, legacyGap float64
	if err := testPool.QueryRow(t.Context(), "SELECT count(*) FROM task_cache_observation WHERE task_id=$1", nextID).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("duplicate report=%d err=%v", rows, err)
	}
	if err := testPool.QueryRow(t.Context(), "SELECT request_gap_seconds,legacy_gap_seconds FROM task_cache_observation_gaps WHERE task_id=$1", nextID).Scan(&requestGap, &legacyGap); err != nil || requestGap != 541 || legacyGap != 480 {
		t.Fatalf("gaps request=%v legacy=%v err=%v", requestGap, legacyGap, err)
	}
	cancelled := obs(20*time.Minute, &next.Last.At)
	after := obs(30*time.Minute, &cancelled.Last.At)
	post(cancelledID, cancelled) // cancellation does not prevent recording measured tokens
	post(afterID, after)
	pair(cancelledID, false)
	pair(afterID, false)
	if err := testHandler.Queries.DeleteTaskBatch(t.Context(), []pgtype.UUID{parseUUID(nextID)}); err != nil {
		t.Fatal(err)
	}
	if err := testPool.QueryRow(t.Context(), "SELECT count(*) FROM task_cache_observation WHERE task_id=$1", nextID).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("task deletion retained observation=%d err=%v", rows, err)
	}
}

func TestCacheObservationWorkspaceDeletion(t *testing.T) {
	f := newWorkspaceDeletePathFixture(t, "cache-observation")
	insert := func(id, workspace, agent string) {
		dbfx.InsertNoID(t, "task_cache_observation", testutil.Cols{
			"task_id": id, "workspace_id": workspace, "agent_id": agent,
			"provider": "codex", "model": "m", "role": "other", "is_compacted": false, "is_fresh_session": false,
			"missing_reason": "transcript_unavailable", "measurement_version": 1, "observed_at": time.Now(), "source": "history",
		}, "task_id=$1", id)
	}
	insert(f.taskViaAgent, f.victimID, f.victimAgent)
	// The workspace sweep must also remove a row whose task is already gone.
	insert(uuid.NewString(), f.victimID, f.victimAgent)
	insert(f.neighbourTask, f.neighbourID, f.neighbourAgent)
	req := withURLParam(newRequest("DELETE", "/api/workspaces/"+f.victimID, nil), "id", f.victimID)
	testutil.Call(t, testHandler.DeleteWorkspace, req).Want(http.StatusNoContent)
	for _, tc := range []struct {
		id   string
		want int
	}{{f.victimID, 0}, {f.neighbourID, 1}} {
		var count int
		if err := testPool.QueryRow(t.Context(), "SELECT count(*) FROM task_cache_observation WHERE workspace_id=$1", tc.id).Scan(&count); err != nil || count != tc.want {
			t.Fatalf("workspace observation count=%d want %d err=%v", count, tc.want, err)
		}
	}
}
