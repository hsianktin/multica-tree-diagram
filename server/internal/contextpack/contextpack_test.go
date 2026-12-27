package contextpack

import (
	"fmt"
	"reflect"
	"testing"
)

// Tree used throughout:
//
//	root
//	├── a          (the run's node)
//	│   └── a1
//	└── b          (unrelated branch)
//	    └── b1
func testTree() []Node {
	return []Node{
		{ID: "root"},
		{ID: "a", ParentID: "root"},
		{ID: "a1", ParentID: "a"},
		{ID: "b", ParentID: "root"},
		{ID: "b1", ParentID: "b"},
	}
}

func ids(items []Selected) []string {
	out := make([]string, 0, len(items))
	for _, s := range items {
		out = append(out, s.ID+":"+string(s.Relation))
	}
	return out
}

func sim(v float64) *float64 { return &v }

func TestLineage(t *testing.T) {
	got := Lineage(testTree(), "a")
	want := map[string]Link{
		"a": {Relation: RelationSelf}, "root": {Relation: RelationAncestor, Distance: 1}, "a1": {Relation: RelationDescendant, Distance: 1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("lineage = %v, want %v", got, want)
	}
}

func TestSelectKeepsLineageAndProjectAndDropsUnrelated(t *testing.T) {
	entries := []Entry{
		{ID: "l-self", Type: TypeLemma, Status: "valid", SourceNodeID: "a"},
		{ID: "l-anc", Type: TypeLemma, Status: "valid", CitedNodeIDs: []string{"root"}},
		{ID: "l-desc", Type: TypeLemma, Status: "valid", SourceNodeID: "a1"},
		{ID: "l-proj", Type: TypeLemma, Status: "valid"},
		{ID: "l-other", Type: TypeLemma, Status: "valid", SourceNodeID: "b1"},
		{ID: "d-self", Type: TypeDeadEnd, Status: "dead_end", SourceNodeID: "a"},
		{ID: "d-other", Type: TypeDeadEnd, Status: "valid", SourceNodeID: "b"},
		{ID: "d-proj", Type: TypeDeadEnd, Status: "valid"},
	}
	lemmas, deadEnds := Select(testTree(), entries, "a", Options{})
	if got, want := ids(lemmas), []string{"l-self:self", "l-anc:ancestor", "l-desc:descendant", "l-proj:project"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("lemmas = %v, want %v", got, want)
	}
	if got, want := ids(deadEnds), []string{"d-self:self", "d-proj:project"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("dead ends = %v, want %v", got, want)
	}
}

func TestSelectCrossesBranchesOnlyAboveSimilarityThreshold(t *testing.T) {
	entries := []Entry{
		{ID: "d-close", Type: TypeDeadEnd, Status: "valid", SourceNodeID: "b1", Similarity: sim(0.91)},
		{ID: "d-far", Type: TypeDeadEnd, Status: "valid", SourceNodeID: "b1", Similarity: sim(0.42)},
	}
	_, deadEnds := Select(testTree(), entries, "a", Options{})
	if got, want := ids(deadEnds), []string{"d-close:semantic"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("dead ends = %v, want %v", got, want)
	}
}

func TestSelectDropsStaleAndRefutedAndOtherTypes(t *testing.T) {
	entries := []Entry{
		{ID: "l-stale", Type: TypeLemma, Status: "stale", SourceNodeID: "a"},
		{ID: "l-refuted", Type: TypeLemma, Status: "refuted", SourceNodeID: "a"},
		{ID: "d-stale", Type: TypeDeadEnd, Status: "stale", SourceNodeID: "a"},
		{ID: "d-refuted", Type: TypeDeadEnd, Status: "refuted", SourceNodeID: "a"},
		{ID: "assumption", Type: "ASSUMPTION", Status: "valid", SourceNodeID: "a"},
		{ID: "artifact", Type: "ARTIFACT", Status: "valid", SourceNodeID: "a"},
	}
	lemmas, deadEnds := Select(testTree(), entries, "a", Options{})
	if len(lemmas) != 0 || len(deadEnds) != 0 {
		t.Fatalf("got lemmas=%v deadEnds=%v, want none", ids(lemmas), ids(deadEnds))
	}
}

func TestSelectCapsAndOrdersWithinRelation(t *testing.T) {
	var entries []Entry
	for i := 0; i < 8; i++ {
		entries = append(entries, Entry{
			ID: fmt.Sprintf("p%d", i), Type: TypeLemma, Status: "valid", CreatedAtUnixNano: int64(i),
		})
	}
	// Similarity outranks recency inside a relation.
	entries[0].Similarity = sim(0.7)
	lemmas, _ := Select(testTree(), entries, "a", Options{})
	if got, want := ids(lemmas), []string{"p0:project", "p7:project", "p6:project", "p5:project", "p4:project"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("lemmas = %v, want %v", got, want)
	}
	lemmas, _ = Select(testTree(), entries, "a", Options{LemmaLimit: 2})
	if len(lemmas) != 2 {
		t.Fatalf("limit 2 returned %d", len(lemmas))
	}
}

func TestSelectOrdersAncestorsNearestFirst(t *testing.T) {
	entries := []Entry{
		{ID: "near", Type: TypeLemma, Status: "valid", SourceNodeID: "a", CreatedAtUnixNano: 1},
		{ID: "far", Type: TypeLemma, Status: "valid", SourceNodeID: "root", CreatedAtUnixNano: 2},
	}
	lemmas, _ := Select(testTree(), entries, "a1", Options{})
	if got, want := ids(lemmas), []string{"near:ancestor", "far:ancestor"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("lemmas = %v, want %v", got, want)
	}
}

func TestSelectPrefersClosestLinkWhenEntryCitesSeveralNodes(t *testing.T) {
	entries := []Entry{{ID: "l", Type: TypeLemma, Status: "valid", SourceNodeID: "b", CitedNodeIDs: []string{"root", "a"}}}
	lemmas, _ := Select(testTree(), entries, "a", Options{})
	if got, want := ids(lemmas), []string{"l:self"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("lemmas = %v, want %v", got, want)
	}
}
