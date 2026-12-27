package main

import (
	"encoding/json"
	"testing"
	"time"
)

// reportComputeJob posts one daemon compute report listing job in the given
// state, as a daemon does every few seconds while it runs jobs.
func (r *frontReplay) reportComputeJob(daemonID, jobID, issue, task, status string) {
	r.t.Helper()
	jobs := []map[string]any{}
	if jobID != "" {
		jobs = append(jobs, map[string]any{
			"id": jobID, "workload": "sim", "class": "test", "status": status,
			"owner_issue_id": issue, "owner_agent_id": r.agent, "owner_task_id": task,
			"created_at": time.Now().UTC().Format(time.RFC3339Nano),
		})
	}
	body, err := json.Marshal(map[string]any{"workspace_id": testWorkspaceID, "daemon_id": daemonID, "jobs": jobs})
	if err != nil {
		r.t.Fatal(err)
	}
	propositionRequest(r.t, "POST", "/api/daemon/compute/report", testWorkspaceID, string(body), 200, nil)
}

func (r *frontReplay) storedFront(node string) bool {
	r.t.Helper()
	testAPIHandler.PropositionFront.Flush()
	var front bool
	if err := testPool.QueryRow(r.ctx, `SELECT is_active_front FROM proposition_nodes WHERE id = $1`, r.ids[node]).Scan(&front); err != nil {
		r.t.Fatal(err)
	}
	return front
}

// An unfinished compute job keeps its owner issue's node on the Active Front
// after the submitting agent exits, counts the node once alongside a live
// agent run, and leaves the Front when it finishes.
func TestPropositionFrontCountsUnfinishedComputeJobs(t *testing.T) {
	r := newFrontReplay(t, "Front counts compute jobs")
	issue := r.backingIssue("Front compute X")
	r.branchFor("X", "root", "AND", issue)
	const daemonID, jobID = "front-compute-daemon", "front-compute-job"
	// Clear the shared in-memory compute store while the request context lives.
	defer r.reportComputeJob(daemonID, "", "", "", "")

	task := r.start("X")
	r.expectFront("agent runs", []string{"X"}, []string{"X"}, 0, 2)

	// Agent and job on one node: both are listed, the node counts once.
	r.reportComputeJob(daemonID, jobID, issue, task, "running")
	both := r.await("job joins the agent", func(p frontPayload) bool { return len(p.LiveRuns) == 2 })
	if both.Stats.Live != 1 || len(both.Front) != 1 || len(both.FrontNodeIDs) != 1 {
		t.Fatalf("agent and job on X counted twice: live=%d front=%+v", both.Stats.Live, both.Front)
	}
	for _, run := range both.LiveRuns {
		if run.NodeID != r.ids["X"] || run.AgentID != r.agent {
			t.Fatalf("live run on the wrong node or agent: %+v", both.LiveRuns)
		}
	}

	// The submitting agent exits; the running job keeps X live and critical.
	if err := r.daemon.CompleteTask(r.ctx, task, "submitted the job", "", "", "", false, "", "", false, false, nil); err != nil {
		t.Fatal(err)
	}
	onlyJob := r.await("agent exits", func(p frontPayload) bool {
		return len(p.LiveRuns) == 1 && p.LiveRuns[0].JobID == jobID
	})
	if r.names(onlyJob.FrontNodeIDs)[0] != "X" || r.names(onlyJob.CriticalNodeIDs)[0] != "X" || onlyJob.Stats.Live != 1 {
		t.Fatalf("job did not keep X on the Front: %+v", onlyJob)
	}
	if tree := r.tree(); len(tree.LiveRuns) != 1 || tree.LiveRuns[0].JobID != jobID || tree.Stats.Live != 1 {
		t.Fatalf("GET /tree disagrees with the event: %+v", tree)
	}
	if !r.storedFront("X") {
		t.Fatal("stored is_active_front was not set for the job's node")
	}

	// A routine report that changes nothing publishes no update. A read
	// timeout ends a socket, so a second subscriber watches for it.
	quiet := subscribeProject(t, testWorkspaceID, r.project, "subscribe_ack")
	r.reportComputeJob(daemonID, jobID, issue, task, "running")
	testAPIHandler.PropositionFront.Flush()
	expectNoFrontEvent(t, quiet, 300*time.Millisecond)

	// The job finishes: X is idle again.
	r.reportComputeJob(daemonID, jobID, issue, task, "succeeded")
	r.expectFront("job finished", nil, nil, 0, 2)
	if tree := r.tree(); len(tree.LiveRuns) != 0 || tree.Stats.Live != 0 {
		t.Fatalf("finished job still live: %+v", tree)
	}
	if r.storedFront("X") {
		t.Fatal("stored is_active_front kept after the job finished")
	}
}

func TestPropositionReopenPrunedWithLiveCompute(t *testing.T) {
	r := newFrontReplay(t, "Restore a pruned compute branch")
	r.branch("parent", "root", "SUBSET")
	issue := r.backingIssue("Compute owner")
	r.branchFor("child", "parent", "AND", issue)
	task := r.start("child")
	const daemonID, jobID = "reopen-compute-daemon", "reopen-compute-job"
	defer r.reportComputeJob(daemonID, "", "", "", "")
	r.reportComputeJob(daemonID, jobID, issue, task, "running")
	r.await("agent and job are live before pruning", func(p frontPayload) bool { return len(p.LiveRuns) == 2 })
	r.f.Exec(t, `UPDATE proposition_nodes SET summary = 'Saved checkpoint', progress_done = 1, progress_total = 2 WHERE id = $1`, r.ids["child"])

	r.concludeWithPruning("parent", "proved", 200)
	r.await("pruned node leaves the Front", func(p frontPayload) bool { return len(p.FrontNodeIDs) == 0 })
	r.reopen(200, r.ids["parent"])
	r.expect(map[string]string{"parent": "running", "child": "pruned", "parent/AND": "pending"})
	if tree := r.tree(); len(tree.FrontNodeIDs) != 0 {
		t.Fatalf("pruned node appeared on the Front: %+v", tree)
	}

	r.reopen(200, r.ids["child"])
	r.reopen(200, r.ids["child"])
	r.expect(map[string]string{"child": "running", "parent/AND": "pending"})
	tree := r.await("restored job rejoins the Front", func(p frontPayload) bool {
		return len(p.FrontNodeIDs) == 1 && p.FrontNodeIDs[0] == r.ids["child"]
	})
	if len(tree.LiveRuns) != 1 || tree.LiveRuns[0].JobID != jobID || !r.storedFront("child") {
		t.Fatalf("restored Front should contain the original compute job: %+v", tree)
	}
	if status, _ := taskState(t, task); status != "cancelled" {
		t.Fatalf("reopen changed the cancelled agent task to %s", status)
	}
	if r.f.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issue) != 1 {
		t.Fatal("reopen created an agent task")
	}
	if r.f.Count(t, `SELECT count(*) FROM proposition_nodes WHERE id = $1 AND progress_done = 1 AND summary = 'Saved checkpoint'`, r.ids["child"]) != 1 {
		t.Fatal("reopen lost saved work")
	}
	if r.f.Count(t, `SELECT count(*) FROM node_messages WHERE node_id = $1 AND tag = 'reopened' AND content LIKE '%pruned%'`, r.ids["child"]) != 1 {
		t.Fatal("expected one audit entry for the restored node")
	}
}
