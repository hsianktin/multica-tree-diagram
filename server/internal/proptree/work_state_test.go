package proptree

import (
	"maps"
	"testing"
)

func TestIssueWorkState(t *testing.T) {
	for _, tc := range []struct {
		status string
		active bool
		want   string
	}{
		{"in_progress", true, WorkRunning}, {"in_progress", false, WorkIdle}, {"todo", false, WorkIdle},
		{"blocked", false, WorkBlocked}, {"blocked", true, WorkRunning}, {"in_review", false, WorkReview},
		{"backlog", false, WorkBacklog}, {"done", true, ""}, {"cancelled", false, ""},
	} {
		if got := IssueWorkState(tc.status, tc.active); got != tc.want {
			t.Errorf("%s active=%v: got %q, want %q", tc.status, tc.active, got, tc.want)
		}
	}
}

func TestNodeWorkStates(t *testing.T) {
	node := func(id, parent, status string) Node { return Node{ID: id, ParentID: parent, Status: status} }
	one := []Node{node("n", "", StatusRunning)}
	for _, tc := range []struct {
		name   string
		nodes  []Node
		issues map[string][]string
		live   map[string]bool
		want   map[string]string
	}{
		{"every open issue blocked", one, map[string][]string{"n": {WorkBlocked, WorkBlocked}}, nil, map[string]string{"n": WorkBlocked}},
		{"an idle issue", one, map[string][]string{"n": {WorkIdle}}, nil, map[string]string{"n": WorkIdle}},
		{"idle beside blocked", one, map[string][]string{"n": {WorkBlocked, WorkIdle}}, nil, map[string]string{"n": WorkIdle}},
		{"review beside blocked", one, map[string][]string{"n": {WorkBlocked, WorkReview}}, nil, map[string]string{"n": WorkReview}},
		{"working beside blocked", one, map[string][]string{"n": {WorkBlocked, WorkRunning}}, nil, map[string]string{"n": WorkRunning}},
		{"live run without an issue", one, nil, map[string]bool{"n": true}, map[string]string{"n": WorkRunning}},
		{"no open issue left", one, nil, nil, map[string]string{"n": WorkIdle}},
		{"backlog is not idle work", one, map[string][]string{"n": {WorkBacklog, WorkBlocked}}, nil, map[string]string{"n": WorkBlocked}},
		{"unstarted node", []Node{node("n", "", StatusPending)}, map[string][]string{"n": {WorkIdle}}, nil, map[string]string{"n": WorkPending}},
		{"active branch", []Node{node("p", "", StatusRunning), node("c", "p", StatusPending)},
			map[string][]string{"p": {WorkBlocked}, "c": {WorkRunning}}, nil, map[string]string{"p": WorkRunning, "c": WorkRunning}},
		{"parent without issues follows its branches", []Node{node("p", "", StatusPending), node("c", "p", StatusRunning)},
			map[string][]string{"c": {WorkBlocked}}, nil, map[string]string{"p": WorkBlocked, "c": WorkBlocked}},
		{"own issue decides before branches", []Node{node("p", "", StatusRunning), node("c", "p", StatusRunning)},
			map[string][]string{"p": {WorkBlocked}}, nil, map[string]string{"p": WorkBlocked, "c": WorkIdle}},
		{"closed and pruned nodes have none", []Node{node("p", "", StatusRunning), node("a", "p", StatusProved), node("b", "p", StatusPruned)},
			map[string][]string{"b": {WorkRunning}}, map[string]bool{"b": true}, map[string]string{"p": WorkIdle}},
		{"cyclic parents terminate", []Node{node("a", "b", StatusRunning), node("b", "a", StatusRunning)}, nil, nil,
			map[string]string{"a": WorkIdle, "b": WorkIdle}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := NodeWorkStates(tc.nodes, tc.issues, tc.live); !maps.Equal(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}
