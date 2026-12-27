package main

import (
	"reflect"
	"testing"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestPropositionReferences(t *testing.T) {
	g := newGateTree(t, "References")
	g.branch("left", "root", "SUBSET")
	g.branch("right", "root", "SUBSET")
	g.branch("conclusion", "left", "SUBSET")
	g.branch("lemma", "left", "SUBSET")
	g.branch("experiment", "right", "SUBSET")
	other := newGateTree(t, "Other project")

	type snapshot struct {
		Nodes      []db.PropositionNode
		Gates      []db.LogicGate
		References []db.ListPropositionReferencesRow
	}
	read := func() snapshot {
		t.Helper()
		var tree snapshot
		propositionRequest(t, "GET", g.base+"/tree", testWorkspaceID, "", 200, &tree)
		return tree
	}
	edit := func(method, from, to string, want int) {
		t.Helper()
		propositionRequest(t, method, g.base+"/nodes/"+g.ids[from]+"/references/"+g.ids[to], testWorkspaceID, "", want, nil)
	}
	expectReferences := func(pairs ...[2]string) {
		t.Helper()
		got := make(map[[2]string]bool)
		for _, reference := range read().References {
			got[[2]string{reference.SourceNodeID.String(), reference.TargetNodeID.String()}] = true
		}
		want := make(map[[2]string]bool)
		for _, pair := range pairs {
			want[[2]string{g.ids[pair[0]], g.ids[pair[1]]}] = true
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("references = %v, want %v", got, want)
		}
	}
	before := read()
	edit("POST", "conclusion", "lemma", 204)
	edit("POST", "conclusion", "experiment", 204)
	edit("POST", "conclusion", "conclusion", 400)
	edit("POST", "conclusion", "lemma", 409)
	foreignEndpoint := g.base + "/nodes/" + g.ids["conclusion"] + "/references/" + other.ids["root"]
	propositionRequest(t, "POST", foreignEndpoint, testWorkspaceID, "", 404, nil)
	propositionRequest(t, "POST", other.base+"/nodes/"+g.ids["conclusion"]+"/references/"+other.ids["root"], testWorkspaceID, "", 404, nil)
	foreignWorkspace := g.f.Workspace(t, "Reference nonmember", "reference-nonmember")
	path := g.base + "/nodes/" + g.ids["conclusion"] + "/references/" + g.ids["lemma"]
	propositionRequest(t, "POST", path, foreignWorkspace, "", 404, nil)
	propositionRequest(t, "DELETE", path, foreignWorkspace, "", 404, nil)
	propositionRequest(t, "GET", g.base+"/tree", foreignWorkspace, "", 404, nil)
	expectReferences([2]string{"conclusion", "lemma"}, [2]string{"conclusion", "experiment"})
	edit("DELETE", "conclusion", "lemma", 204)
	edit("DELETE", "conclusion", "lemma", 204)
	expectReferences([2]string{"conclusion", "experiment"})
	after := read()
	if !reflect.DeepEqual(before.Nodes, after.Nodes) || !reflect.DeepEqual(before.Gates, after.Gates) {
		t.Fatal("reference edits changed nodes or logic gates")
	}
	g.reorganize("move", "experiment", "left", "SUBSET", 200)
	expectReferences([2]string{"conclusion", "experiment"})
	// The merge rewrites both directions, coalesces duplicates and drops self-edges.
	edit("POST", "conclusion", "lemma", 204)
	edit("POST", "experiment", "conclusion", 204)
	edit("POST", "experiment", "lemma", 204)
	g.reorganize("merge", "experiment", "lemma", "", 200)
	expectReferences([2]string{"conclusion", "lemma"}, [2]string{"lemma", "conclusion"})
	edit("POST", "conclusion", "experiment", 404)

	g.branchFor("issue node", "right", "SUBSET", g.backingIssue("Demotion target"))
	g.syncIssueCounter()
	g.reorganize("demote", "lemma", "issue node", "", 200)
	expectReferences()

	edit("POST", "conclusion", "right", 204)
	propositionRequest(t, "DELETE", g.base, testWorkspaceID, "", 204, nil)
	if n := g.count("SELECT count(*) FROM proposition_node_reference WHERE project_id = $1", g.project); n != 0 {
		t.Fatalf("project deletion left %d references", n)
	}
}

func TestPropositionReferenceDoesNotAffectScheduling(t *testing.T) {
	for _, scenario := range []struct {
		name      string
		reference bool
	}{{"control", false}, {"reference", true}} {
		t.Run(scenario.name, func(t *testing.T) {
			g := newGateTree(t, "Reference scheduling "+scenario.name)
			g.branch("winner", "root", "OR")
			g.branchFor("alternative", "root", "OR", g.backingIssue("Alternative run"))
			if scenario.reference {
				propositionRequest(t, "POST", g.base+"/nodes/"+g.ids["winner"]+"/references/"+g.ids["alternative"],
					testWorkspaceID, "", 204, nil)
			}
			if n := g.count("SELECT count(*) FROM proposition_node_runs WHERE project_id = $1", g.project); n != 0 {
				t.Fatalf("starting the fixture created %d unexpected runs", n)
			}
			task := g.launch("alternative")
			claim, err := replayDaemonClient().ClaimTask(t.Context(), g.runtime)
			if err != nil || claim == nil || claim.ID != task {
				t.Fatalf("claim = %+v, error = %v, want %s", claim, err, task)
			}
			if status, reason := taskState(t, task); status != "dispatched" {
				t.Fatalf("alternative run = %q (%q), want dispatched", status, reason)
			}
			g.concludeWithPruning("winner", "proved", 200)
			g.expect(map[string]string{"winner": "proved", "root": "proved", "root/OR": "satisfied", "alternative": "pruned"})
			if status, reason := taskState(t, task); status != "cancelled" || reason != "proposition_pruned" {
				t.Fatalf("pruned run = %q (%q), want cancelled", status, reason)
			}
			propositionRequest(t, "POST", g.base+"/nodes/"+g.ids["alternative"]+"/runs", testWorkspaceID, "{}", 409, nil)
		})
	}
}
