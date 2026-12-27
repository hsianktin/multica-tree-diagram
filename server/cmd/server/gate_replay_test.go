package main

import "testing"

func TestReviewLastRoute(t *testing.T) {
	for _, action := range []string{"control", "move", "merge", "demote"} {
		t.Run(action, func(t *testing.T) {
			g := newGateTree(t, "Proof routes")
			g.branch("p", "root", "SUBSET")
			g.branch("remaining", "p", "OR")
			if action != "control" {
				g.branch("departing", "p", "AND")
				g.branchFor("theme", "root", "SUBSET", g.backingIssue("theme issue"))
				g.syncIssueCounter()
				g.reorganize(action, "departing", "theme", "", 200)
			}
			g.conclude("remaining", "refuted", 200)
			g.expect(map[string]string{"p": "refuted", "p/OR": "refuted"})
		})
	}
}

// TestReorganizeEmptiedRoute covers both orders and both gate types: a route
// whose last child leaves stops counting, so the remaining route decides the
// parent when it later fails, and an edit that would decide the parent at
// once (the remaining route has already failed) is refused without writes.
func TestReorganizeEmptiedRoute(t *testing.T) {
	for _, routes := range [][2]string{{"AND", "OR"}, {"OR", "AND"}} {
		departingRel, remainingRel := routes[0], routes[1]
		for _, action := range []string{"move", "merge", "demote"} {
			t.Run(departingRel+"-leaves/"+action, func(t *testing.T) {
				setup := func(name string) *gateTree {
					g := newGateTree(t, name)
					g.branch("p", "root", "SUBSET")
					g.branch("remaining", "p", remainingRel)
					g.branch("departing", "p", departingRel)
					g.branchFor("theme", "root", "SUBSET", g.backingIssue("theme issue"))
					g.syncIssueCounter()
					return g
				}

				// Later refutation of the remaining route propagates.
				g := setup("Emptied route " + departingRel + " " + action)
				g.reorganize(action, "departing", "theme", "", 200)
				g.conclude("remaining", "refuted", 200)
				g.expect(map[string]string{"p": "refuted", "p/" + remainingRel: "refuted"})

				// Reverse order: the remaining route already failed, so the
				// edit would refute p by itself. Refused, nothing written.
				g = setup("Emptied route reverse " + departingRel + " " + action)
				g.conclude("remaining", "refuted", 200)
				g.expect(map[string]string{"p": "pending", "p/" + remainingRel: "refuted"})
				issues := g.count("SELECT count(*) FROM issue WHERE project_id=$1", g.project)
				g.reorganize(action, "departing", "theme", "", 409)
				if parent, rel := g.parentOf("departing"); parent != "p" || rel != departingRel {
					t.Fatalf("refused edit moved departing to %s/%s", parent, rel)
				}
				g.expect(map[string]string{"p": "pending", "departing": "pending", "p/" + departingRel: "pending"})
				for query, want := range map[string]int{
					"SELECT count(*) FROM proposition_node_redirects WHERE project_id=$1":                            0,
					"SELECT count(*) FROM node_messages WHERE project_id=$1 AND tag IN ('moved','merged','demoted')": 0,
					"SELECT count(*) FROM issue WHERE project_id=$1":                                                 issues,
				} {
					if got := g.count(query, g.project); got != want {
						t.Errorf("%s = %d, want %d", query, got, want)
					}
				}
				// The parent can still be decided explicitly.
				g.conclude("departing", "refuted", 200)
				g.expect(map[string]string{"p": "refuted"})
			})
		}
	}
}

// TestReorganizeLastRouteStaysUndecided: a parent whose only proof route is
// emptied has no proof routes and stays open; a later branch on that gate is a
// live route again.
func TestReorganizeLastRouteStaysUndecided(t *testing.T) {
	g := newGateTree(t, "No routes left")
	g.branch("p", "root", "SUBSET")
	g.branch("only", "p", "AND")
	g.branch("alt", "p", "OR")
	g.branch("theme", "root", "SUBSET")
	g.reorganize("move", "only", "theme", "", 200)
	g.reorganize("move", "alt", "theme", "", 200)
	g.expect(map[string]string{"p": "pending", "p/AND": "pending", "p/OR": "pending"})

	// Later branching: a new child revives the emptied AND gate as a route.
	g.branch("fresh", "p", "AND")
	g.branch("other", "p", "OR")
	g.conclude("other", "refuted", 200)
	g.expect(map[string]string{"p": "pending", "p/OR": "refuted", "p/AND": "pending"})
	g.conclude("fresh", "proved", 200)
	g.expect(map[string]string{"p": "proved", "p/AND": "satisfied"})
}
