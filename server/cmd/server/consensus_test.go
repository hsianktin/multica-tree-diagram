package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/realtime"
	"github.com/multica-ai/multica/server/internal/testutil"
)

type consensusEntityResponse struct {
	ID           string
	EntityType   string   `json:"entity_type"`
	Status       string   `json:"status"`
	Title        string   `json:"title"`
	SourceNodeID *string  `json:"source_node_id"`
	CitedNodeIDs []string `json:"cited_node_ids"`
	Similarity   float64
}

type consensusEdgeResponse struct {
	ID           string
	FromEntityID string `json:"from_entity_id"`
	ToEntityID   string `json:"to_entity_id"`
	EdgeType     string `json:"edge_type"`
}

func consensusTestVector(x, y float64) []float64 {
	vector := make([]float64, 1536)
	vector[0], vector[1] = x, y
	return vector
}

func TestProjectConsensusAPI(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	project := f.Project(t, "Consensus", testutil.Cols{"mode": "research"})
	other := f.Project(t, "Other consensus", testutil.Cols{"mode": "research"})
	foreignWorkspace := f.Workspace(t, "External consensus", "external-consensus")
	foreign := f.Project(t, "External", testutil.Cols{"mode": "research", "workspace_id": foreignWorkspace})
	base := "/api/projects/" + project
	var root, branch, otherRoot propositionNodeWrite
	t.Cleanup(func() {
		for _, id := range []string{project, other} {
			f.Exec(t, "DELETE FROM consensus_edges WHERE project_id = $1", id)
			f.Exec(t, "DELETE FROM consensus_entities WHERE project_id = $1", id)
		}
	})
	cleanupPropositionProject(t, project)
	cleanupPropositionProject(t, other)

	request := func(method, path string, body any, want int, out any) {
		t.Helper()
		var raw string
		if body != nil {
			data, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			raw = string(data)
		}
		propositionRequest(t, method, path, testWorkspaceID, raw, want, out)
	}
	call := func(method, suffix string, body any, want int, out any) {
		t.Helper()
		request(method, base+"/consensus"+suffix, body, want, out)
	}

	var graph struct {
		Entities []consensusEntityResponse
		Edges    []consensusEdgeResponse
	}
	call("GET", "", nil, 200, &graph)
	if graph.Entities == nil || graph.Edges == nil || len(graph.Entities)+len(graph.Edges) != 0 {
		t.Fatalf("wrong empty graph: %+v", graph)
	}
	request("GET", "/api/projects/"+foreign+"/consensus", nil, 404, nil)
	propositionRequest(t, "GET", "/api/projects/"+foreign+"/consensus", foreignWorkspace, "", 404, nil)
	request("POST", base+"/nodes", map[string]any{"title": "Root"}, 201, &root)
	rootID := root.Node.ID.String()
	request("POST", base+"/nodes/"+rootID+"/branches", map[string]any{"title": "Evidence", "relation_type": "AND"}, 201, &branch)
	branchID := branch.Node.ID.String()
	request("POST", "/api/projects/"+other+"/nodes", map[string]any{"title": "Outside"}, 201, &otherRoot)

	entities := map[string]consensusEntityResponse{}
	for _, item := range []struct {
		kind string
		x, y float64
	}{
		{"ASSUMPTION", 1, 0}, {"LEMMA", 1, 1}, {"DEAD_END", -1, 0}, {"ARTIFACT", 0, 1},
	} {
		var entity consensusEntityResponse
		call("POST", "", map[string]any{
			"entity_type": item.kind, "title": item.kind, "summary": "A consensus entry",
			"source_node_id": rootID, "cited_node_ids": []string{branchID, rootID, branchID},
			"embedding": consensusTestVector(item.x, item.y),
		}, 201, &entity)
		if entity.EntityType != item.kind || entity.Status != "valid" ||
			entity.SourceNodeID == nil || *entity.SourceNodeID != rootID ||
			!slices.Equal(entity.CitedNodeIDs, []string{branchID, rootID}) {
			t.Fatalf("wrong published entity: %+v", entity)
		}
		entities[item.kind] = entity
	}
	var otherEntity consensusEntityResponse
	request("POST", "/api/projects/"+other+"/consensus", map[string]any{
		"entity_type": "LEMMA", "title": "Other project", "embedding": consensusTestVector(1, 0),
	}, 201, &otherEntity)
	call("POST", "", map[string]any{"entity_type": "UNKNOWN", "title": "Invalid"}, 400, nil)
	call("POST", "", map[string]any{"entity_type": "LEMMA", "title": "No norm", "embedding": consensusTestVector(0, 0)}, 400, nil)
	call("POST", "", map[string]any{"entity_type": "LEMMA", "title": "Wrong dimension", "embedding": []int{1}}, 400, nil)
	call("POST", "", map[string]any{
		"entity_type": "LEMMA", "title": "Wrong project", "source_node_id": otherRoot.Node.ID.String(),
	}, 404, nil)
	call("POST", "", map[string]any{"entity_type": "ARTIFACT", "title": "Without a vector"}, 201, nil)

	lemmaID, assumptionID, deadEndID, artifactID := entities["LEMMA"].ID, entities["ASSUMPTION"].ID, entities["DEAD_END"].ID, entities["ARTIFACT"].ID
	linkBody := map[string]any{"source_node_id": branchID, "cited_node_ids": []string{rootID}}
	call("PUT", "/"+lemmaID+"/node-links", linkBody, 204, nil)
	call("PUT", "/"+lemmaID+"/node-links", map[string]any{"cited_node_ids": []string{otherRoot.Node.ID.String()}}, 404, nil)
	var lemma consensusEntityResponse
	call("GET", "/"+lemmaID, nil, 200, &lemma)
	if lemma.SourceNodeID == nil || *lemma.SourceNodeID != branchID || !slices.Equal(lemma.CitedNodeIDs, []string{rootID}) {
		t.Fatalf("wrong updated links: %+v", lemma)
	}
	call("GET", "/"+otherEntity.ID, nil, 404, nil)
	call("PUT", "/"+lemmaID+"/node-links", map[string]any{"source_node_id": nil, "cited_node_ids": []string{}}, 204, nil)
	call("GET", "/"+lemmaID, nil, 200, &lemma)
	if lemma.SourceNodeID != nil || lemma.CitedNodeIDs == nil || len(lemma.CitedNodeIDs) != 0 {
		t.Fatalf("clearing links did not preserve the empty-list contract: %+v", lemma)
	}
	var matches []consensusEntityResponse
	query := map[string]any{"embedding": consensusTestVector(1, 0), "limit": 3}
	call("POST", "/search", query, 200, &matches)
	if len(matches) != 3 || matches[0].ID != assumptionID || matches[0].Similarity != 1 ||
		matches[1].ID != lemmaID || matches[1].Similarity < 0.70 || matches[1].Similarity > 0.71 ||
		matches[2].ID != artifactID || matches[2].Similarity != 0 {
		t.Fatalf("wrong top-three cosine ranking: %+v", matches)
	}
	query["entity_type"], query["status"] = "DEAD_END", "valid"
	call("POST", "/search", query, 200, &matches)
	if len(matches) != 1 || matches[0].ID != deadEndID || matches[0].Similarity != -1 {
		t.Fatalf("wrong filtered ranking: %+v", matches)
	}
	call("POST", "/search", map[string]any{"query": "text", "embedding": consensusTestVector(1, 0)}, 400, nil)
	call("POST", "/search", map[string]any{"query": "text"}, 503, nil)

	for _, item := range []struct{ from, to, kind string }{
		{lemmaID, assumptionID, "DEPENDS_ON"},
		{artifactID, lemmaID, "DERIVES"},
		{deadEndID, assumptionID, "CONTRADICTS"},
	} {
		var edge, repeat consensusEdgeResponse
		body := map[string]any{"from_entity_id": item.from, "to_entity_id": item.to, "edge_type": item.kind}
		call("POST", "/edges", body, 201, &edge)
		call("POST", "/edges", body, 201, &repeat)
		if edge != repeat || edge.FromEntityID != item.from || edge.ToEntityID != item.to || edge.EdgeType != item.kind {
			t.Fatalf("wrong directed edge or retry: %+v %+v", edge, repeat)
		}
		if item.kind == "CONTRADICTS" {
			call("DELETE", "/edges/"+edge.ID, nil, 204, nil)
			call("DELETE", "/edges/"+edge.ID, nil, 404, nil)
			call("POST", "/edges", body, 201, nil)
		}
	}
	call("POST", "/edges", map[string]any{"from_entity_id": lemmaID, "to_entity_id": otherEntity.ID, "edge_type": "DEPENDS_ON"}, 404, nil)

	call("PUT", "/"+lemmaID, map[string]any{"entity_type": "LEMMA", "title": "Revised", "summary": "Updated"}, 200, &lemma)
	if lemma.Title != "Revised" || lemma.Status != "valid" {
		t.Fatalf("wrong updated entity: %+v", lemma)
	}
	query["entity_type"] = "LEMMA"
	call("POST", "/search", query, 200, &matches)
	if matches == nil || len(matches) != 0 {
		t.Fatalf("old vector survived text edit or crossed project scope: %+v", matches)
	}

	call("DELETE", "/"+lemmaID, nil, 204, nil)
	call("GET", "/"+lemmaID, nil, 404, nil)
	call("GET", "", nil, 200, &graph)
	if len(graph.Entities) != 4 || len(graph.Edges) != 1 || graph.Edges[0].EdgeType != "CONTRADICTS" {
		t.Fatalf("entity deletion did not clean up both incoming and outgoing edges: %+v", graph)
	}

	request("DELETE", base, nil, 204, nil)
	var count int
	if err := testPool.QueryRow(t.Context(), `
		SELECT (SELECT count(*) FROM consensus_entities WHERE project_id = $1) +
		       (SELECT count(*) FROM consensus_edges WHERE project_id = $1)
	`, project).Scan(&count); err != nil || count != 0 {
		t.Fatalf("project deletion left %d consensus records: %v", count, err)
	}
}

