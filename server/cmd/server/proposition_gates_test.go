package main

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// gateTree builds a proposition tree for one project through the API.
type gateTree struct {
	t       *testing.T
	f       *testutil.Fixture
	base    string
	project string
	runtime string
	agent   string
	ids     map[string]string
}

func newGateTree(t *testing.T, name string) *gateTree {
	t.Helper()
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	project := f.Project(t, name, testutil.Cols{"mode": "research"})
	cleanupPropositionProject(t, project)
	runtime := f.Runtime(t, name+" runtime")
	g := &gateTree{
		t: t, f: f, base: "/api/projects/" + project, project: project, runtime: runtime,
		agent: f.Agent(t, name+" agent", runtime), ids: map[string]string{},
	}
	var root propositionNodeWrite
	propositionRequest(t, "POST", g.base+"/nodes", testWorkspaceID, `{"title":"Root"}`, 201, &root)
	g.ids["root"] = root.Node.ID.String()
	return g
}

func (g *gateTree) branch(name, parent, relation string) {
	g.t.Helper()
	g.branchFor(name, parent, relation, "")
}

// branchFor creates a branch backed by issue ("" for none).
func (g *gateTree) branchFor(name, parent, relation, issue string) {
	g.t.Helper()
	body := `{"title":"` + name + `","relation_type":"` + relation + `"}`
	if issue != "" {
		body = `{"title":"` + name + `","relation_type":"` + relation + `","issue_id":"` + issue + `"}`
	}
	var out propositionNodeWrite
	propositionRequest(g.t, "POST", g.base+"/nodes/"+g.ids[parent]+"/branches", testWorkspaceID, body, 201, &out)
	g.ids[name] = out.Node.ID.String()
}

// launch starts a node run through the production launcher
// (POST /nodes/{id}/runs), which creates the task and its binding in one
// tree-locked transaction. The node needs a backing issue assigned to g.agent.
func (g *gateTree) launch(node string) string {
	g.t.Helper()
	var out struct {
		TaskID string `json:"task_id"`
	}
	propositionRequest(g.t, "POST", g.base+"/nodes/"+g.ids[node]+"/runs", testWorkspaceID, "{}", 201, &out)
	return out.TaskID
}

// backingIssue creates a project issue assigned to g.agent.
func (g *gateTree) backingIssue(title string) string {
	g.t.Helper()
	return g.f.Issue(g.t, title, testutil.Cols{"project_id": g.project, "assignee_id": g.agent, "assignee_type": "agent"})
}

// run starts a running agent task on the runtime and binds it to node with a
// fixture row, the row the node-run launcher writes in the task's own
// transaction. Gate tests use it to place runs in states the launcher does
// not create (already running); the prune replay uses g.launch. A pending
// node becomes running.
func (g *gateTree) run(node string) string {
	g.t.Helper()
	task := g.f.Task(g.t, g.agent, testutil.Cols{
		"status": "running", "runtime_id": g.runtime, "dispatched_at": testutil.Raw("now()"), "started_at": testutil.Raw("now()"),
	})
	g.bind(node, task)
	return task
}

func (g *gateTree) bind(node, task string) {
	g.t.Helper()
	g.f.Exec(g.t, `INSERT INTO proposition_node_runs (workspace_id, project_id, node_id, task_id) VALUES ($1, $2, $3, $4)`,
		testWorkspaceID, g.project, g.ids[node], task)
	g.f.Exec(g.t, `UPDATE proposition_nodes SET status = 'running' WHERE id = $1 AND status = 'pending'`, g.ids[node])
}

func (g *gateTree) conclude(node, status string, want int) {
	g.t.Helper()
	propositionRequest(g.t, "PATCH", g.base+"/nodes/"+g.ids[node]+"/status", testWorkspaceID, `{"status":"`+status+`"}`, want, nil)
}

func (g *gateTree) concludeWithPruning(node, status string, want int) {
	g.t.Helper()
	propositionRequest(g.t, "PATCH", g.base+"/nodes/"+g.ids[node]+"/status", testWorkspaceID, `{"status":"`+status+`","prune_open":true}`, want, nil)
}

