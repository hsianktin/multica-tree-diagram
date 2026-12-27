package handler

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

// deliveryWatch counts platform-authored comments on a fixed set of issues.
// Every wake in this suite is recorded as one such comment on the woken
// recipient's issue (the project manager issue, a node issue or a parent
// issue), so the per-issue delta of one event names exactly who was woken.
type deliveryWatch struct {
	names map[string]string // issue id -> readable name
}

func newDeliveryWatch(t *testing.T, named map[string]string) *deliveryWatch {
	t.Helper()
	ids := make([]string, 0, len(named))
	for id := range named {
		ids = append(ids, id)
	}
	t.Cleanup(func() {
		for _, id := range ids {
			dbfx.Exec(t, `DELETE FROM comment WHERE issue_id = $1`, id)
			dbfx.Exec(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, id)
			dbfx.Exec(t, `DELETE FROM research_issue_review WHERE reviewer_issue_id = $1 OR worker_issue_id = $1`, id)
		}
	})
	return &deliveryWatch{names: named}
}

func (w *deliveryWatch) snapshot(t *testing.T) map[string]int {
	t.Helper()
	out := map[string]int{}
	for id := range w.names {
		out[id] = dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id = $1 AND author_type = 'system'`, id)
	}
	return out
}

// expect runs one event and asserts that exactly the issues in want received
// that many new deliveries, and every other watched issue received none.
func (w *deliveryWatch) expect(t *testing.T, event string, want map[string]int, run func()) {
	t.Helper()
	before := w.snapshot(t)
	run()
	after := w.snapshot(t)
	var diffs []string
	for id, name := range w.names {
		if got := after[id] - before[id]; got != want[id] {
			diffs = append(diffs, fmt.Sprintf("%s: got %d, want %d", name, got, want[id]))
		}
	}
	if len(diffs) > 0 {
		sort.Strings(diffs)
		t.Fatalf("%s woke the wrong recipients: %s", event, strings.Join(diffs, "; "))
	}
}

// lastSystemComment returns the newest platform comment on an issue.
func lastSystemComment(t *testing.T, issueID string) string {
	t.Helper()
	var content string
	dbfx.QueryRow(t, `SELECT content FROM comment WHERE issue_id = $1 AND author_type = 'system'
		ORDER BY created_at DESC, id DESC LIMIT 1`, issueID).Scan(&content)
	return content
}

// moveIssue drives one status change the way production does: the HTTP
// handler commits it and runs the generic parent hooks inline, then the
// project-manager listener routes the committed change.
func moveIssue(t *testing.T, issueID, status string) ProjectManagerWakeResult {
	t.Helper()
	var previous string
	dbfx.QueryRow(t, `SELECT status FROM issue WHERE id = $1`, issueID).Scan(&previous)
	updateChildStatus(t, issueID, status)
	row, err := testHandler.Queries.GetIssue(t.Context(), parseUUID(issueID))
	if err != nil {
		t.Fatal(err)
	}
	got, err := testHandler.NotifyManagerOfIssueDelivery(t.Context(), issueToResponse(row, "T"), previous, "member", testUserID)
	if err != nil {
		t.Fatalf("route %s -> %s: %v", previous, status, err)
	}
	return got
}

// endRun records a terminal run on an issue that started a minute ago and
// routes its end the way the task listeners and CompleteTask do.
func endRun(t *testing.T, agentID, issueID, outcome string) (string, ProjectManagerWakeResult) {
	t.Helper()
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"issue_id": issueID, "runtime_id": testRuntimeID, "status": outcome,
		"started_at": testutil.Raw("now() - interval '1 minute'"), "completed_at": testutil.Raw("now()"),
	})
	return taskID, finishRun(t, taskID, outcome)
}

func finishRun(t *testing.T, taskID, outcome string) ProjectManagerWakeResult {
	t.Helper()
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = $2, completed_at = now() WHERE id = $1`, taskID, outcome)
	task, err := testHandler.Queries.GetAgentTask(t.Context(), parseUUID(taskID))
	if err != nil {
		t.Fatal(err)
	}
	if err := testHandler.notifyResearchTaskCompletion(t.Context(), task); err != nil {
		t.Fatalf("silent-child path: %v", err)
	}
	got, err := testHandler.NotifyManagerOfRunEnd(t.Context(), taskID, outcome)
	if err != nil {
		t.Fatalf("run-end route: %v", err)
	}
	return got
}

