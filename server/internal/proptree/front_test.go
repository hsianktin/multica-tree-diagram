package proptree

import (
	"slices"
	"testing"
	"time"
)

// frontFixture is a nested AND tree with competing branches:
//
//	root ─AND─┬─ A ─AND─┬─ A1  (1/4)
//	          │         └─ A2  (3/4)
//	          └─ B (5/10)
//	root ─OR── C ─AND─┬─ C1 (0/2)
//	                  └─ C2 (0/2)
//
// Every node is open. Subtree progress: A = 0/1 + 1/4 + 3/4 = 4/9, B = 5/10,
// so A is the slow AND branch of root and A1 the slow branch inside A. C is an
// OR alternative, so the path passes through it to its own AND gate, where C1
// and C2 tie on ratio and remaining steps and the older node wins.
type frontFixture struct {
	nodes map[string]*FrontNode
	order []string
	gates []FrontGate
	runs  []RunActivity
	now   time.Time
}

func newFrontFixture() *frontFixture {
	t0 := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	f := &frontFixture{nodes: map[string]*FrontNode{}, now: t0.Add(time.Hour)}
	add := func(id, parent, gate string, done, total int64, age int) {
		f.nodes[id] = &FrontNode{
			ID: id, ParentID: parent, GateID: gate, Status: StatusRunning,
			ProgressDone: done, ProgressTotal: total, CreatedAt: t0.Add(time.Duration(age) * time.Second),
		}
		f.order = append(f.order, id)
	}
	add("root", "", "", 0, 1, 0)
	add("A", "root", "g-root-and", 0, 1, 1)
	add("B", "root", "g-root-and", 5, 10, 2)
	add("A1", "A", "g-a-and", 1, 4, 3)
	add("A2", "A", "g-a-and", 3, 4, 4)
	add("C", "root", "g-root-or", 0, 1, 5)
	// C2 is created first but has the larger id: age decides before id.
	add("C2", "C", "g-c-and", 0, 2, 6)
	add("C1", "C", "g-c-and", 0, 2, 7)
	f.gates = []FrontGate{
		{ID: "g-root-and", ParentID: "root", Type: GateAnd},
		{ID: "g-a-and", ParentID: "A", Type: GateAnd},
		{ID: "g-root-or", ParentID: "root", Type: GateOr},
		{ID: "g-c-and", ParentID: "C", Type: GateAnd},
	}
	return f
}

func (f *frontFixture) run(node, task string, ago time.Duration) {
	f.runs = append(f.runs, RunActivity{NodeID: node, TaskID: task, TaskStatus: "running", LastActiveAt: f.now.Add(-ago)})
}

// workAllLeaves gives every leaf a live run, so every open branch is active
// and the critical path is decided by progress alone.
func (f *frontFixture) workAllLeaves() *frontFixture {
	for _, id := range []string{"A1", "A2", "B", "C1", "C2"} {
		f.run(id, "t-"+id, time.Minute)
	}
	return f
}

func (f *frontFixture) compute() FrontSnapshot {
	nodes := make([]FrontNode, 0, len(f.order))
	// Feed nodes in reverse so the result cannot depend on input order.
	for i := len(f.order) - 1; i >= 0; i-- {
		nodes = append(nodes, *f.nodes[f.order[i]])
	}
	return ComputeFront(FrontInput{Nodes: nodes, Gates: f.gates, Runs: f.runs, Now: f.now, Window: 15 * time.Minute})
}

func wantIDs(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
}

func TestCriticalPathFollowsSlowestAndBranch(t *testing.T) {
	f := newFrontFixture().workAllLeaves()
	snap := f.compute()
	// A (4/9) is slower than B (1/2); A1 (1/4) is slower than A2 (3/4); the OR
	// edge to C passes the path through, and C2 wins the C1/C2 tie by age.
	wantIDs(t, "critical", snap.CriticalNodeIDs, []string{"A", "A1", "C2"})

	// A1 catches up: A becomes 7/9, so B (1/2) is now root's slow branch and
	// A's inner slow branch is no longer on the critical path.
	f.nodes["A1"].ProgressDone = 4
	wantIDs(t, "critical after A1 progress", f.compute().CriticalNodeIDs, []string{"B", "C2"})

	// B finishes: A is the only open AND child, and inside it A2 (3/4) is
	// now slower than the finished-in-progress A1 (4/4).
	f.nodes["B"].Status = StatusProved
	wantIDs(t, "critical after B proved", f.compute().CriticalNodeIDs, []string{"A", "A2", "C2"})

	// A2 finishes too: A1 is the last open child under A.
	f.nodes["A2"].Status = StatusProved
	wantIDs(t, "critical after A2 proved", f.compute().CriticalNodeIDs, []string{"A", "A1", "C2"})

	// A pruned branch leaves the path; a concluded root ends it.
	f.nodes["C2"].Status = StatusPruned
	wantIDs(t, "critical after C2 pruned", f.compute().CriticalNodeIDs, []string{"A", "A1", "C1"})
	f.nodes["root"].Status = StatusProved
	wantIDs(t, "critical after root proved", f.compute().CriticalNodeIDs, []string{})
}