func TestPropositionGatePruneConfirmation(t *testing.T) {
	g := newGateTree(t, "Prune confirmation")
	g.branch("winner", "root", "OR")
	g.branch("running", "root", "OR")
	g.branch("pending", "winner", "AND")
	task := g.run("running")
	path := g.base + "/nodes/" + g.ids["winner"] + "/status"
	var conflict struct {
		Error   string   `json:"error"`
		Code    string   `json:"code"`
		NodeIDs []string `json:"pruned_node_ids"`
	}
	propositionRequest(t, "PATCH", path, testWorkspaceID, `{"status":"proved","evidence":"proof"}`, 409, &conflict)
	if conflict.Code != "prune_confirmation_required" || len(conflict.NodeIDs) != 2 ||
		!slices.Contains(conflict.NodeIDs, g.ids["running"]) || !slices.Contains(conflict.NodeIDs, g.ids["pending"]) ||
		!strings.Contains(conflict.Error, "--prune-open") {
		t.Fatalf("unexpected pruning conflict: %+v", conflict)
	}
	g.expect(map[string]string{"root": "pending", "winner": "pending", "running": "running", "pending": "pending", "root/OR": "pending"})
	if status, _ := taskState(t, task); status != "running" {
		t.Fatalf("task status after refusal = %s", status)
	}
	if count := g.f.Count(t, "SELECT count(*) FROM node_messages WHERE project_id=$1", g.project); count != 0 {
		t.Fatalf("messages after refusal = %d", count)
	}

	propositionRequest(t, "PATCH", path, testWorkspaceID, `{"status":"proved","evidence":"proof","prune_open":true}`, 200, nil)
	g.expect(map[string]string{"root": "proved", "winner": "proved", "running": "pruned", "pending": "pruned"})
	if status, reason := taskState(t, task); status != "cancelled" || reason != "proposition_pruned" {
		t.Fatalf("task after confirmed prune = %s/%s", status, reason)
	}
}

func TestPropositionDefaultBranchesExploreIndependently(t *testing.T) {
	g := newGateTree(t, "Independent exploration")
	for _, name := range []string{"a", "b", "c"} {
		var branch propositionNodeWrite
		propositionRequest(t, "POST", g.base+"/nodes/"+g.ids["root"]+"/branches", testWorkspaceID,
			`{"title":"`+name+`"}`, 201, &branch)
		if branch.Node.RelationType != "SUBSET" || branch.Gate == nil || branch.Gate.GateType != "SUBSET" {
			t.Fatalf("default branch = %+v", branch)
		}
		g.ids[name] = branch.Node.ID.String()
	}
	g.branchFor("nested", "a", "SUBSET", g.backingIssue("Nested exploration"))
	g.conclude("a", "proved", 200)
	g.conclude("b", "refuted", 200)
	g.expect(map[string]string{"root": "pending", "a": "proved", "b": "refuted", "c": "pending", "nested": "pending"})
	g.conclude("root", "proved", 200)
	g.expect(map[string]string{"root": "proved", "c": "pending", "nested": "pending"})
	g.launch("nested")
	g.expect(map[string]string{"nested": "running"})
}

// expect asserts node and gate statuses; gates are named "<parent>/<TYPE>".
func (g *gateTree) expect(want map[string]string) {
	g.t.Helper()
	var tree struct {
		Nodes []db.PropositionNode
		Gates []db.LogicGate
	}
	propositionRequest(g.t, "GET", g.base+"/tree", testWorkspaceID, "", 200, &tree)
	got := map[string]string{}
	names := map[string]string{}
	for name, id := range g.ids {
		names[id] = name
	}
	for _, n := range tree.Nodes {
		got[names[n.ID.String()]] = n.Status
	}
	for _, gate := range tree.Gates {
		got[names[gate.ParentNodeID.String()]+"/"+gate.GateType] = gate.Status
	}
	for key, status := range want {
		if got[key] != status {
			g.t.Errorf("%s = %q, want %q (tree %v)", key, got[key], status, got)
		}
	}
}

func taskState(t *testing.T, taskID string) (status, reason string) {
	t.Helper()
	var r *string
	if err := testPool.QueryRow(t.Context(), `SELECT status, failure_reason FROM agent_task_queue WHERE id = $1`, taskID).Scan(&status, &r); err != nil {
		t.Fatal(err)
	}
	if r != nil {
		reason = *r
	}
	return status, reason
}

