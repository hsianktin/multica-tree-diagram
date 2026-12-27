package proptree

import (
	"reflect"
	"testing"
)

func TestReviewFailedANDGateReportsPrunedSibling(t *testing.T) {
	f := newFixture(StatusRunning).
		add("a", "root", GateAnd, StatusRunning).
		add("b", "root", GateAnd, StatusRunning).
		add("c", "root", GateOr, StatusRunning)
	out := f.conclude("a", StatusRefuted)
	if !reflect.DeepEqual(out.Pruned, []string{"b"}) {
		t.Fatalf("pruned = %v, want [b]", out.Pruned)
	}
	for _, change := range out.Gates {
		if change.GateID == "root/AND" && reflect.DeepEqual(change.PrunedNodeIDs, []string{"b"}) {
			return
		}
	}
	t.Fatalf("AND gate omitted pruned sibling from its event: %+v", out.Gates)
}
