package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestResearchDefaultNodeManager(t *testing.T) {
	g := newGateTree(t, "Default node manager")
	g.branch("override", "root", "AND")
	g.branch("after-clear", "root", "AND")
	g.branch("existing", "root", "AND")
	other := g.f.Agent(t, "Explicit node manager", g.runtime)
	var saved struct {
		Default *string `json:"default_node_manager_agent_id"`
	}
	propositionRequest(t, "PUT", g.base, testWorkspaceID, `{"default_node_manager_agent_id":"`+g.agent+`"}`, 200, &saved)
	if saved.Default == nil || *saved.Default != g.agent {
		t.Fatalf("default node manager = %+v", saved)
	}
	propositionRequest(t, "PUT", g.base, testWorkspaceID, `{"title":"Renamed research project"}`, 200, &saved)
	if saved.Default == nil || *saved.Default != g.agent {
		t.Fatalf("project update lost the default node manager: %+v", saved)
	}

	queries := db.New(testPool)
	launch := func(node, body, wantAgent string) {
		t.Helper()
		var launched struct {
			Node   db.PropositionNode `json:"node"`
			TaskID string             `json:"task_id"`
		}
		propositionRequest(t, "POST", g.base+"/nodes/"+g.ids[node]+"/runs", testWorkspaceID, body, 201, &launched)
		t.Cleanup(func() { cleanupTestIssue(t, launched.Node.IssueID.String()) })
		task, err := queries.GetAgentTask(t.Context(), util.MustParseUUID(launched.TaskID))
		if err != nil || task.AgentID.String() != wantAgent {
			t.Fatalf("launch on %s picked %s, want %s (%v)", node, task.AgentID, wantAgent, err)
		}
	}
	launch("root", "{}", g.agent)
	launch("override", `{"agent_id":"`+other+`"}`, other)
	existing := g.f.Issue(t, "Existing assignment", testutil.Cols{
		"project_id": g.project, "assignee_id": other, "assignee_type": "agent",
	})
	launch("existing", `{"issue_id":"`+existing+`"}`, other)

	propositionRequest(t, "PUT", g.base, testWorkspaceID, `{"default_node_manager_agent_id":null}`, 200, &saved)
	if saved.Default != nil {
		t.Fatalf("default node manager was not cleared: %+v", saved)
	}
	propositionRequest(t, "POST", g.base+"/nodes/"+g.ids["after-clear"]+"/runs", testWorkspaceID, "{}", 409, nil)
}

func TestResearchAgentConsensusAndSync(t *testing.T) {
	g := newGateTree(t, "Agent-led research")
	node := g.ids["root"]
	request := researchTaskHTTP(t, g, g.run("root"), g.agent)
	var entry struct {
		ID     string
		Source string `json:"source_node_id"`
	}
	request("POST", "/consensus", `{"entity_type":"LEMMA","title":"Estimate","source_node_id":"`+node+`","summary":"Bounded."}`, 201, &entry)
	if entry.ID == "" || entry.Source != node {
		t.Fatalf("missing provenance: %+v", entry)
	}
	var pool struct{ Entities []struct{ ID string } }
	request("GET", "/consensus", "", 200, &pool)
	var saved struct{ Summary string }
	request("GET", "/consensus/"+entry.ID, "", 200, &saved)
	if len(pool.Entities) != 1 || pool.Entities[0].ID != entry.ID || saved.Summary != "Bounded." {
		t.Fatal("agent could not recover saved consensus evidence")
	}
	var local, selected, mirror, retry db.NodeMessage
	request("POST", "/steer", `{"node_id":"`+node+`","content":"Working"}`, 201, &local)
	request("POST", "/steer", `{"node_id":"`+node+`","content":"Verified"}`, 201, &selected)
	share := `{"node_id":"` + node + `","source_message_id":"` + selected.ID.String() + `","sync_to_main":true}`
	request("POST", "/steer", share, 201, &mirror)
	request("POST", "/steer", share, 201, &retry)
	var main []db.NodeMessage
	request("GET", "/messages", "", 200, &main)
	if len(main) != 1 || main[0].ID != mirror.ID || retry.ID != mirror.ID || main[0].Content != "Verified" || main[0].SourceNodeID.String() != node {
		t.Fatalf("unexpected Main Agent messages: %+v", main)
	}
}