// connectDaemonWS opens the daemon control socket for runtimeID, as a daemon
// authenticated with the member's token does.
func connectDaemonWS(t *testing.T, runtimeID string) *websocket.Conn {
	t.Helper()
	url := "ws" + strings.TrimPrefix(testServer.URL, "http") + "/api/daemon/ws?runtime_ids=" + runtimeID
	header := http.Header{"Authorization": {"Bearer " + testToken}}
	conn, resp, err := websocket.DefaultDialer.Dial(url, header)
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("dial daemon websocket: %v (status %d)", err, status)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

type wsFrame struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

// awaitFrame reads frames until match accepts one or the deadline passes.
func awaitFrame(t *testing.T, conn *websocket.Conn, deadline time.Time, what string, match func(wsFrame) bool) {
	t.Helper()
	if err := conn.SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	for {
		var frame wsFrame
		if err := conn.ReadJSON(&frame); err != nil {
			t.Fatalf("waiting for %s: %v", what, err)
		}
		if match(frame) {
			return
		}
	}
}

func TestPropositionGateOrPrunesAndCancelsRuns(t *testing.T) {
	g := newGateTree(t, "Gate OR")
	g.branch("a", "root", "OR")
	g.branch("b", "root", "OR")
	g.branch("c", "root", "OR")
	g.branch("b1", "b", "AND")
	taskB := g.run("b")
	taskB1 := g.run("b1")
	daemon := connectDaemonWS(t, g.runtime)
	web := connectPropositionWS(t, testWorkspaceID)

	start := time.Now()
	g.concludeWithPruning("a", "proved", 200)
	budget := start.Add(2 * time.Second)

	awaitFrame(t, daemon, budget, "daemon.run.cancel", func(f wsFrame) bool {
		if f.Type != protocol.EventDaemonRunCancel {
			return false
		}
		var p protocol.RunCancelPayload
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			t.Fatal(err)
		}
		slices.Sort(p.RunIDs)
		want := []string{taskB, taskB1}
		slices.Sort(want)
		if p.RuntimeID != g.runtime || !slices.Equal(p.RunIDs, want) || p.Reason != protocol.RunCancelReasonPruned {
			t.Fatalf("run cancel payload = %+v, want runs %v on %s", p, want, g.runtime)
		}
		return true
	})
	t.Logf("PATCH proved → daemon.run.cancel delivered in %s", time.Since(start))

	pruned := map[string]bool{}
	gateSeen := false
	awaitFrame(t, web, budget, "pruned canvas events", func(f wsFrame) bool {
		switch f.Type {
		case protocol.EventTreeNodeUpdated:
			var p struct {
				NodeID string `json:"node_id"`
				Status string `json:"status"`
			}
			_ = json.Unmarshal(f.Payload, &p)
			if p.Status == "pruned" {
				pruned[p.NodeID] = true
			}
		case protocol.EventTreeGateEvaluated:
			var p struct {
				GateStatus      string   `json:"gate_status"`
				PropagatedNodes []string `json:"propagated_nodes"`
				PrunedNodeIDs   []string `json:"pruned_node_ids"`
			}
			_ = json.Unmarshal(f.Payload, &p)
			if p.GateStatus == "satisfied" && slices.Equal(p.PropagatedNodes, []string{g.ids["root"]}) && len(p.PrunedNodeIDs) == 3 {
				gateSeen = true
			}
		}
		return gateSeen && pruned[g.ids["b"]] && pruned[g.ids["c"]] && pruned[g.ids["b1"]]
	})
	t.Logf("PATCH proved → pruned canvas events delivered in %s", time.Since(start))

	g.expect(map[string]string{
		"a": "proved", "root": "proved", "b": "pruned", "c": "pruned", "b1": "pruned", "root/OR": "satisfied",
	})
	for _, task := range []string{taskB, taskB1} {
		if status, reason := taskState(t, task); status != "cancelled" || reason != "proposition_pruned" {
			t.Errorf("task %s = %s/%s, want cancelled/proposition_pruned", task, status, reason)
		}
	}
	// A pruned run that reports its conclusion late must not rewrite the tree.
	g.conclude("b", "proved", 409)
	g.expect(map[string]string{"b": "pruned", "root": "proved"})
}

func TestPropositionGateRefutationPrunesAndCancelsRuns(t *testing.T) {
	g := newGateTree(t, "Gate REFUTATION")
	g.branch("x", "root", "AND")
	g.branch("y", "root", "AND")
	g.branch("s", "root", "SUBSET")
	g.branch("r", "root", "REFUTATION")
	g.conclude("x", "proved", 200)
	taskY := g.run("y")
	taskS := g.run("s")
	daemon := connectDaemonWS(t, g.runtime)

	start := time.Now()
	g.concludeWithPruning("r", "proved", 200)
	awaitFrame(t, daemon, start.Add(2*time.Second), "daemon.run.cancel", func(f wsFrame) bool {
		var p protocol.RunCancelPayload
		if f.Type != protocol.EventDaemonRunCancel || json.Unmarshal(f.Payload, &p) != nil {
			return false
		}
		return slices.Equal(p.RunIDs, []string{taskY})
	})
	t.Logf("PATCH refutation proved → daemon.run.cancel delivered in %s", time.Since(start))

	g.expect(map[string]string{
		"root": "refuted", "x": "proved", "y": "pruned", "s": "running", "r": "proved",
		"root/REFUTATION": "satisfied", "root/AND": "pending",
	})
	if status, _ := taskState(t, taskY); status != "cancelled" {
		t.Errorf("logical task = %s, want cancelled", status)
	}
	if status, _ := taskState(t, taskS); status != "running" {
		t.Errorf("exploration task = %s, want running", status)
	}
}