// TestDeliveryRoutingDevelopment: in a flat project every delivery reaches the
// project manager directly, sub-issues included, and nobody else is woken.
func TestDeliveryRoutingDevelopment(t *testing.T) {
	project := dbfx.Project(t, "Flat routing")
	manager := dbfx.Agent(t, "Flat manager", testRuntimeID)
	coordinator := dbfx.Agent(t, "Parent coordinator", testRuntimeID)
	worker := dbfx.Agent(t, "Flat worker", testRuntimeID)
	cleanupManagerRuntime(t, project)
	testutil.Call(t, testHandler.SetProjectManager, projectManagerRequest("PUT", project, "/manager", map[string]any{"manager_agent_id": manager})).Want(http.StatusOK)
	pm := projectManagerIssueID(t, project)

	issue := func(title string, cols testutil.Cols) string {
		base := testutil.Cols{"project_id": project, "status": "in_progress", "assignee_type": "agent", "assignee_id": worker}
		for k, v := range cols {
			base[k] = v
		}
		return dbfx.Issue(t, title, base)
	}
	parent := issue("Parent", testutil.Cols{"assignee_id": coordinator})
	top := issue("Top-level delivery", nil)
	direct := issue("Completed without review", nil)
	sub := issue("Sub-issue delivery", testutil.Cols{"parent_issue_id": parent})
	blocked := issue("Blocked sub-issue", testutil.Cols{"parent_issue_id": parent})
	quiet := issue("Comment-only sub-issue", testutil.Cols{"parent_issue_id": parent})
	delivering := issue("Delivered during its run", testutil.Cols{"parent_issue_id": parent})
	watch := newDeliveryWatch(t, map[string]string{
		pm: "PM", parent: "parent", top: "top", direct: "direct", sub: "sub", blocked: "blocked", quiet: "quiet", delivering: "delivering",
	})
	toPM := map[string]int{pm: 1}
	none := map[string]int{}

	watch.expect(t, "top-level in_review", toPM, func() { moveIssue(t, top, "in_review") })
	reviewComment := lastSystemComment(t, pm)
	if !strings.Contains(reviewComment, "Issue ready for review") {
		t.Fatal("review delivery heading missing")
	}
	for _, field := range []string{"Parent goal:", "Issue goal/deliverable:", "Acceptance matrix:", "Current status:", "Responsible owner:", "Recent evidence:", "request_changes", "Reactivation"} {
		if !strings.Contains(reviewComment, field) {
			t.Fatalf("review decision packet missing %q", field)
		}
	}
	if got := countPendingTasksForAgent(t, pm, manager); got != 1 {
		t.Fatalf("manager turns queued = %d, want 1", got)
	}
	watch.expect(t, "sub-issue in_review", toPM, func() { moveIssue(t, sub, "in_review") })
	if !strings.Contains(lastSystemComment(t, pm), "sub-issue of") {
		t.Fatal("sub-issue delivery must name its parent")
	}
	if got := countPendingTasksForAgent(t, parent, coordinator); got != 0 {
		t.Fatalf("parent coordinator woke %d times for a flat delivery", got)
	}
	watch.expect(t, "human accepts reviewed sub-issue", none, func() { moveIssue(t, sub, "done") })
	watch.expect(t, "human accepts reviewed top-level issue", none, func() { moveIssue(t, top, "done") })
	watch.expect(t, "completed without review", toPM, func() { moveIssue(t, direct, "done") })
	watch.expect(t, "reopened from done", none, func() { moveIssue(t, direct, "in_review") })
	watch.expect(t, "blocked", toPM, func() { moveIssue(t, blocked, "blocked") })
	if !strings.Contains(lastSystemComment(t, pm), "Issue blocked") {
		t.Fatal("blocked delivery heading missing")
	}
	watch.expect(t, "failed run", toPM, func() {
		if _, got := endRun(t, worker, blocked, "failed"); got == ProjectManagerWakeSkipped {
			t.Fatal("failed run skipped")
		}
	})
	if !strings.Contains(lastSystemComment(t, pm), "Agent run failed") {
		t.Fatal("failed run heading missing")
	}
	watch.expect(t, "comment-only run", toPM, func() { endRun(t, worker, quiet, "completed") })
	if !strings.Contains(lastSystemComment(t, pm), "Agent run ended without a delivery") {
		t.Fatal("run-end heading missing")
	}
	watch.expect(t, "run that delivered through status", toPM, func() {
		taskID := dbfx.Task(t, worker, testutil.Cols{
			"issue_id": delivering, "runtime_id": testRuntimeID, "status": "running",
			"started_at": testutil.Raw("now() - interval '1 minute'"),
		})
		moveIssue(t, delivering, "in_review")
		if got := finishRun(t, taskID, "completed"); got != ProjectManagerWakeSkipped {
			t.Fatalf("run end repeated the status delivery: %s", got)
		}
	})
	watch.expect(t, "manager's own run", none, func() {
		if _, got := endRun(t, manager, quiet, "completed"); got != ProjectManagerWakeSkipped {
			t.Fatalf("manager woke itself: %s", got)
		}
	})
	watch.expect(t, "run on the manager issue", none, func() { endRun(t, worker, pm, "completed") })

	// Without a manager the flat router has no recipient, so the parent hooks
	// keep waking the coordinator.
	unmanaged := dbfx.Project(t, "Flat without manager")
	loneParent := dbfx.Issue(t, "Unmanaged parent", testutil.Cols{"project_id": unmanaged, "status": "in_progress", "assignee_type": "agent", "assignee_id": coordinator})
	loneSub := dbfx.Issue(t, "Unmanaged sub-issue", testutil.Cols{"project_id": unmanaged, "status": "in_progress", "parent_issue_id": loneParent})
	lone := newDeliveryWatch(t, map[string]string{loneParent: "parent", loneSub: "sub"})
	lone.expect(t, "unmanaged sub-issue in_review", map[string]int{loneParent: 1}, func() {
		if got := moveIssue(t, loneSub, "in_review"); got != ProjectManagerWakeSkipped {
			t.Fatalf("unmanaged project routed to a manager: %s", got)
		}
	})
}

