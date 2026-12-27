package proptree

import (
	"reflect"
	"testing"
)

// fixture builds a tree from "child:parent:gateType:status" style entries.
type fixture struct {
	nodes []Node
	gates []Gate
}

func newFixture(rootStatus string) *fixture {
	return &fixture{nodes: []Node{{ID: "root", Status: rootStatus}}}
}

func (f *fixture) add(id, parent, gateType, status string) *fixture {
	gateID := parent + "/" + gateType
	found := false
	for _, g := range f.gates {
		if g.ID == gateID {
			found = true
		}
	}
	if !found {
		f.gates = append(f.gates, Gate{ID: gateID, ParentID: parent, Type: gateType, Status: GatePending})
	}
	f.nodes = append(f.nodes, Node{ID: id, ParentID: parent, GateID: gateID, Status: status})
	return f
}

// conclude sets a node's status and propagates it.
func (f *fixture) conclude(id, status string) Outcome {
	for i := range f.nodes {
		if f.nodes[i].ID == id {
			f.nodes[i].Status = status
		}
	}
	return Propagate(f.nodes, f.gates, id)
}

func statuses(out Outcome) map[string]string {
	m := map[string]string{}
	for _, c := range out.Nodes {
		m[c.NodeID] = c.Status
	}
	return m
}

func gateStatuses(out Outcome) map[string]string {
	m := map[string]string{}
	for _, c := range out.Gates {
		m[c.GateID] = c.Status
	}
	return m
}

func TestGateStatus(t *testing.T) {
	cases := []struct {
		gate     string
		children []string
		want     string
	}{
		{GateOr, nil, GatePending},
		{GateOr, []string{"running", "proved"}, GateSatisfied},
		{GateOr, []string{"refuted", "running"}, GatePending},
		{GateOr, []string{"refuted", "refuted"}, GateRefuted},
		{GateAnd, []string{"proved", "running"}, GatePending},
		{GateAnd, []string{"proved", "proved"}, GateSatisfied},
		{GateAnd, []string{"proved", "refuted"}, GateRefuted},
		{GateRefutation, []string{"running", "proved"}, GateSatisfied},
		{GateRefutation, []string{"refuted"}, GateRefuted},
		{GateSubset, []string{"proved", "proved"}, GateSatisfied},
		{GateSubset, []string{"proved", "pending"}, GatePending},
		{GateSubset, []string{"refuted", "pending"}, GateRefuted},
	}
	for _, c := range cases {
		if got := GateStatus(c.gate, c.children); got != c.want {
			t.Errorf("GateStatus(%s, %v) = %s, want %s", c.gate, c.children, got, c.want)
		}
	}
}

func TestOrProofProvesParentAndPrunesSiblings(t *testing.T) {
	f := newFixture(StatusRunning).
		add("a", "root", GateOr, StatusRunning).
		add("b", "root", GateOr, StatusRunning).
		add("c", "root", GateOr, StatusPending).
		add("b1", "b", GateAnd, StatusRunning)
	out := f.conclude("a", StatusProved)

	want := map[string]string{"root": StatusProved, "b": StatusPruned, "c": StatusPruned, "b1": StatusPruned}
	if got := statuses(out); !reflect.DeepEqual(got, want) {
		t.Fatalf("node changes = %v, want %v", got, want)
	}
	if got := gateStatuses(out)["root/OR"]; got != GateSatisfied {
		t.Fatalf("OR gate = %q, want satisfied", got)
	}
	g := out.Gates[0]
	if g.GateID != "root/OR" || !reflect.DeepEqual(g.PropagatedNodeIDs, []string{"root"}) ||
		!reflect.DeepEqual(g.PrunedNodeIDs, []string{"b", "c", "b1"}) {
		t.Fatalf("OR gate record = %+v", g)
	}
}

func TestOrAllRefutedRefutesParent(t *testing.T) {
	f := newFixture(StatusRunning).
		add("a", "root", GateOr, StatusRefuted).
		add("b", "root", GateOr, StatusRunning)
	if got := statuses(f.conclude("b", StatusRefuted)); !reflect.DeepEqual(got, map[string]string{"root": StatusRefuted}) {
		t.Fatalf("node changes = %v", got)
	}
}

func TestOrSingleRefutationKeepsParentOpen(t *testing.T) {
	f := newFixture(StatusRunning).
		add("a", "root", GateOr, StatusRunning).
		add("b", "root", GateOr, StatusRunning)
	out := f.conclude("a", StatusRefuted)
	if len(out.Nodes) != 0 || len(out.Pruned) != 0 {
		t.Fatalf("expected no further change, got %+v", out)
	}
}

func TestAndNeedsEveryChild(t *testing.T) {
	f := newFixture(StatusRunning).
		add("a", "root", GateAnd, StatusRunning).
		add("b", "root", GateAnd, StatusRunning)
	if out := f.conclude("a", StatusProved); len(out.Nodes) != 0 {
		t.Fatalf("one of two AND children must not decide the parent: %+v", out)
	}
	out := f.conclude("b", StatusProved)
	if got := statuses(out); !reflect.DeepEqual(got, map[string]string{"root": StatusProved}) {
		t.Fatalf("node changes = %v", got)
	}
	if got := gateStatuses(out)["root/AND"]; got != GateSatisfied {
		t.Fatalf("AND gate = %q", got)
	}
}

