package main

import (
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon"
)

// runActivity reads the stored heartbeats a finished run must not move: its
// own, and its node's.
func (r *frontReplay) runActivity(task string) (run, node *time.Time) {
	r.t.Helper()
	if err := testPool.QueryRow(r.ctx, `
		SELECT pnr.last_active_at, n.last_active_at
		FROM proposition_node_runs pnr JOIN proposition_nodes n ON n.id = pnr.node_id
		WHERE pnr.task_id = $1`, task).Scan(&run, &node); err != nil {
		r.t.Fatal(err)
	}
	return run, node
}

func sameTime(a, b *time.Time) bool {
	return (a == nil) == (b == nil) && (a == nil || a.Equal(*b))
}

func TestPropositionFrontCompletedRunCannotRefreshNewRun(t *testing.T) {
	r := newFrontReplay(t, "Front ignores old run progress")
	r.branchFor("X", "root", "AND", r.backingIssue("Front X"))
	old := r.start("X")
	r.progress(old, 2, 5)
	r.expectFront("old run reports progress", []string{"X"}, []string{"X"}, 2, 6)
	if err := r.daemon.CompleteTask(r.ctx, old, "done", "", "", "", false, "", "", false, false, nil); err != nil {
		t.Fatal(err)
	}
	r.expectFront("old run completed", nil, nil, 2, 6) // idle X is not critical (REQ-101)
	current := r.start("X")
	testAPIHandler.PropositionFront.Flush()
	before := r.tree()
	if len(before.Front) != 1 || before.Front[0].TaskID != current {
		t.Fatalf("new run not active: %+v", before.Front)
	}
	oldRun, oldNode := r.runActivity(old)
	// Past the per-run heartbeat throttle, so only the storage boundary can
	// keep the late callback off the node.
	time.Sleep(2100 * time.Millisecond)
	r.progress(old, 1, 50)
	testAPIHandler.PropositionFront.Flush()
	if run, node := r.runActivity(old); !sameTime(run, oldRun) || !sameTime(node, oldNode) {
		t.Fatalf("completed run's progress was stored: run %v -> %v, node %v -> %v", oldRun, run, oldNode, node)
	}
	after := r.tree()
	if len(after.Front) != 1 || after.Front[0] != before.Front[0] || after.Stats != before.Stats {
		t.Fatalf("completed run changed a new run's activity or progress: before=%+v after=%+v", before, after)
	}
}

func TestPropositionFrontTracksFreshestRunOnOneNode(t *testing.T) {
	r := newFrontReplay(t, "Front keeps run-specific heartbeat identity")
	r.branchFor("X", "root", "AND", r.backingIssue("Front X"))
	first, second := r.start("X"), r.launch("X")
	// This replay binds two unfinished runs to exercise the storage contract
	// independently from per-agent claim serialization.
	r.f.Exec(t, `UPDATE agent_task_queue SET status = 'running', dispatched_at = now(), started_at = now() WHERE id = $1`, second)
	freshest := max(first, second)
	r.progress(freshest, 2, 5)
	testAPIHandler.PropositionFront.Flush()
	tree := r.tree()
	if len(tree.LiveRuns) != 2 || tree.LiveRuns[0].AgentID != r.agent || tree.LiveRuns[1].AgentID != r.agent || tree.LiveRuns[0].TaskID == tree.LiveRuns[1].TaskID {
		t.Fatalf("missing live bindings: %+v", tree.LiveRuns)
	}
	if len(tree.Front) != 1 || tree.Front[0].TaskID != freshest {
		t.Fatalf("last heartbeat was from %s, front=%+v", freshest, tree.Front)
	}
}

// A transcript callback from a finished run is not a heartbeat for the run
// that replaced it on the same node.
func TestPropositionFrontCompletedRunTranscriptIsIgnored(t *testing.T) {
	r := newFrontReplay(t, "Front ignores old run transcript")
	r.branchFor("X", "root", "AND", r.backingIssue("Front X"))
	old := r.start("X")
	r.progress(old, 2, 5)
	r.expectFront("old run reports progress", []string{"X"}, []string{"X"}, 2, 6)
	if err := r.daemon.CompleteTask(r.ctx, old, "done", "", "", "", false, "", "", false, false, nil); err != nil {
		t.Fatal(err)
	}
	r.expectFront("old run completed", nil, nil, 2, 6)
	current := r.start("X")
	testAPIHandler.PropositionFront.Flush()
	before := r.tree()
	if len(before.Front) != 1 || before.Front[0].TaskID != current {
		t.Fatalf("new run not active: %+v", before.Front)
	}
	oldRun, oldNode := r.runActivity(old)
	// Past the per-run heartbeat throttle, so only the storage boundary can
	// keep the old run's transcript off the node.
	time.Sleep(2100 * time.Millisecond)
	if err := r.daemon.ReportTaskMessages(r.ctx, old, []daemon.TaskMessageData{{Seq: 1, Type: "text", Content: "late"}}); err != nil {
		t.Fatal(err)
	}
	testAPIHandler.PropositionFront.Flush()
	if run, node := r.runActivity(old); !sameTime(run, oldRun) || !sameTime(node, oldNode) {
		t.Fatalf("completed run's transcript was stored: run %v -> %v, node %v -> %v", oldRun, run, oldNode, node)
	}
	after := r.tree()
	if len(after.Front) != 1 || after.Front[0] != before.Front[0] || after.Stats != before.Stats {
		t.Fatalf("completed run's transcript changed the new run: before=%+v after=%+v", before, after)
	}
}

// REQ-101: an AND gate's critical branch is its slowest active child. An idle
// sibling at ratio zero is passed over for the active bottleneck until it is
// worked on, and again once its run ends.
func TestPropositionFrontIdleAndSiblingIsNotCritical(t *testing.T) {
	r := newFrontReplay(t, "Front idle AND sibling")
	r.branchFor("I", "root", "AND", r.backingIssue("Front I"))
	r.branchFor("X", "root", "AND", r.backingIssue("Front X"))
	x := r.start("X")
	r.progress(x, 1, 5)
	// I idles at 0/1 beside X at 1/5: X is the active bottleneck.
	r.expectFront("X active beside idle I", []string{"X"}, []string{"X"}, 1, 7)
	i := r.start("I")
	r.expectFront("I active at 0/1", []string{"I", "X"}, []string{"I"}, 1, 7)
	if err := r.daemon.CompleteTask(r.ctx, i, "done", "", "", "", false, "", "", false, false, nil); err != nil {
		t.Fatal(err)
	}
	r.expectFront("I idle again", []string{"X"}, []string{"X"}, 1, 7)
}