func TestProjectConsensusGeneratedEmbedding(t *testing.T) {
	fixture := testutil.New(testPool, testWorkspaceID, testUserID)
	project := fixture.Project(t, "Generated embedding", testutil.Cols{"mode": "research"})
	base := "/api/projects/" + project
	var requestsMu sync.Mutex
	var requests []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Model      string `json:"model"`
			Input      string `json:"input"`
			Dimensions int    `json:"dimensions"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
		}
		if r.Method != "POST" || r.URL.Path != "/v1/embeddings" ||
			input.Model != "test-embedding" || input.Dimensions != 1536 {
			t.Errorf("unexpected embedding request: %s %s %+v", r.Method, r.URL.Path, input)
		}
		requestsMu.Lock()
		requests = append(requests, input.Input)
		requestsMu.Unlock()
		vector := consensusTestVector(0, 1)
		if input.Input == "malformed upstream vector\n\n" {
			vector = []float64{1, 2}
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"embedding": vector}}}); err != nil {
			t.Error(err)
		}
	}))
	defer upstream.Close()

	t.Setenv("MULTICA_LLM_API_KEY", "test-key")
	t.Setenv("MULTICA_LLM_BASE_URL", upstream.URL+"/v1")
	t.Setenv("MULTICA_LLM_EMBEDDING_MODEL", "test-embedding")
	router := NewRouter(testPool, realtime.NewHub(), events.New(), analytics.NoopClient{}, nil)
	call := func(method, path, body string, want int) *testutil.Response {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+testToken)
		req.Header.Set("X-Workspace-ID", testWorkspaceID)
		return testutil.Call(t, router.ServeHTTP, req).Want(want)
	}
	t.Cleanup(func() {
		fixture.Exec(t, "DELETE FROM consensus_entities WHERE project_id = $1", project)
	})

	var entity consensusEntityResponse
	call("POST", base+"/consensus", `{"entity_type":"LEMMA","title":"Generated","summary":"Proven"}`, 201).JSON(&entity)
	call("POST", base+"/consensus", `{"entity_type":"LEMMA","title":"malformed upstream vector","summary":""}`, 502)
	var matches []consensusEntityResponse
	call("POST", base+"/consensus/search", `{"query":"Find evidence"}`, 200).JSON(&matches)
	if len(matches) != 1 || matches[0].ID != entity.ID || matches[0].Similarity != 1 {
		t.Fatalf("provider-generated vector was not retrieved: %+v", matches)
	}
	call("POST", "/api/projects/00000000-0000-0000-0000-000000000000/consensus/search", `{"query":"private"}`, 404)
	requestsMu.Lock()
	defer requestsMu.Unlock()
	if !slices.Equal(requests, []string{"Generated\n\nProven", "malformed upstream vector\n\n", "Find evidence"}) {
		t.Fatalf("wrong upstream texts: %q", requests)
	}
}

func TestProjectConsensusWorkspaceDeletion(t *testing.T) {
	f := testutil.New(testPool, testWorkspaceID, testUserID)
	workspace := f.Workspace(t, "Consensus cleanup", "consensus-cleanup")
	f.Member(t, workspace, testUserID, "owner")
	project := f.Project(t, "Workspace cleanup", testutil.Cols{"mode": "research", "workspace_id": workspace})
	seed := func(kind string) string {
		return f.Insert(t, "consensus_entities", testutil.Cols{
			"workspace_id": workspace, "project_id": project,
			"entity_type": kind, "title": kind, "summary": "",
		})
	}
	assumption, lemma := seed("ASSUMPTION"), seed("LEMMA")
	f.Insert(t, "consensus_edges", testutil.Cols{
		"workspace_id": workspace, "project_id": project,
		"from_entity_id": lemma, "to_entity_id": assumption, "edge_type": "DEPENDS_ON",
	})
	propositionRequest(t, "DELETE", "/api/workspaces/"+workspace, workspace, "", 204, nil)

	var count int
	if err := testPool.QueryRow(t.Context(), `
		SELECT (SELECT count(*) FROM consensus_entities WHERE workspace_id = $1) +
		       (SELECT count(*) FROM consensus_edges WHERE workspace_id = $1)
	`, workspace).Scan(&count); err != nil || count != 0 {
		t.Fatalf("workspace deletion left %d consensus records: %v", count, err)
	}
}
