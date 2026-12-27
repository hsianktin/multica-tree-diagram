package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func projectManagerRequest(method, projectID, suffix string, body any) *http.Request {
	return withURLParam(newRequest(method, "/api/projects/"+projectID+suffix, body), "id", projectID)
}

func TestProjectManagerAssignmentAndMemoryLifecycle(t *testing.T) {
	projectA := dbfx.Project(t, "Coordinator foundation A")
	projectB := dbfx.Project(t, "Coordinator foundation B")
	manager := dbfx.Agent(t, "Coordinator", testRuntimeID)
	replacement := dbfx.Agent(t, "Replacement coordinator", testRuntimeID)
	worker := dbfx.Agent(t, "Independent worker", testRuntimeID)
	issue := dbfx.Issue(t, "Worker's issue", testutil.Cols{
		"project_id": projectA, "assignee_type": "agent", "assignee_id": worker,
	})
	const memory = "/manager/memory"
	cleanupManagerRuntime(t, projectA, projectB)
	set := func(project string, agent any) ProjectResponse {
		return testutil.Decode[ProjectResponse](t, testHandler.SetProjectManager, projectManagerRequest("PUT", project, "/manager", map[string]any{"manager_agent_id": agent}), http.StatusOK)
	}
	getMemory := func(project, suffix string) projectManagerMemoryResponse {
		return testutil.Decode[projectManagerMemoryResponse](t, testHandler.GetProjectManagerMemory, projectManagerRequest("GET", project, memory+suffix, nil), http.StatusOK)
	}
	put := func(project string, revision int, body string) *http.Request {
		return projectManagerRequest("PUT", project, memory, map[string]any{"expected_revision": revision, "body": body})
	}

	a, b := set(projectA, manager), set(projectB, manager)
	if a.ManagerAgentID == nil || *a.ManagerAgentID != manager ||
		b.ManagerAgentID == nil || *b.ManagerAgentID != manager ||
		a.ManagerIssueID == nil || b.ManagerIssueID == nil || *a.ManagerIssueID == *b.ManagerIssueID {
		t.Fatalf("each project needs a separate assigned issue: A=%+v B=%+v", a, b)
	}
	managerIssueID := *a.ManagerIssueID
	if a.IssueCount != 1 || b.IssueCount != 0 {
		t.Fatalf("manager issues must not count towards project stats: A=%d B=%d", a.IssueCount, b.IssueCount)
	}
	if p := set(projectA, manager); p.ManagerIssueID == nil || *p.ManagerIssueID != managerIssueID {
		t.Fatalf("setting the same manager must reuse the issue: %+v", p)
	}
	queued := dbfx.Task(t, manager, testutil.Cols{"issue_id": managerIssueID, "runtime_id": testRuntimeID, "status": "queued"})
	if got := getMemory(projectA, ""); got.Revision != 0 || got.Body != "" || got.EditorID != nil || got.EditorType != nil {
		t.Fatalf("new project has non-empty memory: %+v", got)
	}
	v1 := testutil.Decode[projectManagerMemoryResponse](t, testHandler.PutProjectManagerMemory, put(projectA, 0, "# Goal\nVerify two independent results.\n"), http.StatusOK)
	if v1.Revision != 1 || v1.EditorID == nil || *v1.EditorID != testUserID || v1.EditorType == nil || *v1.EditorType != "member" || v1.CreatedAt == nil {
		t.Fatalf("missing revision metadata: %+v", v1)
	}
	if b := getMemory(projectB, ""); b.Revision != 0 {
		t.Fatalf("same agent's other project inherited memory: %+v", b)
	}
	testutil.Call(t, testHandler.PutProjectManagerMemory, put(projectB, 0, "Independent goal.")).Want(http.StatusOK)

	if p := set(projectA, replacement); p.ManagerAgentID == nil || *p.ManagerAgentID != replacement ||
		p.ManagerIssueID == nil || *p.ManagerIssueID != managerIssueID {
		t.Fatalf("replacement not persisted: %+v", p.ManagerAgentID)
	}
	var assignee, runStatus string
	dbfx.QueryRow(t, `SELECT assignee_id::text FROM issue WHERE id = $1`, managerIssueID).Scan(&assignee)
	dbfx.QueryRow(t, `SELECT status FROM agent_task_queue WHERE id = $1`, queued).Scan(&runStatus)
	if assignee != replacement || runStatus != "cancelled" {
		t.Fatalf("replacement must reassign the issue and cancel old work: assignee=%s run=%s", assignee, runStatus)
	}
	v2 := testutil.Decode[projectManagerMemoryResponse](t, testHandler.PutProjectManagerMemory, put(projectA, 1, "Updated goal."), http.StatusOK)
	if v2.Revision != 2 || v2.Body != "Updated goal." {
		t.Fatalf("replacement revision: %+v", v2)
	}
	testutil.Call(t, testHandler.PutProjectManagerMemory, put(projectA, 1, "Stale edit.")).Want(http.StatusConflict)
	if p := set(projectA, nil); p.ManagerAgentID != nil {
		t.Fatalf("manager not removed: %+v", p.ManagerAgentID)
	}
	var parkedStatus string
	dbfx.QueryRow(t, `SELECT status FROM issue WHERE id = $1`, managerIssueID).Scan(&parkedStatus)
	if parkedStatus != "cancelled" {
		t.Fatalf("removal must park the same issue, got %s", parkedStatus)
	}
	if p := set(projectA, manager); p.ManagerIssueID == nil || *p.ManagerIssueID != managerIssueID {
		t.Fatalf("restoring a manager must reuse the issue: %+v", p)
	}
	testutil.Call(t, testHandler.UpdateIssue, withURLParam(newRequest("PATCH", "/api/issues/"+managerIssueID,
		map[string]any{"status": "done"}), "id", managerIssueID)).Want(http.StatusConflict)
	testutil.Call(t, testHandler.DeleteIssue, withURLParam(newRequest("DELETE", "/api/issues/"+managerIssueID,
		nil), "id", managerIssueID)).Want(http.StatusConflict)
	issues := testutil.Decode[struct {
		Issues []IssueResponse `json:"issues"`
	}](t, testHandler.ListIssues, newRequest("GET", "/api/issues?project_id="+projectA, nil), http.StatusOK)
	if got := issues.Issues; len(got) != 1 || got[0].ID != issue {
		t.Fatalf("project list should include only the work issue: %+v", got)
	}
	if latest, old := getMemory(projectA, ""), getMemory(projectA, "?revision=1"); latest.Body != v2.Body || old.Body != v1.Body || old.Revision != v1.Revision {
		t.Fatalf("read back latest=%+v, old=%+v", latest, old)
	}

	var actualAssignee string
	dbfx.QueryRow(t, `SELECT assignee_id FROM issue WHERE id = $1`, issue).Scan(&actualAssignee)
	if actualAssignee != worker {
		t.Fatalf("manager update rewrote issue assignee: %s", actualAssignee)
	}
	testutil.Call(t, testHandler.DeleteProject, projectManagerRequest("DELETE", projectA, "", nil)).Want(http.StatusNoContent)
	testutil.Call(t, testHandler.GetProjectManagerMemory, projectManagerRequest("GET", projectA, memory, nil)).Want(http.StatusNotFound)
	var remaining int
	dbfx.QueryRow(t, `SELECT count(*) FROM project_manager_memory_revision WHERE workspace_id = $1 AND project_id = $2`, testWorkspaceID, projectA).Scan(&remaining)
	if remaining != 0 {
		t.Fatalf("project deletion left %d manager memory revisions", remaining)
	}
	if b := getMemory(projectB, ""); b.Body != "Independent goal." {
		t.Fatalf("other project's memory changed: %+v", b)
	}
}

