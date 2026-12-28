package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func modeUpdateRequest(project, mode string, options map[string]any) *http.Request {
	body := map[string]any{"mode": mode}
	for key, value := range options {
		body[key] = value
	}
	return withURLParam(newRequest("PUT", "/api/projects/"+project, body), "id", project)
}

func modeFixture(t *testing.T) string {
	t.Helper()
	project := dbfx.Project(t, "Mode mapping", testutil.Cols{"mode": "development"})
	dbfx.Cleanup(t, "DELETE FROM logic_gates WHERE project_id=$1", project)
	dbfx.Cleanup(t, "DELETE FROM proposition_nodes WHERE project_id=$1", project)
	dbfx.Cleanup(t, "DELETE FROM proposition_node_reference WHERE project_id=$1", project)
	dbfx.Cleanup(t, "DELETE FROM issue WHERE project_id=$1", project)
	return project
}

func TestProjectModeMapping(t *testing.T) {
	project := modeFixture(t)
	parent := dbfx.Issue(t, "Parent", testutil.Cols{"project_id": project})
	peer := dbfx.Issue(t, "Peer", testutil.Cols{"project_id": project})
	child := dbfx.Issue(t, "Child", testutil.Cols{"project_id": project, "parent_issue_id": parent})
	closed := dbfx.Issue(t, "Closed", testutil.Cols{"project_id": project, "status": "done"})
	manager := dbfx.Issue(t, "Manager", testutil.Cols{"project_id": project})
	dbfx.Exec(t, "UPDATE project SET manager_issue_id=$1 WHERE id=$2", manager, project)
	outside := dbfx.Issue(t, "External parent")
	externalChild := dbfx.Issue(t, "External child", testutil.Cols{"project_id": project, "parent_issue_id": outside})
	dbfx.Exec(t, "UPDATE issue SET metadata=jsonb_build_object('depends_on',$1::text) WHERE id=$2", peer+" "+outside, parent)
	dbfx.Exec(t, "UPDATE issue SET metadata=jsonb_build_object('td.depends_on',$1::text) WHERE id=$2", parent, peer)

	var preview ProjectResponse
	testutil.Call(t, testHandler.PreviewProjectMode, modeUpdateRequest(project, "research", nil)).Want(200).JSON(&preview)
	if preview.ModeMapping == nil || dbfx.Count(t, "SELECT count(*) FROM proposition_nodes WHERE project_id=$1", project) != 0 {
		t.Fatal("preview should return mapping without creating rows")
	}
	expectedSkips := map[string]string{manager: "manager issue", externalChild: "parent outside project", closed: "closed issue"}
	var cycle, outsideDependency bool
	for _, entry := range *preview.ModeMapping {
		if entry.Action == "skip" && expectedSkips[entry.Issue] == entry.Reason {
			delete(expectedSkips, entry.Issue)
		}
		if entry.Action == "skip_dependency" && entry.Reason == "cycle" {
			cycle = true
		}
		if entry.Action == "skip_dependency" && entry.Target == outside {
			outsideDependency = true
		}
	}
	if len(expectedSkips) != 0 || !cycle || !outsideDependency {
		t.Fatalf("missing skip evidence: %v cycle=%v external=%v", expectedSkips, cycle, outsideDependency)
	}
	var mode string
	dbfx.QueryRow(t, "SELECT mode FROM project WHERE id=$1", project).Scan(&mode)
	if mode != "development" {
		t.Fatalf("preview changed mode: %s", mode)
	}
	testutil.Call(t, testHandler.UpdateProject, modeUpdateRequest(project, "research", nil)).Want(200)
	recovery, err := testHandler.Queries.ListResearchRecoveryProjects(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range recovery {
		if p.ID.String() == project {
			t.Fatal("new mapping immediately entered recovery sweep")
		}
	}
	if got := dbfx.Count(t, "SELECT count(*) FROM proposition_nodes WHERE project_id=$1", project); got != 3 {
		t.Fatalf("expected root plus two mapped nodes, got %d", got)
	}
	var parentNode, childNode string
	dbfx.QueryRow(t, "SELECT node_id FROM research_issue_binding WHERE issue_id=$1", parent).Scan(&parentNode)
	dbfx.QueryRow(t, "SELECT node_id FROM research_issue_binding WHERE issue_id=$1", child).Scan(&childNode)
	if parentNode != childNode {
		t.Fatal("child did not inherit parent node")
	}
	if got := dbfx.Count(t, "SELECT count(*) FROM proposition_node_reference WHERE project_id=$1", project); got != 1 {
		t.Fatalf("expected one acyclic dependency, got %d", got)
	}
	dbfx.Exec(t, "UPDATE proposition_nodes SET title='Renamed', status='proved', summary='Existing conclusion' WHERE id=$1", parentNode)
	testutil.Call(t, testHandler.UpdateProject, modeUpdateRequest(project, "development", nil)).Want(200)
	testutil.Call(t, testHandler.UpdateProject, modeUpdateRequest(project, "research", map[string]any{"include_closed": true})).Want(200)
	var title, status, verdict, summary string
	dbfx.QueryRow(t, "SELECT title,status,summary FROM proposition_nodes WHERE issue_id=$1", parent).Scan(&title, &verdict, &summary)
	dbfx.QueryRow(t, "SELECT status FROM proposition_nodes WHERE issue_id=$1", closed).Scan(&status)
	if title != "Renamed" || status != "pending" || verdict != "proved" || summary != "Existing conclusion" {
		t.Fatalf("existing title or scientific verdict changed: %q %q %q %q", title, status, verdict, summary)
	}
	var converted ProjectResponse
	testutil.Call(t, testHandler.UpdateProject, modeUpdateRequest(project, "development", map[string]any{"create_missing_issues": true})).Want(200).JSON(&converted)
	var skippedRoot bool
	if converted.ModeMapping != nil {
		for _, entry := range *converted.ModeMapping {
			skippedRoot = skippedRoot || (entry.Action == "skip" && entry.Reason == "automatic default root")
		}
	}
	if !skippedRoot || dbfx.Count(t, "SELECT count(*) FROM proposition_nodes WHERE project_id=$1 AND is_default_root AND issue_id IS NOT NULL", project) != 0 {
		t.Fatal("automatic default root was not explicitly skipped")
	}
	var restoredParent *string
	dbfx.QueryRow(t, "SELECT parent_issue_id FROM issue WHERE id=$1", parent).Scan(&restoredParent)
	var retainedParent, retainedExternal string
	dbfx.QueryRow(t, "SELECT parent_issue_id FROM issue WHERE id=$1", child).Scan(&retainedParent)
	dbfx.QueryRow(t, "SELECT parent_issue_id FROM issue WHERE id=$1", externalChild).Scan(&retainedExternal)
	if retainedParent != parent || retainedExternal != outside {
		t.Fatal("mapping overwrote an existing parent")
	}
	if restoredParent != nil {
		t.Fatal("default root changed the top-level issue")
	}
	if got := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id IN (SELECT id FROM issue WHERE project_id=$1)", project); got != 0 {
		t.Fatalf("mapping enqueued %d tasks", got)
	}
}

