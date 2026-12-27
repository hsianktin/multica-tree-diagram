package handler

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestGetTaskContextReflectsEditsWithoutChangingProjectScope(t *testing.T) {
	projectA := dbfx.Project(t, "Target project", testutil.Cols{"description": "target before"})
	projectB := dbfx.Project(t, "Other project", testutil.Cols{"description": "other brief"})
	agentA := createHandlerTestAgent(t, "Context refresh fixtures", []byte("[]"))
	runtime := handlerTestRuntimeID(t)
	// Allocate the manager issue before fixtures that do not advance the workspace counter.
	cleanupManagerRuntime(t, projectA)
	testutil.Call(t, testHandler.SetProjectManager, projectManagerRequest("PUT", projectA, "/manager", map[string]any{"manager_agent_id": agentA})).Want(http.StatusOK)
	issueA := dbfx.Issue(t, "Target task", testutil.Cols{"project_id": projectA})
	issueB := dbfx.Issue(t, "Unrelated task", testutil.Cols{"project_id": projectB})
	unscoped := dbfx.Issue(t, "No project", nil)
	task := func(issue string) string {
		return dbfx.Task(t, agentA, testutil.Cols{"status": "running", "issue_id": issue, "runtime_id": runtime})
	}
	a, b, c := task(issueA), task(issueB), task(unscoped)
	manager := task(projectManagerIssueID(t, projectA))
	request := func(id, project, workspace string) *http.Request {
		path := "/api/daemon/tasks/" + id + "/context?project_id=" + url.QueryEscape(project)
		return withURLParam(newDaemonTokenRequest(http.MethodGet, path, nil, workspace, "context-refresh"), "taskId", id)
	}
	modeA := "development"
	want := func(id, project, policy, source, brief string) {
		t.Helper()
		var snapshot protocol.TaskContextSnapshot
		testutil.Call(t, testHandler.GetTaskContext, request(id, project, testWorkspaceID)).Want(http.StatusOK).JSON(&snapshot)
		expected := protocol.TaskContextSnapshot{WorkspaceID: testWorkspaceID, WorkspacePolicy: policy, ProjectID: source, ProjectBrief: brief}
		if source == projectA {
			expected.ProjectMode = modeA
		} else if source != "" {
			expected.ProjectMode = "development"
		}
		if snapshot != expected {
			t.Errorf("snapshot for task %s: got %+v, want %+v", id, snapshot, expected)
		}
	}
	want(a, projectA, "", projectA, "target before")
	want(b, projectB, "", projectB, "other brief")
	want(manager, projectA, "", projectA, "")

	modeA = "research"
	dbfx.Exec(t, "UPDATE project SET mode = $1 WHERE id = $2", modeA, projectA)
	want(a, projectA, "", projectA, "target before")
	want(manager, projectA, "", projectA, "")

	// Use the existing authoring endpoints, while the same task IDs remain running.
	projectPatch := newRequest(http.MethodPatch, "/api/projects/"+projectA, map[string]any{"description": "target after"})
	testutil.Call(t, testHandler.UpdateProject, withURLParam(projectPatch, "id", projectA)).Want(http.StatusOK)
	wsPatch := newRequest(http.MethodPatch, "/api/workspaces/"+testWorkspaceID, map[string]any{"context": "workspace after"})
	testutil.Call(t, testHandler.UpdateWorkspace, withURLParam(wsPatch, "id", testWorkspaceID)).Want(http.StatusOK)
	t.Cleanup(func() { dbfx.Exec(t, `UPDATE workspace SET context = NULL WHERE id = $1`, testWorkspaceID) })

	want(a, projectA, "workspace after", projectA, "target after")
	want(manager, projectA, "", projectA, "")
	want(b, projectB, "workspace after", projectB, "other brief")
	want(b, projectA, "workspace after", "", "")
	want(c, projectA, "workspace after", "", "")

	foreignWS, foreignProject := foreignWorkspaceWithProject(t, "context-refresh-foreign", "RFH")
	testutil.Call(t, testHandler.GetTaskContext, request(a, projectA, foreignWS)).Want(http.StatusNotFound)
	dbfx.Exec(t, `UPDATE issue SET project_id = $1 WHERE id = $2`, foreignProject, issueA)
	want(a, foreignProject, "workspace after", "", "") // corrupt soft reference
	want(a, projectA, "workspace after", "", "")       // detach from launch project

	dbfx.Exec(t, `UPDATE issue SET project_id = $1 WHERE id = $2`, projectB, issueA)
	want(a, projectA, "workspace after", "", "") // changed task project cannot retarget the live environment
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed' WHERE id = $1`, a)
	testutil.Call(t, testHandler.GetTaskContext, request(a, projectA, testWorkspaceID)).Want(http.StatusConflict)
}
