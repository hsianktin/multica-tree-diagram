package handler

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestResearchCallbackShadowUsesConsumableChildWake(t *testing.T) {
	s := newComputeCallbackScene(t)
	project := dbfx.Project(t, "Research callback shadow", testutil.Cols{"mode": "research", "manager_issue_id": s.parentIssueID})
	dbfx.Exec(t, "UPDATE issue SET project_id=$1 WHERE id IN ($2,$3)", project, s.parentIssueID, s.childIssueID)
	dbfx.Exec(t, "UPDATE agent_task_queue SET session_id='manager-thread' WHERE id=$1", s.coordinatorTaskID)
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='running', started_at=now() WHERE id=$1", s.submitTaskID)

	q := testHandler.Queries
	targets, err := q.ListResearchCallbackTargets(t.Context(), db.ListResearchCallbackTargetsParams{
		WorkspaceID: parseUUID(testWorkspaceID), ProjectID: parseUUID(project), ManagerIssueID: parseUUID(s.parentIssueID),
	})
	if err != nil || len(targets) != 1 || targets[0].ID != parseUUID(s.parentIssueID) {
		t.Fatalf("manager targets %+v, err %v", targets, err)
	}
	read := func() db.ListResearchCallbackRunsRow {
		t.Helper()
		rows, err := q.ListResearchCallbackRuns(t.Context(), db.ListResearchCallbackRunsParams{
			WorkspaceID: parseUUID(testWorkspaceID), ProjectID: parseUUID(project),
			TargetIds: []pgtype.UUID{parseUUID(s.parentIssueID)}, Since: pgtype.Timestamptz{Time: time.Now().Add(-time.Hour), Valid: true},
		})
		if err != nil || len(rows) != 1 || rows[0].RunID != parseUUID(s.submitTaskID) {
			t.Fatalf("child runs %+v, err %v", rows, err)
		}
		return rows[0]
	}
	if row := read(); !row.StartedAt.Valid || row.CompletedAt.Valid || row.AvailableAt.Valid {
		t.Fatalf("running work has terminal or delivery evidence %+v", row)
	}
	h := *testHandler
	h.Compute = NewComputeStore()
	completeResearchFixture(t, &h, s.submitTaskID)
	completeResearchFixture(t, &h, s.submitTaskID)
	if row := read(); !row.CompletedAt.Valid || !row.AvailableAt.Valid || row.AvailableAt.Time.Before(row.CompletedAt.Time) {
		t.Fatalf("completion and callback delivery evidence missing or out of order %+v", row)
	}

	// Simulate a recipient change. An unconsumable original wake cannot
	// become a positive label for the new assignee's own session.
	setIssueAssigneeDirect(t, s.parentIssueID, "agent", s.workerID)
	if row := read(); row.AvailableAt.Valid {
		t.Fatalf("wake for a different agent counted as delivery %+v", row)
	}
}