func TestPropositionGateAndPropagates(t *testing.T) {
	g := newGateTree(t, "Gate AND")
	g.branch("p", "root", "AND")
	g.branch("q", "root", "AND")
	g.branch("p1", "p", "AND")
	g.branch("p2", "p", "AND")

	g.conclude("p1", "proved", 200)
	g.expect(map[string]string{"p": "pending", "p/AND": "pending", "root": "pending"})
	g.conclude("p2", "proved", 200)
	g.expect(map[string]string{"p": "proved", "p/AND": "satisfied", "root": "pending", "root/AND": "pending"})
	g.conclude("q", "proved", 200)
	g.expect(map[string]string{"root": "proved", "root/AND": "satisfied"})

	h := newGateTree(t, "Gate AND refuted")
	h.branch("p", "root", "AND")
	h.branch("q", "root", "AND")
	taskQ := h.run("q")
	h.conclude("p", "refuted", 409)
	h.expect(map[string]string{"root": "pending", "p": "pending", "q": "running"})
	h.concludeWithPruning("p", "refuted", 200)
	h.expect(map[string]string{"root": "refuted", "q": "pruned", "root/AND": "refuted"})
	if status, _ := taskState(t, taskQ); status != "cancelled" {
		t.Fatalf("AND sibling run = %s, want cancelled", status)
	}
}

func TestPropositionGateSubsetNeverDecides(t *testing.T) {
	g := newGateTree(t, "Gate SUBSET")
	g.branch("s1", "root", "SUBSET")
	g.branch("s2", "root", "SUBSET")
	g.branch("o", "root", "OR")
	taskO := g.run("o")
	g.conclude("s1", "proved", 200)
	g.conclude("s2", "proved", 200)
	g.expect(map[string]string{"root": "pending", "root/SUBSET": "satisfied", "o": "running"})
	if status, _ := taskState(t, taskO); status != "running" {
		t.Fatalf("unrelated run = %s, want running", status)
	}
}

func TestPropositionClosedSubtreeRejectsVerdictChanges(t *testing.T) {
	g := newGateTree(t, "Closed subtree")
	g.branch("a", "root", "OR")
	g.branch("b", "root", "OR")
	g.concludeWithPruning("a", "proved", 200)
	g.expect(map[string]string{"b": "pruned", "root": "proved"})
	for _, parent := range []string{"a", "b", "root"} {
		for _, relation := range []string{"AND", "OR", "REFUTATION", "SUBSET"} {
			if parent == "root" && relation == "SUBSET" {
				continue
			}
			propositionRequest(t, "POST", g.base+"/nodes/"+g.ids[parent]+"/branches", testWorkspaceID,
				`{"title":"late","relation_type":"`+relation+`"}`, 409, nil)
		}
	}
}

