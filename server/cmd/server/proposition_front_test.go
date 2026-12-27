package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/multica-ai/multica/server/internal/daemon"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// The Active Front replay (ISS-06): node runs are launched through the
// production launcher and driven through the daemon callbacks a real daemon
// sends (claim, start, progress, messages, complete), while an authenticated
// client subscribed to the project's realtime scope checks every
// tree.front.updated it receives against GET /tree.
//
//	go test ./cmd/server -run '^TestPropositionFront' -v -count=1

type frontPayload struct {
	LiveRuns []struct {
		NodeID  string `json:"node_id"`
		AgentID string `json:"agent_id"`
		TaskID  string `json:"task_id"`
		JobID   string `json:"job_id"`
	} `json:"live_runs"`
	ProjectID       string   `json:"project_id"`
	FrontNodeIDs    []string `json:"front_node_ids"`
	CriticalNodeIDs []string `json:"critical_node_ids"`
	Front           []struct {
		NodeID       string    `json:"node_id"`
		TaskID       string    `json:"task_id"`
		RunStatus    string    `json:"run_status"`
		LastActiveAt time.Time `json:"last_active_at"`
		ExpiresAt    time.Time `json:"expires_at"`
	} `json:"front"`
	TotalDone  int64 `json:"total_done"`
	TotalSteps int64 `json:"total_steps"`
	Stats      struct {
		Total, Live, Proved, Refuted, Pruned int
		TotalDone                            int64 `json:"total_done"`
		TotalSteps                           int64 `json:"total_steps"`
	} `json:"stats"`
}

// frontReplay is a gate tree with a project subscriber and a daemon client.
type frontReplay struct {
	*gateTree
	conn   *websocket.Conn
	daemon *daemon.Client
	ctx    context.Context
}

func newFrontReplay(t *testing.T, name string) *frontReplay {
	t.Helper()
	g := newGateTree(t, name)
	// Several node runs share the tree's agent.
	g.f.Exec(t, `UPDATE agent SET max_concurrent_tasks = 10 WHERE id = $1`, g.agent)
	client := daemon.NewClient(testServer.URL)
	client.SetToken(testToken)
	r := &frontReplay{gateTree: g, daemon: client, ctx: t.Context()}
	r.conn = subscribeProject(t, testWorkspaceID, g.project, "subscribe_ack")
	return r
}

// subscribeProject opens an authenticated workspace socket and subscribes it
// to the project scope, expecting the reply frame want.
func subscribeProject(t *testing.T, workspaceID, project, want string) *websocket.Conn {
	t.Helper()
	conn := connectPropositionWS(t, workspaceID)
	if err := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	msg := fmt.Sprintf(`{"type":"subscribe","payload":{"scope":"project","id":%q}}`, project)
	if err := conn.WriteMessage(websocket.TextMessage, []byte(msg)); err != nil {
		t.Fatal(err)
	}
	for {
		var frame wsFrame
		if err := conn.ReadJSON(&frame); err != nil {
			t.Fatalf("subscribe to project %s: %v", project, err)
		}
		if frame.Type == "subscribe_ack" || frame.Type == "subscribe_error" {
			if frame.Type != want {
				t.Fatalf("subscribe to project %s: got %s %s, want %s", project, frame.Type, frame.Payload, want)
			}
			return conn
		}
	}
}

func (r *frontReplay) name(id string) string {
	for name, nodeID := range r.ids {
		if nodeID == id {
			return name
		}
	}
	return id
}

func (r *frontReplay) names(ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, r.name(id))
	}
	return out
}

// start launches a run of node, claims it as the daemon and starts it.
func (r *frontReplay) start(node string) string {
	r.t.Helper()
	task := r.launch(node)
	claimed, err := r.daemon.ClaimTask(r.ctx, r.runtime)
	if err != nil || claimed == nil || claimed.ID != task {
		r.t.Fatalf("claim for %s: got %+v, %v; want task %s", node, claimed, err, task)
	}
	if _, err := r.daemon.StartTask(r.ctx, task); err != nil {
		r.t.Fatalf("start %s: %v", node, err)
	}
	return task
}