// TestDeliveryRoutingDevelopmentBoundaries keeps the dedupe, custom-status
// and self-trigger guarantees of the flat router.
func TestDeliveryRoutingDevelopmentBoundaries(t *testing.T) {
	project := dbfx.Project(t, "Flat boundaries")
	manager := dbfx.Agent(t, "Boundary manager", testRuntimeID)
	cleanupManagerRuntime(t, project)
	testutil.Call(t, testHandler.SetProjectManager, projectManagerRequest("PUT", project, "/manager", map[string]any{"manager_agent_id": manager})).Want(http.StatusOK)
	pm := projectManagerIssueID(t, project)
	root := dbfx.Issue(t, "Root", testutil.Cols{"project_id": project, "status": "in_review", "revision": 2})
	check := func(id, previous, actorType, actorID string, want ProjectManagerWakeResult) {
		t.Helper()
		row, err := testHandler.Queries.GetIssue(t.Context(), parseUUID(id))
		if err != nil {
			t.Fatal(err)
		}
		got, err := testHandler.NotifyManagerOfIssueDelivery(t.Context(), issueToResponse(row, "T"), previous, actorType, actorID)
		if err != nil || got != want {
			t.Fatalf("%s from %s to %s: got %s, want %s (%v)", id, previous, row.Status, got, want, err)
		}
	}
	for _, status := range []string{"in_progress", "cancelled", "todo"} {
		dbfx.Exec(t, "UPDATE issue SET status=$1 WHERE id=$2", status, root)
		check(root, "in_review", "member", testUserID, ProjectManagerWakeSkipped)
	}
	dbfx.Exec(t, "UPDATE issue SET status='in_review' WHERE id=$1", root)
	check(root, "todo", "member", testUserID, ProjectManagerWakeQueued)
	check(root, "todo", "member", testUserID, ProjectManagerWakeDuplicate)
	check(root, "in_review", "member", testUserID, ProjectManagerWakeSkipped)
	if dbfx.Count(t, "SELECT count(*) FROM comment WHERE issue_id=$1 AND content LIKE $2", pm, fmt.Sprintf("%%<!-- pm-review:%s:2 -->", root)) != 1 {
		t.Fatal("review delivery must record its revision marker once")
	}

	customReview := createTestCustomStatus(t, "flat_acceptance", "in_review")
	custom := dbfx.Issue(t, "Custom review", testutil.Cols{"project_id": project, "status": customReview.Key})
	check(custom, "in_review", "member", testUserID, ProjectManagerWakeSkipped)
	check(custom, "in_progress", "member", testUserID, ProjectManagerWakeCoalesced)
	if got := countPendingTasksForAgent(t, pm, manager); got != 1 {
		t.Fatalf("deliveries queued %d manager turns, want 1", got)
	}
	dbfx.Exec(t, "UPDATE issue SET status='done', revision=3 WHERE id=$1", root)
	check(root, "in_progress", "agent", manager, ProjectManagerWakeSkipped)

	dbfx.Exec(t, "UPDATE project SET mode='research' WHERE id=$1", project)
	check(root, "in_progress", "member", testUserID, ProjectManagerWakeSkipped)
	dbfx.Exec(t, "UPDATE project SET mode='development' WHERE id=$1", project)
}

