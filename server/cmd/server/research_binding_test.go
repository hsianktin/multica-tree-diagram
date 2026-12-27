package main

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestResearchBindingLifecycle(t *testing.T) {
	g := newGateTree(t, "Source")
	parent := g.backingIssue("Parent")
	child := g.f.Issue(t, "Child", testutil.Cols{"project_id": g.project, "parent_issue_id": parent})
	sub := g.f.Issue(t, "Grandchild", testutil.Cols{"project_id": g.project, "parent_issue_id": child})
	check := func(issue, node, kind string) {
		t.Helper()
		var got, binding string
		if err := testPool.QueryRow(t.Context(), "SELECT node_id::text, binding FROM research_issue_binding WHERE workspace_id=$1 AND issue_id=$2", testWorkspaceID, issue).Scan(&got, &binding); err != nil || got != node || binding != kind {
			t.Fatalf("issue %s bound to %s (%s), want %s (%s): %v", issue, got, binding, node, kind, err)
		}
	}
	check(child, g.ids["root"], "root")
	g.branchFor("work", "root", "AND", parent)
	check(parent, g.ids["work"], "direct")
	check(sub, g.ids["work"], "inherited")
	g.branchFor("closer", "work", "AND", child)
	check(sub, g.ids["closer"], "inherited")

	dest := g.f.Project(t, "Destination")
	cleanupPropositionProject(t, dest)
	existing := g.f.Issue(t, "Existing", testutil.Cols{"project_id": dest})
	path := "/api/projects/" + dest
	propositionRequest(t, "PUT", path, testWorkspaceID, `{"mode":"research"}`, 200, nil)
	var tree struct{ Nodes []db.PropositionNode }
	propositionRequest(t, "GET", path+"/tree", testWorkspaceID, "", 200, &tree)
	if len(tree.Nodes) != 1 || !tree.Nodes[0].IsDefaultRoot {
		t.Fatalf("missing default root: %+v", tree)
	}
	root := tree.Nodes[0].ID.String()
	check(existing, root, "root")
	propositionRequest(t, "PUT", "/api/issues/"+child, testWorkspaceID, `{"project_id":"`+dest+`"}`, 200, nil)
	check(child, root, "root")
	check(sub, g.ids["root"], "root")
	var configured propositionNodeWrite
	propositionRequest(t, "POST", path+"/nodes", testWorkspaceID, `{"title":"Explicit root","issue_id":"`+child+`"}`, 201, &configured)
	if configured.Node.ID.String() != root || configured.Node.IsDefaultRoot {
		t.Fatalf("replaced root: %+v", configured.Node)
	}
	check(child, root, "direct")
	propositionRequest(t, "POST", path+"/nodes", testWorkspaceID, `{"title":"Independent root"}`, 201, nil)
	check(existing, root, "root")
	if g.f.Count(t, "SELECT count(*) FROM research_issue_binding WHERE workspace_id=$1 AND project_id=$2 AND issue_id=$3", testWorkspaceID, dest, existing) != 1 {
		t.Fatal("root fallback must resolve to one node")
	}
	propositionRequest(t, "PUT", path, testWorkspaceID, `{"mode":"development"}`, 200, nil)
	var count int
	if err := testPool.QueryRow(t.Context(), "SELECT count(*) FROM research_issue_binding WHERE workspace_id=$1 AND project_id=$2", testWorkspaceID, dest).Scan(&count); err != nil || count != 0 {
		t.Fatalf("development bindings %d: %v", count, err)
	}
}

func TestResearchParentAdvancesOnce(t *testing.T) {
	g := newGateTree(t, "Autonomous handoff")
	parent := g.backingIssue("Review")
	successor := g.backingIssue("Next step")
	g.branchFor("review", "root", "AND", parent)
	g.branch("first", "review", "AND")
	g.branchFor("next", "review", "AND", successor)
	g.conclude("first", "proved", 200)
	var wake string
	g.f.QueryRow(t, "SELECT id FROM agent_task_queue WHERE issue_id=$1 AND status='queued'", parent).Scan(&wake)
	g.f.Exec(t, "UPDATE agent_task_queue SET status='running',started_at=now() WHERE id=$1", wake)
	call := researchTaskRequest(t, g, wake, g.agent)
	path := "/nodes/" + g.ids["next"] + "/runs"
	var result struct {
		TaskID string `json:"task_id"`
	}
	call(path, "{}", 201, &result)
	if result.TaskID == "" {
		t.Fatal("parent never dispatched")
	}
	g.f.Exec(t, "UPDATE agent_task_queue SET status='running',started_at=now() WHERE id=$1", result.TaskID)
	call(path, "{}", 409, nil)
	if g.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", successor) != 1 {
		t.Fatal("duplicate successor")
	}
	g.f.Exec(t, "UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE id=$1", result.TaskID)
	g.f.Task(t, g.agent, testutil.Cols{"issue_id": successor, "runtime_id": g.runtime, "status": "running"})
	call(path, "{}", 409, nil)
}

func TestResearchManagerReviewsUnownedParent(t *testing.T) {
	g := newGateTree(t, "Unowned parent")
	manager := g.f.Agent(t, "Coordinator", g.runtime)
	main := g.f.Issue(t, "Manager", testutil.Cols{"project_id": g.project, "assignee_type": "agent", "assignee_id": manager})
	t.Cleanup(func() { cleanupTestIssue(t, main) })
	g.f.Exec(t, "UPDATE project SET manager_agent_id=$1,manager_issue_id=$2,manager_assigned_by=$3 WHERE id=$4", manager, main, testUserID, g.project)
	g.branch("first", "root", "AND")
	g.branch("next", "root", "AND")
	g.conclude("first", "proved", 200)
	g.conclude("first", "proved", 200)
	if g.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", main) != 1 || g.f.Count(t, "SELECT count(*) FROM comment WHERE issue_id=$1 AND content LIKE '%pm-branch:%'", main) != 1 {
		t.Fatal("expected one manager handoff")
	}
	g.expect(map[string]string{"root": "pending", "next": "pending"})
}

func TestResearchManagerRoleAndIssueTurnDelivery(t *testing.T) {
	g := newGateTree(t, "Scoped managers")
	parent := g.backingIssue("Parent")
	g.branchFor("review", "root", "AND", parent)
	child := g.backingIssue("Child")
	g.branchFor("child", "review", "AND", child)
	g.branch("sibling", "review", "AND")
	task := g.f.Task(t, g.agent, testutil.Cols{"issue_id": parent, "status": "running", "runtime_id": g.runtime})
	q := db.New(testPool)
	for issue, want := range map[string]bool{parent: true, child: false} {
		row, err := q.GetIssue(t.Context(), toPgUUID(t, issue))
		if err != nil {
			t.Fatal(err)
		}
		active := db.AgentTaskQueue{AgentID: toPgUUID(t, g.agent), IssueID: row.ID, ID: toPgUUID(t, task)}
		ctx, err := testAPIHandler.TaskService.ResearchContext(t.Context(), active, row, pgtype.UUID{}, false, 0, 1)
		if err != nil || ctx == nil || ctx.NodeManager != want {
			t.Fatalf("wrong node role for %s: %+v (%v)", issue, ctx, err)
		}
	}
	g.conclude("child", "proved", 200)
	if g.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", parent) != 1 || g.f.Count(t, "SELECT count(*) FROM task_intervention WHERE task_id=$1 AND actor_type='system'", task) != 1 {
		t.Fatal("child result did not reach the existing issue turn exactly once")
	}
}