func (r *frontReplay) progress(task string, step, total int) {
	r.t.Helper()
	if err := r.daemon.ReportProgress(r.ctx, task, "working", step, total); err != nil {
		r.t.Fatalf("progress %s: %v", task, err)
	}
}

// await reads the subscriber until a tree.front.updated satisfies match, and
// returns it. Each event is checked against the project and GET /tree is not
// consulted here: the caller compares the final state.
func (r *frontReplay) await(what string, match func(p frontPayload) bool) frontPayload {
	r.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	if err := r.conn.SetReadDeadline(deadline); err != nil {
		r.t.Fatal(err)
	}
	var seen []string
	for {
		var frame wsFrame
		if err := r.conn.ReadJSON(&frame); err != nil {
			r.t.Fatalf("waiting for tree.front.updated (%s): %v; saw %v", what, err, seen)
		}
		if frame.Type != protocol.EventTreeFrontUpdated {
			continue
		}
		var p frontPayload
		if err := json.Unmarshal(frame.Payload, &p); err != nil {
			r.t.Fatal(err)
		}
		if p.ProjectID != r.project {
			r.t.Fatalf("tree.front.updated for project %s on the subscription to %s", p.ProjectID, r.project)
		}
		if p.TotalDone != p.Stats.TotalDone || p.TotalSteps != p.Stats.TotalSteps {
			r.t.Fatalf("payload totals %d/%d disagree with stats %d/%d", p.TotalDone, p.TotalSteps, p.Stats.TotalDone, p.Stats.TotalSteps)
		}
		summary := fmt.Sprintf("front=%v critical=%v steps=%d/%d", r.names(p.FrontNodeIDs), r.names(p.CriticalNodeIDs), p.TotalDone, p.TotalSteps)
		seen = append(seen, summary)
		if match(p) {
			r.t.Logf("%s: %s", what, summary)
			return p
		}
	}
}

// expectFront awaits an update with exactly this Front, critical path and step
// totals, then requires GET /tree to agree.
func (r *frontReplay) expectFront(what string, front, critical []string, done, steps int64) frontPayload {
	r.t.Helper()
	p := r.await(what, func(p frontPayload) bool {
		return slices.Equal(r.names(p.FrontNodeIDs), front) && slices.Equal(r.names(p.CriticalNodeIDs), critical) &&
			p.TotalDone == done && p.TotalSteps == steps
	})
	tree := r.tree()
	if !slices.Equal(r.names(tree.FrontNodeIDs), front) || !slices.Equal(r.names(tree.CriticalNodeIDs), critical) ||
		tree.Stats.TotalDone != done || tree.Stats.TotalSteps != steps {
		r.t.Fatalf("%s: GET /tree front=%v critical=%v steps=%d/%d, event front=%v critical=%v steps=%d/%d", what,
			r.names(tree.FrontNodeIDs), r.names(tree.CriticalNodeIDs), tree.Stats.TotalDone, tree.Stats.TotalSteps,
			front, critical, done, steps)
	}
	return p
}

func (r *frontReplay) tree() frontPayload {
	r.t.Helper()
	var tree frontPayload
	propositionRequest(r.t, "GET", r.base+"/tree", testWorkspaceID, "", 200, &tree)
	return tree
}

// expectQuiet requires no tree.front.updated for the project within d.
func expectNoFrontEvent(t *testing.T, conn *websocket.Conn, d time.Duration) {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(d)); err != nil {
		t.Fatal(err)
	}
	for {
		var frame wsFrame
		err := conn.ReadJSON(&frame)
		if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
			return
		}
		if err != nil {
			t.Fatalf("reading: %v", err)
		}
		if frame.Type == protocol.EventTreeFrontUpdated {
			t.Fatalf("unexpected tree.front.updated: %s", frame.Payload)
		}
	}
}

