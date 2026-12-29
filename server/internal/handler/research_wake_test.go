package handler

import (
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func completeResearchFixture(t *testing.T, h *Handler, id string) {
	t.Helper()
	testutil.Call(t, h.CompleteTask, testutil.WithURLParams(
		newRequest(http.MethodPost, "/api/daemon/tasks/"+id+"/complete", map[string]any{"output": "Result ready."}),
		"taskId", id,
	)).Want(http.StatusOK)
}

func TestResearchSilentChildCompletion(t *testing.T) {
	for _, jobStatus := range []string{"", "queued", "starting", "running"} {
		t.Run("job="+jobStatus, func(t *testing.T) {
			s := newComputeCallbackScene(t)
			h := *testHandler
			h.Compute = NewComputeStore()
			if jobStatus != "" {
				grandchild := dbfx.Issue(t, "Unbound compute owner", testutil.Cols{"parent_issue_id": s.childIssueID})
				h.Compute.apply(computeReport{WorkspaceID: testWorkspaceID, DaemonID: "compute", Jobs: []ComputeJob{
					computeJobFixture("descendant-job", grandchild, jobStatus),
				}})
			}
			dbfx.Exec(t, "UPDATE agent_task_queue SET status='running', started_at=now() WHERE id=$1", s.submitTaskID)
			completeResearchFixture(t, &h, s.submitTaskID)
			completeResearchFixture(t, &h, s.submitTaskID)
			want := 1
			if jobStatus != "" {
				want = 0
			}
			if got := dbfx.Count(t, "SELECT count(*) FROM comment WHERE issue_id=$1 AND research_wake_key LIKE 'child:%'", s.parentIssueID); got != want {
				t.Fatalf("silent child notices = %d, want %d", got, want)
			}
			if got := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2 AND status='queued'", s.parentIssueID, s.coordinatorID); got != want {
				t.Fatalf("parent wake tasks = %d, want %d", got, want)
			}
		})
	}
}