func TestPropositionConcludedRootFollowUp(t *testing.T) {
	for _, verdict := range []string{"proved", "refuted"} {
		t.Run(verdict, func(t *testing.T) {
			g := newGateTree(t, "Independent follow-up")
			g.branch("pilot", "root", "SUBSET")
			g.conclude("pilot", "proved", 200)
			g.conclude("root", verdict, 200)

			manager := g.f.Agent(t, "Coordinator", g.runtime)
			main := g.f.Issue(t, "Manager", testutil.Cols{"project_id": g.project, "assignee_type": "agent", "assignee_id": manager})
			t.Cleanup(func() { cleanupTestIssue(t, main) })
			g.f.Exec(t, "UPDATE project SET manager_agent_id=$1,manager_issue_id=$2,manager_assigned_by=$3 WHERE id=$4", manager, main, testUserID, g.project)
			g.branch("next", "root", "SUBSET")
			g.branch("parallel", "root", "SUBSET")
			g.branch("step", "next", "AND")
			var run struct {
				Node   db.PropositionNode
				TaskID string `json:"task_id"`
			}
			propositionRequest(t, "POST", g.base+"/nodes/"+g.ids["step"]+"/runs", testWorkspaceID,
				`{"agent_id":"`+g.agent+`"}`, 201, &run)
			if !run.Node.IssueID.Valid || run.TaskID == "" {
				t.Fatal("follow-up launch did not create a backing issue and task")
			}
			t.Cleanup(func() { cleanupTestIssue(t, run.Node.IssueID.String()) })
			daemon := replayDaemonClient()
			claimed, err := daemon.ClaimTask(t.Context(), g.runtime)
			if err != nil || claimed == nil || claimed.ID != run.TaskID {
				t.Fatalf("follow-up claim = %+v, %v", claimed, err)
			}
			if _, err := daemon.StartTask(t.Context(), run.TaskID); err != nil {
				t.Fatal(err)
			}
			g.conclude("root", verdict, 200)
			g.expect(map[string]string{"step": "running", "next": "pending", "parallel": "pending"})
			if err := daemon.CompleteTask(t.Context(), run.TaskID, "done", "", "", "", false, "", "", false, false, nil); err != nil {
				t.Fatal(err)
			}
			g.conclude("step", "proved", 200)
			g.conclude("step", "proved", 200)
			g.expect(map[string]string{"root": verdict, "pilot": "proved", "next": "proved", "parallel": "pending"})
			for _, closed := range []string{"root", "next", "step"} {
				propositionRequest(t, "POST", g.base+"/nodes/"+g.ids[closed]+"/runs", testWorkspaceID,
					`{"agent_id":"`+g.agent+`"}`, 409, nil)
			}
			if g.f.Count(t, "SELECT count(*) FROM project_report WHERE project_id=$1 AND kind='final'", g.project) != 1 ||
				g.f.Count(t, "SELECT count(*) FROM project_report WHERE project_id=$1 AND root_status=$2 AND jsonb_array_length(snapshot->'nodes')=2", g.project, verdict) != 1 {
				t.Fatal("follow-up changed the original final report")
			}
			if g.f.Count(t, "SELECT count(*) FROM comment WHERE issue_id=$1 AND content LIKE '%' || $2::text || '%'", main, g.ids["next"]) != 1 {
				t.Fatal("expected a single follow-up verdict notice for the project manager")
			}
		})
	}
}

// TestPropositionNewOrAlternativeReopensFailedRoute adds an OR alternative
// after the OR route failed while the root stays open through an AND route.
// The insertion must reopen the OR gate under the tree lock, so failing the
// AND route afterwards leaves the root open and the alternative's run alive.
func TestPropositionNewOrAlternativeReopensFailedRoute(t *testing.T) {
	g := newGateTree(t, "Reopened OR")
	g.branch("o1", "root", "OR")
	g.branch("a1", "root", "AND")
	g.conclude("o1", "refuted", 200)
	g.expect(map[string]string{"root": "pending", "root/OR": "refuted", "root/AND": "pending"})

	g.branch("o2", "root", "OR")
	g.expect(map[string]string{"root": "pending", "root/OR": "pending", "o2": "pending"})
	taskO2 := g.run("o2")

	g.conclude("a1", "refuted", 200)
	g.expect(map[string]string{"root": "pending", "root/OR": "pending", "root/AND": "refuted", "o2": "running"})
	if status, _ := taskState(t, taskO2); status != "running" {
		t.Fatalf("fresh OR alternative run = %s, want running", status)
	}
	g.conclude("o2", "proved", 200)
	g.expect(map[string]string{"root": "proved", "root/OR": "satisfied"})

	// Evaluation reads the gate's current membership even if its stored
	// status is stale, as it was for a branch created before this check.
	h := newGateTree(t, "Stale OR")
	h.branch("o1", "root", "OR")
	h.branch("a1", "root", "AND")
	h.conclude("o1", "refuted", 200)
	h.branch("o2", "root", "OR")
	taskStale := h.run("o2")
	h.f.Exec(t, `UPDATE logic_gates SET status = 'refuted' WHERE parent_node_id = $1 AND gate_type = 'OR'`, h.ids["root"])
	h.conclude("a1", "refuted", 200)
	h.expect(map[string]string{"root": "pending", "root/OR": "pending", "o2": "running"})
	if status, _ := taskState(t, taskStale); status != "running" {
		t.Fatalf("run under a stale OR gate = %s, want running", status)
	}
}