// TestPropositionFrontNestedAnd replays a nested AND tree with competing
// branches:
//
//	root ─AND─┬─ A ─AND─┬─ A1
//	          │         └─ A2
//	          └─ B
//
// Every node starts at 0/1 steps. It checks the initial snapshot, the
// tie-breaks, recomputation when the slowest branch changes or finishes, the
// tree-wide step totals, a heartbeat, and a finished run.
func TestPropositionFrontNestedAnd(t *testing.T) {
	r := newFrontReplay(t, "Front nested AND")
	r.branchFor("A", "root", "AND", r.backingIssue("Front A"))
	r.branchFor("B", "root", "AND", r.backingIssue("Front B"))
	r.branchFor("A1", "A", "AND", r.backingIssue("Front A1"))
	r.branchFor("A2", "A", "AND", r.backingIssue("Front A2"))

	// Initial snapshot: no runs, so no Front and, with no active AND child
	// (REQ-101), no critical path.
	tree := r.tree()
	if len(tree.FrontNodeIDs) != 0 || len(tree.CriticalNodeIDs) != 0 ||
		tree.Stats.TotalDone != 0 || tree.Stats.TotalSteps != 5 || tree.Stats.Total != 5 {
		t.Fatalf("initial snapshot: front=%v critical=%v steps=%d/%d total=%d", r.names(tree.FrontNodeIDs),
			r.names(tree.CriticalNodeIDs), tree.Stats.TotalDone, tree.Stats.TotalSteps, tree.Stats.Total)
	}

	// A1 is the only active branch: A through A1 is root's slow branch, and
	// inside A the idle A2 is passed over.
	a1 := r.start("A1")
	r.expectFront("A1 claimed and started", []string{"A1"}, []string{"A", "A1"}, 0, 5)
	// Ties everywhere once all three run: A (0/3) and B (0/1) tie on ratio
	// and A has more steps left; A1 and A2 tie on ratio and steps left, and
	// A1 is older.
	a2 := r.start("A2")
	b := r.start("B")
	r.expectFront("A2 and B started", []string{"A1", "A2", "B"}, []string{"A", "A1"}, 0, 5)

	// Step reports become node progress. A1 and A2 tie at 2/4: the older A1
	// stays the slow branch. A = 0/1+2/4+2/4 = 4/9 < B = 5/10.
	r.progress(a1, 2, 4)
	r.progress(a2, 2, 4)
	r.progress(b, 5, 10)
	r.expectFront("A1 2/4, A2 2/4, B 5/10", []string{"A1", "A2", "B"}, []string{"A", "A1"}, 9, 20)

	// Determinism: the same tree read repeatedly gives the same answer.
	for range 5 {
		if again := r.tree(); !slices.Equal(r.names(again.CriticalNodeIDs), []string{"A", "A1"}) {
			t.Fatalf("critical path changed between reads: %v", r.names(again.CriticalNodeIDs))
		}
	}

	// The slowest branch moves: A1 reaches 4/4, so A2 is A's slow branch,
	// and A = 6/9 overtakes B = 5/10, so B becomes root's slow branch.
	r.progress(a1, 4, 4)
	r.expectFront("A1 4/4", []string{"A1", "A2", "B"}, []string{"B"}, 11, 20)

	// A heartbeat without steps keeps the node live and refreshes its
	// activity in a new event. Heartbeats are written at most every 2 s.
	before := r.tree()
	time.Sleep(2100 * time.Millisecond)
	if err := r.daemon.ReportTaskMessages(r.ctx, b, []daemon.TaskMessageData{{Seq: 1, Type: "text", Content: "thinking"}}); err != nil {
		t.Fatal(err)
	}
	var bBefore time.Time
	for _, e := range before.Front {
		if r.name(e.NodeID) == "B" {
			bBefore = e.LastActiveAt
		}
	}
	r.await("B transcript heartbeat", func(p frontPayload) bool {
		for _, e := range p.Front {
			if r.name(e.NodeID) == "B" && e.LastActiveAt.After(bBefore) {
				return e.ExpiresAt.Equal(e.LastActiveAt.Add(testAPIHandler.PropositionFront.Window()))
			}
		}
		return false
	})

	// The slowest branch finishes: B is proved, so the path returns to A and
	// its slow open child A2. A concluded node leaves the Front whatever its
	// run does, and counts all its steps: B adds 10/10.
	r.conclude("B", "proved", 200)
	r.expectFront("B proved", []string{"A1", "A2"}, []string{"A", "A2"}, 16, 20)

	// A finished run: A1's run completes without concluding A1, so A1 leaves
	// the Front while staying open.
	if err := r.daemon.CompleteTask(r.ctx, a1, "done", "", "", "", false, "", "", false, false, nil); err != nil {
		t.Fatal(err)
	}
	r.expectFront("A1 run completed", []string{"A2"}, []string{"A", "A2"}, 16, 20)

	// A1 proved: the remaining A2 is A's only open child.
	r.conclude("A1", "proved", 200)
	r.expectFront("A1 proved", []string{"A2"}, []string{"A", "A2"}, 16, 20)
	// A resumes to review A1, but its live descendant remains on the Front.
	after := r.tree()
	if after.Stats.Proved != 2 || after.Stats.Live != 2 || len(after.LiveRuns) != 2 {
		t.Fatalf("after A1 proved: %+v runs=%+v", after.Stats, after.LiveRuns)
	}
	for _, run := range after.LiveRuns {
		if run.AgentID != r.agent || (run.NodeID != r.ids["A"] && run.NodeID != r.ids["A2"]) {
			t.Fatalf("unexpected live binding: %+v", run)
		}
	}
}

