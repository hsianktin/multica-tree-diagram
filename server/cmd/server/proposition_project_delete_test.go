package main

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestPropositionProjectDeletionPreservesRunScope(t *testing.T) {
	for _, status := range []string{"queued", "deferred", "dispatched", "running", "completed", "orphaned"} {
		t.Run(status, func(t *testing.T) {
			f := testutil.New(testPool, testWorkspaceID, testUserID)
			project := f.Project(t, "Deletion scope review", testutil.Cols{"mode": "research"})
			cleanupPropositionProject(t, project)
			runtimeID := f.Runtime(t, "Deletion scope runtime")
			agent := f.Agent(t, "Deletion scope agent", runtimeID)
			issue := f.Issue(t, "Surviving backing issue", testutil.Cols{"project_id": project, "assignee_id": agent, "assignee_type": "agent"})
			call := func(method, path, body string, want int, out any) {
				t.Helper()
				propositionRequest(t, method, "/api/"+path, testWorkspaceID, body, want, out)
			}
			type claimedTask struct {
				ID             string `json:"id"`
				NodeID         string `json:"node_id"`
				PriorSessionID string `json:"prior_session_id"`
				PriorWorkDir   string `json:"prior_work_dir"`
			}
			claim := func() *claimedTask {
				t.Helper()
				var response struct{ Task *claimedTask }
				call("POST", "daemon/runtimes/"+runtimeID+"/tasks/claim", "{}", http.StatusOK, &response)
				return response.Task
			}
			const issueSession, issueWorkDir = "ordinary-issue-session", "/ordinary-issue"
			if status == "completed" {
				f.Task(t, agent, testutil.Cols{
					"issue_id": issue, "runtime_id": runtimeID, "status": "completed",
					"session_id": issueSession, "work_dir": issueWorkDir,
				})
			}

			projectPath, issuePath := "projects/"+project, "issues/"+issue
			var node propositionNodeWrite
			call("POST", projectPath+"/nodes", fmt.Sprintf(`{"title":"Scoped","issue_id":%q}`, issue), http.StatusCreated, &node)
			nodeID := node.Node.ID.String()
			var launch struct {
				ID string `json:"task_id"`
			}
			call("POST", projectPath+"/nodes/"+nodeID+"/runs", "{}", http.StatusCreated, &launch)
			t.Cleanup(func() { f.Exec(t, "DELETE FROM agent_task_queue WHERE issue_id = $1", issue) })

			taskPath := "daemon/tasks/" + launch.ID
			switch status {
			case "deferred":
				// Make a deferred task due so claim would promote it if deletion missed it.
				f.Exec(t, "UPDATE agent_task_queue SET status = 'deferred', fire_at = now() WHERE id = $1", launch.ID)
			case "orphaned":
				// Replay the previous deletion behavior with a still-queued task.
				f.Exec(t, "DELETE FROM proposition_node_runs WHERE task_id = $1", launch.ID)
			case "dispatched", "running", "completed":
				if task := claim(); task == nil || task.ID != launch.ID || task.NodeID != nodeID {
					t.Fatalf("claim before deletion = %+v, want node task %s for %s", task, launch.ID, nodeID)
				}
				if status != "dispatched" {
					call("POST", taskPath+"/start", `{"proposition_opening_input":true}`, http.StatusOK, nil)
				}
				if status == "completed" {
					call("POST", taskPath+"/complete", `{"session_id":"completed-node-only-session","work_dir":"/node-only"}`, http.StatusOK, nil)
				}
			}

			call("DELETE", projectPath, "", http.StatusNoContent, nil)
			call("GET", issuePath, "", http.StatusOK, nil)
			assertPropositionStorageEmpty(t, "project_id", project)

			if task := claim(); task != nil {
				t.Fatalf("claim after project deletion = %+v, want no node task", task)
			}
			wantStatus := "cancelled"
			if status == "completed" {
				wantStatus = "completed"
			}
			if got := f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE id = $1 AND status = $2", launch.ID, wantStatus); got != 1 {
				t.Fatalf("expected node run %s to be %s after project deletion", launch.ID, wantStatus)
			}
			if status == "dispatched" {
				call("POST", taskPath+"/start", `{"proposition_opening_input":true}`, http.StatusBadRequest, nil)
			}
			call("POST", issuePath+"/rerun", fmt.Sprintf(`{"task_id":%q}`, launch.ID), http.StatusConflict, nil)

			if status == "completed" {
				call("POST", issuePath+"/comments", fmt.Sprintf(`{"content":"[@Deletion scope agent](mention://agent/%s) Continue the ordinary issue."}`, agent), http.StatusCreated, nil)
				task := claim()
				if task == nil || task.ID == launch.ID || task.NodeID != "" ||
					task.PriorSessionID != issueSession || task.PriorWorkDir != issueWorkDir {
					t.Fatalf("ordinary claim = %+v, want ordinary session %q and workdir %q", task, issueSession, issueWorkDir)
				}
			}
		})
	}
}
