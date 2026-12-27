package engine

import (
	"context"
	"strings"
	"testing"
)

func TestParseTaskControlCommand(t *testing.T) {
	cases := []struct {
		in   string
		ok   bool
		kind TaskControlKind
		text string
	}{
		{"/stop", true, TaskControlStop, ""},
		{"  /stop  ", true, TaskControlStop, ""},
		{"\n/steer use the staging db", true, TaskControlSteer, "use the staging db"},
		{"/steer first line\nsecond line", true, TaskControlSteer, "first line\nsecond line"},
		{"/redirect write tests first", true, TaskControlRedirect, "write tests first"},
		{"/steer", true, TaskControlSteer, ""},
		{"/stopper", false, "", ""},
		{"/Stop", false, "", ""},
		{"please /stop", false, "", ""},
		{"/steering wheel", false, "", ""},
		{"/new", false, "", ""},
	}
	for _, c := range cases {
		got, ok := ParseTaskControlCommand(c.in)
		if ok != c.ok || got.Kind != c.kind || got.Text != c.text {
			t.Errorf("ParseTaskControlCommand(%q) = %+v,%v; want kind=%q text=%q ok=%v", c.in, got, ok, c.kind, c.text, c.ok)
		}
	}
}

func TestInterventionFor(t *testing.T) {
	kind, content := interventionFor(TaskControlRequest{Command: TaskControlCommand{Kind: TaskControlStop}})
	if kind != "interrupt" || content != "" {
		t.Fatalf("stop -> %q %q", kind, content)
	}
	kind, content = interventionFor(TaskControlRequest{Source: "Feishu", Command: TaskControlCommand{Kind: TaskControlSteer, Text: "check logs"}})
	if kind != "input" || content != "(via Feishu) check logs" {
		t.Fatalf("steer -> %q %q", kind, content)
	}
	kind, content = interventionFor(TaskControlRequest{Command: TaskControlCommand{Kind: TaskControlRedirect, Text: "do X"}})
	if kind != "interrupt" || content != "do X" {
		t.Fatalf("redirect -> %q %q", kind, content)
	}
}

func TestControlChatTaskUsageNeedsNoDB(t *testing.T) {
	var s *DBTaskSteerer
	status, _, err := s.ControlChatTask(context.Background(), TaskControlRequest{Command: TaskControlCommand{Kind: TaskControlRedirect}})
	if err != nil || status != TaskControlUsage {
		t.Fatalf("bare /redirect must answer usage without touching the DB; got %q %v", status, err)
	}
}

func TestTaskControlNotice(t *testing.T) {
	for _, c := range []struct {
		cmd    TaskControlCommand
		status TaskControlStatus
		want   string
	}{
		{TaskControlCommand{Kind: TaskControlStop}, TaskControlApplied, "Stopping"},
		{TaskControlCommand{Kind: TaskControlSteer}, TaskControlApplied, "Guidance sent"},
		{TaskControlCommand{Kind: TaskControlRedirect}, TaskControlApplied, "new instruction"},
		{TaskControlCommand{Kind: TaskControlStop}, TaskControlNoRunningTask, "Nothing is running"},
		{TaskControlCommand{Kind: TaskControlSteer}, TaskControlUsage, "Usage"},
	} {
		if got := TaskControlNotice(c.cmd, c.status); !strings.Contains(got, c.want) {
			t.Errorf("notice(%s,%s) = %q; want it to contain %q", c.cmd.Kind, c.status, got, c.want)
		}
	}
}
