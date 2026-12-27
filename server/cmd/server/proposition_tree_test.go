package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type propositionNodeWrite struct {
	Node db.PropositionNode
	Gate *db.LogicGate
}

func propositionRequest(t *testing.T, method, path, workspaceID, body string, want int, result any) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, testServer.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("X-Workspace-ID", workspaceID)
	if strings.HasPrefix(path, "/api/daemon/") {
		req.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityTreeV1)
	}
	resp, err := testServer.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != want {
		content, _ := io.ReadAll(resp.Body)
		t.Fatalf("%s %s = %d, want %d: %s", method, path, resp.StatusCode, want, content)
	}
	if result != nil {
		if err := json.NewDecoder(resp.Body).Decode(result); err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
	}
}

func TestPropositionSummary(t *testing.T) {
	g := newGateTree(t, "Markdown overview")
	issue := g.backingIssue("Original issue")
	g.branchFor("child", "root", "OR", issue)
	g.conclude("child", "proved", 200)
	path := "/nodes/" + g.ids["child"] + "/summary"
	save := `{"summary_base":"","summary":"## Proof\n\n**Verified**"}`
	other := newGateTree(t, "Other project")
	propositionRequest(t, "PATCH", other.base+path, testWorkspaceID, save, 404, nil)
	for _, body := range []string{`{}`, `{"summary":"missing base"}`, `{"summary_base":"","summary":"\u0000"}`, `{"summary_base":"","summary":"` + strings.Repeat("界", 11000) + `"}`} {
		propositionRequest(t, "PATCH", g.base+path, testWorkspaceID, body, 400, nil)
	}
	for range 2 {
		propositionRequest(t, "PATCH", g.base+path, testWorkspaceID, save, 200, nil)
	}
	propositionRequest(t, "PATCH", g.base+path, testWorkspaceID, `{"summary_base":"","summary":"stale edit"}`, 409, nil)
	var tree struct{ Nodes []db.PropositionNode }
	propositionRequest(t, "GET", g.base+"/tree", testWorkspaceID, "", 200, &tree)
	if len(tree.Nodes) != 2 || tree.Nodes[1].Summary != "## Proof\n\n**Verified**" || tree.Nodes[1].Status != "proved" || tree.Nodes[1].IssueID.String() != issue {
		t.Fatalf("unexpected saved tree: %+v", tree)
	}
}

func TestPropositionTreeAPI(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	project := f.Project(t, "Proposition API", testutil.Cols{"mode": "research"})
	otherProject := f.Project(t, "Independent tree", testutil.Cols{"mode": "research"})
	foreignWorkspace := f.Workspace(t, "External workspace", "propositions-external")
	foreignProject := f.Project(t, "External tree", testutil.Cols{"mode": "research", "workspace_id": foreignWorkspace})
	base := "/api/projects/" + project
	call := func(method, suffix, body string, want int, result any) {
		t.Helper()
		propositionRequest(t, method, base+suffix, testWorkspaceID, body, want, result)
	}
	cleanupPropositionProject(t, project)

	var empty struct {
		Nodes []db.PropositionNode
		Gates []db.LogicGate
	}
	call("GET", "/tree", "", 200, &empty)
	if empty.Nodes == nil || empty.Gates == nil || len(empty.Nodes)+len(empty.Gates) != 0 {
		t.Fatalf("empty tree must contain empty arrays: %+v", empty)
	}
	for _, badProject := range []struct {
		id   string
		want int
	}{{"invalid", 400}, {foreignProject, 404}} {
		propositionRequest(t, "GET", "/api/projects/"+badProject.id+"/tree", testWorkspaceID, "", badProject.want, nil)
		propositionRequest(t, "POST", "/api/projects/"+badProject.id+"/nodes", testWorkspaceID, `{"title":"Root"}`, badProject.want, nil)
	}
	propositionRequest(t, "GET", "/api/projects/"+foreignProject+"/tree", foreignWorkspace, "", 404, nil)

	for _, body := range []string{
		`{"title":" "}`, `{"title":"nul\u0000"}`, `{"title":"root","relation_type":"AND"}`,
		`{"title":"root","workspace_id":"override"}`, `{"title":"root"} {}`,
	} {
		call("POST", "/nodes", body, 400, nil)
	}
	var root propositionNodeWrite
	call("POST", "/nodes", `{"title":"  Claim  ","summary":"Root context"}`, 201, &root)
	if root.Node.Title != "Claim" || root.Node.RelationType != "ROOT" || root.Node.ParentNodeID.Valid || root.Gate != nil {
		t.Fatalf("unexpected root: %+v", root)
	}
	rootID := root.Node.ID.String()
	branchPath := "/nodes/" + rootID + "/branches"
	call("POST", "/nodes/invalid/branches", `{"title":"Child","relation_type":"AND"}`, 400, nil)
	call("POST", branchPath, `{"title":"Child","relation_type":"ROOT"}`, 400, nil)
	propositionRequest(t, "POST", "/api/projects/"+otherProject+branchPath, testWorkspaceID, `{"title":"Child","relation_type":"AND"}`, 404, nil)

	var child, sibling, orBranch propositionNodeWrite
	call("POST", branchPath, `{"title":"First premise","relation_type":"AND"}`, 201, &child)
	call("POST", branchPath, `{"title":"Second premise","relation_type":"AND"}`, 201, &sibling)
	call("POST", branchPath, `{"title":"Alternative","relation_type":"OR"}`, 201, &orBranch)
	if child.Gate == nil || sibling.Gate == nil || orBranch.Gate == nil ||
		child.Gate.ID != sibling.Gate.ID || child.Gate.ID == orBranch.Gate.ID ||
		child.Node.GateID != child.Gate.ID || child.Node.ParentNodeID != root.Node.ID {
		t.Fatalf("wrong grouping of branch gates: %+v %+v %+v", child, sibling, orBranch)
	}
	childID := child.Node.ID.String()
	statusPath := "/nodes/" + childID + "/status"
	call("PATCH", "/nodes/invalid/status", `{"status":"proved"}`, 400, nil)
	call("PATCH", statusPath, `{"status":"done"}`, 400, nil)
	call("PATCH", statusPath, `{"status":false}`, 400, nil)
	propositionRequest(t, "PATCH", "/api/projects/"+otherProject+statusPath, testWorkspaceID, `{"status":"proved"}`, 404, nil)
	var proved, repeated, refuted db.PropositionNode
	call("PATCH", statusPath, `{"status":"proved"}`, 200, &proved)
	call("PATCH", statusPath, `{"status":"proved"}`, 200, &repeated)
	call("PATCH", statusPath, `{"status":"refuted"}`, 409, nil)
	call("PATCH", "/nodes/"+sibling.Node.ID.String()+"/status", `{"status":"refuted"}`, 200, &refuted)
	f.Exec(t, "UPDATE proposition_nodes SET status = 'pruned' WHERE id = $1", orBranch.Node.ID.String())
	call("PATCH", "/nodes/"+orBranch.Node.ID.String()+"/status", `{"status":"proved"}`, 409, nil)
	// GET /tree computes the Front live (ISS-06) instead of echoing the stored
	// flags: a hand-set flag must not show.
	f.Exec(t, "UPDATE proposition_nodes SET is_active_front = true, is_critical = true WHERE id = $1", rootID)
	if proved.Status != "proved" || refuted.Status != "refuted" || proved.UpdatedAt != repeated.UpdatedAt {
		t.Fatalf("unexpected conclusion results: %+v %+v %+v", proved, repeated, refuted)
	}
	var tree struct {
		Nodes    []db.PropositionNode
		Gates    []db.LogicGate
		Front    []string `json:"front_node_ids"`
		Critical []string `json:"critical_node_ids"`
		Stats    struct{ Total, Proved, Refuted, Pruned int }
	}
	call("GET", "/tree", "", 200, &tree)
	if len(tree.Nodes) != 4 || len(tree.Gates) != 2 || tree.Stats.Total != 4 ||
		tree.Stats.Proved != 1 || tree.Stats.Refuted != 1 || tree.Stats.Pruned != 1 ||
		len(tree.Front) != 0 || len(tree.Critical) != 0 {
		t.Fatalf("wrong tree snapshot: %+v", tree)
	}

	matchScope := func(suffix string, want ...string) {
		t.Helper()
		var messages []db.NodeMessage
		call("GET", "/messages"+suffix, "", 200, &messages)
		var content []string
		for _, message := range messages {
			if message.Role != "user" {
				t.Fatalf("unexpected message role: %s", message.Role)
			}
			content = append(content, message.Content)
		}
		if messages == nil || strings.Join(content, "|") != strings.Join(want, "|") {
			t.Fatalf("messages for %q = %q, want %q", suffix, content, want)
		}
	}
	call("GET", "/messages?node_id=invalid", "", 400, nil)
	propositionRequest(t, "GET", "/api/projects/"+otherProject+"/messages?node_id="+childID, testWorkspaceID, "", 404, nil)
	propositionRequest(t, "POST", "/api/projects/"+otherProject+"/steer", testWorkspaceID, fmt.Sprintf(`{"node_id":%q,"content":"wrong project"}`, childID), 404, nil)
	call("POST", "/steer", `{"content":" "}`, 400, nil)
	call("POST", "/steer", `{"content":"x","node_id":"invalid"}`, 400, nil)
	call("POST", "/steer", `{"content":"x","sync_to_main":true}`, 400, nil)
	call("POST", "/steer", `{"content":"x","role":"system"}`, 400, nil)
	call("POST", "/steer", `{"content":"global"}`, 201, nil)
	call("POST", "/steer", fmt.Sprintf(`{"node_id":%q,"content":"branch only"}`, childID), 201, nil)
	messageID := uuid.NewString()
	steer := fmt.Sprintf(`{"message_id":%q,"node_id":%q,"content":"retryable branch instruction"}`, messageID, childID)
	var original, replay db.NodeMessage
	call("POST", "/steer", steer, 201, &original)
	call("POST", "/steer", steer, 201, &replay)
	if original.ID.String() != messageID || replay.ID != original.ID || replay.CreatedAt != original.CreatedAt {
		t.Fatalf("steer replay created a different message: original %+v, replay %+v", original, replay)
	}
	call("POST", "/steer", fmt.Sprintf(`{"message_id":%q,"node_id":%q,"content":"retryable branch instruction"}`, messageID, sibling.Node.ID.String()), 409, nil)
	call("POST", "/steer", fmt.Sprintf(`{"message_id":%q,"node_id":%q,"content":"changed instruction"}`, messageID, childID), 409, nil)
	call("POST", "/steer", fmt.Sprintf(`{"message_id":%q,"content":"retryable branch instruction"}`, messageID), 409, nil)
	matchScope("", "global")
	matchScope("?node_id="+childID, "branch only", "retryable branch instruction")
	matchScope("?node_id=" + sibling.Node.ID.String())
	var shared db.NodeMessage
	call("POST", "/steer", fmt.Sprintf(`{"node_id":%q,"content":"shared result","sync_to_main":true}`, childID), 201, &shared)
	if !shared.SyncedToMain || shared.NodeID != child.Node.ID {
		t.Fatalf("wrong synced message: %+v", shared)
	}
	matchScope("", "global", "shared result")
	matchScope("?node_id="+childID, "branch only", "retryable branch instruction", "shared result")
	matchScope("?node_id=" + sibling.Node.ID.String())

	call("DELETE", "", "", 204, nil)
	call("GET", "/tree", "", 404, nil)
	assertPropositionStorageEmpty(t, "project_id", project)
}

