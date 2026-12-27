package main

import (
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// Agents create Research nodes only as the project manager or as the manager
// of an ancestor node; workers are told whom to ask. Members are unrestricted.
func TestPropositionNodeCreationRequiresManagerRole(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	project := f.Project(t, "Manager-only node creation", testutil.Cols{"mode": "research"})
	cleanupPropositionProject(t, project)
	pm := f.Agent(t, "Tree PM", "")
	nodeManager := f.Agent(t, "Tree node manager", "")
	worker := f.Agent(t, "Tree worker", "")
	mainIssue := f.Issue(t, "Main agent", testutil.Cols{"project_id": project, "assignee_type": "agent", "assignee_id": pm})
	f.Exec(t, "UPDATE project SET manager_agent_id=$1,manager_issue_id=$2,manager_assigned_by=$3 WHERE id=$4", pm, mainIssue, testUserID, project)
	nodeIssue := f.Issue(t, "Coarse node", testutil.Cols{"project_id": project, "assignee_type": "agent", "assignee_id": nodeManager})
	f.Issue(t, "Worker step", testutil.Cols{"project_id": project, "parent_issue_id": nodeIssue, "assignee_type": "agent", "assignee_id": worker})

	base := "/api/projects/" + project
	as := func(agent, path, body string, want int) *testutil.Response {
		t.Helper()
		task := f.Task(t, agent, testutil.Cols{"status": "completed", "completed_at": time.Now()})
		req := testutil.JSONRequest("POST", base+path, strings.NewReader(body))
		testutil.WithHeaders(req, "Authorization", "Bearer "+testToken, "X-Workspace-ID", testWorkspaceID,
			"X-Agent-ID", agent, "X-Task-ID", task)
		return testutil.Call(t, testServer.Config.Handler.ServeHTTP, req).Want(want)
	}

	// Root: only the project manager among agents.
	as(nodeManager, "/nodes", `{"title":"Root"}`, 403)
	var root, coarse, child, grandchild propositionNodeWrite
	as(pm, "/nodes", `{"title":"Root"}`, 201).JSON(&root)

	// The project manager creates the coarse node and links the node manager's issue.
	as(pm, "/nodes/"+root.Node.ID.String()+"/branches",
		`{"title":"Coarse node","relation_type":"AND","issue_id":"`+nodeIssue+`"}`, 201).JSON(&coarse)
	branchUnder := func(n propositionNodeWrite) string { return "/nodes/" + n.Node.ID.String() + "/branches" }

	// The node manager may split its node, and keeps the role further down.
	as(nodeManager, branchUnder(coarse), `{"title":"Subnode","relation_type":"AND"}`, 201).JSON(&child)
	as(nodeManager, branchUnder(child), `{"title":"Deeper","relation_type":"OR"}`, 201).JSON(&grandchild)
	// It has no authority above its node.
	as(nodeManager, branchUnder(root), `{"title":"Sibling","relation_type":"AND"}`, 403)

	// A worker on a child issue must ask; the refusal names both managers.
	var refusal struct {
		Error string `json:"error"`
	}
	as(worker, branchUnder(child), `{"title":"Worker idea","relation_type":"AND"}`, 403).JSON(&refusal)
	if !strings.Contains(refusal.Error, "Tree node manager") || !strings.Contains(refusal.Error, "Tree PM") {
		t.Fatalf("refusal must name the node manager and the project manager: %q", refusal.Error)
	}

	// Members are not restricted.
	propositionRequest(t, "POST", base+branchUnder(child), testWorkspaceID, `{"title":"Member idea","relation_type":"AND"}`, 201, nil)

	var tree struct {
		Nodes []struct{ Title string } `json:"nodes"`
	}
	propositionRequest(t, "GET", base+"/tree", testWorkspaceID, "", 200, &tree)
	var titles []string
	for _, n := range tree.Nodes {
		titles = append(titles, n.Title)
	}
	if got := strings.Join(titles, ","); strings.Contains(got, "Worker idea") || strings.Contains(got, "Sibling") || len(titles) != 5 {
		t.Fatalf("refused nodes must not be created: %v", titles)
	}
}