type researchRoutingScene struct {
	project, pm, manager           string
	rootIssue, rootManager         string
	nodeIssue, nodeManager, nodeID string
	worker                         string
	watch                          *deliveryWatch
	extra                          map[string]string
}

func newResearchRoutingScene(t *testing.T) *researchRoutingScene {
	t.Helper()
	s := &researchRoutingScene{}
	s.project = dbfx.Project(t, "Hierarchical routing", testutil.Cols{"mode": "research"})
	s.manager = dbfx.Agent(t, "Research PM", testRuntimeID)
	s.rootManager = dbfx.Agent(t, "Root manager", testRuntimeID)
	s.nodeManager = dbfx.Agent(t, "Node manager", testRuntimeID)
	s.worker = dbfx.Agent(t, "Node worker", testRuntimeID)
	cleanupManagerRuntime(t, s.project)
	testutil.Call(t, testHandler.SetProjectManager, projectManagerRequest("PUT", s.project, "/manager", map[string]any{"manager_agent_id": s.manager})).Want(http.StatusOK)
	s.pm = projectManagerIssueID(t, s.project)
	s.rootIssue = dbfx.Issue(t, "Root question", testutil.Cols{"project_id": s.project, "status": "in_progress", "assignee_type": "agent", "assignee_id": s.rootManager})
	root := dbfx.Insert(t, "proposition_nodes", testutil.Cols{"workspace_id": testWorkspaceID, "project_id": s.project, "relation_type": "ROOT", "title": "Root", "issue_id": s.rootIssue, "status": "running"})
	s.nodeIssue = dbfx.Issue(t, "Lemma node", testutil.Cols{"project_id": s.project, "status": "in_progress", "assignee_type": "agent", "assignee_id": s.nodeManager, "parent_issue_id": s.rootIssue})
	gate := dbfx.Insert(t, "logic_gates", testutil.Cols{"workspace_id": testWorkspaceID, "project_id": s.project, "parent_node_id": root, "gate_type": "AND"})
	s.nodeID = dbfx.Insert(t, "proposition_nodes", testutil.Cols{"workspace_id": testWorkspaceID, "project_id": s.project, "relation_type": "AND", "title": "Lemma", "issue_id": s.nodeIssue, "parent_node_id": root, "gate_id": gate, "status": "running"})
	s.extra = map[string]string{s.pm: "PM", s.rootIssue: "root node", s.nodeIssue: "node"}
	return s
}

// workItem adds a worker issue under the node issue (inherited binding).
func (s *researchRoutingScene) workItem(t *testing.T, title string) string {
	t.Helper()
	id := dbfx.Issue(t, title, testutil.Cols{"project_id": s.project, "status": "in_progress", "assignee_type": "agent", "assignee_id": s.worker, "parent_issue_id": s.nodeIssue})
	s.extra[id] = title
	return id
}

func (s *researchRoutingScene) start(t *testing.T) {
	s.watch = newDeliveryWatch(t, s.extra)
}

// TestDeliveryRoutingResearch: node-bound work reaches its node manager once;
// the project manager receives it only as a fallback that states the reason.
func TestDeliveryRoutingResearch(t *testing.T) {
	s := newResearchRoutingScene(t)
	review := s.workItem(t, "Reviewed work")
	blocked := s.workItem(t, "Blocked work")
	failing := s.workItem(t, "Failing work")
	delivering := s.workItem(t, "Delivered during its run")
	s.start(t)
	toNode := map[string]int{s.nodeIssue: 1}
	none := map[string]int{}

	watch := s.watch
	watch.expect(t, "sub-issue in_review", toNode, func() {
		if got := moveIssue(t, review, "in_review"); got != ProjectManagerWakeRecorded {
			t.Fatalf("delivery result %s", got)
		}
	})
	if c := lastSystemComment(t, s.nodeIssue); !strings.Contains(c, "is ready for review") || strings.Contains(c, "Delivered to the project manager") {
		t.Fatalf("node delivery content: %q", c)
	}
	watch.expect(t, "human accepts reviewed work", none, func() { moveIssue(t, review, "done") })
	watch.expect(t, "blocked", toNode, func() { moveIssue(t, blocked, "blocked") })
	if !strings.Contains(lastSystemComment(t, s.nodeIssue), "is blocked") {
		t.Fatal("blocked delivery content missing")
	}
	watch.expect(t, "failed run", toNode, func() { endRun(t, s.worker, failing, "failed") })
	if !strings.Contains(lastSystemComment(t, s.nodeIssue), "had an agent run fail") {
		t.Fatal("failed run content missing")
	}
	watch.expect(t, "comment-only run", toNode, func() { endRun(t, s.worker, failing, "completed") })
	watch.expect(t, "run that delivered through status", toNode, func() {
		taskID := dbfx.Task(t, s.worker, testutil.Cols{
			"issue_id": delivering, "runtime_id": testRuntimeID, "status": "running",
			"started_at": testutil.Raw("now() - interval '1 minute'"),
		})
		moveIssue(t, delivering, "in_review")
		if got := finishRun(t, taskID, "completed"); got != ProjectManagerWakeSkipped {
			t.Fatalf("run end repeated the status delivery: %s", got)
		}
	})
	watch.expect(t, "node manager's own completed turn", none, func() {
		if _, got := endRun(t, s.nodeManager, s.nodeIssue, "completed"); got != ProjectManagerWakeSkipped {
			t.Fatalf("node turn routed as a delivery: %s", got)
		}
	})
	watch.expect(t, "node manager's failed turn", map[string]int{s.rootIssue: 1}, func() {
		endRun(t, s.nodeManager, s.nodeIssue, "failed")
	})
	watch.expect(t, "run on the manager issue", none, func() { endRun(t, s.worker, s.pm, "completed") })
}

