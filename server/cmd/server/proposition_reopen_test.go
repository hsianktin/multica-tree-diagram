package main

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func (g *gateTree) reopen(want int, ids ...string) {
	g.t.Helper()
	body, err := json.Marshal(map[string]any{"node_ids": ids, "reason": "Missing controls"})
	if err != nil {
		g.t.Fatal(err)
	}
	propositionRequest(g.t, "POST", g.base+"/tree/reopen", testWorkspaceID, string(body), want, nil)
}

func TestPropositionReopenTen(t *testing.T) {
	g := newGateTree(t, "Recheck ten results")
	var ids []string
	var originalIssues []string
	for i := range 10 {
		name := fmt.Sprintf("case %d", i)
		issue := g.f.Issue(t, name, testutil.Cols{"project_id": g.project, "status": "done", "assignee_type": "agent", "assignee_id": g.agent})
		g.branchFor(name, "root", "SUBSET", issue)
		ids = append(ids, g.ids[name])
		originalIssues = append(originalIssues, issue)
		propositionRequest(t, "PATCH", g.base+"/nodes/"+g.ids[name]+"/status", testWorkspaceID, `{"status":"proved","evidence":"Initial estimate"}`, 200, nil)
	}
	g.conclude("root", "proved", 200)
	g.expect(map[string]string{"root/SUBSET": "satisfied"})
	other := newGateTree(t, "Other project")
	g.reopen(404, append(ids, other.ids["root"])...)
	g.expect(map[string]string{"case 0": "proved", "root/SUBSET": "satisfied"})
	g.f.Exec(t, "UPDATE proposition_nodes SET progress_done=progress_total, wait_tag='old' WHERE id=$1", ids[0])
	body, err := json.Marshal(map[string]any{"node_ids": ids, "reason": "Missing controls"})
	if err != nil {
		t.Fatal(err)
	}
	request := researchTaskHTTP(t, g, g.f.Task(t, g.agent, testutil.Cols{"status": "running", "runtime_id": g.runtime}), g.agent)
	for range 2 {
		var response struct{ Nodes []db.PropositionNode }
		request("POST", "/tree/reopen", string(body), 200, &response)
		if len(response.Nodes) != 10 {
			t.Fatalf("got %d nodes", len(response.Nodes))
		}
		for _, n := range response.Nodes {
			if n.Status != "running" || !n.IssueID.Valid || n.ProgressDone != 0 || n.WaitTag != "" {
				t.Fatalf("unexpected node after reopen: %+v", n)
			}
		}
	}
	g.expect(map[string]string{"root": "proved", "root/SUBSET": "pending"})
	for query, want := range map[string]int{
		"SELECT count(*) FROM issue WHERE project_id=$1 AND status='in_progress'":                                               10,
		"SELECT count(*) FROM agent_task_queue t JOIN issue i ON i.id=t.issue_id WHERE i.project_id=$1":                         0,
		"SELECT count(*) FROM node_messages WHERE project_id=$1 AND tag='conclusion_evidence' AND content='Initial estimate'":   10,
		"SELECT count(*) FROM node_messages WHERE project_id=$1 AND tag='reopened' AND content LIKE '%Missing controls%'":       10,
		"SELECT count(*) FROM project_report WHERE project_id=$1 AND kind='final' AND snapshot->'nodes'->1->>'status'='proved'": 1,
	} {
		if got := g.f.Count(t, query, g.project); got != want {
			t.Errorf("%s got %d, want %d", query, got, want)
		}
	}
	var launched struct {
		Node   db.PropositionNode `json:"node"`
		TaskID string             `json:"task_id"`
	}
	propositionRequest(t, "POST", g.base+"/nodes/"+ids[0]+"/runs", testWorkspaceID, fmt.Sprintf(`{"issue_id":%q}`, originalIssues[0]), 201, &launched)
	if launched.TaskID == "" || launched.Node.ID.String() != ids[0] || launched.Node.IssueID.String() != originalIssues[0] {
		t.Fatalf("reopened run did not reuse the original node and issue: %+v", launched)
	}
	if got := g.f.Count(t, "SELECT count(*) FROM issue WHERE project_id=$1", g.project); got != len(originalIssues) {
		t.Fatalf("reopened run created a duplicate issue: got %d, want %d", got, len(originalIssues))
	}
}

func TestPropositionReopenPath(t *testing.T) {
	g := newGateTree(t, "Reassess proof")
	g.branch("a", "root", "OR")
	g.branch("b", "root", "OR")
	g.branch("c", "a", "AND")
	path := g.base + "/tree/reopen"
	for _, body := range []string{`{}`, `{"node_ids":["bad"]}`, `{"node_ids":[]}`, `{"node_ids":["` + g.ids["a"] + `"],"reason":" "}`} {
		propositionRequest(t, "POST", path, testWorkspaceID, body, 400, nil)
	}
	g.reopen(409, g.ids["a"])
	g.conclude("c", "refuted", 200)
	g.conclude("b", "refuted", 200)
	g.expect(map[string]string{"root": "refuted", "a": "refuted"})
	g.reopen(409, g.ids["c"])
	g.expect(map[string]string{"c": "refuted", "a/AND": "refuted"})
	g.reopen(200, g.ids["c"], g.ids["a"], g.ids["root"])
	g.expect(map[string]string{"root": "running", "a": "running", "c": "running", "a/AND": "pending", "root/OR": "pending", "b": "refuted"})
	g.conclude("c", "proved", 200)
	g.expect(map[string]string{"root": "proved", "a": "proved", "root/OR": "satisfied"})
	if g.f.Count(t, "SELECT count(*) FROM project_report WHERE project_id=$1 AND kind='final'", g.project) != 2 {
		t.Fatal("missing report history")
	}
}