func TestPropositionScopedSaveRetryAfterSync(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	project := f.Project(t, "Retrying a synced result save", testutil.Cols{"mode": "research"})
	cleanupPropositionProject(t, project)
	agent := f.Agent(t, "Result author", "")
	task := f.Task(t, agent, testutil.Cols{"status": "completed", "completed_at": time.Now()})
	base := "/api/projects/" + project
	var root propositionNodeWrite
	propositionRequest(t, "POST", base+"/nodes", testWorkspaceID, `{"title":"Source node"}`, 201, &root)
	nodeID := root.Node.ID.String()
	messageID := uuid.NewString()
	const result = "The estimate holds."
	save := map[string]any{"message_id": messageID, "node_id": nodeID, "content": result, "sync_to_main": false}
	saveAsAgent := func(want int) *testutil.Response {
		t.Helper()
		req := testutil.JSONRequest("POST", base+"/steer", save)
		testutil.WithHeaders(req, "Authorization", "Bearer "+testToken, "X-Workspace-ID", testWorkspaceID,
			"X-Agent-ID", agent, "X-Task-ID", task)
		return testutil.Call(t, testServer.Config.Handler.ServeHTTP, req).Want(want)
	}
	var original, mirror, replay db.NodeMessage
	saveAsAgent(201).JSON(&original)
	if original.ID.String() != messageID || original.Role != "agent" || original.SyncedToMain {
		t.Fatalf("original saved reply: %+v", original)
	}
	sync := fmt.Sprintf(`{"node_id":%q,"source_message_id":%q,"sync_to_main":true}`, nodeID, messageID)
	propositionRequest(t, "POST", base+"/steer", testWorkspaceID, sync, 201, &mirror)
	saveAsAgent(201).JSON(&replay)
	if replay.ID != original.ID || replay.CreatedAt != original.CreatedAt || !replay.SyncedToMain {
		t.Fatalf("retry must return the original reply with its current sync state: original %+v, reply %+v", original, replay)
	}
	save["sync_to_main"] = true
	saveAsAgent(409)
	save["sync_to_main"] = false
	save["content"] = "A changed estimate."
	saveAsAgent(409)
	var main []db.NodeMessage
	propositionRequest(t, "GET", base+"/messages", testWorkspaceID, "", 200, &main)
	if len(main) != 1 || main[0].ID != mirror.ID || main[0].SourceNodeID != root.Node.ID || main[0].Content != result {
		t.Fatalf("expected exactly one attributed mirror: %+v", main)
	}

	// Both source replies use identical text and come from the same node.
	immediateID := uuid.NewString()
	save["message_id"] = immediateID
	save["content"] = result
	save["sync_to_main"] = true
	saveAsAgent(201)
	propositionRequest(t, "GET", base+"/messages", testWorkspaceID, "", 200, &main)
	if len(main) != 2 || main[0].ID != mirror.ID || main[1].ID == mirror.ID ||
		main[1].SourceNodeID != root.Node.ID || main[1].Content != result {
		t.Fatalf("expected distinct attributed mirrors for the two source replies: %+v", main)
	}
	immediateMirror := main[1]
	immediateSync := fmt.Sprintf(`{"node_id":%q,"source_message_id":%q,"sync_to_main":true}`, nodeID, immediateID)
	for _, attempt := range []string{"first explicit sync", "explicit sync retry"} {
		var explicit db.NodeMessage
		propositionRequest(t, "POST", base+"/steer", testWorkspaceID, immediateSync, 201, &explicit)
		propositionRequest(t, "GET", base+"/messages", testWorkspaceID, "", 200, &main)
		if explicit.ID != immediateMirror.ID || len(main) != 2 || main[0].ID != mirror.ID ||
			main[1].ID != immediateMirror.ID || explicit.SourceNodeID != root.Node.ID || explicit.Content != result ||
			explicit.ActorUserID.String() != testUserID || main[1].ActorUserID != explicit.ActorUserID {
			t.Fatalf("%s must return the existing mirror %s and keep both originals: response %+v, history %+v",
				attempt, immediateMirror.ID, explicit, main)
		}
	}
	saveAsAgent(201).JSON(&replay)
	if replay.ID.String() != immediateID {
		t.Fatalf("expected original already-synced reply, got %+v", replay)
	}
	save["sync_to_main"] = false
	saveAsAgent(409)
}