func TestProjectManagerConcurrentMemoryWriters(t *testing.T) {
	project := dbfx.Project(t, "Concurrent coordinator edits")
	t.Cleanup(func() {
		dbfx.Exec(t, `DELETE FROM project_manager_memory_revision WHERE workspace_id = $1 AND project_id = $2`, testWorkspaceID, project)
	})
	start := make(chan struct{})
	results := make(chan int, 2)
	for _, body := range []string{"Writer one", "Writer two"} {
		go func() {
			r := projectManagerRequest("PUT", project, "/manager/memory", map[string]any{"expected_revision": 0, "body": body})
			<-start
			w := httptest.NewRecorder()
			testHandler.PutProjectManagerMemory(w, r)
			results <- w.Code
		}()
	}
	close(start)
	first, second := <-results, <-results
	if !((first == http.StatusOK && second == http.StatusConflict) || (second == http.StatusOK && first == http.StatusConflict)) {
		t.Fatalf("expected one commit and one conflict, got %d and %d", first, second)
	}
	var revisions int
	dbfx.QueryRow(t, `SELECT count(*) FROM project_manager_memory_revision WHERE workspace_id = $1 AND project_id = $2`, testWorkspaceID, project).Scan(&revisions)
	if revisions != 1 {
		t.Fatalf("expected one revision, got %d", revisions)
	}
}

