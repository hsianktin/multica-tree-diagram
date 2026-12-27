package proptree

import (
	"slices"
	"testing"
	"time"
)

func TestIdleNodes(t *testing.T) {
	at := func(minute int) time.Time { return time.Date(2026, 1, 1, 0, minute, 0, 0, time.UTC) }
	nodes := []Node{
		{ID: "root", Status: StatusRunning},
		{ID: "leaf", ParentID: "root", Status: StatusRunning},
		{ID: "own", ParentID: "root", Status: StatusRunning},
		{ID: "below", ParentID: "own", Status: StatusRunning},
		{ID: "closed", ParentID: "leaf", Status: StatusProved},
		{ID: "blocked", ParentID: "root", Status: StatusRunning},
		{ID: "goal", Status: StatusRunning},
		{ID: "loop", ParentID: "loop", Status: StatusRunning},
	}
	issues := map[string][]string{"own": {WorkIdle}, "below": {WorkIdle}, "blocked": {WorkBlocked}, "goal": {WorkIdle}}
	active := map[string]time.Time{"leaf": at(1), "closed": at(9), "own": at(2), "below": at(3), "loop": at(4)}
	got := IdleNodes(nodes, NodeWorkStates(nodes, issues, nil), issues, active)
	// Roots are never listed, not even "goal" with its own idle issue. The leaf became idle when its
	// child closed, and "own" has an idle issue beside its idle branch.
	want := []IdleNode{{"own", at(3)}, {"below", at(3)}, {"loop", at(4)}, {"leaf", at(9)}}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestIdleReminderDue(t *testing.T) {
	now := time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	for _, tc := range []struct {
		name        string
		since, last time.Time
		want        bool
	}{
		{"within the grace period", ago(14 * time.Minute), time.Time{}, false},
		{"first report", ago(15 * time.Minute), time.Time{}, true},
		{"became idle after the last report", ago(20 * time.Minute), ago(time.Hour), true},
		{"was too fresh for the last report", ago(20 * time.Minute), ago(10 * time.Minute), true},
		{"reported an hour ago", ago(3 * time.Hour / 2), ago(time.Hour), false},
		{"ignored for two hours", ago(5 * time.Hour / 2), ago(2 * time.Hour), true},
		{"idle for 10h when reported 9h ago", ago(19 * time.Hour), ago(9 * time.Hour), false},
		{"idle for 10h when reported 10h ago", ago(20 * time.Hour), ago(10 * time.Hour), true},
		{"idle for days, reported a day ago", ago(200 * time.Hour), ago(24 * time.Hour), true},
	} {
		if got := IdleReminderDue(now, tc.last, []IdleNode{{ID: "n", Since: tc.since}}); got != tc.want {
			t.Errorf("%s: due = %v, want %v", tc.name, got, tc.want)
		}
	}
	if IdleReminderDue(now, time.Time{}, nil) {
		t.Error("due without an idle node")
	}
}