func TestPropositionLegacySaveTimeMirrors(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	project := f.Project(t, "Legacy result mirrors", testutil.Cols{"mode": "research"})
	cleanupPropositionProject(t, project)
	agent := f.Agent(t, "Legacy result author", "")
	task := f.Task(t, agent, testutil.Cols{"status": "completed", "completed_at": time.Now()})
	base := "/api/projects/" + project
	var root propositionNodeWrite
	propositionRequest(t, "POST", base+"/nodes", testWorkspaceID, `{"title":"Source node"}`, 201, &root)
	nodeID := root.Node.ID.String()

	var sources []db.NodeMessage
	for _, content := range []string{"Unique legacy result", "Repeated legacy result", "Repeated legacy result"} {
		req := testutil.JSONRequest("POST", base+"/steer", map[string]any{
			"message_id": uuid.NewString(), "node_id": nodeID, "content": content, "sync_to_main": true,
		})
		testutil.WithHeaders(req, "Authorization", "Bearer "+testToken, "X-Workspace-ID", testWorkspaceID,
			"X-Agent-ID", agent, "X-Task-ID", task)
		var source db.NodeMessage
		testutil.Call(t, testServer.Config.Handler.ServeHTTP, req).Want(201).JSON(&source)
		sources = append(sources, source)
	}
	// ISS-03 wrote these same source/mirror pairs under the project lock without a tag.
	f.Exec(t, "UPDATE node_messages SET tag = '' WHERE project_id = $1 AND source_node_id = $2", project, nodeID)
	var original []db.NodeMessage
	propositionRequest(t, "GET", base+"/messages", testWorkspaceID, "", 200, &original)
	if len(original) != len(sources) {
		t.Fatalf("expected one legacy mirror per source: %+v", original)
	}
	// Confirm the identical pair in reverse order to rule out selecting the
	// first unclaimed mirror with matching text.
	for _, i := range []int{0, 2, 1, 2} {
		var confirmed db.NodeMessage
		propositionRequest(t, "POST", base+"/steer", testWorkspaceID,
			fmt.Sprintf(`{"node_id":%q,"source_message_id":%q,"sync_to_main":true}`, nodeID, sources[i].ID.String()), 201, &confirmed)
		if confirmed.ID != original[i].ID || confirmed.CreatedAt != original[i].CreatedAt ||
			confirmed.Content != original[i].Content || confirmed.SourceNodeID != root.Node.ID ||
			confirmed.ActorUserID.String() != testUserID || !strings.Contains(confirmed.Tag, sources[i].ID.String()) {
			t.Fatalf("source %s must reuse legacy mirror %s, got %+v", sources[i].ID, original[i].ID, confirmed)
		}
	}
	var history []db.NodeMessage
	propositionRequest(t, "GET", base+"/messages", testWorkspaceID, "", 200, &history)
	if len(history) != len(original) {
		t.Fatalf("legacy sync changed the number of visible entries: %+v", history)
	}
	for i, entry := range history {
		if entry.ID != original[i].ID {
			t.Fatalf("legacy history changed position %d from %s to %s", i, original[i].ID, entry.ID)
		}
	}
}

func cleanupPropositionProject(t *testing.T, project string) {
	t.Helper()
	t.Cleanup(func() {
		err := db.New(testPool).DeletePropositionTreeByProject(context.Background(), db.DeletePropositionTreeByProjectParams{
			WorkspaceID: util.MustParseUUID(testWorkspaceID),
			ProjectID:   util.MustParseUUID(project),
		})
		if err != nil {
			t.Errorf("clean up proposition fixtures: %v", err)
		}
	})
}

func TestPropositionConcurrentGateCreation(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	project := f.Project(t, "Concurrent branches", testutil.Cols{"mode": "research"})
	cleanupPropositionProject(t, project)
	base := "/api/projects/" + project
	var root propositionNodeWrite
	propositionRequest(t, "POST", base+"/nodes", testWorkspaceID, `{"title":"Root"}`, 201, &root)
	path := base + "/nodes/" + root.Node.ID.String() + "/branches"
	t.Run("concurrent branches", func(t *testing.T) {
		for i := range 8 {
			t.Run(fmt.Sprint(i), func(t *testing.T) {
				t.Parallel()
				propositionRequest(t, "POST", path, testWorkspaceID, `{"title":"Counterexample","relation_type":"REFUTATION"}`, 201, nil)
			})
		}
	})
	var tree struct {
		Nodes []db.PropositionNode
		Gates []db.LogicGate
	}
	propositionRequest(t, "GET", base+"/tree", testWorkspaceID, "", 200, &tree)
	if len(tree.Nodes) != 9 || len(tree.Gates) != 1 {
		t.Fatalf("concurrent branch writes produced %d nodes and %d gates", len(tree.Nodes), len(tree.Gates))
	}
	for _, node := range tree.Nodes {
		if node.ID != root.Node.ID && node.GateID != tree.Gates[0].ID {
			t.Fatalf("node %s references a different gate", node.ID)
		}
	}
}

func assertPropositionStorageEmpty(t *testing.T, column, id string) {
	t.Helper()
	for _, table := range []string{"proposition_nodes", "logic_gates", "node_messages", "proposition_node_runs"} {
		var count int
		if err := testPool.QueryRow(t.Context(), "SELECT count(*) FROM "+table+" WHERE "+column+" = $1", id).Scan(&count); err != nil || count != 0 {
			t.Fatalf("remaining %s rows for %s: count %d, error %v", table, id, count, err)
		}
	}
}