func TestProjectManagerPermissionsAndValidation(t *testing.T) {
	project := dbfx.Project(t, "Coordinator permissions")
	member := createProjectPermissionTestMember(t, "member")
	private := dbfx.Agent(t, "Private coordinator", testRuntimeID, testutil.Cols{"owner_id": member})
	archived := dbfx.Agent(t, "Archived coordinator", testRuntimeID, testutil.Cols{"archived_at": testutil.Raw("now()")})
	foreignWS := dbfx.Insert(t, "workspace", testutil.Cols{"name": "Coordinator tenant", "slug": "coordinator-tenant"})
	foreignAgent := dbfx.Agent(t, "Foreign coordinator", "", testutil.Cols{"workspace_id": foreignWS})
	foreignProject := dbfx.Project(t, "Foreign project", testutil.Cols{"workspace_id": foreignWS})
	const memory = "/manager/memory"
	put := func(id string, revision any, body any) *http.Request {
		return projectManagerRequest("PUT", id, memory, map[string]any{"expected_revision": revision, "body": body})
	}
	set := func(id string, agent any) *http.Request {
		return projectManagerRequest("PUT", id, "/manager", map[string]any{"manager_agent_id": agent})
	}
	for _, candidate := range []string{private, archived, foreignAgent, "not-a-uuid"} {
		testutil.Call(t, testHandler.SetProjectManager, set(project, candidate)).Want(http.StatusBadRequest)
	}
	testutil.Call(t, testHandler.SetProjectManager, set(foreignProject, nil)).Want(http.StatusNotFound)
	testutil.Call(t, testHandler.PutProjectManagerMemory, put(foreignProject, 0, "no")).Want(http.StatusNotFound)
	testutil.Call(t, testHandler.GetProjectManagerMemory, projectManagerRequest("GET", foreignProject, memory, nil)).Want(http.StatusNotFound)
	testutil.Call(t, testHandler.SetProjectManager, projectManagerRequest("PUT", project, "/manager", map[string]any{})).Want(http.StatusBadRequest)
	testutil.Call(t, testHandler.GetProjectManagerMemory, projectManagerRequest("GET", project, memory+"?revision=1", nil)).Want(http.StatusNotFound)
	testutil.Call(t, testHandler.PutProjectManagerMemory, put(project, nil, "no")).Want(http.StatusBadRequest)
	testutil.Call(t, testHandler.PutProjectManagerMemory, put(project, 0, strings.Repeat("é", 32769))).Want(http.StatusBadRequest)

	for _, tc := range []struct {
		h http.HandlerFunc
		r *http.Request
	}{
		{testHandler.SetProjectManager, set(project, nil)},
		{testHandler.PutProjectManagerMemory, put(project, 0, "no")},
		{testHandler.GetProjectManagerMemory, projectManagerRequest("GET", project, memory, nil)},
	} {
		// The authenticated base user can be an admin while the task request
		// still has only agent authority.
		taskRequest := tc.r.Clone(tc.r.Context())
		taskRequest.Header.Set("X-Actor-Source", "task_token")
		taskRequest.Header.Set("X-Agent-ID", private)
		testutil.Call(t, tc.h, taskRequest).Want(http.StatusForbidden)
		tc.r.Header.Set("X-User-ID", member)
		testutil.Call(t, tc.h, tc.r).Want(http.StatusForbidden)
	}
}
