package handler

import (
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func readProgressProject(t *testing.T, h *Handler, project, window string) *progressProject {
	t.Helper()
	var data workspaceProgress
	testutil.Call(t, h.WorkspaceProgress, newRequest("GET", "/api/workspace-progress?window="+window+"&project_id="+project, nil)).Want(200).JSON(&data)
	if data.AsOf.IsZero() || data.Truncated || len(data.Projects) != 1 || data.Projects[0].ID != project || data.Projects[0].Rows == nil {
		t.Fatalf("bad project response %+v", data)
	}
	return data.Projects[0]
}

func TestWorkspaceProgressDevelopment(t *testing.T) {
	project := dbfx.Project(t, "Progress", testutil.Cols{"mode": "development"})
	root := dbfx.Issue(t, "Root", testutil.Cols{"project_id": project})
	child := dbfx.Issue(t, "Child", testutil.Cols{"project_id": project, "parent_issue_id": root, "status": "blocked", "assignee_type": "member", "assignee_id": testUserID})
	dbfx.Issue(t, "Review", testutil.Cols{"project_id": project, "parent_issue_id": child, "status": "in_review"})
	old := dbfx.Issue(t, "Old completion", testutil.Cols{"project_id": project, "status": "done", "created_at": time.Now().Add(-10 * 24 * time.Hour)})
	dbfx.Comment(t, old, "A new comment is not a recent completion")
	dbfx.Insert(t, "activity_log", testutil.Cols{"workspace_id": testWorkspaceID, "issue_id": old, "action": "status_changed", "details": `{"from":"in_review","to":"done"}`, "created_at": time.Now().Add(-48 * time.Hour)})
	comment := dbfx.Comment(t, child, "Milestone text should stay in the issue")
	dbfx.InsertNoID(t, "issue_progress_milestone", testutil.Cols{"workspace_id": testWorkspaceID, "project_id": project, "source_issue_id": child, "comment_id": comment}, "comment_id=$1", comment)
	for _, label := range []string{"Alice", "Bob", "Charlie"} {
		agent := dbfx.Agent(t, label, testRuntimeID)
		dbfx.Task(t, agent, testutil.Cols{"issue_id": child, "status": "completed", "completed_at": time.Now()})
	}
	p := readProgressProject(t, testHandler, project, "24h")
	if p.Total != 2 || p.Completed != 1 || len(p.Rows) != 1 {
		t.Fatalf("wrong grouping or time window %+v", p)
	}
	r := p.Rows[0]
	if !r.Visible || r.ID != root || r.Kind != "issue" || r.Identifier == "" || r.Attention != "" || r.RelatedAttention != "blocked" || r.Status != "todo" || r.NeedsMe || r.Completed || r.Active || len(r.Issues) != 3 || len(r.Segments) != 4 {
		t.Fatalf("root %+v", r)
	}
	for _, s := range r.Segments {
		if s.IssueID != child || s.Kind == "run" && (s.Label == "" || s.End == nil) || s.Kind == "milestone" && (s.ID != comment || s.Label != "") {
			t.Fatalf("segment %+v", s)
		}
	}
	p = readProgressProject(t, testHandler, project, "3d")
	if len(p.Rows) != 2 || p.Rows[1].ID != old || !p.Rows[1].Completed || len(p.Rows[1].Segments) != 1 || p.Rows[1].Segments[0].Status != "done" {
		t.Fatalf("expected earlier transition %+v", p.Rows)
	}
}

func TestWorkspaceProgressResearch(t *testing.T) {
	project := dbfx.Project(t, "Proof", testutil.Cols{"mode": "research", "lead_type": "member", "lead_id": testUserID})
	agent := dbfx.Agent(t, "Analyst", testRuntimeID)
	manager := dbfx.Issue(t, "Manager", testutil.Cols{"project_id": project, "status": "in_progress"})
	dbfx.Exec(t, "UPDATE project SET manager_issue_id=$1 WHERE id=$2", manager, project)
	parent := dbfx.Issue(t, "Research", testutil.Cols{"project_id": project, "status": "done"})
	child := dbfx.Issue(t, "Review", testutil.Cols{"project_id": project, "parent_issue_id": parent, "status": "in_review", "assignee_type": "agent", "assignee_id": agent, "creator_type": "agent", "creator_id": agent})
	unbound := dbfx.Issue(t, "Separate", testutil.Cols{"project_id": project, "status": "todo"})
	node := dbfx.Insert(t, "proposition_nodes", testutil.Cols{"workspace_id": testWorkspaceID, "project_id": project, "relation_type": "ROOT", "title": "Proof", "issue_id": parent})
	dbfx.Insert(t, "proposition_nodes", testutil.Cols{"workspace_id": testWorkspaceID, "project_id": project, "relation_type": "ROOT", "title": "Other", "status": "refuted"})
	dbfx.Task(t, agent, testutil.Cols{"issue_id": child, "status": "completed", "started_at": time.Now().Add(-21 * 24 * time.Hour), "completed_at": time.Now().Add(-20 * 24 * time.Hour)})
	h := *testHandler
	h.Compute = NewComputeStore()
	h.Compute.apply(computeReport{WorkspaceID: testWorkspaceID, DaemonID: "progress", Jobs: []ComputeJob{
		computeJobFixture("successful", child, "succeeded"), computeJobFixture("running", unbound, "running"),
	}})
	p := readProgressProject(t, &h, project, "7d")
	if p.Open != 1 || p.LastProgress == nil || p.LastProgress.Kind != "node" || p.LastProgress.ID != node || p.Total != 2 || p.Completed != 1 || len(p.Rows) != 3 {
		t.Fatalf("node count %+v", p)
	}
	for _, r := range p.Rows {
		switch r.ID {
		case node:
			if r.Kind != "node" || r.Completed || r.NeedsMe || r.Attention != "" || r.RelatedAttention != "in_review" || len(r.Issues) != 2 || r.Issues[1].ID != child {
				t.Fatalf("inheritance or verdict %+v", r)
			}
		case unbound:
			if r.Kind != "issue" || r.Visible || len(r.Issues) != 1 {
				t.Fatalf("compute mapping %+v", r)
			}
		default:
			if !r.Completed || !r.Visible || len(r.Issues) != 0 || r.Status != "refuted" {
				t.Fatalf("unlinked node %+v", r)
			}
		}
	}
}

func TestWorkspaceProgressAccess(t *testing.T) {
	project := dbfx.Project(t, "Project", testutil.Cols{"mode": "development"})
	issue := dbfx.Issue(t, "Work", testutil.Cols{"project_id": project})
	private, owner, member := privateAgentTestFixture(t)
	dbfx.Task(t, private, testutil.Cols{"issue_id": issue, "started_at": time.Now(), "status": "running", "runtime_id": testRuntimeID})
	for _, status := range []string{"waiting", "cancelled"} {
		cols := testutil.Cols{"id": testutil.Raw("gen_random_uuid()"), "workspace_id": testWorkspaceID, "creator_user_id": owner, "agent_id": private, "issue_id": issue,
			"condition": `{"kind":"quota.available","provider":"codex","min_remaining":20}`, "resource_key": "quota:codex", "status": status}
		if status == "cancelled" {
			cols["finished_at"] = time.Now()
			cols["created_at"] = time.Now().Add(-time.Minute)
		}
		dbfx.Insert(t, "event_subscription", cols)
	}
	req := newRequest("GET", "/api/workspace-progress?project_id="+project, nil)
	req.Header.Set("X-User-ID", member)
	var data workspaceProgress
	testutil.Call(t, testHandler.WorkspaceProgress, req).Want(200).JSON(&data)
	if len(data.Projects) != 1 || len(data.Projects[0].Rows) != 0 || data.Projects[0].LastProgress != nil {
		t.Fatal("inaccessible run or wait made a row visible")
	}
	foreign := dbfx.Workspace(t, "Other", "other-progress")
	other := dbfx.Project(t, "Other", testutil.Cols{"workspace_id": foreign})
	for query, status := range map[string]int{"?window=1y": 400, "?project_id=bad": 400, "?project_id=" + other: 404} {
		testutil.Call(t, testHandler.WorkspaceProgress, newRequest("GET", "/api/workspace-progress"+query, nil)).Want(status)
	}
	req = newRequest("GET", "/api/workspace-progress", nil)
	req.Header.Set("X-Workspace-ID", foreign)
	testutil.Call(t, testHandler.WorkspaceProgress, req).Want(404)
}

func TestWorkspaceProgressCycleAndProjectBoundary(t *testing.T) {
	p := dbfx.Project(t, "Current", testutil.Cols{"mode": "development"})
	other := dbfx.Project(t, "Other", testutil.Cols{"mode": "development"})
	foreign := dbfx.Issue(t, "Foreign", testutil.Cols{"project_id": other})
	standalone := dbfx.Issue(t, "Standalone", testutil.Cols{"project_id": p, "parent_issue_id": foreign})
	agent := dbfx.Agent(t, "Worker", testRuntimeID)
	dbfx.Task(t, agent, testutil.Cols{"issue_id": standalone, "runtime_id": testRuntimeID, "status": "running", "created_at": time.Now().Add(-12 * 24 * time.Hour)})
	a := dbfx.Issue(t, "First", testutil.Cols{"project_id": p})
	b := dbfx.Issue(t, "Next", testutil.Cols{"project_id": p, "parent_issue_id": a, "status": "blocked", "assignee_type": "agent", "assignee_id": agent})
	dbfx.Exec(t, "UPDATE issue SET parent_issue_id=$1 WHERE id=$2", b, a)
	rows := readProgressProject(t, testHandler, p, "24h").Rows
	if len(rows) != 2 || rows[0].ID != standalone || !rows[0].Active || len(rows[0].Segments) != 1 || rows[0].Segments[0].End != nil ||
		rows[1].ID != a || rows[1].NeedsMe || len(rows[1].Issues) != 2 {
		t.Fatalf("cross-project hierarchy or cycle broke rollup: %+v", rows)
	}
}

func TestWorkspaceProgressHistory(t *testing.T) {
	project := dbfx.Project(t, "History", testutil.Cols{"mode": "development", "status": "in_progress"})
	root := dbfx.Issue(t, "Root", testutil.Cols{"project_id": project})
	child := dbfx.Issue(t, "Child", testutil.Cols{"project_id": project, "parent_issue_id": root})
	dbfx.Issue(t, "Cancelled", testutil.Cols{"project_id": project, "status": "cancelled"})
	done := dbfx.Issue(t, "Done", testutil.Cols{"project_id": project, "status": "done"})
	agent := dbfx.Agent(t, "Worker", testRuntimeID)
	at := time.Now().UTC().Truncate(time.Second).Add(-20 * 24 * time.Hour)
	dbfx.Task(t, agent, testutil.Cols{"issue_id": child, "status": "completed", "started_at": at.Add(-time.Hour), "completed_at": at})
	dbfx.Task(t, agent, testutil.Cols{"issue_id": done, "status": "failed", "started_at": at.Add(-3 * time.Hour), "completed_at": at.Add(-2 * time.Hour)})
	dbfx.Task(t, agent, testutil.Cols{"issue_id": done, "status": "cancelled", "completed_at": at.Add(time.Hour)})
	for _, window := range []string{"24h", "7d"} {
		p := readProgressProject(t, testHandler, project, window)
		if p.Status != "in_progress" || p.Open != 1 || p.Total != 3 || p.Completed != 1 || len(p.Rows) != 0 {
			t.Fatalf("unexpected project %+v", p)
		}
		last := p.LastProgress
		if last == nil || !last.At.Equal(at) || last.ID != root || last.Kind != "issue" || last.Identifier == "" || last.Title != "Root" || last.Status != "completed" {
			t.Fatalf("unexpected history %+v", last)
		}
	}
}

func TestWorkspaceProgressRootStatusAndRelatedAttention(t *testing.T) {
	project := dbfx.Project(t, "Root Attention", testutil.Cols{"mode": "development"})
	root := dbfx.Issue(t, "Root", testutil.Cols{"project_id": project, "status": "in_progress"})
	child := dbfx.Issue(t, "Child", testutil.Cols{"project_id": project, "parent_issue_id": root, "status": "blocked",
		"assignee_type": "member", "assignee_id": testUserID})
	for _, status := range []string{"in_progress", "blocked", "in_progress"} {
		dbfx.Exec(t, "UPDATE issue SET status=$2 WHERE id=$1", root, status)
		p := readProgressProject(t, testHandler, project, "24h")
		if len(p.Rows) != 1 {
			t.Fatalf("group missing after root status change: %+v", p)
		}
		r := p.Rows[0]
		ownAttention := ""
		if status == "blocked" {
			ownAttention = "blocked"
		}
		if r.ID != root || r.Status != status || r.Attention != ownAttention || r.RelatedAttention != "blocked" || r.NeedsMe || len(r.Issues) != 2 || r.Issues[1].ID != child || r.Issues[1].Status != "blocked" {
			t.Fatalf("root status or child attention was replaced after %s: %+v", status, r)
		}
	}
	dbfx.Exec(t, "UPDATE issue SET status='in_review' WHERE id=$1", child)
	r := readProgressProject(t, testHandler, project, "24h").Rows[0]
	if r.Status != "in_progress" || r.RelatedAttention != "in_review" || r.NeedsMe {
		t.Fatalf("child review should be independent: %+v", r)
	}
}

// Only an explicit mention of the viewer needs the viewer, and only until they
// answer, settle or archive it. Workflow status never does.
func TestWorkspaceProgressMentions(t *testing.T) {
	project := dbfx.Project(t, "Mentions", testutil.Cols{"mode": "development"})
	agent := dbfx.Agent(t, "Asker", testRuntimeID)
	me := "[@Me](mention://member/" + testUserID + ")"
	byAgent := testutil.Cols{"author_type": "agent", "author_id": agent, "created_at": time.Now().Add(-time.Hour)}
	issue := func(title string, cols testutil.Cols) string {
		cols["project_id"] = project
		return dbfx.Issue(t, title, cols)
	}
	asked := issue("Asked", testutil.Cols{"status": "todo"})
	manager := issue("Manager", testutil.Cols{"status": "in_progress"})
	dbfx.Exec(t, "UPDATE project SET manager_issue_id=$1 WHERE id=$2", manager, project)
	described := issue("Described", testutil.Cols{"creator_type": "agent", "creator_id": agent, "description": "Please check " + me})
	question := dbfx.Comment(t, asked, "Which default? "+me, byAgent)
	dbfx.Comment(t, asked, "No answer needed", byAgent)
	dbfx.Comment(t, manager, me+" decide", byAgent)

	// None of these ask the viewer for anything.
	issue("In review", testutil.Cols{"status": "in_review", "assignee_type": "member", "assignee_id": testUserID})
	issue("Blocked", testutil.Cols{"status": "blocked", "assignee_type": "agent", "assignee_id": agent})
	dbfx.Comment(t, issue("Finished", testutil.Cols{"status": "done"}), me, byAgent)
	dbfx.Comment(t, issue("Everyone", testutil.Cols{}), "[@all](mention://all/all) see "+testUserID, byAgent)
	dbfx.Comment(t, issue("Own words", testutil.Cols{}), me)
	answered := issue("Answered", testutil.Cols{})
	dbfx.Comment(t, answered, me, byAgent)
	dbfx.Comment(t, answered, "Use the second one")
	resolved := issue("Resolved", testutil.Cols{})
	thread := dbfx.Comment(t, resolved, me, byAgent)
	dbfx.Exec(t, "UPDATE comment SET resolved_at=now(), resolved_by_type='agent', resolved_by_id=$2 WHERE id=$1", thread, agent)

	read := func() (map[string]progressMention, map[string]bool) {
		t.Helper()
		var data workspaceProgress
		testutil.Call(t, testHandler.WorkspaceProgress, newRequest("GET", "/api/workspace-progress?project_id="+project, nil)).Want(200).JSON(&data)
		mentions, flagged := map[string]progressMention{}, map[string]bool{}
		for _, m := range data.Mentions {
			mentions[m.ID] = m
		}
		for _, r := range data.Projects[0].Rows {
			if r.NeedsMe {
				flagged[r.ID] = true
			}
		}
		return mentions, flagged
	}
	mentions, flagged := read()
	if len(mentions) != 3 || mentions[asked].CommentID != question || mentions[asked].Author != "Asker" || mentions[asked].ProjectID != project ||
		mentions[asked].Identifier == "" || mentions[manager].CommentID == "" || mentions[described].CommentID != "" || mentions[described].ID == "" {
		t.Fatalf("unexpected mentions %+v", mentions)
	}
	if flagged[manager] || len(flagged) > 2 {
		t.Fatalf("a row was flagged without a mention: %v", flagged)
	}

	// Archiving the notification settles it. Reading it does not.
	inbox := dbfx.Insert(t, "inbox_item", testutil.Cols{"workspace_id": testWorkspaceID, "recipient_type": "member", "recipient_id": testUserID,
		"type": "mentioned", "title": "Asked", "issue_id": asked, "read": true, "details": `{"comment_id":"` + question + `"}`})
	if mentions, _ = read(); mentions[asked].ID == "" {
		t.Fatal("reading a notification settled the request")
	}
	dbfx.Exec(t, "UPDATE inbox_item SET archived=true WHERE id=$1", inbox)
	if mentions, _ = read(); len(mentions) != 2 || mentions[asked].ID != "" {
		t.Fatalf("archived mention still waits: %+v", mentions)
	}
	// A new mention asks again, and a reply answers it.
	dbfx.Comment(t, asked, "Still open "+me, byAgent)
	if mentions, _ = read(); mentions[asked].ID == "" {
		t.Fatal("new mention ignored")
	}
	dbfx.Comment(t, asked, "Answer")
	dbfx.Comment(t, described, "Answer")
	if mentions, _ = read(); len(mentions) != 1 || mentions[manager].ID == "" {
		t.Fatalf("answered mentions still wait: %+v", mentions)
	}
}
