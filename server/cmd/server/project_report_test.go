package main

import (
	"strings"
	"sync"
	"testing"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestProjectReportLifecycle(t *testing.T) {
	g := newGateTree(t, "Report history")
	g.branch("lemma", "root", "AND")
	var timeline struct {
		Reports  []db.ListProjectReportsRow
		Schedule db.GetProjectReportScheduleRow
	}
	call := func(method, path, body string, code int) {
		t.Helper()
		propositionRequest(t, method, g.base+"/reports"+path, testWorkspaceID, body, code, &timeline)
	}
	call("POST", "", `{"kind":"final","base_version":0}`, 409)
	call("POST", "", `{"kind":"status","base_version":0}`, 200)
	call("POST", "", `{"kind":"status","base_version":0}`, 409)
	call("PUT", "/schedule", `{"hours":2}`, 400)
	call("PUT", "/schedule", `{"hours":24}`, 200)
	if timeline.Schedule.Hours != 24 || !timeline.Schedule.NextAt.Valid {
		t.Fatal("missing schedule")
	}
	g.f.Exec(t, "UPDATE project_report_schedule SET next_at=now()-interval '3 days' WHERE project_id=$1", g.project)
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			if err := testAPIHandler.SweepProjectReports(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	call("GET", "", "", 200)
	if len(timeline.Reports) != 2 || timeline.Reports[0].TriggerKind != "scheduled" || timeline.Reports[0].Version != 2 {
		t.Fatalf("expected one scheduled status: %+v", timeline)
	}
	propositionRequest(t, "PATCH", g.base+"/nodes/"+g.ids["lemma"]+"/status", testWorkspaceID, `{"status":"proved","evidence":"**Bound proved**"}`, 200, nil)
	g.conclude("lemma", "proved", 200)
	call("GET", "", "", 200)
	if len(timeline.Reports) != 3 || timeline.Reports[0].Kind != "final" || timeline.Reports[0].RootStatus != "proved" || timeline.Schedule.Hours != 0 {
		t.Fatalf("expected one final and stopped schedule: %+v", timeline)
	}
	call("PUT", "/schedule", `{"hours":1}`, 409)
	propositionRequest(t, "PATCH", g.base+"/nodes/"+g.ids["root"]+"/summary", testWorkspaceID, `{"summary_base":"","summary":"Later revision"}`, 200, nil)
	call("POST", "", `{"kind":"final","base_version":1}`, 200)
	for _, version := range []string{"status/1", "final/1", "final/2"} {
		var data struct {
			Nodes []struct{ Summary, Evidence string }
		}
		propositionRequest(t, "GET", g.base+"/reports/"+version, testWorkspaceID, "", 200, &data)
		if len(data.Nodes) != 2 || (data.Nodes[1].Evidence == "**Bound proved**") != strings.HasPrefix(version, "final") || (data.Nodes[0].Summary == "Later revision") != (version == "final/2") {
			t.Fatalf("snapshot %s: %+v", version, data)
		}
	}
	other := newGateTree(t, "Other report project")
	propositionRequest(t, "GET", other.base+"/reports/final/1", testWorkspaceID, "", 404, nil)
	other.conclude("root", "refuted", 200)
	propositionRequest(t, "GET", other.base+"/reports", testWorkspaceID, "", 200, &timeline)
	if len(timeline.Reports) != 1 || timeline.Reports[0].RootStatus != "refuted" {
		t.Fatal("missing refutation")
	}
}

func TestResearchIndependentRootsShareManager(t *testing.T) {
	g := newGateTree(t, "Independent research")
	manager := g.f.Agent(t, "Coordinator", g.runtime)
	propositionRequest(t, "PUT", g.base+"/manager", testWorkspaceID, `{"manager_agent_id":"`+manager+`"}`, 200, nil)
	var main string
	g.f.QueryRow(t, "SELECT manager_issue_id::text FROM project WHERE id=$1", g.project).Scan(&main)
	t.Cleanup(func() { cleanupTestIssue(t, main) })

	var root propositionNodeWrite
	propositionRequest(t, "POST", g.base+"/nodes", testWorkspaceID, `{"title":"Second root"}`, 201, &root)
	g.ids["second"] = root.Node.ID.String()
	if g.ids["root"] == g.ids["second"] || root.Node.ParentNodeID.Valid || root.Gate != nil {
		t.Fatalf("expected independent root: %+v", root)
	}
	g.branchFor("first premise", "root", "AND", g.backingIssue("First work"))
	g.branchFor("second premise", "second", "REFUTATION", g.backingIssue("Second work"))
	g.launch("first premise")

	type timeline struct {
		Reports  []db.ListProjectReportsRow
		Schedule db.GetProjectReportScheduleRow
	}
	reports := func(method, suffix, body string, code int) (out timeline) {
		t.Helper()
		propositionRequest(t, method, g.base+"/reports"+suffix, testWorkspaceID, body, code, &out)
		return out
	}
	reports("PUT", "/schedule", `{"hours":24}`, 200)
	g.conclude("first premise", "proved", 200)
	g.expect(map[string]string{"root": "proved", "second": "pending", "second premise": "pending"})
	if out := reports("GET", "", "", 200); len(out.Reports) != 0 || out.Schedule.Hours != 24 {
		t.Fatalf("unfinished root retains the schedule: %+v", out)
	}
	reports("POST", "", `{"kind":"final","base_version":0}`, 409)
	if out := reports("POST", "", `{"kind":"status","base_version":0}`, 200); len(out.Reports) != 1 || out.Reports[0].RootStatus != "pending" {
		t.Fatalf("expected one forest status report: %+v", out)
	}
	g.launch("second premise")
	g.conclude("second premise", "proved", 200)
	g.expect(map[string]string{"root": "proved", "second": "refuted"})
	if out := reports("GET", "", "", 200); len(out.Reports) != 2 || out.Reports[0].RootStatus != "mixed" || out.Schedule.Hours != 0 {
		t.Fatalf("expected a final report after both verdicts: %+v", out)
	}
	reports("POST", "", `{"kind":"final","base_version":1}`, 200)
	var final struct {
		Nodes []struct{ ID, Status string }
	}
	propositionRequest(t, "GET", g.base+"/reports/final/1", testWorkspaceID, "", 200, &final)
	verdicts := make(map[string]string)
	for _, node := range final.Nodes {
		verdicts[node.ID] = node.Status
	}
	if len(final.Nodes) != 4 || verdicts[g.ids["root"]] != "proved" || verdicts[g.ids["second"]] != "refuted" {
		t.Fatalf("final snapshot lost a root or branch: %+v", final)
	}

	for _, nodeID := range []string{g.ids["root"], g.ids["second"]} {
		if g.f.Count(t, "SELECT count(*) FROM comment WHERE issue_id=$1 AND content LIKE $2", main, "%pm-root:"+nodeID+":%") != 1 {
			t.Fatalf("expected a verdict for %s on the shared Manager issue", nodeID)
		}
	}
	if g.f.Count(t, "SELECT count(*) FROM research_issue_binding WHERE project_id=$1 AND binding='manager' AND issue_id=$2", g.project, main) != 1 {
		t.Fatal("expected exactly one binding to the original Manager issue")
	}
}