func TestProjectModeConcurrent(t *testing.T) {
	project := modeFixture(t)
	dbfx.Issue(t, "One issue", testutil.Cols{"project_id": project})
	var wg sync.WaitGroup
	codes := make(chan int, 2)
	for range 2 {
		wg.Go(func() {
			w := httptest.NewRecorder()
			testHandler.UpdateProject(w, modeUpdateRequest(project, "research", nil))
			codes <- w.Code
		})
	}
	wg.Wait()
	close(codes)
	for code := range codes {
		if code != 200 {
			t.Fatalf("concurrent update status: %d", code)
		}
	}
	if got := dbfx.Count(t, "SELECT count(*) FROM proposition_nodes WHERE project_id=$1", project); got != 2 {
		t.Fatalf("concurrent updates created %d nodes", got)
	}
}

func TestProjectModeRollback(t *testing.T) {
	project := modeFixture(t)
	issue := dbfx.Issue(t, "Rejected node", testutil.Cols{"project_id": project})
	// Inject a project-scoped failure after the default root has been inserted.
	const constraint = "test_project_mode_reject_node"
	dbfx.Exec(t, "ALTER TABLE proposition_nodes ADD CONSTRAINT "+constraint+" CHECK (issue_id IS DISTINCT FROM '"+issue+"'::uuid)")
	dbfx.Cleanup(t, "ALTER TABLE proposition_nodes DROP CONSTRAINT IF EXISTS "+constraint)
	testutil.Call(t, testHandler.UpdateProject, modeUpdateRequest(project, "research", nil)).Want(400)
	var mode string
	dbfx.QueryRow(t, "SELECT mode FROM project WHERE id=$1", project).Scan(&mode)
	if mode != "development" || dbfx.Count(t, "SELECT count(*) FROM proposition_nodes WHERE project_id=$1", project) != 0 {
		t.Fatal("failed mapping left mode or nodes committed")
	}
}