// TestPropositionFailedAndRouteAdmitsNoWork: once an AND route has failed,
// nothing can add runnable work to it — neither a new branch on that route
// nor a run of its pruned siblings — while other routes stay usable.
func TestPropositionFailedAndRouteAdmitsNoWork(t *testing.T) {
	g := newGateTree(t, "Failed AND")
	g.branch("a1", "root", "AND")
	g.branchFor("a2", "root", "AND", g.backingIssue("Failed AND a2"))
	g.branch("o", "root", "OR")
	g.concludeWithPruning("a1", "refuted", 200)
	g.expect(map[string]string{"root": "pending", "root/AND": "refuted", "a2": "pruned"})

	propositionRequest(t, "POST", g.base+"/nodes/"+g.ids["root"]+"/branches", testWorkspaceID,
		`{"title":"late","relation_type":"AND"}`, 409, nil)
	propositionRequest(t, "POST", g.base+"/nodes/"+g.ids["a2"]+"/runs", testWorkspaceID, "{}", 409, nil)
	g.expect(map[string]string{"root": "pending", "root/AND": "refuted"})

	// The OR route is unaffected and can still take an alternative.
	g.branch("o2", "root", "OR")
	g.concludeWithPruning("o2", "proved", 200)
	g.expect(map[string]string{"root": "proved", "o": "pruned"})
}

// TestPropositionPruneRollsBackWithFailedCancellation injects a failure into
// the cancellation of one pruned run. The prune must roll back with it, so the
// tree never shows a pruned node whose run is still live, and a retry of the
// same proof then completes both.
func TestPropositionPruneRollsBackWithFailedCancellation(t *testing.T) {
	g := newGateTree(t, "Prune rollback")
	g.branch("a", "root", "OR")
	g.branch("b", "root", "OR")
	g.branch("c", "root", "OR")
	taskB := g.run("b")
	taskC := g.run("c")

	trigger := "prune_fail_" + strings.ReplaceAll(taskC, "-", "")
	g.f.Exec(t, `CREATE FUNCTION `+trigger+`() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'injected cancellation failure'; END $$`)
	g.f.Exec(t, `CREATE TRIGGER `+trigger+` BEFORE UPDATE ON agent_task_queue FOR EACH ROW WHEN (OLD.id = '`+taskC+`') EXECUTE FUNCTION `+trigger+`()`)
	dropped := false
	drop := func() {
		if !dropped {
			dropped = true
			g.f.Exec(t, `DROP TRIGGER IF EXISTS `+trigger+` ON agent_task_queue`)
			g.f.Exec(t, `DROP FUNCTION IF EXISTS `+trigger+`()`)
		}
	}
	t.Cleanup(drop)

	g.concludeWithPruning("a", "proved", 500)
	g.expect(map[string]string{"a": "pending", "root": "pending", "b": "running", "c": "running", "root/OR": "pending"})
	for _, task := range []string{taskB, taskC} {
		if status, _ := taskState(t, task); status != "running" {
			t.Fatalf("task %s = %s after a rolled-back prune, want running", task, status)
		}
	}

	drop()
	daemon := connectDaemonWS(t, g.runtime)
	g.concludeWithPruning("a", "proved", 200)
	g.expect(map[string]string{"a": "proved", "root": "proved", "b": "pruned", "c": "pruned"})
	for _, task := range []string{taskB, taskC} {
		if status, reason := taskState(t, task); status != "cancelled" || reason != "proposition_pruned" {
			t.Fatalf("task %s = %s/%s after retry, want cancelled/proposition_pruned", task, status, reason)
		}
	}
	awaitFrame(t, daemon, time.Now().Add(2*time.Second), "daemon.run.cancel", func(f wsFrame) bool {
		var p protocol.RunCancelPayload
		return f.Type == protocol.EventDaemonRunCancel && json.Unmarshal(f.Payload, &p) == nil &&
			slices.Contains(p.RunIDs, taskB) && slices.Contains(p.RunIDs, taskC)
	})
}

// TestPropositionPruneRetryResignalsLostHints covers a hint lost after commit
// (no daemon socket, a crash, a restart): the cancellation is already
// durable, and retrying the same proof re-sends daemon.run.cancel and
// refreshes the canvas without touching the tree again.
func TestPropositionPruneRetryResignalsLostHints(t *testing.T) {
	g := newGateTree(t, "Prune hint recovery")
	g.branch("a", "root", "OR")
	g.branch("b", "root", "OR")
	taskB := g.run("b")

	g.concludeWithPruning("a", "proved", 200) // no daemon connected: the hint is lost
	if status, reason := taskState(t, taskB); status != "cancelled" || reason != "proposition_pruned" {
		t.Fatalf("task = %s/%s, want cancelled/proposition_pruned", status, reason)
	}

	daemon := connectDaemonWS(t, g.runtime)
	web := connectPropositionWS(t, testWorkspaceID)
	start := time.Now()
	g.conclude("a", "proved", 200)
	awaitFrame(t, daemon, start.Add(2*time.Second), "re-sent daemon.run.cancel", func(f wsFrame) bool {
		var p protocol.RunCancelPayload
		return f.Type == protocol.EventDaemonRunCancel && json.Unmarshal(f.Payload, &p) == nil &&
			p.RuntimeID == g.runtime && slices.Contains(p.RunIDs, taskB)
	})
	awaitFrame(t, web, start.Add(2*time.Second), "canvas refresh", func(f wsFrame) bool {
		return f.Type == protocol.EventTreeNodeUpdated
	})
	g.expect(map[string]string{"a": "proved", "root": "proved", "b": "pruned"})
}