// TestPropositionFrontPrunedBranch: when an OR sibling is proved, the pruned
// branch leaves the Front, its steps leave the totals, and its cancelled run
// does not bring it back.
func TestPropositionFrontPrunedBranch(t *testing.T) {
	r := newFrontReplay(t, "Front pruned branch")
	r.branchFor("X", "root", "OR", r.backingIssue("Front X"))
	r.branchFor("Y", "root", "OR", r.backingIssue("Front Y"))
	x := r.start("X")
	r.start("Y")
	r.progress(x, 1, 3)
	r.expectFront("X and Y running", []string{"X", "Y"}, []string{}, 1, 5)

	r.concludeWithPruning("Y", "proved", 200)
	// Root (0/1) proved by Y; Y concluded (1/1); X pruned contributes nothing.
	p := r.expectFront("Y proved, X pruned", []string{}, []string{}, 2, 2)
	if p.Stats.Pruned != 1 || p.Stats.Live != 0 {
		t.Fatalf("stats after prune: %+v", p.Stats)
	}
	if status, reason := taskState(t, x); status != "cancelled" || reason != "proposition_pruned" {
		t.Fatalf("pruned run = %s/%s", status, reason)
	}
	// A late heartbeat from the pruned run changes nothing.
	time.Sleep(2100 * time.Millisecond)
	_ = r.daemon.ReportProgress(r.ctx, x, "late", 3, 3)
	expectNoFrontEvent(t, r.conn, 500*time.Millisecond)
	if tree := r.tree(); len(tree.FrontNodeIDs) != 0 || tree.Stats.TotalDone != 2 || tree.Stats.TotalSteps != 2 {
		t.Fatalf("after a late heartbeat from the pruned run: front=%v steps=%d/%d", tree.FrontNodeIDs, tree.Stats.TotalDone, tree.Stats.TotalSteps)
	}
}