func TestProjectModeLargePreview(t *testing.T) {
	project := modeFixture(t)
	dbfx.Exec(t, `WITH reserved AS (
		UPDATE workspace SET issue_counter=issue_counter+2000 WHERE id=$1 RETURNING issue_counter
	) INSERT INTO issue(workspace_id,project_id,title,status,priority,creator_type,creator_id,number)
	SELECT $1,$2,'Generated issue '||n,'todo','none','member',$3,reserved.issue_counter-2000+n
	FROM reserved CROSS JOIN generate_series(1,2000) n`, testWorkspaceID, project, testUserID)
	start := time.Now()
	var preview ProjectResponse
	testutil.Call(t, testHandler.PreviewProjectMode, modeUpdateRequest(project, "research", nil)).Want(200).JSON(&preview)
	elapsed := time.Since(start)
	if preview.ModeMapping == nil || len(*preview.ModeMapping) != 2001 {
		t.Fatalf("expected 2000 nodes and root, got %+v", preview.ModeMapping)
	}
	t.Logf("synthetic 2000 issue project: 2001 planned nodes, preview took %s", elapsed)
	if dbfx.Count(t, "SELECT count(*) FROM proposition_nodes WHERE project_id=$1", project) != 0 {
		t.Fatal("preview created nodes")
	}
}

func TestProjectModeImportedIdleDigest(t *testing.T) {
	project := modeFixture(t)
	manager := dbfx.Agent(t, "Mode manager", testRuntimeID)
	cleanupManagerRuntime(t, project)
	testutil.Call(t, testHandler.SetProjectManager, projectManagerRequest("PUT", project, "/manager", map[string]any{"manager_agent_id": manager})).Want(200)
	var work string
	for range 32 {
		work = dbfx.Issue(t, "Imported issue", testutil.Cols{"project_id": project, "status": "todo"})
	}
	testutil.Call(t, testHandler.UpdateProject, modeUpdateRequest(project, "research", nil)).Want(200)
	// Advance the database recovery cutoff and the sweep clock without sleeping.
	dbfx.Exec(t, "UPDATE project SET mode_changed_at=now()-interval '17 minutes' WHERE id=$1", project)
	dbfx.Exec(t, "UPDATE issue SET updated_at=now()-interval '18 minutes',last_activity_at=now()-interval '18 minutes' WHERE project_id=$1", project)
	dbfx.Exec(t, "UPDATE proposition_nodes SET updated_at=now()-interval '17 minutes',last_active_at=now()-interval '17 minutes' WHERE project_id=$1", project)
	h := *testHandler
	h.Compute = NewComputeStore()
	h.Compute.now = func() time.Time { return time.Now().Add(time.Hour) }
	stalls := func() int {
		return dbfx.Count(t, "SELECT count(*) FROM comment c JOIN project p ON p.manager_issue_id=c.issue_id WHERE p.id=$1 AND c.research_wake_key LIKE 'stalled:%'", project)
	}
	h.SweepResearchStalls(t.Context())
	if got := stalls(); got != 0 {
		t.Fatalf("imported stalls = %d", got)
	}
	h.SweepIdleResearchNodes(t.Context())
	h.SweepIdleResearchNodes(t.Context())
	var count int
	dbfx.QueryRow(t, "SELECT count(*) FROM comment c JOIN project p ON p.manager_issue_id=c.issue_id WHERE p.id=$1 AND c.research_wake_key LIKE 'idle-nodes:%'", project).Scan(&count)
	if count != 1 {
		t.Fatalf("idle digests = %d, want 1", count)
	}
	var body string
	dbfx.QueryRow(t, "SELECT content FROM comment c JOIN project p ON p.manager_issue_id=c.issue_id WHERE p.id=$1 AND c.research_wake_key LIKE 'idle-nodes:%'", project).Scan(&body)
	if strings.Count(body, "mention://node/") > 20 {
		t.Fatal("idle digest exceeds node limit")
	}
	dbfx.Exec(t, "UPDATE issue SET status='in_progress',updated_at=now() WHERE id=$1", work)
	dbfx.Task(t, manager, testutil.Cols{"issue_id": work, "runtime_id": testRuntimeID, "status": "completed"})
	h.SweepResearchStalls(t.Context())
	if got := stalls(); got != 1 {
		t.Fatalf("post-switch completed run stalls=%d, want 1", got)
	}
	dbfx.Issue(t, "New after switch", testutil.Cols{"project_id": project, "status": "todo"})
	h.SweepResearchStalls(t.Context())
	if got := stalls(); got != 2 {
		t.Fatalf("new post-switch issue stalls=%d, want 2", got)
	}
}