func TestPropositionReopenPrunedRequiresOpenParent(t *testing.T) {
	g := newGateTree(t, "Keep cancelled work closed")
	issue := g.f.Issue(t, "Original", testutil.Cols{"project_id": g.project, "status": "done"})
	g.branchFor("a", "root", "OR", issue)
	g.branch("b", "root", "OR")
	task := g.run("b")
	g.concludeWithPruning("a", "proved", 200)
	g.reopen(409, g.ids["b"])
	g.expect(map[string]string{"root": "proved", "a": "proved", "b": "pruned"})
	if g.f.Count(t, "SELECT count(*) FROM issue WHERE id=$1 AND status='done'", issue) != 1 {
		t.Fatal("partial issue update")
	}
	g.reopen(200, g.ids["root"], g.ids["a"])
	g.expect(map[string]string{"b": "pruned", "root/OR": "pending"})
	g.reopen(200, g.ids["b"])
	g.expect(map[string]string{"b": "running", "root/OR": "pending"})
	if status, _ := taskState(t, task); status != "cancelled" {
		t.Fatalf("pruned task %s", status)
	}
}

func TestPropositionReopenPrunedRequiresViableANDRoute(t *testing.T) {
	g := newGateTree(t, "Restore failed AND route")
	g.branch("failed", "root", "AND")
	issue := g.f.Issue(t, "Pruned work", testutil.Cols{"project_id": g.project, "status": "done"})
	g.branchFor("pruned", "root", "AND", issue)
	g.branch("alternative", "root", "OR")
	g.concludeWithPruning("failed", "refuted", 200)
	g.reopen(409, g.ids["pruned"])
	g.expect(map[string]string{"root": "pending", "pruned": "pruned", "root/AND": "refuted"})
	if g.f.Count(t, "SELECT count(*) FROM issue WHERE id=$1 AND status='done'", issue) != 1 {
		t.Fatal("blocked reopen changed the linked issue")
	}
	g.reopen(200, g.ids["pruned"], g.ids["failed"])
	g.expect(map[string]string{"root": "pending", "pruned": "running", "failed": "running", "root/AND": "pending"})
	if g.f.Count(t, "SELECT count(*) FROM issue WHERE id=$1 AND status='in_progress'", issue) != 1 {
		t.Fatal("reopen did not restore the linked issue")
	}
}

func TestPropositionReopenReportAndManager(t *testing.T) {
	g := newGateTree(t, "Revised verdict")
	manager := g.f.Agent(t, "Manager", g.runtime)
	main := g.f.Issue(t, "Manager", testutil.Cols{"project_id": g.project, "assignee_type": "agent", "assignee_id": manager})
	t.Cleanup(func() { cleanupTestIssue(t, main) })
	g.f.Exec(t, "UPDATE project SET manager_agent_id=$1,manager_issue_id=$2,manager_assigned_by=$3 WHERE id=$4", manager, main, testUserID, g.project)
	propositionRequest(t, "PATCH", g.base+"/nodes/"+g.ids["root"]+"/status", testWorkspaceID, `{"status":"proved","evidence":"Old proof"}`, 200, nil)
	g.reopen(200, g.ids["root"])
	g.conclude("root", "refuted", 200)
	g.conclude("root", "refuted", 200)
	for _, verdict := range []string{"proved", "refuted"} {
		if g.f.Count(t, "SELECT count(*) FROM comment WHERE issue_id=$1 AND content LIKE '%' || $2::text || '%'", main, "Research root "+verdict) != 1 {
			t.Fatalf("expected one %s notice", verdict)
		}
	}
	for version, want := range map[string]string{"1": "Old proof", "2": ""} {
		var data struct{ Nodes []struct{ Evidence string } }
		propositionRequest(t, "GET", g.base+"/reports/final/"+version, testWorkspaceID, "", 200, &data)
		if len(data.Nodes) != 1 || data.Nodes[0].Evidence != want {
			t.Fatalf("wrong evidence in final %s: %+v", version, data)
		}
	}
}

func TestPropositionReopenRollsBackIssueChanges(t *testing.T) {
	g := newGateTree(t, "Closed parent")
	issue := g.f.Issue(t, "Done", testutil.Cols{"project_id": g.project, "status": "done"})
	g.branchFor("first", "root", "SUBSET", issue)
	g.branch("second", "root", "OR")
	g.conclude("first", "proved", 200)
	g.conclude("second", "proved", 200)
	// The SUBSET can be reopened independently, but the OR requires the root.
	g.reopen(409, g.ids["first"], g.ids["second"])
	g.expect(map[string]string{"first": "proved", "second": "proved", "root": "proved", "root/SUBSET": "satisfied"})
	if g.f.Count(t, "SELECT count(*) FROM issue WHERE id=$1 AND status='done'", issue) != 1 ||
		g.f.Count(t, "SELECT count(*) FROM node_messages WHERE project_id=$1 AND tag='reopened'", g.project) != 0 {
		t.Fatal("failed batch left partial changes")
	}
}
