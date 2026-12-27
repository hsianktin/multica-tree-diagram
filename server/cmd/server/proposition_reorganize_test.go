package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type reorganizeResponse struct {
	Action   string  `json:"action"`
	NodeID   string  `json:"node_id"`
	TargetID string  `json:"target_id"`
	IssueID  *string `json:"issue_id"`
}

func reorganizeBody(action, node, target, relation string) string {
	body := map[string]string{"action": action, "node_id": node, "target_id": target}
	if relation != "" {
		body["relation_type"] = relation
	}
	out, _ := json.Marshal(body)
	return string(out)
}

// reorganize sends POST /tree/reorganize for named nodes ("" relation omits it).
func (g *gateTree) reorganize(action, node, target, relation string, want int) reorganizeResponse {
	g.t.Helper()
	var out reorganizeResponse
	var result any
	if want == 200 {
		result = &out
	}
	propositionRequest(g.t, "POST", g.base+"/tree/reorganize", testWorkspaceID, reorganizeBody(action, g.ids[node], g.ids[target], relation), want, result)
	return out
}

// rawReorganize returns status and body without asserting, for concurrent replays.
func (g *gateTree) rawReorganize(body string) (int, string) {
	req, err := http.NewRequest("POST", testServer.URL+g.base+"/tree/reorganize", strings.NewReader(body))
	if err != nil {
		return 0, err.Error()
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("X-Workspace-ID", testWorkspaceID)
	resp, err := testServer.Client().Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	content, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(content)
}

type reorganizedTree struct {
	Nodes     []db.PropositionNode
	Gates     []db.LogicGate
	Redirects []struct {
		NodeID     string  `json:"node_id"`
		TargetID   string  `json:"target_id"`
		Action     string  `json:"action"`
		IssueID    *string `json:"issue_id"`
		Title      string  `json:"title"`
		ResolvedID *string `json:"resolved_id"`
	}
}

func (g *gateTree) tree() reorganizedTree {
	g.t.Helper()
	var out reorganizedTree
	propositionRequest(g.t, "GET", g.base+"/tree", testWorkspaceID, "", 200, &out)
	return out
}

// parentOf returns the parent node name and relation of a named node.
func (g *gateTree) parentOf(name string) (string, string) {
	g.t.Helper()
	names := map[string]string{}
	for n, id := range g.ids {
		names[id] = n
	}
	for _, n := range g.tree().Nodes {
		if n.ID.String() == g.ids[name] {
			return names[n.ParentNodeID.String()], n.RelationType
		}
	}
	g.t.Fatalf("node %s not in tree", name)
	return "", ""
}

// syncIssueCounter aligns the workspace counter with fixture issues, which
// take MAX(number)+1 without advancing it, before the server allocates one.
func (g *gateTree) syncIssueCounter() {
	g.t.Helper()
	g.f.Exec(g.t, "UPDATE workspace SET issue_counter=GREATEST(issue_counter,(SELECT COALESCE(MAX(number),0) FROM issue WHERE workspace_id=$1)) WHERE id=$1", testWorkspaceID)
}

// count runs query with only the $n parameters it references.
func (g *gateTree) count(query string, args ...any) int {
	g.t.Helper()
	used := 0
	for i := range args {
		if strings.Contains(query, fmt.Sprintf("$%d", i+1)) {
			used = i + 1
		}
	}
	// Unreferenced trailing parameters have no inferable type; typed casts
	// in a prefix keep earlier gaps valid.
	prefix := ""
	for i := 0; i < used; i++ {
		if !strings.Contains(query, fmt.Sprintf("$%d", i+1)) {
			prefix += fmt.Sprintf("/* %d */ ", i+1)
			query = strings.Replace(query, "WHERE ", fmt.Sprintf("WHERE $%d::text IS NOT NULL AND ", i+1), 1)
		}
	}
	return g.f.Count(g.t, prefix+query, args[:used]...)
}

func TestPropositionReorganizeMoveSubtree(t *testing.T) {
	g := newGateTree(t, "Move a subtree")
	g.branch("a", "root", "OR")
	g.branch("b", "root", "OR")
	g.branch("c", "a", "AND")
	g.branch("d", "c", "AND")
	issue := g.backingIssue("c work")
	g.f.Exec(t, "UPDATE proposition_nodes SET issue_id=$1, summary='keep me' WHERE id=$2", issue, g.ids["c"])
	task := g.run("c")
	g.f.Exec(t, "INSERT INTO node_messages (workspace_id, project_id, node_id, role, content) VALUES ($1,$2,$3,'user','c history')", testWorkspaceID, g.project, g.ids["c"])

	for range 2 { // a retried move is a no-op
		out := g.reorganize("move", "c", "b", "AND", 200)
		if out.Action != "move" || out.NodeID != g.ids["c"] || out.TargetID != g.ids["b"] || out.IssueID != nil {
			t.Fatalf("unexpected response %+v", out)
		}
	}
	if p, rel := g.parentOf("c"); p != "b" || rel != "AND" {
		t.Fatalf("c under %s/%s", p, rel)
	}
	if p, _ := g.parentOf("d"); p != "c" {
		t.Fatalf("nested child moved to %s", p)
	}
	g.expect(map[string]string{"c": "running", "b/AND": "pending", "a/AND": "pending", "root/OR": "pending"})
	for query, want := range map[string]int{
		"SELECT count(*) FROM node_messages WHERE node_id=$1 AND tag='moved'":                               1,
		"SELECT count(*) FROM node_messages WHERE node_id=$1 AND content='c history'":                       1,
		"SELECT count(*) FROM proposition_nodes WHERE id=$1 AND issue_id IS NOT NULL AND summary='keep me'": 1,
		"SELECT count(*) FROM proposition_node_runs WHERE node_id=$1":                                       1,
	} {
		if got := g.count(query, g.ids["c"]); got != want {
			t.Errorf("%s = %d, want %d", query, got, want)
		}
	}
	if status, _ := taskState(t, task); status != "running" {
		t.Fatalf("move disturbed the active run: %s", status)
	}
	// Moving back with an explicit relation keeps working on the same identity.
	g.reorganize("move", "c", "a", "", 200)
	if p, rel := g.parentOf("c"); p != "a" || rel != "SUBSET" {
		t.Fatalf("default relation: c under %s/%s", p, rel)
	}
}

func TestPropositionReorganizeRejectsUnsafeRequests(t *testing.T) {
	g := newGateTree(t, "Unsafe reorganizations")
	g.branch("a", "root", "OR")
	g.branch("b", "a", "AND")
	g.branch("c", "b", "AND")
	other := newGateTree(t, "Other research")
	other.branch("x", "root", "SUBSET")
	path := g.base + "/tree/reorganize"
	for _, body := range []string{
		`{}`, `{"action":"copy","node_id":"` + g.ids["a"] + `","target_id":"` + g.ids["root"] + `"}`,
		`{"action":"move","node_id":"bad","target_id":"` + g.ids["root"] + `"}`,
		reorganizeBody("move", g.ids["b"], g.ids["root"], "XOR"),
		reorganizeBody("merge", g.ids["b"], g.ids["root"], "AND"),
		reorganizeBody("move", g.ids["b"], g.ids["b"], ""),
		`{"action":"move","node_id":"` + g.ids["b"] + `","target_id":"` + g.ids["root"] + `","extra":1}`,
	} {
		propositionRequest(t, "POST", path, testWorkspaceID, body, 400, nil)
	}
	g.reorganize("move", "root", "a", "", 409) // the root stays the root
	g.reorganize("move", "a", "c", "", 409)    // cycle
	g.reorganize("merge", "a", "c", "", 409)   // cycle through children
	g.reorganize("demote", "b", "c", "", 409)  // cycle through children
	// Project isolation: a node of another project is not found.
	propositionRequest(t, "POST", path, testWorkspaceID, reorganizeBody("move", g.ids["b"], other.ids["x"], ""), 404, nil)
	propositionRequest(t, "POST", path, testWorkspaceID, reorganizeBody("merge", other.ids["x"], g.ids["root"], ""), 404, nil)
	// Workspace isolation: the project is invisible from another workspace.
	ws := g.f.Workspace(t, "Reorganize elsewhere", "reorganize-elsewhere")
	g.f.Member(t, ws, testUserID, "owner")
	propositionRequest(t, "POST", path, ws, reorganizeBody("move", g.ids["b"], g.ids["root"], ""), 404, nil)
	if p, _ := g.parentOf("b"); p != "a" {
		t.Fatalf("rejected request moved b to %s", p)
	}
	if n := g.count("SELECT count(*) FROM node_messages WHERE project_id=$1", g.project); n != 0 {
		t.Fatalf("rejected requests wrote %d messages", n)
	}
}

func TestPropositionReorganizeGateConflicts(t *testing.T) {
	g := newGateTree(t, "Keep verdicts")
	g.branch("x", "root", "SUBSET")
	g.branch("x-or", "x", "OR")
	g.branch("x-and", "x", "AND")
	g.branch("p", "root", "SUBSET")
	g.branch("loose", "root", "SUBSET")
	g.conclude("x-and", "refuted", 200) // x stays open through its OR route
	g.expect(map[string]string{"x": "pending", "x/AND": "refuted"})
	g.reorganize("move", "loose", "x", "AND", 409) // a failed AND route cannot be revived
	g.conclude("p", "proved", 200)
	// A proved node entering an open OR route would decide x without anyone deciding it.
	g.reorganize("move", "p", "x", "OR", 409)
	g.reorganize("move", "p", "x", "SUBSET", 200)
	g.expect(map[string]string{"x": "pending", "x/SUBSET": "satisfied", "p": "proved"})
	// Removing the refuted member would turn the failed route back to pending, which is allowed under an open parent.
	g.reorganize("move", "x-and", "root", "SUBSET", 200)
	g.expect(map[string]string{"x/AND": "pending", "x": "pending"})

	// A recorded verdict loses its support: refused.
	h := newGateTree(t, "Settled verdict")
	h.branch("proof", "root", "OR")
	h.branch("spare", "root", "SUBSET")
	h.conclude("proof", "proved", 200)
	h.expect(map[string]string{"root": "proved", "root/OR": "satisfied"})
	h.reorganize("move", "proof", "spare", "SUBSET", 409)
	h.reorganize("merge", "proof", "spare", "", 409)
	h.expect(map[string]string{"root": "proved", "root/OR": "satisfied", "proof": "proved"})
	// Open work goes under a settled root only as SUBSET, never under a closed branch.
	h.branch("follow", "root", "SUBSET")
	h.reorganize("move", "follow", "proof", "SUBSET", 409)
	h.reorganize("move", "follow", "root", "OR", 409)
}

func TestPropositionReorganizeMergePreservesHistory(t *testing.T) {
	g := newGateTree(t, "Merge themes")
	sIssue := g.backingIssue("source theme")
	tIssue := g.backingIssue("target theme")
	g.branchFor("s", "root", "SUBSET", sIssue)
	g.branchFor("t", "root", "SUBSET", tIssue)
	g.branch("s1", "s", "AND")
	g.branch("s2", "s", "SUBSET")
	g.branch("s2a", "s2", "OR")
	g.branch("t1", "t", "AND")
	g.f.Exec(t, "UPDATE proposition_nodes SET summary='Source findings' WHERE id=$1", g.ids["s"])
	propositionRequest(t, "PATCH", g.base+"/nodes/"+g.ids["s1"]+"/status", testWorkspaceID, `{"status":"proved","evidence":"s1 proof"}`, 200, nil)
	g.f.Exec(t, "INSERT INTO node_messages (workspace_id, project_id, node_id, role, content) VALUES ($1,$2,$3,'user','source chat')", testWorkspaceID, g.project, g.ids["s"])
	g.f.Exec(t, `INSERT INTO consensus_entities (workspace_id, project_id, entity_type, title, summary, source_node_id, cited_node_ids)
		VALUES ($1,$2,'LEMMA','Lemma','From s',$3,ARRAY[$3,$4]::uuid[])`, testWorkspaceID, g.project, g.ids["s"], g.ids["t"])
	done := g.f.Task(t, g.agent, testutil.Cols{"status": "completed", "runtime_id": g.runtime, "issue_id": sIssue})
	g.bind("s", done)
	g.f.Exec(t, "UPDATE proposition_nodes SET status='running' WHERE id=$1", g.ids["s"])
	tasksBefore := g.count("SELECT count(*) FROM agent_task_queue t JOIN issue i ON i.id=t.issue_id WHERE i.project_id=$1", g.project)

	out := g.reorganize("merge", "s", "t", "", 200)
	if out.IssueID == nil || *out.IssueID != sIssue {
		t.Fatalf("merge response %+v", out)
	}
	tree := g.tree()
	for _, n := range tree.Nodes {
		if n.ID.String() == g.ids["s"] {
			t.Fatal("merged node still in the live tree")
		}
	}
	if len(tree.Redirects) != 1 || tree.Redirects[0].NodeID != g.ids["s"] || tree.Redirects[0].Action != "merge" ||
		tree.Redirects[0].ResolvedID == nil || *tree.Redirects[0].ResolvedID != g.ids["t"] || tree.Redirects[0].Title != "s" {
		t.Fatalf("redirects %+v", tree.Redirects)
	}
	for name, want := range map[string][2]string{"s1": {"t", "AND"}, "s2": {"t", "SUBSET"}, "s2a": {"s2", "OR"}, "t1": {"t", "AND"}} {
		if p, rel := g.parentOf(name); p != want[0] || rel != want[1] {
			t.Errorf("%s under %s/%s, want %v", name, p, rel, want)
		}
	}
	g.expect(map[string]string{"s1": "proved", "t/AND": "pending", "t": "pending"})
	for query, want := range map[string]int{
		"SELECT count(*) FROM node_messages WHERE node_id=$2 AND content='source chat'":                                                            1,
		"SELECT count(*) FROM node_messages WHERE node_id=$2 AND tag='child_conclusion' AND source_node_id=$4":                                     1,
		"SELECT count(*) FROM node_messages WHERE node_id=$2 AND tag='merged' AND content LIKE '%Source findings%'":                                1,
		"SELECT count(*) FROM node_messages WHERE node_id=$3":                                                                                      0,
		"SELECT count(*) FROM proposition_node_runs WHERE node_id=$2":                                                                              1,
		"SELECT count(*) FROM consensus_entities WHERE source_node_id=$2 AND cited_node_ids=ARRAY[$2]::uuid[]":                                     1,
		"SELECT count(*) FROM proposition_node_redirects WHERE node_id=$3 AND snapshot->>'summary'='Source findings' AND snapshot->>'issue_id'=$5": 1,
		"SELECT count(*) FROM issue WHERE id=$5 AND parent_issue_id=$6 AND status='todo'":                                                          1,
		"SELECT count(*) FROM logic_gates WHERE parent_node_id=$3":                                                                                 0,
	} {
		if got := g.count(query, g.project, g.ids["t"], g.ids["s"], g.ids["s1"], sIssue, tIssue); got != want {
			t.Errorf("%s = %d, want %d", query, got, want)
		}
	}
	if got := g.count("SELECT count(*) FROM agent_task_queue t JOIN issue i ON i.id=t.issue_id WHERE i.project_id=$1", g.project); got != tasksBefore {
		t.Fatalf("merge started work: %d tasks, had %d", got, tasksBefore)
	}
	// The old issue resolves to the target through its parent.
	if g.count("SELECT count(*) FROM research_issue_binding WHERE issue_id=$1 AND node_id=$2 AND binding='inherited'", sIssue, g.ids["t"]) != 1 {
		t.Fatal("merged issue does not resolve to the target")
	}
	// Retries answer from the redirect; a different request names the new home.
	if again := g.reorganize("merge", "s", "t", "", 200); again.IssueID == nil || *again.IssueID != sIssue {
		t.Fatalf("retry %+v", again)
	}
	g.reorganize("demote", "s", "t", "", 409)
	g.reorganize("move", "t1", "s", "", 409)
	if g.count("SELECT count(*) FROM node_messages WHERE tag='merged' AND project_id=$1", g.project) != 1 {
		t.Fatal("retry wrote a second merge notice")
	}
	// A chain of merges resolves the oldest id to the live node.
	g.branch("u", "root", "SUBSET")
	g.reorganize("merge", "t", "u", "", 200)
	for _, r := range g.tree().Redirects {
		if r.ResolvedID == nil || *r.ResolvedID != g.ids["u"] {
			t.Fatalf("redirect chain %+v", r)
		}
	}
	// A node that had no issue keeps the target's direct issue link: t's issue moved to u.
	if g.count("SELECT count(*) FROM proposition_nodes WHERE id=$1 AND issue_id=$2", g.ids["u"], tIssue) != 1 {
		t.Fatal("issue link not transferred to an issueless target")
	}
	// Chats and old links: the retired id is not served as a live node.
	propositionRequest(t, "GET", g.base+"/messages?node_id="+g.ids["s"], testWorkspaceID, "", 404, nil)
	var messages []db.NodeMessage
	propositionRequest(t, "GET", g.base+"/messages?node_id="+g.ids["u"], testWorkspaceID, "", 200, &messages)
	if len(messages) < 4 {
		t.Fatalf("absorbing node shows %d messages", len(messages))
	}
}

func TestPropositionReorganizeMergeKeepsReportEvidence(t *testing.T) {
	g := newGateTree(t, "Merged evidence")
	g.branch("s", "root", "SUBSET")
	g.branch("t", "root", "OR")
	propositionRequest(t, "PATCH", g.base+"/nodes/"+g.ids["s"]+"/status", testWorkspaceID, `{"status":"proved","evidence":"source proof"}`, 200, nil)
	g.reorganize("merge", "s", "t", "", 200)
	propositionRequest(t, "PATCH", g.base+"/nodes/"+g.ids["t"]+"/status", testWorkspaceID, `{"status":"proved","evidence":"target proof"}`, 200, nil)
	g.expect(map[string]string{"root": "proved"})
	var report struct {
		Nodes []struct{ ID, Evidence string }
	}
	propositionRequest(t, "GET", g.base+"/reports/final/1", testWorkspaceID, "", 200, &report)
	for _, n := range report.Nodes {
		if n.ID == g.ids["s"] {
			t.Fatal("report lists the retired node")
		}
		if n.ID == g.ids["t"] && n.Evidence != "target proof" {
			t.Fatalf("target evidence %q", n.Evidence)
		}
	}
	if g.count("SELECT count(*) FROM node_messages WHERE node_id=$1 AND tag='retired_conclusion_evidence' AND content='source proof'", g.ids["t"]) != 1 {
		t.Fatal("source evidence was not retained on the target")
	}
}

func TestPropositionReorganizeDemote(t *testing.T) {
	g := newGateTree(t, "Demote to issues")
	tIssue := g.backingIssue("Theme")
	g.branchFor("t", "root", "SUBSET", tIssue)
	g.branch("bare", "root", "SUBSET")
	g.branch("bare-child", "bare", "OR")
	g.f.Exec(t, "UPDATE proposition_nodes SET summary='Ordinary chore' WHERE id=$1", g.ids["bare"])
	linked := g.f.Issue(t, "Linked chore", testutil.Cols{"project_id": g.project, "status": "in_progress", "assignee_type": "agent", "assignee_id": g.agent})
	g.branchFor("linked", "root", "SUBSET", linked)
	g.branch("no-issue-target", "root", "SUBSET")

	g.reorganize("demote", "bare", "no-issue-target", "", 409)
	g.syncIssueCounter()
	out := g.reorganize("demote", "bare", "t", "", 200)
	if out.IssueID == nil {
		t.Fatalf("demote response %+v", out)
	}
	created := *out.IssueID
	t.Cleanup(func() { cleanupTestIssue(t, created) })
	if g.count(`SELECT count(*) FROM issue WHERE id=$1 AND parent_issue_id=$2 AND project_id=$3 AND status='backlog'
		AND assignee_id IS NULL AND title='bare' AND description='Ordinary chore'`, created, tIssue, g.project) != 1 {
		t.Fatal("demoted issue not created as backlog under the target issue")
	}
	if p, rel := g.parentOf("bare-child"); p != "t" || rel != "OR" {
		t.Fatalf("child under %s/%s", p, rel)
	}
	if again := g.reorganize("demote", "bare", "t", "", 200); again.IssueID == nil || *again.IssueID != created {
		t.Fatalf("retry %+v", again)
	}
	if g.count("SELECT count(*) FROM issue WHERE project_id=$1 AND title='bare'", g.project) != 1 {
		t.Fatal("retry created a second issue")
	}
	out = g.reorganize("demote", "linked", "t", "", 200)
	if out.IssueID == nil || *out.IssueID != linked {
		t.Fatalf("linked demote %+v", out)
	}
	if g.count("SELECT count(*) FROM issue WHERE id=$1 AND status='in_progress' AND parent_issue_id=$2 AND assignee_id=$3", linked, tIssue, g.agent) != 1 {
		t.Fatal("retained issue changed status or assignee")
	}
	if g.count("SELECT count(*) FROM agent_task_queue t JOIN issue i ON i.id=t.issue_id WHERE i.project_id=$1", g.project) != 0 {
		t.Fatal("demotion started work")
	}
	if g.count("SELECT count(*) FROM node_messages WHERE node_id=$1 AND tag='demoted'", g.ids["t"]) != 2 {
		t.Fatal("missing demotion notices on the target")
	}
	// A target issue under the source issue would become its own ancestor.
	loop := g.f.Issue(t, "Inner", testutil.Cols{"project_id": g.project})
	outer := g.f.Issue(t, "Outer", testutil.Cols{"project_id": g.project})
	g.f.Exec(t, "UPDATE issue SET parent_issue_id=$1 WHERE id=$2", outer, loop)
	g.branchFor("outer", "root", "SUBSET", outer)
	g.branchFor("inner", "root", "SUBSET", loop)
	g.reorganize("demote", "outer", "inner", "", 409)
	g.reorganize("merge", "outer", "inner", "", 409)
}

func TestPropositionReorganizeActiveWork(t *testing.T) {
	g := newGateTree(t, "Active work")
	issue := g.backingIssue("busy")
	g.branchFor("busy", "root", "SUBSET", issue)
	g.branch("home", "root", "SUBSET")
	homeIssue := g.backingIssue("home issue")
	g.f.Exec(t, "UPDATE proposition_nodes SET issue_id=$1 WHERE id=$2", homeIssue, g.ids["home"])
	task := g.run("busy")
	g.reorganize("merge", "busy", "home", "", 409)
	g.reorganize("demote", "busy", "home", "", 409)
	g.reorganize("move", "busy", "home", "", 200) // identity kept: the run continues
	if status, _ := taskState(t, task); status != "running" {
		t.Fatalf("task %s", status)
	}
	// An unfinished ordinary task on the linked issue also counts.
	g.f.Exec(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", task)
	g.f.Task(t, g.agent, testutil.Cols{"status": "queued", "runtime_id": g.runtime, "issue_id": issue})
	g.reorganize("merge", "busy", "home", "", 409)
	g.f.Exec(t, "UPDATE agent_task_queue SET status='cancelled' WHERE issue_id=$1", issue)
	// A pending review is addressed through the current parent.
	g.f.Exec(t, "UPDATE proposition_node_runs SET review_comment_id=gen_random_uuid() WHERE task_id=$1", task)
	g.reorganize("move", "busy", "root", "", 409)
	g.reorganize("merge", "busy", "home", "", 409)
	g.f.Exec(t, "UPDATE proposition_node_runs SET review_comment_id=NULL WHERE task_id=$1", task)
	g.reorganize("merge", "busy", "home", "", 200)
}

func TestPropositionReorganizeConcurrent(t *testing.T) {
	g := newGateTree(t, "Concurrent reorganization")
	g.branch("a", "root", "SUBSET")
	g.branch("b", "root", "SUBSET")
	g.branch("c", "root", "SUBSET")
	var wg sync.WaitGroup
	codes := make([]int, 8)
	bodies := make([]string, 8)
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			body := reorganizeBody("merge", g.ids["a"], g.ids["b"], "")
			if i%2 == 1 {
				body = reorganizeBody("merge", g.ids["b"], g.ids["a"], "")
			}
			codes[i], bodies[i] = g.rawReorganize(body)
		}()
	}
	wg.Wait()
	ok := map[int]int{}
	for i, code := range codes {
		ok[code]++
		if code != 200 && code != 409 {
			t.Fatalf("request %d: %d %s", i, code, bodies[i])
		}
	}
	if g.count("SELECT count(*) FROM proposition_node_redirects WHERE project_id=$1", g.project) != 1 ||
		g.count("SELECT count(*) FROM proposition_nodes WHERE project_id=$1", g.project) != 3 ||
		g.count("SELECT count(*) FROM node_messages WHERE project_id=$1 AND tag='merged'", g.project) != 1 {
		t.Fatalf("concurrent merges did not apply exactly once: %v", ok)
	}
	// Concurrent moves of one subtree in both directions never produce a cycle.
	g.branch("p", "root", "SUBSET")
	g.branch("q", "root", "SUBSET")
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			body := reorganizeBody("move", g.ids["p"], g.ids["q"], "")
			if i%2 == 1 {
				body = reorganizeBody("move", g.ids["q"], g.ids["p"], "")
			}
			codes[i], bodies[i] = g.rawReorganize(body)
		}()
	}
	wg.Wait()
	pParent, _ := g.parentOf("p")
	qParent, _ := g.parentOf("q")
	if pParent != "root" && qParent != "root" {
		t.Fatalf("cycle: p under %s, q under %s (%v)", pParent, qParent, bodies)
	}
}

