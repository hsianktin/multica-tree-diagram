package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Replay the two Dec 13 batches in completion order. The five backing issues
// had no parent issue. Both delegations returned a result before the PM exited.
func TestResearchResultReviewReplay(t *testing.T) {
	g := newGateTree(t, "Result review")
	root := g.backingIssue("Historical work")
	g.f.Exec(t, "UPDATE proposition_nodes SET issue_id=$1 WHERE id=$2", root, g.ids["root"])
	g.conclude("root", "proved", 200)
	runtime := g.f.Runtime(t, "Manager runtime")
	manager := g.f.Agent(t, "Reviewer", runtime)
	inbox := g.f.Issue(t, "Main", testutil.Cols{"project_id": g.project, "assignee_type": "agent", "assignee_id": manager, "status": "in_progress"})
	t.Cleanup(func() {
		g.f.Exec(t, "DELETE FROM comment WHERE issue_id=$1", inbox)
		g.f.Exec(t, "DELETE FROM agent_task_queue WHERE issue_id=$1", inbox)
	})
	g.f.Exec(t, "UPDATE project SET manager_agent_id=$1,manager_issue_id=$2,manager_assigned_by=$3 WHERE id=$4", manager, inbox, testUserID, g.project)
	issues := map[string]string{}
	runtimes := map[string]string{}
	for _, name := range []string{"2809", "2810", "2811", "2812", "2813"} {
		runtimes[name] = g.f.Runtime(t, "Worker "+name)
		worker := g.f.Agent(t, "Worker "+name, runtimes[name])
		issues[name] = g.f.Issue(t, name, testutil.Cols{"project_id": g.project, "assignee_type": "agent", "assignee_id": worker, "status": "in_progress"})
		issue := issues[name]
		t.Cleanup(func() { g.f.Exec(t, "DELETE FROM agent_task_queue WHERE issue_id=$1", issue) })
		g.branchFor(name, "root", "SUBSET", issues[name])
	}
	pm := g.f.Task(t, manager, testutil.Cols{"issue_id": inbox, "runtime_id": runtime, "status": "running", "originator_user_id": testUserID, "accountable_user_id": testUserID})
	finish := func(id, output string) {
		t.Helper()
		propositionRequest(t, "POST", "/api/daemon/tasks/"+id+"/complete", testWorkspaceID, fmt.Sprintf(`{"output":%q}`, output), 200, nil)
	}
	client := replayDaemonClient()
	launches := map[string]string{}
	launchBatch := func(names ...string) {
		t.Helper()
		request := researchTaskHTTP(t, g, pm, manager)
		for _, name := range names {
			path := "/nodes/" + g.ids[name] + "/runs"
			var out struct {
				TaskID string `json:"task_id"`
			}
			request("POST", path, "{}", 201, &out)
			request("POST", path, "{}", 409, nil)
			launches[name] = out.TaskID
		}
	}
	launchBatch("2809", "2810", "2811", "2812", "2813")
	result := func(name string, size int) string {
		t.Helper()
		id := launches[name]
		task, err := client.ClaimTask(t.Context(), runtimes[name])
		if err != nil || task == nil || task.ID != id {
			t.Fatalf("missing worker claim for %s (%s): %v", name, id, err)
		}
		if _, err := client.StartTask(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		finish(id, strings.Repeat("x", size))
		finish(id, "duplicate completion")
		return id
	}
	claim := func(want ...string) string {
		t.Helper()
		var response struct{ Task daemon.Task }
		propositionRequest(t, "POST", "/api/daemon/runtimes/"+runtime+"/tasks/claim", testWorkspaceID, "{}", 200, &response)
		task := response.Task
		if task.IssueID != inbox || task.ProjectManager == nil {
			t.Fatalf("missing manager claim after %d result(s): %s", len(want), task.ID)
		}
		prompt := daemon.BuildPrompt(task, "codex")
		for _, id := range want {
			if !strings.Contains(prompt, id) {
				t.Fatalf("missing source task %s from review prompt: %s", id, prompt)
			}
		}
		return task.ID
	}
	start := func(id string) {
		propositionRequest(t, "POST", "/api/daemon/tasks/"+id+"/start", testWorkspaceID, "{}", 200, nil)
	}
	first := result("2812", 553)
	launchBatch("2812")
	finish(pm, "Dispatched five branches")
	turn := claim(first)
	// One result during dispatch, four during execution, including two
	// in_review issues and an answer above the node's 8,000-character limit.
	batch := []string{result("2813", 1694)}
	start(turn)
	batch = append(batch, result("2812", 1237))
	for i, name := range []string{"2811", "2810"} {
		g.f.Exec(t, "UPDATE issue SET status='in_review' WHERE id=$1", issues[name])
		batch = append(batch, result(name, []int{2722, 5119}[i]))
	}
	batch = append(batch, result("2809", 8216))
	finish(turn, "Check outstanding work")
	pm = claim(batch...)
	start(pm)
	launchBatch("2813", "2809", "2812")
	review := researchTaskAPI(t, g, pm, manager)
	for _, name := range []string{"2810", "2811"} {
		review("PATCH", g.base+"/nodes/"+g.ids[name]+"/status", `{"status":"proved"}`, 200, nil)
		review("PUT", "/api/issues/"+issues[name], `{"status":"done","suppress_run":true}`, 200, nil)
	}
	early := result("2812", 1331)
	finish(pm, "Dispatched follow-ups")
	turn = claim(early)
	start(turn)
	finish(turn, "Dependency recorded")
	late := result("2813", 2122)
	last := result("2809", 3936)
	turn = claim(late, last)
	start(turn)
	finish(turn, "Reviewed remaining evidence")
	if got := g.f.Count(t, `SELECT count(DISTINCT c.source_task_id) FROM agent_task_queue a CROSS JOIN LATERAL unnest(a.delivered_comment_ids) AS receipt(id)
 JOIN comment c ON c.id=receipt.id WHERE a.issue_id=$1 AND a.status='completed' AND c.source_task_id IS NOT NULL`, inbox); got != 9 {
		t.Fatalf("got %d completed deliveries, want 9", got)
	}
	if g.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND status<>'completed'", inbox) != 0 || g.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", root) != 0 {
		t.Fatal("extra wake or historical root restarted")
	}
	if g.f.Count(t, "SELECT count(*) FROM proposition_node_runs WHERE project_id=$1 AND review_comment_id IS NOT NULL", g.project) != 0 ||
		g.f.Count(t, "SELECT count(*) FROM comment WHERE issue_id=$1 AND source_task_id IS NOT NULL AND author_type='system'", inbox) != 9 {
		t.Fatal("undelivered or duplicate review")
	}
	if g.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", inbox) != 5 || g.f.Count(t, "SELECT count(*) FROM project_report WHERE project_id=$1 AND kind='final'", g.project) != 1 {
		t.Fatal("duplicate review or final report")
	}
	g.expect(map[string]string{"root": "proved", "2809": "running", "2810": "proved", "2811": "proved", "2812": "running", "2813": "running"})
}