// TestPropositionFrontExpiry: a run that stays silent past the window leaves
// the Front without any further callback, and its next heartbeat restores it.
func TestPropositionFrontExpiry(t *testing.T) {
	front := testAPIHandler.PropositionFront
	window := front.Window()
	front.SetWindow(1500 * time.Millisecond)
	t.Cleanup(func() { front.SetWindow(window) })

	r := newFrontReplay(t, "Front expiry")
	r.branchFor("S", "root", "AND", r.backingIssue("Front S"))
	s := r.start("S")
	r.expectFront("S running", []string{"S"}, []string{"S"}, 0, 2)
	started := time.Now()
	// An expired run leaves S idle, so it is no longer critical either.
	r.expectFront("S expired", []string{}, []string{}, 0, 2)
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("expiry took %s with a 1.5s window", elapsed)
	}
	r.progress(s, 1, 2)
	r.expectFront("S heartbeat", []string{"S"}, []string{"S"}, 1, 3)
}

// TestPropositionFrontScoping: updates go only to subscribers of the project,
// and only members of the project's workspace may subscribe.
func TestPropositionFrontScoping(t *testing.T) {
	r := newFrontReplay(t, "Front scoped")
	r.branchFor("P", "root", "AND", r.backingIssue("Front P"))

	// The same workspace without the project subscription, and a subscriber
	// to another project of the workspace.
	bystander := connectPropositionWS(t, testWorkspaceID)
	other := testutil.New(testPool, testWorkspaceID, testUserID).Project(t, "Front other project", testutil.Cols{"mode": "research"})
	otherConn := subscribeProject(t, testWorkspaceID, other, "subscribe_ack")

	// A project of another workspace cannot be subscribed to from this one.
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	foreignWS := f.Workspace(t, "Front foreign", "front-foreign")
	foreign := f.Project(t, "Front foreign project", testutil.Cols{"mode": "research", "workspace_id": foreignWS})
	subscribeProject(t, testWorkspaceID, foreign, "subscribe_error")

	r.start("P")
	r.expectFront("P running", []string{"P"}, []string{"P"}, 0, 2)
	expectNoFrontEvent(t, bystander, 300*time.Millisecond)
	expectNoFrontEvent(t, otherConn, 300*time.Millisecond)
}

func TestPropositionFrontConcludedIssueFollowup(t *testing.T) {
	g := newGateTree(t, "Follow-up on concluded work")
	parent, child := g.backingIssue("Design"), g.backingIssue("Evaluation")
	g.branchFor("parent", "root", "AND", parent)
	g.branchFor("child", "parent", "AND", child)
	g.f.Exec(t, "UPDATE proposition_nodes SET status = 'proved', progress_total = 4 WHERE project_id = $1", g.project)
	run := func(issue, status string) string {
		return g.f.Task(t, g.agent, testutil.Cols{"issue_id": issue, "runtime_id": g.runtime, "status": status})
	}
	parentRun, childRun := run(parent, "running"), run(child, "queued")
	check := func(live int, front ...string) {
		t.Helper()
		var tree frontPayload
		propositionRequest(t, "GET", g.base+"/tree", testWorkspaceID, "", 200, &tree)
		if tree.Stats.Proved != 3 || tree.Stats.TotalDone != 12 || tree.Stats.TotalSteps != 12 ||
			tree.Stats.Live != live || len(tree.LiveRuns) != live || !slices.Equal(tree.FrontNodeIDs, front) || len(tree.CriticalNodeIDs) != 0 {
			t.Fatalf("want live=%d front=%v and original verdicts, got %+v", live, front, tree)
		}
	}
	check(2, g.ids["child"])
	g.f.Exec(t, "UPDATE agent_task_queue SET status = 'cancelled' WHERE id = $1", childRun)
	check(1, g.ids["parent"])
	g.f.Exec(t, "UPDATE agent_task_queue SET status = 'completed' WHERE id = $1", parentRun)
	check(0)
}