func TestPropositionReorganizeRollsBack(t *testing.T) {
	g := newGateTree(t, "Rollback")
	tIssue := g.backingIssue("t")
	g.branchFor("t", "root", "SUBSET", tIssue)
	g.branch("s", "root", "SUBSET")
	g.branch("child", "s", "AND")
	g.f.Exec(t, "INSERT INTO node_messages (workspace_id, project_id, node_id, role, content) VALUES ($1,$2,$3,'user','kept')", testWorkspaceID, g.project, g.ids["s"])
	// Fail the last write of the transaction, after children, history and the issue moved.
	fn := fmt.Sprintf("reorg_fail_%d", len(g.project))
	g.f.Exec(t, `CREATE OR REPLACE FUNCTION `+fn+`() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN IF NEW.project_id = '`+g.project+`' AND NEW.tag = 'demoted' THEN RAISE EXCEPTION 'injected failure'; END IF; RETURN NEW; END $$`)
	g.f.Exec(t, `CREATE TRIGGER `+fn+` BEFORE INSERT ON node_messages FOR EACH ROW EXECUTE FUNCTION `+fn+`()`)
	t.Cleanup(func() {
		g.f.Exec(t, `DROP TRIGGER IF EXISTS `+fn+` ON node_messages`)
		g.f.Exec(t, `DROP FUNCTION IF EXISTS `+fn+`()`)
	})
	g.syncIssueCounter()
	issuesBefore := g.count("SELECT count(*) FROM issue WHERE project_id=$1", g.project)
	g.reorganize("demote", "s", "t", "", 500)
	if p, rel := g.parentOf("child"); p != "s" || rel != "AND" {
		t.Fatalf("child left under %s/%s", p, rel)
	}
	for query, want := range map[string]int{
		"SELECT count(*) FROM proposition_node_redirects WHERE project_id=$1":    0,
		"SELECT count(*) FROM node_messages WHERE node_id=$2 AND content='kept'": 1,
		"SELECT count(*) FROM logic_gates WHERE parent_node_id=$2":               1,
		"SELECT count(*) FROM issue WHERE project_id=$1":                         issuesBefore,
	} {
		if got := g.count(query, g.project, g.ids["s"]); got != want {
			t.Errorf("%s = %d, want %d", query, got, want)
		}
	}
	g.f.Exec(t, `DROP TRIGGER IF EXISTS `+fn+` ON node_messages`)
	g.syncIssueCounter()
	out := g.reorganize("demote", "s", "t", "", 200)
	if out.IssueID != nil {
		t.Cleanup(func() { cleanupTestIssue(t, *out.IssueID) })
	}
}
