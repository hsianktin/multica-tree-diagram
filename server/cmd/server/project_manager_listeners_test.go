package main

import (
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type projectManagerSubscriptions map[string]int

func (s projectManagerSubscriptions) Subscribe(eventType string, _ events.Handler) {
	s[eventType]++
}

// Run ends are routed by project mode (DEMO1-3493, W3): a run that ends
// without a delivery status still reaches the project or node manager.
func TestProjectManagerListenerSubscriptions(t *testing.T) {
	subs := projectManagerSubscriptions{}
	registerProjectManagerListeners(subs, nil)
	for _, event := range []string{protocol.EventIssueUpdated, protocol.EventAgentArchived, protocol.EventTaskCompleted, protocol.EventTaskFailed} {
		if got := subs[event]; got != 1 {
			t.Errorf("%s has %d project manager listeners, want 1", event, got)
		}
	}
}

func TestProjectManagerListenerRoutesRunEnds(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	runtime := f.Runtime(t, "Run-end listener runtime")
	manager := f.Agent(t, "Run-end coordinator", runtime)
	worker := f.Agent(t, "Run-end worker", runtime)
	project := f.Project(t, "Development run ends", testutil.Cols{"mode": "development"})
	coordination := f.Issue(t, "Coordination", testutil.Cols{
		"project_id": project, "assignee_type": "agent", "assignee_id": manager,
	})
	f.Exec(t, "UPDATE project SET manager_agent_id=$1, manager_assigned_by=$2, manager_issue_id=$3 WHERE id=$4",
		manager, testUserID, coordination, project)
	issue := f.Issue(t, "Answered in a comment", testutil.Cols{"project_id": project, "status": "in_progress"})
	retrying := f.Task(t, worker, testutil.Cols{"issue_id": issue, "runtime_id": runtime, "status": "failed", "started_at": testutil.Raw("now() - interval '1 minute'")})
	answered := f.Task(t, worker, testutil.Cols{"issue_id": issue, "runtime_id": runtime, "status": "completed", "started_at": testutil.Raw("now() - interval '1 minute'")})
	t.Cleanup(func() {
		f.Exec(t, "DELETE FROM agent_task_queue WHERE issue_id IN ($1,$2)", coordination, issue)
		f.Exec(t, "DELETE FROM comment WHERE issue_id=$1", coordination)
	})

	bus := events.New()
	registerProjectManagerListeners(bus, testAPIHandler)
	publish := func(eventType, taskID string, extra map[string]any) {
		payload := map[string]any{"task_id": taskID, "issue_id": issue, "agent_id": worker}
		for k, v := range extra {
			payload[k] = v
		}
		bus.Publish(events.Event{Type: eventType, WorkspaceID: testWorkspaceID, ActorType: "system", TaskID: taskID, Payload: payload})
	}
	publish(protocol.EventTaskFailed, retrying, map[string]any{"retry_pending": true})
	publish(protocol.EventTaskCompleted, answered, nil)
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		if f.Count(t, "SELECT count(*) FROM comment WHERE issue_id=$1 AND author_type='system'", coordination) == 1 {
			time.Sleep(200 * time.Millisecond)
			if f.Count(t, "SELECT count(*) FROM comment WHERE issue_id=$1 AND content LIKE $2", coordination, "%pm-run-failed%") != 0 {
				t.Fatal("a failure with a retry pending reached the manager")
			}
			if f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2 AND status='queued'", coordination, manager) != 1 {
				t.Fatal("run end did not queue a manager turn")
			}
			return
		}
	}
	t.Fatal("completed run did not reach the project manager")
}

func TestProjectManagerListenerDispatchesReview(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	runtime := f.Runtime(t, "Project manager listener runtime")
	manager := f.Agent(t, "Review coordinator", runtime)
	project := f.Project(t, "Development review", testutil.Cols{"mode": "development"})
	coordination := f.Issue(t, "Coordination", testutil.Cols{
		"project_id": project, "assignee_type": "agent", "assignee_id": manager,
	})
	f.Exec(t, "UPDATE project SET manager_agent_id=$1, manager_assigned_by=$2, manager_issue_id=$3 WHERE id=$4",
		manager, testUserID, coordination, project)
	issue := f.Issue(t, "Work ready for review", testutil.Cols{"project_id": project, "status": "in_review"})
	t.Cleanup(func() {
		f.Exec(t, "DELETE FROM agent_task_queue WHERE issue_id=$1", coordination)
		f.Exec(t, "DELETE FROM comment WHERE issue_id=$1", coordination)
	})

	bus := events.New()
	registerProjectManagerListeners(bus, testAPIHandler)
	bus.Publish(events.Event{
		Type: protocol.EventIssueUpdated, WorkspaceID: testWorkspaceID, ActorType: "member", ActorID: testUserID,
		Payload: map[string]any{
			"issue": handler.IssueResponse{
				ID: issue, WorkspaceID: testWorkspaceID, ProjectID: &project,
				Status: "in_review", StatusCategory: "in_review", Revision: 1,
			},
			"status_changed": true,
			"prev_status":    "in_progress",
		},
	})
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		if f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2 AND status='queued'", coordination, manager) == 1 {
			return
		}
	}
	t.Fatal("review event did not queue a manager turn on the coordination issue")
}
