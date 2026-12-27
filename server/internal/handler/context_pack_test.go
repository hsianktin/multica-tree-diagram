package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Selection rules (lineage, status, caps, ordering) are unit-tested in
// internal/contextpack. This suite covers the endpoints: node identity from
// the task link, the SQL candidate filter, and similarity from the embedding
// provider.

// contextPackTree is
//
//	root
//	├── a ── a1
//	└── b
type contextPackTree struct {
	project, root, a, a1, b string
	entity                  map[string]string // fixture name -> entity id
}

func contextPackVector(x, y float64) string {
	v := make([]string, 1536)
	for i := range v {
		v[i] = "0"
	}
	v[0], v[1] = fmt.Sprint(x), fmt.Sprint(y)
	return "[" + strings.Join(v, ",") + "]"
}

func newContextPackTree(t *testing.T) contextPackTree {
	t.Helper()
	f := dbfx
	tree := contextPackTree{project: f.Project(t, "Context pack", testutil.Cols{"mode": "research"}), entity: map[string]string{}}
	node := func(title, parent, gate string) string {
		cols := testutil.Cols{"workspace_id": testWorkspaceID, "project_id": tree.project, "title": title, "relation_type": "ROOT"}
		if parent != "" {
			cols["relation_type"], cols["parent_node_id"], cols["gate_id"] = "AND", parent, gate
		}
		return f.Insert(t, "proposition_nodes", cols)
	}
	gate := func(parent string) string {
		return f.Insert(t, "logic_gates", testutil.Cols{
			"workspace_id": testWorkspaceID, "project_id": tree.project, "parent_node_id": parent, "gate_type": "AND",
		})
	}
	tree.root = node("Root claim", "", "")
	rootGate := gate(tree.root)
	tree.a = node("Branch A", tree.root, rootGate)
	tree.a1 = node("Sub-claim of A", tree.a, gate(tree.a))
	tree.b = node("Branch B", tree.root, rootGate)

	entity := func(name, typ, status, source string, cited []string, embedding string) {
		cols := testutil.Cols{
			"workspace_id": testWorkspaceID, "project_id": tree.project, "entity_type": typ,
			"title": name, "summary": name + " summary", "status": status,
		}
		if source != "" {
			cols["source_node_id"] = source
		}
		if cited != nil {
			cols["cited_node_ids"] = testutil.Raw("ARRAY['" + strings.Join(cited, "','") + "']::uuid[]")
		}
		if embedding != "" {
			cols["embedding"] = testutil.Raw("'" + embedding + "'::vector(1536)")
		}
		tree.entity[name] = f.Insert(t, "consensus_entities", cols)
	}
	entity("lemma-a", "LEMMA", "valid", tree.a, nil, "")
	entity("lemma-root", "LEMMA", "valid", "", []string{tree.root}, "")
	entity("lemma-a-stale", "LEMMA", "stale", tree.a, nil, "")
	entity("assumption-a", "ASSUMPTION", "valid", tree.a, nil, "")
	entity("dead-end-a", "DEAD_END", "dead_end", tree.a, nil, "")
	entity("dead-end-a-refuted", "DEAD_END", "refuted", tree.a, nil, "")
	entity("dead-end-project", "DEAD_END", "valid", "", nil, "")
	// B's entries sit on an unrelated branch for a run on A. The dead end is
	// semantically close to A's statement, the lemma is not.
	entity("dead-end-b", "DEAD_END", "valid", tree.b, nil, contextPackVector(0.96, 0.28))
	entity("lemma-b", "LEMMA", "valid", tree.b, nil, contextPackVector(0, 1))
	return tree
}

// linkNodeRun creates a running task and links it to node, the way ISS-05's
// POST /nodes/{nodeId}/runs does.
func linkNodeRun(t *testing.T, tree contextPackTree, node, label string) string {
	t.Helper()
	_, _, taskID := taskInputsFixture(t, label)
	if node != "" {
		dbfx.InsertNoID(t, "proposition_node_runs", testutil.Cols{
			"workspace_id": testWorkspaceID, "project_id": tree.project, "node_id": node, "task_id": taskID,
		}, "task_id = $1", taskID)
	}
	return taskID
}

func daemonContextPack(t *testing.T, taskID string) protocol.ContextPack {
	t.Helper()
	req := newDaemonTokenRequest(http.MethodGet, "/api/daemon/tasks/"+taskID+"/context-pack", nil, testWorkspaceID, "context-pack-test")
	req = testutil.WithURLParams(req, "taskId", taskID)
	return testutil.Decode[protocol.ContextPack](t, testHandler.GetTaskContextPack, req, http.StatusOK)
}

func packNames(tree contextPackTree, entries []protocol.ContextPackEntry) []string {
	byID := map[string]string{}
	for name, id := range tree.entity {
		byID[id] = name
	}
	out := []string{}
	for _, e := range entries {
		out = append(out, byID[e.ID]+":"+e.Relation)
	}
	return out
}