// TestPropositionPruneHintFollowsTaskRuntime pins that the hint is routed by
// the runtime on each cancelled task row: a run on another runtime reaches
// that runtime's daemon only, and a queued run is cancelled before any claim.
func TestPropositionPruneHintFollowsTaskRuntime(t *testing.T) {
	g := newGateTree(t, "Prune hint routing")
	g.branch("a", "root", "OR")
	g.branch("b", "root", "OR")
	g.branch("c", "root", "OR")
	other := g.f.Runtime(t, "Prune hint routing other runtime")
	moved := g.f.Task(t, g.agent, testutil.Cols{
		"status": "running", "runtime_id": other, "dispatched_at": testutil.Raw("now()"), "started_at": testutil.Raw("now()"),
	})
	g.bind("b", moved)
	queued := g.f.Task(t, g.agent, testutil.Cols{"status": "queued", "runtime_id": g.runtime})
	g.bind("c", queued)
	daemon := connectDaemonWS(t, other)

	g.concludeWithPruning("a", "proved", 200)
	awaitFrame(t, daemon, time.Now().Add(2*time.Second), "daemon.run.cancel on the task's runtime", func(f wsFrame) bool {
		var p protocol.RunCancelPayload
		if f.Type != protocol.EventDaemonRunCancel || json.Unmarshal(f.Payload, &p) != nil {
			return false
		}
		if p.RuntimeID != other || !slices.Equal(p.RunIDs, []string{moved}) {
			t.Fatalf("run cancel payload = %+v, want only %s on %s", p, moved, other)
		}
		return true
	})
	if status, _ := taskState(t, queued); status != "cancelled" {
		t.Fatalf("queued run = %s, want cancelled", status)
	}
}

// stalledRunCancel is a daemon run-cancel notifier whose relay publish stalls,
// like a synchronous Redis publish to a slow relay.
type stalledRunCancel struct {
	stall time.Duration
	sent  chan []string
}

func (s stalledRunCancel) NotifyRunCancel(runtimeID string, runIDs []string, reason string) {
	time.Sleep(s.stall)
	s.sent <- runIDs
}