func TestProjectModeLargeConversionConcurrentEdits(t *testing.T) {
	project := modeFixture(t)
	issue := dbfx.Issue(t, "Concurrent work", testutil.Cols{"project_id": project, "status": "todo"})
	dbfx.Cleanup(t, "DELETE FROM comment WHERE issue_id=$1", issue)
	for range 399 {
		dbfx.Issue(t, "Mapped issue", testutil.Cols{"project_id": project, "status": "todo"})
	}
	start := time.Now()
	done := make(chan int, 1)
	go func() {
		w := httptest.NewRecorder()
		testHandler.UpdateProject(w, modeUpdateRequest(project, "research", nil))
		done <- w.Code
	}()
	// Wait for the conversion transaction to hold the issue row lock, or
	// fail if it completes before we can establish overlap.
	deadline := time.Now().Add(2 * time.Second)
	for {
		locked := dbfx.Count(t, "SELECT count(*) FROM pg_locks WHERE relation='issue'::regclass AND mode='RowShareLock' AND granted")
		if locked > 0 {
			break
		}
		select {
		case code := <-done:
			t.Fatalf("conversion ended before overlap: %d", code)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("conversion lock not observed")
		}
		time.Sleep(time.Millisecond)
	}
	edits := make(chan struct {
		kind    string
		code    int
		elapsed time.Duration
	}, 2)
	go func() {
		started := time.Now()
		w := httptest.NewRecorder()
		testHandler.CreateComment(w, withURLParam(newRequest("POST", "/api/issues/"+issue+"/comments", map[string]any{"content": "Concurrent comment"}), "id", issue))
		edits <- struct {
			kind    string
			code    int
			elapsed time.Duration
		}{"comment", w.Code, time.Since(started)}
	}()
	go func() {
		started := time.Now()
		w := httptest.NewRecorder()
		testHandler.UpdateIssue(w, withURLParam(newRequest("PUT", "/api/issues/"+issue, map[string]any{"status": "in_progress"}), "id", issue))
		edits <- struct {
			kind    string
			code    int
			elapsed time.Duration
		}{"status", w.Code, time.Since(started)}
	}()
	if code := <-done; code != 200 {
		t.Fatalf("conversion status %d", code)
	}
	t.Logf("400 issue conversion: %s", time.Since(start))
	for range 2 {
		edit := <-edits
		t.Logf("concurrent %s: %d in %s", edit.kind, edit.code, edit.elapsed)
		if edit.code != 200 && edit.code != 201 {
			t.Fatalf("edit failed: %+v", edit)
		}
		if edit.elapsed > 2*time.Second {
			t.Fatalf("edit blocked: %+v", edit)
		}
	}
	if got := dbfx.Count(t, "SELECT count(*) FROM proposition_nodes WHERE project_id=$1", project); got != 401 {
		t.Fatalf("nodes=%d", got)
	}
}