func TestResearchComputeCallbackHandsOffAfterReassignment(t *testing.T) {
	s := newComputeCallbackScene(t)
	dbfx.Agent(t, ComputeSupervisorAgentName, s.runtimeID)
	next := dbfx.Agent(t, "New owner", s.runtimeID)

	var response computeCallbackResponse
	testutil.Call(t, testHandler.PostComputeCallback, computeCallbackReq(s.submitTaskID, map[string]any{
		"daemon_id": "daemon-compute-cc", "content": "Computation succeeded.", "wake_agent": true,
	})).Want(http.StatusCreated).JSON(&response)
	var callbackRun string
	dbfx.QueryRow(t, "SELECT id::text FROM agent_task_queue WHERE trigger_comment_id=$1 AND agent_id=$2", response.CommentID, s.workerID).Scan(&callbackRun)
	if n := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2", s.childIssueID, next); n != 0 {
		t.Fatalf("new owner woke before the submitter finished: %d", n)
	}
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='running', started_at=now() WHERE id=$1", callbackRun)
	setIssueAssigneeDirect(t, s.childIssueID, "agent", next)
	completeResearchFixture(t, testHandler, callbackRun)
	completeResearchFixture(t, testHandler, callbackRun)
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue t JOIN comment c ON c.id=t.trigger_comment_id
		WHERE t.issue_id=$1 AND t.agent_id=$2 AND t.status='queued' AND c.research_wake_key=$3`, s.childIssueID, next, "compute:"+response.CommentID); n != 1 {
		t.Fatalf("current owner received %d handoffs, want 1", n)
	}
}

func TestResearchComputeCallbackNotifiesMemberAssignee(t *testing.T) {
	s := newComputeCallbackScene(t)
	dbfx.Agent(t, ComputeSupervisorAgentName, s.runtimeID)
	project := dbfx.Project(t, "Member-owned research", testutil.Cols{"mode": "research"})
	dbfx.Exec(t, "UPDATE issue SET project_id=$1 WHERE id IN ($2,$3)", project, s.parentIssueID, s.childIssueID)

	var response computeCallbackResponse
	testutil.Call(t, testHandler.PostComputeCallback, computeCallbackReq(s.submitTaskID, map[string]any{
		"daemon_id": "daemon-compute-cc", "content": "Computation succeeded.", "wake_agent": true,
	})).Want(http.StatusCreated).JSON(&response)
	var callbackRun string
	dbfx.QueryRow(t, "SELECT id::text FROM agent_task_queue WHERE trigger_comment_id=$1 AND agent_id=$2", response.CommentID, s.workerID).Scan(&callbackRun)
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='running', started_at=now() WHERE id=$1", callbackRun)
	setIssueAssigneeDirect(t, s.childIssueID, "member", testUserID)
	completeResearchFixture(t, testHandler, callbackRun)
	completeResearchFixture(t, testHandler, callbackRun)

	if got := dbfx.Count(t, `SELECT count(*) FROM inbox_item n JOIN comment c ON c.id::text=n.details->>'comment_id'
		WHERE n.issue_id=$1 AND n.recipient_id=$2 AND c.research_wake_key=$3`, s.childIssueID, testUserID, "compute:"+response.CommentID); got != 1 {
		t.Fatalf("member handoffs = %d, want 1", got)
	}
}

func TestResearchStallReasons(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	old := now.Add(-time.Hour).Format(time.RFC3339)
	fresh := now.Add(-time.Second).Format(time.RFC3339)
	root := parseUUID("019b76da-a800-7000-8000-000000000001")
	child := parseUUID("019b76da-a800-7000-8000-000000000002")
	for _, tc := range []struct {
		name, status, want string
		runs               int64
		member             db.ListResearchSubtreeWorkRow
		job                ComputeJob
		underChild         bool
	}{
		{name: "never started", status: "todo", want: "never_started"},
		{name: "idle", status: "in_progress", runs: 1, want: "idle_without_handoff"},
		{name: "heartbeat", status: "in_progress", job: ComputeJob{Status: "running", HeartbeatAt: &old}, want: "compute_heartbeat_stale"},
		{name: "callback", status: "in_progress", job: ComputeJob{Status: "succeeded", CompletedAt: &old}, want: "compute_callback_missed"},
		{name: "recent callback grace", status: "todo", job: ComputeJob{Status: "succeeded", CompletedAt: &fresh}},
		{name: "child running", status: "in_progress", job: ComputeJob{Status: "running", HeartbeatAt: &old}, underChild: true},
		{name: "child starting", status: "in_progress", job: ComputeJob{Status: "starting"}, underChild: true},
		{name: "own live", status: "todo", job: ComputeJob{Status: "running", HeartbeatAt: &fresh}},
		{name: "child active task", status: "in_progress", underChild: true, member: db.ListResearchSubtreeWorkRow{ActiveTask: true}},
		{name: "status changed after compute", status: "todo", runs: 1, job: ComputeJob{Status: "failed", CompletedAt: &old}, member: db.ListResearchSubtreeWorkRow{StatusChangedAt: pgtype.Timestamptz{Time: now, Valid: true}}},
		{name: "run after compute", status: "todo", runs: 1, job: ComputeJob{Status: "cancelled", CompletedAt: &old}, member: db.ListResearchSubtreeWorkRow{LastRunAt: pgtype.Timestamptz{Time: now, Valid: true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			activity := researchActivity{ListResearchActivityRow: db.ListResearchActivityRow{
				IssueID: root, LastActivityAt: pgtype.Timestamptz{Time: now.Add(-time.Hour), Valid: true}, RunCount: tc.runs,
			}}
			owner := root
			if tc.underChild {
				owner = child
			}
			tc.member.IssueID = owner
			if got, _ := researchStall(now, activity, tc.status, []db.ListResearchSubtreeWorkRow{tc.member}, researchJobsByIssue{owner.String(): {tc.job}}); got != tc.want {
				t.Fatalf("reason = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestResearchTreeStallSweepNotifiesManagerOnce(t *testing.T) {
	project := dbfx.Project(t, "Stall sweep", testutil.Cols{"mode": "research"})
	manager := dbfx.Agent(t, "Stall project manager", testRuntimeID)
	cleanupManagerRuntime(t, project)
	testutil.Call(t, testHandler.SetProjectManager, projectManagerRequest("PUT", project, "/manager", map[string]any{"manager_agent_id": manager})).Want(http.StatusOK)
	parent := dbfx.Issue(t, "Unstarted", testutil.Cols{"project_id": project, "status": "todo"})
	dbfx.Insert(t, "proposition_nodes", testutil.Cols{"workspace_id": testWorkspaceID, "project_id": project, "relation_type": "ROOT", "title": "Unstarted", "issue_id": parent})
	child := dbfx.Issue(t, "Compute owner outside tree binding", testutil.Cols{"parent_issue_id": parent})
	dbfx.Exec(t, "UPDATE issue SET updated_at=now()-interval '2 hours', last_activity_at=now()-interval '2 hours' WHERE id=$1", parent)

	h := *testHandler
	h.Compute = NewComputeStore()
	readParent := func() researchActivity {
		t.Helper()
		var tree propositionTreeResponse
		testutil.Call(t, h.GetPropositionTree, withURLParam(newRequest("GET", "/api/projects/"+project+"/tree", nil), "id", project)).Want(200).JSON(&tree)
		for _, a := range tree.IssueActivity {
			if a.IssueID.String() == parent {
				return a
			}
		}
		t.Fatal("missing parent activity")
		return researchActivity{}
	}
	report := computeReport{WorkspaceID: testWorkspaceID, DaemonID: "subtree-work", Jobs: []ComputeJob{computeJobFixture("child", child, "queued")}}
	h.Compute.apply(report)
	if a := readParent(); a.Stalled {
		t.Fatalf("parent stalled while the compute job in its subtree was queued: %+v", a)
	}
	report.Jobs = nil
	h.Compute.apply(report)
	if a := readParent(); !a.Stalled || a.StalledReason != "never_started" {
		t.Fatalf("quiet parent reason = %q, want never_started", a.StalledReason)
	}
	count := func() int {
		return dbfx.Count(t, `SELECT count(*) FROM comment c JOIN project p ON p.manager_issue_id=c.issue_id
			WHERE p.id=$1 AND c.research_wake_key LIKE 'stalled:%'`, project)
	}
	if count() != 0 {
		t.Fatal("GET tree sent a wake")
	}
	h.SweepResearchStalls(t.Context())
	h.SweepResearchStalls(t.Context())
	if got := count(); got != 1 {
		t.Fatalf("manager notices = %d, want 1", got)
	}
	if got := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue t JOIN project p ON p.manager_issue_id=t.issue_id
		WHERE p.id=$1 AND t.agent_id=$2 AND t.status='queued'`, project, manager); got != 1 {
		t.Fatalf("manager queued turns = %d, want 1", got)
	}

	dbfx.Exec(t, "UPDATE issue SET status='in_progress' WHERE id=$1", parent)
	dbfx.Task(t, manager, testutil.Cols{"issue_id": parent, "runtime_id": testRuntimeID, "status": "completed"})
	later := time.Now().Add(2 * time.Hour)
	h.Compute.now = func() time.Time { return later }
	if a := readParent(); a.StalledReason != "idle_without_handoff" {
		t.Fatalf("completed run without status handoff produced %q", a.StalledReason)
	}
	jobTime := later.Add(-time.Hour).Format(time.RFC3339Nano)
	job := computeJobFixture("owner-job", parent, "running")
	job.HeartbeatAt = &jobTime
	report.Jobs = []ComputeJob{job}
	h.Compute.apply(report)
	if a := readParent(); a.StalledReason != "compute_heartbeat_stale" {
		t.Fatalf("expired compute heartbeat produced %q", a.StalledReason)
	}
	job.Status = "failed"
	job.CompletedAt = &jobTime
	report.Jobs = []ComputeJob{job}
	h.Compute.apply(report)
	if a := readParent(); a.StalledReason != "compute_callback_missed" {
		t.Fatalf("terminal compute without follow-up produced %q", a.StalledReason)
	}
}