// TestDeliveryRoutingResearchFallbackReasons: when the node manager is
// ineligible, the delivery goes to the project manager and says why.
func TestDeliveryRoutingResearchFallbackReasons(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		break_       func(s *researchRoutingScene)
	}{
		{"node issue in backlog", "node issue in backlog", func(s *researchRoutingScene) {
			dbfx.Exec(t, "UPDATE issue SET status='backlog' WHERE id=$1", s.nodeIssue)
		}},
		{"node issue cancelled", "node issue in cancelled", func(s *researchRoutingScene) {
			dbfx.Exec(t, "UPDATE issue SET status='cancelled' WHERE id=$1", s.nodeIssue)
		}},
		{"node issue assigned to a member", "node issue is assigned to a member, not an agent", func(s *researchRoutingScene) {
			setIssueAssigneeDirect(t, s.nodeIssue, "member", testUserID)
		}},
		{"node issue unassigned", "node issue is unassigned", func(s *researchRoutingScene) {
			dbfx.Exec(t, "UPDATE issue SET assignee_type=NULL, assignee_id=NULL WHERE id=$1", s.nodeIssue)
		}},
		{"node manager archived", "node manager agent is archived", func(s *researchRoutingScene) {
			dbfx.Exec(t, "UPDATE agent SET archived_at=now() WHERE id=$1", s.nodeManager)
		}},
		{"node manager without runtime", "node manager agent has no runtime", func(s *researchRoutingScene) {
			dbfx.Exec(t, "UPDATE agent SET runtime_id=NULL WHERE id=$1", s.nodeManager)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newResearchRoutingScene(t)
			work := s.workItem(t, "Work under a broken node")
			quiet := s.workItem(t, "Quiet work under a broken node")
			s.start(t)
			tc.break_(s)
			want := "Delivered to the project manager because the node manager is ineligible: " + tc.reason + "."
			s.watch.expect(t, "status delivery", map[string]int{s.pm: 1}, func() { moveIssue(t, work, "in_review") })
			if c := lastSystemComment(t, s.pm); !strings.Contains(c, want) {
				t.Fatalf("fallback reason missing: %q", c)
			}
			s.watch.expect(t, "run-end delivery", map[string]int{s.pm: 1}, func() { endRun(t, s.worker, quiet, "completed") })
			if c := lastSystemComment(t, s.pm); !strings.Contains(c, want) {
				t.Fatalf("run-end fallback reason missing: %q", c)
			}
		})
	}
}

func TestDeliveryRoutingResearchDirectUnlinkedParent(t *testing.T) {
	s := newResearchRoutingScene(t)
	dbfx.Exec(t, "UPDATE proposition_nodes SET issue_id=NULL WHERE project_id=$1 AND issue_id=$2", s.project, s.rootIssue)
	s.start(t)

	s.watch.expect(t, "linked child blocked under an unlinked parent", map[string]int{s.pm: 1}, func() {
		moveIssue(t, s.nodeIssue, "blocked")
	})
	comment := lastSystemComment(t, s.pm)
	if !strings.Contains(comment, s.nodeID) || !strings.Contains(comment, "the parent node has no eligible linked issue") {
		t.Fatalf("fallback should identify the child in the notice and the parent in the reason: %q", comment)
	}
}

