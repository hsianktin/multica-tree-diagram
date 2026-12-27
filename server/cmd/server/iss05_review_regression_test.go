package main

import "testing"

func TestReviewGateReopenedOrRouteSurvivesOtherFailure(t *testing.T) {
	g := newGateTree(t, "ISS-05 review reopened OR route")
	g.branch("a", "root", "OR")
	g.branch("b", "root", "AND")
	g.conclude("a", "refuted", 200)
	g.expect(map[string]string{"root": "pending", "root/OR": "refuted"})
	g.branchFor("c", "root", "OR", g.backingIssue("New viable OR route"))
	task := g.launch("c")
	g.expect(map[string]string{"root/OR": "pending"})
	g.conclude("b", "refuted", 200)
	g.expect(map[string]string{"root": "pending", "c": "running", "root/OR": "pending"})
	if status, reason := taskState(t, task); status == "cancelled" {
		t.Errorf("viable OR task cancelled with reason %q", reason)
	}
}