func TestCriticalPathInsideIndependentFollowUp(t *testing.T) {
	f := newFrontFixture().workAllLeaves()
	f.nodes["root"].Status = StatusProved
	f.gates = append(f.gates, FrontGate{ID: "follow-up", ParentID: "root", Type: GateSubset})
	f.nodes["A"].GateID = "follow-up"
	wantIDs(t, "follow-up critical", f.compute().CriticalNodeIDs, []string{"A1"})
}

func TestCriticalPathTieBreakIsDeterministic(t *testing.T) {
	f := newFrontFixture().workAllLeaves()
	// Same age: the smaller id wins.
	f.nodes["C1"].CreatedAt = f.nodes["C2"].CreatedAt
	for range 20 {
		wantIDs(t, "critical", f.compute().CriticalNodeIDs, []string{"A", "A1", "C1"})
	}
	// Equal ratio, more remaining steps is slower: C1 at 2/4 vs C2 at 1/2.
	f.nodes["C1"].ProgressDone, f.nodes["C1"].ProgressTotal = 2, 4
	f.nodes["C2"].ProgressDone = 1
	wantIDs(t, "critical", f.compute().CriticalNodeIDs, []string{"A", "A1", "C1"})
}

// REQ-101: the critical branch of an AND gate is its slowest active child.
func TestCriticalPathSkipsIdleAndChildren(t *testing.T) {
	f := newFrontFixture()
	// No runs: nothing is being worked on, so nothing is critical.
	wantIDs(t, "critical without runs", f.compute().CriticalNodeIDs, []string{})

	// Only B is worked on. A (4/9) is slower on progress, but it is idle, so
	// the active B (1/2) is root's bottleneck. Under C nothing is active.
	f.run("B", "t-b", time.Minute)
	wantIDs(t, "critical with B active", f.compute().CriticalNodeIDs, []string{"B"})

	// A2 starts: A is active through A2, and inside A the idle A1 (1/4) is
	// passed over for the active A2. A (4/9) is now slower than B (1/2).
	f.run("A2", "t-a2", time.Minute)
	wantIDs(t, "critical with A2 active", f.compute().CriticalNodeIDs, []string{"A", "A2"})

	// A run on an idle node's ancestor does not make the idle child active.
	f.run("C", "t-c", time.Minute)
	wantIDs(t, "critical with C live", f.compute().CriticalNodeIDs, []string{"A", "A2"})

	// A2's run goes silent past the window: A is idle again.
	f.runs[1].LastActiveAt = f.now.Add(-20 * time.Minute)
	wantIDs(t, "critical after A2 expired", f.compute().CriticalNodeIDs, []string{"B"})
}

// Heartbeats belong to their own run: the freshest run is the Front entry,
// and a true timestamp tie goes to the smaller task id.
func TestActiveFrontKeepsRunIdentity(t *testing.T) {
	f := newFrontFixture()
	f.run("B", "t-b-2", 3*time.Minute)
	f.run("B", "t-b-1", time.Minute)
	if e := f.compute().Front[0]; e.TaskID != "t-b-1" || !e.LastActiveAt.Equal(f.now.Add(-time.Minute)) {
		t.Fatalf("B entry = %+v, want the freshest run t-b-1", e)
	}
	f.runs[0].LastActiveAt = f.runs[1].LastActiveAt
	for range 20 {
		if e := f.compute().Front[0]; e.TaskID != "t-b-1" {
			t.Fatalf("tie: B entry = %+v, want the smaller task id t-b-1", e)
		}
	}
	f.runs[0], f.runs[1] = f.runs[1], f.runs[0]
	if e := f.compute().Front[0]; e.TaskID != "t-b-1" {
		t.Fatalf("tie, reversed input: B entry = %+v, want t-b-1", e)
	}
}