func TestTaskContextPackInjectsOnlyTheNodesLineage(t *testing.T) {
	tree := newContextPackTree(t)

	packA := daemonContextPack(t, linkNodeRun(t, tree, tree.a, "context pack A"))
	if packA.NodeID != tree.a || packA.ProjectID != tree.project || packA.Semantic {
		t.Fatalf("pack identity = node %q project %q semantic %v", packA.NodeID, packA.ProjectID, packA.Semantic)
	}
	if got, want := packNames(tree, packA.Lemmas), []string{"lemma-a:self", "lemma-root:ancestor"}; !slices.Equal(got, want) {
		t.Errorf("node A lemmas = %v, want %v", got, want)
	}
	// Without embeddings, B's dead end stays with B.
	if got, want := packNames(tree, packA.DeadEnds), []string{"dead-end-a:self", "dead-end-project:project"}; !slices.Equal(got, want) {
		t.Errorf("node A dead ends = %v, want %v", got, want)
	}
	wantIDs := []string{tree.entity["dead-end-a"], tree.entity["dead-end-project"], tree.entity["lemma-a"], tree.entity["lemma-root"]}
	if !slices.Equal(packA.EntityIDs, wantIDs) {
		t.Errorf("entity ids = %v, want %v", packA.EntityIDs, wantIDs)
	}

	packB := daemonContextPack(t, linkNodeRun(t, tree, tree.b, "context pack B"))
	if got, want := packNames(tree, packB.Lemmas), []string{"lemma-b:self", "lemma-root:ancestor"}; !slices.Equal(got, want) {
		t.Errorf("node B lemmas = %v, want %v", got, want)
	}
	if got, want := packNames(tree, packB.DeadEnds), []string{"dead-end-b:self", "dead-end-project:project"}; !slices.Equal(got, want) {
		t.Errorf("node B dead ends = %v, want %v", got, want)
	}

	// A's subtree inherits A's conclusions as an ancestor's.
	packA1 := daemonContextPack(t, linkNodeRun(t, tree, tree.a1, "context pack A1"))
	if got, want := packNames(tree, packA1.Lemmas), []string{"lemma-a:ancestor", "lemma-root:ancestor"}; !slices.Equal(got, want) {
		t.Errorf("node A1 lemmas = %v, want %v", got, want)
	}

	unlinked := daemonContextPack(t, linkNodeRun(t, tree, "", "context pack unlinked"))
	if unlinked.NodeID != "" || len(unlinked.Lemmas)+len(unlinked.DeadEnds)+len(unlinked.EntityIDs) != 0 || unlinked.EntityIDs == nil {
		t.Errorf("unlinked task pack = %+v, want empty lists and no node", unlinked)
	}
}

func TestTaskContextPackCrossesBranchesOnSemanticMatch(t *testing.T) {
	tree := newContextPackTree(t)
	var embedded []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Input any `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		embedded = append(embedded, fmt.Sprint(body.Input))
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"object":"list","model":"stub","data":[{"object":"embedding","index":0,"embedding":%s}]}`, contextPackVector(1, 0))
	}))
	defer srv.Close()
	withStubLLM(t, srv)
	prevModel := testHandler.cfg.LLMEmbeddingModel
	testHandler.cfg.LLMEmbeddingModel = "stub-embedding"
	t.Cleanup(func() { testHandler.cfg.LLMEmbeddingModel = prevModel })

	pack := daemonContextPack(t, linkNodeRun(t, tree, tree.a, "context pack semantic"))
	if !pack.Semantic {
		t.Fatal("pack not marked semantic with embeddings configured")
	}
	if len(embedded) != 1 || !strings.Contains(embedded[0], "Branch A") {
		t.Fatalf("embedded inputs = %q, want the node statement once", embedded)
	}
	if got, want := packNames(tree, pack.DeadEnds), []string{"dead-end-a:self", "dead-end-project:project", "dead-end-b:semantic"}; !slices.Equal(got, want) {
		t.Errorf("dead ends = %v, want %v", got, want)
	}
	if d := pack.DeadEnds[2]; d.Similarity == nil || *d.Similarity < 0.9 {
		t.Errorf("semantic dead end similarity = %v", d.Similarity)
	}
	// The distant lemma on B stays out.
	if got, want := packNames(tree, pack.Lemmas), []string{"lemma-a:self", "lemma-root:ancestor"}; !slices.Equal(got, want) {
		t.Errorf("lemmas = %v, want %v", got, want)
	}
}

func TestProjectContextPackPreview(t *testing.T) {
	tree := newContextPackTree(t)
	get := func(query string) *http.Request {
		req := newRequest(http.MethodGet, "/api/projects/"+tree.project+"/context-pack?"+query, nil)
		return withURLParam(req, "id", tree.project)
	}
	pack := testutil.Decode[protocol.ContextPack](t, testHandler.GetProjectContextPack, get("node_id="+tree.a+"&lemma_limit=1"), http.StatusOK)
	if got, want := packNames(tree, pack.Lemmas), []string{"lemma-a:self"}; !slices.Equal(got, want) {
		t.Errorf("limited lemmas = %v, want %v", got, want)
	}
	testutil.Call(t, testHandler.GetProjectContextPack, get("node_id="+tree.a+"&dead_end_limit=21")).Want(http.StatusBadRequest)
	testutil.Call(t, testHandler.GetProjectContextPack, get("node_id=not-a-uuid")).Want(http.StatusBadRequest)
	testutil.Call(t, testHandler.GetProjectContextPack, get("node_id="+tree.entity["lemma-a"])).Want(http.StatusNotFound)
}
