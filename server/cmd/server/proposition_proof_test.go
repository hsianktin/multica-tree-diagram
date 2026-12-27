package main

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	"github.com/multica-ai/multica/server/internal/proptree"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestPropositionProofAPI(t *testing.T) {
	g := newGateTree(t, "Proofs")
	g.branch("left", "root", "SUBSET")
	g.branch("right", "root", "SUBSET")
	g.branch("result", "left", "SUBSET")
	g.branch("lemma", "right", "SUBSET")
	other := newGateTree(t, "Separate project")
	type snapshot struct {
		Nodes  []db.PropositionNode
		Gates  []db.LogicGate
		Proofs map[string]struct {
			proptree.ProofResult
			Revision int
		}
	}
	read := func() snapshot {
		t.Helper()
		var tree snapshot
		propositionRequest(t, "GET", g.base+"/tree", testWorkspaceID, "", 200, &tree)
		return tree
	}
	save := func(node, workspace string, revision int, input proptree.ProofInput, want int) {
		t.Helper()
		raw, err := json.Marshal(struct {
			proptree.ProofInput
			BaseRevision int `json:"base_revision"`
		}{input, revision})
		if err != nil {
			t.Fatal(err)
		}
		propositionRequest(t, "PUT", g.base+"/nodes/"+g.ids[node]+"/proof", workspace, string(raw), want, nil)
	}
	claim := func(review string, premises ...string) proptree.ProofInput {
		return proptree.ProofInput{Kind: "claim", Arguments: []proptree.Argument{{Review: review, PremiseIDs: premises}}}
	}
	before := read()
	if len(before.Proofs) != 0 {
		t.Fatal("existing nodes were implicitly assigned proof verdicts")
	}
	save("lemma", testWorkspaceID, 0, claim("checked"), 204)
	save("lemma", testWorkspaceID, 0, claim("checked"), 204)
	save("lemma", testWorkspaceID, 0, claim("gap"), 409)
	save("result", testWorkspaceID, 0, claim("checked", other.ids["root"]), 404)
	save("result", testWorkspaceID, 0, claim("checked", g.ids["result"]), 400)
	save("result", testWorkspaceID, 0, claim("checked", g.ids["lemma"], g.ids["lemma"]), 400)
	save("result", testWorkspaceID, 0, claim("checked", g.ids["lemma"]), 204)
	save("lemma", testWorkspaceID, 1, claim("checked", g.ids["result"]), 409)
	workspace := g.f.Workspace(t, "Proof nonmember", "proof-nonmember")
	save("result", workspace, 1, claim("checked"), 404)
	after := read()
	if after.Proofs[g.ids["result"]].Status != "checked" || after.Proofs[g.ids["lemma"]].Revision != 1 {
		t.Fatalf("save or retry produced unexpected proof snapshot: %+v", after.Proofs)
	}
	if !reflect.DeepEqual(before.Nodes, after.Nodes) || !reflect.DeepEqual(before.Gates, after.Gates) {
		t.Fatal("proof edits changed operational gates or nodes")
	}
	save("lemma", testWorkspaceID, 1, claim("gap"), 204)
	result := read().Proofs[g.ids["result"]]
	if result.Status != "open" || !slices.Equal(result.Arguments[0].Missing, []string{g.ids["lemma"]}) {
		t.Fatalf("result did not reopen: %+v", result)
	}
	save("lemma", testWorkspaceID, 2, claim("checked"), 204)
	g.reorganize("move", "lemma", "left", "SUBSET", 200)
	if got := read().Proofs[g.ids["result"]].Status; got != "checked" {
		t.Fatalf("move altered proof identity: %v", got)
	}
	g.reorganize("merge", "lemma", "left", "", 200)
	retired := read().Proofs
	if _, ok := retired[g.ids["lemma"]]; ok || retired[g.ids["result"]].Status != "open" {
		t.Fatalf("retired evidence was reused: %+v", retired)
	}
	propositionRequest(t, "DELETE", g.base, testWorkspaceID, "", 204, nil)
	if n := g.count("SELECT count(*) FROM proposition_proof WHERE project_id = $1", g.project); n != 0 {
		t.Fatalf("project deletion left %d proof records", n)
	}
}