// A branch manager that delegated a follow-up on a settled root should
// receive an issue turn with management context, never a new root run.
func TestResearchResultBranchRecovery(t *testing.T) {
	g := newGateTree(t, "Branch review")
	runtime := g.f.Runtime(t, "Branch manager runtime")
	manager := g.f.Agent(t, "Branch manager", runtime)
	parent := g.f.Issue(t, "Settled question", testutil.Cols{"project_id": g.project, "status": "done", "assignee_id": manager, "assignee_type": "agent"})
	t.Cleanup(func() {
		g.f.Exec(t, "DELETE FROM comment WHERE issue_id=$1", parent)
		g.f.Exec(t, "DELETE FROM agent_task_queue WHERE issue_id=$1", parent)
	})
	g.f.Exec(t, "UPDATE proposition_nodes SET issue_id=$1 WHERE id=$2", parent, g.ids["root"])
	g.conclude("root", "proved", 200)
	worker := g.backingIssue("Independent follow-up")
	g.branchFor("next", "root", "SUBSET", worker)
	source := g.f.Task(t, manager, testutil.Cols{"issue_id": parent, "runtime_id": runtime, "status": "running", "originator_user_id": testUserID, "accountable_user_id": testUserID})
	task := g.f.Task(t, g.agent, testutil.Cols{"runtime_id": g.runtime, "issue_id": worker, "status": "running", "context": `{"proposition_node_run":true}`, "delegated_from_task_id": source})
	g.bind("next", task)
	client := replayDaemonClient()
	if err := client.CompleteTask(t.Context(), task, "Partial evidence, awaiting next step", "", "", "", false, "", "", false, false, nil); err != nil {
		t.Fatal(err)
	}
	if g.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", parent) != 1 {
		t.Fatal("overlapping reviewer")
	}
	// Lose the post-commit wake and race independent recovery sweeps.
	g.f.Exec(t, "UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE id=$1", source)
	sweep := func() {
		t.Helper()
		results := make(chan error, 4)
		for range 4 {
			go func() {
				svc := service.NewTaskService(db.New(testPool), testPool, testAPIHandler.TaskService.Hub, testAPIHandler.TaskService.Bus)
				results <- svc.SweepResearchReviews(t.Context())
			}()
		}
		for range 4 {
			if err := <-results; err != nil {
				t.Error(err)
			}
		}
	}
	// A pending result cannot transfer authority to a different assignee.
	g.f.Exec(t, "UPDATE issue SET assignee_id=$1 WHERE id=$2", g.agent, parent)
	sweep()
	if g.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", parent) != 1 {
		t.Fatal("review routed to a replaced manager")
	}
	g.f.Exec(t, "UPDATE issue SET assignee_id=$1 WHERE id=$2", manager, parent)
	sweep()
	if g.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND status='queued'", parent) != 1 {
		t.Fatal("missing or duplicate review after restart")
	}
	// A failed reviewer does not consume the receipt.
	g.f.Exec(t, "UPDATE agent_task_queue SET status='failed',completed_at=now() WHERE issue_id=$1 AND status='queued'", parent)
	sweep()
	claim, err := client.ClaimTask(t.Context(), runtime)
	if err != nil || claim == nil || claim.IssueID != parent || claim.NodeID != "" || claim.ResearchContext == nil || !claim.ResearchContext.NodeManager || !strings.Contains(daemon.BuildPrompt(*claim, "codex"), task) {
		t.Fatalf("missing branch manager prompt: %v", err)
	}
	if _, err = client.StartTask(t.Context(), claim.ID); err != nil {
		t.Fatal(err)
	}
	if err = client.CompleteTask(t.Context(), claim.ID, "Reviewed evidence", "", "", "", false, "", "", false, false, nil); err != nil {
		t.Fatal(err)
	}
	sweep()
	if g.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", parent) != 3 || g.f.Count(t, "SELECT count(*) FROM issue WHERE id=$1 AND status='done'", parent) != 1 {
		t.Fatal("review loop or historical issue reopened")
	}
	g.expect(map[string]string{"root": "proved", "next": "running"})
}

