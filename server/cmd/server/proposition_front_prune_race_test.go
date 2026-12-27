package main

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/daemon"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// A daemon heartbeat that arrives while gate evaluation is pruning its node.
// Gate evaluation locks the project, concludes and prunes nodes, then cancels
// the pruned nodes' runs; the heartbeat's storage query must take the same
// node-then-task order. With the task locked first, the two transactions
// deadlocked and PostgreSQL rolled back the prune.
//
// The prune below runs the gate evaluation's own queries in its order, in a
// transaction the test holds open until the real daemon callback is waiting
// on it. Then it cancels the run and commits. The prune must commit, the run
// must end cancelled, and the callback must leave the pruned node, its run's
// heartbeat and the tree totals as the prune left them. PostgreSQL may pick
// either side as the deadlock victim, and the callback's side only logs, so
// the database's deadlock counter must not move either.
func TestPropositionFrontProgressRacingPrune(t *testing.T) {
	testPropositionFrontCallbackRacingPrune(t, "SetPropositionNodeRunProgress", func(r *frontReplay, task string) error {
		return r.daemon.ReportProgress(r.ctx, task, "racing", 2, 3)
	})
}

func TestPropositionFrontTranscriptRacingPrune(t *testing.T) {
	testPropositionFrontCallbackRacingPrune(t, "TouchPropositionNodeRunActivity", func(r *frontReplay, task string) error {
		return r.daemon.ReportTaskMessages(r.ctx, task, []daemon.TaskMessageData{{Seq: 1, Type: "text", Content: "racing"}})
	})
}

func testPropositionFrontCallbackRacingPrune(t *testing.T, query string, callback func(r *frontReplay, task string) error) {
	r := newFrontReplay(t, "Front callback racing prune "+query)
	r.branchFor("X", "root", "OR", r.backingIssue("Front loser"))
	r.branchFor("Y", "root", "OR", r.backingIssue("Front winner"))
	x := r.start("X")
	r.start("Y")
	r.progress(x, 1, 3)
	r.expectFront("X and Y running", []string{"X", "Y"}, []string{}, 1, 5)
	runBefore, _ := r.runActivity(x)
	// Past the per-run heartbeat throttle, so the transcript reaches storage.
	time.Sleep(2100 * time.Millisecond)

	deadlocksBefore := databaseDeadlocks(t)

	ctx, cancel := context.WithTimeout(r.ctx, 10*time.Second)
	defer cancel()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	q := db.New(tx)
	wsID, _ := util.ParseUUID(testWorkspaceID)
	projectID, _ := util.ParseUUID(r.project)
	id := func(name string) pgtype.UUID {
		u, _ := util.ParseUUID(r.ids[name])
		return u
	}
	if _, err := q.LockProjectForTreeWrite(ctx, db.LockProjectForTreeWriteParams{WorkspaceID: wsID, ID: projectID}); err != nil {
		t.Fatal(err)
	}
	// Y proved, which proves the OR root and prunes X.
	conclude := func(name, status string) db.PropositionNode {
		t.Helper()
		row, err := q.ConcludePropositionNode(ctx, db.ConcludePropositionNodeParams{
			WorkspaceID: wsID, ProjectID: projectID, ID: id(name), Status: status,
		})
		if err != nil {
			t.Fatalf("conclude %s %s: %v", name, status, err)
		}
		return row
	}
	conclude("Y", "proved")
	conclude("root", "proved")
	pruned := conclude("X", "pruned")
	var prunePID int32
	if err := tx.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&prunePID); err != nil {
		t.Fatal(err)
	}

	callbackErr := make(chan error, 1)
	go func() { callbackErr <- callback(r, x) }()
	// Wait until the callback's storage query is blocked behind the prune.
	for {
		var blocked bool
		if err := testPool.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM pg_stat_activity WHERE $1::integer = ANY(pg_blocking_pids(pid))
			AND query LIKE '%name: `+query+`%'
		)`, prunePID).Scan(&blocked); err != nil {
			t.Fatalf("waiting for %s to block on the prune: %v", query, err)
		}
		if blocked {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancelled, err := q.CancelPrunedPropositionNodeRuns(ctx, db.CancelPrunedPropositionNodeRunsParams{
		WorkspaceID: wsID, ProjectID: projectID, NodeIds: []pgtype.UUID{id("X")},
		Error:         pgtype.Text{String: "pruned in a race", Valid: true},
		FailureReason: pgtype.Text{String: "proposition_pruned", Valid: true},
	})
	if err != nil {
		t.Fatalf("cancel pruned run while %s waits: %v", query, err)
	}
	if len(cancelled) != 1 || util.UUIDToString(cancelled[0].ID) != x {
		t.Fatalf("cancelled %d runs, want X's run %s", len(cancelled), x)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("prune commit while %s waits: %v", query, err)
	}
	if err := <-callbackErr; err != nil {
		t.Fatalf("callback: %v", err)
	}
	// The callback's storage query runs in the Front service; wait for it.
	for {
		var waiting bool
		if err := testPool.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM pg_stat_activity WHERE state = 'active' AND query LIKE '%name: `+query+`%' AND pid <> pg_backend_pid()
		)`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if !waiting {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	testAPIHandler.PropositionFront.Flush()
	// Backends flush statistics up to about a second after they go idle.
	for deadline := time.Now().Add(1500 * time.Millisecond); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if after := databaseDeadlocks(t); after != deadlocksBefore {
			t.Fatalf("%s racing the prune deadlocked: pg_stat_database.deadlocks %d -> %d", query, deadlocksBefore, after)
		}
	}

	if status, reason := taskState(t, x); status != "cancelled" || reason != "proposition_pruned" {
		t.Fatalf("X's run = %s/%s, want cancelled/proposition_pruned", status, reason)
	}
	var status string
	var done, total int32
	var lastActive pgtype.Timestamptz
	if err := testPool.QueryRow(r.ctx, `SELECT status, progress_done, progress_total, last_active_at FROM proposition_nodes WHERE id = $1`,
		r.ids["X"]).Scan(&status, &done, &total, &lastActive); err != nil {
		t.Fatal(err)
	}
	if status != "pruned" || done != pruned.ProgressDone || total != pruned.ProgressTotal || !lastActive.Time.Equal(pruned.LastActiveAt.Time) {
		t.Fatalf("pruned node after the callback: %s %d/%d at %v; the prune left pruned %d/%d at %v",
			status, done, total, lastActive.Time, pruned.ProgressDone, pruned.ProgressTotal, pruned.LastActiveAt.Time)
	}
	if run, _ := r.runActivity(x); !sameTime(run, runBefore) {
		t.Fatalf("pruned run's heartbeat moved: %v -> %v", runBefore, run)
	}
	// Root and Y proved (1/1 each); the pruned X contributes nothing.
	p := r.expectFront("prune committed", []string{}, []string{}, 2, 2)
	if p.Stats.Pruned != 1 || p.Stats.Live != 0 {
		t.Fatalf("stats after the prune: %+v", p.Stats)
	}
}

// databaseDeadlocks is the test database's deadlock count, read past this
// connection's cached statistics snapshot.
func databaseDeadlocks(t *testing.T) int64 {
	t.Helper()
	var n int64
	conn, err := testPool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(t.Context(), `SELECT pg_stat_clear_snapshot()`); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(t.Context(), `SELECT deadlocks FROM pg_stat_database WHERE datname = current_database()`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