func TestActiveFrontIsLiveLeadingEdge(t *testing.T) {
	f := newFrontFixture()
	f.run("root", "t-root", time.Minute)
	f.run("A", "t-a", 2*time.Minute)
	f.run("A1", "t-a1", 30*time.Second)
	f.run("A1", "t-a1-old", 10*time.Minute)
	f.run("A2", "t-a2", 20*time.Minute) // silent past the window
	f.run("B", "t-b", 14*time.Minute)
	f.run("C1", "t-c1", time.Minute)
	snap := f.compute()
	// root and A have live descendants; A2 expired. Tree order: A1, B, C1.
	wantIDs(t, "front", snap.FrontNodeIDs, []string{"A1", "B", "C1"})
	if e := snap.Front[0]; e.TaskID != "t-a1" || !e.LastActiveAt.Equal(f.now.Add(-30*time.Second)) ||
		!e.ExpiresAt.Equal(f.now.Add(-30*time.Second+15*time.Minute)) {
		t.Fatalf("A1 entry uses the freshest run: %+v", e)
	}
	if snap.Stats.Live != 5 {
		t.Fatalf("live = %d, want 5", snap.Stats.Live)
	}
	if want := f.now.Add(-14*time.Minute + 15*time.Minute); !snap.NextExpiry().Equal(want) {
		t.Fatalf("next expiry %v, want %v", snap.NextExpiry(), want)
	}

	// A1's run expires: A has a live run and no live descendant left, so the
	// Front recedes to A.
	f.now = f.now.Add(15 * time.Minute)
	f.run("A", "t-a-fresh", 0)
	wantIDs(t, "front after expiry", f.compute().FrontNodeIDs, []string{"A"})

	// A pruned node is never live, whatever its run reports.
	f.nodes["A"].Status = StatusPruned
	wantIDs(t, "front after prune", f.compute().FrontNodeIDs, []string{})
}

func TestStepTotals(t *testing.T) {
	f := newFrontFixture()
	snap := f.compute()
	// Steps: root 1, A 1, B 10, A1 4, A2 4, C 1, C1 2, C2 2 = 25.
	// Done:  0 + 0 + 5 + 1 + 3 + 0 + 0 + 0 = 9.
	if snap.Stats.TotalSteps != 25 || snap.Stats.TotalDone != 9 || snap.Stats.Total != 8 {
		t.Fatalf("totals = %+v, want 9/25 over 8 nodes", snap.Stats)
	}
	// A proved node counts all its steps as done; a pruned one leaves the plan.
	f.nodes["B"].Status = StatusProved
	f.nodes["C2"].Status = StatusPruned
	snap = f.compute()
	if snap.Stats.TotalSteps != 23 || snap.Stats.TotalDone != 14 ||
		snap.Stats.Proved != 1 || snap.Stats.Pruned != 1 {
		t.Fatalf("totals = %+v, want 14/23 with one proved and one pruned", snap.Stats)
	}
}

// A live ancestor behind the Front changes the snapshot when it expires (one
// fewer live node) although no Front entry does, so the next recomputation is
// due at the earliest expiry of any live node, not of a Front node.
func TestNextExpiryCoversLiveAncestorBehindFront(t *testing.T) {
	f := newFrontFixture()
	f.run("A", "t-a", 10*time.Minute) // expires in 5 minutes
	f.run("A1", "t-a1", 0)            // expires in 15 minutes
	snap := f.compute()
	wantIDs(t, "front", snap.FrontNodeIDs, []string{"A1"})
	if snap.Stats.Live != 2 {
		t.Fatalf("live = %d, want 2", snap.Stats.Live)
	}
	if got, want := snap.NextExpiry(), f.now.Add(5*time.Minute); !got.Equal(want) {
		t.Fatalf("NextExpiry = %v, want A's expiry %v", got, want)
	}
	// A concurrent worker expires independently of the freshest run.
	f.run("A1", "t-a1-old", 14*time.Minute)
	snap = f.compute()
	if len(snap.LiveRuns) != 3 || snap.Front[0].TaskID != "t-a1" || !snap.NextExpiry().Equal(f.now.Add(time.Minute)) {
		t.Fatalf("expected independent worker expiry, got %+v", snap)
	}
	if got := ComputeFront(FrontInput{Now: f.now, Window: time.Minute}).NextExpiry(); !got.IsZero() {
		t.Fatalf("NextExpiry with nothing live = %v, want zero", got)
	}
}