// TestDeliveryRoutingResearchVerdictFallback: a non-root verdict is handed to
// the parent node's manager, or to the project manager with the reason.
func TestDeliveryRoutingResearchVerdictFallback(t *testing.T) {
	scope := func(s *researchRoutingScene) propositionScope {
		return propositionScope{workspaceID: parseUUID(testWorkspaceID), projectID: parseUUID(s.project), userID: testUserID}
	}
	verdict := func(t *testing.T, s *researchRoutingScene, r *http.Request) {
		t.Helper()
		notice := db.NodeMessage{
			ID: dbid.NewV7(), NodeID: parseUUID(s.nodeID), WorkspaceID: parseUUID(testWorkspaceID), ProjectID: parseUUID(s.project),
			Content: "Child branch proved.", CreatedAt: pgtype.Timestamptz{Time: time.Now(), Valid: true},
		}
		testHandler.applyPropositionEvaluation(r, scope(s), propositionEvaluation{IdleParents: []db.NodeMessage{notice}})
	}
	member := func() *http.Request { return newRequest("POST", "/api/projects/tree/conclude", nil) }

	t.Run("parent node manager resumed", func(t *testing.T) {
		s := newResearchRoutingScene(t)
		s.start(t)
		s.watch.expect(t, "verdict", map[string]int{}, func() { verdict(t, s, member()) })
		if got := countPendingTasksForAgent(t, s.nodeIssue, s.nodeManager); got != 1 {
			t.Fatalf("parent node manager runs queued = %d, want 1", got)
		}
	})
	for _, tc := range []struct {
		name, reason string
		setup        func(s *researchRoutingScene) *http.Request
	}{
		{"parent node issue assigned to a member", "parent node issue is assigned to a member, not an agent", func(s *researchRoutingScene) *http.Request {
			setIssueAssigneeDirect(t, s.nodeIssue, "member", testUserID)
			return member()
		}},
		{"parent node manager without runtime", "parent node manager agent has no runtime", func(s *researchRoutingScene) *http.Request {
			dbfx.Exec(t, "UPDATE agent SET runtime_id=NULL WHERE id=$1", s.nodeManager)
			return member()
		}},
		{"parent node manager archived", "parent node manager agent is archived", func(s *researchRoutingScene) *http.Request {
			dbfx.Exec(t, "UPDATE agent SET archived_at=now() WHERE id=$1", s.nodeManager)
			return member()
		}},
		{"author without a live task", "the verdict's author cannot launch the parent run", func(s *researchRoutingScene) *http.Request {
			stale := dbfx.Task(t, s.worker, testutil.Cols{"issue_id": s.nodeIssue, "runtime_id": testRuntimeID, "status": "completed"})
			return managerAgentRequest(member(), s.worker, stale)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newResearchRoutingScene(t)
			s.start(t)
			r := tc.setup(s)
			s.watch.expect(t, "verdict", map[string]int{s.pm: 1}, func() { verdict(t, s, r) })
			if c := lastSystemComment(t, s.pm); !strings.Contains(c, "could not be resumed: "+tc.reason) {
				t.Fatalf("verdict fallback reason missing: %q", c)
			}
			if got := countPendingTasksForAgent(t, s.nodeIssue, s.nodeManager); got != 0 {
				t.Fatalf("ineligible parent node manager was queued %d times", got)
			}
		})
	}
}

