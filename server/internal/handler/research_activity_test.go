package handler

import (
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestResearchActivityFollowsIssueLaunch(t *testing.T) {
	project := dbfx.Project(t, "Research activity", testutil.Cols{"mode": "research"})
	issue := dbfx.Issue(t, "Compute", testutil.Cols{"project_id": project, "status": "in_progress"})
	node := dbfx.Insert(t, "proposition_nodes", testutil.Cols{"workspace_id": testWorkspaceID, "project_id": project, "relation_type": "ROOT", "title": "Estimate", "issue_id": issue})
	agent := dbfx.Agent(t, "Researcher", testRuntimeID)
	dbfx.Comment(t, issue, "Estimate is ready")
	task := dbfx.Task(t, agent, testutil.Cols{"issue_id": issue, "runtime_id": testRuntimeID, "status": "running"})
	h := *testHandler
	h.Compute = NewComputeStore()
	active := computeJobFixture("active", issue, "running")
	active.Progress = []byte(`{"done":5,"total":10,"message":"Fitting","rate_series":[{"rate":1}]}`)
	h.Compute.apply(computeReport{WorkspaceID: testWorkspaceID, DaemonID: "research", Jobs: []ComputeJob{
		active, computeJobFixture("done", issue, "succeeded"), computeJobFixture("other", "outside", "queued"),
	}})
	read := func() propositionTreeResponse {
		t.Helper()
		var tree propositionTreeResponse
		testutil.Call(t, h.GetPropositionTree, withURLParam(newRequest("GET", "/api/projects/"+project+"/tree", nil), "id", project)).Want(200).JSON(&tree)
		if len(tree.IssueActivity) != 1 {
			t.Fatalf("activity: %+v", tree.IssueActivity)
		}
		return tree
	}
	tree := read()
	a := tree.IssueActivity[0]
	if a.NodeID.String() != node || a.IssueID.String() != issue || a.Binding != "direct" || a.Status != "in_progress" || a.RunCount != 1 || a.CommentCount != 1 || a.LastTaskID.String() != task || len(a.ActiveTaskIds) != 1 || len(a.ActiveJobs) != 1 || a.ActiveJobs[0].ID != "active" || len(tree.LiveRuns) != 2 || tree.Stats.Live != 1 || len(tree.Front) != 1 {
		t.Fatalf("issue activity missing: %+v", tree)
	}
	if a.WorkState != "running" || tree.NodeStates[node] != "running" {
		t.Fatalf("active work is not running: issue %q, node %q", a.WorkState, tree.NodeStates[node])
	}
	if progress := a.ActiveJobs[0].Progress; progress == nil || progress.Done != 5 || progress.Total == nil || *progress.Total != 10 || progress.Message != "Fitting" {
		t.Fatalf("missing progress: %+v", progress)
	}
	// The agent run and the running job work on one node, which counts once.
	runs := map[string]bool{}
	for _, run := range tree.LiveRuns {
		runs[run.TaskID+"/"+run.JobID] = run.NodeID == node
	}
	if !runs[task+"/"] || !runs["/active"] {
		t.Fatalf("live runs should list the agent run and the job: %+v", tree.LiveRuns)
	}
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1", task)
	tree = read()
	a = tree.IssueActivity[0]
	if a.LastTaskStatus != "completed" || len(a.ActiveTaskIds) != 0 || len(a.ActiveJobs) != 1 || len(tree.LiveRuns) != 1 || tree.LiveRuns[0].JobID != "active" || len(tree.FrontNodeIDs) != 1 || dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", issue) != 1 || dbfx.Count(t, "SELECT count(*) FROM proposition_node_runs WHERE task_id=$1", task) != 0 {
		t.Fatalf("completion was replayed or lost: %+v", tree)
	}

	// All three surfaces should still identify this job after the worker exits.
	jobStatus := func(query string) string {
		t.Helper()
		var list computeListResponse
		testutil.Call(t, h.ListCompute, newRequest("GET", "/api/compute?"+query, nil)).Want(200).JSON(&list)
		for _, job := range list.Jobs {
			if job.ID == active.ID && job.NodeID == node && job.OwnerIssueID == issue {
				return job.Status
			}
		}
		return ""
	}
	if jobStatus("active_only=true") != "running" || jobStatus("project_id="+project) != "running" {
		t.Fatal("running job lost its node on the status bar or project activity")
	}
	active.Status = "succeeded"
	h.Compute.apply(computeReport{WorkspaceID: testWorkspaceID, DaemonID: "research", Jobs: []ComputeJob{active}})
	// Without the job the node leaves the Front.
	if tree := read(); len(tree.LiveRuns) != 0 || len(tree.FrontNodeIDs) != 0 {
		t.Fatalf("finished job kept the node live: %+v", tree.FrontSnapshot)
	}
	// The node is still open, but nobody works on it. Its state follows the
	// issue while the scientific status stays the same.
	for status, want := range map[string]string{"in_progress": "idle", "blocked": "blocked", "in_review": "review", "done": "idle"} {
		dbfx.Exec(t, "UPDATE issue SET status=$2 WHERE id=$1", issue, status)
		dbfx.Exec(t, "UPDATE proposition_nodes SET status='running' WHERE id=$1", node)
		if tree := read(); tree.NodeStates[node] != want || tree.Nodes[0].Status != "running" {
			t.Fatalf("issue %s: node state %q, status %q, want state %q", status, tree.NodeStates[node], tree.Nodes[0].Status, want)
		}
	}

	if len(read().IssueActivity[0].ActiveJobs) != 0 || jobStatus("active_only=true") != "" || jobStatus("project_id="+project) != "succeeded" {
		t.Fatal("finished job should leave the active views and remain in project activity")
	}
}

// A node issue's completion stays local; entering review asks the next manager
// once.
func TestResearchIssueReviewRequestedOnce(t *testing.T) {
	project := dbfx.Project(t, "Review work", testutil.Cols{"mode": "research"})
	manager := dbfx.Agent(t, "Coordinator", testRuntimeID)
	cleanupManagerRuntime(t, project)
	testutil.Call(t, testHandler.SetProjectManager, projectManagerRequest("PUT", project, "/manager", map[string]any{"manager_agent_id": manager})).Want(200)
	issue := dbfx.Issue(t, "Measured", testutil.Cols{"project_id": project, "status": "in_review"})
	node := dbfx.Insert(t, "proposition_nodes", testutil.Cols{"workspace_id": testWorkspaceID, "project_id": project, "relation_type": "ROOT", "title": "Open question", "issue_id": issue})
	row, err := testHandler.Queries.GetIssue(t.Context(), parseUUID(issue))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []ProjectManagerWakeResult{ProjectManagerWakeRecorded, ProjectManagerWakeDuplicate} {
		got, err := testHandler.NotifyManagerOfIssueDelivery(t.Context(), issueToResponse(row, "T"), "in_progress", "member", testUserID)
		if err != nil || got != want {
			t.Fatalf("manager result %s want %s: %v", got, want, err)
		}
	}
	row.Status = "done"
	if got, err := testHandler.NotifyManagerOfIssueDelivery(t.Context(), issueToResponse(row, "T"), "in_progress", "member", testUserID); err != nil || got != ProjectManagerWakeSkipped {
		t.Fatalf("completion result %s want %s: %v", got, ProjectManagerWakeSkipped, err)
	}
	if dbfx.Count(t, "SELECT count(*) FROM proposition_nodes WHERE id=$1 AND status='pending'", node) != 1 {
		t.Fatal("issue completion produced a verdict")
	}
}
