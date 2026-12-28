package handler

import (
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestCacheObservationCascadeDeletion(t *testing.T) {
	for _, path := range []string{"DeleteIssue", "DeleteSystemAgentByID", "DeleteSystemAgentsByRuntime", "DeleteAgentRuntime"} {
		t.Run(path, func(t *testing.T) {
			q := testHandler.Queries
			workspace := testWorkspaceID
			foreignWorkspace := dbfx.Workspace(t, "Foreign cache "+path, "foreign-cache-"+path)
			foreign := testutil.New(testPool, foreignWorkspace, testUserID)
			targetRuntime := dbfx.Runtime(t, "target cache "+path)
			keepRuntime := dbfx.Runtime(t, "keep cache "+path)
			targetIssue := dbfx.Issue(t, "target cache "+path)
			keepIssue := dbfx.Issue(t, "keep cache "+path)
			foreignIssue := foreign.Issue(t, "foreign cache")
			foreignRuntime := foreign.Runtime(t, "foreign cache")
			foreignAgent := foreign.Agent(t, "foreign cache", foreignRuntime)
			keepAgent := dbfx.Agent(t, "keep cache "+path, keepRuntime)
			targetAgent := keepAgent
			if path == "DeleteSystemAgentByID" || path == "DeleteSystemAgentsByRuntime" {
				targetAgent = dbfx.Agent(t, "builder cache "+path, targetRuntime, testutil.Cols{
					"kind": "system", "system_key": "agent_builder:cache-" + path,
				})
			}
			seed := func(f *testutil.Fixture, agent, issue, runtime string) string {
				id := f.Task(t, agent, testutil.Cols{
					"issue_id": issue, "runtime_id": runtime, "status": "completed", "completed_at": time.Now(),
				})
				f.InsertNoID(t, "task_cache_observation", testutil.Cols{
					"task_id": id, "workspace_id": f.WorkspaceID, "agent_id": agent, "runtime_id": runtime,
					"provider": "codex", "model": "m", "role": "other", "is_compacted": false, "is_fresh_session": false,
					"missing_reason": "transcript_unavailable", "measurement_version": 1, "observed_at": time.Now(), "source": "history",
				}, "task_id=$1", id)
				return id
			}
			targetTask := seed(dbfx, targetAgent, targetIssue, targetRuntime)
			keepTask := seed(dbfx, keepAgent, keepIssue, keepRuntime)
			foreignTask := seed(foreign, foreignAgent, foreignIssue, foreignRuntime)
			check := func(id string, want bool) {
				t.Helper()
				var taskExists, observationExists bool
				err := testPool.QueryRow(t.Context(), `SELECT EXISTS(SELECT 1 FROM agent_task_queue WHERE id=$1),
					EXISTS(SELECT 1 FROM task_cache_observation WHERE task_id=$1)`, id).Scan(&taskExists, &observationExists)
				if err != nil || taskExists != want || observationExists != want {
					t.Fatalf("task %s exists=%v observation exists=%v want=%v err=%v", id, taskExists, observationExists, want, err)
				}
			}
			var err error
			switch path {
			case "DeleteIssue":
				if err := q.DeleteIssue(t.Context(), db.DeleteIssueParams{ID: parseUUID(targetIssue), WorkspaceID: parseUUID(foreignWorkspace)}); err != nil {
					t.Fatal(err)
				}
				check(targetTask, true)
				err = q.DeleteIssue(t.Context(), db.DeleteIssueParams{ID: parseUUID(targetIssue), WorkspaceID: parseUUID(workspace)})
			case "DeleteSystemAgentByID":
				// The builder-only guard also protects ordinary agents' observations.
				if err := q.DeleteSystemAgentByID(t.Context(), parseUUID(keepAgent)); err != nil {
					t.Fatal(err)
				}
				check(keepTask, true)
				err = q.DeleteSystemAgentByID(t.Context(), parseUUID(targetAgent))
			case "DeleteSystemAgentsByRuntime":
				// A user agent's task on the same runtime must survive system-agent cleanup.
				sameRuntimeTask := seed(dbfx, keepAgent, keepIssue, targetRuntime)
				err = q.DeleteSystemAgentsByRuntime(t.Context(), parseUUID(targetRuntime))
				check(sameRuntimeTask, true)
			case "DeleteAgentRuntime":
				// Runtime teardown can detach terminal tasks before deleting the
				// runtime. The observation retains its original runtime attribution.
				detachedTask := seed(dbfx, keepAgent, keepIssue, targetRuntime)
				dbfx.Exec(t, "UPDATE agent_task_queue SET runtime_id=NULL WHERE id=$1", detachedTask)
				err = q.DeleteAgentRuntime(t.Context(), parseUUID(targetRuntime))
				check(detachedTask, true)
			}
			if err != nil {
				t.Fatal(err)
			}
			check(targetTask, false)
			check(keepTask, true)
			check(foreignTask, true)
		})
	}
}