func TestAndRefutationRefutesSoleRouteAndPrunes(t *testing.T) {
	f := newFixture(StatusRunning).
		add("a", "root", GateAnd, StatusRunning).
		add("b", "root", GateAnd, StatusRunning).
		add("s", "root", GateSubset, StatusRunning)
	out := f.conclude("a", StatusRefuted)
	want := map[string]string{"root": StatusRefuted, "b": StatusPruned}
	if got := statuses(out); !reflect.DeepEqual(got, want) {
		t.Fatalf("node changes = %v, want %v", got, want)
	}
}

func TestFailedAndRouteKeepsParentOpenThroughOr(t *testing.T) {
	f := newFixture(StatusRunning).
		add("a1", "root", GateAnd, StatusRunning).
		add("a2", "root", GateAnd, StatusRunning).
		add("o1", "root", GateOr, StatusRunning)
	out := f.conclude("a1", StatusRefuted)
	if got := statuses(out); !reflect.DeepEqual(got, map[string]string{"a2": StatusPruned}) {
		t.Fatalf("node changes = %v", got)
	}
	if !reflect.DeepEqual(out.Pruned, []string{"a2"}) {
		t.Fatalf("pruned = %v", out.Pruned)
	}
	// The OR route still decides the parent.
	if got := statuses(f.applyAndConclude(out, "o1", StatusProved)); got["root"] != StatusProved {
		t.Fatalf("OR route after failed AND route: %v", got)
	}
}

func TestRefutationProofRefutesParentAndPrunesLogicalBranches(t *testing.T) {
	f := newFixture(StatusRunning).
		add("a", "root", GateAnd, StatusProved).
		add("b", "root", GateAnd, StatusRunning).
		add("o", "root", GateOr, StatusPending).
		add("s", "root", GateSubset, StatusRunning).
		add("r1", "root", GateRefutation, StatusRunning).
		add("r2", "root", GateRefutation, StatusRunning)
	out := f.conclude("r1", StatusProved)
	want := map[string]string{"root": StatusRefuted, "b": StatusPruned, "o": StatusPruned, "r2": StatusPruned}
	if got := statuses(out); !reflect.DeepEqual(got, want) {
		t.Fatalf("node changes = %v, want %v", got, want)
	}
	if got := gateStatuses(out)["root/REFUTATION"]; got != GateSatisfied {
		t.Fatalf("REFUTATION gate = %q", got)
	}
}

func TestFailedRefutationLeavesParentOpen(t *testing.T) {
	f := newFixture(StatusRunning).
		add("o", "root", GateOr, StatusRunning).
		add("r", "root", GateRefutation, StatusRunning)
	out := f.conclude("r", StatusRefuted)
	if len(out.Nodes) != 0 {
		t.Fatalf("a failed refutation must not decide the parent: %+v", out)
	}
	if got := gateStatuses(out)["root/REFUTATION"]; got != GateRefuted {
		t.Fatalf("REFUTATION gate = %q", got)
	}
}

func TestSubsetNeverDecidesParent(t *testing.T) {
	f := newFixture(StatusRunning).
		add("s1", "root", GateSubset, StatusRunning).
		add("s2", "root", GateSubset, StatusProved)
	out := f.conclude("s1", StatusProved)
	if len(out.Nodes) != 0 {
		t.Fatalf("SUBSET proof must not decide the parent: %+v", out)
	}
	if got := gateStatuses(out)["root/SUBSET"]; got != GateSatisfied {
		t.Fatalf("SUBSET gate = %q", got)
	}
	f2 := newFixture(StatusRunning).add("s", "root", GateSubset, StatusRunning)
	if out := f2.conclude("s", StatusRefuted); len(out.Nodes) != 0 {
		t.Fatalf("SUBSET refutation must not decide the parent: %+v", out)
	}
}

func TestPropagatesToRoot(t *testing.T) {
	// root ─OR→ mid ─AND→ {x, y}; root also has an open OR sibling.
	f := newFixture(StatusRunning).
		add("mid", "root", GateOr, StatusRunning).
		add("alt", "root", GateOr, StatusRunning).
		add("x", "mid", GateAnd, StatusProved).
		add("y", "mid", GateAnd, StatusRunning)
	out := f.conclude("y", StatusProved)
	want := map[string]string{"mid": StatusProved, "root": StatusProved, "alt": StatusPruned}
	if got := statuses(out); !reflect.DeepEqual(got, want) {
		t.Fatalf("node changes = %v, want %v", got, want)
	}
	if out.Nodes[0].NodeID != "mid" || out.Nodes[1].NodeID != "root" {
		t.Fatalf("propagation order = %+v", out.Nodes)
	}
}