func TestPropositionWorkspaceDeletion(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	workspace := f.Workspace(t, "Proposition cleanup", "propositions-cleanup")
	f.Member(t, workspace, testUserID, "owner")
	project := f.Project(t, "Proposition cleanup", testutil.Cols{"mode": "research", "workspace_id": workspace})
	base := "/api/projects/" + project
	var root propositionNodeWrite
	propositionRequest(t, "POST", base+"/nodes", workspace, `{"title":"Root"}`, 201, &root)
	propositionRequest(t, "POST", base+"/nodes/"+root.Node.ID.String()+"/branches", workspace, `{"title":"Branch","relation_type":"SUBSET"}`, 201, nil)
	propositionRequest(t, "POST", base+"/steer", workspace, `{"content":"main message"}`, 201, nil)
	runID := uuid.NewString()
	f.InsertNoID(t, "proposition_node_runs", testutil.Cols{
		"workspace_id": workspace, "project_id": project, "node_id": root.Node.ID, "task_id": runID,
	}, "task_id = $1", runID)
	propositionRequest(t, "DELETE", "/api/workspaces/"+workspace, workspace, "", 204, nil)
	assertPropositionStorageEmpty(t, "workspace_id", workspace)
}

func connectPropositionWS(t *testing.T, workspaceID string) *websocket.Conn {
	t.Helper()
	url := "ws" + strings.TrimPrefix(testServer.URL, "http") + "/ws?workspace_id=" + workspaceID
	conn, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	for _, handshake := range []struct{ send, want string }{
		{fmt.Sprintf(`{"type":"auth","payload":{"token":%q}}`, testToken), "auth_ack"},
		// The application pong can only arrive after room registration.
		{`{"type":"ping"}`, "pong"},
	} {
		if err := conn.WriteMessage(websocket.TextMessage, []byte(handshake.send)); err != nil {
			t.Fatal(err)
		}
		var frame struct{ Type string }
		if err := conn.ReadJSON(&frame); err != nil || frame.Type != handshake.want {
			t.Fatalf("WebSocket handshake: got %q, want %q, error %v", frame.Type, handshake.want, err)
		}
	}
	return conn
}