// TestPropositionCanvasDoesNotWaitForDaemonRelay stalls the daemon hint's
// relay past the whole budget. The canvas events must still arrive within it,
// and the hint must still be sent.
func TestPropositionCanvasDoesNotWaitForDaemonRelay(t *testing.T) {
	g := newGateTree(t, "Stalled relay")
	g.branch("a", "root", "OR")
	g.branch("b", "root", "OR")
	taskB := g.run("b")
	notifier := stalledRunCancel{stall: 3 * time.Second, sent: make(chan []string, 1)}
	previous := testAPIHandler.DaemonRunCancel
	testAPIHandler.DaemonRunCancel = notifier
	t.Cleanup(func() { testAPIHandler.DaemonRunCancel = previous })
	web := connectPropositionWS(t, testWorkspaceID)

	start := time.Now()
	g.concludeWithPruning("a", "proved", 200)
	awaitFrame(t, web, start.Add(2*time.Second), "pruned canvas event", func(f wsFrame) bool {
		var p struct {
			NodeID string `json:"node_id"`
			Status string `json:"status"`
		}
		return f.Type == protocol.EventTreeNodeUpdated && json.Unmarshal(f.Payload, &p) == nil &&
			p.NodeID == g.ids["b"] && p.Status == "pruned"
	})
	t.Logf("pruned canvas event %s after the proof with the relay stalled", time.Since(start))
	select {
	case runs := <-notifier.sent:
		if !slices.Equal(runs, []string{taskB}) {
			t.Fatalf("daemon hint runs = %v, want [%s]", runs, taskB)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("daemon hint never sent")
	}
}

func TestPropositionParentContinuation(t *testing.T) {
	g := newGateTree(t, "Parent continuation")
	manager := g.f.Agent(t, "Tree manager", g.runtime)
	main := g.f.Issue(t, "Manager", testutil.Cols{"project_id": g.project, "assignee_type": "agent", "assignee_id": manager})
	parent := g.backingIssue("Parent")
	t.Cleanup(func() { cleanupTestIssue(t, main); cleanupTestIssue(t, parent) })
	g.f.Exec(t, "UPDATE project SET manager_agent_id=$1,manager_issue_id=$2,manager_assigned_by=$3 WHERE id=$4", manager, main, testUserID, g.project)
	g.branchFor("p", "root", "AND", parent)
	g.branch("a", "p", "AND")
	g.branch("b", "p", "AND")
	g.branch("c", "p", "AND")
	check := func(parentMessages, rootMessages, wakes int) {
		t.Helper()
		for node, want := range map[string]int{"p": parentMessages, "root": rootMessages} {
			if got := g.f.Count(t, "SELECT count(*) FROM node_messages WHERE node_id=$1 AND tag='child_conclusion'", g.ids[node]); got != want {
				t.Fatalf("%s got %d notices, want %d", node, got, want)
			}
		}
		if got := g.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", main); got != wakes {
			t.Fatalf("manager tasks %d, want %d", got, wakes)
		}
		if got := g.f.Count(t, "SELECT count(*) FROM comment WHERE issue_id=$1", main); got != wakes {
			t.Fatalf("manager notices %d, want %d", got, wakes)
		}
		if got := g.f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", parent); got != 1 {
			t.Fatalf("parent tasks = %d", got)
		}
	}
	path := g.base + "/nodes/" + g.ids["a"] + "/status"
	propositionRequest(t, "PATCH", path, testWorkspaceID, `{"status":"proved","evidence":" "}`, 400, nil)
	for range 2 {
		propositionRequest(t, "PATCH", path, testWorkspaceID, `{"status":"proved","evidence":"Lemma 1"}`, 200, nil)
	}
	if g.f.Count(t, "SELECT count(*) FROM node_messages WHERE node_id=$1 AND tag='conclusion_evidence' AND content='Lemma 1'", g.ids["a"]) != 1 {
		t.Fatal("expected exactly one supporting result on the child")
	}
	check(1, 0, 0)
	var taskID string
	g.f.QueryRow(t, "SELECT id FROM agent_task_queue WHERE issue_id=$1", parent).Scan(&taskID)
	task, err := db.New(testPool).GetAgentTask(t.Context(), toPgUUID(t, taskID))
	if err != nil {
		t.Fatal(err)
	}
	node, history, err := testAPIHandler.TaskService.PropositionHistory(t.Context(), task, 1)
	if err != nil || node.String() != g.ids["p"] || len(history) != 1 || !strings.Contains(history[0].Content, g.ids["a"]) {
		t.Fatalf("parent history %+v (%v)", history, err)
	}
	g.f.Exec(t, "UPDATE agent_task_queue SET status='running' WHERE id=$1", taskID)
	g.conclude("b", "proved", 200)
	check(2, 0, 0)
	if g.f.Count(t, "SELECT count(*) FROM task_intervention WHERE task_id=$1 AND actor_type='system' AND status='pending'", taskID) != 1 {
		t.Fatal("running parent did not receive live input")
	}
	g.conclude("c", "proved", 200)
	g.conclude("c", "proved", 200)
	check(3, 1, 1)
	g.expect(map[string]string{"p": "proved", "root": "proved"})
}

func TestPropositionRefutedRootNotifiesOnce(t *testing.T) {
	g := newGateTree(t, "Refutation notification")
	manager := g.f.Agent(t, "Tree manager", g.runtime)
	main := g.f.Issue(t, "Manager", testutil.Cols{"project_id": g.project, "assignee_type": "agent", "assignee_id": manager})
	t.Cleanup(func() { cleanupTestIssue(t, main) })
	g.f.Exec(t, "UPDATE project SET manager_agent_id=$1,manager_issue_id=$2,manager_assigned_by=$3 WHERE id=$4", manager, main, testUserID, g.project)
	g.branch("a", "root", "AND")
	g.branch("b", "root", "AND")
	g.concludeWithPruning("a", "refuted", 200)
	g.conclude("root", "refuted", 200)
	if g.f.Count(t, "SELECT count(*) FROM comment WHERE issue_id=$1 AND content LIKE '%root refuted%'", main) != 1 || g.f.Count(t, "SELECT count(*) FROM node_messages WHERE project_id=$1", g.project) != 1 {
		t.Fatal("expected a single refutation notice, none for pruning")
	}
}