func TestResearchResultExitRace(t *testing.T) {
	g := newGateTree(t, "Concurrent review")
	runtime := g.f.Runtime(t, "Reviewer")
	manager := g.f.Agent(t, "Reviewer", runtime)
	inbox := g.f.Issue(t, "Main", testutil.Cols{"project_id": g.project, "assignee_type": "agent", "assignee_id": manager, "status": "in_progress"})
	t.Cleanup(func() {
		g.f.Exec(t, "DELETE FROM comment WHERE issue_id=$1", inbox)
		g.f.Exec(t, "DELETE FROM agent_task_queue WHERE issue_id=$1", inbox)
	})
	g.f.Exec(t, "UPDATE project SET manager_agent_id=$1,manager_issue_id=$2,manager_assigned_by=$3 WHERE id=$4", manager, inbox, testUserID, g.project)
	pm := g.f.Task(t, manager, testutil.Cols{"issue_id": inbox, "runtime_id": runtime, "status": "running"})
	ids := []string{pm}
	for _, name := range []string{"a", "b"} {
		issue := g.backingIssue(name)
		g.branchFor(name, "root", "AND", issue)
		task := g.f.Task(t, g.agent, testutil.Cols{"runtime_id": g.runtime, "issue_id": issue, "status": "running", "context": `{"proposition_node_run":true}`, "delegated_from_task_id": pm})
		g.bind(name, task)
		ids = append(ids, task, task)
	}
	start := make(chan struct{})
	results := make(chan error, len(ids))
	for _, id := range ids {
		go func() {
			<-start
			results <- replayDaemonClient().CompleteTask(t.Context(), id, "Work returned", "", "", "", false, "", "", false, false, nil)
		}()
	}
	close(start)
	for range ids {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	pending := func(want int) {
		t.Helper()
		if got := g.f.Count(t, "SELECT count(*) FROM proposition_node_runs WHERE project_id=$1 AND review_comment_id IS NOT NULL", g.project); got != want {
			t.Fatalf("pending %d want %d", got, want)
		}
	}
	pending(2)
	client := replayDaemonClient()
	for _, expected := range []int{2, 1} {
		claim, err := client.ClaimTask(t.Context(), runtime)
		if err != nil || claim == nil || claim.IssueID != inbox {
			t.Fatalf("missing review claim: %v", err)
		}
		if _, err = client.StartTask(t.Context(), claim.ID); err != nil {
			t.Fatal(err)
		}
		pending(expected)
		if expected == 2 {
			// Model a payload budget that allowed only the primary trigger.
			g.f.Exec(t, "UPDATE agent_task_queue SET delivered_comment_ids=ARRAY[trigger_comment_id] WHERE id=$1", claim.ID)
		}
		if err = client.CompleteTask(t.Context(), claim.ID, "Reviewed supplied results", "", "", "", false, "", "", false, false, nil); err != nil {
			t.Fatal(err)
		}
	}
	pending(0)
	if g.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", inbox) != 3 || g.f.Count(t, "SELECT count(*) FROM comment WHERE issue_id=$1 AND author_type='system'", inbox) != 2 {
		t.Fatal("duplicate delivery")
	}
}