func TestResearchReviewHandoffStaysLocal(t *testing.T) {
	for _, sameAgent := range []bool{false, true} {
		t.Run(fmt.Sprintf("same-agent=%t", sameAgent), func(t *testing.T) {
			s := newResearchRoutingScene(t)
			if sameAgent {
				setIssueAssigneeDirect(t, s.nodeIssue, "agent", s.manager)
				s.nodeManager = s.manager
			}
			work := s.workItem(t, "Independent review")
			if sameAgent {
				setIssueAssigneeDirect(t, work, "agent", s.manager)
				s.worker = s.manager
			}
			s.start(t)
			s.watch.expect(t, "worker delivery", map[string]int{s.nodeIssue: 1}, func() {
				updateChildStatus(t, work, "in_review")
				row, err := testHandler.Queries.GetIssue(t.Context(), parseUUID(work))
				if err != nil {
					t.Fatal(err)
				}
				if _, err := testHandler.NotifyManagerOfIssueDelivery(t.Context(), issueToResponse(row, "T"), "in_progress", "agent", s.worker); err != nil {
					t.Fatal(err)
				}
			})
			var notice, firstTask string
			dbfx.QueryRow(t, "SELECT comment_id FROM decision_notice WHERE issue_id=$1 AND recipient_issue_id=$2", work, s.nodeIssue).Scan(&notice)
			dbfx.QueryRow(t, "SELECT id FROM agent_task_queue WHERE issue_id=$1 AND trigger_comment_id=$2", s.nodeIssue, notice).Scan(&firstTask)
			dbfx.Exec(t, "UPDATE agent_task_queue SET status='running', started_at=now() WHERE id=$1", firstTask)
			comment := dbfx.Comment(t, s.nodeIssue, "Accepted review. Author approval is required.", testutil.Cols{
				"author_type": "agent", "author_id": s.nodeManager, "parent_id": notice,
			})
			handoff := dbfx.Task(t, s.manager, testutil.Cols{
				"issue_id": s.nodeIssue, "runtime_id": testRuntimeID, "status": "queued",
				"trigger_comment_id": comment,
			})
			s.watch.expect(t, "reviewer hands off", nil, func() {
				finishRun(t, firstTask, "completed")
			})
			dbfx.Comment(t, s.nodeIssue, "Local review accepted.", testutil.Cols{
				"author_type": "agent", "author_id": s.manager, "parent_id": notice, "source_task_id": handoff,
			})
			s.watch.expect(t, "final ordinary review stays local", nil, func() {
				finishRun(t, handoff, "completed")
			})
			if got := countPendingTasksForAgent(t, s.pm, s.manager); got != 0 {
				t.Fatalf("Main runs: got %d, want 0", got)
			}
			s.watch.expect(t, "replayed terminal callback", nil, func() {
				finishRun(t, handoff, "completed")
				finishRun(t, firstTask, "completed")
			})
			s.watch.expect(t, "acceptance and ordinary node run", nil, func() {
				moveIssue(t, work, "done")
				ordinary := dbfx.Task(t, s.nodeManager, testutil.Cols{
					"issue_id": s.nodeIssue, "runtime_id": testRuntimeID, "status": "completed",
				})
				if got, err := testHandler.NotifyManagerOfRunEnd(t.Context(), ordinary, "completed"); err != nil || got != ProjectManagerWakeSkipped {
					t.Fatalf("ordinary node turn: %s, %v", got, err)
				}
			})
		})
	}
	t.Run("automatic review without handoff", func(t *testing.T) {
		s := newResearchRoutingScene(t)
		work := s.workItem(t, "Review")
		s.start(t)
		moveIssue(t, work, "in_review")
		var task string
		dbfx.QueryRow(t, "SELECT id FROM agent_task_queue WHERE issue_id=$1", s.nodeIssue).Scan(&task)
		s.watch.expect(t, "completed automatic review stays local", nil, func() {
			finishRun(t, task, "completed")
		})
	})
}

func TestRootResearchReviewStatusAndRunEndCoalesce(t *testing.T) {
	for _, statusFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("status-first=%t", statusFirst), func(t *testing.T) {
			s := newResearchRoutingScene(t)
			work := dbfx.Issue(t, "Root review work", testutil.Cols{
				"project_id": s.project, "parent_issue_id": s.rootIssue, "status": "in_progress",
				"assignee_type": "agent", "assignee_id": s.worker,
			})
			s.start(t)
			moveIssue(t, work, "in_review")
			var task string
			dbfx.QueryRow(t, "SELECT id FROM agent_task_queue WHERE issue_id=$1", s.rootIssue).Scan(&task)
			dbfx.Exec(t, "UPDATE agent_task_queue SET status='running', started_at=now() - interval '1 minute' WHERE id=$1", task)
			s.watch.expect(t, "root status and terminal callback", map[string]int{s.pm: 1}, func() {
				if statusFirst {
					moveIssue(t, s.rootIssue, "in_review")
					finishRun(t, task, "completed")
				} else {
					updateChildStatus(t, s.rootIssue, "in_review")
					row, err := testHandler.Queries.GetIssue(t.Context(), parseUUID(s.rootIssue))
					if err != nil {
						t.Fatal(err)
					}
					finishRun(t, task, "completed")
					if _, err := testHandler.NotifyManagerOfIssueDelivery(t.Context(), issueToResponse(row, "T"), "in_progress", "member", testUserID); err != nil {
						t.Fatal(err)
					}
				}
			})
			if got := countPendingTasksForAgent(t, s.pm, s.manager); got != 1 {
				t.Fatalf("Main runs: got %d, want 1", got)
			}
		})
	}
}