func TestConcludedNodesShowOnlyFreshIssueWork(t *testing.T) {
	f := newFrontFixture()
	for _, n := range f.nodes {
		n.Status = StatusProved
	}
	f.nodes["B"].Status = StatusRefuted
	f.nodes["C"].Status = StatusPruned
	for _, id := range []string{"A", "B", "C"} {
		f.runs = append(f.runs, RunActivity{NodeID: id, TaskID: id, IssueRun: true, TaskStatus: "running", LastActiveAt: f.now})
	}
	f.run("A1", "old-tree-run", 0)
	f.runs = append(f.runs, RunActivity{NodeID: "A2", IssueRun: true, TaskID: "expired", TaskStatus: "running", LastActiveAt: f.now.Add(-time.Hour)})
	snap := f.compute()
	wantIDs(t, "front", snap.FrontNodeIDs, []string{"A", "B"})
	if snap.Stats.Live != 2 || snap.Stats.Proved != 6 || snap.Stats.Refuted != 1 || snap.Stats.TotalDone != snap.Stats.TotalSteps {
		t.Fatalf("unexpected verdicts or live work: %+v", snap.Stats)
	}
}

func (f *frontFixture) job(node, job, agent, status string, ago time.Duration) {
	f.runs = append(f.runs, RunActivity{IssueRun: true, JobID: job, AgentID: agent, NodeID: node, TaskID: "t-submit-" + job, TaskStatus: status, LastActiveAt: f.now.Add(-ago)})
}

func TestComputeJobKeepsNodeLiveAfterAgentExits(t *testing.T) {
	f := newFrontFixture()
	// The submitting agent's run has finished, so only the job is left on B.
	f.job("B", "j-b", "agent-1", "running", 5*time.Second)
	snap := f.compute()
	wantIDs(t, "front", snap.FrontNodeIDs, []string{"B"})
	if snap.Stats.Live != 1 || len(snap.LiveRuns) != 1 {
		t.Fatalf("live = %d, runs = %+v, want one live node", snap.Stats.Live, snap.LiveRuns)
	}
	if e := snap.Front[0]; e.JobID != "j-b" || e.AgentID != "agent-1" || e.RunStatus != "running" {
		t.Fatalf("B entry = %+v, want the job with its owner agent", e)
	}
	// B is the only active AND child of root, so it is critical.
	wantIDs(t, "critical", snap.CriticalNodeIDs, []string{"B"})

	// A queued job counts too, and a job on a concluded node is follow-up
	// work like an issue run.
	f.job("C1", "j-c1", "agent-2", "queued", time.Minute)
	f.nodes["C1"].Status = StatusProved
	wantIDs(t, "front with follow-up job", f.compute().FrontNodeIDs, []string{"B", "C1"})
}

func TestComputeJobAndAgentOnOneNodeCountOnce(t *testing.T) {
	f := newFrontFixture()
	f.run("B", "t-b", time.Minute)
	f.job("B", "j-b", "agent-1", "running", 5*time.Second)
	f.job("B", "j-b-2", "agent-1", "queued", 10*time.Second)
	snap := f.compute()
	wantIDs(t, "front", snap.FrontNodeIDs, []string{"B"})
	if snap.Stats.Live != 1 || len(snap.Front) != 1 {
		t.Fatalf("live = %d, front = %+v, want B counted once", snap.Stats.Live, snap.Front)
	}
	if len(snap.LiveRuns) != 3 {
		t.Fatalf("live runs = %+v, want the run and both jobs listed", snap.LiveRuns)
	}
	if e := snap.Front[0]; e.JobID != "j-b" {
		t.Fatalf("B entry = %+v, want the freshest report", e)
	}
}

func TestComputeJobLeavesFrontWhenItEnds(t *testing.T) {
	f := newFrontFixture()
	f.job("A1", "j-a1", "agent-1", "running", time.Minute)
	wantIDs(t, "front while running", f.compute().FrontNodeIDs, []string{"A1"})
	if want := f.now.Add(-time.Minute + 15*time.Minute); !f.compute().NextExpiry().Equal(want) {
		t.Fatalf("next expiry %v, want %v", f.compute().NextExpiry(), want)
	}

	// The job finished: the store no longer lists it, so nothing is live.
	f.runs = nil
	snap := f.compute()
	wantIDs(t, "front after the job ends", snap.FrontNodeIDs, []string{})
	wantIDs(t, "critical after the job ends", snap.CriticalNodeIDs, []string{})
	if snap.Stats.Live != 0 || len(snap.LiveRuns) != 0 || !snap.NextExpiry().IsZero() {
		t.Fatalf("snapshot after the job ends = %+v", snap)
	}

	// A daemon that stops reporting leaves its job behind for one window only.
	f.job("A1", "j-a1", "agent-1", "running", 16*time.Minute)
	wantIDs(t, "front after the daemon went silent", f.compute().FrontNodeIDs, []string{})
}
