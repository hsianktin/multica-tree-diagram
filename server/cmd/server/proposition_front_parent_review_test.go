package main

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestPropositionFrontHiddenAncestorExpiryReview(t *testing.T) {
	front := testAPIHandler.PropositionFront
	window := front.Window()
	front.SetWindow(15 * time.Second)
	t.Cleanup(func() { front.SetWindow(window) })

	r := newFrontReplay(t, "Front hidden ancestor expiry")
	r.branchFor("A", "root", "AND", r.backingIssue("Front ancestor"))
	r.branchFor("A1", "A", "AND", r.backingIssue("Front descendant"))
	a := r.start("A")
	front.Flush()
	// Give A a 2 s remaining window, then start a fresh descendant.
	r.f.Exec(t, `UPDATE proposition_node_runs SET last_active_at = now() - interval '13 seconds' WHERE task_id = $1`, a)
	r.f.Exec(t, `UPDATE agent_task_queue SET created_at = now() - interval '13 seconds', dispatched_at = now() - interval '13 seconds', started_at = now() - interval '13 seconds' WHERE id = $1`, a)
	r.start("A1")
	r.await("A and A1 are live, only A1 is on the Front", func(p frontPayload) bool {
		return p.Stats.Live == 2 && slices.Equal(r.names(p.FrontNodeIDs), []string{"A1"})
	})
	time.Sleep(2400 * time.Millisecond)
	if got := r.tree().Stats.Live; got != 1 {
		t.Fatalf("GET /tree live after A's expiry = %d, want 1", got)
	}
	r.await("A expired with A1 still on the Front", func(p frontPayload) bool {
		return p.Stats.Live == 1 && slices.Equal(r.names(p.FrontNodeIDs), []string{"A1"})
	})
}

func TestPropositionFrontPruneLockOrderReview(t *testing.T) {
	r := newFrontReplay(t, "Front prune lock order")
	r.branchFor("X", "root", "OR", r.backingIssue("Front loser"))
	task := r.start("X")
	testAPIHandler.PropositionFront.Flush()

	ctx, cancel := context.WithTimeout(r.ctx, 8*time.Second)
	defer cancel()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	wsID, _ := util.ParseUUID(testWorkspaceID)
	projectID, _ := util.ParseUUID(r.project)
	nodeID, _ := util.ParseUUID(r.ids["X"])
	taskID, _ := util.ParseUUID(task)
	if _, err := q.LockProjectForTreeWrite(ctx, db.LockProjectForTreeWriteParams{
		WorkspaceID: wsID, ID: projectID,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.ConcludePropositionNode(ctx, db.ConcludePropositionNodeParams{
		WorkspaceID: wsID, ProjectID: projectID, ID: nodeID, Status: "pruned",
	}); err != nil {
		t.Fatal(err)
	}
	var prunePID int32
	if err := tx.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&prunePID); err != nil {
		t.Fatal(err)
	}
	progressResult := make(chan error, 1)
	go func() {
		_, err := db.New(testPool).SetPropositionNodeRunProgress(ctx, db.SetPropositionNodeRunProgressParams{
			TaskID: taskID, Done: 1, Total: 3,
		})
		progressResult <- err
	}()

	// Reproduce the callback waiting for the node lock already held by pruning.
	for {
		var blocked bool
		if err := testPool.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM pg_stat_activity WHERE $1::integer = ANY(pg_blocking_pids(pid))
			AND query LIKE '%name: SetPropositionNodeRunProgress%'
		)`, prunePID).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	_, pruneErr := q.CancelPrunedPropositionNodeRuns(ctx, db.CancelPrunedPropositionNodeRunsParams{
		WorkspaceID: wsID, ProjectID: projectID, NodeIds: []pgtype.UUID{nodeID},
		Error:         pgtype.Text{String: "review prune", Valid: true},
		FailureReason: pgtype.Text{String: "proposition_pruned", Valid: true},
	})
	if pruneErr == nil {
		pruneErr = tx.Commit(ctx)
	} else {
		_ = tx.Rollback(ctx)
	}
	progressErr := <-progressResult
	if pruneErr != nil || !errors.Is(progressErr, pgx.ErrNoRows) {
		t.Fatalf("pruning should commit and progress should be ignored: prune=%v, progress=%v", pruneErr, progressErr)
	}
}
