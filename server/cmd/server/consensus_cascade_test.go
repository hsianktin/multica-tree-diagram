package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestConsensusStaleCascade(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	project := f.Project(t, "Consensus cascade", testutil.Cols{"mode": "research"})
	other := f.Project(t, "Consensus cascade unrelated", testutil.Cols{"mode": "research"})
	base := "/api/projects/" + project
	cleanupPropositionProject(t, project)
	cleanupPropositionProject(t, other)
	for _, id := range []string{project, other} {
		f.Cleanup(t, "DELETE FROM consensus_entities WHERE workspace_id = $1 AND project_id = $2", testWorkspaceID, id)
		f.Cleanup(t, "DELETE FROM consensus_edges WHERE workspace_id = $1 AND project_id = $2", testWorkspaceID, id)
	}
	call := func(method, suffix, body string, want int, result any) {
		t.Helper()
		propositionRequest(t, method, base+suffix, testWorkspaceID, body, want, result)
	}
	entity := func(kind, node string) consensusEntityResponse {
		t.Helper()
		var out consensusEntityResponse
		input := map[string]any{"entity_type": kind, "title": kind + node}
		if node != "" {
			input["source_node_id"] = node
		}
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		call("POST", "/consensus", string(body), http.StatusCreated, &out)
		return out
	}
	var root propositionNodeWrite
	call("POST", "/nodes", `{"title":"Claim"}`, http.StatusCreated, &root)
	rootID := root.Node.ID.String()
	var nodes []string
	for i := range 5 {
		var branch propositionNodeWrite
		call("POST", "/nodes/"+rootID+"/branches", fmt.Sprintf(`{"title":"Branch %d","relation_type":"AND"}`, i), http.StatusCreated, &branch)
		nodes = append(nodes, branch.Node.ID.String())
	}

	assumption := entity("ASSUMPTION", "")
	lemma1 := entity("LEMMA", nodes[0])
	lemma2 := entity("LEMMA", nodes[1])
	artifact := entity("ARTIFACT", nodes[2])
	unrelated := entity("LEMMA", nodes[3])
	deadEnd := entity("DEAD_END", nodes[4])
	var foreignEntity consensusEntityResponse
	propositionRequest(t, "POST", "/api/projects/"+other+"/consensus", testWorkspaceID,
		`{"entity_type":"ASSUMPTION","title":"Unrelated project"}`, http.StatusCreated, &foreignEntity)
	for _, edge := range []struct{ from, to, kind string }{
		{lemma1.ID, assumption.ID, "DEPENDS_ON"},
		{lemma2.ID, lemma1.ID, "DERIVES"},
		{artifact.ID, lemma2.ID, "DERIVES"},
		// Close a cycle downstream of the root; traversal must still terminate.
		{lemma1.ID, lemma2.ID, "DEPENDS_ON"},
		{deadEnd.ID, assumption.ID, "DEPENDS_ON"},
		{unrelated.ID, deadEnd.ID, "CONTRADICTS"},
	} {
		body, err := json.Marshal(map[string]any{"from_entity_id": edge.from, "to_entity_id": edge.to, "edge_type": edge.kind})
		if err != nil {
			t.Fatal(err)
		}
		call("POST", "/consensus/edges", string(body), http.StatusCreated, nil)
	}
	call("POST", "/consensus/"+unrelated.ID+"/refute", "", http.StatusConflict, nil)
	call("POST", "/consensus/"+foreignEntity.ID+"/refute", "", http.StatusNotFound, nil)

	conn := connectPropositionWS(t, testWorkspaceID)
	start := time.Now()
	var cascade struct {
		RootAssumptionID string   `json:"root_assumption_id"`
		StaleEntityIDs   []string `json:"stale_entity_ids"`
		StaleNodeIDs     []string `json:"stale_node_ids"`
	}
	call("POST", "/consensus/"+assumption.ID+"/refute", "", http.StatusOK, &cascade)
	wantNodes := slices.Clone(nodes[:3])
	slices.Sort(wantNodes)
	wantEntities := []string{artifact.ID, lemma1.ID, lemma2.ID}
	slices.Sort(wantEntities)
	slices.Sort(cascade.StaleEntityIDs)
	slices.Sort(cascade.StaleNodeIDs)
	if cascade.RootAssumptionID != assumption.ID ||
		!slices.Equal(cascade.StaleEntityIDs, wantEntities) ||
		!slices.Equal(cascade.StaleNodeIDs, wantNodes) {
		t.Fatalf("wrong cascade response: %+v", cascade)
	}

	var deliveredNodes []string
	for range 3 {
		if err := conn.SetReadDeadline(start.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		var frame struct {
			Type    string
			Payload struct {
				NodeID string `json:"node_id"`
				Status string `json:"status"`
			}
		}
		if err := conn.ReadJSON(&frame); err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("tree event took %s", elapsed)
		}
		if frame.Type != "tree.node.updated" || frame.Payload.Status != "stale" {
			t.Fatalf("wrong tree event: %+v", frame)
		}
		deliveredNodes = append(deliveredNodes, frame.Payload.NodeID)
	}
	slices.Sort(deliveredNodes)
	if !slices.Equal(deliveredNodes, wantNodes) {
		t.Fatalf("wrong WebSocket node ids: %v", deliveredNodes)
	}
	if err := conn.SetReadDeadline(start.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	var event struct {
		Type    string
		Payload struct {
			RootAssumptionID string   `json:"root_assumption_id"`
			StaleEntityIDs   []string `json:"stale_entity_ids"`
			StaleNodeIDs     []string `json:"stale_node_ids"`
		}
	}
	if err := conn.ReadJSON(&event); err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(start)
	if elapsed > time.Second {
		t.Fatalf("cascade event took %s", elapsed)
	}
	slices.Sort(event.Payload.StaleEntityIDs)
	slices.Sort(event.Payload.StaleNodeIDs)
	if event.Type != "consensus.stale.cascaded" || event.Payload.RootAssumptionID != assumption.ID ||
		!slices.Equal(event.Payload.StaleEntityIDs, cascade.StaleEntityIDs) ||
		!slices.Equal(event.Payload.StaleNodeIDs, cascade.StaleNodeIDs) {
		t.Fatalf("wrong cascade event: %+v", event)
	}
	t.Logf("multi-hop stale cascade and WebSocket delivery completed in %s", elapsed)

	var graph struct {
		Entities []consensusEntityResponse
	}
	call("GET", "/consensus", "", http.StatusOK, &graph)
	statuses := map[string]string{}
	for _, item := range graph.Entities {
		statuses[item.ID] = item.Status
	}
	for id, want := range map[string]string{
		assumption.ID: "refuted", lemma1.ID: "stale", lemma2.ID: "stale", artifact.ID: "stale",
		unrelated.ID: "valid", deadEnd.ID: "valid",
	} {
		if statuses[id] != want {
			t.Errorf("entity %s status = %q, want %q", id, statuses[id], want)
		}
	}
	var nodeStatus string
	for _, id := range []string{nodes[3], nodes[4]} {
		if err := testPool.QueryRow(t.Context(), "SELECT status FROM proposition_nodes WHERE id = $1", id).Scan(&nodeStatus); err != nil || nodeStatus != "pending" {
			t.Fatalf("out-of-scope node %s status = %q, err = %v", id, nodeStatus, err)
		}
	}
	if slices.Contains(cascade.StaleNodeIDs, nodes[4]) {
		t.Fatalf("reachable DEAD_END proposition was returned: %+v", cascade)
	}
	var foreignStatus string
	if err := testPool.QueryRow(t.Context(), "SELECT status FROM consensus_entities WHERE id = $1", foreignEntity.ID).Scan(&foreignStatus); err != nil || foreignStatus != "valid" {
		t.Fatalf("foreign entity status = %q, err = %v", foreignStatus, err)
	}
	call("POST", "/consensus/"+assumption.ID+"/refute", "", http.StatusOK, &cascade)
	if len(cascade.StaleEntityIDs) != 0 || len(cascade.StaleNodeIDs) != 0 {
		t.Fatalf("idempotent refute returned changes: %+v", cascade)
	}
}

// assertConsensusCascadeEvent waits for the final cascade event, allowing any
// preceding tree.node.updated events, and checks persisted node state as well.
func assertConsensusCascadeEvent(t *testing.T, conn *websocket.Conn, start time.Time, rootID string, wantNodes []string) {
	t.Helper()
	if err := conn.SetReadDeadline(start.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	var event struct {
		Type    string
		Payload struct {
			RootAssumptionID string   `json:"root_assumption_id"`
			StaleNodeIDs     []string `json:"stale_node_ids"`
		}
	}
	for {
		if err := conn.ReadJSON(&event); err != nil {
			t.Fatal(err)
		}
		if event.Type != "tree.node.updated" {
			break
		}
	}
	elapsed := time.Since(start)
	if elapsed > time.Second {
		t.Fatalf("cascade event took %s", elapsed)
	}
	slices.Sort(event.Payload.StaleNodeIDs)
	want := slices.Clone(wantNodes)
	slices.Sort(want)
	if event.Type != "consensus.stale.cascaded" || event.Payload.RootAssumptionID != rootID ||
		!slices.Equal(event.Payload.StaleNodeIDs, want) {
		t.Fatalf("wrong cascade event: %+v, want root %s nodes %v", event, rootID, want)
	}
	for _, id := range want {
		var status string
		if err := testPool.QueryRow(t.Context(), "SELECT status FROM proposition_nodes WHERE id = $1", id).Scan(&status); err != nil || status != "stale" {
			t.Fatalf("node %s status = %q, err = %v", id, status, err)
		}
	}
	t.Logf("cascade event and persisted stale states delivered in %s", elapsed)
}

func TestConsensusStaleCascadeDirectAssumptionCitation(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	project := f.Project(t, "Direct assumption citation", testutil.Cols{"mode": "research"})
	base := "/api/projects/" + project
	cleanupPropositionProject(t, project)
	f.Cleanup(t, "DELETE FROM consensus_entities WHERE workspace_id = $1 AND project_id = $2", testWorkspaceID, project)
	f.Cleanup(t, "DELETE FROM consensus_edges WHERE workspace_id = $1 AND project_id = $2", testWorkspaceID, project)
	call := func(method, suffix, body string, want int, result any) {
		t.Helper()
		propositionRequest(t, method, base+suffix, testWorkspaceID, body, want, result)
	}
	var node propositionNodeWrite
	call("POST", "/nodes", `{"title":"Directly cited claim"}`, http.StatusCreated, &node)
	nodeID := node.Node.ID.String()
	var assumption consensusEntityResponse
	body, err := json.Marshal(map[string]any{
		"entity_type": "ASSUMPTION", "title": "Assumption", "cited_node_ids": []string{nodeID},
	})
	if err != nil {
		t.Fatal(err)
	}
	call("POST", "/consensus", string(body), http.StatusCreated, &assumption)

	conn := connectPropositionWS(t, testWorkspaceID)
	start := time.Now()
	var cascade struct {
		StaleEntityIDs []string `json:"stale_entity_ids"`
		StaleNodeIDs   []string `json:"stale_node_ids"`
	}
	call("POST", "/consensus/"+assumption.ID+"/refute", "", http.StatusOK, &cascade)
	if len(cascade.StaleEntityIDs) != 0 || !slices.Equal(cascade.StaleNodeIDs, []string{nodeID}) {
		t.Fatalf("wrong direct-citation cascade response: %+v", cascade)
	}
	assertConsensusCascadeEvent(t, conn, start, assumption.ID, []string{nodeID})

	start = time.Now()
	call("POST", "/consensus/"+assumption.ID+"/refute", "", http.StatusOK, &cascade)
	if len(cascade.StaleEntityIDs) != 0 || len(cascade.StaleNodeIDs) != 0 {
		t.Fatalf("idempotent refute returned changes: %+v", cascade)
	}
	assertConsensusCascadeEvent(t, conn, start, assumption.ID, nil)
}

func TestConsensusStaleCascadeNewCitationOnStaleLemma(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	project := f.Project(t, "Citation added to stale lemma", testutil.Cols{"mode": "research"})
	base := "/api/projects/" + project
	cleanupPropositionProject(t, project)
	f.Cleanup(t, "DELETE FROM consensus_entities WHERE workspace_id = $1 AND project_id = $2", testWorkspaceID, project)
	f.Cleanup(t, "DELETE FROM consensus_edges WHERE workspace_id = $1 AND project_id = $2", testWorkspaceID, project)
	call := func(method, suffix, body string, want int, result any) {
		t.Helper()
		propositionRequest(t, method, base+suffix, testWorkspaceID, body, want, result)
	}
	var node propositionNodeWrite
	call("POST", "/nodes", `{"title":"Late citation"}`, http.StatusCreated, &node)
	nodeID := node.Node.ID.String()
	createEntity := func(kind string) consensusEntityResponse {
		t.Helper()
		var out consensusEntityResponse
		body, err := json.Marshal(map[string]any{"entity_type": kind, "title": kind})
		if err != nil {
			t.Fatal(err)
		}
		call("POST", "/consensus", string(body), http.StatusCreated, &out)
		return out
	}
	assumption := createEntity("ASSUMPTION")
	lemma := createEntity("LEMMA")
	body, err := json.Marshal(map[string]any{
		"from_entity_id": lemma.ID, "to_entity_id": assumption.ID, "edge_type": "DEPENDS_ON",
	})
	if err != nil {
		t.Fatal(err)
	}
	call("POST", "/consensus/edges", string(body), http.StatusCreated, nil)
	call("POST", "/consensus/"+assumption.ID+"/refute", "", http.StatusOK, nil)
	var status string
	if err := testPool.QueryRow(t.Context(), "SELECT status FROM consensus_entities WHERE id = $1", lemma.ID).Scan(&status); err != nil || status != "stale" {
		t.Fatalf("lemma status = %q, err = %v", status, err)
	}
	body, err = json.Marshal(map[string]any{"cited_node_ids": []string{nodeID}})
	if err != nil {
		t.Fatal(err)
	}
	call("PUT", "/consensus/"+lemma.ID+"/node-links", string(body), http.StatusNoContent, nil)

	conn := connectPropositionWS(t, testWorkspaceID)
	start := time.Now()
	var cascade struct {
		StaleEntityIDs []string `json:"stale_entity_ids"`
		StaleNodeIDs   []string `json:"stale_node_ids"`
	}
	call("POST", "/consensus/"+assumption.ID+"/refute", "", http.StatusOK, &cascade)
	if len(cascade.StaleEntityIDs) != 0 || !slices.Equal(cascade.StaleNodeIDs, []string{nodeID}) {
		t.Fatalf("wrong late-citation cascade response: %+v", cascade)
	}
	assertConsensusCascadeEvent(t, conn, start, assumption.ID, []string{nodeID})

	start = time.Now()
	call("POST", "/consensus/"+assumption.ID+"/refute", "", http.StatusOK, &cascade)
	if len(cascade.StaleEntityIDs) != 0 || len(cascade.StaleNodeIDs) != 0 {
		t.Fatalf("idempotent refute returned changes: %+v", cascade)
	}
	assertConsensusCascadeEvent(t, conn, start, assumption.ID, nil)
}