// An ordinary issue task has neither a tree-run binding nor a delegating task.
// Its issue parent can also differ from the branch manager's backing issue.
func TestResearchIssueDeliveryWakesNodeManager(t *testing.T) {
	g := newGateTree(t, "Issue delivery")
	runtime := g.f.Runtime(t, "Node reviewer runtime")
	manager := g.f.Agent(t, "Node reviewer", runtime)
	parent := g.f.Issue(t, "Branch manager", testutil.Cols{
		"project_id": g.project, "assignee_type": "agent", "assignee_id": manager, "status": "done",
	})
	g.f.Exec(t, "UPDATE proposition_nodes SET issue_id=$1,status='proved' WHERE id=$2", parent, g.ids["root"])
	t.Cleanup(func() {
		g.f.Exec(t, "DELETE FROM comment WHERE issue_id=$1", parent)
		g.f.Exec(t, "DELETE FROM agent_task_queue WHERE issue_id=$1", parent)
	})
	active := g.f.Task(t, manager, testutil.Cols{
		"issue_id": parent, "runtime_id": runtime, "status": "running",
		"originator_user_id": testUserID, "accountable_user_id": testUserID,
	})
	issueParent := g.f.Issue(t, "Issue hierarchy parent", testutil.Cols{"project_id": g.project})
	var workers []string
	for _, status := range []string{"in_review", "blocked"} {
		issue := g.f.Issue(t, status, testutil.Cols{
			"project_id": g.project, "assignee_type": "agent", "assignee_id": g.agent, "status": "in_progress", "parent_issue_id": issueParent,
		})
		workers = append(workers, issue)
		g.branchFor(status, "root", "SUBSET", issue)
		task := g.f.Task(t, g.agent, testutil.Cols{
			"issue_id": issue, "runtime_id": g.runtime, "status": "running",
			"originator_user_id": testUserID, "accountable_user_id": testUserID,
		})
		request := researchTaskAPI(t, g, task, g.agent)
		path := "/api/issues/" + issue
		body := fmt.Sprintf(`{"status":%q,"suppress_run":true}`, status)
		request("PUT", path, body, 200, nil)
		request("PUT", path, body, 200, nil)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		got := g.f.Count(t, "SELECT count(*) FROM research_issue_review WHERE reviewer_issue_id=$1", parent)
		if got == len(workers) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("node manager received %d pending reviews, want %d", got, len(workers))
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := g.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", parent); got != 1 {
		t.Fatalf("active node manager has %d tasks, want one", got)
	}
	client := replayDaemonClient()
	if err := client.CompleteTask(t.Context(), active, "Previous work finished", "", "", "", false, "", "", false, false, nil); err != nil {
		t.Fatal(err)
	}
	claim, err := client.ClaimTask(t.Context(), runtime)
	if err != nil || claim == nil || claim.IssueID != parent || claim.ResearchContext == nil || !claim.ResearchContext.NodeManager {
		t.Fatalf("missing node manager review turn: %+v (%v)", claim, err)
	}
	prompt := daemon.BuildPrompt(*claim, "codex")
	for _, issue := range workers {
		if !strings.Contains(prompt, "multica issue runs "+issue) {
			t.Errorf("review prompt omitted worker issue %s", issue)
		}
	}
	if _, err := client.StartTask(t.Context(), claim.ID); err != nil {
		t.Fatal(err)
	}
	if err := client.CompleteTask(t.Context(), claim.ID, "Reviewed both deliveries", "", "", "", false, "", "", false, false, nil); err != nil {
		t.Fatal(err)
	}
	if got := g.f.Count(t, "SELECT count(*) FROM research_issue_review WHERE reviewer_issue_id=$1", parent); got != 0 {
		t.Fatalf("%d delivered review receipts remain pending", got)
	}
	if got := g.f.Count(t, "SELECT count(*) FROM comment WHERE issue_id=$1 AND author_type='system'", parent); got != 2 {
		t.Fatalf("got %d review notices, want exactly two", got)
	}
}