func TestResearchNodeRunFromTaskCredential(t *testing.T) {
	g := newGateTree(t, "Task credential")
	ctx := t.Context()
	caller := g.f.Agent(t, "Delegating agent", g.runtime)
	originator := g.f.User(t, "Research originator", "research-originator@example.test")
	g.f.Member(t, testWorkspaceID, originator, "member")
	parent := g.f.Task(t, caller, testutil.Cols{
		"status": "running", "runtime_id": g.runtime, "originator_user_id": originator, "accountable_user_id": originator,
	})
	call := researchTaskRequest(t, g, parent, caller)
	// Only a manager may add nodes; the delegating agent manages the project.
	call("/nodes/"+g.ids["root"]+"/branches", `{"title":"Unauthorized research","relation_type":"AND"}`, 403, nil)
	g.f.Exec(t, `UPDATE project SET manager_agent_id = $1 WHERE id = $2`, caller, g.project)
	var branch propositionNodeWrite
	call("/nodes/"+g.ids["root"]+"/branches", `{"title":"Delegated research","relation_type":"AND"}`, 201, &branch)
	runPath := "/nodes/" + branch.Node.ID.String() + "/runs"
	body := `{"agent_id":"` + g.agent + `"}`
	// The task token authenticates as the private agent's owner, but its
	// originator is a different member. It cannot borrow the owner's access.
	call(runPath, body, 403, nil)
	g.f.Exec(t, `UPDATE agent SET permission_mode = 'public_to' WHERE id = $1`, g.agent)
	g.f.Exec(t, `INSERT INTO agent_invocation_target (agent_id, target_type, target_id) VALUES ($1, 'member', $2)`, g.agent, originator)
	var launched struct {
		Node   db.PropositionNode `json:"node"`
		TaskID string             `json:"task_id"`
	}
	call(runPath, body, 201, &launched)
	createdIssueID := launched.Node.IssueID.String()
	t.Cleanup(func() {
		cleanupTestIssue(t, createdIssueID)
	})
	call(runPath, body, 409, nil)
	if !launched.Node.IssueID.Valid || launched.Node.Status != "running" {
		t.Fatalf("node is not running with an execution issue: %+v", launched.Node)
	}
	queries := db.New(testPool)
	task, err := queries.GetAgentTask(ctx, util.MustParseUUID(launched.TaskID))
	if err != nil || task.IssueID != launched.Node.IssueID || task.OriginatorUserID.String() != originator || task.DelegatedFromTaskID.String() != parent {
		t.Fatalf("incorrect backing issue or delegation: %+v (%v)", task, err)
	}
	var issues int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM issue WHERE project_id = $1`, g.project).Scan(&issues); err != nil || issues != 1 {
		t.Fatalf("expected one execution issue after retry, got %d (%v)", issues, err)
	}
	g.f.Exec(t, `UPDATE agent_task_queue SET status = 'running', started_at = now() WHERE id = $1`, launched.TaskID)
	if _, err := testAPIHandler.TaskService.CompleteTask(ctx, task.ID, []byte(`{"output":"Derived the lemma."}`), "", "", "", false, "", ""); err != nil {
		t.Fatal(err)
	}
	var messages []db.NodeMessage
	propositionRequest(t, "GET", g.base+"/messages?node_id="+launched.Node.ID.String(), testWorkspaceID, "", 200, &messages)
	if len(messages) != 1 || messages[0].Content != "Derived the lemma." {
		t.Fatalf("node conversation = %+v", messages)
	}
	propositionRequest(t, "POST", "/api/issues", testWorkspaceID, `{"title":"Standalone Research issue","project_id":"`+g.project+`"}`, 409, nil)

	legacyIssue := g.backingIssue("Legacy research issue")
	call("/nodes/"+g.ids["root"]+"/runs", `{"issue_id":"`+legacyIssue+`"}`, 201, &launched)
	if launched.Node.IssueID.String() != legacyIssue {
		t.Fatalf("linked issue = %s, want %s", launched.Node.IssueID.String(), legacyIssue)
	}
	g.f.Exec(t, `UPDATE agent_task_queue SET status = 'running', started_at = now() WHERE id = $1`, launched.TaskID)
	if _, err := testAPIHandler.TaskService.FailTask(ctx, util.MustParseUUID(launched.TaskID), "No valid proof found.", "", "", "", "", false, "", ""); err != nil {
		t.Fatal(err)
	}
	propositionRequest(t, "GET", g.base+"/messages?node_id="+g.ids["root"], testWorkspaceID, "", 200, &messages)
	if len(messages) != 1 || messages[0].Content != "Run failed: No valid proof found." {
		t.Fatalf("failed node conversation = %+v", messages)
	}
}

func TestResearchIssueDoesNotDeliverPersonalInbox(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	queries := db.New(testPool)
	bus := newNotificationBus(t, queries)
	for _, mode := range []string{"research", "development"} {
		t.Run(mode, func(t *testing.T) {
			project := f.Project(t, "Inbox "+mode, testutil.Cols{"mode": mode})
			issue := f.Issue(t, "Inbox "+mode, testutil.Cols{"project_id": project})
			t.Cleanup(func() { cleanupInboxForIssue(t, issue) })
			addTestSubscriber(t, issue, "member", testUserID, "creator")
			bus.Publish(events.Event{
				Type: protocol.EventTaskFailed, WorkspaceID: testWorkspaceID,
				Payload: map[string]any{"issue_id": issue},
			})
			var delivered bool
			for _, item := range inboxItemsForRecipient(t, queries, testUserID) {
				delivered = delivered || (item.IssueID.String() == issue && item.Type == "task_failed")
			}
			if delivered != (mode == "development") {
				t.Fatalf("personal task failure delivered = %t in %s", delivered, mode)
			}
		})
	}
}

func researchTaskRequest(t *testing.T, g *gateTree, parent, caller string) func(string, string, int, any) {
	t.Helper()
	request := researchTaskHTTP(t, g, parent, caller)
	return func(path, body string, want int, result any) {
		t.Helper()
		request(http.MethodPost, path, body, want, result)
	}
}

func researchTaskHTTP(t *testing.T, g *gateTree, parent, caller string) func(string, string, string, int, any) {
	t.Helper()
	request := researchTaskAPI(t, g, parent, caller)
	return func(method, path, body string, want int, result any) {
		t.Helper()
		request(method, g.base+path, body, want, result)
	}
}

func researchTaskAPI(t *testing.T, g *gateTree, parent, caller string) func(string, string, string, int, any) {
	t.Helper()
	ctx := t.Context()
	token, err := auth.GenerateAgentTaskToken()
	if err != nil {
		t.Fatal(err)
	}
	g.f.Insert(t, "task_token", testutil.Cols{
		"token_hash": auth.HashToken(token), "task_id": parent, "agent_id": caller,
		"workspace_id": testWorkspaceID, "user_id": testUserID, "expires_at": time.Now().Add(time.Hour),
	})
	return func(method, path, body string, want int, result any) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, testServer.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := testServer.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != want {
			body, _ := io.ReadAll(resp.Body)
			t.Fatalf("%s: status %d, want %d: %s", path, resp.StatusCode, want, body)
		}
		if result != nil {
			if err := json.NewDecoder(resp.Body).Decode(result); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestResearchPersonalDaemonDelegation(t *testing.T) {
	g := newGateTree(t, "Personal research")
	const daemon = "personal-daemon"
	src := g.f.Runtime(t, "Personal caller runtime", testutil.Cols{"runtime_mode": "local", "daemon_id": daemon, "provider": "caller"})
	caller := g.f.Agent(t, "Personal caller", src, testutil.Cols{"runtime_mode": "local"})
	parent := g.f.Task(t, caller, testutil.Cols{"status": "running", "runtime_id": src, "accountable_user_id": testUserID})
	g.f.Exec(t, "UPDATE agent_runtime SET runtime_mode='local', daemon_id=$2 WHERE id=$1", g.runtime, daemon)
	g.f.Exec(t, "UPDATE agent SET runtime_mode='local' WHERE id=$1", g.agent)
	call := researchTaskRequest(t, g, parent, caller)
	path := "/nodes/" + g.ids["root"] + "/runs"
	body := `{"agent_id":"` + g.agent + `"}`
	t.Setenv("MULTICA_RESEARCH_DAEMON_ID", "")
	call(path, body, 403, nil)
	t.Setenv("MULTICA_RESEARCH_DAEMON_ID", daemon)
	g.f.Exec(t, "UPDATE agent_runtime SET daemon_id='another-daemon' WHERE id=$1", g.runtime)
	call(path, body, 403, nil)
	g.f.Exec(t, "UPDATE agent_runtime SET daemon_id=$2 WHERE id=$1", g.runtime, daemon)
	other := g.f.User(t, "Second member", "second-personal@example.test")
	g.f.Member(t, testWorkspaceID, other, "member")
	call(path, body, 403, nil)
	g.f.Exec(t, "DELETE FROM member WHERE workspace_id=$1 AND user_id=$2", testWorkspaceID, other)
	// Workspace settings override the server environment fallback.
	g.f.Exec(t, `UPDATE workspace SET settings='{}'::jsonb WHERE id=$1`, testWorkspaceID)
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `UPDATE workspace SET settings='{}'::jsonb WHERE id=$1`, testWorkspaceID)
	})
	g.f.Exec(t, `UPDATE workspace SET settings='{"features":{"research":{"personal_daemon_id":"different-daemon"}}}'::jsonb WHERE id=$1`, testWorkspaceID)
	call(path, body, 403, nil)
	g.f.Exec(t, `UPDATE workspace SET settings='{"features":{"research":{"personal_daemon_id":"personal-daemon"}}}'::jsonb WHERE id=$1`, testWorkspaceID)
	g.f.Exec(t, "UPDATE project SET mode='development' WHERE id=$1", g.project)
	call(path, body, 409, nil)
	g.f.Exec(t, "UPDATE project SET mode='research' WHERE id=$1", g.project)
	var launched struct {
		Node   db.PropositionNode `json:"node"`
		TaskID string             `json:"task_id"`
	}
	call(path, body, 201, &launched)
	t.Cleanup(func() { cleanupTestIssue(t, launched.Node.IssueID.String()) })
	task, err := db.New(testPool).GetAgentTask(t.Context(), util.MustParseUUID(launched.TaskID))
	if err != nil || task.OriginatorUserID.Valid || task.DelegatedFromTaskID.String() != parent || task.AccountableUserID.String() != testUserID || task.AgentID.String() != g.agent {
		t.Fatalf("personal delegation lost its provenance: %+v (%v)", task, err)
	}
}

func TestResearchAgentProjectAccess(t *testing.T) {
	g := newGateTree(t, "Agent project access")
	request := researchTaskHTTP(t, g, g.run("root"), g.agent)
	request("GET", "/files", "", 200, nil)
	request("PATCH", "/nodes/"+g.ids["root"]+"/summary", `{"summary_base":"","summary":"Edited"}`, 200, nil)
	request("PATCH", "/nodes/"+g.ids["root"]+"/summary", `{"summary_base":"","summary":"Stale"}`, 409, nil)
	request("POST", "/consensus", `{"entity_type":"LEMMA","title":"Boundary estimate","source_node_id":"`+g.ids["root"]+`","summary":"Verified for positive inputs."}`, 201, nil)
	request("GET", "/reports", "", 200, nil)
	request("PUT", "/reports/schedule", `{"hours":24}`, 200, nil)
	request("POST", "/reports", `{"kind":"status","base_version":0}`, 200, nil)
	request("POST", "/reports", `{"kind":"status","base_version":0}`, 409, nil)
	var snapshot struct {
		Nodes     []struct{ Summary string }
		Consensus []struct{ Source, Summary string }
	}
	request("GET", "/reports/status/1", "", 200, &snapshot)
	if len(snapshot.Nodes) != 1 || snapshot.Nodes[0].Summary != "Edited" {
		t.Fatal("missing saved summary")
	}
	if len(snapshot.Consensus) != 1 || snapshot.Consensus[0].Source != g.ids["root"] || snapshot.Consensus[0].Summary != "Verified for positive inputs." {
		t.Fatal("missing consensus evidence or provenance in status report")
	}
	request("PUT", "/reports/schedule", `{"hours":0}`, 200, nil)
}
