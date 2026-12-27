package handler

import (
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// The reminder schedule and the choice of nodes are covered in
// internal/proptree/idle_test.go.
func TestIdleNodeSweepRemindsMainConversation(t *testing.T) {
	f := newConversationFixture(t, "research")
	// The fixture's run keeps the first node busy.
	busy := dbfx.Insert(t, "proposition_nodes", testutil.Cols{"workspace_id": testWorkspaceID, "project_id": f.project, "relation_type": "ROOT", "title": "Busy node", "status": "running", "issue_id": f.work})
	gate := dbfx.Insert(t, "logic_gates", testutil.Cols{"workspace_id": testWorkspaceID, "project_id": f.project, "parent_node_id": busy, "gate_type": "AND"})
	empty := dbfx.Insert(t, "proposition_nodes", testutil.Cols{"workspace_id": testWorkspaceID, "project_id": f.project, "relation_type": "SUBSET", "parent_node_id": busy, "gate_id": gate, "title": "Empty node", "status": "running"})
	dbfx.Insert(t, "proposition_nodes", testutil.Cols{"workspace_id": testWorkspaceID, "project_id": f.project, "relation_type": "ROOT", "title": "Idle root", "status": "running"})

	h := *testHandler
	h.Compute = NewComputeStore()
	start := time.Now()
	at := func(d time.Duration) { h.Compute.now = func() time.Time { return start.Add(d) } }
	reminders := func() int {
		return dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id = $1 AND research_wake_key LIKE 'idle-nodes:%'`, f.main)
	}
	sweep := func(step string, want int) {
		t.Helper()
		h.SweepIdleResearchNodes(t.Context())
		if got := reminders(); got != want {
			t.Fatalf("%s: %d reminders, want %d", step, got, want)
		}
	}

	at(time.Minute)
	sweep("within the grace period", 0)
	at(time.Hour)
	dbfx.Exec(t, `UPDATE project SET status = 'paused' WHERE id = $1`, f.project)
	sweep("paused project", 0)
	dbfx.Exec(t, `UPDATE project SET status = 'in_progress' WHERE id = $1`, f.project)
	sweep("idle for an hour", 1)
	if got := queuedRuns(t, f.main, f.manager); got != 1 {
		t.Fatalf("manager runs = %d, want 1", got)
	}
	var body string
	dbfx.QueryRow(t, `SELECT content FROM comment WHERE issue_id = $1 AND research_wake_key LIKE 'idle-nodes:%'`, f.main).Scan(&body)
	if !strings.Contains(body, "[Empty node](mention://node/"+empty+"), idle for 1 h: no open issue") || strings.Contains(body, "Busy node") || strings.Contains(body, "Idle root") {
		t.Fatalf("reminder: %s", body)
	}

	at(30 * time.Hour)
	sweep("manager turn still queued", 1)
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE issue_id = $1`, f.main)
	at(time.Hour)
	sweep("reported within two hours", 1)
	at(30 * time.Hour)
	sweep("still idle a day later", 2)

	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE issue_id = $1`, f.main)
	dbfx.Exec(t, `UPDATE proposition_nodes SET status = 'proved' WHERE id = $1`, empty)
	at(100 * time.Hour)
	sweep("node concluded", 2)
}