func TestConcludedNodePrunesOwnOpenSubtree(t *testing.T) {
	f := newFixture(StatusRunning).
		add("n", "root", GateSubset, StatusRunning).
		add("n1", "n", GateOr, StatusRunning).
		add("n2", "n", GateOr, StatusProved)
	out := f.conclude("n", StatusRefuted)
	if got := statuses(out); !reflect.DeepEqual(got, map[string]string{"n1": StatusPruned}) {
		t.Fatalf("node changes = %v", got)
	}
}

func TestConcludedParentIsNotRewritten(t *testing.T) {
	// A parent that already concluded is never flipped by a late sibling.
	f := newFixture(StatusRefuted).
		add("a", "root", GateOr, StatusRunning)
	out := f.conclude("a", StatusProved)
	if len(out.Nodes) != 0 {
		t.Fatalf("concluded parent rewritten: %+v", out)
	}
}

func TestDeterministic(t *testing.T) {
	build := func() *fixture {
		return newFixture(StatusRunning).
			add("a", "root", GateOr, StatusRunning).
			add("b", "root", GateOr, StatusRunning).
			add("c", "root", GateAnd, StatusRunning).
			add("d", "root", GateRefutation, StatusRunning).
			add("b1", "b", GateOr, StatusRunning)
	}
	first := build().conclude("a", StatusProved)
	for i := 0; i < 20; i++ {
		if got := build().conclude("a", StatusProved); !reflect.DeepEqual(got, first) {
			t.Fatalf("run %d differs:\n%+v\n%+v", i, got, first)
		}
	}
}

// applyAndConclude applies an earlier outcome to the fixture, then concludes id.
func (f *fixture) applyAndConclude(out Outcome, id, status string) Outcome {
	for _, c := range out.Nodes {
		for i := range f.nodes {
			if f.nodes[i].ID == c.NodeID {
				f.nodes[i].Status = c.Status
			}
		}
	}
	for _, c := range out.Gates {
		for i := range f.gates {
			if f.gates[i].ID == c.GateID {
				f.gates[i].Status = c.Status
			}
		}
	}
	return f.conclude(id, status)
}

// emptyGate adds a gate with no children, as a reorganization leaves behind
// when it moves a route's last child away.
func (f *fixture) emptyGate(parent, gateType string) *fixture {
	f.gates = append(f.gates, Gate{ID: parent + "/" + gateType, ParentID: parent, Type: gateType, Status: GatePending})
	return f
}

func TestEmptyGateIsNotAProofRoute(t *testing.T) {
	for _, empty := range []string{GateAnd, GateOr} {
		for _, remaining := range []string{GateAnd, GateOr} {
			f := newFixture(StatusPending).emptyGate("root", empty).add("r", "root", remaining, StatusRunning)
			if got := statuses(f.conclude("r", StatusRefuted)); got["root"] != StatusRefuted {
				t.Errorf("empty %s + refuted %s route: node changes = %v, want root refuted", empty, remaining, got)
			}
			f = newFixture(StatusPending).emptyGate("root", empty).add("r", "root", remaining, StatusRunning)
			if got := statuses(f.conclude("r", StatusProved)); got["root"] != StatusProved {
				t.Errorf("empty %s + proved %s route: node changes = %v, want root proved", empty, remaining, got)
			}
		}
	}
}

func TestVerdictCountsOnlyNonemptyRoutes(t *testing.T) {
	cases := []struct {
		name   string
		routes []Route
		want   string
	}{
		{"no routes", nil, ""},
		{"only empty routes", []Route{{GateAnd, GatePending, 0}, {GateOr, GatePending, 0}}, ""},
		{"empty AND, failed OR", []Route{{GateAnd, GatePending, 0}, {GateOr, GateRefuted, 1}}, StatusRefuted},
		{"empty OR, failed AND", []Route{{GateOr, GatePending, 0}, {GateAnd, GateRefuted, 2}}, StatusRefuted},
		{"open AND, failed OR", []Route{{GateAnd, GatePending, 1}, {GateOr, GateRefuted, 1}}, ""},
		{"empty AND, proved OR", []Route{{GateAnd, GatePending, 0}, {GateOr, GateSatisfied, 1}}, StatusProved},
		{"SUBSET only", []Route{{GateSubset, GateRefuted, 1}}, ""},
		{"satisfied REFUTATION", []Route{{GateRefutation, GateSatisfied, 1}, {GateOr, GateSatisfied, 1}}, StatusRefuted},
	}
	for _, c := range cases {
		if got := Verdict(c.routes); got != c.want {
			t.Errorf("%s: Verdict = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestPruneStopsAtNestedSubset(t *testing.T) {
	f := newFixture(StatusRunning).
		add("winner", "root", GateOr, StatusRunning).
		add("alternative", "root", GateOr, StatusRunning).
		add("exploration", "alternative", GateSubset, StatusPending).
		add("experiment", "exploration", GateAnd, StatusRunning)
	out := f.conclude("winner", StatusProved)
	want := map[string]string{"root": StatusProved, "alternative": StatusPruned}
	if got := statuses(out); !reflect.DeepEqual(got, want) {
		t.Fatalf("node changes = %v, want %v", got, want)
	}
}
