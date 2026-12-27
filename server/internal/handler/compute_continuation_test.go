package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestComputeContinuationDevelopmentAndTerminalCallback(t *testing.T) {
	s := newEventTestScene(t, "compute continuation")
	project := dbfx.Project(t, "Compute continuation")
	manager := dbfx.Agent(t, "Compute manager", testRuntimeID)
	cleanupManagerRuntime(t, project)
	testutil.Call(t, testHandler.SetProjectManager, projectManagerRequest("PUT", project, "/manager", map[string]any{"manager_agent_id": manager})).Want(http.StatusOK)
	pm := projectManagerIssueID(t, project)
	dbfx.Exec(t, "UPDATE issue SET project_id=$1 WHERE id=$2", project, s.issue)
	dbfx.Exec(t, "UPDATE agent_runtime SET daemon_id='compute-continuation-daemon' WHERE id=$1", s.runtime)
	dbfx.Agent(t, ComputeSupervisorAgentName, s.runtime)

	h := *testHandler
	h.Compute = NewComputeStore()
	job := ComputeJob{ID: "continuation-job", Status: "running", OwnerIssueID: s.issue, OwnerAgentID: s.agent, OwnerTaskID: s.task}
	h.Compute.apply(computeReport{WorkspaceID: testWorkspaceID, DaemonID: "compute-continuation-daemon", Jobs: []ComputeJob{job}})
	eventTestSQL(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", s.task)
	watch := newDeliveryWatch(t, map[string]string{pm: "manager"})
	watch.expect(t, "active compute on repeated run completion", nil, func() {
		for range 2 {
			got, err := h.NotifyManagerOfRunEnd(t.Context(), s.task, "completed")
			if err != nil || got != ProjectManagerWakeSkipped {
				t.Fatalf("run-end while computing: %s, %v", got, err)
			}
		}
	})
	body := map[string]any{"daemon_id": "compute-continuation-daemon", "job_id": job.ID, "terminal_state": "succeeded", "wake_agent": true, "content": "finished computation"}
	var first, again computeCallbackResponse
	testutil.Call(t, h.PostComputeCallback, computeCallbackReq(s.task, body)).Want(http.StatusCreated).JSON(&first)
	testutil.Call(t, h.PostComputeCallback, computeCallbackReq(s.task, body)).Want(http.StatusCreated).JSON(&again)
	if first.CommentID == "" || first.CommentID != again.CommentID {
		t.Fatalf("duplicate callback: %+v %+v", first, again)
	}
	h.SweepEventSubscriptions(context.Background())
	var wakeID, owner string
	dbfx.QueryRow(t, "SELECT e.wake_task_id::text,t.agent_id::text FROM compute_event e JOIN agent_task_queue t ON t.id=e.wake_task_id WHERE e.workspace_id=$1 AND e.job_id=$2", testWorkspaceID, job.ID).Scan(&wakeID, &owner)
	if owner != s.agent || countPendingTasksForAgent(t, s.issue, s.agent) != 1 {
		t.Fatalf("terminal continuation %s went to %s", wakeID, owner)
	}
	// Although the last report still says running, the terminal receipt wins.
	watch.expect(t, "owner's terminal follow-up reaches manager", map[string]int{pm: 1}, func() {
		dbfx.Exec(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", wakeID)
		got, err := h.NotifyManagerOfRunEnd(t.Context(), wakeID, "completed")
		if err != nil || got != ProjectManagerWakeQueued && got != ProjectManagerWakeRecorded {
			t.Fatalf("terminal follow-up: %s %v", got, err)
		}
	})
}

func TestComputeContinuationResearchRouting(t *testing.T) {
	s := newResearchRoutingScene(t)
	workerIssue := s.workItem(t, "Computing research work")
	s.start(t)
	h := *testHandler
	h.Compute = NewComputeStore()
	taskID := dbfx.Task(t, s.worker, testutil.Cols{"issue_id": workerIssue, "runtime_id": testRuntimeID, "status": "completed"})
	h.Compute.apply(computeReport{WorkspaceID: testWorkspaceID, DaemonID: "research-compute", Jobs: []ComputeJob{{ID: "research-active", Status: "queued", OwnerIssueID: workerIssue, OwnerAgentID: s.worker, OwnerTaskID: taskID}}})
	s.watch.expect(t, "active research computation", nil, func() {
		got, err := h.NotifyManagerOfRunEnd(t.Context(), taskID, "completed")
		if got != ProjectManagerWakeSkipped || err != nil {
			t.Fatalf("active research job: %s %v", got, err)
		}
	})
	s.watch.expect(t, "explicit review while computation active", map[string]int{s.nodeIssue: 1}, func() { moveIssue(t, workerIssue, "in_review") })
	s.watch.expect(t, "failed run while active", map[string]int{s.nodeIssue: 1}, func() {
		got, err := h.NotifyManagerOfRunEnd(t.Context(), taskID, "failed")
		if err != nil || got == ProjectManagerWakeSkipped {
			t.Fatalf("failure: %s %v", got, err)
		}
	})
}

func TestComputeContinuationJobEligibility(t *testing.T) {
	s, now := watchStore(t)
	noWake := false
	job := ComputeJob{ID: "active", Status: "running", OwnerIssueID: "issue", OwnerAgentID: "agent"}
	noCallback := job
	noCallback.ID = "no-callback"
	noCallback.CallbackWakeAgent = &noWake
	otherOwner := job
	otherOwner.ID = "other"
	otherOwner.OwnerAgentID = "other"
	worker := job
	worker.ID = "worker"
	worker.Class = "worker"
	s.apply(watchReport("daemon", "host", job, noCallback, otherOwner, worker))
	if got := s.continuationJobs("ws-watch", "issue", "agent"); len(got) != 1 || got[0] != "active" {
		t.Fatalf("eligible: %v", got)
	}
	*now = now.Add(computeHostStaleAfter + time.Second)
	if got := s.continuationJobs("ws-watch", "issue", "agent"); len(got) != 0 {
		t.Fatalf("stale: %v", got)
	}
	s.placements["ws-watch"] = []*pendingPlacement{{createdAt: *now, placement: ComputePlacement{JobID: "placed", OwnerIssueID: "issue", OwnerAgentID: "agent", Job: json.RawMessage(`{"callback":{"wake_agent":true}}`)}}}
	if got := s.continuationJobs("ws-watch", "issue", "agent"); len(got) != 1 || got[0] != "placed" {
		t.Fatalf("pending placement: %v", got)
	}
	s.placements["ws-watch"][0].placement.Job = json.RawMessage(`{"callback":{"wake_agent":false}}`)
	if got := s.continuationJobs("ws-watch", "issue", "agent"); len(got) != 0 {
		t.Fatalf("callback disabled placement: %v", got)
	}
}

func TestComputeHostNoticeDelayConfiguration(t *testing.T) {
	s, now := watchStore(t)
	h := Handler{Compute: s}
	h.ConfigureComputeHostNotices(20*time.Minute, 2*time.Hour)
	s.apply(watchReport("daemon", "host", computeJobFixture("job", "issue", "running")))
	*now = now.Add(15 * time.Minute)
	if got := s.sweepOffline(); len(got) != 0 {
		t.Fatalf("early notice: %v", got)
	}
	*now = now.Add(6 * time.Minute)
	if got := s.sweepOffline(); len(got) != 1 {
		t.Fatalf("missing delayed notice: %v", got)
	}
	s.apply(watchReport("daemon", "host", computeJobFixture("job", "issue", "running")))
	s.sweepOffline()
	*now = now.Add(time.Hour)
	if got := s.sweepOffline(); len(got) != 0 {
		t.Fatalf("cooldown: %v", got)
	}
	*now = now.Add(time.Hour + time.Second)
	if got := s.sweepOffline(); len(got) != 1 {
		t.Fatalf("sustained outage after cooldown: %v", got)
	}
}

func TestComputeContinuationDelegatedNodeReply(t *testing.T) {
	s := newResearchRoutingScene(t)
	s.start(t)
	old := testHandler.Compute
	testHandler.Compute = NewComputeStore()
	t.Cleanup(func() { testHandler.Compute = old })
	source := dbfx.Task(t, s.rootManager, testutil.Cols{"issue_id": s.rootIssue, "runtime_id": testRuntimeID, "status": "completed"})
	completeNode := func(active bool) string {
		taskID := dbfx.Task(t, s.nodeManager, testutil.Cols{"issue_id": s.nodeIssue, "runtime_id": testRuntimeID, "status": "running", "delegated_from_task_id": source})
		dbfx.InsertNoID(t, "proposition_node_runs", testutil.Cols{"workspace_id": testWorkspaceID, "project_id": s.project, "node_id": s.nodeID, "task_id": taskID}, "task_id=$1", taskID)
		jobs := []ComputeJob{}
		if active {
			jobs = append(jobs, ComputeJob{ID: "node-compute", Status: "running", OwnerIssueID: s.nodeIssue, OwnerAgentID: s.nodeManager, OwnerTaskID: taskID})
		}
		testHandler.Compute.apply(computeReport{WorkspaceID: testWorkspaceID, DaemonID: "node-compute-daemon", Jobs: jobs})
		if _, err := testHandler.TaskService.CompleteTask(t.Context(), parseUUID(taskID), completeResult(t, "Node result"), "", "", "", false, "", ""); err != nil {
			t.Fatal(err)
		}
		return taskID
	}
	s.watch.expect(t, "delegated node yields to computation", nil, func() {
		taskID := completeNode(true)
		if n := dbfx.Count(t, "SELECT count(*) FROM proposition_node_runs WHERE task_id=$1 AND review_comment_id IS NOT NULL", taskID); n != 0 {
			t.Fatal("premature review receipt")
		}
	})
	s.watch.expect(t, "delegated node without active computation", map[string]int{s.rootIssue: 1}, func() { completeNode(false) })
	if n := dbfx.Count(t, "SELECT count(*) FROM node_messages WHERE node_id=$1 AND tag='run_reply'", s.nodeID); n != 2 {
		t.Fatalf("saved replies = %d", n)
	}
}