func TestResearchExplicitEscalationRoutesToParent(t *testing.T) {
	s := newResearchRoutingScene(t)
	work := s.workItem(t, "Review needing human action")
	s.start(t)
	moveIssue(t, work, "in_review")
	var notice, task string
	dbfx.QueryRow(t, "SELECT id FROM decision_notice WHERE issue_id=$1 AND recipient_issue_id=$2", work, s.nodeIssue).Scan(&notice)
	dbfx.QueryRow(t, "SELECT id FROM agent_task_queue WHERE issue_id=$1", s.nodeIssue).Scan(&task)
	dbfx.Exec(t, "UPDATE decision_notice SET decision='escalate', next_action='Confirm manuscript', human_reason='Author signature required', decided_at=now() WHERE id=$1", notice)
	s.watch.expect(t, "explicit escalation goes to immediate reviewer", map[string]int{s.rootIssue: 1}, func() {
		finishRun(t, task, "completed")
	})
	if body := lastSystemComment(t, s.rootIssue); !strings.Contains(body, "Author signature required") {
		t.Fatalf("upper reviewer missing human action: %s", body)
	}
	s.watch.expect(t, "escalation replay", nil, func() { finishRun(t, task, "completed") })
}

func TestResearchReviewWithoutReviewerRecordsRecovery(t *testing.T) {
	s := newResearchRoutingScene(t)
	s.start(t)
	dbfx.Exec(t, "UPDATE project SET manager_agent_id=NULL, manager_assigned_by=NULL WHERE id=$1", s.project)
	s.watch.expect(t, "no upper reviewer", map[string]int{s.rootIssue: 1}, func() {
		moveIssue(t, s.rootIssue, "in_review")
	})
	if body := lastSystemComment(t, s.rootIssue); !strings.Contains(body, "Review delivery blocked: no eligible upper reviewer") {
		t.Fatalf("missing recovery notice: %s", body)
	}
}

func TestResearchInternalNodeDoneStaysLocal(t *testing.T) {
	s := newResearchRoutingScene(t)
	s.start(t)
	s.watch.expect(t, "ordinary node completion", nil, func() { moveIssue(t, s.nodeIssue, "done") })
}

func TestResearchReviewPendingReceiptCanRecover(t *testing.T) {
	s := newResearchRoutingScene(t)
	s.start(t)
	active := dbfx.Task(t, s.manager, testutil.Cols{
		"issue_id": s.pm, "runtime_id": testRuntimeID, "status": "running",
		"started_at": testutil.Raw("now() - interval '1 minute'"),
	})
	s.watch.expect(t, "busy reviewer records pending receipt and source recovery", map[string]int{s.pm: 1, s.rootIssue: 1}, func() {
		moveIssue(t, s.rootIssue, "in_review")
	})
	if body := lastSystemComment(t, s.rootIssue); !strings.Contains(body, "No receiving run is confirmed yet") {
		t.Fatalf("source issue does not explain pending receipt: %s", body)
	}
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1", active)
	if err := testHandler.TaskService.SweepResearchReviews(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := countPendingTasksForAgent(t, s.pm, s.manager); got != 1 {
		t.Fatalf("recovered Main runs: got %d, want 1", got)
	}
	s.watch.expect(t, "second reconciliation", nil, func() {
		if err := testHandler.TaskService.SweepResearchReviews(t.Context()); err != nil {
			t.Fatal(err)
		}
	})
}

func TestResearchExplicitReviewActorAlreadyInReviewerSession(t *testing.T) {
	s := newResearchRoutingScene(t)
	work := s.workItem(t, "Review requiring a recorded recipient")
	s.start(t)
	active := dbfx.Task(t, s.nodeManager, testutil.Cols{
		"issue_id": s.nodeIssue, "runtime_id": testRuntimeID, "status": "running",
		"started_at": testutil.Raw("now() - interval '1 minute'"),
	})
	s.watch.expect(t, "reviewer requests explicit review", map[string]int{s.nodeIssue: 1}, func() {
		updateChildStatus(t, work, "in_review")
		row, err := testHandler.Queries.GetIssue(t.Context(), parseUUID(work))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := testHandler.NotifyManagerOfIssueDelivery(t.Context(), issueToResponse(row, "T"), "in_progress", "agent", s.nodeManager); err != nil {
			t.Fatal(err)
		}
	})
	if got := dbfx.Count(t, "SELECT count(*) FROM decision_notice n JOIN agent_task_queue a ON n.comment_id=ANY(a.coalesced_comment_ids) WHERE n.issue_id=$1 AND a.id=$2", work, active); got != 1 {
		t.Fatalf("recorded inputs on current reviewer task: got %d, want 1", got)
	}
	if got := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", s.nodeIssue); got != 1 {
		t.Fatalf("reviewer task count: got %d, want 1", got)
	}
}