func TestPropositionWebSocketDelivery(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	project := f.Project(t, "Proposition WebSocket", testutil.Cols{"mode": "research"})
	base := "/api/projects/" + project
	cleanupPropositionProject(t, project)
	other := f.Workspace(t, "Unrelated WebSocket room", "propositions-realtime-other")
	f.Member(t, other, testUserID, "owner")
	unrelatedConn := connectPropositionWS(t, other)
	conn := connectPropositionWS(t, testWorkspaceID)
	receive := func(start time.Time, event, nodeID, status string) {
		t.Helper()
		if err := conn.SetReadDeadline(start.Add(200 * time.Millisecond)); err != nil {
			t.Fatal(err)
		}
		var frame struct {
			Type    string
			Payload struct {
				ProjectID string `json:"project_id"`
				NodeID    string `json:"node_id"`
				Status    string
			}
		}
		if err := conn.ReadJSON(&frame); err != nil {
			t.Fatalf("receiving %s: %v", event, err)
		}
		elapsed := time.Since(start)
		if elapsed > 200*time.Millisecond {
			t.Fatalf("%s delivered in %s, need <=200ms", event, elapsed)
		}
		if frame.Type != event || frame.Payload.ProjectID != project || frame.Payload.NodeID != nodeID || frame.Payload.Status != status {
			t.Fatalf("wrong event: %+v", frame)
		}
		t.Logf("%s %s delivered in %s", event, status, elapsed)
	}
	start := time.Now()
	var root propositionNodeWrite
	propositionRequest(t, "POST", base+"/nodes", testWorkspaceID, `{"title":"Root"}`, 201, &root)
	rootID := root.Node.ID.String()
	receive(start, protocol.EventTreeNodeUpdated, rootID, "pending")
	start = time.Now()
	propositionRequest(t, "PATCH", base+"/nodes/"+rootID+"/status", testWorkspaceID, `{"status":"proved"}`, 200, nil)
	receive(start, protocol.EventTreeNodeUpdated, rootID, "proved")
	start = time.Now()
	propositionRequest(t, "POST", base+"/steer", testWorkspaceID, `{"content":"global update"}`, 201, nil)
	receive(start, protocol.EventNodeMessageCreated, "", "")
	if err := unrelatedConn.SetReadDeadline(time.Now().Add(200 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if _, message, err := unrelatedConn.ReadMessage(); err == nil {
		t.Fatalf("unexpected traffic in unrelated room: %s", message)
	} else if netErr, ok := err.(net.Error); !ok || !netErr.Timeout() {
		t.Fatalf("waiting for unrelated traffic: %v", err)
	}
}

func TestPropositionSyncedMessageProvenance(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	project := f.Project(t, "Synced message provenance", testutil.Cols{"mode": "research"})
	cleanupPropositionProject(t, project)
	base := "/api/projects/" + project
	call := func(method, suffix, body string, want int, result any) {
		t.Helper()
		propositionRequest(t, method, base+suffix, testWorkspaceID, body, want, result)
	}

	var root, first, second propositionNodeWrite
	call("POST", "/nodes", `{"title":"Root"}`, 201, &root)
	path := "/nodes/" + root.Node.ID.String() + "/branches"
	call("POST", path, `{"title":"First","relation_type":"AND"}`, 201, &first)
	call("POST", path, `{"title":"Second","relation_type":"AND"}`, 201, &second)
	conn := connectPropositionWS(t, testWorkspaceID)

	type message struct {
		ID           string  `json:"id"`
		NodeID       *string `json:"node_id"`
		SourceNodeID *string `json:"source_node_id"`
		Content      string  `json:"content"`
		SyncedToMain bool    `json:"synced_to_main"`
	}
	type event struct {
		Type    string
		Payload struct {
			ProjectID string  `json:"project_id"`
			NodeID    *string `json:"node_id"`
			Message   message `json:"message"`
		}
	}
	const content = "Identical conclusion"
	globalEventIDs := make(map[string]string)
	branchMessageIDs := make(map[string]string)
	for _, branch := range []db.PropositionNode{first.Node, second.Node} {
		nodeID := branch.ID.String()
		var local message
		call("POST", "/steer", fmt.Sprintf(`{"node_id":%q,"content":%q,"sync_to_main":true}`, nodeID, content), 201, &local)
		branchMessageIDs[nodeID] = local.ID

		var localEvent, globalEvent event
		for _, frame := range []*event{&localEvent, &globalEvent} {
			if err := conn.ReadJSON(frame); err != nil {
				t.Fatalf("read message event for branch %s: %v", nodeID, err)
			}
			if frame.Type != protocol.EventNodeMessageCreated || frame.Payload.ProjectID != project ||
				frame.Payload.Message.Content != content || !frame.Payload.Message.SyncedToMain {
				t.Fatalf("unexpected message event: %+v", frame)
			}
		}
		if localEvent.Payload.NodeID == nil || *localEvent.Payload.NodeID != nodeID ||
			localEvent.Payload.Message.ID != local.ID || localEvent.Payload.Message.SourceNodeID != nil {
			t.Fatalf("wrong branch event for %s: %+v", nodeID, localEvent)
		}
		global := globalEvent.Payload.Message
		if globalEvent.Payload.NodeID != nil || global.NodeID != nil || global.ID == "" || global.ID == local.ID ||
			global.SourceNodeID == nil || *global.SourceNodeID != nodeID {
			t.Fatalf("wrong global event for %s: %+v", nodeID, globalEvent)
		}
		globalEventIDs[global.ID] = nodeID
	}

	var history []message
	call("GET", "/messages", "", 200, &history)
	if len(history) != 2 || len(globalEventIDs) != 2 {
		t.Fatalf("expected two global copies in history and events: %+v, %v", history, globalEventIDs)
	}
	for _, row := range history {
		sourceNodeID, ok := globalEventIDs[row.ID]
		if !ok || row.NodeID != nil || row.SourceNodeID == nil || *row.SourceNodeID != sourceNodeID ||
			row.Content != content || !row.SyncedToMain {
			t.Fatalf("global history disagrees with events for message %s: %+v", row.ID, row)
		}
		delete(globalEventIDs, row.ID)
	}
	for nodeID, messageID := range branchMessageIDs {
		var branchHistory []message
		call("GET", "/messages?node_id="+nodeID, "", 200, &branchHistory)
		if len(branchHistory) != 1 || branchHistory[0].ID != messageID ||
			branchHistory[0].NodeID == nil || *branchHistory[0].NodeID != nodeID ||
			branchHistory[0].SourceNodeID != nil || branchHistory[0].Content != content || !branchHistory[0].SyncedToMain {
			t.Fatalf("branch %s should only see its own message: %+v", nodeID, branchHistory)
		}
	}
}

func TestPropositionSteerRuntimeRouting(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	project := f.Project(t, "Steer runtime routing", testutil.Cols{"mode": "research"})
	foreignProject := f.Project(t, "Separate front", testutil.Cols{"mode": "research"})
	cleanupPropositionProject(t, project)
	cleanupPropositionProject(t, foreignProject)
	runtimeID := f.Runtime(t, "Fake proposition runtime")
	worker := f.Agent(t, "Branch worker", runtimeID, testutil.Cols{"max_concurrent_tasks": 4})
	manager := f.Agent(t, "Main agent", runtimeID)
	guest := f.Agent(t, "Guest on the first issue", runtimeID)
	issue := func(title, projectID, assignee string) string {
		return f.Issue(t, title, testutil.Cols{
			"project_id": projectID, "assignee_id": assignee, "assignee_type": "agent",
		})
	}
	firstIssue := issue("First branch run", project, worker)
	secondIssue := issue("Second branch run", project, worker)
	managerIssue := issue("Manager coordination", project, manager)
	t.Cleanup(func() { cleanupInboxForIssue(t, managerIssue) })
	foreignIssue := issue("Other project's front run", foreignProject, worker)
	// Save prior history before any manager is configured.
	propositionRequest(t, "POST", "/api/projects/"+project+"/steer", testWorkspaceID, `{"content":"main opening context"}`, 201, nil)
	f.Exec(t, "UPDATE project SET manager_issue_id = $1, manager_agent_id = $2 WHERE id = $3", managerIssue, manager, project)

	projectCall := func(method, suffix, body string, want int, result any) {
		t.Helper()
		propositionRequest(t, method, "/api/projects/"+project+suffix, testWorkspaceID, body, want, result)
	}
	var root, first, second, foreign propositionNodeWrite
	projectCall("POST", "/nodes", `{"title":"Root"}`, 201, &root)
	path := "/nodes/" + root.Node.ID.String() + "/branches"
	branch := func(title, issueID string) string {
		return fmt.Sprintf(`{"title":%q,"relation_type":"AND","issue_id":%q}`, title, issueID)
	}
	projectCall("POST", path, branch("First", firstIssue), 201, &first)
	projectCall("POST", path, branch("Second", secondIssue), 201, &second)
	projectCall("POST", path, branch("Already bound", firstIssue), 409, nil)
	projectCall("POST", path, branch("Other project", foreignIssue), 404, nil)
	projectCall("POST", path, branch("Manager issue", managerIssue), 409, nil)
	propositionRequest(t, "POST", "/api/projects/"+foreignProject+"/nodes", testWorkspaceID,
		fmt.Sprintf(`{"title":"Foreign front","issue_id":%q}`, foreignIssue), 201, &foreign)
	// ISS-06 computes Front membership. Provide a controlled two-project
	// snapshot here so this replay exercises the Steer recipient selection,
	// and hold the Front service so it does not recompute the snapshot.
	t.Cleanup(testAPIHandler.PropositionFront.Pause())
	f.Exec(t, "UPDATE proposition_nodes SET is_active_front = true WHERE id IN ($1, $2)", first.Node.ID, foreign.Node.ID)

	steer := func(id, nodeID, content string) {
		t.Helper()
		var msg db.NodeMessage
		projectCall("POST", "/steer", fmt.Sprintf(`{"message_id":%q,"node_id":%q,"content":%q}`, id, nodeID, content), 201, &msg)
		if msg.ID.String() != id {
			t.Fatalf("steer returned %s, want %s", msg.ID, id)
		}
	}
	firstNode, secondNode := first.Node.ID.String(), second.Node.ID.String()
	// Save prior history before assigning the leaves. Direct chat would
	// otherwise wake their agents before the explicit launches below.
	f.Exec(t, "UPDATE issue SET assignee_type=NULL, assignee_id=NULL WHERE id IN ($1,$2)", firstIssue, secondIssue)
	firstOpeningMessage := uuid.NewString()
	steer(firstOpeningMessage, firstNode, "first opening context")
	steer(uuid.NewString(), secondNode, "second opening context")

	fakeRun := func(agent, issueID, status string) string {
		t.Helper()
		return f.Task(t, agent, testutil.Cols{"issue_id": issueID, "runtime_id": runtimeID, "status": status})
	}
	launch := func(node db.PropositionNode) string {
		t.Helper()
		var response struct {
			TaskID string             `json:"task_id"`
			Node   db.PropositionNode `json:"node"`
		}
		propositionRequest(t, "POST", "/api/projects/"+node.ProjectID.String()+"/nodes/"+node.ID.String()+"/runs",
			testWorkspaceID, "{}", 201, &response)
		if response.TaskID == "" || response.Node.ID != node.ID || response.Node.Status != "running" || response.Node.IsActiveFront != node.IsActiveFront {
			t.Fatalf("node run launch: %+v", response)
		}
		t.Cleanup(func() {
			f.Exec(t, "DELETE FROM agent_task_queue WHERE id = $1 OR parent_task_id = $1", response.TaskID)
		})
		return response.TaskID
	}
	first.Node.IsActiveFront, foreign.Node.IsActiveFront = true, true
	claimRun := func() (string, []protocol.PropositionHistoryMessage) {
		t.Helper()
		var claim struct {
			Task struct {
				ID      string                               `json:"id"`
				History []protocol.PropositionHistoryMessage `json:"proposition_history"`
			} `json:"task"`
		}
		propositionRequest(t, "POST", "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", testWorkspaceID, "{}", 200, &claim)
		return claim.Task.ID, claim.Task.History
	}
	daemonCall := func(method, runID, suffix, body string, want int, result any) {
		t.Helper()
		propositionRequest(t, method, "/api/daemon/tasks/"+runID+suffix, testWorkspaceID, body, want, result)
	}
	type intervention struct {
		ID      string `json:"id"`
		Kind    string `json:"kind"`
		Content string `json:"content"`
		Status  string `json:"status"`
	}
	poll := func(run string) []intervention {
		t.Helper()
		var response struct {
			Interventions []intervention `json:"interventions"`
		}
		daemonCall("GET", run, "/interventions", "", 200, &response)
		return response.Interventions
	}

	// A regular run of the same agent and issue has no node context. Send
	// the opening message while it is active, before the node run exists.
	unregisteredRun := fakeRun(worker, firstIssue, "queued")
	if run, history := claimRun(); run != unregisteredRun || len(history) != 0 {
		t.Fatalf("unregistered claim %s received node history: %+v", run, history)
	}
	daemonCall("POST", unregisteredRun, "/start", "{}", 200, nil)
	steer(uuid.NewString(), firstNode, "first node follow-up")
	if inputs := poll(unregisteredRun); len(inputs) != 0 {
		t.Fatalf("unregistered run received node inputs: %+v", inputs)
	}
	daemonCall("POST", unregisteredRun, "/complete", `{"output":"Ordinary issue run finished a separate task."}`, 200, nil)

	projectCall("POST", "/nodes/"+firstNode+"/runs", fmt.Sprintf(`{"task_id":%q}`, unregisteredRun), 400, nil)
	otherOwner := f.User(t, "Other private agent owner", "iss03-private-owner@example.com")
	privateAgent := f.Agent(t, "Other private agent", runtimeID, testutil.Cols{"owner_id": otherOwner})
	f.Exec(t, "UPDATE project SET manager_agent_id=$1 WHERE id=$2", privateAgent, project)
	f.Exec(t, "UPDATE issue SET assignee_id=$1 WHERE id=$2", privateAgent, managerIssue)
	projectCall("POST", "/steer", `{"content":"unauthorized question"}`, 403, nil)
	f.Exec(t, "UPDATE project SET manager_agent_id=$1 WHERE id=$2", manager, project)
	f.Exec(t, "UPDATE issue SET assignee_id=$1 WHERE id=$2", manager, managerIssue)
	f.Exec(t, "UPDATE issue SET assignee_type='agent', assignee_id=$1 WHERE id IN ($2,$3)", worker, firstIssue, secondIssue)
	f.Exec(t, "UPDATE issue SET assignee_id = $1 WHERE id = $2", privateAgent, firstIssue)
	projectCall("POST", "/steer", fmt.Sprintf(`{"node_id":%q,"content":"unauthorized leaf question"}`, firstNode), 403, nil)
	projectCall("POST", "/nodes/"+firstNode+"/runs", "{}", 403, nil)
	f.Exec(t, "UPDATE issue SET assignee_id = $1 WHERE id = $2", worker, firstIssue)
	firstRun := launch(first.Node)
	projectCall("POST", "/nodes/"+firstNode+"/runs", "{}", 409, nil)
	secondRun := launch(second.Node)
	mainRun := fakeRun(manager, managerIssue, "queued")
	globalMessage := uuid.NewString()
	steer(globalMessage, "", "global Front steer")
	firstMessage := uuid.NewString()
	steer(firstMessage, firstNode, "steer only first")

	// Neither entry point of the generic issue rerun may take a pending node
	// run's queue slot or replace its scoped inputs.
	rerunPath := "/api/issues/" + firstIssue + "/rerun"
	propositionRequest(t, "POST", rerunPath, testWorkspaceID, fmt.Sprintf(`{"task_id":%q}`, firstRun), 409, nil)
	propositionRequest(t, "POST", rerunPath, testWorkspaceID, "{}", 409, nil)
	var queued, bound, pending int
	if err := testPool.QueryRow(context.Background(), `
		SELECT (SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND status = 'queued'),
		       (SELECT count(*) FROM proposition_node_runs WHERE task_id = $2 AND node_id = $3),
		       (SELECT count(*) FROM task_intervention WHERE task_id = $2 AND status = 'pending')
	`, firstIssue, firstRun, firstNode).Scan(&queued, &bound, &pending); err != nil || queued != 1 || bound != 1 || pending != 2 {
		t.Fatalf("rerun changed queued node plan: queued=%d bound=%d pending=%d err=%v", queued, bound, pending, err)
	}

	foreignRun := launch(foreign.Node)
	guestRun := fakeRun(guest, firstIssue, "running")

	assertOpening := func(run string, history []protocol.PropositionHistoryMessage, want ...string) {
		t.Helper()
		if len(history) != len(want) {
			t.Fatalf("run %s opening conversation %+v, want %v", run, history, want)
		}
		for i, message := range history {
			if message.Role != "user" || message.Content != want[i] {
				t.Fatalf("run %s opening conversation %+v, want %v", run, history, want)
			}
		}
	}
	wantOpening := map[string][]string{
		firstRun:   {"first opening context", "first node follow-up"},
		secondRun:  {"second opening context"},
		mainRun:    {"main opening context"},
		foreignRun: nil,
	}
	for range len(wantOpening) {
		run, history := claimRun()
		want, ok := wantOpening[run]
		if !ok {
			t.Fatalf("unexpected claim: %s", run)
		}
		assertOpening(run, history, want...)
		delete(wantOpening, run)
	}

	// Opening the member log must preserve inputs for both startup states.
	daemonCall("POST", secondRun, "/wait-local-directory", `{"reason":"test resource lock"}`, 200, nil)
	secondMessage := uuid.NewString()
	steer(secondMessage, secondNode, "steer only second")
	for _, run := range []string{firstRun, secondRun} {
		var log struct {
			Interventions []intervention `json:"interventions"`
		}
		propositionRequest(t, "GET", "/api/tasks/"+run+"/interventions", testWorkspaceID, "", 200, &log)
		want := 1
		if run == firstRun {
			want++
		}
		if len(log.Interventions) != want {
			t.Fatalf("pre-start log for %s: %+v", run, log.Interventions)
		}
		for _, input := range log.Interventions {
			if input.Status != "pending" {
				t.Fatalf("pre-start input for %s: %+v", run, input)
			}
		}
		if inputs := poll(run); len(inputs) != 0 {
			t.Fatalf("run %s polled before start: %+v", run, inputs)
		}
	}
	// Retry a lost claim. Pending Steer stays outside history until startup.
	// An older expired row does not shadow its message.
	f.Insert(t, "task_intervention", testutil.Cols{
		"workspace_id": testWorkspaceID, "task_id": firstRun, "issue_id": firstIssue, "agent_id": worker,
		"actor_type": "member", "actor_id": testUserID, "kind": "input", "content": "first opening context",
		"proposition_message_id": firstOpeningMessage, "status": "expired",
	})
	f.Exec(t, `UPDATE agent_task_queue SET dispatched_at = now() - interval '1 hour',
		prepare_lease_expires_at = now() - interval '1 hour' WHERE id = $1`, firstRun)
	run, history := claimRun()
	if run != firstRun {
		t.Fatalf("reclaimed %s, want %s", run, firstRun)
	}
	assertOpening(run, history, "first opening context", "first node follow-up")
	start := func(run string, want ...string) {
		t.Helper()
		var response struct {
			Inputs []string `json:"proposition_opening_inputs"`
		}
		daemonCall("POST", run, "/start", `{"proposition_opening_input":true}`, 200, &response)
		if !slices.Equal(response.Inputs, want) {
			t.Fatalf("opening Steer for %s: %v, want %v", run, response.Inputs, want)
		}
	}
	// Discard a committed response. Repeating the same request recovers its
	// reservation without surfacing either message on the live path.
	daemonCall("POST", firstRun, "/start", `{"proposition_opening_input":true}`, 200, nil)
	start(firstRun, "global Front steer", "steer only first")
	if got := poll(firstRun); len(got) != 0 {
		t.Fatalf("opening inputs also appeared on live pump: %+v", got)
	}
	start(secondRun, "steer only second")
	start(mainRun, "global Front steer")

	propositionRequest(t, "POST", "/api/projects/"+foreignProject+"/steer", testWorkspaceID,
		fmt.Sprintf(`{"message_id":%q,"node_id":%q,"content":"unconfirmed opening"}`, uuid.NewString(), foreign.Node.ID.String()), 201, nil)
	start(foreignRun, "unconfirmed opening")
	daemonCall("POST", foreignRun, "/complete", `{"output":"Completion from a daemon without a receipt."}`, 200, nil)
	var unconfirmed struct {
		Interventions []intervention `json:"interventions"`
	}
	propositionRequest(t, "GET", "/api/tasks/"+foreignRun+"/interventions", testWorkspaceID, "", 200, &unconfirmed)
	if len(unconfirmed.Interventions) != 1 || unconfirmed.Interventions[0].Status != "expired" {
		t.Fatalf("completion without a receipt acknowledged input: %+v", unconfirmed.Interventions)
	}

	// A failed provider attempt must carry its node binding and undelivered
	// local/global instructions into the retry before that task can be claimed.
	daemonCall("POST", firstRun, "/fail", `{"failure_reason":"agent_error.provider_network","error":"connection reset by peer"}`, 200, nil)
	retryRun, retryHistory := claimRun()
	if retryRun == "" || retryRun == firstRun {
		t.Fatalf("expected child retry, got %s", retryRun)
	}
	assertOpening(retryRun, retryHistory, "first opening context", "first node follow-up")
	firstRun = retryRun
	start(firstRun, "global Front steer", "steer only first")

	f.Exec(t, "UPDATE issue SET assignee_id = $1 WHERE id = $2", guest, firstIssue)
	steer(globalMessage, "", "global Front steer")
	steer(firstMessage, firstNode, "steer only first")
	steer(secondMessage, secondNode, "steer only second")
	steer(uuid.NewString(), "", "live global Front steer")
	start(firstRun, "global Front steer", "steer only first")

	for _, check := range []struct {
		run  string
		want []string
	}{
		{firstRun, []string{"live global Front steer"}},
		{secondRun, nil},
		{mainRun, []string{"live global Front steer"}},
		{foreignRun, nil},
		{guestRun, nil},
	} {
		inputs := poll(check.run)
		if len(inputs) != len(check.want) {
			t.Fatalf("run %s polled %+v, want %v", check.run, inputs, check.want)
		}
		for i, input := range inputs {
			if input.Kind != "input" || input.Content != check.want[i] {
				t.Fatalf("run %s input %d = %+v, want %q", check.run, i, input, check.want[i])
			}
			daemonCall("POST", check.run, "/interventions/"+input.ID+"/result", `{"status":"delivered"}`, 200, nil)
		}
	}
	steer(globalMessage, "", "global Front steer")
	steer(firstMessage, firstNode, "steer only first")
	if len(poll(firstRun))+len(poll(secondRun))+len(poll(mainRun)) != 0 {
		t.Fatal("replayed sends queued new interventions after acknowledgement")
	}

	conn := connectPropositionWS(t, testWorkspaceID)
	for _, reply := range []struct {
		runID, nodeID, text string
	}{
		{firstRun, firstNode, "First branch verified an invariant."},
		{secondRun, secondNode, "Second branch found a counterexample."},
		{mainRun, "", "Main agent revised the project milestones."},
	} {
		body := fmt.Sprintf(`{"output":%q,"session_id":"scoped-session","proposition_opening_delivered":true}`, reply.text)
		daemonCall("POST", reply.runID, "/complete", body, 200, nil)
		daemonCall("POST", reply.runID, "/complete", body, 200, nil)
		var log struct {
			Interventions []intervention `json:"interventions"`
		}
		propositionRequest(t, "GET", "/api/tasks/"+reply.runID+"/interventions", testWorkspaceID, "", 200, &log)
		for _, input := range log.Interventions {
			if input.Status != "delivered" {
				t.Fatalf("unacknowledged Steer for completed run %s: %+v", reply.runID, input)
			}
		}
		for {
			var frame struct {
				Type    string `json:"type"`
				Payload struct {
					ProjectID string         `json:"project_id"`
					NodeID    pgtype.UUID    `json:"node_id"`
					Message   db.NodeMessage `json:"message"`
				} `json:"payload"`
			}
			if err := conn.ReadJSON(&frame); err != nil {
				t.Fatalf("waiting for reply event %q: %v", reply.text, err)
			}
			if frame.Type != protocol.EventNodeMessageCreated {
				continue
			}
			if frame.Payload.ProjectID != project || util.UUIDToString(frame.Payload.NodeID) != reply.nodeID ||
				frame.Payload.Message.Content != reply.text || frame.Payload.Message.Role != "agent" {
				t.Fatalf("wrong reply event for %q: %+v", reply.text, frame)
			}
			break
		}
		var history []db.NodeMessage
		projectCall("GET", "/messages?node_id="+reply.nodeID, "", 200, &history)
		wantCount := 3
		if reply.runID == firstRun || reply.runID == mainRun {
			wantCount++
		}
		if len(history) != wantCount || history[wantCount-1].Role != "agent" || history[wantCount-1].Content != reply.text {
			t.Fatalf("wrong history for %q: %+v", reply.text, history)
		}
	}
	// The steered issue run emits a Main reply and a fallback issue comment.
	// Both surfaces and the duplicate completion must share one notification.
	if f.Count(t, "SELECT count(*) FROM comment WHERE issue_id=$1 AND source_task_id=$2", managerIssue, mainRun) != 1 ||
		f.Count(t, "SELECT count(*) FROM inbox_item WHERE issue_id=$1 AND recipient_id=$2 AND NOT read", managerIssue, testUserID) != 1 ||
		f.Count(t, "SELECT count(*) FROM inbox_item WHERE issue_id IN ($1, $2)", firstIssue, secondIssue) != 0 {
		t.Fatal("expected one manager notification and no node notifications")
	}
	f.Exec(t, "UPDATE issue SET assignee_id = $1 WHERE id = $2", worker, firstIssue)
	lateOrdinary := fakeRun(worker, firstIssue, "queued")
	var next struct {
		Task struct {
			ID      string                               `json:"id"`
			Session string                               `json:"prior_session_id"`
			History []protocol.PropositionHistoryMessage `json:"proposition_history"`
		} `json:"task"`
	}
	propositionRequest(t, "POST", "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", testWorkspaceID, "{}", 200, &next)
	if next.Task.ID != lateOrdinary || next.Task.Session != "" || len(next.Task.History) != 0 {
		t.Fatalf("ordinary claim after node run inherited its conversation: %+v", next.Task)
	}

}

func TestResearchConversationHistoryPages(t *testing.T) {
	g := newGateTree(t, "Paged conversation")
	issue := g.backingIssue("Linked conversation")
	g.branchFor("linked", "root", "OR", issue)
	g.branch("sibling", "root", "OR")
	node := g.ids["linked"]
	at := time.Date(2026, 1, 2, 3, 4, 5, 123456000, time.UTC)
	const count, limit = 125, 60
	for i := 1; i <= count; i++ {
		g.f.Insert(t, "node_messages", testutil.Cols{
			"id": fmt.Sprintf("00000000-0000-4000-8000-%012d", i), "workspace_id": testWorkspaceID,
			"project_id": g.project, "node_id": node, "role": "user",
			"content": fmt.Sprint(i), "created_at": at,
		})
		g.f.Comment(t, issue, fmt.Sprint(i), testutil.Cols{"created_at": at})
	}
	for _, other := range []any{nil, nil, g.ids["sibling"]} {
		g.f.Insert(t, "node_messages", testutil.Cols{
			"workspace_id": testWorkspaceID, "project_id": g.project, "node_id": other,
			"role": "user", "content": "other scope", "created_at": at,
		})
	}
	type page struct {
		Messages   []db.NodeMessage `json:"messages"`
		NextCursor string           `json:"next_cursor"`
		Floor      *struct {
			At time.Time `json:"created_at"`
			ID string    `json:"id"`
		} `json:"history_floor"`
	}
	path := g.base + "/messages?node_id=" + node
	paged := path + "&limit=60"
	main := g.base + "/messages?limit=1"
	var mainHead, mainTail page
	propositionRequest(t, "GET", main, testWorkspaceID, "", 200, &mainHead)
	propositionRequest(t, "GET", main+"&before="+url.QueryEscape(mainHead.NextCursor), testWorkspaceID, "", 200, &mainTail)
	if len(mainHead.Messages) != 1 || mainHead.NextCursor == "" || len(mainTail.Messages) != 1 ||
		mainTail.NextCursor != "" || mainHead.Messages[0].NodeID.Valid || mainTail.Messages[0].NodeID.Valid ||
		mainHead.Messages[0].ID == mainTail.Messages[0].ID {
		t.Fatal("Main history did not paginate its two null-node messages")
	}
	var legacy []db.NodeMessage
	propositionRequest(t, "GET", path, testWorkspaceID, "", 200, &legacy)
	if len(legacy) != count || legacy[0].Content != "1" || legacy[count-1].Content != "125" {
		t.Fatal("unpaged history must retain the complete oldest-first array")
	}

	var cursor, headCursor string
	for offset := 0; offset < count; offset += limit {
		query := paged
		if cursor != "" {
			query += "&before=" + url.QueryEscape(cursor)
		}
		var got page
		propositionRequest(t, "GET", query, testWorkspaceID, "", 200, &got)
		if len(got.Messages) != min(limit, count-offset) {
			t.Fatalf("page at %d: got %d messages", offset, len(got.Messages))
		}
		for i, m := range got.Messages {
			if m.ID != legacy[count-1-offset-i].ID || m.NodeID.String() != node {
				t.Fatalf("page at %d row %d has unexpected ID or scope: %+v", offset, i, m)
			}
		}
		cursor = got.NextCursor
		if offset == 0 {
			headCursor = cursor
		}
		if offset+limit < count {
			if cursor == "" || got.Floor == nil || !got.Floor.At.Equal(at) || got.Floor.ID != got.Messages[len(got.Messages)-1].ID.String() {
				t.Fatalf("incorrect floor at %d: %+v", offset, got.Floor)
			}
		} else if cursor != "" || got.Floor != nil {
			t.Fatal("last page should be exhausted")
		}
	}

	g.f.Insert(t, "node_messages", testutil.Cols{
		"workspace_id": testWorkspaceID, "project_id": g.project, "node_id": node,
		"role": "user", "content": "new head", "created_at": at.Add(time.Microsecond),
	})
	var refreshed, last page
	from := "&from=" + url.QueryEscape(headCursor)
	propositionRequest(t, "GET", paged+from, testWorkspaceID, "", 200, &refreshed)
	propositionRequest(t, "GET", paged+from+"&before="+url.QueryEscape(refreshed.NextCursor), testWorkspaceID, "", 200, &last)
	if len(refreshed.Messages) != limit || refreshed.Messages[0].Content != "new head" ||
		len(last.Messages) != 1 || last.NextCursor != headCursor || last.Messages[0].Content != "66" {
		t.Fatal("bounded refresh did not reach the original inclusive boundary")
	}

	other := newGateTree(t, "Foreign project")
	for _, bad := range []string{
		path + "&before=broken", path + "&limit=201",
		g.base + "/messages?before=" + url.QueryEscape(headCursor),
		g.base + "/messages?node_id=" + g.ids["sibling"] + "&before=" + url.QueryEscape(headCursor),
		other.base + "/messages?node_id=" + other.ids["root"] + "&from=" + url.QueryEscape(headCursor),
	} {
		propositionRequest(t, "GET", bad, testWorkspaceID, "", 400, nil)
	}
	foreignWorkspace := g.f.Workspace(t, "Other workspace", "research-history-foreign")
	propositionRequest(t, "GET", paged, foreignWorkspace, "", 404, nil)
	propositionRequest(t, "GET", other.base+"/messages?limit=60&node_id="+node, testWorkspaceID, "", 404, nil)
	var empty page
	propositionRequest(t, "GET", other.base+"/messages?limit=60", testWorkspaceID, "", 200, &empty)
	if empty.Messages == nil || len(empty.Messages) != 0 || empty.NextCursor != "" {
		t.Fatal("empty history should return an empty page")
	}

	issuePath := "/api/issues/" + issue + "/timeline?limit=60"
	issueIDs := make(map[string]bool)
	var before string
	for _, size := range []int{60, 60, 5} {
		var got struct {
			Entries []struct{ ID string } `json:"entries"`
			Cursor  string                `json:"next_cursor"`
			Floor   *struct {
				ID string `json:"id"`
			} `json:"history_floor"`
		}
		propositionRequest(t, "GET", issuePath+before, testWorkspaceID, "", 200, &got)
		if len(got.Entries) != size || (got.Floor != nil) != (size == limit) {
			t.Fatalf("issue page size or floor: %+v", got)
		}
		if got.Floor != nil && got.Floor.ID != got.Entries[size-1].ID {
			t.Fatal("issue page floor must use its last regular entry")
		}
		for _, e := range got.Entries {
			if issueIDs[e.ID] {
				t.Fatalf("issue entry repeated: %s", e.ID)
			}
			issueIDs[e.ID] = true
		}
		before = "&before=" + url.QueryEscape(got.Cursor)
	}
}
