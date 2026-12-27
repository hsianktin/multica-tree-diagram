package daemon

import (
	"strings"
	"testing"
)

func TestAssignmentPromptCarriesDecisionPacket(t *testing.T) {
	task := Task{IssueID: "issue-1", HandoffNote: "keep it small", AssignmentPacket: "**Decision packet** · handoff"}
	got := buildPromptBody(task, "claude")
	note, packet, start := strings.Index(got, "keep it small"), strings.Index(got, "**Decision packet**"), strings.Index(got, "Start by running")
	if note < 0 || packet < note || start < packet {
		t.Fatalf("want note, packet, then first command:\n%s", got)
	}
	task.AssignmentPacket = ""
	if got := buildPromptBody(task, "claude"); strings.Contains(got, "The platform recorded this state") {
		t.Fatalf("an older server's claim renders an empty packet:\n%s", got)
	}
}
